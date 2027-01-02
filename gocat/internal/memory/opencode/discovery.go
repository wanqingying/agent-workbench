package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
)

func (w *Worker) usage(ctx context.Context, id string, t model.Task) error {
	return w.client.RecordManagerUsage(ctx, id, t, w.svc.RecordUsage)
}
func (c *Client) RecordManagerUsage(ctx context.Context, id string, t model.Task, record func(string, map[string]service.Usage) error) error {
	page, err := c.listMessagesRaw(ctx, id, "", "desc", 50)
	if err != nil {
		return err
	}
	u := map[string]service.Usage{}
	for _, m := range page.Data {
		if m["type"] == "user" {
			text, _ := m["text"].(string)
			if !strings.Contains(text, t.ID) {
				return service.ErrConflict
			}
			if err := record(t.ID, u); err != nil {
				return err
			}
			var input, output int
			for _, v := range u {
				input += v.Input
				output += v.Output
			}
			logging.FromContext(logging.WithTaskID(ctx, t.ID), "worker").Info("模型用量已记录", "event", "task_usage", "attempt", t.Attempts, "input_tokens", input, "output_tokens", output, "total_tokens", input+output)
			return nil
		}
		tokens, ok := m["tokens"].(map[string]any)
		if !ok {
			continue
		}
		input, ok1 := tokens["input"].(float64)
		output, ok2 := tokens["output"].(float64)
		if !ok1 || !ok2 {
			continue
		}
		mod, _ := m["model"].(map[string]any)
		mid, _ := m["id"].(string)
		u[mid] = service.Usage{Day: time.UnixMilli(int64FromTime(m["time"])).UTC().Format("2006-01-02"), Model: fmt.Sprint(mod["providerID"], "/", mod["id"]), Input: int(input), Output: int(output), Tokens: int(input + output)}
	}
	return service.ErrUnavailable
}

func (w *Worker) Discover(ctx context.Context) {
	logger := logging.FromContext(ctx, "discovery")
	for ctx.Err() == nil {
		state := ""
		if err := w.scan(ctx, time.Now()); err != nil {
			state = "failed"
		}
		if ctx.Err() == nil {
			if e := w.svc.SetServiceState(ctx, "discovery_error", state); e != nil {
				logger.Warn("保存检查状态失败", "event", "discovery_state_failed", "error_kind", service.ErrorKind(e))
			}
		}
		sleepCtx(ctx, 5*time.Minute)
	}
}

func (w *Worker) scan(ctx context.Context, at time.Time) (scanErr error) {
	start := time.Now()
	var listed, checked, failed, queued int
	stage := "activation"
	defer func() {
		if ctx.Err() != nil {
			return
		}
		logger := logging.FromContext(ctx, "discovery").With("listed", listed, "checked", checked, "queued", queued, "failed", failed, "duration_ms", time.Since(start).Milliseconds())
		if scanErr != nil {
			logger.Warn("增量检查未完成", "event", "discovery_failed", "stage", stage, "error_kind", service.ErrorKind(scanErr))
		} else {
			logger.Info("增量检查完成", "event", "discovery_completed")
		}
	}()
	if _, err := w.svc.Activation(at); err != nil {
		return err
	}
	stage = "list"
	dir := w.cfg.ProactiveDirectory
	if dir == config.AllProjects {
		dir = ""
	}
	err := w.client.WalkSessions(ctx, dir, func(page []Session) error {
		listed += len(page)
		for _, s := range page {
			if !w.client.inScope(s, w.cfg.ProactiveDirectory) {
				continue
			}
			checked++
			outcome, err := w.svc.CheckSession(ctx, s.ID, s.Time.Updated, s.Time.Busy, s.Time.Idle, at)
			if err != nil {
				failed++
				logging.FromContext(ctx, "discovery").Warn("跳过异常会话", "event", "session_check_failed", "session_id", s.ID, "error_kind", service.ErrorKind(err))
			} else if outcome == "queued" {
				queued++
			} else {
				logging.FromContext(ctx, "discovery").Debug("本轮未创建任务", "event", "session_skipped", "session_id", s.ID, "reason", outcome)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if failed > 0 {
		stage = "session"
		return fmt.Errorf("%d sessions skipped", failed)
	}
	return nil
}
func (w *Worker) Trigger(ctx context.Context, id string) (service.TriggerResult, error) {
	if !w.cfg.WorkerEnabled || w.cfg.ProactiveDirectory == "" {
		return service.TriggerResult{Outcome: "discovery_disabled"}, nil
	}
	s, err := w.client.GetSession(ctx, id)
	if err != nil {
		return service.TriggerResult{}, err
	}
	if s.ID != id || !w.client.inScope(s, w.cfg.ProactiveDirectory) {
		return service.TriggerResult{Outcome: "out_of_scope"}, nil
	}
	return w.svc.TriggerSession(ctx, id, s.Time.Updated, s.Time.Busy, s.Time.Idle, time.Now())
}

func (c *Client) inScope(s Session, scope string) bool {
	if scope == config.AllProjects {
		scope = s.Location.Directory
		if !filepath.IsAbs(scope) || slices.Contains(c.managerDirs[:], filepath.Clean(scope)) {
			return false
		}
	}
	return scope != "" && eligible(s, scope)
}

func (c *Client) WalkSessions(ctx context.Context, dir string, visit func([]Session) error) error {
	q := url.Values{"directory": {dir}, "limit": {"100"}, "order": {"desc"}}
	if dir == "" {
		q.Del("directory")
	}
	seen := map[string]bool{}
	for {

		raw, err := c.do(ctx, http.MethodGet, "/api/session?"+q.Encode(), nil, 200)
		if err != nil {
			return err
		}
		var page struct {
			Data   []Session
			Cursor struct{ Next string }
		}

		if err = json.Unmarshal(raw, &page); err != nil {
			return err
		}
		if err = visit(page.Data); err != nil {
			return err
		}
		next := page.Cursor.Next
		if next == "" {
			return nil
		}
		if seen[next] {

			return fmt.Errorf("session pagination loop")
		}
		seen[next] = true
		q = url.Values{"cursor": {next}, "limit": {"100"}}
	}
}
func eligible(s Session, dir string) bool {
	if s.ID == "" || s.Location.Directory != dir || s.Agent != "build" || s.ParentID != "" || s.Fork != nil {
		return false
	}
	for key := range s.Metadata {
		switch key {
		case "openchamber", "permissions":
		default:
			return false
		}
	}
	return true
}

func sensitiveTool(name string, state any) bool {
	lower := strings.ToLower(name)
	for _, k := range []string{"secret", "password", "credential", "bitwarden", "memory_", "ctx_", "session_search", "search_sessions"} {
		if strings.Contains(lower, k) {
			return true
		}
	}
	if name == "execute" {
		raw, _ := json.Marshal(state)
		text := strings.ToLower(string(raw))
		for _, k := range []string{"secret", "password", "credential", "bitwarden", "memory_", "session_search", "search_sessions"} {
			if strings.Contains(text, k) {
				return true
			}
		}
	}
	return false
}
func evidence(raw map[string]any) ([]service.Evidence, error) {
	id, _ := raw["id"].(string)
	kind, _ := raw["type"].(string)
	m := service.Evidence{ID: id, Type: kind, Created: int64FromTime(raw["time"])}
	switch kind {
	case "user":
		text, _ := raw["text"].(string)
		m.Text = service.SanitizeEvidence(text)
		files, _ := raw["files"].([]any)
		for _, f := range files {
			file, _ := f.(map[string]any)
			name, _ := file["filename"].(string)
			m.Files = append(m.Files, service.SanitizeEvidence(name)+"（仅元数据）")
		}
	case "assistant":
		tm, _ := raw["time"].(map[string]any)
		if tm["completed"] == nil {
			return nil, fmt.Errorf("incomplete assistant message")
		}
		parts, _ := raw["content"].([]any)
		for _, v := range parts {
			p, _ := v.(map[string]any)
			switch p["type"] {
			case "text":
				text, _ := p["text"].(string)
				m.Text += text + "\n"
			case "tool":
				state, _ := p["state"].(map[string]any)
				status, _ := state["status"].(string)
				if status != "completed" && status != "error" {
					return nil, fmt.Errorf("incomplete tool")
				}
				name, _ := p["name"].(string)
				if sensitiveTool(name, state) {
					continue
				}
				call, _ := p["id"].(string)
				var detail strings.Builder
				parts, _ := state["content"].([]any)
				for _, part := range parts {
					obj, _ := part.(map[string]any)
					if text, ok := obj["text"].(string); ok {
						detail.WriteString(text)
						detail.WriteByte('\n')
					}
				}
				if msg, ok := state["error"].(string); ok {
					detail.WriteString(msg)
				}
				m.Tools = append(m.Tools, service.ToolEvidence{ID: call, Name: name, Status: status, Detail: service.SanitizeEvidence(detail.String())})
			}
		}
		m.Text = service.SanitizeEvidence(m.Text)
	default:
		return nil, nil
	}
	if m.Text == "" && len(m.Files) == 0 && len(m.Tools) == 0 {
		return nil, nil
	}
	// Split instead of truncating a long correction. Every part must be read.
	var out []service.Evidence
	text := []rune(m.Text)
	for len(text) > 3000 {
		m.Text = string(text[:3000])
		out = append(out, m)
		text = text[3000:]
		m.Files = nil
		m.Tools = nil
	}
	m.Text = string(text)
	return append(out, m), nil
}

func (c *Client) Turns(ctx context.Context, dir, id, after, boundary string, since int64) ([]service.Turn, error) {
	session, err := c.GetSession(ctx, id)
	if err != nil {
		return nil, err
	}
	if session.ID != id || !c.inScope(session, dir) {
		return nil, service.ErrForbidden
	}
	var raw []map[string]any
	cursor := ""
	seen := map[string]bool{}
	started := boundary == ""
	found := false
	for {
		page, err := c.listMessagesRaw(ctx, id, cursor, "desc", 25)
		if err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			mid, _ := m["id"].(string)
			at := int64FromTime(m["time"])
			if mid == "" || at == 0 || seen[mid] {
				return nil, fmt.Errorf("invalid or duplicate message")
			}
			seen[mid] = true
			if mid == after {
				found = true
				break
			}
			if after == "" && at < since {
				// Keep a sentinel for a turn already underway at activation.
				raw = append(raw, m)
				found = true
				break
			}
			if mid == boundary {
				started = true
			}
			if started {
				raw = append(raw, m)
			}
		}
		if found || page.Cursor.Next == nil || *page.Cursor.Next == "" {
			break
		}
		cursor = *page.Cursor.Next
		if seen["cursor:"+cursor] {
			return nil, fmt.Errorf("message pagination loop")
		}
		seen["cursor:"+cursor] = true
	}
	if !started || (after != "" && !found) {
		return nil, fmt.Errorf("missing increment boundary")
	}
	slices.Reverse(raw)
	var turns []service.Turn
	var t service.Turn
	var pending []map[string]any
	for _, m := range raw {
		at := int64FromTime(m["time"])
		if m["type"] != "idle" {
			if t.Start == 0 {
				t.Start = at
			}
			pending = append(pending, m)
			continue
		}
		if t.Start == 0 {
			t.Start = at
		}
		t.End = at
		t.Boundary = m["id"].(string)
		if t.Start >= since {
			for _, item := range pending {
				parts, err := evidence(item)
				if err != nil {
					return nil, err
				}
				t.Messages = append(t.Messages, parts...)
			}
		}
		if at >= since {
			turns = append(turns, t)
		}
		t = service.Turn{}
		pending = nil
	}
	return turns, nil
}

func (s Session) Eligible(dir string) bool { return eligible(s, dir) }
