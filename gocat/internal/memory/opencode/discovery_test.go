package opencode

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

func TestScanRootAndLongSession(t *testing.T) {
	logs, err := logging.Setup(logging.Options{Dir: t.TempDir(), Level: "debug"})
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	ctx := t.Context()
	at := time.Now().Add(-3 * time.Hour)
	ms := at.UnixMilli()
	root := Session{ID: "ses", Agent: "build"}
	root.Location.Directory = "/pilot"
	root.Time.Updated = ms + 7100000
	root.Time.Busy = ms
	root.Time.Idle = ms - 1
	child := root
	child.ParentID = "parent"
	child.ID = "child"
	fork := root
	fork.Fork = map[string]string{"sessionID": "parent"}
	fork.ID = "fork"
	manager := root
	manager.Agent = ManagerAgentID
	manager.ID = "manager"
	automation := root
	automation.Metadata = map[string]any{"automation": true}
	automation.ID = "bot"
	other := root
	other.Location.Directory = "/other"
	other.ID = "other"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			if r.URL.Query().Get("cursor") == "" {
				json.NewEncoder(w).Encode(map[string]any{"data": []Session{child, fork, manager, automation, other}, "cursor": map[string]string{"next": "next"}})
			} else {
				json.NewEncoder(w).Encode(map[string]any{"data": []Session{root}})
			}
		case "/api/session/ses":
			json.NewEncoder(w).Encode(map[string]any{"data": root})
		case "/api/session/ses/message":
			json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"type": "assistant", "id": "streaming", "time": map[string]int64{"created": ms + 500}},
				map[string]any{"type": "idle", "id": "ready", "time": map[string]int64{"created": ms + 300}},
				map[string]any{"type": "user", "id": "new", "text": "纠正目录", "time": map[string]int64{"created": ms + 200}},
				map[string]any{"type": "idle", "id": "baseline", "time": map[string]int64{"created": ms - 100}},
			}})
		default:
			t.Errorf("out of scope: %s", r.URL.Path)
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	cfg := config.Config{ProactiveDirectory: "/pilot", DataDir: t.TempDir(), OpenCodeURL: srv.URL, WorkerMaxAttempts: 3}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.New(cfg, st)
	w := NewWorker(svc, cfg)
	svc.SourceReader = w.client
	if _, err = svc.Activation(at); err != nil {
		t.Fatal(err)
	}
	if err = w.scan(ctx, at.Add(119*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ClaimTask(ctx, service.WorkerOwner, 900); !errors.Is(err, service.ErrNoTask) {
		t.Fatal("premature claim")
	}
	if err = w.scan(ctx, at.Add(120*time.Minute)); err != nil {
		t.Fatal(err)
	}
	task, err := svc.ClaimTask(ctx, service.WorkerOwner, 900)
	if err != nil || task.SourceBoundary != "ready" || task.SourceSessionID != "ses" {
		t.Fatalf("%v %+v", err, task)
	}
	usageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"id": "m1", "type": "assistant", "time": map[string]int64{"created": ms}, "tokens": map[string]int{"input": 27, "output": 6}},
			map[string]any{"type": "user", "text": "task_id=" + task.ID},
		}})
	}))
	defer usageServer.Close()
	w.client = NewClient(usageServer.URL, "", "")
	if err = w.usage(ctx, "usage", task); err != nil {
		t.Fatal(err)
	}
	if err = svc.RecordUsage("missing", map[string]service.Usage{"m": {Input: 1}}); !errors.Is(err, service.ErrNotFound) {
		t.Fatal(err)
	}
	data, err := os.ReadFile(logs.CurrentPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"event":"task_usage"`, `"total_tokens":33`, `"event":"increment_queued"`, `"event":"discovery_completed"`, `"queued":1`, `"listed":6`, `"checked":1`, `"reason":"not_due"`, task.ID} {
		if !strings.Contains(string(data), s) {
			t.Fatalf("missing %s: %s", s, data)
		}
	}
	if strings.Contains(string(data), "纠正目录") || strings.Contains(string(data), "/pilot") {
		t.Fatal("source data in logs")
	}
}
