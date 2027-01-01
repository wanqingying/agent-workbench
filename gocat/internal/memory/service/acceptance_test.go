package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocat/internal/memory/model"
)

type markerGetErrorStore struct {
	ObjectStore
	err error
}

func (m markerGetErrorStore) Get(ctx context.Context, key string) ([]byte, error) {
	if key == purgeMarkerKey {
		return nil, m.err
	}
	return m.ObjectStore.Get(ctx, key)
}

func TestSubmissionEvidence(t *testing.T) {
	svc, _, _ := newTestService(t)
	if _, err := svc.Submit(t.Context(), model.SubmitInput{Content: "请永久清除不要保留", SourceClient: "remote:test", Attachments: []model.AttachmentInput{{OriginalName: "archive.md", Upload: []byte("data")}}}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted mixed purge and upload", err)
	}
	in := model.SubmitInput{SourceClient: "remote:test", Content: "记住刚才的流程"}
	for _, evidence := range []string{`{"password":"hunter2"}`, strings.Repeat("x", 256*1024)} {
		in.ContextText = evidence
		if _, err := svc.Submit(t.Context(), in); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid context: %v", err)
		}
	}
	seen := map[string]bool{}
	for _, evidence := range []string{"", "先构建", "先构建，再验收"} {
		in.ContextText = evidence
		first, err := svc.Submit(t.Context(), in)
		if err != nil || seen[first.TaskID] {
			t.Fatalf("lost distinct submission: %v", err)
		}
		seen[first.TaskID] = true
		retry, err := svc.Submit(t.Context(), in)
		if err != nil || retry.TaskID != first.TaskID {
			t.Fatalf("retry not deduplicated: %v", err)
		}
	}
}

func TestSubmitRejectsCredentialsAndProtectedAttachmentPaths(t *testing.T) {
	svc, cfg, allowed := newTestService(t)
	ctx := context.Background()
	if _, err := svc.Submit(ctx, model.SubmitInput{Content: "记住 api_key=sk-1234567890abcdefghijklmnop"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("credential content should be rejected: %v", err)
	}
	if _, err := svc.Submit(ctx, model.SubmitInput{Content: "普通提交", Hint: `{"password": "hunter2"}`}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("credential hint should be rejected: %v", err)
	}
	// Even if the service data dir is explicitly configured as an allowed
	// attachment root, its internal token must never be copied into inbox.
	svc.cfg.AttachmentRoots = []string{cfg.DataDir, cfg.BackupDir, cfg.OpenCodeWorkDir, allowed}
	token := filepath.Join(cfg.DataDir, "config", "internal-token")
	if _, err := svc.Submit(ctx, model.SubmitInput{
		Content: "普通提交", Attachments: []model.AttachmentInput{{Path: token, OriginalName: "token.txt", MediaType: "text/plain"}},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("protected token path should be forbidden, got %v", err)
	}
	workSecret := filepath.Join(cfg.OpenCodeWorkDir, ".opencode", "secret.txt")
	if err := os.MkdirAll(filepath.Dir(workSecret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(workSecret, []byte("workdir secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Submit(ctx, model.SubmitInput{
		Content: "普通提交", Attachments: []model.AttachmentInput{{Path: workSecret, OriginalName: "secret.txt"}},
	}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("OpenCode workdir file should be forbidden, got %v", err)
	}
	svc.cfg.AttachmentRoots = append(svc.cfg.AttachmentRoots, cfg.IncrementWorkDir())
	if err := os.MkdirAll(cfg.IncrementWorkDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	inc := filepath.Join(cfg.IncrementWorkDir(), "opencode.jsonc")
	if err := os.WriteFile(inc, []byte("test config"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Submit(ctx, model.SubmitInput{Content: "普通提交", Attachments: []model.AttachmentInput{{Path: inc}}}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("increment workdir file should be forbidden, got %v", err)
	}
}

func TestSearchDetectsDriftAndAttachmentSnippet(t *testing.T) {
	svc, cfg, allowed := newTestService(t)
	ctx := context.Background()
	attPath := filepath.Join(allowed, "nvme-notes.txt")
	if err := os.WriteFile(attPath, []byte("附件专用词汇 X9000 的拆解步骤与注意事项"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := submitTask(t, svc, model.SubmitInput{
		Content: "保存附件检索测试", SourceMessageID: "msg_attachment_snippet",
		Attachments: []model.AttachmentInput{{Path: attPath, OriginalName: "nvme-notes.txt", MediaType: "text/plain"}},
	})
	claimTask(t, svc, task, WorkerOwner)
	status := applyPlan(t, svc, task, WorkerOwner, model.WritePlan{Summary: "创建附件文档", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("附件检索测试"), Summary: pstr("验证附件提取文本可检索并返回附件定位。"), Type: pstr("note"),
		Body: pstr("# 附件检索测试\n\n正文只有普通说明，不含型号。\n"),
	}}})
	doc := status.Documents[0]
	hits, err := svc.Search(ctx, model.SearchRequest{Query: "X9000 拆解"})
	if err != nil || len(hits) == 0 {
		t.Fatalf("attachment hit missing: %v %+v", err, hits)
	}
	if hits[0].DocumentID != doc.ID || hits[0].AttachmentID == "" || hits[0].AttachmentName != "nvme-notes.txt" {
		t.Fatalf("attachment locator missing: %+v", hits[0])
	}
	if !strings.Contains(hits[0].Snippet, "X9000") {
		t.Fatalf("attachment snippet should come from extracted text, got %q", hits[0].Snippet)
	}
	// External body drift must be detected by search, not just by read.
	bodyPath := filepath.Join(cfg.DataDir, filepath.FromSlash(doc.Path))
	if err := os.WriteFile(bodyPath, []byte("# 附件检索测试\n\n外部改写后的普通说明。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hits, err = svc.Search(ctx, model.SearchRequest{Query: "普通说明"})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.DocumentID == doc.ID {
			t.Fatalf("drifted document should not be returned by search: %+v", h)
		}
	}
	if cur, err := svc.GetDocument(ctx, doc.ID); err != nil || cur.Status != "pending_review" {
		t.Fatalf("drift should mark pending_review: %v %+v", err, cur)
	}
}

func TestRestoreFailsClosedOnPurgeMarkerReadError(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	local, err := NewLocalObjectStore(filepath.Join(t.TempDir(), "objects"))
	if err != nil {
		t.Fatal(err)
	}
	svc.SetObjectStore(local)
	task := submitTask(t, svc, model.SubmitInput{Content: "保存待清除测试", SourceMessageID: "msg_marker_error"})
	claimTask(t, svc, task, WorkerOwner)
	res := applyPlan(t, svc, task, WorkerOwner, model.WritePlan{Summary: "创建", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("待清除测试"), Summary: pstr("用于验证清除标记读取失败时恢复不复活。"), Type: pstr("note"),
		Body: pstr("# 待清除测试\n\n不可恢复的测试内容。\n"),
	}}})
	doc := res.Documents[0]
	backup, err := svc.BackupNow(ctx)
	if err != nil {
		t.Fatal(err)
	}
	purgeTask := submitTask(t, svc, model.SubmitInput{Content: "请彻底删除待清除测试", SourceMessageID: "msg_marker_purge", TargetDocumentID: doc.ID})
	claimTask(t, svc, purgeTask, WorkerOwner)
	if err := svc.PurgeDocument(ctx, purgeTask, doc.ID, "memory-manager", true); err != nil {
		t.Fatal(err)
	}
	if err := svc.CompleteTaskNoWrite(ctx, purgeTask, WorkerOwner, "已永久清除", nil, nil); err != nil {
		t.Fatal(err)
	}
	svc.SetObjectStore(markerGetErrorStore{ObjectStore: local, err: os.ErrPermission})
	target := filepath.Join(t.TempDir(), "restored")
	if err := svc.RestoreBackup(ctx, backup.BackupID, target, false); err == nil {
		t.Fatal("restore should fail when purge marker cannot be read")
	}
	if _, err := os.Stat(filepath.Join(target, "documents", doc.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore should not resurrect purged document: %v", err)
	}
}

func TestPurgeRequiresExplicitIntentInOriginalTaskText(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	task := submitTask(t, svc, model.SubmitInput{Content: "保存普通文档", SourceMessageID: "msg_soft_guard"})
	claimTask(t, svc, task, WorkerOwner)
	res := applyPlan(t, svc, task, WorkerOwner, model.WritePlan{Summary: "创建", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("普通文档"), Summary: pstr("不应仅凭模型布尔值被永久清除。"), Type: pstr("note"),
		Body: pstr("# 普通文档\n\n保留内容。\n"),
	}}})
	doc := res.Documents[0]
	ordinary := submitTask(t, svc, model.SubmitInput{Content: "把这篇资料删除吧", SourceMessageID: "msg_soft_delete_only", TargetDocumentID: doc.ID})
	claimTask(t, svc, ordinary, WorkerOwner)
	if err := svc.PurgeDocument(ctx, ordinary, doc.ID, "memory-manager", true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("ordinary delete words must not authorize permanent purge: %v", err)
	}
	if _, err := svc.GetDocument(ctx, doc.ID); err != nil {
		t.Fatalf("document should remain after rejected purge: %v", err)
	}
}

func TestRevisionReadUsesSnapshotsAndRestoreCreatesNewVersion(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	createTask := submitTask(t, svc, model.SubmitInput{Content: "创建版本测试", SourceMessageID: "msg_rev_create"})
	claimTask(t, svc, createTask, WorkerOwner)
	res := applyPlan(t, svc, createTask, WorkerOwner, model.WritePlan{Summary: "v1", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("版本测试"), Summary: pstr("第一版摘要"), Type: pstr("note"),
		Body: pstr("# 版本测试\n\n旧版本正文。\n"),
	}}})
	doc := res.Documents[0]
	updateTask := submitTask(t, svc, model.SubmitInput{Content: "更新版本测试", SourceMessageID: "msg_rev_update"})
	claimTask(t, svc, updateTask, WorkerOwner)
	applyPlan(t, svc, updateTask, WorkerOwner, model.WritePlan{Summary: "v2", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: doc.ID, BaseVersion: pint(1), Summary: pstr("第二版摘要"), Body: pstr("# 版本测试\n\n新版本正文。\n"),
	}}})
	old, err := svc.ReadRevision(ctx, doc.ID, 1, "")
	if err != nil || !strings.Contains(old.Body, "旧版本正文") || old.Document.Summary != "第一版摘要" {
		t.Fatalf("read revision 1 failed: %v %+v", err, old)
	}
	newer, err := svc.ReadRevision(ctx, doc.ID, 2, "")
	if err != nil || !strings.Contains(newer.Body, "新版本正文") {
		t.Fatalf("read revision 2 failed: %v %+v", err, newer)
	}
	// Restoring an old snapshot is a new revision, never an in-place rewrite.
	restoreTask := submitTask(t, svc, model.SubmitInput{Content: "恢复版本测试的旧版本", SourceMessageID: "msg_rev_restore"})
	claimTask(t, svc, restoreTask, WorkerOwner)
	restored := applyPlan(t, svc, restoreTask, WorkerOwner, model.WritePlan{Summary: "恢复 v1 内容为新版本", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: doc.ID, BaseVersion: pint(2), Summary: pstr("第一版摘要"), Body: pstr("# 版本测试\n\n旧版本正文。\n"), Reason: "恢复旧版本内容",
	}}})
	if len(restored.Documents) != 1 || restored.Documents[0].Version != 3 {
		t.Fatalf("restored version should be new version 3: %+v", restored.Documents)
	}
	v1Again, err := svc.ReadRevision(ctx, doc.ID, 1, "")
	if err != nil || !strings.Contains(v1Again.Body, "旧版本正文") {
		t.Fatalf("revision 1 changed after restore: %v %+v", err, v1Again)
	}
}

func TestWeeklyMaintenanceTaskPersistsAndDoesNotDuplicate(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	createTask := submitTask(t, svc, model.SubmitInput{Content: "保存周检资料", SourceMessageID: "msg_weekly"})
	claimTask(t, svc, createTask, WorkerOwner)
	applyPlan(t, svc, createTask, WorkerOwner, model.WritePlan{Summary: "创建", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("周检资料"), Summary: pstr("用于每周增量核对的任务。"), Type: pstr("note"),
		Body: pstr("# 周检资料\n\n内容。\n"),
	}}})
	created, err := svc.EnsureWeeklyMaintenanceTask(ctx)
	if err != nil || !created {
		t.Fatalf("first weekly task should be created: %v created=%v", err, created)
	}
	created, err = svc.EnsureWeeklyMaintenanceTask(ctx)
	if err != nil || created {
		t.Fatalf("second weekly check should not duplicate task: %v created=%v", err, created)
	}
	// Simulate a restart after a persisted old check timestamp: the state is
	// authoritative and the existing weekly task must not be duplicated.
	if err := svc.SetState(svc.store.DB, "last_maintenance_check", time.Now().UTC().Add(-8*24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	created, err = svc.EnsureWeeklyMaintenanceTask(ctx)
	if err != nil || created {
		t.Fatalf("expired state should still avoid duplicate same-week task: %v created=%v", err, created)
	}
	var count int
	if err := svc.store.DB.QueryRow(`SELECT count(*) FROM memory_tasks WHERE kind='maintenance'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected exactly one maintenance task, got %d (%v)", count, err)
	}
}

func TestPurgeLinkCleanupCreatesNewRevision(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	targetTask := submitTask(t, svc, model.SubmitInput{Content: "创建被引用文档", SourceMessageID: "msg_link_target"})
	claimTask(t, svc, targetTask, WorkerOwner)
	targetRes := applyPlan(t, svc, targetTask, WorkerOwner, model.WritePlan{Summary: "创建目标", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("被引用文档"), Summary: pstr("其他文档引用它。"), Type: pstr("note"),
		Body: pstr("# 被引用文档\n\n内容。\n"),
	}}})
	target := targetRes.Documents[0]
	refTask := submitTask(t, svc, model.SubmitInput{Content: "创建引用文档", SourceMessageID: "msg_link_ref"})
	claimTask(t, svc, refTask, WorkerOwner)
	refRes := applyPlan(t, svc, refTask, WorkerOwner, model.WritePlan{Summary: "创建引用", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("引用文档"), Summary: pstr("引用了另一篇文档。"), Type: pstr("note"),
		Body:  pstr("# 引用文档\n\n引用内容。\n"),
		Links: plinks([]model.Link{{DocumentID: target.ID, Relation: "supports"}}),
	}}})
	ref := refRes.Documents[0]
	if ref.Version != 1 || len(ref.Links) != 1 {
		t.Fatalf("seed reference wrong: %+v", ref)
	}
	purgeTask := submitTask(t, svc, model.SubmitInput{Content: "请永久删除被引用文档", SourceMessageID: "msg_link_purge", TargetDocumentID: target.ID})
	claimTask(t, svc, purgeTask, WorkerOwner)
	if err := svc.PurgeDocument(ctx, purgeTask, target.ID, "memory-manager", true); err != nil {
		t.Fatal(err)
	}
	if err := svc.CompleteTaskNoWrite(ctx, purgeTask, WorkerOwner, "已永久清除", nil, nil); err != nil {
		t.Fatal(err)
	}
	updated, err := svc.GetDocument(ctx, ref.ID)
	if err != nil || updated.Version != 2 || len(updated.Links) != 0 {
		t.Fatalf("referring document was not revised: %v %+v", err, updated)
	}
	revs, err := svc.DocumentHistory(ctx, ref.ID)
	if err != nil || len(revs) != 2 || revs[0].Operation != "purge_link_cleanup" || revs[0].NewVersion != 2 {
		t.Fatalf("link cleanup revision missing: %v %+v", err, revs)
	}
	if hits, err := svc.Search(ctx, model.SearchRequest{Query: "引用内容"}); err != nil || len(hits) == 0 || hits[0].DocumentID != ref.ID {
		t.Fatalf("referring document should remain searchable after revision: %v %+v", err, hits)
	}
}
