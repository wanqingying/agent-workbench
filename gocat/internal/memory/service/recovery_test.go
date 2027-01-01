package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
)

func simulateCommitAnchor(t *testing.T, svc *Service, taskID string, plan model.WritePlan) commitPlan {
	t.Helper()
	ctx := context.Background()
	task, err := svc.GetTaskForAgent(ctx, taskID)
	if err != nil {
		t.Fatal(err)
	}
	cp, err := svc.prepareCommitPlan(task, plan)
	if err != nil {
		t.Fatal(err)
	}
	cpJSON, _ := json.Marshal(cp)
	filesJSON, _ := json.Marshal(cp.Files)
	tx, err := svc.store.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE memory_tasks SET status='committing', plan_json=?, file_operations_json=?, updated_at=? WHERE id=?`,
		string(cpJSON), string(filesJSON), now(), taskID); err != nil {
		t.Fatal(err)
	}
	for _, op := range cp.Operations {
		if op.Previous != nil {
			if _, err := tx.Exec(`UPDATE documents SET status='updating', updated_at=? WHERE id=?`, now(), op.DocumentID); err != nil {
				t.Fatal(err)
			}
		} else {
			f := op.Final
			if _, err := tx.Exec(`INSERT INTO documents(id,path,title,summary,type,tags_json,links_json,sources_json,visibility,status,content_hash,version,created_at,updated_at,verified_at,applicability_json,valid_from,valid_until,deleted_at)
				VALUES(?,?,?,?,?,?,?,?,?,'updating',?,?,?,?,?,?,?,?,NULL)`,
				f.ID, f.Path, f.Title, f.Summary, f.Type, mustJSON(f.Tags), mustJSON(f.Links), mustJSON(f.Sources), f.Visibility,
				f.ContentHash, f.Version, f.CreatedAt, now(), nullString(f.VerifiedAt), mustJSON(f.Applicability), nullString(f.ValidFrom), nullString(f.ValidUntil)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return cp
}

func TestRecoveryCompletesAndRollsBackCommittingPlans(t *testing.T) {
	svc, cfg, _ := newTestService(t)
	ctx := context.Background()
	task1 := submitTask(t, svc, model.SubmitInput{Content: "保存恢复测试文档", SourceMessageID: "msg_recovery_seed"})
	claimTask(t, svc, task1, "worker-1")
	seed := applyPlan(t, svc, task1, "worker-1", model.WritePlan{Summary: "seed", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("恢复测试"), Summary: pstr("用于验证提交中断恢复。"), Type: pstr("note"),
		Body: pstr("# 恢复测试\n\n旧正文，原始版本。\n"),
	}}}).Documents[0]

	// Case 1: crash after anchor and one published file; recovery completes.
	task2 := submitTask(t, svc, model.SubmitInput{Content: "更新恢复测试文档", SourceMessageID: "msg_recovery_update"})
	claimTask(t, svc, task2, "worker-1")
	cp := simulateCommitAnchor(t, svc, task2, model.WritePlan{Summary: "更新正文", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: seed.ID, BaseVersion: pint(1), Body: pstr("# 恢复测试\n\n新正文，应在恢复后生效。\n"),
	}}})
	if len(cp.Files) < 2 {
		t.Fatalf("expected body and snapshot file ops, got %+v", cp.Files)
	}
	if err := svc.publishWriteFile(&cp.Files[0]); err != nil {
		t.Fatal(err)
	}
	// Document is hidden while committing.
	if d, _ := svc.GetDocument(ctx, seed.ID); d.Status != "updating" {
		t.Fatalf("anchor did not mark document updating: %+v", d)
	}
	_ = svc.Close()
	st2, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	svc2 := New(cfg, st2)
	t.Cleanup(func() { _ = svc2.Close() })
	if err := svc2.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	st2Task, err := svc2.TaskStatus(ctx, task2)
	if err != nil || st2Task.Task.Status != "completed" {
		t.Fatalf("recovered task status: %v %+v", err, st2Task.Task)
	}
	recoveredDoc, err := svc2.GetDocument(ctx, seed.ID)
	if err != nil || recoveredDoc.Version != 2 || recoveredDoc.Status != "active" {
		t.Fatalf("recovered doc metadata wrong: %v %+v", err, recoveredDoc)
	}
	rr, err := svc2.ReadDocument(ctx, model.ReadRequest{DocumentID: seed.ID})
	if err != nil || !contains(rr.Body, "新正文") {
		t.Fatalf("recovered body wrong: %v %q", err, rr.Body)
	}

	// Case 2: crash after anchor but staged files are gone before any file was
	// published. Recovery rolls back visibility and fails the task.
	task3 := submitTask(t, svc2, model.SubmitInput{Content: "再次更新恢复测试文档", SourceMessageID: "msg_recovery_rollback"})
	claimTask(t, svc2, task3, "worker-1")
	_ = simulateCommitAnchor(t, svc2, task3, model.WritePlan{Summary: "will fail", Operations: []model.PlanOperation{{
		Action: "update", DocumentID: seed.ID, BaseVersion: pint(2), Body: pstr("不应发布"),
	}}})
	if err := os.RemoveAll(filepath.Join(cfg.DataDir, "tmp", task3)); err != nil {
		t.Fatal(err)
	}
	_ = svc2.Close()
	st3, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	svc3 := New(cfg, st3)
	defer svc3.Close()
	if err := svc3.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	st3Task, _ := svc3.TaskStatus(ctx, task3)
	if st3Task.Task.Status != "failed" {
		t.Fatalf("expected failed task after unrecoverable commit, got %+v", st3Task.Task)
	}
	rolled, err := svc3.GetDocument(ctx, seed.ID)
	if err != nil || rolled.Status != "active" || rolled.Version != 2 {
		t.Fatalf("rollback did not restore previous active version: %v %+v", err, rolled)
	}
	rr, err = svc3.ReadDocument(ctx, model.ReadRequest{DocumentID: seed.ID})
	if err != nil || !contains(rr.Body, "新正文") || contains(rr.Body, "不应发布") {
		t.Fatalf("rollback body wrong: %v %q", err, rr.Body)
	}
	var tasks []model.Task
	tasks, _ = listTasksTx(st3.DB, `SELECT `+taskCols+` FROM memory_tasks WHERE id=?`, task3)
	if len(tasks) != 1 || tasks[0].Error == "" {
		t.Fatalf("failed task missing error: %+v", tasks)
	}
	_ = errors.Is
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
