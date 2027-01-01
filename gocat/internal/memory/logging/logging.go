package logging

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

const ServiceName = "personal-knowledge-memory"

var base atomic.Pointer[slog.Logger]

func init() {
	base.Store(slog.New(slog.NewJSONHandler(io.Discard, nil)))
}

type Options struct {
	Dir           string
	Level         string
	RetentionDays int
	Console       bool
}

type Handle struct {
	writer *dailyWriter
}

func (h *Handle) Close() error {
	if h == nil || h.writer == nil {
		return nil
	}
	return h.writer.Close()
}

func (h *Handle) CurrentPath() string {
	if h == nil || h.writer == nil {
		return ""
	}
	return h.writer.currentPath()
}

func Setup(opts Options) (*Handle, error) {
	if strings.TrimSpace(opts.Dir) == "" {
		return nil, fmt.Errorf("log directory is required")
	}
	w, err := newDailyWriter(opts.Dir, opts.RetentionDays, time.Now)
	if err != nil {
		return nil, err
	}
	out := multiWriter{w, os.Stderr, opts.Console}
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{
		Level:       parseLevel(opts.Level),
		ReplaceAttr: replaceAttr,
	})
	logger := slog.New(handler).With("service", ServiceName)
	base.Store(logger)
	// Third-party log.Print and slog calls can contain raw request data.
	// Only project loggers should write to the knowledge service log.
	return &Handle{writer: w}, nil
}

func parseLevel(s string) slog.Leveler {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func ErrorKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return "timeout"
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	case errors.Is(err, syscall.ENOSPC):
		return "disk_full"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.Is(err, syscall.EADDRINUSE):
		return "address_in_use"
	default:
		return fmt.Sprintf("%T", err)
	}
}

var identifier = regexp.MustCompile(`^(ses|tsk|req|doc|rev|bk)_[a-zA-Z0-9]{26}$`)

func replaceAttr(groups []string, a slog.Attr) slog.Attr {
	switch strings.ToLower(a.Key) {
	case "password", "token", "authorization", "cookie", "api_key", "secret", "query", "prompt", "content", "body", "text", "summary", "title", "path", "data_dir", "target_dir", "log_dir", "internal_socket", "work_dir", "bucket", "source_client", "boundary":
		return slog.Attr{}
	case "error":
		if err, ok := a.Value.Any().(error); ok {
			return slog.String("error_kind", ErrorKind(err))
		}
		return slog.String("error_kind", "unknown")
	case "actor", "owner":
		switch a.Value.String() {
		case "owner", "memory-manager", "memory-worker", "system":
		default:
			return slog.Attr{}
		}
	case "session_id", "task_id", "original_task_id", "document_id", "target_document_id", "request_id", "backup_id", "revision_id":
		if !identifier.MatchString(a.Value.String()) {
			return slog.Attr{}
		}
	}
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.TimeKey:
		return slog.String("ts", a.Value.Time().UTC().Format(time.RFC3339Nano))
	case slog.LevelKey:
		return slog.String("level", strings.ToLower(a.Value.String()))
	}
	return a
}

type multiWriter struct {
	primary io.Writer
	extra   io.Writer
	console bool
}

func (m multiWriter) Write(p []byte) (int, error) {
	n, err := m.primary.Write(p)
	if m.console || err != nil || n != len(p) {
		return m.extra.Write(p)
	}
	return n, nil
}

type contextKey string

const (
	keyRequestID  contextKey = "request_id"
	keyTaskID     contextKey = "task_id"
	keyDocumentID contextKey = "document_id"
	keyActor      contextKey = "actor"
)

func WithRequestID(ctx context.Context, id string) context.Context {
	if strings.TrimSpace(id) == "" {
		return ctx
	}
	return context.WithValue(ctx, keyRequestID, id)
}

func WithTaskID(ctx context.Context, id string) context.Context {
	if strings.TrimSpace(id) == "" {
		return ctx
	}
	return context.WithValue(ctx, keyTaskID, id)
}

func WithDocumentID(ctx context.Context, id string) context.Context {
	if strings.TrimSpace(id) == "" {
		return ctx
	}
	return context.WithValue(ctx, keyDocumentID, id)
}

func WithActor(ctx context.Context, actor string) context.Context {
	if strings.TrimSpace(actor) == "" {
		return ctx
	}
	return context.WithValue(ctx, keyActor, actor)
}

func Component(component string) *slog.Logger {
	return FromContext(context.Background(), component)
}

func FromContext(ctx context.Context, component string) *slog.Logger {
	l := base.Load()
	if l == nil {
		l = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if strings.TrimSpace(component) != "" {
		l = l.With("component", component)
	}
	if ctx == nil {
		return l
	}
	for _, item := range []struct {
		key contextKey
		val string
	}{
		{keyRequestID, "request_id"},
		{keyTaskID, "task_id"},
		{keyDocumentID, "document_id"},
		{keyActor, "actor"},
	} {
		if v, ok := ctx.Value(item.key).(string); ok && v != "" {
			l = l.With(item.val, v)
		}
	}
	return l
}
