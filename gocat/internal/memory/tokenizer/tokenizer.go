package tokenizer

import (
	"fmt"
	"strings"
	"unicode"
)

// Tokens produces deterministic search tokens for text. Han runs are expanded
// into the original run, all characters and overlapping bigrams so that
// unicode61 (which does not segment Chinese words) can match short words and
// names. Latin words, numbers, acronyms and model identifiers are retained.
func Tokens(text string) []string {
	var out []string
	var han []rune
	var word []rune
	flushWord := func() {
		if len(word) == 0 {
			return
		}
		raw := strings.ToLower(string(word))
		out = append(out, raw)
		// Keep identifier sub-parts searchable when punctuation was included.
		if strings.ContainsAny(raw, "-_./+") {
			for _, p := range strings.FieldsFunc(raw, func(r rune) bool {
				return !(unicode.IsLetter(r) || unicode.IsDigit(r))
			}) {
				if p != "" && p != raw {
					out = append(out, p)
				}
			}
		}
		word = word[:0]
	}
	flushHan := func() {
		if len(han) == 0 {
			return
		}
		run := string(han)
		out = append(out, run)
		for _, r := range han {
			out = append(out, string(r))
		}
		for i := 0; i+1 < len(han); i++ {
			out = append(out, string(han[i:i+2]))
		}
		han = han[:0]
	}
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("_-./+", r):
			flushHan()
			word = append(word, r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

// IndexText returns a space-separated token stream suitable for FTS5.
func IndexText(text string) string {
	return strings.Join(Tokens(text), " ")
}

// QueryTerms returns deduplicated terms in document order. For Han runs longer
// than one character, overlapping bigrams are used and single characters are
// not emitted, reducing noise. The whole short run is kept for exact matches.
func QueryTerms(query string) []string {
	raw := Tokens(query)
	seen := map[string]struct{}{}
	var out []string
	add := func(s string) {
		if s == "" {
			return
		}
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	// Identify single-Han tokens to avoid including them when they are already
	// part of a longer Han run. Tokens() emits full run followed by chars/bigrams,
	// so we can approximate by filtering one-rune Han tokens unless the entire
	// query is one rune.
	singleHan := []rune(query)
	onlySingleHan := len(singleHan) == 1 && unicode.Is(unicode.Han, singleHan[0])
	for _, t := range raw {
		r := []rune(t)
		if len(r) == 1 && unicode.Is(unicode.Han, r[0]) && !onlySingleHan {
			continue
		}
		// An original long Han sentence is unlikely to appear verbatim in a
		// section; bigrams already cover it. Keep runs up to 8 characters.
		if len(r) > 8 && allHan(r) {
			continue
		}
		add(t)
	}
	return out
}

// MatchExpression builds an FTS5 MATCH expression from natural language. All
// terms are quoted to avoid FTS operators in user input, and joined with OR so
// BM25 can rank documents matching more terms higher.
func MatchExpression(query string) (string, []string) {
	terms := QueryTerms(query)
	if len(terms) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(terms))
	for _, t := range terms {
		parts = append(parts, `"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
	}
	return strings.Join(parts, " OR "), terms
}

// Snippet extracts a short context window around the earliest matching term.
func Snippet(text string, terms []string, width int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if width <= 0 {
		width = 180
	}
	runes := []rune(text)
	lower := []rune(strings.ToLower(text))
	best := -1
	bestLen := 0
	for _, term := range terms {
		tr := []rune(strings.ToLower(term))
		if len(tr) == 0 || len(tr) > len(runes) {
			continue
		}
		for i := 0; i+len(tr) <= len(lower); i++ {
			match := true
			for j := range tr {
				if lower[i+j] != tr[j] {
					match = false
					break
				}
			}
			if match {
				if best == -1 || i < best || (i == best && len(tr) > bestLen) {
					best = i
					bestLen = len(tr)
				}
				break
			}
		}
	}
	if best == -1 {
		best = 0
	}
	start := best - width/3
	if start < 0 {
		start = 0
	}
	end := start + width
	if end > len(runes) {
		end = len(runes)
		start = end - width
		if start < 0 {
			start = 0
		}
	}
	prefix := ""
	if start > 0 {
		prefix = "…"
	}
	suffix := ""
	if end < len(runes) {
		suffix = "…"
	}
	s := string(runes[start:end])
	s = strings.Join(strings.Fields(s), " ")
	return fmt.Sprintf("%s%s%s", prefix, s, suffix)
}

func allHan(r []rune) bool {
	for _, x := range r {
		if !unicode.Is(unicode.Han, x) {
			return false
		}
	}
	return len(r) > 0
}
