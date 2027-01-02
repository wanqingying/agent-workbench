package opencode

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

func TestCenterAllProjectsAndTrigger(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	cfg := config.Config{WorkerEnabled: true, ProactiveDirectory: config.AllProjects, OpenCodeWorkDir: t.TempDir(), DataDir: t.TempDir(), WorkerMaxAttempts: 3}
	sessions := map[string]Session{}
	for id, dir := range map[string]string{"ses_a": t.TempDir(), "ses_b": t.TempDir(), "ses_manager": cfg.IncrementWorkDir(), "ses_disabled": t.TempDir(), "ses_relative": "relative", "ses_old": t.TempDir()} {
		s := Session{ID: id, Agent: "build"}
		s.Location.Directory = dir
		s.Time.Updated = now.Add(-time.Minute).UnixMilli()
		if id == "ses_a" {
			s.Time.Updated = now.Add(-31 * time.Minute).UnixMilli()
		}
		if id == "ses_old" {
			s.Time.Updated = now.Add(-2 * time.Hour).UnixMilli()
		}
		s.Time.Idle = s.Time.Updated
		sessions[id] = s
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session" {
			if r.URL.Query().Has("directory") {
				t.Error("unexpected directory filter")
			}
			var all []Session
			for _, s := range sessions {
				all = append(all, s)
			}
			json.NewEncoder(w).Encode(map[string]any{"data": all})
			return
		}
		id := filepath.Base(r.URL.Path)
		if id == "message" {
			id = filepath.Base(filepath.Dir(r.URL.Path))
			if id != "ses_a" && id != "ses_b" {
				t.Errorf("unexpected evidence read %s", id)
			}
			ms := sessions[id].Time.Idle
			json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"type": "assistant", "id": "partial", "time": map[string]int64{"created": ms + 1}},
				map[string]any{"type": "idle", "id": "end", "time": map[string]int64{"created": ms}},
				map[string]any{"type": "user", "id": "msg", "text": "test", "time": map[string]int64{"created": ms - 1}},
			}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"data": sessions[id]})
	}))
	defer srv.Close()
	cfg.OpenCodeURL = srv.URL
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.New(cfg, st)
	worker := NewWorker(svc, cfg)
	svc.SourceReader = worker.client
	if _, err = svc.Activation(now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.SetPolicy("ses_disabled", 0, false, now); err != nil {
		t.Fatal(err)
	}
	if err = worker.scan(ctx, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{"ses_a", "pending"}, {"ses_b", "queued"}, {"ses_b", "pending"}, {"ses_disabled", "disabled"}, {"ses_manager", "out_of_scope"}, {"ses_relative", "out_of_scope"}, {"ses_old", "before_activation"}} {
		if got, err := worker.Trigger(ctx, tc[0]); err != nil || got.Outcome != tc[1] || (got.Outcome == "queued") != strings.HasPrefix(got.TaskID, "tsk_") {
			t.Fatalf("%v: %+v %v", tc, got, err)
		}
	}
	var count int
	if err = st.DB.QueryRow(`SELECT count(*) FROM memory_tasks WHERE source_boundary='end'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("tasks: %d %v", count, err)
	}
	worker.cfg.ProactiveDirectory = sessions["ses_a"].Location.Directory
	if got, err := worker.Trigger(ctx, "ses_b"); err != nil || got.Outcome != "out_of_scope" {
		t.Fatal(got, err)
	}
	worker.cfg.ProactiveDirectory = ""
	if got, err := worker.Trigger(ctx, "ses_b"); err != nil || got.Outcome != "discovery_disabled" {
		t.Fatal(got, err)
	}
}
