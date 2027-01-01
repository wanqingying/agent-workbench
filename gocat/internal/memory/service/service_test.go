package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
)

func newTestService(t *testing.T) (*Service, config.Config, string) {
	t.Helper()
	root := t.TempDir()
	allowed := filepath.Join(root, "allowed")
	if err := os.MkdirAll(allowed, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		DataDir:            filepath.Join(root, "data"),
		ProjectDir:         root,
		PublicAddr:         "127.0.0.1:0",
		BackupRetain:       7,
		BackupDir:          filepath.Join(root, "data", "backups"),
		BackupDailyUTC:     "02:00",
		WorkerLeaseSeconds: 900,
		WorkerMaxAttempts:  3,
		OpenCodeWorkDir:    filepath.Join(root, "openapp"),
		AttachmentRoots:    []string{allowed},
		MaxRequestBytes:    2 << 20,
		MaxAttachmentBytes: 32 << 20,
	}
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
	svc := New(cfg, st)
	t.Cleanup(func() { _ = svc.Close() })
	return svc, cfg, allowed
}

func pstr(s string) *string                     { return &s }
func pint(i int) *int                           { return &i }
func ptags(v []string) *[]string                { return &v }
func plinks(v []model.Link) *[]model.Link       { return &v }
func psources(v []model.Source) *[]model.Source { return &v }

func submitTask(t *testing.T, svc *Service, in model.SubmitInput) string {
	t.Helper()
	if in.SourceClient == "" {
		in.SourceClient = "opencode"
	}
	if in.SourceSessionID == "" {
		in.SourceSessionID = "ses_test"
	}
	if in.Content == "" {
		in.Content = "记住刚才的流程"
	}
	res, err := svc.Submit(context.Background(), in)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	return res.TaskID
}

func claimTask(t *testing.T, svc *Service, taskID, owner string) model.Task {
	t.Helper()
	task, err := svc.ClaimTask(context.Background(), owner, 900)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if task.ID != taskID {
		t.Fatalf("expected task %s, got %s", taskID, task.ID)
	}
	return task
}

func applyPlan(t *testing.T, svc *Service, taskID, owner string, plan model.WritePlan) model.TaskStatusResult {
	t.Helper()
	if err := svc.SubmitPlan(context.Background(), taskID, owner, plan); err != nil {
		t.Fatalf("submit plan: %v", err)
	}
	res, err := svc.TaskStatus(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSearchReadUpdateDeleteAndRecoveryBasics(t *testing.T) {
	svc, cfg, allowed := newTestService(t)
	ctx := context.Background()

	// Submission is durable and searchable as pending before processing.
	task1 := submitTask(t, svc, model.SubmitInput{
		Content: "记住刚才的 NAS 硬盘选购调研", Hint: "家庭NAS硬盘候选与排除理由", SourceMessageID: "msg_1",
	})
	dup, err := svc.Submit(ctx, model.SubmitInput{
		Content: "记住刚才的 NAS 硬盘选购调研", Hint: "家庭NAS硬盘候选与排除理由", SourceMessageID: "msg_1",
		SourceClient: "opencode", SourceSessionID: "ses_test",
	})
	if err != nil || dup.TaskID != task1 {
		t.Fatalf("idempotent submit failed: %v %+v", err, dup)
	}
	pending, err := svc.Search(ctx, model.SearchRequest{Query: "硬盘 选购"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) == 0 || !pending[0].Pending || pending[0].TaskID != task1 {
		t.Fatalf("expected pending task search hit, got %+v", pending)
	}
	claimTask(t, svc, task1, "worker-1")
	tags := []string{"家庭", "硬件", "NAS"}
	sources := []model.Source{{
		Kind: "opencode_message", URL: "https://example.test/nas-review",
		SessionID: "ses_source", MessageID: "msg_src", Boundary: "msg_src",
		Locator: "opencode://ses_source/msg_src", Excerpt: "用户确认预算和排除理由",
		SnapshotContent: "https://example.test/nas-review\npassword: super-secret\n关键证据：排除了 A 型号，因为夜间噪音较大。",
	}}
	plan1 := model.WritePlan{
		Summary:       "整理家庭 NAS 硬盘调研",
		Uncertainties: []string{"价格需要再次核实"},
		Operations: []model.PlanOperation{{
			Action: "create", Title: pstr("家庭 NAS 硬盘选购调研"), Summary: pstr("记录家庭 NAS 硬盘候选、预算、排除理由和待核实价格。"),
			Type: pstr("research"), Body: pstr("# 家庭 NAS 硬盘选购调研\n\n## 结论\n\n优先考虑低噪音的 4TB 硬盘，预算 3200 元。\n\n## 依据和排除理由\n\nA 型号夜间噪音大，因此排除；B 型号性价比更高。\n"),
			Tags: ptags(tags), Sources: psources(sources), Visibility: pstr("private"), ValidFrom: pstr("2026-01-01"),
		}},
	}
	status1 := applyPlan(t, svc, task1, "worker-1", plan1)
	if len(status1.Documents) != 1 || status1.Documents[0].Version != 1 || status1.Task.Status != "completed" {
		t.Fatalf("unexpected created status: %+v", status1)
	}
	doc1 := status1.Documents[0]
	if doc1.ID == "" || doc1.Path != "documents/"+doc1.ID+"/document.md" {
		t.Fatalf("bad doc path: %+v", doc1)
	}
	// Task is no longer included as a pending submission.
	res, err := svc.Search(ctx, model.SearchRequest{Query: "硬盘 选购"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) == 0 || res[0].RecordType != "document" || res[0].DocumentID != doc1.ID || res[0].Pending {
		t.Fatalf("expected active document hit, got %+v", res)
	}
	wantChars := utf8.RuneCountInString(*plan1.Operations[0].Body)
	if doc1.CharCount != wantChars || res[0].CharCount != wantChars {
		t.Fatalf("document/search counts %d/%d, want %d", doc1.CharCount, res[0].CharCount, wantChars)
	}
	checkStats := func(want int) {
		t.Helper()
		var count int
		var accessed bool
		if err := svc.store.DB.QueryRow(`SELECT access_count,last_accessed_at IS NOT NULL FROM document_stats WHERE document_id=?`, doc1.ID).Scan(&count, &accessed); err != nil || count != want || accessed != (want > 0) {
			t.Fatalf("stats: %d %v, want %d: %v", count, accessed, want, err)
		}
	}
	if _, err := svc.ReadPublishedDocument(ctx, model.ReadRequest{DocumentID: doc1.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc1.ID, Section: "不存在"}); err == nil {
		t.Fatal("expected missing section error")
	}
	checkStats(0)
	for i, req := range []model.ReadRequest{
		{DocumentID: doc1.ID},
		{DocumentID: doc1.ID, Section: "结论", IncludeSources: true},
		{DocumentID: doc1.ID, Version: 1},
	} {
		read, err := svc.ReadDocument(ctx, req)
		if err != nil || read.Document.CharCount != wantChars || read.Document.UpdatedAt != doc1.UpdatedAt || read.Document.Version != 1 {
			t.Fatalf("read %d: %v %+v", i, err, read.Document)
		}
		checkStats(i + 1)
	}
	for _, r := range res {
		if r.RecordType == "pending_submission" && r.TaskID == task1 {
			t.Fatalf("completed task must not remain pending in FTS: %+v", r)
		}
	}
	if !strings.Contains(res[0].Snippet, "硬盘") && !strings.Contains(res[0].Snippet, "噪音") {
		t.Fatalf("unexpected snippet: %q", res[0].Snippet)
	}
	// Combination tags use AND.
	res, err = svc.Search(ctx, model.SearchRequest{Query: "硬盘", Tags: []string{"家庭", "NAS"}})
	if err != nil || len(res) != 1 {
		t.Fatalf("tag AND search: %v %+v", err, res)
	}
	res, err = svc.Search(ctx, model.SearchRequest{Query: "硬盘", Tags: []string{"家庭", "不存在"}})
	if err != nil || len(res) != 0 {
		t.Fatalf("tag AND negative search: %v %+v", err, res)
	}
	// No-tag document is findable.
	task2 := submitTask(t, svc, model.SubmitInput{Content: "记住这个没有标签的机械键盘笔记", SourceMessageID: "msg_2"})
	claimTask(t, svc, task2, "worker-1")
	attPath := filepath.Join(allowed, "键盘说明.txt")
	if err := os.WriteFile(attPath, []byte("附件说明：机械键盘青轴适合打字，但是噪音较大。"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan2 := model.WritePlan{Summary: "整理机械键盘笔记", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("机械键盘青轴笔记"), Summary: pstr("记录青轴的手感和噪音特点。"),
		Type: pstr("note"), Body: pstr("# 机械键盘青轴笔记\n\n## 手感\n\n段落感明显，适合长时间打字。\n"),
		Links:         plinks([]model.Link{{DocumentID: doc1.ID, Relation: "supplements"}}),
		AttachmentIDs: nil, // default: attach all task attachments
	}}}
	// attach the file through a separate task to this doc update path
	attTask := submitTask(t, svc, model.SubmitInput{Content: "补充键盘附件", SourceMessageID: "msg_3", Attachments: []model.AttachmentInput{{Path: attPath}}, TargetDocumentID: ""})
	// Attach the attachment task to the second created doc via update after creation.
	// First create the no-tag document with plan2 (it has no attachment from task2).
	status2 := applyPlan(t, svc, task2, "worker-1", plan2)
	doc2 := status2.Documents[0]
	if doc2.Tags == nil || len(doc2.Tags) != 0 {
		t.Fatalf("expected empty tags, got %#v", doc2.Tags)
	}
	res, err = svc.Search(ctx, model.SearchRequest{Query: "机械键盘 青轴"})
	if err != nil || len(res) == 0 || res[0].DocumentID != doc2.ID {
		t.Fatalf("no-tag search failed: %v %+v", err, res)
	}
	read1, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc1.ID, IncludeSources: true, IncludeRelated: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read1.Body, "排除") || len(read1.Document.Sources) != 1 {
		t.Fatalf("read doc1 failed: %+v", read1)
	}
	if strings.Contains(read1.Document.Sources[0].SnapshotContent, "super-secret") {
		t.Fatalf("source snapshot content leaked in metadata")
	}
	if read1.Document.Sources[0].URL != "https://example.test/nas-review" {
		t.Fatalf("source URL was not preserved: %+v", read1.Document.Sources[0])
	}
	if len(read1.SourceEvidence) != 1 || !strings.Contains(read1.SourceEvidence[read1.Document.Sources[0].ID], "https://example.test/nas-review") {
		t.Fatalf("source evidence snapshot not returned by memory_read: %+v", read1.SourceEvidence)
	}
	evAbs := filepath.Join(cfg.DataDir, filepath.FromSlash(read1.Document.Sources[0].SnapshotPath))
	evBytes, err := os.ReadFile(evAbs)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(evBytes), "super-secret") || !strings.Contains(string(evBytes), "凭据内容已过滤") || !strings.Contains(string(evBytes), "夜间噪音") {
		t.Fatalf("evidence sanitization failed: %s", evBytes)
	}
	read2, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc2.ID, IncludeRelated: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(read2.Related) != 1 || read2.Related[0].DocumentID != doc1.ID {
		t.Fatalf("related link missing: %+v", read2.Related)
	}
	// Section read.
	readSec, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc1.ID, Section: "依据和排除理由"})
	if err != nil || !strings.Contains(readSec.Body, "A 型号夜间噪音大") || strings.Contains(readSec.Body, "优先考虑低噪音") {
		t.Fatalf("section read failed: %v %q", err, readSec.Body)
	}
	// Attach text file using the pending attachment task and update doc2.
	claimTask(t, svc, attTask, "worker-1")
	upd := model.WritePlan{Summary: "补充键盘附件", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: doc2.ID, BaseVersion: pint(doc2.Version), AttachmentIDs: []string{}, Reason: "补充附件",
	}}}
	// AttachmentIDs empty means no attachments; attach by fetching task staged attachment ID.
	attTaskObj, _ := svc.GetTaskForAgent(ctx, attTask)
	planAttUpdate := upd
	planAttUpdate.Operations[0].AttachmentIDs = []string{attTaskObj.Attachments[0].ID}
	status2b := applyPlan(t, svc, attTask, "worker-1", planAttUpdate)
	doc2 = status2b.Documents[0]
	if len(doc2.Links) != 1 || doc2.Version != 2 {
		t.Fatalf("doc2 update result wrong: %+v", doc2)
	}
	read2, err = svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc2.ID, IncludeRelated: true})
	if err != nil || len(read2.Attachments) != 1 || read2.Attachments[0].ExtractionStatus != "available" || !strings.Contains(read2.ExtractedText[read2.Attachments[0].ID], "青轴") {
		t.Fatalf("attachment extraction/read failed: %v %+v", err, read2)
	}
	res, err = svc.Search(ctx, model.SearchRequest{Query: "青轴 噪音"})
	if err != nil || len(res) == 0 || res[0].DocumentID != doc2.ID {
		t.Fatalf("attachment text search failed: %v %+v", err, res)
	}

	// Version conflict rejects the whole plan.
	conflictTask := submitTask(t, svc, model.SubmitInput{Content: "更新键盘笔记", SourceMessageID: "msg_conflict"})
	claimTask(t, svc, conflictTask, "worker-1")
	err = svc.SubmitPlan(ctx, conflictTask, "worker-1", model.WritePlan{Summary: "stale update", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: doc2.ID, BaseVersion: pint(1), Body: pstr("# stale"),
	}}})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if st, _ := svc.GetDocument(ctx, doc2.ID); st.Version != 2 {
		t.Fatalf("conflict mutated document: %+v", st)
	}

	// Target document pause on explicit correction/forget.
	pauseTask := submitTask(t, svc, model.SubmitInput{Content: "纠正刚才的键盘记录", SourceMessageID: "msg_pause", TargetDocumentID: doc2.ID})
	if d, _ := svc.GetDocument(ctx, doc2.ID); d.Status != "pending_review" {
		t.Fatalf("target was not paused: %+v", d)
	}
	if hits, _ := svc.Search(ctx, model.SearchRequest{Query: "青轴"}); len(hits) != 0 {
		t.Fatalf("pending_review document should be hidden: %+v", hits)
	}
	claimTask(t, svc, pauseTask, "worker-1")
	applyPlan(t, svc, pauseTask, "worker-1", model.WritePlan{Summary: "纠正键盘记录", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: doc2.ID, BaseVersion: pint(2), Summary: pstr("记录青轴的手感和噪音特点，已纠正。"), Reason: "用户纠正",
	}}})
	if hits, _ := svc.Search(ctx, model.SearchRequest{Query: "青轴"}); len(hits) == 0 || hits[0].DocumentID != doc2.ID {
		t.Fatalf("corrected document did not return to search: %+v", hits)
	}

	// Archive hides from search but direct read still works.
	archTask := submitTask(t, svc, model.SubmitInput{Content: "归档键盘笔记", SourceMessageID: "msg_archive"})
	claimTask(t, svc, archTask, "worker-1")
	cur, _ := svc.GetDocument(ctx, doc2.ID)
	statusArch := applyPlan(t, svc, archTask, "worker-1", model.WritePlan{Summary: "归档", Operations: []model.PlanOperation{{
		Action: "archive", DocumentID: doc2.ID, BaseVersion: pint(cur.Version), Reason: "不再使用",
	}}})
	if statusArch.Documents[0].Status != "archived" {
		t.Fatalf("archive failed: %+v", statusArch.Documents[0])
	}
	if hits, _ := svc.Search(ctx, model.SearchRequest{Query: "青轴"}); len(hits) != 0 {
		t.Fatalf("archived document should be hidden: %+v", hits)
	}
	if _, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc2.ID}); err != nil {
		t.Fatalf("archived document direct read failed: %v", err)
	}

	// Soft delete moves directory to trash; restore brings it back.
	delTask := submitTask(t, svc, model.SubmitInput{Content: "删除键盘笔记", SourceMessageID: "msg_delete"})
	claimTask(t, svc, delTask, "worker-1")
	cur, _ = svc.GetDocument(ctx, doc2.ID)
	applyPlan(t, svc, delTask, "worker-1", model.WritePlan{Summary: "软删除", Operations: []model.PlanOperation{{
		Action: "soft_delete", DocumentID: doc2.ID, BaseVersion: pint(cur.Version), Reason: "用户要求删除",
	}}})
	delDoc, _ := svc.GetDocument(ctx, doc2.ID)
	checkMovedFiles := func() {
		t.Helper()
		if _, err := svc.ReadRevision(ctx, doc2.ID, 1, ""); err != nil {
			t.Errorf("historical snapshot after move: %v", err)
		}
		result, err := svc.ReadDocumentInternal(ctx, model.ReadRequest{DocumentID: doc2.ID}, true)
		if err != nil || len(result.Attachments) != 1 || !strings.Contains(result.ExtractedText[result.Attachments[0].ID], "青轴") {
			t.Errorf("extracted attachment after move: %v", err)
			return
		}
		if _, err := os.Stat(filepath.Join(cfg.DataDir, result.Attachments[0].RelativePath)); err != nil {
			t.Error(err)
		}
	}
	checkMovedFiles()
	if delDoc.Status != "deleted" || !strings.HasPrefix(delDoc.Path, "trash/") {
		t.Fatalf("soft delete state wrong: %+v", delDoc)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "documents", doc2.ID, "document.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("document directory still present after soft delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "trash", doc2.ID, "document.md")); err != nil {
		t.Fatalf("trash copy missing: %v", err)
	}
	if _, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc2.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("soft-deleted read should be not found, got %v", err)
	}
	restoreTask := submitTask(t, svc, model.SubmitInput{Content: "恢复键盘笔记", SourceMessageID: "msg_restore"})
	claimTask(t, svc, restoreTask, "worker-1")
	applyPlan(t, svc, restoreTask, "worker-1", model.WritePlan{Summary: "恢复", Operations: []model.PlanOperation{{
		Action: "restore", DocumentID: doc2.ID, BaseVersion: pint(delDoc.Version), Reason: "用户要求恢复",
	}}})
	restored, _ := svc.GetDocument(ctx, doc2.ID)
	checkMovedFiles()
	if restored.Status != "active" || restored.Path != "documents/"+doc2.ID+"/document.md" {
		t.Fatalf("restore failed: %+v", restored)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "trash", doc2.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("trash directory still present after restore: %v", err)
	}
	if hits, _ := svc.Search(ctx, model.SearchRequest{Query: "青轴"}); len(hits) == 0 {
		t.Fatalf("restored document not searchable")
	}

	// External file drift hides document and reports a drift error.
	bodyPath := filepath.Join(cfg.DataDir, filepath.FromSlash(restored.Path))
	b, _ := os.ReadFile(bodyPath)
	if err := os.WriteFile(bodyPath, append(b, []byte("\n外部改动")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: doc2.ID}); !errors.Is(err, ErrFileDrift) {
		t.Fatalf("expected file drift, got %v", err)
	}
	driftDoc, _ := svc.GetDocument(ctx, doc2.ID)
	if driftDoc.Status != "pending_review" {
		t.Fatalf("drift doc not marked pending_review: %+v", driftDoc)
	}
	if hits, _ := svc.Search(ctx, model.SearchRequest{Query: "青轴"}); len(hits) != 0 {
		t.Fatalf("drift doc should be hidden from search: %+v", hits)
	}
}

func TestBackupRestorePurgeAndMarkerRotation(t *testing.T) {
	svc, cfg, _ := newTestService(t)
	cfg.BackupRetain = 2
	svc.cfg.BackupRetain = 2
	ctx := context.Background()
	objStore, err := NewLocalObjectStore(filepath.Join(t.TempDir(), "objects"))
	if err != nil {
		t.Fatal(err)
	}
	svc.SetObjectStore(objStore)

	createDoc := func(content, title, body string) model.Document {
		t.Helper()
		task := submitTask(t, svc, model.SubmitInput{Content: content, SourceMessageID: "msg_" + title})
		claimTask(t, svc, task, "worker-1")
		res := applyPlan(t, svc, task, "worker-1", model.WritePlan{Summary: "创建 " + title, Operations: []model.PlanOperation{{
			Action: "create", Title: pstr(title), Summary: pstr("关于" + title + "的资料"), Type: pstr("note"), Body: pstr(body),
		}}})
		return res.Documents[0]
	}
	keepDoc := createDoc("保存公开调研", "公开调研记录", "# 公开调研记录\n\n保留内容：NAS 硬盘。")
	secretDoc := createDoc("保存临时敏感资料", "临时敏感资料", "# 临时敏感资料\n\n待永久清除的正文内容。")

	// Backup A contains secretDoc.
	resA, err := svc.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if resA.Retained != 1 {
		t.Fatalf("expected 1 retained backup, got %d", resA.Retained)
	}
	// Permanent purge requires an active worker task whose original user
	// words explicitly request irreversible deletion.
	purgeTask := submitTask(t, svc, model.SubmitInput{
		Content: "请彻底删除临时敏感资料，永久清除不要保留", SourceMessageID: "msg_purge", ContextText: "待清除的工作端摘录",
		TargetDocumentID: secretDoc.ID,
	})
	claimTask(t, svc, purgeTask, WorkerOwner)
	if err := svc.PurgeDocument(ctx, purgeTask, secretDoc.ID, "memory-manager", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unconfirmed purge should be forbidden, got %v", err)
	}
	if err := svc.PurgeDocument(ctx, "not-the-current-task", secretDoc.ID, "memory-manager", true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("purge with wrong task should be forbidden, got %v", err)
	}
	if err := svc.PurgeDocument(ctx, purgeTask, secretDoc.ID, "memory-manager", true); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if got, err := svc.GetTaskForAgent(ctx, purgeTask); err != nil || got.ContextText != "" {
		t.Fatalf("context retained after purge: %v", err)
	}
	if st, err := svc.TaskStatus(ctx, purgeTask); err != nil || st.Task.Status != "running" || st.Task.Content != "" {
		t.Fatalf("purge task should remain runnable with scrubbed text: %v %+v", err, st.Task)
	}
	if err := svc.CompleteTaskNoWrite(ctx, purgeTask, WorkerOwner, "已按用户明确要求永久清除", nil, nil); err != nil {
		t.Fatalf("complete after purge: %v", err)
	}
	if st, err := svc.TaskStatus(ctx, purgeTask); err != nil || st.Task.Status != "completed" {
		t.Fatalf("purge task not completed: %v %+v", err, st)
	}
	if _, err := svc.GetDocument(ctx, secretDoc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("purged doc still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "documents", secretDoc.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("purged files still present: %v", err)
	}
	if hits, _ := svc.Search(ctx, model.SearchRequest{Query: "待永久清除"}); len(hits) != 0 {
		t.Fatalf("purged content still searchable: %+v", hits)
	}
	markerBytes, err := objStore.Get(ctx, purgeMarkerKey)
	if err != nil || !strings.Contains(string(markerBytes), secretDoc.ID) || strings.Contains(string(markerBytes), "待永久清除") {
		t.Fatalf("purge marker invalid: %v %s", err, markerBytes)
	}
	// Restoring old backup A must replay marker and not resurrect the document.
	restoreTarget := filepath.Join(t.TempDir(), "restored-data")
	if err := svc.RestoreBackup(ctx, resA.BackupID, restoreTarget, false); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restoredStore, err := store.Open(restoreTarget)
	if err != nil {
		t.Fatal(err)
	}
	cfg2 := cfg
	cfg2.DataDir = restoreTarget
	cfg2.BackupDir = filepath.Join(restoreTarget, "backups")
	restoredSvc := New(cfg2, restoredStore)
	defer restoredSvc.Close()
	if id, err := restoredSvc.ServiceState(ctx, "restore_review"); err != nil || id != resA.BackupID {
		t.Fatalf("missing restore guard %q %v", id, err)
	}
	if _, err := restoredSvc.GetDocument(ctx, secretDoc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("purged doc resurrected after restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(restoreTarget, "documents", secretDoc.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("purged files resurrected after restore: %v", err)
	}
	if d, err := restoredSvc.GetDocument(ctx, keepDoc.ID); err != nil || d.Title != keepDoc.Title {
		t.Fatalf("retained doc missing after restore: %v %+v", err, d)
	}
	if hits, err := restoredSvc.Search(ctx, model.SearchRequest{Query: "NAS 硬盘"}); err != nil || len(hits) == 0 {
		t.Fatalf("search broken after restore: %v %+v", err, hits)
	}

	// Create backups B and C without secretDoc. With retention=2, A is dropped
	// when C is uploaded, and the marker may then be pruned.
	if _, err := svc.BackupNow(ctx); err != nil {
		t.Fatal(err)
	}
	resC, err := svc.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if resC.Retained != 2 {
		t.Fatalf("expected 2 retained backups, got %d", resC.Retained)
	}
	objs, _ := objStore.List(ctx, "backups/")
	archives := 0
	for _, o := range objs {
		if strings.HasSuffix(o.Key, "/backup.tar.gz") {
			archives++
		}
	}
	if archives != 2 {
		t.Fatalf("expected 2 backup archives retained, got %d (%+v)", archives, objs)
	}
	markers, err := svc.GetPurgeMarkers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 0 {
		t.Fatalf("purge marker should be pruned after old backups rotate out: %+v", markers)
	}
	markerBytes, _ = objStore.Get(ctx, purgeMarkerKey)
	if strings.Contains(string(markerBytes), secretDoc.ID) {
		t.Fatalf("pruned marker still contains document id: %s", markerBytes)
	}
}

func TestHistoricalSearchAndTaskValidation(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	task := submitTask(t, svc, model.SubmitInput{Content: "保存历史价格", SourceMessageID: "msg_hist"})
	claimTask(t, svc, task, "worker-1")
	res := applyPlan(t, svc, task, "worker-1", model.WritePlan{Summary: "保存历史价格", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("2025 硬盘价格"), Summary: pstr("2025 年度的硬盘价格记录"), Type: pstr("research"),
		Body: pstr("# 2025 硬盘价格\n\n2025 年 4TB 硬盘约 600 元。"), ValidFrom: pstr("2025-01-01"), ValidUntil: pstr("2025-12-31"),
	}}})
	doc := res.Documents[0]
	hits, err := svc.Search(ctx, model.SearchRequest{Query: "硬盘价格", AsOf: "2025-06-01"})
	if err != nil || len(hits) == 0 || hits[0].DocumentID != doc.ID || hits[0].Version != 1 {
		t.Fatalf("as_of historical search failed: %v %+v", err, hits)
	}
	hits, err = svc.Search(ctx, model.SearchRequest{Query: "硬盘价格", AsOf: "2026-06-01"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expired validity should not match as_of: %v %+v", err, hits)
	}
	// Current search excludes expired docs.
	hits, err = svc.Search(ctx, model.SearchRequest{Query: "硬盘价格"})
	if err != nil || len(hits) != 0 {
		t.Fatalf("expired doc should not be current: %v %+v", err, hits)
	}

	// Invalid input and permissions.
	if _, err := svc.Submit(ctx, model.SubmitInput{Content: "   "}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty content should be invalid: %v", err)
	}
	if _, err := svc.Submit(ctx, model.SubmitInput{Content: "x", CallerID: "someone-else"}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("foreign caller should be forbidden: %v", err)
	}
	// Task history includes revisions.
	st, err := svc.TaskStatus(ctx, task)
	if err != nil || len(st.Revisions) != 1 || st.Revisions[0].NewVersion != 1 {
		t.Fatalf("task status revisions wrong: %v %+v", err, st)
	}
	// Build plan JSON compatibility sanity check.
	if _, err := json.Marshal(st.Task); err != nil {
		t.Fatal(err)
	}
}

func TestClaimTaskOnEmptyQueueReturnsErrNoTask(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := svc.ClaimTask(context.Background(), WorkerOwner, 900); !errors.Is(err, ErrNoTask) {
		t.Fatalf("empty queue should return ErrNoTask, got %v", err)
	}
}
