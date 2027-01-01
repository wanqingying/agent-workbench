package markdown

import (
	"strings"
	"unicode/utf8"
)

type Section struct {
	Index       int
	Level       int
	Title       string
	DirectBody  string
	SubtreeRaw  string
	StartRune   int
	EndRune     int
	DirectStart int
	DirectEnd   int
}

type heading struct {
	level      int
	title      string
	start      int // byte offset of heading line
	lineEnd    int // byte offset after heading line (including newline)
	nextStart  int
	levelIndex int
}

// Parse splits Markdown by ATX headings. Sections include a preamble with
// level 0 only when the document has text before its first heading.
func Parse(md string) []Section {
	lines := splitLinesKeepEnd(md)
	var headings []heading
	offset := 0
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if lvl, title, ok := parseHeading(trimmed); ok {
			headings = append(headings, heading{
				level:   lvl,
				title:   title,
				start:   offset,
				lineEnd: offset + len(line),
			})
		}
		offset += len(line)
	}
	var sections []Section
	firstHeading := len(md)
	if len(headings) > 0 {
		firstHeading = headings[0].start
	}
	preamble := strings.TrimSpace(md[:firstHeading])
	if preamble != "" {
		sections = append(sections, Section{
			Index:       0,
			Level:       0,
			Title:       "",
			DirectBody:  md[:firstHeading],
			SubtreeRaw:  md[:firstHeading],
			StartRune:   0,
			EndRune:     runeLen(md[:firstHeading]),
			DirectStart: 0,
			DirectEnd:   runeLen(md[:firstHeading]),
		})
	}
	for i := range headings {
		h := headings[i]
		next := len(md)
		if i+1 < len(headings) {
			next = headings[i+1].start
		}
		h.nextStart = next
		end := len(md)
		for j := i + 1; j < len(headings); j++ {
			if headings[j].level <= h.level {
				end = headings[j].start
				break
			}
		}
		direct := md[h.lineEnd:next]
		sections = append(sections, Section{
			Index:       len(sections),
			Level:       h.level,
			Title:       h.title,
			DirectBody:  direct,
			SubtreeRaw:  md[h.start:end],
			StartRune:   runeLen(md[:h.start]),
			EndRune:     runeLen(md[:end]),
			DirectStart: runeLen(md[:h.lineEnd]),
			DirectEnd:   runeLen(md[:next]),
		})
	}
	return sections
}

// FindSection returns the subtree for a heading matching title, case
// insensitively. An empty title means the whole document.
func FindSection(md, title string) (Section, bool) {
	if strings.TrimSpace(title) == "" {
		return Section{
			Index:      0,
			Level:      0,
			Title:      "",
			SubtreeRaw: md,
			DirectBody: md,
			EndRune:    runeLen(md),
			DirectEnd:  runeLen(md),
		}, true
	}
	want := strings.ToLower(strings.TrimSpace(title))
	for _, s := range Parse(md) {
		if strings.ToLower(strings.TrimSpace(s.Title)) == want {
			return s, true
		}
	}
	return Section{}, false
}

func parseHeading(line string) (int, string, bool) {
	line = strings.TrimSpace(line)
	i := 0
	for i < len(line) && i < 7 && line[i] == '#' {
		i++
	}
	if i == 0 || i > 6 {
		return 0, "", false
	}
	if i >= len(line) || (line[i] != ' ' && line[i] != '\t') {
		return 0, "", false
	}
	title := strings.TrimSpace(line[i:])
	title = strings.TrimSpace(strings.TrimRight(title, "#"))
	if title == "" {
		return 0, "", false
	}
	return i, title, true
}

func splitLinesKeepEnd(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }
