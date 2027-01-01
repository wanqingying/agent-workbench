package logging

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"gocat/internal/memory/privatefile"
)

func TestUnavailableLogDirectoryRecovers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(dir, nil, 0600); err != nil {
		t.Fatal(err)
	}
	w, err := newDailyWriter(dir, 1, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var stderr bytes.Buffer
	out := multiWriter{w, &stderr, false}
	if _, err = out.Write([]byte("one\n")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err = out.Write([]byte("two\n")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(w.currentPath())
	if err != nil || string(data) != "two\n" || stderr.String() != "one\n" {
		t.Fatalf("file %s stderr %s: %v", data, &stderr, err)
	}
}

func TestPrivateFieldsAndErrorsNeverReachJSON(t *testing.T) {
	dir := t.TempDir()
	h, err := Setup(Options{Dir: dir, Level: "debug"})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	Component("worker").With("authorization", "PRIVATE").Debug("failure", "event", "failure", "session_id", "ses_0123456789ABCDEFGHIJKLMNOP", "path", "/PRIVATE", "query", "PRIVATE", "error", fmt.Errorf("PRIVATE: %w", syscall.ECONNREFUSED), slog.Group("nested", "password", "PRIVATE", "session_id", "ses_sk-PRIVATE", "keep", true))
	data, err := os.ReadFile(h.CurrentPath())
	if err != nil || bytes.Contains(data, []byte("PRIVATE")) || !bytes.Contains(data, []byte("connection_refused")) {
		t.Fatalf("%s %v", data, err)
	}
	rec, err := ParseRecord(data)
	if err != nil || !rec.Matches(Filter{Component: "worker", SessionID: "ses_0123456789ABCDEFGHIJKLMNOP"}) || rec.Matches(Filter{SessionID: "other"}) || rec.Matches(Filter{Component: "other"}) {
		t.Fatalf("%+v %v", rec, err)
	}
}

func TestSetupWritesJSONLWithContextAndCurrentSymlink(t *testing.T) {
	dir := t.TempDir()
	h, err := Setup(Options{Dir: dir, Level: "info", RetentionDays: 14, Console: false})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer h.Close()

	ctx := WithActor(WithDocumentID(WithTaskID(WithRequestID(context.Background(), "req_0123456789ABCDEFGHIJKLMNOP"), "tsk_0123456789ABCDEFGHIJKLMNOP"), "doc_0123456789ABCDEFGHIJKLMNOP"), "owner")
	FromContext(ctx, "service.test").Info("hello", "event", "test_event", "count", 3)

	files, err := ListLogFiles(dir)
	if err != nil {
		t.Fatalf("list files: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 log file, got %d", len(files))
	}
	if !privatefile.IsPrivate(files[0]) {
		t.Fatal("log file is not private")
	}
	checkCurrent(t, dir, filepath.Base(files[0]))

	f, err := os.Open(files[0])
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		t.Fatalf("expected a log line: %v", sc.Err())
	}
	rec, err := ParseRecord(sc.Bytes())
	if err != nil {
		t.Fatalf("parse record: %v", err)
	}
	if rec.Level != "info" || rec.Event != "test_event" || rec.Message != "hello" || rec.Component != "service.test" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	for key, want := range map[string]string{
		"request_id": "req_0123456789ABCDEFGHIJKLMNOP", "task_id": "tsk_0123456789ABCDEFGHIJKLMNOP", "document_id": "doc_0123456789ABCDEFGHIJKLMNOP", "actor": "owner",
	} {
		if got := stringField(rec.Fields[key]); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
	if got, ok := rec.Fields["count"].(float64); !ok || got != 3 {
		t.Fatalf("count = %#v, want 3", rec.Fields["count"])
	}
}

func TestSetupLevelFiltering(t *testing.T) {
	dir := t.TempDir()
	h, err := Setup(Options{Dir: dir, Level: "error", RetentionDays: 14, Console: false})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	defer h.Close()

	logger := FromContext(context.Background(), "service.test")
	logger.Info("hidden info", "event", "info_event")
	logger.Warn("hidden warn", "event", "warn_event")
	logger.Error("shown error", "event", "error_event")

	files, err := ListLogFiles(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("list files: %v, count=%d", err, len(files))
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected 1 line at error level, got %d: %s", len(lines), string(data))
	}
	rec, err := ParseRecord([]byte(lines[0]))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if rec.Event != "error_event" {
		t.Fatalf("event = %q, want error_event", rec.Event)
	}
}

func TestDailyWriterRotationAndRetention(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	w, err := newDailyWriter(dir, 3, func() time.Time { return now })
	if err != nil {
		t.Fatalf("new writer: %v", err)
	}
	defer w.Close()

	write := func(day int, text string) {
		now = time.Date(2026, 1, day, 12, 0, 0, 0, time.UTC)
		if _, err := w.Write([]byte(text + "\n")); err != nil {
			t.Fatalf("write day %d: %v", day, err)
		}
	}
	write(1, "day1")
	write(2, "day2")
	write(4, "day4")
	files, err := ListLogFiles(dir)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(files) != 2 || !strings.HasSuffix(files[0], "2026-01-02.log") || !strings.HasSuffix(files[1], "2026-01-04.log") {
		t.Fatalf("after day4 files = %v", files)
	}
	write(5, "day5")
	files, err = ListLogFiles(dir)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(files) != 2 || !strings.HasSuffix(files[0], "2026-01-04.log") || !strings.HasSuffix(files[1], "2026-01-05.log") {
		t.Fatalf("after day5 files = %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatalf("read day4: %v", err)
	}
	if string(data) != "day4\n" {
		t.Fatalf("day4 content = %q", string(data))
	}
	checkCurrent(t, dir, "service-2026-01-05.log")
}

func checkCurrent(t *testing.T, dir, want string) {
	t.Helper()
	link := filepath.Join(dir, currentLink)
	target, err := os.Readlink(link)
	if err != nil && runtime.GOOS == "windows" {
		a, e1 := os.Stat(link)
		b, e2 := os.Stat(filepath.Join(dir, want))
		if e1 == nil && e2 == nil && os.SameFile(a, b) {
			return
		}
	}
	if err != nil || target != want {
		t.Fatalf("current link = %q, want %q: %v", target, want, err)
	}
}

func TestParseFilterAndFormatRecord(t *testing.T) {
	raw := []byte(`{"ts":"2026-01-02T03:04:05Z","level":"warn","event":"quality_event","msg":"hello world","component":"service.test","task_id":"tsk_0123456789ABCDEFGHIJKLMNOP","document_id":"doc_0123456789ABCDEFGHIJKLMNOP","request_id":"req_0123456789ABCDEFGHIJKLMNOP","count":2,"text":"two words"}`)
	rec, err := ParseRecord(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !rec.Matches(Filter{MinLevel: "warn", TaskID: "tsk_0123456789ABCDEFGHIJKLMNOP", DocumentID: "doc_0123456789ABCDEFGHIJKLMNOP", RequestID: "req_0123456789ABCDEFGHIJKLMNOP", Event: "quality_event"}) {
		t.Fatal("expected record to match filters")
	}
	if rec.Matches(Filter{MinLevel: "error"}) {
		t.Fatal("record should not match higher min level")
	}
	if rec.Matches(Filter{TaskID: "tsk_2"}) {
		t.Fatal("record should not match wrong task")
	}
	if rec.Matches(Filter{Since: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)}) {
		t.Fatal("record should not match later since")
	}
	formatted := FormatRecord(rec)
	for _, want := range []string{"WARN [service.test]", "event=quality_event", "hello world", "count=2", `text="two words"`} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("formatted record missing %q: %s", want, formatted)
		}
	}
}
