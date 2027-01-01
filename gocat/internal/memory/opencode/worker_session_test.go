package opencode

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

func TestPersistentManagers(t *testing.T) {
	ctx := t.Context()
	var mu sync.Mutex
	sessions := map[string]Session{}
	var fail bool
	var prompts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/api/session" && r.Method == "POST":
			var s Session
			if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
				t.Error(err)
				return
			}
			s.ID = fmt.Sprintf("ses_%d", len(sessions)+1)
			sessions[s.ID] = s
			json.NewEncoder(w).Encode(map[string]any{"data": s})
		case strings.HasSuffix(r.URL.Path, "/prompt"):
			var p struct {
				Text string `json:"text"`
			}
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
				t.Error(err)
			}
			prompts = append(prompts, r.URL.Path+" "+p.Text)
		case strings.HasSuffix(r.URL.Path, "/wait"):
			w.WriteHeader(204)
		case strings.HasSuffix(r.URL.Path, "/message"):
			w.Write([]byte(`{"data":[]}`))
		default:
			if fail {
				w.WriteHeader(503)
				return
			}
			s, ok := sessions[strings.TrimPrefix(r.URL.Path, "/api/session/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": s})
		}
	}))
	defer srv.Close()
	root := t.TempDir()
	cfg := config.Config{OpenCodeWorkDir: filepath.Join(root, "manager"), DataDir: t.TempDir(), OpenCodeURL: srv.URL, ProactiveDirectory: "/pilot", InternalToken: "explicit-only", PublicURL: "http://127.0.0.1:4100"}
	var worker *Worker
	var binds, releases int
	start := func() {
		st, err := store.Open(cfg.DataDir)
		if err != nil {
			t.Fatal(err)
		}
		svc := service.New(cfg, st)
		if err = svc.PrepareManagerSessions(); err != nil {
			t.Fatal(err)
		}
		worker = NewWorker(svc, cfg)
		worker.Bind = func(model.Task) (string, func()) {
			binds++
			return fmt.Sprintf("round_%d", binds), func() { releases++ }
		}
	}
	start()
	defer func() { worker.svc.Close() }()
	ensure := func(auto bool) string {
		t.Helper()
		id, err := worker.ensureSession(ctx, auto)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	explicit, auto := ensure(false), ensure(true)
	if explicit == auto {
		t.Fatal("shared manager")
	}
	for i, task := range []model.Task{{ID: "tsk_one", Attempts: 1}, {ID: "tsk_one", Attempts: 2}, {ID: "tsk_two", Attempts: 1}} {
		// The fake OpenCode host returns idle without settling. Exercise the actual
		// prompt/release path on a retry; real MCP settlement is covered in api.
		task.Kind, task.SourceClient = "maintenance", "increment"
		if err := worker.processTask(ctx, task); err == nil {
			t.Fatalf("unexpected success: %d", i)
		}
	}
	if binds != 3 || releases != 3 {
		t.Fatal(binds, releases)
	}
	worker.svc.Close()
	start()
	if ensure(false) != explicit || ensure(true) != auto {
		t.Fatal("restart lost IDs")
	}
	mu.Lock()
	if len(sessions) != 2 || sessions[auto].Title != "个人知识主动整理" || sessions[auto].Location.Directory != cfg.IncrementWorkDir() || sessions[explicit].Location.Directory != cfg.OpenCodeWorkDir || len(prompts) != 3 {
		t.Error(sessions, len(prompts))
	}
	for i, p := range prompts {
		if !strings.HasPrefix(p, "/api/session/"+auto+"/prompt ") || !strings.Contains(p, fmt.Sprintf("attempt_id=round_%d", i+1)) || strings.Contains(p, cfg.InternalToken) || strings.Contains(p, cfg.IncrementToken()) {
			t.Error("wrong session or prompt")
		}
	}
	fail = true
	mu.Unlock()
	if _, err := worker.ensureSession(ctx, true); err == nil {
		t.Fatal("transient error created session")
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	if ensure(true) != auto {
		t.Fatal("transient error lost session")
	}
	mu.Lock()
	archived := sessions[auto]
	archived.Time.Archived = 1
	sessions[auto] = archived
	mu.Unlock()
	replacement := ensure(true)
	if replacement == auto || ensure(true) != replacement || ensure(false) != explicit {
		t.Fatal("archive should only replace the affected session once")
	}
	auto = replacement
	b, err := os.ReadFile(filepath.Join(cfg.IncrementWorkDir(), "opencode.jsonc"))
	if err != nil || strings.Contains(string(b), cfg.InternalToken) || !strings.Contains(string(b), cfg.IncrementToken()) || !strings.Contains(string(b), "/internal/increment") {
		t.Fatal("wrong increment configuration", err)
	}
	if _, err := worker.svc.SetPolicy("ses_source", 0, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	next := ensure(true)
	if next == auto || ensure(false) == explicit {
		t.Fatal("reused after disable")
	}
	worker.svc.Close()
	cfg.ProactiveDirectory = "/another"
	start()
	if ensure(true) == next {
		t.Fatal("reused across scopes")
	}
}
