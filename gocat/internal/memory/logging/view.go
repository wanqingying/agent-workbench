package logging

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Filter struct {
	MinLevel   string
	TaskID     string
	DocumentID string
	RequestID  string
	SessionID  string
	Component  string
	JSON       bool
	Event      string
	Grep       string
	Since      time.Time
}

type Record struct {
	Time      time.Time
	RawTS     string
	Level     string
	Message   string
	Event     string
	Component string
	Fields    map[string]any
}

func ParseRecord(line []byte) (Record, error) {
	var all map[string]any
	if err := json.Unmarshal(line, &all); err != nil {
		return Record{}, err
	}
	rec := Record{Fields: map[string]any{}}
	if s, ok := all["ts"].(string); ok {
		rec.RawTS = s
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			rec.Time = t
		}
	}
	if s, ok := all["level"].(string); ok {
		rec.Level = strings.ToLower(s)
	}
	if s, ok := all["msg"].(string); ok {
		rec.Message = s
	}
	if s, ok := all["event"].(string); ok {
		rec.Event = s
	}
	if s, ok := all["component"].(string); ok {
		rec.Component = s
	}
	for k, v := range all {
		switch k {
		case "ts", "level", "msg", "event", "component", "service":
			continue
		default:
			rec.Fields[k] = v
		}
	}
	return rec, nil
}

func (r Record) Matches(f Filter) bool {
	if f.MinLevel != "" && levelRank(r.Level) < levelRank(normalizeLevel(f.MinLevel)) {
		return false
	}
	if !f.Since.IsZero() && r.Time.Before(f.Since) {
		return false
	}
	if f.TaskID != "" && stringField(r.Fields["task_id"]) != f.TaskID {
		return false
	}
	if f.DocumentID != "" && stringField(r.Fields["document_id"]) != f.DocumentID {
		return false
	}
	if f.RequestID != "" && stringField(r.Fields["request_id"]) != f.RequestID {
		return false
	}
	if f.Event != "" && r.Event != f.Event {
		return false
	}
	if f.SessionID != "" && stringField(r.Fields["session_id"]) != f.SessionID {
		return false
	}
	if f.Component != "" && r.Component != f.Component {
		return false
	}
	return true
}

func FormatRecord(r Record) string {
	ts := r.RawTS
	if ts == "" && !r.Time.IsZero() {
		ts = r.Time.UTC().Format(time.RFC3339Nano)
	}
	var b strings.Builder
	b.WriteString(ts)
	b.WriteByte(' ')
	b.WriteString(strings.ToUpper(r.Level))
	if r.Component != "" {
		b.WriteString(" [")
		b.WriteString(r.Component)
		b.WriteByte(']')
	}
	if r.Event != "" {
		b.WriteString(" event=")
		b.WriteString(r.Event)
	}
	if r.Message != "" {
		b.WriteByte(' ')
		b.WriteString(r.Message)
	}
	keys := make([]string, 0, len(r.Fields))
	for k := range r.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteByte(' ')
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(formatFieldValue(r.Fields[k]))
	}
	return b.String()
}

func formatFieldValue(v any) string {
	if v == nil {
		return "null"
	}
	switch x := v.(type) {
	case string:
		if x == "" || strings.ContainsAny(x, " \t\r\n=\"") {
			return strconv.Quote(x)
		}
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}

func levelRank(level string) int {
	switch normalizeLevel(level) {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn":
		return 2
	case "error":
		return 3
	default:
		return 1
	}
}

func normalizeLevel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "warning":
		return "warn"
	default:
		return strings.ToLower(strings.TrimSpace(s))
	}
}

func stringField(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func NormalizeLevelForFilter(s string) string {
	return normalizeLevel(s)
}
