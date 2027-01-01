package service

import (
	"errors"
	"testing"
	"time"

	"gocat/internal/memory/model"
)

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
	other, err := s.RemoteProgress(Binding{"office", "work"}, "ses", at.UnixMilli())
	if err != nil || len(other.Exclusions) != 0 {
		t.Fatal(other, err)
	}
}
