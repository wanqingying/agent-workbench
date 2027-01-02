package service

import (
	"math"
	"sort"
	"strings"
	"unicode"

	"gocat/internal/memory/model"
	"gocat/internal/memory/tokenizer"
)

func similarity(a, b *vector) float64 {
	var dot float32
	for i, x := range a {
		dot += x * b[i]
	}
	return float64(dot)
}

// Keep distinctive mixed letter/number identifiers anchored in actual text.
// Short acronyms like 3D should not prevent cross-language retrieval.
func searchIdentifier(query string) string {
	for _, t := range tokenizer.QueryTerms(query) {
		if len(t) >= 6 && strings.IndexFunc(t, unicode.IsDigit) >= 0 &&
			strings.IndexFunc(t, unicode.IsLetter) >= 0 && !strings.ContainsAny(t, "./-+_") {
			return t
		}
	}
	return ""
}

func (s *Service) fuseSearch(q *vector, req model.SearchRequest, today string, lex map[string]*searchCandidate, order []string) []string {
	filter, args := buildDocumentFilter(req, "tags_json", "type", 0)
	docs, err := listDocumentsTx(s.store.DB, `SELECT `+documentCols+` FROM documents WHERE status='active'
		AND (COALESCE(valid_from,'')='' OR valid_from<=?)
		AND (COALESCE(valid_until,'')='' OR valid_until>=?)`+filter, append([]any{today, today}, args...)...)
	if err != nil {
		return order
	}
	var anchored map[string]bool
	if id := searchIdentifier(req.Query); id != "" {
		rows, err := s.store.DB.Query(`SELECT DISTINCT document_id FROM memory_fts WHERE record_kind='document' AND memory_fts MATCH ?`, `"`+id+`"`)
		if err != nil {
			return order
		}
		anchored = map[string]bool{}
		for rows.Next() {
			var key string
			if err = rows.Scan(&key); err != nil {
				rows.Close()
				return order
			}
			anchored[key] = true
		}
		if rows.Err() != nil {
			return order
		}
		rows.Close()
	}
	type hit struct {
		doc   model.Document
		part  *indexedPart
		score float64
	}
	var hits []hit
	var peak, total float64
	for _, d := range docs {
		if anchored != nil && !anchored[d.ID] {
			continue
		}
		raw, ok := s.semantic.docs.Load(d.ID)
		if !ok {
			continue
		}
		idx := raw.(*indexedDocument)
		if idx.version != d.Version || idx.hash != d.ContentHash || len(idx.parts) == 0 {
			continue
		}
		summary := similarity(q, idx.parts[0].v)
		best := -2.0
		var part *indexedPart
		for i := 1; i < len(idx.parts); i++ {
			p := &idx.parts[i]
			if x := similarity(q, p.v); x > best {
				best = x
				part = p
			}
		}
		score := summary
		if part != nil {
			score = 0.65*summary + 0.35*best
		}
		hits = append(hits, hit{d, part, score})
		total += score
		peak = max(peak, score)
	}
	if len(hits) == 0 && anchored == nil {
		return order
	}
	// Qwen cosine is not a confidence percentage. Reject weak semantic-only
	// matches and raise the bar when many unrelated documents score alike.
	floor := max(0.35, peak-0.14)
	if len(hits) >= 8 {
		floor = max(floor, total/float64(len(hits))+0.06)
	}
	query := strings.ToLower(strings.TrimSpace(req.Query))
	singleTerm := len(tokenizer.QueryTerms(query)) == 1
	accepted := make([]string, 0, len(order))
	seen := map[string]bool{}
	for _, h := range hits {
		d := h.doc
		c := lex[d.ID]
		if c != nil && (c.doc.Version != d.Version || c.doc.ContentHash != d.ContentHash) {
			c = nil
		}
		seen[d.ID] = true
		exact := strings.Contains(strings.ToLower(d.Title), query)
		strong := exact || anchored != nil || (c != nil && singleTerm)
		if !strong && h.score < floor && (c == nil || h.score < 0.30 || c.bestRank > -3) {
			continue
		}
		if c == nil {
			c = &searchCandidate{doc: d}
			lex[d.ID] = c
		}
		// A bounded BM25 bonus prevents a frequent two-character overlap
		// overwhelming a good translation. Lower scores still sort first.
		bonus := math.Min(0.04, -c.bestRank*0.002)
		if exact {
			bonus += 1
		}
		if h.part != nil && (c.bestRank == 0 || (!strong && h.score >= floor)) {
			p := h.part
			c.semanticPart = p
			c.result.Section, c.result.CharStart, c.result.CharEnd = p.section, p.start, p.end
		}
		// Never compare raw BM25 directly with the fused score: BM25 sums
		// across terms and can grow arbitrarily large for long questions.
		c.bestRank = -(10 + 30*(h.score-peak+bonus))
		accepted = append(accepted, d.ID)
	}
	// Newly committed documents are immediately searchable via FTS5.
	for _, id := range order {
		if !seen[id] && (anchored == nil || anchored[id]) {
			accepted = append(accepted, id)
		}
	}
	sort.Slice(accepted, func(i, j int) bool {
		a, b := lex[accepted[i]], lex[accepted[j]]
		if a.bestRank == b.bestRank {
			return a.doc.ID < b.doc.ID
		}
		return a.bestRank < b.bestRank
	})
	return accepted
}
