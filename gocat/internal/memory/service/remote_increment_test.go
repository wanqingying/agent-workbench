package service

import (
	"errors"
	"testing"
	"time"

	"gocat/internal/memory/model"
)

func TestMoveRetainsPrivacyAndInvalidatesLease(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	ms := at.UnixMilli()
	a, b := Binding{"pc", "a"}, Binding{"pc", "b"}
	r.add(at, "before")
	p, err := s.RemoteProgress(a, "ses", ms)
	if err != nil {
		t.Fatal(err)
	}
	batch, _ := Collect(r.turns, p)
	task, err := s.RegisterRange(ctx, a, "ses", batch.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.RemoteProgress(b, "ses", ms)
	if err != nil || p.Pending != "" || s.RemoteAttempt(a, "ses", task.ID, task.LeaseOwner) == nil {
		t.Fatal(p, err)
	}
	if _, err = s.RemotePolicy(b, "ses", p.Version, false, ms+10); err != nil {
		t.Fatal(err)
	}
	r.add(at.Add(time.Minute), "hidden")
	p, err = s.RemoteProgress(a, "ses", ms)
	if err != nil || p.Enabled || len(p.Exclusions) != 1 {
		t.Fatal(p, err)
	}
	if _, err = s.RemotePolicy(a, "ses", p.Version, true, ms+120000); err != nil {
		t.Fatal(err)
	}
	p, _ = s.RemoteProgress(a, "ses", ms)
	filtered, err := Collect(r.turns, p)
	if err != nil || len(filtered.Manifest.Messages) != 1 || filtered.Manifest.Messages[0] != "msg0" {
		t.Fatal(filtered, err)
	}
}

func TestChangedRangeRebuildsAtLastCheckpoint(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	a := Binding{"pc", "a"}
	p, _ := s.RemoteProgress(a, "ses", at.UnixMilli())
	r.add(at, "before")
	batch, _ := Collect(r.turns, p)
	task, e := s.RegisterRange(ctx, a, "ses", batch.Manifest)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.ReleaseTaskForRetry(ctx, task.ID, task.LeaseOwner, "edited"); e != nil {
		t.Fatal(e)
	}
	r.turns[0].Messages[0].Text = "after"
	batch, _ = Collect(r.turns, p)
	if _, e = s.RegisterRange(ctx, a, "ses", batch.Manifest); !errors.Is(e, ErrConflict) {
		t.Fatal(e)
	}
	p, e = s.RemoteProgress(a, "ses", at.UnixMilli())
	if e != nil || p.Pending != "" || p.After != "" {
		t.Fatal(p, e)
	}
	batch, _ = Collect(r.turns, p)
	next, e := s.RegisterRange(ctx, a, "ses", batch.Manifest)
	if e != nil || next.ID == task.ID {
		t.Fatal(next, e)
	}
}

func TestRemoteNoticePerDeviceAndCorrectionBudget(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	a := Binding{"pc", "demo"}
	p, err := s.RemoteProgress(a, "ses", at.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	r.add(at, "修正原操作")
	batch, err := Collect(r.turns, p)
	if err != nil {
		t.Fatal(err)
	}
	batch.Manifest.Correction = true
	task, err := s.RegisterRange(ctx, a, "ses", batch.Manifest)
	if err != nil || task.Priority != 55 {
		t.Fatal(err, task.Priority)
	}
	if err = s.MarkWaitingForSource(ctx, task.ID, task.LeaseOwner, "missing"); err != nil {
		t.Fatal(err)
	}
	for _, device := range []string{"pc", "office"} {
		if msg, err := s.DeviceNotice(device); err != nil || msg == "" {
			t.Fatal(msg, err)
		}
		if msg, err := s.DeviceNotice(device); err != nil || msg != "" {
			t.Fatal(msg, err)
		}
	}
	if msg, err := s.Notice(); err != nil || msg == "" {
		t.Fatal("center notice consumed", err)
	}
}

func TestVerifiedRequiresOwnSuccessfulCheck(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	a := Binding{"pc", "a"}
	p, _ := s.RemoteProgress(a, "ses", at.UnixMilli())
	r.add(at, "部署核验")
	good := `{"check":"health","success":true}`
	r.turns[0].Messages[0].Tools = []ToolEvidence{{ID: "bad", Status: "completed", Detail: "health: FAILED"}, {ID: "ok", Status: "completed", Detail: good}}
	batch, _ := Collect(r.turns, p)
	task, e := s.RegisterRange(ctx, a, "ses", batch.Manifest)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"", "bad", "ok"} {
		if _, e = batch.Read("", 1, id, 0); e != nil {
			t.Fatal(e)
		}
	}
	submit := func(tool, excerpt string) error {
		op := model.PlanOperation{Action: "create", Title: pstr("部署核验"), Summary: pstr("核实健康状态"), Type: pstr("procedure"), Body: pstr("检查健康状态"), VerifiedAt: pstr(now()), ValidFrom: pstr("2025-01-01"), Sources: psources([]model.Source{{Kind: "session", SessionID: task.SourceSessionID, MessageID: "msg0", Locator: tool, Excerpt: excerpt}})}
		receipt, err := batch.Result(batch, task.SourceSessionID, &model.WritePlan{Operations: []model.PlanOperation{op}})
		if err != nil {
			return err
		}
		return s.FinishRemote(ctx, a, "ses", task.ID, task.LeaseOwner, receipt, func() bool { return true })
	}
	if submit("bad", "health: FAILED") == nil || submit("bad", good) == nil || submit("ok", "部署核验") == nil {
		t.Fatal("unrelated proof accepted")
	}
	if e = submit("ok", good); e != nil {
		t.Fatal(e)
	}
}

func TestRemoteIsolationLeaseAndPolicy(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	r.add(at, "只在本机读取")
	r.add(at.Add(time.Minute), "第二条")
	a, b := Binding{"office", "demo"}, Binding{"home", "demo"}
	progress := func(b Binding) Progress {
		p, err := s.RemoteProgress(b, "ses", at.UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := progress(a)
	batch, err := Collect(r.turns, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = batch.Read("1", 1, "", 0); err == nil {
		t.Fatal("skipped page")
	}
	if _, err = batch.Read("", 1, "", 0); err != nil {
		t.Fatal(err)
	}
	if _, err = batch.Result(batch, "", nil); err == nil {
		t.Fatal("partial coverage")
	}
	if _, err = batch.Read("1", 1, "", 0); err != nil {
		t.Fatal(err)
	}
	receipt, err := batch.Result(batch, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	claim := func() model.Task {
		task, err := s.RegisterRange(ctx, a, "ses", batch.Manifest)
		if err != nil {
			t.Fatal(err)
		}
		return task
	}
	first := claim()
	emptyQueue(t, s)
	if progress(b).Pending != "" || progress(a).Pending != first.ID {
		t.Fatal("shared state")
	}
	if _, err = s.RegisterRange(ctx, a, "ses", batch.Manifest); !errors.Is(err, ErrNoTask) {
		t.Fatal("duplicate lease", err)
	}
	if err = s.RemoteAttempt(b, "ses", first.ID, first.LeaseOwner); err == nil {
		t.Fatal("cross-device lease")
	}
	if _, err = s.store.DB.Exec(`UPDATE memory_tasks SET lease_until='2000' WHERE id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	next := claim()
	if next.ID != first.ID || next.LeaseOwner == first.LeaseOwner {
		t.Fatal("expired attempt reused")
	}
	finish := func(owner string, r Receipt) error {
		return s.FinishRemote(ctx, a, "ses", next.ID, owner, r, func() bool { return true })
	}
	if finish(first.LeaseOwner, receipt) == nil {
		t.Fatal("stale lease")
	}
	checks := 0
	err = s.FinishRemote(ctx, a, "ses", next.ID, next.LeaseOwner, receipt, func() bool { checks++; return checks == 1 })
	if !errors.Is(err, ErrForbidden) || progress(a).After != "" {
		t.Fatal("revocation during commit", err)
	}
	badSource := model.Source{Kind: "session", SessionID: next.SourceSessionID, MessageID: "msg0", Excerpt: "并不存在的原文"}
	if _, err = batch.Result(batch, next.SourceSessionID, &model.WritePlan{Operations: []model.PlanOperation{{Sources: psources([]model.Source{badSource})}}}); err == nil {
		t.Fatal("invented quote")
	}
	changed := *batch
	changed.Manifest.Digest = "changed"
	if _, err = batch.Result(&changed, next.SourceSessionID, nil); err == nil {
		t.Fatal("accepted edited source")
	}
	bad := receipt
	bad.Manifest.Boundary = "different"
	if finish(next.LeaseOwner, bad) == nil {
		t.Fatal("forged range")
	}
	if err = finish(next.LeaseOwner, receipt); err != nil {
		t.Fatal(err)
	}
	if finish(next.LeaseOwner, receipt) == nil || progress(a).After != "idle1" || progress(b).After != "" {
		t.Fatal("duplicate finish or cursor collision")
	}
	if _, err = s.RemotePolicy(a, "ses", 0, false, at.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if progress(a).Enabled || !progress(b).Enabled {
		t.Fatal("cross-device switch")
	}
	if _, err = s.RemotePolicy(a, "ses", 1, true, at.Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	filtered, err := Collect(r.turns, progress(a))
	if err != nil || len(filtered.Manifest.Messages) != 0 {
		t.Fatal("closed interval leaked", err)
	}
	if local, err := s.Policy("ses"); err != nil || !local.Enabled || local.Version != 0 {
		t.Fatal("local state changed")
	}
}

func TestRemoteForgetInvalidatesOnlyOrigin(t *testing.T) {
	s, r, at := setupTurns(t)
	ctx := t.Context()
	r.add(at, "复核资料")
	b := Binding{"home", "work"}
	p, err := s.RemoteProgress(b, "ses", at.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	batch, err := Collect(r.turns, p)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.RegisterRange(ctx, b, "ses", batch.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = batch.Read("", 1, "", 0); err != nil {
		t.Fatal(err)
	}
	op := model.PlanOperation{Action: "create", Title: pstr("复核资料"), Summary: pstr("核实来源"), Type: pstr("note"), Body: pstr("复核资料"), ValidFrom: pstr("2025-01-01"), Sources: psources([]model.Source{{Kind: "session", SessionID: task.SourceSessionID, MessageID: "msg0", Excerpt: "复核资料"}})}
	receipt, err := batch.Result(batch, task.SourceSessionID, &model.WritePlan{Operations: []model.PlanOperation{op}})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.FinishRemote(ctx, b, "ses", task.ID, task.LeaseOwner, receipt, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	task, err = s.GetTaskForAgent(ctx, task.ID)
	if err != nil || len(task.ResultDocuments) != 1 {
		t.Fatal(err)
	}
	r.add(at.Add(time.Minute), "后续材料")
	p, _ = s.RemoteProgress(b, "ses", at.UnixMilli())
	next, err := Collect(r.turns[1:], p)
	if err != nil {
		t.Fatal(err)
	}
	inFlight, err := s.RegisterRange(ctx, b, "ses", next.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.store.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = excludeDocument(tx, task.ResultDocuments[0]); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if s.RemoteAttempt(b, "ses", inFlight.ID, inFlight.LeaseOwner) == nil {
		t.Fatal("forgotten origin still active")
	}
	p, err = s.RemoteProgress(b, "ses", at.UnixMilli())
	if err != nil || len(p.Exclusions) != 1 || p.Pending != "" {
		t.Fatal(p, err)
	}
	remaining, e := Collect(r.turns, p)
	if e != nil || len(remaining.Manifest.Messages) != 1 || remaining.Manifest.Messages[0] != "msg1" {
		t.Fatal("unrelated turn excluded", e)
	}
	other, err := s.RemoteProgress(Binding{"office", "work"}, "ses", at.UnixMilli())
	if err != nil || len(other.Exclusions) != 0 {
		t.Fatal(other, err)
	}
}
