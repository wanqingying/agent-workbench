package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/config"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

type fakeSourceReader struct{}

func (fakeSourceReader) ReadSession(ctx context.Context, sessionID, boundary, cursor string, limit int) (map[string]any, error) {
	return map[string]any{
		"session_id": sessionID, "boundary": boundary, "has_more": false, "next_cursor": "",
		"messages": []map[string]any{{"id": "msg_src", "type": "user", "text": "请记住部署步骤：先构建，再测试。"}},
	}, nil
}

type authRoundTripper struct {
	token string
	base  http.RoundTripper
}

func (a authRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r2 := r.Clone(r.Context())
	r2.Header.Set("Authorization", "Bearer "+a.token)
	if a.base == nil {
		return http.DefaultTransport.RoundTrip(r2)
	}
	return a.base.RoundTrip(r2)
}

func newTestAPI(t *testing.T, configure ...func(*config.Config)) (*Server, *service.Service, config.Config, *Runtime) {
	t.Helper()
	root := t.TempDir()
	allowed := filepath.Join(root, "allowed")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DataDir: filepath.Join(root, "data"), ProjectDir: root, PublicAddr: "127.0.0.1:0",
		BackupRetain: 7, BackupDir: filepath.Join(root, "data", "backups"), BackupDailyUTC: "02:00",
		WorkerLeaseSeconds: 900, WorkerMaxAttempts: 3, OpenCodeWorkDir: filepath.Join(root, "opencode"),
		AttachmentRoots: []string{allowed}, MaxRequestBytes: 2 << 20, MaxAttachmentBytes: 32 << 20,
	}
	cfg.InternalSocket = filepath.Join(cfg.DataDir, "run", "internal.sock")
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.EnsureTokens(); err != nil {
		t.Fatal(err)
	}
	cfg.PublicURL = "http://" + cfg.PublicAddr
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range configure {
		f(&cfg)
	}
	svc := service.New(cfg, st)
	svc.SourceReader = fakeSourceReader{}
	srv := New(svc, cfg)
	rt, err := srv.Start()
	if err != nil {
		t.Fatal(err)
	}
	// Fix PublicURL for workspace generation tests if needed.
	cfg.PublicURL = "http://" + rt.Addr()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = rt.Close(ctx)
		_ = svc.Close()
	})
	return srv, svc, cfg, rt
}

func TestRuntimeCloseForcesActiveConnectionAfterDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	})}
	rt := &Runtime{publicServer: srv, tcpLn: ln}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err == nil {
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := rt.Close(ctx); err == nil {
		t.Fatal("expected shutdown deadline error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("forced close took too long: %v", elapsed)
	}
}

func httpPost(t *testing.T, url, token string, body any, headers map[string]string) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func mcpText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("empty MCP result: %+v", res)
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("unexpected MCP content type %T", res.Content[0])
	}
	return tc.Text
}

func TestManagerCorrectsImplicitAttachmentConflict(t *testing.T) {
	_, svc, cfg, rt := newTestAPI(t)
	ctx := t.Context()
	base := "http://" + rt.Addr()
	path := filepath.Join(cfg.AttachmentRoots[0], "notes.txt")
	if err := os.WriteFile(path, []byte("材料"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := httpPost(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{
		"content": "保存材料及独立说明", "context": "附件来自测试环境", "attachments": []map[string]string{{"path": path}},
	}, map[string]string{"X-Memory-Source-Session-ID": "ses_offline"})
	if code != http.StatusOK {
		t.Fatalf("submit: %d %s", code, body)
	}
	task, err := svc.ClaimTask(ctx, service.WorkerOwner, 900)
	if err != nil || len(task.Attachments) != 1 {
		t.Fatalf("claim: %v %+v", err, task)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "manager-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/internal/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: authRoundTripper{token: cfg.InternalToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "memory_task_get", Arguments: map[string]any{"task_id": task.ID}})
	if err != nil || result.IsError || !strings.Contains(mcpText(t, result), `"context":"附件来自测试环境"`) {
		t.Fatalf("missing local context: %v %+v", err, result)
	}
	ops := []map[string]any{
		{"action": "create", "title": "材料", "summary": "材料摘要", "body": "材料正文", "attachment_ids": []string{task.Attachments[0].ID}},
		{"action": "create", "title": "说明", "summary": "说明摘要", "body": "说明正文"},
	}
	params := &mcp.CallToolParams{Name: "memory_plan_submit", Arguments: map[string]any{
		"task_id": task.ID, "summary": "整理材料与说明", "operations": ops,
	}}
	res, err := session.CallTool(ctx, params)
	if err != nil || !res.IsError || !strings.Contains(mcpText(t, res), "attachment_ids") || !strings.Contains(mcpText(t, res), "[]") {
		t.Fatalf("expected actionable conflict: %v %+v", err, res)
	}
	ops[1]["attachment_ids"] = []string{}
	res, err = session.CallTool(ctx, params)
	if err != nil || res.IsError || !strings.Contains(mcpText(t, res), `"committed"`) {
		t.Fatalf("corrected plan: %v %+v", err, res)
	}
	st, err := svc.TaskStatus(ctx, task.ID)
	if err != nil || len(st.Documents) != 2 {
		t.Fatalf("expected both documents: %v %+v", err, st)
	}
}

func TestPublicHTTPAndMCPPlusInternalPlanFlow(t *testing.T) {
	srv, svc, cfg, rt := newTestAPI(t)
	_ = srv
	ctx := context.Background()
	base := "http://" + rt.Addr()

	// Unauthorized access is rejected.
	if code, _ := httpPost(t, base+"/api/tools/memory_search", "", map[string]any{"query": "x"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", code)
	}
	// Submit via plugin-style HTTP endpoint with source headers.
	code, body := httpPost(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{
		"content": "记住刚才的部署流程", "hint": "部署步骤",
	}, map[string]string{
		"X-Memory-Source-Client": "opencode", "X-Memory-Source-Session-ID": "ses_test_flow",
		"X-Memory-Source-Message-ID": "msg_test_flow", "X-Memory-Source-Boundary": "msg_test_flow",
	})
	if code != 200 {
		t.Fatalf("submit status %d: %s", code, body)
	}
	var sub service.SubmitResult
	if err := json.Unmarshal(body, &sub); err != nil || sub.TaskID == "" {
		t.Fatalf("submit decode: %v %s", err, body)
	}
	// Public MCP exposes only the expected tools and can search pending tasks.
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: authRoundTripper{token: cfg.ToolToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	if len(names) != 5 {
		t.Fatalf("expected five public tools, got %v", names)
	}
	for _, want := range []string{"memory_search", "memory_tags", "memory_read", "memory_submit", "memory_status"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing tool %s in %v", want, names)
		}
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{"query": "部署 流程"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(mcpText(t, res), `"pending":true`) || !strings.Contains(mcpText(t, res), sub.TaskID) {
		t.Fatalf("pending search via MCP failed: %+v %s", res, mcpText(t, res))
	}

	// Internal MCP client: get task, read source history, submit write plan.
	internalClient := mcp.NewClient(&mcp.Implementation{Name: "internal-test", Version: "1.0.0"}, nil)
	isess, err := internalClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/internal/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: authRoundTripper{token: cfg.InternalToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer isess.Close()
	itools, err := isess.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil || len(itools.Tools) < 8 {
		t.Fatalf("internal tools: %v %+v", err, itools)
	}
	// Worker claims the task before internal tools act on it.
	task, err := svc.ClaimTask(ctx, service.WorkerOwner, 900)
	if err != nil || task.ID != sub.TaskID {
		t.Fatalf("claim: %v %+v", err, task)
	}
	res, err = isess.CallTool(ctx, &mcp.CallToolParams{Name: "memory_task_get", Arguments: map[string]any{"task_id": sub.TaskID}})
	if err != nil || res.IsError || !strings.Contains(mcpText(t, res), "记住刚才的部署流程") {
		t.Fatalf("internal task get: %v %+v %s", err, res, mcpText(t, res))
	}
	res, err = isess.CallTool(ctx, &mcp.CallToolParams{Name: "memory_source_read", Arguments: map[string]any{"task_id": sub.TaskID}})
	if err != nil || res.IsError || !strings.Contains(mcpText(t, res), "先构建，再测试") {
		t.Fatalf("internal source read: %v %+v %s", err, res, mcpText(t, res))
	}
	planArgs := map[string]any{
		"task_id": sub.TaskID,
		"summary": "整理部署流程手册",
		"operations": []map[string]any{{
			"action": "create", "title": "Railway 部署流程手册",
			"summary": "记录 Railway 部署的标准步骤：先构建、再测试、最后部署。",
			"type":    "procedure",
			"body":    "# Railway 部署流程手册\n\n## 步骤\n\n1. 先构建镜像。\n2. 运行测试。\n3. 最后部署到 Railway。\n",
			"tags":    []string{"Railway", "部署", "流程"},
			"sources": []map[string]any{{"kind": "opencode_message", "session_id": "ses_test_flow", "message_id": "msg_test_flow", "snapshot_content": "请记住部署步骤：先构建，再测试。"}},
		}},
	}
	res, err = isess.CallTool(ctx, &mcp.CallToolParams{Name: "memory_plan_submit", Arguments: planArgs})
	if err != nil || res.IsError {
		t.Fatalf("internal plan submit: %v %+v %s", err, res, mcpText(t, res))
	}
	// Public search and read now find the processed document.
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{"query": "部署流程 构建 测试"}})
	if err != nil || res.IsError || !strings.Contains(mcpText(t, res), "Railway 部署流程手册") || strings.Contains(mcpText(t, res), `"pending":true`) {
		t.Fatalf("processed search failed: %v %+v %s", err, res, mcpText(t, res))
	}
	var searchOut struct {
		Results []struct {
			DocumentID string `json:"document_id"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(mcpText(t, res)), &searchOut); err != nil || len(searchOut.Results) == 0 {
		t.Fatalf("search output decode: %v %s", err, mcpText(t, res))
	}
	docID := searchOut.Results[0].DocumentID
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "memory_read", Arguments: map[string]any{"document_id": docID, "include_sources": true}})
	if err != nil || res.IsError || !strings.Contains(mcpText(t, res), "先构建镜像") || !strings.Contains(mcpText(t, res), "ses_test_flow") {
		t.Fatalf("memory_read failed: %v %+v %s", err, res, mcpText(t, res))
	}
	res, err = session.CallTool(ctx, &mcp.CallToolParams{Name: "memory_status", Arguments: map[string]any{"task_id": sub.TaskID}})
	if err != nil || res.IsError || !strings.Contains(mcpText(t, res), `"status":"completed"`) {
		t.Fatalf("memory_status failed: %v %+v %s", err, res, mcpText(t, res))
	}
	// Internal socket status endpoint.
	status, err := srv.InternalGetStatus(ctx)
	if err != nil || status["status"] != "ok" {
		t.Fatalf("internal socket status: %v %+v", err, status)
	}
}
