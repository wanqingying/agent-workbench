package command

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gocat/internal/memory/config"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

func TestMaintenanceLoopRunsDueWeeklyCheckAtStartup(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{
		DataDir:             filepath.Join(root, "data"),
		ProjectDir:          root,
		PublicAddr:          "127.0.0.1:0",
		BackupRetain:        7,
		BackupDir:           filepath.Join(root, "data", "backups"),
		WorkerLeaseSeconds:  900,
		WorkerMaxAttempts:   3,
		OpenCodeWorkDir:     filepath.Join(root, "opencode"),
		MaintenanceEnabled:  true,
		MaintenanceInterval: 10 * time.Millisecond,
		MaxRequestBytes:     2 << 20,
		MaxAttachmentBytes:  32 << 20,
	}
	cfg.InternalSocket = filepath.Join(cfg.DataDir, "run", "internal.sock")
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
	defer st.Close()
	svc := service.New(cfg, st)
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	old := time.Now().UTC().Add(-8 * 24 * time.Hour).Format(time.RFC3339Nano)
	if _, err := st.DB.Exec(`INSERT INTO service_state(key,value,updated_at) VALUES('last_maintenance_check',?,?)`, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO documents(id,path,title,summary,type,tags_json,links_json,sources_json,visibility,status,content_hash,version,created_at,updated_at,verified_at,applicability_json)
		VALUES('doc_weekly_loop','documents/doc_weekly_loop/document.md','周检','启动时检查','note','[]','[]','[]','private','active','hash',1,?,?,?, '{}')`, nowStr, nowStr, nowStr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runMaintenanceLoop(ctx, cfg, svc)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int
		_ = st.DB.QueryRow(`SELECT count(*) FROM memory_tasks WHERE kind='maintenance'`).Scan(&count)
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("weekly maintenance task was not created at startup")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
}

func TestOpenAppWiresOpenCodeSourceReader(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{
		DataDir:          filepath.Join(root, "data"),
		BackupDir:        filepath.Join(root, "backups"),
		OpenCodeURL:      "http://127.0.0.1:4096",
		OpenCodeUsername: "opencode",
		OpenCodePassword: "test-password",
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.EnsureTokens(); err != nil {
		t.Fatal(err)
	}
	svc, err := openApp(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	if svc.SourceReader == nil {
		t.Fatal("openApp did not wire the OpenCode source history reader")
	}
}
