package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/config"
	"gocat/internal/memory/opencode"
	"gocat/internal/memory/service"
)

func TestIncrementThroughMCPAndFreshPluginSession(t *testing.T) {
	ctx := t.Context()
	at := time.Now().Add(-time.Hour)
	ms := at.UnixMilli()
	raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses_source" {
			w.Write([]byte(`{"data":{"id":"ses_source","agent":"build","location":{"directory":"/pilot"}}}`))
			return
		}
		if r.URL.Path != "/api/session/ses_source/message" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("cursor") == "older" {
			if r.URL.Query().Has("order") {
				t.Error("cursor and order together")
			}
			json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"id": "user", "time": map[string]int64{"created": ms + 1}, "type": "user", "text": "检查备份要试恢复并核对样本"},
				map[string]any{"id": "old", "time": map[string]int64{"created": ms - 1}, "type": "idle"},
			}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"cursor": map[string]string{"next": "older"}, "data": []any{
			map[string]any{"id": "running", "type": "user", "time": map[string]int64{"created": ms + 5}, "text": "尚未结束"},
			map[string]any{"id": "idle", "type": "idle", "time": map[string]int64{"created": ms + 4}},
			map[string]any{"id": "assistant", "type": "assistant", "time": map[string]int64{"created": ms + 2, "completed": ms + 3}, "content": []any{
				map[string]any{"type": "tool", "id": "skip", "name": "secret_read", "state": map[string]any{"status": "completed", "content": []any{map[string]string{"text": "绝密原值"}}}},
				map[string]any{"type": "tool", "id": "verify", "name": "shell", "state": map[string]any{"status": "completed", "content": []any{map[string]string{"text": "恢复核对一致 password=FakePass123"}}}},
			}},
		}})
	}))
	defer raw.Close()
	server, svc, cfg, _ := newTestAPI(t, func(c *config.Config) { c.ProactiveDirectory = "/pilot"; c.OpenCodeURL = raw.URL })
	svc.SourceReader = opencode.NewClient(raw.URL, "", "")
	if _, err := svc.Activation(at); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckSession(ctx, "ses_source", ms+4, ms, ms+4, time.Now()); err != nil {
		t.Fatal(err)
	}
	task, err := svc.ClaimTask(ctx, service.WorkerOwner, 900)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = server.internalTaskGet(ctx, TaskIDInput{task.ID}); err == nil {
		t.Fatal("shared connection admitted")
	}
	attempt, release := server.BindAttempt(task)
	defer release()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	transport := func(path, token string) *mcp.StreamableClientTransport {
		return &mcp.StreamableClientTransport{Endpoint: cfg.PublicURL + path, DisableStandaloneSSE: true, HTTPClient: &http.Client{Transport: authRoundTripper{token: token}}}
	}
	if bad, err := client.Connect(ctx, transport("/internal/mcp", cfg.IncrementToken()), nil); err == nil {
		bad.Close()
		t.Fatal("increment credential admitted to explicit endpoint")
	}
	sess, err := client.Connect(ctx, transport("/internal/increment", cfg.IncrementToken()), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	list, err := sess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name == "memory_purge_document" || tool.Name == "memory_undo" || tool.Name == "memory_attachment_read" {
			t.Fatal(tool.Name)
		}
	}
	call := func(tool string, args map[string]any, wantErr bool) string {
		t.Helper()
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: map[string]any{"attempt_id": attempt, "input": args}})
		if err != nil {
			t.Fatal(err)
		}
		text := mcpText(t, res)
		if res.IsError != wantErr {
			t.Fatalf("%s: %s", tool, text)
		}
		return text
	}
	call("memory_task_get", map[string]any{"task_id": "foreign"}, true)
	call("memory_task_get", map[string]any{"task_id": task.ID}, false)
	if err = svc.ReleaseTaskForRetry(ctx, task.ID, task.LeaseOwner, "retry"); err != nil {
		t.Fatal(err)
	}
	task, err = svc.ClaimTask(ctx, service.WorkerOwner, 900)
	if err != nil || task.Attempts != 2 {
		t.Fatal(err, task.Attempts)
	}
	next, done := server.BindAttempt(task)
	defer done()
	call("memory_task_get", map[string]any{"task_id": task.ID}, true)
	release()
	call("memory_docs_search", map[string]any{"query": "备份"}, true)
	attempt = next
	call("memory_tags", map[string]any{}, false)
	call("memory_task_get", map[string]any{"task_id": task.ID}, false)
	page := call("memory_source_read", map[string]any{"task_id": task.ID}, false)
	if strings.Contains(page, "尚未结束") || strings.Contains(page, "skip") || strings.Contains(page, "核对一致") || !strings.Contains(page, "verify") {
		t.Fatal(page)
	}
	detail := call("memory_source_read", map[string]any{"task_id": task.ID, "tool_id": "verify"}, false)
	if !strings.Contains(detail, "核对一致") || strings.Contains(detail, "FakePass") {
		t.Fatal(detail)
	}
	call("memory_plan_submit", map[string]any{"task_id": task.ID, "summary": "备份验收", "operations": []any{map[string]any{
		"action": "create", "title": "备份验收", "summary": "怎样确认能恢复", "type": "procedure", "body": "试恢复后核对样本", "sources": []any{map[string]string{"kind": "session", "session_id": "ses_source", "message_id": "assistant", "excerpt": "恢复核对一致"}},
	}}}, false)
	call("memory_docs_search", map[string]any{"query": "备份"}, true)
	call("memory_tags", map[string]any{}, true)
	post := func(tool string, args map[string]any, want int) string {
		t.Helper()
		code, data := httpPost(t, cfg.PublicURL+"/api/tools/"+tool, cfg.ToolToken, args, map[string]string{"X-Memory-Source-Session-ID": "ses_fresh"})
		if code != want {
			t.Fatalf("%s: %d %s", tool, code, data)
		}
		return string(data)
	}
	if text := post("memory_search", map[string]any{"query": "检查这份备份能不能用"}, 200); !strings.Contains(text, "备份验收") {
		t.Fatal(text)
	}
	post("memory_tags", map[string]any{}, 200)
	post("memory_switch", map[string]any{"enabled": false, "version": 0}, 200)
	post("memory_tags", map[string]any{}, 403)
	post("memory_activity", map[string]any{}, 403)
	post("memory_search", map[string]any{"query": "备份"}, 403)
	post("memory_switch", map[string]any{"enabled": true, "version": 1}, 200)
	if text := post("memory_activity", map[string]any{}, 200); !strings.Contains(text, task.ID) {
		t.Fatal(text)
	}
}
