package tests

import (
	"context"
	"encoding/json"
	"errors"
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

type featureSearchResult struct {
	DocumentID   string `json:"document_id"`
	AttachmentID string `json:"attachment_id"`
	Pending      bool   `json:"pending"`
	TaskID       string `json:"task_id"`
	Snippet      string `json:"snippet"`
}

type featureSearchResponse struct {
	Count   int                   `json:"count"`
	Results []featureSearchResult `json:"results"`
}

func TestAcceptanceMainFeaturesWithDedicatedDirectory(t *testing.T) {
	root := acceptanceRoot(t)
	allowed := filepath.Join(root, "allowed")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatal(err)
	}
	attPath := filepath.Join(allowed, "nvme-notes.txt")
	if err := os.WriteFile(attPath, []byte("附件专用词 X9000 的拆解步骤与设备对比说明"), 0o600); err != nil {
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
		// Explicitly allow the data dir as a root to verify the service still
		// protects its own tokens and configuration files.
		AttachmentRoots:    []string{allowed, filepath.Join(root, "data")},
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	defer func() {
		_ = rt.Close(context.Background())
		_ = svc.Close()
	}()
	base := "http://" + rt.Addr()

	sourceHeaders := func(msg string) map[string]string {
		return map[string]string{
			"X-Memory-Source-Client":     "opencode",
			"X-Memory-Source-Session-ID": "ses_feature_accept",
			"X-Memory-Source-Message-ID": msg,
			"X-Memory-Source-Boundary":   msg,
		}
	}
	var internalSession *mcp.ClientSession
	submitAndClaim := func(content string, extra map[string]any, msg string) string {
		t.Helper()
		body := map[string]any{"content": content}
		for k, v := range extra {
			body[k] = v
		}
		code, out := postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, body, sourceHeaders(msg))
		if code != http.StatusOK {
			t.Fatalf("submit HTTP %d: %s", code, out)
		}
		var sub service.SubmitResult
		if err := json.Unmarshal(out, &sub); err != nil || sub.TaskID == "" {
			t.Fatalf("submit decode: %v %s", err, out)
		}
		task, err := svc.ClaimTask(ctx, service.WorkerOwner, cfg.WorkerLeaseSeconds)
		if err != nil || task.ID != sub.TaskID {
			t.Fatalf("claim task: err=%v got=%+v want=%s", err, task, sub.TaskID)
		}
		if text, isErr := callMCP(t, internalSession, "memory_source_read", map[string]any{"task_id": task.ID}); isErr {
			t.Fatalf("initial source read failed: %s", text)
		}
		return task.ID
	}
	completeNoWrite := func(session *mcp.ClientSession, taskID, summary string) {
		t.Helper()
		if text, isErr := callMCP(t, session, "memory_task_complete", map[string]any{"task_id": taskID, "summary": summary}); isErr {
			t.Fatalf("complete task: %s", text)
		}
	}
	search := func(session *mcp.ClientSession, args map[string]any) featureSearchResponse {
		t.Helper()
		text, isErr := callMCP(t, session, "memory_search", args)
		if isErr {
			t.Fatalf("search failed: %s", text)
		}
		var out featureSearchResponse
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatalf("search decode: %v %s", err, text)
		}
		return out
	}

	// Credential and protected attachment rejection at the HTTP boundary.
	if code, out := postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{
		"content": "记住 api_key=sk-1234567890abcdefghijklmnop",
	}, sourceHeaders("msg_secret")); code != http.StatusBadRequest {
		t.Fatalf("credential submit should be 400, got %d: %s", code, out)
	}
	tokenPath := filepath.Join(cfg.DataDir, "config", "tool-token")
	if code, out := postJSON(t, base+"/api/tools/memory_submit", cfg.ToolToken, map[string]any{
		"content": "提交普通内容", "attachments": []map[string]any{{"path": tokenPath, "original_name": "tool-token"}},
	}, sourceHeaders("msg_protected")); code != http.StatusForbidden {
		t.Fatalf("protected attachment should be 403, got %d: %s", code, out)
	}

	publicClient := mcp.NewClient(&mcp.Implementation{Name: "feature-public", Version: "1"}, nil)
	publicSession, err := publicClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: cfg.ToolToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer publicSession.Close()
	internalClient := mcp.NewClient(&mcp.Implementation{Name: "feature-internal", Version: "1"}, nil)
	internalSession, err = internalClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: base + "/internal/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: bearerTransport{token: cfg.InternalToken}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer internalSession.Close()

	// Create a tagged, current-valid document from a source submission.
	task1 := submitAndClaim("记住家庭 NAS 硬盘选购调研", nil, "msg_nas")
	if text, isErr := callMCP(t, internalSession, "memory_source_read", map[string]any{"task_id": task1}); isErr || !strings.Contains(text, "先运行测试") {
		t.Fatalf("source read failed: %v %s", isErr, text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task1,
		"summary": "整理家庭 NAS 硬盘调研",
		"operations": []map[string]any{{
			"action": "create", "title": "家庭 NAS 硬盘调研",
			"summary": "记录家庭 NAS 硬盘候选、预算和噪音排除理由。",
			"type":    "research", "tags": []string{"家庭", "硬件", "NAS"},
			"body":       "# 家庭 NAS 硬盘调研\n\n## 结论\n\n预算 3200 元，优先低噪音 4TB 硬盘。\n\n## 排除理由\n\nA 型号夜间噪音大，因此排除。\n",
			"valid_from": "2025-01-01",
			"sources": []map[string]any{{
				"kind": "opencode_message", "session_id": "ses_feature_accept", "message_id": "msg_source",
				"snapshot_content": "请记住 NAS 调研。\npassword: supersecretvalue",
			}},
			"visibility": "private",
		}},
	}); isErr {
		t.Fatalf("create NAS doc failed: %s", text)
	}
	st1, err := svc.TaskStatus(ctx, task1)
	if err != nil || st1.Task.Status != "completed" || len(st1.Documents) != 1 {
		t.Fatalf("task1 status: %v %+v", err, st1)
	}
	doc1 := st1.Documents[0]
	if doc1.Title != "家庭 NAS 硬盘调研" || len(doc1.Tags) != 3 || doc1.Version != 1 {
		t.Fatalf("unexpected doc1: %+v", doc1)
	}
	if hits := search(publicSession, map[string]any{"query": "NAS 硬盘"}); hits.Count != 1 || hits.Results[0].DocumentID != doc1.ID || hits.Results[0].Pending {
		t.Fatalf("current NAS search: %+v", hits)
	}
	for _, session := range []*mcp.ClientSession{publicSession, internalSession} {
		if text, failed := callMCP(t, session, "memory_tags", map[string]any{"related_to": "家庭", "query": "nas"}); failed || !strings.Contains(text, "NAS") || strings.Contains(text, "硬件") {
			t.Fatal(text)
		}
	}
	if hits := search(publicSession, map[string]any{"query": "硬盘", "tags": []string{"家庭", "NAS"}}); hits.Count != 1 || hits.Results[0].DocumentID != doc1.ID {
		t.Fatalf("tag AND search: %+v", hits)
	}
	if hits := search(publicSession, map[string]any{"query": "硬盘", "tags": []string{"家庭", "不存在"}}); hits.Count != 0 {
		t.Fatalf("negative tag search: %+v", hits)
	}
	if hits := search(publicSession, map[string]any{"query": "硬盘", "as_of": "2025-06-01"}); hits.Count != 1 || hits.Results[0].DocumentID != doc1.ID {
		t.Fatalf("as_of valid search: %+v", hits)
	}
	if hits := search(publicSession, map[string]any{"query": "硬盘", "as_of": "2024-06-01"}); hits.Count != 0 {
		t.Fatalf("as_of before valid_from should not match: %+v", hits)
	}
	if text, isErr := callMCP(t, publicSession, "memory_read", map[string]any{"document_id": doc1.ID, "include_sources": true}); isErr || !strings.Contains(text, "A 型号夜间噪音大") || strings.Contains(text, "supersecretvalue") {
		t.Fatalf("read doc1 failed/leaked secret: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, publicSession, "memory_read", map[string]any{"document_id": doc1.ID, "section": "排除理由"}); isErr || !strings.Contains(text, "A 型号夜间噪音大") || strings.Contains(text, "预算 3200 元") {
		t.Fatalf("section read failed: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_docs_search", map[string]any{"query": "NAS 硬盘"}); isErr || !strings.Contains(text, doc1.ID) {
		t.Fatalf("internal docs search failed: isErr=%v %s", isErr, text)
	}

	// Create a no-tag document with an attachment and a related link.
	task2 := submitAndClaim("保存机械键盘附件与关联调研", map[string]any{
		"attachments": []map[string]any{{"path": attPath, "original_name": "nvme-notes.txt", "media_type": "text/plain"}},
	}, "msg_keyboard")
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task2,
		"summary": "整理键盘附件笔记",
		"operations": []map[string]any{{
			"action": "create", "title": "机械键盘附件笔记",
			"summary": "记录键盘附件中的 X9000 对比信息。", "type": "note",
			"body":  "# 机械键盘附件笔记\n\n## 正文\n\n正文只有普通说明，不含型号。\n",
			"links": []map[string]any{{"document_id": doc1.ID, "relation": "supplements"}},
		}},
	}); isErr {
		t.Fatalf("create keyboard doc failed: %s", text)
	}
	st2, err := svc.TaskStatus(ctx, task2)
	if err != nil || len(st2.Documents) != 1 {
		t.Fatalf("task2 status: %v %+v", err, st2)
	}
	doc2 := st2.Documents[0]
	if len(doc2.Tags) != 0 {
		t.Fatalf("expected no-tag document, got %+v", doc2.Tags)
	}
	if hits := search(publicSession, map[string]any{"query": "X9000 拆解"}); hits.Count != 1 || hits.Results[0].DocumentID != doc2.ID || hits.Results[0].AttachmentID == "" || !strings.Contains(hits.Results[0].Snippet, "X9000") {
		t.Fatalf("attachment search/locator failed: %+v", hits)
	}
	if text, isErr := callMCP(t, publicSession, "memory_read", map[string]any{"document_id": doc2.ID, "include_related": true}); isErr || !strings.Contains(text, "家庭 NAS 硬盘调研") || !strings.Contains(text, "X9000") {
		t.Fatalf("read no-tag doc/related/attachment failed: isErr=%v %s", isErr, text)
	}

	// Version conflict is rejected atomically, and task failure is recorded.
	task3 := submitAndClaim("尝试用旧版本更新键盘笔记", nil, "msg_conflict")
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task3, "summary": "制造版本冲突",
		"operations": []map[string]any{{
			"action": "update", "document_id": doc2.ID, "base_version": 999, "body": "# 不应写入的内容\n",
		}},
	}); !isErr {
		t.Fatalf("stale update should fail: %s", text)
	}
	if cur, err := svc.GetDocument(ctx, doc2.ID); err != nil || cur.Version != 1 {
		t.Fatalf("conflict mutated document: %v %+v", err, cur)
	}
	if text, isErr := callMCP(t, internalSession, "memory_task_fail", map[string]any{"task_id": task3, "reason": "版本冲突验证"}); isErr || !strings.Contains(text, "failed") {
		t.Fatalf("task fail failed: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, publicSession, "memory_status", map[string]any{"task_id": task3}); isErr || !strings.Contains(text, `"status":"failed"`) {
		t.Fatalf("failed status: isErr=%v %s", isErr, text)
	}

	// Archive hides from search but keeps direct read.
	task4 := submitAndClaim("归档键盘笔记", nil, "msg_archive")
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task4, "summary": "归档键盘笔记",
		"operations": []map[string]any{{"action": "archive", "document_id": doc2.ID, "base_version": 1, "reason": "不再使用"}},
	}); isErr {
		t.Fatalf("archive failed: %s", text)
	}
	if hits := search(publicSession, map[string]any{"query": "X9000"}); hits.Count != 0 {
		t.Fatalf("archived doc should be hidden: %+v", hits)
	}
	if text, isErr := callMCP(t, publicSession, "memory_read", map[string]any{"document_id": doc2.ID}); isErr || !strings.Contains(text, "机械键盘附件笔记") {
		t.Fatalf("archived direct read failed: isErr=%v %s", isErr, text)
	}

	// Soft delete moves to trash and hides from read/search; restore reverses it.
	task5 := submitAndClaim("软删除键盘笔记", nil, "msg_soft_delete")
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task5, "summary": "软删除键盘笔记",
		"operations": []map[string]any{{"action": "soft_delete", "document_id": doc2.ID, "base_version": 2, "reason": "用户要求删除"}},
	}); isErr {
		t.Fatalf("soft delete failed: %s", text)
	}
	if hits := search(publicSession, map[string]any{"query": "X9000"}); hits.Count != 0 {
		t.Fatalf("soft-deleted doc should be hidden: %+v", hits)
	}
	if text, isErr := callMCP(t, publicSession, "memory_read", map[string]any{"document_id": doc2.ID}); !isErr {
		t.Fatalf("soft-deleted public read should fail: %s", text)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "trash", doc2.ID, "document.md")); err != nil {
		t.Fatalf("trash document missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "documents", doc2.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("documents copy still exists after soft delete: %v", err)
	}
	if text, isErr := callMCP(t, internalSession, "memory_docs_read", map[string]any{"document_id": doc2.ID, "include_deleted": true}); isErr || !strings.Contains(text, "机械键盘附件笔记") {
		t.Fatalf("internal deleted read failed: isErr=%v %s", isErr, text)
	}
	task6 := submitAndClaim("恢复键盘笔记", nil, "msg_restore")
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task6, "summary": "恢复键盘笔记",
		"operations": []map[string]any{{"action": "restore", "document_id": doc2.ID, "base_version": 3, "reason": "用户要求恢复"}},
	}); isErr {
		t.Fatalf("restore failed: %s", text)
	}
	if hits := search(publicSession, map[string]any{"query": "X9000"}); hits.Count != 1 || hits.Results[0].DocumentID != doc2.ID {
		t.Fatalf("restored doc search failed: %+v", hits)
	}
	if cur, err := svc.GetDocument(ctx, doc2.ID); err != nil || cur.Status != "active" || cur.Path != "documents/"+doc2.ID+"/document.md" {
		t.Fatalf("restored doc state wrong: %v %+v", err, cur)
	}

	// Waiting for source works, and caller_id cannot be spoofed through HTTP JSON.
	task7 := submitAndClaim("记住等待来源的条目", map[string]any{"caller_id": "attacker"}, "msg_wait_source")
	if text, isErr := callMCP(t, publicSession, "memory_status", map[string]any{"task_id": task7}); isErr || !strings.Contains(text, `"caller_id":"owner"`) {
		t.Fatalf("caller identity not forced to owner: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, internalSession, "memory_task_wait_source", map[string]any{"task_id": task7, "reason": "缺少原始来源"}); isErr || !strings.Contains(text, "waiting_for_source") {
		t.Fatalf("wait source failed: isErr=%v %s", isErr, text)
	}
	if text, isErr := callMCP(t, publicSession, "memory_status", map[string]any{"task_id": task7}); isErr || !strings.Contains(text, `"status":"waiting_for_source"`) {
		t.Fatalf("waiting_for_source status: isErr=%v %s", isErr, text)
	}

	// Historical-validity document: excluded from current search, found by as_of.
	task8 := submitAndClaim("保存 2025 年硬盘价格记录", nil, "msg_price")
	if text, isErr := callMCP(t, internalSession, "memory_plan_submit", map[string]any{
		"task_id": task8, "summary": "整理历史价格",
		"operations": []map[string]any{{
			"action": "create", "title": "2025 年硬盘价格记录",
			"summary": "记录 2025 年有效的历史价格，当前已过期。", "type": "research",
			"body": "# 2025 年硬盘价格记录\n\n## 价格\n\n2025 年 4TB 硬盘约 600 元。\n",
			"tags": []string{"价格"}, "valid_from": "2025-01-01", "valid_until": "2025-12-31",
		}},
	}); isErr {
		t.Fatalf("create historical doc failed: %s", text)
	}
	st8, _ := svc.TaskStatus(ctx, task8)
	doc3 := st8.Documents[0]
	if hits := search(publicSession, map[string]any{"query": "600 元"}); hits.Count != 0 {
		t.Fatalf("expired doc should be hidden from current search: %+v", hits)
	}
	if hits := search(publicSession, map[string]any{"query": "600 元", "as_of": "2025-06-01"}); hits.Count != 1 || hits.Results[0].DocumentID != doc3.ID {
		t.Fatalf("historical as_of search failed: %+v", hits)
	}
	if hits := search(publicSession, map[string]any{"query": "600 元", "as_of": "2024-06-01"}); hits.Count != 0 {
		t.Fatalf("as_of before valid_from should be hidden: %+v", hits)
	}

	// Ordinary delete words cannot authorize permanent purge, even with the
	// model-provided boolean. Explicit irreversible language can.
	task9 := submitAndClaim("把 2025 年硬盘价格记录删除吧", map[string]any{"target_document_id": doc3.ID}, "msg_ordinary_delete")
	if text, isErr := callMCP(t, internalSession, "memory_purge_document", map[string]any{
		"task_id": task9, "document_id": doc3.ID, "user_requested": true, "reason": "普通删除不应永久清除",
	}); !isErr {
		t.Fatalf("ordinary delete should not authorize purge: %s", text)
	}
	if _, err := svc.GetDocument(ctx, doc3.ID); err != nil {
		t.Fatalf("document should remain after rejected purge: %v", err)
	}
	completeNoWrite(internalSession, task9, "保留文档，未执行永久清除")

	task10 := submitAndClaim("请彻底删除 2025 年硬盘价格记录，永久清除不要保留", map[string]any{"target_document_id": doc3.ID}, "msg_explicit_purge")
	if text, isErr := callMCP(t, internalSession, "memory_purge_document", map[string]any{
		"task_id": task10, "document_id": doc3.ID, "user_requested": true, "reason": "用户明确要求永久删除",
	}); isErr {
		t.Fatalf("explicit purge failed: %s", text)
	}
	completeNoWrite(internalSession, task10, "已按用户明确要求永久清除")
	if _, err := svc.GetDocument(ctx, doc3.ID); !errors.Is(err, service.ErrNotFound) {
		t.Fatalf("purged doc still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "documents", doc3.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("purged files still exist: %v", err)
	}
	if hits := search(publicSession, map[string]any{"query": "600 元", "as_of": "2025-06-01"}); hits.Count != 0 {
		t.Fatalf("purged doc still searchable historically: %+v", hits)
	}
	marker, err := local.Get(ctx, "purge/tombstones.json")
	if err != nil || !strings.Contains(string(marker), doc3.ID) || strings.Contains(string(marker), "600 元") {
		t.Fatalf("purge marker invalid: %v %s", err, marker)
	}
	if status, err := server.InternalGetStatus(ctx); err != nil || status["status"] != "ok" {
		t.Fatalf("management status invalid: %v %+v", err, status)
	}
}
