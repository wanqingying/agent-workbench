package service

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"gocat/internal/memory/markdown"
	"gocat/internal/memory/model"
)

// One immutable entry per document. Only vectors and hashes are persisted;
// locations are regenerated from verified originals when the process starts.
type semanticIndex struct {
	encode  encodeFunc
	docs    sync.Map // document id -> *indexedDocument
	mu      sync.Mutex
	queries map[string]cachedQuery
}
type indexedDocument struct {
	version int
	hash    string
	parts   []indexedPart // summary first; empty for locally excluded content
}
type indexedPart struct {
	section, attachment, hash string
	start, end                int
	v                         *vector
}

func (s *Service) refreshSemantic(ctx context.Context) (int, error) {
	docs, err := listDocumentsTx(s.store.DB, `SELECT `+documentCols+` FROM documents WHERE status='active'
		AND (COALESCE(valid_from,'')='' OR valid_from<=date('now'))
		AND (COALESCE(valid_until,'')='' OR valid_until>=date('now')) ORDER BY id`)
	if err != nil {
		return 0, err
	}
	active := make(map[string]bool, len(docs))
	updated := 0
	var first error
	for _, d := range docs {
		if ctx.Err() != nil {
			return updated, ctx.Err()
		}
		active[d.ID] = true
		old, _ := s.semantic.docs.Load(d.ID)
		prev, _ := old.(*indexedDocument)
		if prev != nil && prev.version == d.Version && prev.hash == d.ContentHash {
			continue
		}
		next, err := s.indexSemanticDocument(ctx, d, prev)
		if errors.Is(err, ErrForbidden) {
			// Keep the lexical index. Retrying unchanged sensitive content
			// would keep the entire refresh loop on its error schedule.
			s.semantic.docs.Store(d.ID, &indexedDocument{version: d.Version, hash: d.ContentHash})
			continue
		}
		if err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		s.semantic.docs.Store(d.ID, next)
		updated++
	}
	s.semantic.docs.Range(func(k, v any) bool {
		if !active[k.(string)] {
			s.semantic.docs.Delete(k)
		}
		return true
	})
	return updated, first
}

func (s *Service) extractedText(a model.Attachment) (string, error) {
	path, err := s.safeDataPath(a.ExtractedTextPath)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if a.ExtractionHash == "" || sha256Hex(b) != a.ExtractionHash {
		return "", ErrFileDrift
	}
	return string(b), nil
}

func (s *Service) indexSemanticDocument(ctx context.Context, d model.Document, prev *indexedDocument) (*indexedDocument, error) {
	body, err := s.verifyDocumentFile(&d, false)
	if err != nil {
		return nil, err
	}
	cache := map[string]*vector{}
	if prev != nil {
		for _, p := range prev.parts {
			cache[p.hash] = p.v
		}
	}
	rows, err := s.store.DB.QueryContext(ctx, `SELECT input_hash,vector FROM memory_embeddings WHERE document_id=? AND model=?`, d.ID, encoderVersion)
	if err != nil {
		return nil, err
	}
	persisted := make(map[string]bool)
	for rows.Next() {
		var hash string
		var b []byte
		if err = rows.Scan(&hash, &b); err != nil {
			rows.Close()
			return nil, err
		}
		if v, e := decodeVector(b); e == nil {
			cache[hash] = v
			persisted[hash] = true
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	next := &indexedDocument{version: d.Version, hash: d.ContentHash}
	used := map[string]*vector{}
	var inputs []string
	var hashes []string
	flush := func() error {
		if len(inputs) == 0 {
			return nil
		}
		// Recheck before each remote batch: commits can run while indexing.
		var active int
		if err := s.store.DB.QueryRowContext(ctx, activeEmbeddingSource, d.ID, d.Version, d.ContentHash).Scan(&active); err != nil {
			return err
		}
		call, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		vs, err := s.semantic.encode(call, "documents", inputs)
		if err != nil {
			return err
		}
		batch := map[string]*vector{}
		for i, h := range hashes {
			cache[h] = vs[i]
			batch[h] = vs[i]
			persisted[h] = true
		}
		inputs = nil
		hashes = nil
		return s.saveVectors(ctx, d, batch, false)
	}
	add := func(p indexedPart, text string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		input := clipText(text, 2048)
		p.hash = sha256Hex([]byte(input))
		if _, ok := cache[p.hash]; !ok {
			inputs = append(inputs, input)
			hashes = append(hashes, p.hash)
			cache[p.hash] = nil
			if len(inputs) == embeddingBatch {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		next.parts = append(next.parts, p)
		return nil
	}
	meta := d.Title + "。" + d.Summary + "。" + strings.Join(d.Tags, " ")
	if s.excludeFromEmbedding(meta) || s.excludeFromEmbedding(body) {
		return nil, ErrForbidden
	}
	if err = add(indexedPart{}, meta); err != nil {
		return nil, err
	}
	chunks := func(section, att, text string, offset int) error {
		r := []rune(text)
		for i := 0; i < len(r); i += 300 {
			end := min(i+360, len(r))
			if chunk := strings.TrimSpace(string(r[i:end])); chunk != "" {
				p := indexedPart{section: section, attachment: att, start: offset + i, end: offset + end}
				if err := add(p, clipText(d.Title, 80)+"。"+clipText(section, 60)+"。"+chunk); err != nil {
					return err
				}
			}
			if end == len(r) {
				break
			}
		}
		return nil
	}
	for _, sec := range markdown.Parse(body) {
		if err = chunks(sec.Title, "", sec.DirectBody, sec.DirectStart); err != nil {
			return nil, err
		}
	}
	atts, err := listAttachmentsTx(s.store.DB, d.ID)
	if err != nil {
		return nil, err
	}
	for _, a := range atts {
		if a.ExtractionStatus != "available" {
			continue
		}
		text, err := s.extractedText(a)
		if err != nil {
			return nil, err
		}
		if s.excludeFromEmbedding(a.OriginalName) || s.excludeFromEmbedding(text) {
			continue
		}
		if err = chunks("附件："+a.OriginalName, a.ID, text, 0); err != nil {
			return nil, err
		}
	}
	if err = flush(); err != nil {
		return nil, err
	}
	for i := range next.parts {
		p := &next.parts[i]
		p.v = cache[p.hash]
		used[p.hash] = p.v
	}
	if len(persisted) == len(used) && len(persisted) == len(cache) {
		return next, nil
	}
	return next, s.saveVectors(ctx, d, used, true)
}

const activeEmbeddingSource = `SELECT 1 FROM documents WHERE id=? AND version=? AND content_hash=? AND status='active'
	AND (COALESCE(valid_from,'')='' OR valid_from<=date('now'))
	AND (COALESCE(valid_until,'')='' OR valid_until>=date('now'))`

func (s *Service) saveVectors(ctx context.Context, d model.Document, used map[string]*vector, replace bool) error {
	// Never hold the single SQLite connection while running inference.
	tx, err := s.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var ok int
	if err = tx.QueryRow(activeEmbeddingSource, d.ID, d.Version, d.ContentHash).Scan(&ok); err != nil {
		return err
	}
	if replace {
		if _, err = tx.Exec(`DELETE FROM memory_embeddings WHERE document_id=?`, d.ID); err != nil {
			return err
		}
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO memory_embeddings(document_id,model,input_hash,vector) VALUES(?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for hash, v := range used {
		b := make([]byte, len(v)*4)
		for i, x := range v {
			binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(x))
		}
		if _, err = stmt.Exec(d.ID, encoderVersion, hash, b); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func clipText(text string, n int) string {
	for i := range text {
		if n == 0 {
			return text[:i]
		}
		n--
	}
	return text
}
