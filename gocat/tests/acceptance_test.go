package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/api"
	"gocat/internal/memory/config"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

type acceptanceSourceReader struct{}

func (acceptanceSourceReader) ReadSession(ctx context.Context, sessionID, boundary, cursor string, limit int) (map[string]any, error) {
	return map[string]any{
		"session_id": sessionID, "boundary": boundary, "has_more": false, "next_cursor": "",
		"messages": []map[string]any{{
			"id": "msg_source", "type": "user",
			"text": "请记住验收流程：先运行测试，再执行部署。",
		}},
	}, nil
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(clone)
}

func acceptanceRoot(t *testing.T) string {
	t.Helper()
	base := os.Getenv("MEMORY_ACCEPTANCE_DIR")
	if base == "" {
		return t.TempDir()
	}
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(base, "run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("acceptance data directory: %s", root)
	return root
}

func postJSON(t *testing.T, url, token string, body any, headers map[string]string) (int, []byte) {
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

func callMCP(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("MCP %s transport error: %v", name, err)
	}
	var text string
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	return text, res.IsError
}

func TestAcceptanceEndToEndWithDedicatedDirectory(t *testing.T) {
	root := acceptanceRoot(t)
	allowed := filepath.Join(root, "allowed")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatal(err)
	}
	attPath := filepath.Join(allowed, "acceptance.txt")
	if err := os.WriteFile(attPath, []byte("验收附件专用词 X9000 的拆解说明"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DataDir:            filepath.Join(root, "data"),
		ProjectDir:         root,
		PublicAddr:         "127.0.0.1:0",
		BackupRetain:       7,
		BackupDir:          filepath.Join(root, "backups"),
		BackupDailyUTC:     "02:00",
		WorkerLeaseSeconds: 900,
		WorkerMaxAttempts:  3,
		OpenCodeWorkDir:    filepath.Join(root, "work"),
		AttachmentRoots:    []string{allowed},
		MaxRequestBytes:    2 << 20,
		MaxAttachmentBytes: 32 << 20,
	}
	cfg.InternalSocket = filepath.Join(cfg.DataDir, "run", "internal.sock")
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.EnsureTokens(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	svc := service.New(cfg, st)
	svc.SourceReader = acceptanceSourceReader{}
	local, err := service.NewLocalObjectStore(filepath.Join(root, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	svc.SetObjectStore(local)
	if err := svc.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	server := api.New(svc, cfg)
	rt, err := server.Start()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	defer func() {
		_ = rt.Close(context.Background())
		_ = svc.Close()
	}()
	base := "http://" + rt.Addr()
	if code, _ := postJSON(t, base+"/api/tools/memory_search", "", map[string]any{"query": "验收"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized 401, got %d", code)
	}

	// Submit via the OpenCode-plugin HTTP contract with automatic source context.
	code, body := postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{
		"content": "记住刚才的验收流程", "hint": "部署验收流程",
		"attachments": []map[string]any{{"path": attPath, "original_name": "acceptance.txt", "media_type": "text/plain"}},
	}, map[string]string{
		"X-Memory-Source-Client": "opencode", "X-Memory-Source-Session-ID": "ses_accept",
		"X-Memory-Source-Message-ID": "msg_accept", "X-Memory-Source-Boundary": "msg_accept",
	})
	if code != http.StatusOK {
		t.Fatalf("submit HTTP %d: %s", code, body)
	}
	var sub service.SubmitResult
	if err := json.Unmarshal(body, &sub); err != nil || sub.TaskID == "" {
		t.Fatalf("submit response: %v %s", err, body)
	}
	// Idempotent retry with same source message must return the same task.
	code, body = postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{"content": "记住刚才的验收流程"}, map[string]string{
		"X-Memory-Source-Client": "opencode", "X-Memory-Source-Session-ID": "ses_accept",
		"X-Memory-Source-Message-ID": "msg_accept", "X-Memory-Source-Boundary": "msg_accept",
	})
	if code != http.StatusOK {
		t.Fatalf("idempotent submit HTTP %d: %s", code, body)
	}
	var duplicate service.SubmitResult
	_ = json.Unmarshal(body, &duplicate)
	if duplicate.TaskID != sub.TaskID {
		t.Fatalf("duplicate submit created a second task: %s vs %s", duplicate.TaskID, sub.TaskID)
	}

	publicClient := mcp.NewClient(&mcp.Implementation{Name: "acceptance-public", Version: "1"}, nil)
	publicSession, err := publicClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: cfg.ToolToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer publicSession.Close()
	searchText, isErr := callMCP(t, publicSession, "memory_search", map[string]any{"query": "验收流程"})
	if isErr || !strings.Contains(searchText, `"pending":true`) || !strings.Contains(searchText, sub.TaskID) {
		t.Fatalf("pending search failed: isErr=%v %s", isErr, searchText)
	}

	task, err := svc.ClaimTask(ctx, service.WorkerOwner, cfg.WorkerLeaseSeconds)
	if err != nil || task.ID != sub.TaskID {
		t.Fatalf("claim task: %v %+v", err, task)
	}
	internalClient := mcp.NewClient(&mcp.Implementation{Name: "acceptance-internal", Version: "1"}, nil)
	internalSession, err := internalClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/internal/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: cfg.InternalToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer internalSession.Close()
	if text, isErr := callMCP(t, internalSession, "memory_task_get", map[string]any{"task_id": sub.TaskID}); isErr || !strings.Contains(text, "记住刚才的验收流程") {
		t.Fatalf("task get: %v %s", isErr, text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_source_read", map[string]any{"task_id": sub.TaskID}); isErr || !strings.Contains(text, "先运行测试") {
		t.Fatalf("source read: %v %s", isErr, text)
	}
	planArgs := map[string]any{
		"task_id": sub.TaskID,
		"summary": "整理验收流程手册",
		"operations": []map[string]any{{
			"action": "create", "title": "验收流程手册",
			"summary": "记录验收流程的标准步骤：先测试，再部署。",
			"type":    "procedure",
			"body":    "# 验收流程手册\n\n## 步骤\n\n1. 先运行完整测试。\n2. 再执行验收部署。\n",
			"tags":    []string{"验收", "流程"},
			"sources": []map[string]any{{
				"kind": "opencode_message", "session_id": "ses_accept", "message_id": "msg_accept",
				"snapshot_content": "请记住验收流程：先运行测试，再执行部署。\npassword: supersecretvalue",
			}},
		}},
	}
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", planArgs); isErr {
		t.Fatalf("plan submit: %s", text)
	}
	searchText, isErr = callMCP(t, publicSession, "memory_search", map[string]any{"query": "X9000 拆解"})
	if isErr || !strings.Contains(searchText, `"attachment_id"`) || !strings.Contains(searchText, "X9000") || !strings.Contains(searchText, "验收流程手册") {
		t.Fatalf("attachment search failed: isErr=%v %s", isErr, searchText)
	}
	var searchOut struct {
		Results []struct {
			DocumentID string `json:"document_id"`
		} `json:"results"`
	}
	if err := json.Unmarshal([]byte(searchText), &searchOut); err != nil || len(searchOut.Results) == 0 {
		t.Fatalf("decode search: %v %s", err, searchText)
	}
	docID := searchOut.Results[0].DocumentID
	readText, isErr := callMCP(t, publicSession, "memory_read", map[string]any{"document_id": docID, "include_sources": true})
	if isErr || !strings.Contains(readText, "先运行完整测试") || strings.Contains(readText, "supersecretvalue") {
		t.Fatalf("read doc failed or leaked credentials: isErr=%v %s", isErr, readText)
	}
	if text, isErr := callMCP(t, publicSession, "memory_status", map[string]any{"task_id": sub.TaskID}); isErr || !strings.Contains(text, `"status":"completed"`) {
		t.Fatalf("status failed: isErr=%v %s", isErr, text)
	}

	// Update to version 2, then read historical version 1 through internal MCP.
	_, updateBody := postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{"content": "更新刚才的验收流程"}, map[string]string{
		"X-Memory-Source-Client": "opencode", "X-Memory-Source-Session-ID": "ses_accept",
		"X-Memory-Source-Message-ID": "msg_update", "X-Memory-Source-Boundary": "msg_update",
	})
	var updateSub service.SubmitResult
	_ = json.Unmarshal(updateBody, &updateSub)
	updateTask, err := svc.ClaimTask(ctx, service.WorkerOwner, cfg.WorkerLeaseSeconds)
	if err != nil || updateTask.ID != updateSub.TaskID {
		t.Fatalf("claim update task: %v %+v", err, updateTask)
	}
	updatePlan := map[string]any{
		"task_id": updateTask.ID, "summary": "更新验收流程手册",
		"operations": []map[string]any{{
			"action": "update", "document_id": docID, "base_version": 1,
			"summary": "记录更新后的验收流程：先测试，再部署，最后检查。",
			"body":    "# 验收流程手册\n\n## 步骤\n\n1. 先运行完整测试。\n2. 再执行验收部署。\n3. 最后检查备份恢复。\n",
		}},
	}
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", updatePlan); !isErr || !strings.Contains(text, "memory_source_read") {
		t.Fatalf("plan submit must require source history read first: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_source_read", map[string]any{"task_id": updateTask.ID}); isErr || !strings.Contains(text, "先运行测试") {
		t.Fatalf("update source read failed: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", updatePlan); isErr {
		t.Fatalf("update plan submit: %s", text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_docs_read", map[string]any{"document_id": docID, "version": 1}); isErr || !strings.Contains(text, "先运行完整测试") || strings.Contains(text, "最后检查备份恢复") {
		t.Fatalf("revision 1 read failed: isErr=%v %s", isErr, text)
	}

	// Backup through the management Unix socket, then permanently purge and
	// verify restore does not resurrect the document.
	backupBody, err := api.InternalPost(ctx, cfg.InternalSocket, "/backup")
	if err != nil {
		t.Fatalf("internal backup: %v", err)
	}
	var backupRes service.BackupResult
	if err := json.Unmarshal(backupBody, &backupRes); err != nil || backupRes.BackupID == "" {
		t.Fatalf("backup response: %v %s", err, backupBody)
	}
	purgeSubmit := map[string]any{
		"content": "请彻底删除验收流程手册，永久清除不要保留", "target_document_id": docID,
	}
	_, purgeBody := postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, purgeSubmit, map[string]string{
		"X-Memory-Source-Client": "opencode", "X-Memory-Source-Session-ID": "ses_accept",
		"X-Memory-Source-Message-ID": "msg_purge", "X-Memory-Source-Boundary": "msg_purge",
	})
	var purgeSub service.SubmitResult
	_ = json.Unmarshal(purgeBody, &purgeSub)
	purgeTask, err := svc.ClaimTask(ctx, service.WorkerOwner, cfg.WorkerLeaseSeconds)
	if err != nil || purgeTask.ID != purgeSub.TaskID {
		t.Fatalf("claim purge task: %v %+v", err, purgeTask)
	}
	if text, isErr := callMCP(t, internalSession, "memory_purge_document", map[string]any{
		"task_id": purgeTask.ID, "document_id": docID, "user_requested": true, "reason": "用户明确要求永久删除",
	}); isErr {
		t.Fatalf("internal purge failed: %s", text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_task_complete", map[string]any{"task_id": purgeTask.ID, "summary": "已按用户明确要求永久清除"}); isErr {
		t.Fatalf("complete after purge failed: %s", text)
	}
	if _, err := svc.GetDocument(ctx, docID); err == nil {
		t.Fatal("document still exists after permanent purge")
	}
	restoreTarget := filepath.Join(root, "restored")
	if err := svc.RestoreBackup(ctx, backupRes.BackupID, restoreTarget, false); err != nil {
		t.Fatalf("restore backup: %v", err)
	}
	restoredStore, err := store.Open(restoreTarget)
	if err != nil {
		t.Fatal(err)
	}
	defer restoredStore.Close()
	var remaining int
	if err := restoredStore.DB.QueryRow(`SELECT count(*) FROM documents WHERE id=?`, docID).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("purged document resurrected after restore: count=%d err=%v", remaining, err)
	}
	if _, err := os.Stat(filepath.Join(restoreTarget, "documents", docID)); !os.IsNotExist(err) {
		t.Fatalf("purged document files resurrected: %v", err)
	}
	status, err := server.InternalGetStatus(ctx)
	if err != nil || status["status"] != "ok" {
		t.Fatalf("management status: %v %+v", err, status)
	}
}
