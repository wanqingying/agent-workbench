package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"gocat/internal/lifecycle"
	"strings"
	"testing"
	"time"
)

func TestServeIsolatesFailureAndWaitsForShutdown(t *testing.T) {
	t.Setenv("GOCAT_STATE_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	failure := errors.New("start failed")
	failed := make(chan struct{})
	stopped := make(chan error, 1)
	go func() {
		stopped <- serve(ctx, []string{"a", "b"}, map[string]module{
			"a": func(context.Context) error { close(failed); return failure },
			"b": func(c context.Context) error { <-c.Done(); return nil },
		})
	}()
	select {
	case <-failed:
	case <-ctx.Done():
		t.Fatal("module not started")
	}
	select {
	case <-stopped:
		t.Fatal("stopped before cancellation")
	case <-time.After(30 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-stopped:
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown timeout")
	}
}

func TestJournalReportsLiveModulesAndKeepsOnlySafeHistory(t *testing.T) {
	t.Setenv("GOCAT_STATE_DIR", t.TempDir())
	j, err := startJournal()
	if err != nil {
		t.Fatal(err)
	}
	defer j.lock.Release()
	j.record("memory", "starting", nil)
	j.record("memory", "running", nil)
	j.record("other", "failed", errors.New("private contents"))
	check := func(args []string, want ...string) {
		t.Helper()
		var out bytes.Buffer
		if err := report(args, &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "private contents") {
			t.Fatal("raw error exposed")
		}
		var got []event
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got) != len(want) {
			t.Fatalf("%v: %s", err, out.String())
		}
		for i, state := range want {
			if got[i].State != state {
				t.Fatalf("unexpected states: %v", got)
			}
		}
	}
	check([]string{"status"}, "running", "failed")
	check([]string{"status", "memory"}, "running")
	if err := j.lock.Release(); err != nil {
		t.Fatal(err)
	}
	check([]string{"status"})
	check([]string{"logs"}, "starting", "running", "failed")
}

func TestValidateBeforeStarting(t *testing.T) {
	for _, names := range [][]string{nil, {"a", "a"}, {"a", "unknown"}} {
		if err := serve(t.Context(), names, map[string]module{"a": func(context.Context) error { t.Error("unexpected start"); return nil }}); err == nil {
			t.Fatal(names)
		}
	}
}

func TestSupervisorRecoversRuntimeFailure(t *testing.T) {
	t.Setenv("GOCAT_STATE_DIR", t.TempDir())
	j, err := startJournal()
	if err != nil {
		t.Fatal(err)
	}
	defer j.lock.Release()
	calls := 0
	err = supervise(t.Context(), "memory", func(ctx context.Context) error {
		calls++
		lifecycle.Ready(ctx)
		if calls == 1 {
			return errors.New("temporary")
		}
		lifecycle.Health(ctx, errors.New("offline"))
		if j.events[len(j.events)-1].State != "degraded" {
			t.Fatal("not degraded")
		}
		lifecycle.Health(ctx, nil)
		return nil
	}, j, time.Millisecond)
	if err != nil || calls != 2 || j.events[len(j.events)-1].LastScan == nil {
		t.Fatal(err, calls, j.events)
	}
}
