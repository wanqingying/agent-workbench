package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gocat/internal/memory/model"
)

type turnReader struct{ turns []Turn }

func (r *turnReader) ReadSession(context.Context, string, string, string, int) (map[string]any, error) {
	return nil, ErrForbidden
}
func (r *turnReader) Turns(_ context.Context, directory, session, after, end string, _ int64) ([]Turn, error) {
	var turns []Turn
	for _, v := range r.turns {
		if after != "" {
			if after == v.Boundary {
				after = ""
			}
			continue
		}
		turn := v
		turn.Messages = append([]Evidence(nil), v.Messages...)
		turns = append(turns, turn)
		if v.Boundary == end {
			break
		}
	}
	return turns, nil
}
func setupTurns(t *testing.T) (*Service, *turnReader, time.Time) {
	t.Helper()
	s, _, _ := newTestService(t)
	s.cfg.ProactiveDirectory = "/pilot"
	at := time.Now().Add(-4 * time.Hour)
	if _, err := s.Activation(at); err != nil {
		t.Fatal(err)
	}
	r := &turnReader{}
	s.SourceReader = r
	return s, r, at
}
func (r *turnReader) add(at time.Time, text string) {
	n := len(r.turns)
	r.turns = append(r.turns, Turn{Start: at.UnixMilli(), End: at.UnixMilli() + 1, Boundary: fmt.Sprint("idle", n), Messages: []Evidence{{ID: fmt.Sprint("msg", n), Text: text, Type: "user"}}})
}
func checkDue(t *testing.T, s *Service, r *turnReader, at time.Time) {
	t.Helper()
	v := r.turns[len(r.turns)-1]
	if _, err := s.CheckSession(t.Context(), "ses", v.End, v.Start, v.End, at); err != nil {
		t.Fatal(err)
	}
}
func claimAuto(t *testing.T, s *Service) model.Task {
	t.Helper()
	task, err := s.ClaimTask(t.Context(), WorkerOwner, 900)
	if err != nil || task.SourceClient != "increment" {
		t.Fatalf("claim %v %+v", err, task)
	}
	return task
}
func emptyQueue(t *testing.T, s *Service) {
	t.Helper()
	if v, err := s.ClaimTask(t.Context(), WorkerOwner, 900); !errors.Is(err, ErrNoTask) {
		t.Fatalf("unexpected claim: %v %+v", err, v)
	}
}
func TestNoWriteAdvancesPastGitProgress(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	r.add(at, "快进合并到 main，本地领先 8 个提交")
	checkDue(t, s, r, at.Add(time.Hour))
	task := claimAuto(t, s)
	if _, err := s.ReadIncrement(ctx, task, "", 20, "", 0); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteTaskNoWrite(ctx, task.ID, task.LeaseOwner, "仅临时 Git 进度", nil, nil); err != nil {
		t.Fatal(err)
	}
	checkDue(t, s, r, at.Add(2*time.Hour))
	emptyQueue(t, s)
	var count int
	if err := s.store.DB.QueryRow(`SELECT count(*) FROM documents`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unexpected documents: %d, %v", count, err)
	}
	r.add(at.Add(2*time.Hour), "推送后重启暴露了启动顺序问题，需先检查依赖服务就绪")
	checkDue(t, s, r, at.Add(3*time.Hour))
	next := claimAuto(t, s)
	if next.SourceBoundary != r.turns[1].Boundary {
		t.Fatal("new evidence was skipped")
	}
}

func TestIncrementRecallCorrectionUndo(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	r.add(at, "备份验收要试恢复")
	r.add(at.Add(time.Minute), "还要核对样本，目录是临时的")
	checkDue(t, s, r, at.Add(31*time.Minute))
	emptyQueue(t, s)
	at = at.Add(31*time.Minute + time.Millisecond)
	checkDue(t, s, r, at)
	checkDue(t, s, r, at)
	task := claimAuto(t, s)
	emptyQueue(t, s)
	read := func(cursor string) {
		t.Helper()
		if _, err := s.ReadIncrement(ctx, task, cursor, 1, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.ReadIncrement(ctx, task, "1", 1, "", 0); err == nil {
		t.Fatal("skipped first page")
	}
	read("")
	op := model.PlanOperation{Action: "create", Title: pstr("备份验收：怎样确认能恢复"), Summary: pstr("上传成功后检查备份能不能用"), Type: pstr("procedure"), Body: pstr("试恢复后核对样本，不固定目录。"), ValidFrom: pstr("2025-01-01"), Sources: psources([]model.Source{{Kind: "session", SessionID: "ses", MessageID: "msg1"}})}
	write := func() error {
		return s.SubmitPlan(ctx, task.ID, task.LeaseOwner, model.WritePlan{Operations: []model.PlanOperation{op}})
	}
	if write() == nil || s.CompleteTaskNoWrite(ctx, task.ID, task.LeaseOwner, "", nil, nil) == nil {
		t.Fatal("partial coverage accepted")
	}
	read("1")
	op.VerifiedAt = pstr(now())
	if write() == nil {
		t.Fatal("verified procedure accepted without tool evidence")
	}
	op.VerifiedAt = nil
	op.Action = "soft_delete"
	if !errors.Is(write(), ErrForbidden) {
		t.Fatal("automatic deletion")
	}
	op.Action = "create"
	(*op.Sources)[0].SnapshotPath = "injected"
	if !errors.Is(write(), ErrForbidden) {
		t.Fatal("injected path")
	}
	(*op.Sources)[0].SnapshotPath = ""
	r.add(at.Add(time.Minute), "新版要核对归档清单")
	if err := write(); err != nil {
		t.Fatal(err)
	}
	var doc string
	for _, q := range []string{"备份验收", "怎样确认能恢复", "检查这份备份能不能用"} {
		hits, err := s.Search(ctx, model.SearchRequest{Query: q})
		if err != nil || len(hits) != 1 || hits[0].Version != 1 {
			t.Fatalf("%s: %v %+v", q, err, hits)
		}
		doc = hits[0].DocumentID
	}
	checkDue(t, s, r, at.Add(time.Hour))
	task = claimAuto(t, s)
	read("")
	op = model.PlanOperation{Action: "update", DocumentID: doc, BaseVersion: pint(1), Body: pstr("试恢复后核对归档清单"), ValidFrom: pstr("2026-01-01"), Sources: psources([]model.Source{{Kind: "session", SessionID: "ses", MessageID: "msg2"}})}
	if err := write(); err != nil {
		t.Fatal(err)
	}
	for _, v := range []struct {
		date    string
		version int
	}{{"2025-02-01", 1}, {"2026-02-01", 2}} {
		hits, err := s.Search(ctx, model.SearchRequest{Query: "备份验收", AsOf: v.date})
		if err != nil || len(hits) != 1 || hits[0].Version != v.version {
			t.Fatalf("%v %+v", err, hits)
		}
		out, err := s.ReadDocument(ctx, model.ReadRequest{DocumentID: doc, Version: v.version})
		if err != nil || strings.Contains(out.Body, "归档清单") != (v.version == 2) {
			t.Fatalf("%v %+v", err, out)
		}
	}
	if hits, err := s.Search(ctx, model.SearchRequest{Query: "样本", AsOf: "2026-06-01"}); err != nil || len(hits) != 0 {
		t.Fatalf("stale keyword: %v %+v", err, hits)
	}
	changes, err := s.Activity(ActivityQuery{Session: "ses"})
	if err != nil || len(changes) != 2 || !strings.Contains(string(changes[0].Revisions), doc) {
		t.Fatalf("changes: %v %+v", err, changes)
	}
	undo := submitTask(t, s, model.SubmitInput{Content: "撤销刚才的自动整理", SourceMessageID: "undo"})
	claimTask(t, s, undo, WorkerOwner)
	if err = s.Undo(ctx, undo, task.ID, doc); err != nil {
		t.Fatal(err)
	}
	out, err := s.ReadDocument(ctx, model.ReadRequest{DocumentID: doc})
	if err != nil || out.Document.Version != 3 || !strings.Contains(out.Body, "样本") {
		t.Fatalf("undo: %v %+v", err, out)
	}
	if s.Undo(ctx, undo, task.ID, doc) == nil {
		t.Fatal("replayed undo")
	}
	checkDue(t, s, r, at.Add(2*time.Hour))
	emptyQueue(t, s)
}

func TestPolicyRetryBudgetAndScope(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	r.add(at, "保留B")
	checkDue(t, s, r, at.Add(time.Hour))
	old := claimAuto(t, s)
	if _, err := s.SetPolicy("ses", 0, false, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	r.add(at.Add(65*time.Minute), "不读C")
	if _, err := s.ReadIncrement(ctx, old, "", 20, "", 0); err == nil {
		t.Fatal("read while closed")
	}
	if err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if p, err := s.SetPolicy("ses", 0, true, at); err != nil || p.Enabled {
		t.Fatal("stale switch")
	}
	if _, err := s.SetPolicy("ses", 1, true, at.Add(70*time.Minute)); err != nil {
		t.Fatal(err)
	}
	r.add(at.Add(71*time.Minute), "保留E")
	checkDue(t, s, r, at.Add(2*time.Hour))
	s.cfg.ProactiveDirectory = "/other"
	emptyQueue(t, s)
	s.cfg.ProactiveDirectory = "/pilot"
	task := claimAuto(t, s)
	page, err := s.ReadIncrement(ctx, task, "", 10, "", 0)
	if err != nil || !strings.Contains(fmt.Sprint(page), "保留B") || !strings.Contains(fmt.Sprint(page), "保留E") || strings.Contains(fmt.Sprint(page), "不读C") {
		t.Fatalf("bad interval: %v %+v", err, page)
	}
	if err = s.ReleaseTaskForRetry(ctx, task.ID, task.LeaseOwner, "retry"); err != nil {
		t.Fatal(err)
	}
	retry := claimAuto(t, s)
	if s.HeartbeatTask(ctx, task.ID, task.LeaseOwner, 900) == nil || s.CompleteTaskNoWrite(ctx, retry.ID, retry.LeaseOwner, "", nil, nil) == nil {
		t.Fatal("old attempt accepted")
	}
	if err = s.MarkWaitingForSource(ctx, retry.ID, retry.LeaseOwner, "补证"); err != nil {
		t.Fatal(err)
	}
	if notice, err := s.Notice(); err != nil || !strings.Contains(notice, "等待补证") {
		t.Fatalf("missing notice: %s %v", notice, err)
	}
	if notice, err := s.Notice(); err != nil || notice != "" {
		t.Fatalf("duplicate notice: %s %v", notice, err)
	}
	s.cfg.DailyTokens = 10
	if err = s.RecordUsage(task.ID, map[string]Usage{"reply": {Day: now()[:10], Tokens: 12}}); err != nil {
		t.Fatal(err)
	}
	r.add(at.Add(130*time.Minute), "补充纠错")
	if err = s.Hint("ses", "msg3", "correction"); err != nil {
		t.Fatal(err)
	}
	checkDue(t, s, r, at.Add(131*time.Minute))
	urgent := claimAuto(t, s)
	if _, err = s.ReadIncrement(ctx, urgent, "", 20, "", 0); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteTaskNoWrite(ctx, urgent.ID, urgent.LeaseOwner, "无变化", nil, nil); err != nil {
		t.Fatal(err)
	}
	r.add(at.Add(140*time.Minute), "普通任务")
	checkDue(t, s, r, at.Add(3*time.Hour))
	emptyQueue(t, s)
	s.cfg.DailyTokens = 0
	next := claimAuto(t, s)
	if next.Attempts != 1 {
		t.Fatal("deferral consumed attempt")
	}
}

func TestForgetAfterDiscoveryAndRebuild(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	r.add(at, "旧资料不能重新收录")
	checkDue(t, s, r, at.Add(time.Hour))
	task := claimAuto(t, s)
	if _, err := s.ReadIncrement(ctx, task, "", 1, "", 0); err != nil {
		t.Fatal(err)
	}
	op := model.PlanOperation{Action: "create", Title: pstr("旧资料"), Summary: pstr("历史记录"), Body: pstr("旧资料不能重新收录"), Sources: psources([]model.Source{{Kind: "session", SessionID: "ses", MessageID: "msg0"}})}
	status := applyPlan(t, s, task.ID, task.LeaseOwner, model.WritePlan{Operations: []model.PlanOperation{op}})
	doc := status.Documents[0]
	id := submitTask(t, s, model.SubmitInput{Content: "忘掉旧资料", TargetDocumentID: doc.ID, SourceMessageID: "forget"})
	for _, key := range []string{ExplicitSessionKey, IncrementSessionKey} {
		if err := s.SetServiceState(ctx, key, "old"); err != nil {
			t.Fatal(err)
		}
	}
	claimTask(t, s, id, WorkerOwner)
	if _, err := s.ReadDocument(ctx, model.ReadRequest{DocumentID: doc.ID, Version: 1}); err == nil {
		t.Fatal("pending history exposed")
	}
	if err := s.SubmitPlan(ctx, id, WorkerOwner, model.WritePlan{Operations: []model.PlanOperation{{Action: "soft_delete", DocumentID: doc.ID, BaseVersion: &doc.Version}}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{ExplicitSessionKey, IncrementSessionKey} {
		if id, err := s.ServiceState(ctx, key); err != nil || id != "" {
			t.Fatalf("manager retained after forget: %s %v", id, err)
		}
	}
	if err := s.RebuildFTS(ctx); err != nil {
		t.Fatal(err)
	}
	if hits, err := s.Search(ctx, model.SearchRequest{Query: "旧资料"}); err != nil || len(hits) != 0 {
		t.Fatalf("%v %+v", err, hits)
	}
	old, err := s.TaskStatus(ctx, task.ID)
	if err != nil || len(old.Documents) != 0 || len(old.Revisions) != 0 {
		t.Fatalf("status leak %v %+v", err, old)
	}
	b, err := s.loadBatch(ctx, "ses", "", "", at.UnixMilli())
	if err != nil || len(b.Messages) != 0 {
		t.Fatalf("reimport %v %+v", err, b)
	}
}
