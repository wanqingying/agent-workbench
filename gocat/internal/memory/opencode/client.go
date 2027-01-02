package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/service"
)

type Client struct {
	BaseURL     string
	Username    string
	Password    string
	HTTP        *http.Client
	managerDirs [2]string
}

func NewCenterClient(cfg config.Config) *Client {
	c := NewClient(cfg.OpenCodeURL, cfg.OpenCodeUsername, cfg.OpenCodePassword)
	c.managerDirs = [2]string{cfg.OpenCodeWorkDir, cfg.IncrementWorkDir()}
	return c
}

func NewClient(baseURL, username, password string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"), Username: username, Password: password,
		HTTP: &http.Client{Timeout: 30 * time.Second},
	}
}

type Session struct {
	ParentID string         `json:"parentID"`
	Fork     any            `json:"fork"`
	Metadata map[string]any `json:"metadata"`
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Agent    string         `json:"agent"`
	Location struct {
		Directory string `json:"directory"`
	} `json:"location"`
	Time struct {
		Created  int64 `json:"created"`
		Updated  int64 `json:"updated"`
		Busy     int64 `json:"busy"`
		Idle     int64 `json:"idle"`
		Archived int64 `json:"archived"`
	} `json:"time"`
	Outcome string `json:"outcome"`
}

func (c *Client) do(ctx context.Context, method, path string, body any, expect int) ([]byte, error) {
	logger := logging.FromContext(ctx, "opencode.client")
	endpoint := path
	if idx := strings.IndexByte(endpoint, '?'); idx >= 0 {
		endpoint = endpoint[:idx]
	}
	if strings.HasPrefix(endpoint, "/api/experimental/session/") {
		endpoint = "/api/experimental/session/{id}/wait"
	} else if strings.HasPrefix(endpoint, "/api/session/") {
		switch {
		case strings.HasSuffix(endpoint, "/message"):
			endpoint = "/api/session/{id}/message"
		case strings.HasSuffix(endpoint, "/prompt"):
			endpoint = "/api/session/{id}/prompt"
		default:
			endpoint = "/api/session/{id}"
		}
	}
	logger.Debug("opencode request started", "event", "opencode_request_started", "method", method, "endpoint", endpoint)
	start := time.Now()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Username != "" || c.Password != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		logger.Warn("opencode request failed", "event", "opencode_request_failed", "method", method, "endpoint", endpoint,
			"duration_ms", time.Since(start).Milliseconds(), "error_kind", service.ErrorKind(err))
		return nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if expect > 0 && resp.StatusCode != expect {
		msg := strings.TrimSpace(string(b))
		if len(msg) > 800 {
			msg = msg[:800] + "…"
		}
		logger.Warn("opencode request rejected", "event", "opencode_request_failed", "method", method, "endpoint", endpoint,
			"status", resp.StatusCode, "expected_status", expect, "duration_ms", time.Since(start).Milliseconds())
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("opencode %s %s: HTTP 404: %w", method, path, service.ErrNotFound)
		}
		return nil, fmt.Errorf("opencode %s %s: HTTP %d: %s", method, path, resp.StatusCode, msg)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(b))
		if len(msg) > 800 {
			msg = msg[:800] + "…"
		}
		logger.Warn("opencode request rejected", "event", "opencode_request_failed", "method", method, "endpoint", endpoint,
			"status", resp.StatusCode, "duration_ms", time.Since(start).Milliseconds())
		return nil, fmt.Errorf("opencode %s %s: HTTP %d: %s", method, path, resp.StatusCode, msg)
	}
	logger.Debug("opencode request completed", "event", "opencode_request_completed", "method", method, "endpoint", endpoint,
		"status", resp.StatusCode, "duration_ms", time.Since(start).Milliseconds())
	return b, nil
}

func (c *Client) CreateSession(ctx context.Context, title, agent, directory string) (Session, error) {
	body := map[string]any{"title": title, "agent": agent, "location": map[string]any{"directory": directory}}
	b, err := c.do(ctx, http.MethodPost, "/api/session", body, http.StatusOK)
	if err != nil {
		return Session{}, err
	}
	var env struct {
		Data Session `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err == nil && env.Data.ID != "" {
		return env.Data, nil
	}
	var direct Session
	if err := json.Unmarshal(b, &direct); err != nil {
		return Session{}, err
	}
	return direct, nil
}

func (c *Client) GetSession(ctx context.Context, sessionID string) (Session, error) {
	b, err := c.do(ctx, http.MethodGet, "/api/session/"+url.PathEscape(sessionID), nil, http.StatusOK)
	if err != nil {
		return Session{}, err
	}
	var env struct {
		Data Session `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err == nil && env.Data.ID != "" {
		return env.Data, nil
	}
	var direct Session
	if err := json.Unmarshal(b, &direct); err != nil {
		return Session{}, err
	}
	return direct, nil
}

func (c *Client) Prompt(ctx context.Context, sessionID, text string) error {
	_, err := c.do(ctx, http.MethodPost, "/api/session/"+url.PathEscape(sessionID)+"/prompt", map[string]any{"text": text}, http.StatusOK)
	return err
}

func (c *Client) Wait(ctx context.Context, sessionID string) error {
	// /wait is a long poll: it may block while the manager reads several source
	// history pages. Do not apply the short request timeout used by normal API
	// calls; runCtx passed by the worker controls the overall deadline.
	clone := *c
	if c.HTTP != nil {
		hc := *c.HTTP
		hc.Timeout = 0
		clone.HTTP = &hc
	}
	_, err := clone.do(ctx, http.MethodPost, "/api/experimental/session/"+url.PathEscape(sessionID)+"/wait", nil, http.StatusNoContent)
	return err
}

type messagePage struct {
	Data   []map[string]any `json:"data"`
	Cursor struct {
		Previous *string `json:"previous"`
		Next     *string `json:"next"`
	} `json:"cursor"`
}

func (c *Client) listMessagesRaw(ctx context.Context, sessionID, cursor, order string, limit int) (messagePage, error) {
	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	if cursor != "" {
		// OpenCode rejects a cursor combined with order; the cursor token
		// already encodes the direction/order of the originating request.
		q.Set("cursor", cursor)
	} else if order != "" {
		q.Set("order", order)
	}
	b, err := c.do(ctx, http.MethodGet, "/api/session/"+url.PathEscape(sessionID)+"/message?"+q.Encode(), nil, http.StatusOK)
	if err != nil {
		return messagePage{}, err
	}
	var page messagePage
	if err := json.Unmarshal(b, &page); err != nil {
		return messagePage{}, err
	}
	return page, nil
}

// ReadSession implements service.SourceReader. By default it walks backward
// from the newest source-session messages until the submission boundary, then
// returns the newest page at or before that boundary in chronological order.
// A non-empty cursor continues into older pages returned by next_cursor.
func (c *Client) ReadSession(ctx context.Context, sessionID, boundary, cursor string, limit int) (map[string]any, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	logger := logging.FromContext(ctx, "opencode.client")
	var out []map[string]any
	hasMore := false
	next := ""

	if cursor != "" {
		page, err := c.listMessagesRaw(ctx, sessionID, cursor, "", limit)
		if err != nil {
			return nil, err
		}
		out = append(out, sanitizeMessages(page.Data)...)
		hasMore = page.Cursor.Next != nil && *page.Cursor.Next != ""
		if hasMore {
			next = *page.Cursor.Next
		}
	} else {
		boundaryReached := boundary == ""
		pageCursor := ""
		seenCursors := map[string]bool{}
		for attempt := 0; attempt < 200; attempt++ {
			page, err := c.listMessagesRaw(ctx, sessionID, pageCursor, "desc", limit)
			if err != nil {
				return nil, err
			}
			if boundaryReached {
				out = append(out, sanitizeMessages(page.Data)...)
			} else {
				start := -1
				for i, raw := range page.Data {
					if id, _ := raw["id"].(string); id == boundary {
						start = i
						break
					}
				}
				if start >= 0 {
					boundaryReached = true
					out = append(out, sanitizeMessages(page.Data[start:])...)
				}
			}
			nextPage := ""
			if page.Cursor.Next != nil && *page.Cursor.Next != "" {
				nextPage = *page.Cursor.Next
			}
			if boundaryReached {
				hasMore = nextPage != ""
				next = nextPage
				break
			}
			if nextPage == "" {
				logger.Warn("source boundary not found", "event", "source_boundary_not_found",
					"session_id", sessionID, "boundary", boundary)
				return nil, fmt.Errorf("source boundary %q not found in session %s", boundary, sessionID)
			}
			if nextPage == pageCursor || seenCursors[nextPage] {
				return nil, fmt.Errorf("source history pagination loop in session %s", sessionID)
			}
			seenCursors[nextPage] = true
			pageCursor = nextPage
		}
		if !boundaryReached {
			return nil, fmt.Errorf("source boundary %q not found in session %s", boundary, sessionID)
		}
	}
	// Collected pages are newest-first; reverse them so the manager reads the
	// evidence in natural chronological order.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	logger.Debug("source page read", "event", "source_page_read",
		"session_id", sessionID, "boundary", boundary, "messages", len(out),
		"has_more", hasMore, "continued", cursor != "")
	return map[string]any{
		"session_id": sessionID, "boundary": boundary, "messages": out,
		"has_more": hasMore, "next_cursor": next, "order": "oldest_to_newest",
		"scope": "latest_before_boundary",
	}, nil
}

var urlPattern = regexp.MustCompile("https?://[^\\s<>\"'`，。；：！？、（）【】「」『』《》]+")

const maxMessageLinks = 20

func sanitizeMessages(raws []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(raws))
	// Pages arrive newest first. Only an idle marker or a user turn
	// following a known idle proves a turn did not straddle a switch.
	var lastIdle int64
	for i := len(raws) - 1; i >= 0; i-- {
		if raws[i]["type"] == "idle" {
			lastIdle = int64FromTime(raws[i]["time"])
		}
		if lastIdle != 0 {
			raws[i]["previous_idle"] = lastIdle
		}
	}
	for _, raw := range raws {
		id, _ := raw["id"].(string)
		typ, _ := raw["type"].(string)
		created := int64FromTime(raw["time"])
		text := service.SanitizeEvidence(extractMessageText(raw))
		links, truncated := extractMessageLinks(text)
		if strings.TrimSpace(text) == "" && len(links) == 0 {
			continue
		}
		item := map[string]any{"id": id, "type": typ, "created_at": created, "text": text}
		if prev, ok := raw["previous_idle"].(int64); ok {
			item["previous_idle"] = prev
		}
		if len(links) > 0 {
			item["links"] = links
			if truncated {
				item["links_truncated"] = true
			}
		}
		out = append(out, item)
	}
	return out
}

func extractMessageLinks(text string) ([]string, bool) {
	seen := map[string]struct{}{}
	links := make([]string, 0)
	truncated := false
	for _, raw := range urlPattern.FindAllString(text, -1) {
		u := strings.TrimRight(raw, ".,;:!?)]}>\\，。；：！？、）】」』")
		if u == "" {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		if len(links) >= maxMessageLinks {
			truncated = true
			continue
		}
		links = append(links, u)
	}
	return links, truncated
}

func (c *Client) LastAssistantText(ctx context.Context, sessionID string) string {
	page, err := c.listMessagesRaw(ctx, sessionID, "", "desc", 8)
	if err != nil {
		return ""
	}
	for _, raw := range page.Data {
		if typ, _ := raw["type"].(string); typ == "assistant" {
			t := extractMessageText(raw)
			if strings.TrimSpace(t) != "" {
				if len(t) > 600 {
					t = t[:600] + "…"
				}
				return t
			}
		}
	}
	return ""
}

func int64FromTime(v any) int64 {
	m, ok := v.(map[string]any)
	if !ok {
		return 0
	}
	switch n := m["created"].(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case json.Number:
		i, _ := n.Int64()
		return i
	}
	return 0
}

func extractMessageText(raw map[string]any) string {
	typ, _ := raw["type"].(string)
	switch typ {
	case "user", "system", "synthetic", "skill":
		if s, ok := raw["text"].(string); ok {
			return s
		}
	case "assistant":
		var sb strings.Builder
		if arr, ok := raw["content"].([]any); ok {
			for _, item := range arr {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				it, _ := m["type"].(string)
				switch it {
				case "text":
					if s, _ := m["text"].(string); s != "" {
						sb.WriteString(s)
						sb.WriteString("\n")
					}
				case "tool":
					name, _ := m["name"].(string)
					if sensitiveTool(name, m["state"]) {
						continue
					}
					sb.WriteString("[工具调用] ")
					sb.WriteString(name)
					if st, ok := m["state"].(map[string]any); ok {
						if status, _ := st["status"].(string); status != "" {
							sb.WriteString(" status=")
							sb.WriteString(status)
						}
						if input, ok := st["input"]; ok {
							if b, err := json.Marshal(input); err == nil {
								sb.WriteString(" input=")
								sb.WriteString(truncate(string(b), 2000))
							}
						}
						if content, ok := st["content"].([]any); ok {
							var parts []string
							for _, c := range content {
								if cm, ok := c.(map[string]any); ok {
									if txt, ok := cm["text"].(string); ok {
										parts = append(parts, txt)
									} else if rawJSON, err := json.Marshal(cm); err == nil {
										parts = append(parts, string(rawJSON))
									}
								}
							}
							if len(parts) > 0 {
								sb.WriteString("\n[工具输出] ")
								sb.WriteString(truncate(strings.Join(parts, "\n"), 8000))
							}
						}
					}
					sb.WriteString("\n")
				}
			}
		}
		return strings.TrimSpace(sb.String())
	case "shell":
		var sb strings.Builder
		if cmd, _ := raw["command"].(string); cmd != "" {
			sb.WriteString("$ ")
			sb.WriteString(cmd)
			sb.WriteString("\n")
		}
		if out, ok := raw["output"].(map[string]any); ok {
			if txt, _ := out["output"].(string); txt != "" {
				sb.WriteString(truncate(txt, 8000))
			}
		}
		return strings.TrimSpace(sb.String())
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n…[截断]"
}
