package command

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"gocat/internal/lifecycle"
	"gocat/internal/memory/api"
	"gocat/internal/memory/collector"
	"gocat/internal/memory/config"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/opencode"
	"gocat/internal/memory/runlock"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

// CLI is only used for one-shot commands, never in a shared server.
func CLI() {
	if _, err := config.Read(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if mode := os.Getenv("MEMORY_MODE"); mode != "" && mode != "server" {
		fmt.Fprintln(os.Stderr, "center commands unavailable; use gocat status memory")
		os.Exit(2)
	}
	cmd := "status"
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		cmd = os.Args[1]
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
	}
	if cmd == "plugin-config" || cmd == "logs" {
		cfg, err := config.Read()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if cmd == "logs" {
			runLogs(cfg)
			return
		}
		if err := json.NewEncoder(os.Stdout).Encode(map[string]string{
			"dataDir": cfg.DataDir, "serviceURL": cfg.PublicURL,
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}
	if err := execute(context.Background(), cfg, cmd); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func Serve(ctx context.Context) error {
	if _, err := config.Read(); err != nil {
		return err
	}
	switch os.Getenv("MEMORY_MODE") {
	case "client":
		return collector.Serve(ctx)
	case "", "server":
	default:
		return fmt.Errorf("unknown MEMORY_MODE")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	return execute(ctx, cfg, "serve")
}

func execute(ctx context.Context, cfg config.Config, cmd string) error {
	logHandle, err := logging.Setup(logging.Options{
		Dir: cfg.LogDir, Level: cfg.LogLevel, RetentionDays: cfg.LogRetentionDays, Console: cfg.LogConsole,
	})
	if err != nil {
		return fmt.Errorf("setup logging: %w", err)
	}
	defer logHandle.Close()
	logger := logging.Component("main")
	logger.Info("configuration loaded", "event", "config_loaded",
		"pid", os.Getpid(),
		"log_level", cfg.LogLevel, "log_retention_days", cfg.LogRetentionDays,
		"worker_enabled", cfg.WorkerEnabled, "backup_enabled", cfg.BackupEnabled,
		"maintenance_enabled", cfg.MaintenanceEnabled)

	switch cmd {
	case "serve":
		return runServe(ctx, cfg)
	case "backup":
		runBackup(cfg)
	case "restore":
		runRestore(cfg)
	case "status":
		runStatus(cfg)
	case "trigger":
		if len(os.Args) != 2 {
			return fmt.Errorf("usage: gocat memory trigger <ses_...>")
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		body, err := api.InternalPost(ctx, cfg.InternalSocket, "/trigger?session="+url.QueryEscape(os.Args[1]))
		if err != nil {
			return err
		}
		fmt.Print(string(body))
	case "rebuild-fts":
		runRebuildFTS(cfg)
	default:
		return fmt.Errorf("usage: gocat memory [serve|backup|restore|status|trigger|rebuild-fts|logs|plugin-config]")
	}
	return nil
}

func fatal(logger *slog.Logger, msg string, err error, attrs ...any) {
	args := append([]any{}, attrs...)
	args = append(args, "error_kind", service.ErrorKind(err))
	logger.Error(msg, args...)
	os.Exit(1)
}

func openApp(cfg config.Config) (*service.Service, error) {
	logger := logging.Component("main")
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	svc := service.New(cfg, st)
	if strings.TrimSpace(cfg.OpenCodeURL) != "" {
		svc.SourceReader = opencode.NewCenterClient(cfg)
	}
	var objStore service.ObjectStore
	if cfg.R2Endpoint != "" && cfg.R2Bucket != "" && cfg.R2AccessKeyID != "" && cfg.R2SecretAccessKey != "" {
		s3, err := service.NewR2ObjectStore(cfg.R2Endpoint, cfg.R2Bucket, cfg.R2AccessKeyID, cfg.R2SecretAccessKey, cfg.R2Region)
		if err != nil {
			st.Close()
			return nil, err
		}
		objStore = s3
		logger.Info("backup object store configured", "event", "backup_store_configured", "store", "r2_s3", "bucket", cfg.R2Bucket)
	} else {
		local, err := service.NewLocalObjectStore(filepath.Join(cfg.BackupDir, "objects"))
		if err != nil {
			st.Close()
			return nil, err
		}
		objStore = local
		logger.Info("backup object store configured", "event", "backup_store_configured", "store", "local_fallback", "path", filepath.Join(cfg.BackupDir, "objects"))
	}
	svc.SetObjectStore(objStore)
	return svc, nil
}

func runServe(ctx context.Context, cfg config.Config) error {
	logger := logging.Component("main")
	fail := func(msg string, err error, attrs ...any) error {
		logger.Error(msg, append(attrs, "error_kind", service.ErrorKind(err))...)
		return fmt.Errorf("%s: %w", msg, err)
	}
	lock, err := runlock.Acquire(cfg.DataDir)
	if err != nil {
		return fail("acquire data directory lock failed", err, "event", "lock_acquire_failed")
	}
	defer lock.Release()
	svc, err := openApp(cfg)
	if err != nil {
		return fail("start store failed", err, "event", "store_start_failed")
	}
	defer svc.Close()
	if id, err := svc.ServiceState(ctx, "restore_review"); err != nil {
		return fail("检查恢复限制失败", err, "event", "restore_review_failed")
	} else if id != "" {
		if os.Getenv("MEMORY_REVIEWED_BACKUP") != id {
			return fail("恢复库需核对最新会话限制与遗忘记录，核对后设置 MEMORY_REVIEWED_BACKUP 为备份编号", service.ErrForbidden, "event", "restore_review_required", "backup_id", id)
		}
		if err = svc.SetServiceState(ctx, "restore_review", ""); err != nil {
			return fail("记录核对结果失败", err, "event", "restore_review_failed")
		}
	}
	if err := svc.Recover(ctx); err != nil {
		return fail("recover failed", err, "event", "recover_failed")
	}
	if cfg.WorkerEnabled {
		if _, err := opencode.EnsureWorkspace(cfg); err != nil {
			logger.Error("opencode workspace setup failed", "event", "workspace_setup_failed", "error_kind", service.ErrorKind(err))
		} else {
			logger.Info("opencode workspace ready", "event", "workspace_ready", "work_dir", cfg.OpenCodeWorkDir)
		}
	}
	var bg sync.WaitGroup
	runSemantic := svc.PrepareSemanticSearch()
	server := api.New(svc, cfg)
	worker := opencode.NewWorker(svc, cfg)
	worker.Bind = server.BindAttempt
	server.TriggerSession = worker.Trigger
	rt, err := server.Start()
	if err != nil {
		return fail("start HTTP API failed", err, "event", "api_start_failed")
	}
	if runSemantic != nil {
		bg.Add(1)
		go func() { defer bg.Done(); runSemantic(ctx) }()
	}
	logger.Info("memory-service listening", "event", "service_started",
		"addr", rt.Addr(), "discovery_enabled", cfg.WorkerEnabled && cfg.ProactiveDirectory != "", "daily_tokens", cfg.DailyTokens,
		"worker_enabled", cfg.WorkerEnabled, "backup_enabled", cfg.BackupEnabled,
		"maintenance_enabled", cfg.MaintenanceEnabled)
	if cfg.WorkerEnabled {
		if cfg.ProactiveDirectory != "" {
			bg.Add(1)
			go func() { defer bg.Done(); worker.Discover(ctx) }()
		}
		endpoint, _ := url.Parse(cfg.OpenCodeURL)
		if endpoint != nil {
			logger.Info("OpenCode endpoint configured", "event", "opencode_endpoint", "host", endpoint.Host)
		}
		bg.Add(1)
		go func() {
			defer bg.Done()
			worker.Run(ctx)
		}()
	}
	if cfg.BackupEnabled {
		bg.Add(1)
		go func() {
			defer bg.Done()
			runBackupScheduler(ctx, cfg, svc)
		}()
		logger.Info("backup scheduler enabled", "event", "backup_scheduler_started", "daily_utc", cfg.BackupDailyUTC, "retain", cfg.BackupRetain)
	}
	bg.Add(1)
	go func() {
		defer bg.Done()
		runMaintenanceLoop(ctx, cfg, svc)
	}()
	lifecycle.Ready(ctx)
	<-ctx.Done()
	logger.Info("shutdown started", "event", "shutdown_started")
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = rt.Close(sctx)
	done := make(chan struct{})
	go func() {
		bg.Wait()
		close(done)
	}()
	select {
	case <-done:
		logger.Info("shutdown completed", "event", "shutdown_completed")
	case <-sctx.Done():
		logger.Error("shutdown timed out waiting for background workers", "event", "shutdown_timeout")
	}
	return nil
}

func runBackup(cfg config.Config) {
	logger := logging.Component("backup.cli")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	var heldLock *runlock.Lock
	if _, err := os.Stat(cfg.InternalSocket); runtime.GOOS == "windows" || err == nil {
		body, callErr := api.InternalPost(ctx, cfg.InternalSocket, "/backup")
		if callErr == nil {
			fmt.Println(strings.TrimSpace(string(body)))
			return
		}
		lock, lockErr := runlock.Acquire(cfg.DataDir)
		if lockErr != nil {
			fatal(logger, "backup via running service failed", fmt.Errorf("%v; %v", callErr, lockErr), "event", "backup_failed")
		}
		heldLock = lock
		logger.Warn("internal backup endpoint unavailable; running offline backup", "event", "backup_offline_fallback", "error_kind", service.ErrorKind(callErr))
	}
	if heldLock == nil {
		lock, err := runlock.Acquire(cfg.DataDir)
		if err != nil {
			fatal(logger, "backup lock failed", err, "event", "backup_failed")
		}
		heldLock = lock
	}
	defer heldLock.Release()
	svc, err := openApp(cfg)
	if err != nil {
		fatal(logger, "open service failed", err, "event", "backup_failed")
	}
	defer svc.Close()
	res, err := svc.BackupNow(ctx)
	if err != nil {
		fatal(logger, "backup failed", err, "event", "backup_failed")
	}
	writePretty(res)
}

func runRestore(cfg config.Config) {
	logger := logging.Component("restore.cli")
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	backupID := fs.String("backup", "", "backup id")
	to := fs.String("to", "", "target data directory")
	force := fs.Bool("force", false, "replace non-empty target directory")
	_ = fs.Parse(os.Args[1:])
	if *backupID == "" || *to == "" {
		fmt.Fprintln(os.Stderr, "restore requires --backup <id> and --to <dir>")
		os.Exit(2)
	}
	lock, err := runlock.Acquire(cfg.DataDir)
	if err != nil {
		fatal(logger, "restore requires memory-service to be stopped", err, "event", "restore_blocked")
	}
	defer lock.Release()
	svc, err := openApp(cfg)
	if err != nil {
		fatal(logger, "open service failed", err, "event", "restore_failed")
	}
	defer svc.Close()
	abs, err := filepath.Abs(*to)
	if err != nil {
		fatal(logger, "target path failed", err, "event", "restore_failed")
	}
	if err := svc.RestoreBackup(context.Background(), *backupID, abs, *force); err != nil {
		fatal(logger, "restore failed", err, "event", "restore_failed", "backup_id", *backupID)
	}
	writePretty(map[string]any{"status": "restored", "backup": *backupID, "data_dir": abs})
}

func runStatus(cfg config.Config) {
	logger := logging.Component("status.cli")
	svc, err := openApp(cfg)
	if err != nil {
		fatal(logger, "open service failed", err, "event", "status_failed")
	}
	defer svc.Close()
	sum, err := svc.StatusSummary(context.Background())
	if err != nil {
		fatal(logger, "status failed", err, "event", "status_failed")
	}
	writePretty(map[string]any{"data_dir": cfg.DataDir, "summary": sum})
}

func runRebuildFTS(cfg config.Config) {
	logger := logging.Component("rebuild_fts.cli")
	lock, err := runlock.Acquire(cfg.DataDir)
	if err != nil {
		fatal(logger, "rebuild-fts requires memory-service to be stopped", err, "event", "rebuild_fts_blocked")
	}
	defer lock.Release()
	svc, err := openApp(cfg)
	if err != nil {
		fatal(logger, "open service failed", err, "event", "rebuild_fts_failed")
	}
	defer svc.Close()
	if err := svc.RebuildFTS(context.Background()); err != nil {
		fatal(logger, "rebuild fts failed", err, "event", "rebuild_fts_failed")
	}
	writePretty(map[string]any{"status": "rebuilt"})
}

func runBackupScheduler(ctx context.Context, cfg config.Config, svc *service.Service) {
	logger := logging.Component("backup.scheduler")
	hour, minute := parseHHMM(cfg.BackupDailyUTC)
	for {
		now := time.Now().UTC()
		next := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, time.UTC)
		if !next.After(now) {
			next = next.Add(24 * time.Hour)
		}
		logger.Info("next scheduled backup", "event", "backup_scheduled_next", "next_utc", next.Format(time.RFC3339))
		timer := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			start := time.Now()
			logger.Info("scheduled backup started", "event", "backup_scheduled_started")
			res, err := svc.BackupNow(ctx)
			state := ""
			if err != nil {
				state = "failed"
			}
			if e := svc.SetServiceState(ctx, "backup_error", state); e != nil {
				logger.Warn("保存定时备份状态失败", "event", "backup_state_failed")
			}
			if err != nil {
				logger.Error("scheduled backup failed", "event", "backup_scheduled_failed", "duration_ms", time.Since(start).Milliseconds(), "error_kind", service.ErrorKind(err))
			} else {
				logger.Info("scheduled backup succeeded", "event", "backup_scheduled_succeeded",
					"backup_id", res.BackupID, "size_bytes", res.Size, "retained", res.Retained,
					"duration_ms", time.Since(start).Milliseconds())
			}
		}
	}
}

func parseHHMM(s string) (int, int) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 2, 0
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 2, 0
	}
	return h, m
}

func runMaintenanceLoop(ctx context.Context, cfg config.Config, svc *service.Service) {
	logger := logging.Component("maintenance")
	interval := 60 * time.Second
	if cfg.MaintenanceInterval > 0 && cfg.MaintenanceInterval < interval {
		interval = cfg.MaintenanceInterval
	}
	weeklyCheck := func() {
		if !cfg.MaintenanceEnabled {
			return
		}
		if created, err := svc.EnsureWeeklyMaintenanceTask(ctx); err != nil {
			logger.Error("weekly maintenance check failed", "event", "weekly_check_failed", "error_kind", service.ErrorKind(err))
		} else if created {
			logger.Info("weekly maintenance task queued", "event", "weekly_task_queued")
		}
	}
	// Run once at startup so a restart does not postpone a due weekly task
	// until a full seven-day process uptime has elapsed.
	weeklyCheck()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := svc.RetryPendingPurges(ctx); err != nil {
				logger.Error("retry pending purges failed", "event", "pending_purge_retry_failed", "error_kind", service.ErrorKind(err))
			}
			if err := svc.RecoverPendingCommits(ctx); err != nil {
				logger.Error("recover pending commits failed", "event", "pending_commit_recovery_failed", "error_kind", service.ErrorKind(err))
			}
			weeklyCheck()
		}
	}
}

func writePretty(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}
