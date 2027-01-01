package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gocat/internal/memory/logging"
	"gocat/internal/memory/markdown"
	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
	"gocat/internal/memory/tokenizer"
)

func (s *Service) GetDocument(ctx context.Context, id string) (model.Document, error) {
	d, err := store.GetDocument(s.store.DB, id)
	if err == store.ErrNotFound {
		return model.Document{}, ErrNotFound
	}
	return d, err
}

func (s *Service) ReadDocument(ctx context.Context, req model.ReadRequest) (model.ReadResult, error) {
	out, err := s.ReadPublishedDocument(ctx, req)
	if err != nil {
		return model.ReadResult{}, err
	}
	if _, err := s.store.DB.ExecContext(ctx, `UPDATE document_stats SET access_count=access_count+1,
		last_accessed_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE document_id=?`, req.DocumentID); err != nil {
		return model.ReadResult{}, fmt.Errorf("record document access: %w", err)
	}
	return out, nil
}

// ReadPublishedDocument keeps the public visibility checks for background tasks
// without treating maintenance work as a user access.
func (s *Service) ReadPublishedDocument(ctx context.Context, req model.ReadRequest) (model.ReadResult, error) {
	d, err := s.GetDocument(ctx, req.DocumentID)
	if err != nil {
		return model.ReadResult{}, err
	}
	if d.Status != "active" && d.Status != "archived" {
		return model.ReadResult{}, ErrNotFound
	}
	if req.Version != 0 {
		out, err := s.ReadRevision(ctx, d.ID, req.Version, req.Section)
		if err != nil {
			return model.ReadResult{}, err
		}
		if !req.IncludeSources {
			out.Document.Sources = nil
		} else {
			s.loadEvidence(&out)
		}
		return out, nil
	}
	return s.readDocument(ctx, req, false)
}

func (s *Service) ReadDocumentInternal(ctx context.Context, req model.ReadRequest, allowDeleted bool) (model.ReadResult, error) {
	return s.readDocument(ctx, req, allowDeleted)
}

func (s *Service) readDocument(ctx context.Context, req model.ReadRequest, allowDeleted bool) (model.ReadResult, error) {
	logger := logging.FromContext(logging.WithDocumentID(ctx, req.DocumentID), "service.query")
	if strings.TrimSpace(req.DocumentID) == "" {
		return model.ReadResult{}, fmt.Errorf("%w: document_id is required", ErrInvalid)
	}
	d, err := s.GetDocument(ctx, req.DocumentID)
	if err != nil {
		return model.ReadResult{}, err
	}
	switch d.Status {
	case "active", "archived", "pending_review":
	case "deleted":
		if !allowDeleted {
			return model.ReadResult{}, ErrNotFound
		}
	default:
		return model.ReadResult{}, ErrNotFound
	}
	body, err := s.verifyDocumentFile(&d, !allowDeleted)
	if err != nil {
		return model.ReadResult{}, err
	}
	outBody := body
	if strings.TrimSpace(req.Section) != "" {
		sec, ok := markdown.FindSection(body, req.Section)
		if !ok {
			var titles []string
			for _, sec := range markdown.Parse(body) {
				if sec.Title != "" {
					titles = append(titles, sec.Title)
				}
			}
			return model.ReadResult{}, fmt.Errorf("%w: section %q not found; available sections: %s", ErrInvalid, req.Section, strings.Join(titles, ", "))
		}
		outBody = sec.SubtreeRaw
	}
	res := model.ReadResult{Document: d, Body: outBody}
	if !req.IncludeSources {
		res.Document.Sources = nil
	} else if len(d.Sources) > 0 {
		s.loadEvidence(&res)
	}
	if req.IncludeRelated {
		for _, link := range d.Links {
			target, err := s.GetDocument(ctx, link.DocumentID)
			if err != nil {
				continue
			}
			if target.Status != "active" && target.Status != "archived" {
				continue
			}
			res.Related = append(res.Related, model.RelatedDocument{
				DocumentID: target.ID, Title: target.Title, Summary: target.Summary, Relation: link.Relation, Status: target.Status,
			})
		}
	}
	atts, err := listAttachmentsTx(s.store.DB, d.ID)
	if err != nil {
		return model.ReadResult{}, err
	}
	res.Attachments = atts
	if len(atts) > 0 {
		res.ExtractedText = map[string]string{}
		for _, a := range atts {
			if a.ExtractionStatus == "available" && a.ExtractedTextPath != "" {
				if b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(a.ExtractedTextPath))); err == nil {
					res.ExtractedText[a.ID] = string(b)
				}
			}
		}
		if len(res.ExtractedText) == 0 {
			res.ExtractedText = nil
		}
	}
	logger.Info("document read", "event", "document_read", "version", d.Version, "status", d.Status,
		"has_section_filter", strings.TrimSpace(req.Section) != "", "include_sources", req.IncludeSources,
		"include_related", req.IncludeRelated, "attachments", len(res.Attachments), "related", len(res.Related))
	return res, nil
}

func (s *Service) loadEvidence(out *model.ReadResult) {
	for _, src := range out.Document.Sources {
		if src.SnapshotPath == "" {
			continue
		}
		path, err := s.safeDataPath(src.SnapshotPath)
		if err != nil {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil || (src.ContentHash != "" && sha256Hex(b) != src.ContentHash) {
			continue
		}
		if out.SourceEvidence == nil {
			out.SourceEvidence = map[string]string{}
		}
		out.SourceEvidence[src.ID] = string(b)
	}
}

func (s *Service) Search(ctx context.Context, req model.SearchRequest) ([]model.SearchResult, error) {
	start := time.Now()
	logger := logging.FromContext(ctx, "service.search")
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return nil, fmt.Errorf("%w: query is required", ErrInvalid)
	}
	match, terms := tokenizer.MatchExpression(q)
	if match == "" {
		logSearchCompleted(logger, req, "", 0, 0, start)
		return []model.SearchResult{}, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}
	asOf := strings.TrimSpace(req.AsOf)
	if asOf != "" {
		d, err := normDate(asOf)
		if err != nil {
			return nil, err
		}
		asOf = d
		results, err := s.searchHistorical(match, terms, req, asOf, limit)
		if err != nil {
			return nil, err
		}
		logSearchCompleted(logger, req, asOf, limit, len(results), start)
		return results, nil
	}
	today := time.Now().UTC().Format("2006-01-02")
	results, err := s.searchCurrent(ctx, match, terms, req, today, limit)
	if err != nil {
		return nil, err
	}
	if len(req.Tags) == 0 && len(req.Type) == 0 {
		taskResults, err := s.searchTasks(match, terms, limit)
		if err != nil {
			return nil, err
		}
		results = append(results, taskResults...)
	}
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Score == results[j].Score {
			return results[i].RecordType < results[j].RecordType
		}
		return results[i].Score < results[j].Score
	})
	if len(results) > limit {
		results = results[:limit]
	}
	logSearchCompleted(logger, req, asOf, limit, len(results), start)
	return results, nil
}

func logSearchCompleted(logger *slog.Logger, req model.SearchRequest, asOf string, limit, count int, start time.Time) {
	logger.Info("search completed", "event", "search_completed",
		"query_length", len([]rune(strings.TrimSpace(req.Query))),
		"tag_filter_count", len(req.Tags), "type_filter_count", len(req.Type),
		"historical", asOf != "", "limit", limit, "result_count", count,
		"duration_ms", time.Since(start).Milliseconds())
}

const ftsBM25 = `bm25(memory_fts, 0,0,0,0,0,0,0,0,0,0, 8,4,3,1)`

func buildDocumentFilter(req model.SearchRequest, tagCol, typeCol string, startIdx int) (string, []any) {
	var sql strings.Builder
	var args []any
	for _, tag := range req.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		sql.WriteString(fmt.Sprintf(` AND EXISTS (SELECT 1 FROM json_each(%s) WHERE json_each.value = ?)`, tagCol))
		args = append(args, tag)
	}
	if len(req.Type) > 0 {
		sql.WriteString(fmt.Sprintf(` AND %s IN (`, typeCol))
		for i, t := range req.Type {
			if i > 0 {
				sql.WriteString(",")
			}
			sql.WriteString("?")
			args = append(args, strings.TrimSpace(t))
		}
		sql.WriteString(")")
	}
	return sql.String(), args
}

type searchCandidate struct {
	result       model.SearchResult
	doc          model.Document
	bestRank     float64
	semanticPart *indexedPart
}

func (s *Service) searchCurrent(ctx context.Context, match string, terms []string, req model.SearchRequest, today string, limit int) ([]model.SearchResult, error) {
	var encoded chan *vector
	if s.semantic != nil {
		encoded = make(chan *vector, 1)
		go func() {
			encoded <- s.semantic.query(ctx, strings.TrimSpace(req.Query))
		}()
	}
	filterSQL, filterArgs := buildDocumentFilter(req, "d.tags_json", "d.type", 0)
	query := `SELECT memory_fts.section, memory_fts.char_start, memory_fts.char_end, ` + ftsBM25 + ` AS rank, ` + documentColsD + `
		FROM memory_fts JOIN documents d ON d.id=memory_fts.document_id AND d.version=memory_fts.version
		WHERE memory_fts MATCH ? AND memory_fts.record_kind='document' AND d.status='active'
		  AND (COALESCE(d.valid_from,'')='' OR d.valid_from<=?)
		  AND (COALESCE(d.valid_until,'')='' OR d.valid_until>=?)` + filterSQL + `
		ORDER BY rank ASC LIMIT ?`
	args := []any{match, today, today}
	args = append(args, filterArgs...)
	args = append(args, 120)
	rows, err := s.store.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byDoc := map[string]*searchCandidate{}
	var order []string
	for rows.Next() {
		var sec string
		var start, end int
		var rank float64
		var d model.Document
		var tags, links, sources, app string
		if err := rows.Scan(&sec, &start, &end, &rank,
			&d.ID, &d.Path, &d.Title, &d.Summary, &d.Type, &tags, &links, &sources, &d.Visibility, &d.Status,
			&d.ContentHash, &d.CharCount, &d.Version, &d.CreatedAt, &d.UpdatedAt, &d.VerifiedAt, &app, &d.ValidFrom, &d.ValidUntil, &d.DeletedAt); err != nil {
			return nil, err
		}
		// Ordered by best section first.
		if byDoc[d.ID] != nil {
			continue
		}
		_ = json.Unmarshal([]byte(tags), &d.Tags)
		_ = json.Unmarshal([]byte(links), &d.Links)
		_ = json.Unmarshal([]byte(sources), &d.Sources)
		_ = json.Unmarshal([]byte(app), &d.Applicability)
		byDoc[d.ID] = &searchCandidate{doc: d, bestRank: rank, result: model.SearchResult{Section: sec, CharStart: start, CharEnd: end}}
		order = append(order, d.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if encoded != nil {
		if v := <-encoded; v != nil {
			order = s.fuseSearch(v, req, today, byDoc, order)
		}
	}
	results := make([]model.SearchResult, 0, len(order))
	for _, id := range order {
		if len(results) >= limit {
			break
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		c := byDoc[id]
		if encoded != nil {
			current, err := s.GetDocument(ctx, id)
			if err != nil || current.Status != "active" || current.Version != c.doc.Version || current.ContentHash != c.doc.ContentHash {
				continue
			}
		}
		body, err := s.verifyDocumentFile(&c.doc, true)
		if err != nil {
			// A drifted document is hidden and marked pending_review instead
			// of returning snippets from a file that no longer matches the
			// indexed version.
			continue
		}
		snippetBody := body
		if strings.HasPrefix(c.result.Section, "附件：") && (c.semanticPart == nil || c.semanticPart.attachment != "") {
			snippetBody = ""
			name := strings.TrimPrefix(c.result.Section, "附件：")
			if atts, err := listAttachmentsTx(s.store.DB, c.doc.ID); err == nil {
				for _, att := range atts {
					if att.OriginalName != name || (c.semanticPart != nil && att.ID != c.semanticPart.attachment) {
						continue
					}
					c.result.AttachmentID = att.ID
					c.result.AttachmentName = att.OriginalName
					if att.ExtractionStatus == "available" && att.ExtractedTextPath != "" {
						snippetBody, _ = s.extractedText(att)
					}
					break
				}
			}
			if c.result.AttachmentID == "" || snippetBody == "" {
				continue
			}
		}
		var snippet string
		if p := c.semanticPart; p != nil {
			r := []rune(snippetBody)
			if p.start < 0 || p.end > len(r) || p.end <= p.start {
				continue
			}
			snippet = tokenizer.Snippet(string(r[p.start:p.end]), terms, 180)
		} else {
			snippet = snippetForSection(c.doc, snippetBody, c.result.Section, terms)
		}
		sources := make([]model.Source, 0, len(c.doc.Sources))
		for _, src := range c.doc.Sources {
			src.Excerpt = ""
			sources = append(sources, src)
		}
		c.result.DocumentID = c.doc.ID
		c.result.RecordType = "document"
		c.result.Title = c.doc.Title
		c.result.Summary = c.doc.Summary
		c.result.Type = c.doc.Type
		c.result.Tags = c.doc.Tags
		c.result.Version = c.doc.Version
		c.result.CharCount = c.doc.CharCount
		c.result.VerifiedAt = c.doc.VerifiedAt
		c.result.Applicability = c.doc.Applicability
		c.result.ValidFrom = c.doc.ValidFrom
		c.result.ValidUntil = c.doc.ValidUntil
		c.result.Snippet = snippet
		c.result.Sources = sources
		c.result.Score = c.bestRank
		results = append(results, c.result)
	}
	return results, nil
}

func snippetForSection(doc model.Document, body, section string, terms []string) string {
	if strings.HasPrefix(section, "附件：") {
		return tokenizer.Snippet(body, terms, 180)
	}
	for _, sec := range markdown.Parse(body) {
		if sec.Title == section {
			text := sec.DirectBody
			if strings.TrimSpace(text) == "" {
				text = sec.SubtreeRaw
			}
			if sn := tokenizer.Snippet(text, terms, 200); sn != "" {
				return sn
			}
		}
	}
	if section == "" {
		return tokenizer.Snippet(body, terms, 200)
	}
	return tokenizer.Snippet(body, terms, 200)
}

func (s *Service) searchTasks(match string, terms []string, limit int) ([]model.SearchResult, error) {
	query := `SELECT ` + ftsBM25 + ` AS rank, ` + taskCols + `
		FROM memory_fts JOIN memory_tasks t ON t.id=memory_fts.record_id
		WHERE memory_fts MATCH ? AND memory_fts.record_kind='task'
		  AND t.kind='submit' AND t.status IN ('queued','running','waiting_for_source')
		  AND NOT EXISTS(SELECT 1 FROM documents d WHERE d.id=t.target_document_id AND d.status IN ('pending_review','deleted'))
		ORDER BY rank ASC LIMIT ?`
	rows, err := s.store.DB.Query(query, match, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.SearchResult
	for rows.Next() {
		var rank float64
		var t model.Task
		var attachments, results, uncertainties, fileOps, plan []byte
		if err := rows.Scan(&rank, &t.ID, &t.RequestKey, &t.Kind, &t.Status, &t.Priority, &t.Content, &t.Hint, &t.CallerID,
			&t.SourceClient, &t.SourceSessionID, &t.SourceMessageID, &t.SourceBoundary, &t.TargetDocumentID,
			&t.RequestedVisibility, &attachments, &t.Attempts, &t.LeaseUntil, &t.LeaseOwner, &results,
			&t.ResultSummary, &uncertainties, &fileOps, &plan, &t.Error, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		snippet := tokenizer.Snippet(t.Content+"\n"+t.Hint, terms, 200)
		out = append(out, model.SearchResult{
			TaskID: t.ID, RecordType: "pending_submission", Pending: true, TaskStatus: t.Status,
			Title: "待整理提交", Summary: t.Hint, Snippet: snippet, Score: rank,
		})
	}
	return out, rows.Err()
}

func (s *Service) searchHistorical(match string, terms []string, req model.SearchRequest, asOf string, limit int) ([]model.SearchResult, error) {
	filterSQL, filterArgs := buildDocumentFilter(req, `json_extract(r.metadata_json,'$.tags')`, `json_extract(r.metadata_json,'$.type')`, 0)
	query := `SELECT memory_fts.record_id, ` + ftsBM25 + ` AS rank, memory_fts.section, r.snapshot_path, r.metadata_json, r.new_version
		FROM memory_fts
		JOIN revisions r ON r.id=memory_fts.record_id AND r.document_id=memory_fts.document_id
		JOIN documents d ON d.id=r.document_id
		WHERE memory_fts MATCH ? AND memory_fts.record_kind='revision'
		  AND d.status IN ('active','archived')
		  AND r.new_version=(SELECT max(v.new_version) FROM revisions v WHERE v.document_id=r.document_id
		    AND COALESCE(NULLIF(json_extract(v.metadata_json,'$.valid_from'),''),substr(v.created_at,1,10))<=?)
		  AND (COALESCE(memory_fts.valid_until,'')='' OR memory_fts.valid_until>=?)` + filterSQL + `
		ORDER BY rank ASC LIMIT ?`
	args := []any{match, asOf, asOf}
	args = append(args, filterArgs...)
	args = append(args, limit*12)
	rows, err := s.store.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type cand struct {
		revID    string
		version  int
		rank     float64
		section  string
		snapshot string
		meta     []byte
	}
	byDoc := map[string]*cand{}
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.revID, &c.rank, &c.section, &c.snapshot, &c.meta, &c.version); err != nil {
			return nil, err
		}
		var d model.Document
		if err := json.Unmarshal(c.meta, &d); err != nil {
			continue
		}
		existing, ok := byDoc[d.ID]
		if !ok || c.version > existing.version || (c.version == existing.version && c.rank < existing.rank) {
			cc := c
			byDoc[d.ID] = &cc
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	type item struct {
		d *cand
		r model.SearchResult
	}
	var items []item
	for _, c := range byDoc {
		var d model.Document
		if err := json.Unmarshal(c.meta, &d); err != nil {
			continue
		}
		body, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(c.snapshot)))
		if err != nil {
			continue
		}
		res := model.SearchResult{
			DocumentID: d.ID, RevisionID: c.revID, RecordType: "revision", Title: d.Title, Summary: d.Summary,
			Type: d.Type, Tags: d.Tags, Version: c.version, VerifiedAt: d.VerifiedAt, Applicability: d.Applicability,
			ValidFrom: d.ValidFrom, ValidUntil: d.ValidUntil, Section: c.section, CharCount: d.CharCount,
			Snippet: snippetForSection(d, string(body), c.section, terms), Sources: d.Sources, Score: c.rank,
		}
		items = append(items, item{d: c, r: res})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].r.Score < items[j].r.Score })
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]model.SearchResult, 0, len(items))
	for _, it := range items {
		out = append(out, it.r)
	}
	return out, nil
}

func (s *Service) DocumentHistory(ctx context.Context, docID string) ([]model.Revision, error) {
	revs, err := store.ListDocumentRevisions(s.store.DB, docID)
	if err != nil {
		return nil, err
	}
	return revs, nil
}

// ReadRevision returns a historical revision snapshot for the internal memory
// manager. Restoring a version is done by submitting a normal update with a
// new base_version, so history is never rewritten in place.
func (s *Service) ReadRevision(ctx context.Context, docID string, version int, section string) (model.ReadResult, error) {
	if strings.TrimSpace(docID) == "" || version <= 0 {
		return model.ReadResult{}, fmt.Errorf("%w: document_id and positive version are required", ErrInvalid)
	}
	rev, err := store.GetRevision(s.store.DB, docID, version)
	if err == store.ErrNotFound {
		return model.ReadResult{}, ErrNotFound
	}
	if err != nil {
		return model.ReadResult{}, err
	}
	var d model.Document
	if err := json.Unmarshal(rev.MetadataJSON, &d); err != nil {
		return model.ReadResult{}, fmt.Errorf("decode revision metadata: %w", err)
	}
	if d.ID == "" {
		d.ID = docID
	}
	if d.Version == 0 {
		d.Version = rev.NewVersion
	}
	abs, err := s.safeDataPath(rev.SnapshotPath)
	if err != nil {
		return model.ReadResult{}, err
	}
	snapshot, err := os.ReadFile(abs)
	if err != nil {
		return model.ReadResult{}, fmt.Errorf("%w: revision snapshot unavailable", ErrNotFound)
	}
	if rev.AfterHash != "" && sha256Hex(snapshot) != rev.AfterHash {
		return model.ReadResult{}, fmt.Errorf("%w: revision snapshot hash mismatch", ErrFileDrift)
	}
	body := string(snapshot)
	if strings.TrimSpace(section) != "" {
		sec, ok := markdown.FindSection(body, section)
		if !ok {
			return model.ReadResult{}, fmt.Errorf("%w: section %q not found in revision", ErrInvalid, section)
		}
		body = sec.SubtreeRaw
	}
	logging.FromContext(logging.WithDocumentID(ctx, docID), "service.query").Info("historical revision read", "event", "revision_read",
		"version", version, "has_section_filter", strings.TrimSpace(section) != "")
	return model.ReadResult{Document: d, Body: body}, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

var _ = sql.ErrNoRows
