package command

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gocat/internal/memory/logging"
)

func TestFollowPartialRotationAndTruncation(t *testing.T) {
	dir := t.TempDir()
	write := func(day int, raw string, flags int) {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("service-2027-01-%02d.log", day)), os.O_CREATE|os.O_WRONLY|flags, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.WriteString(f, raw)
		if e := f.Close(); err != nil || e != nil {
			t.Fatal(err, e)
		}
	}
	write(1, "bad\n{\"event\":\"first\"}\n{\"event\":\"sec", os.O_APPEND)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	done := make(chan error, 1)
	go func() {
		done <- showLogs(ctx, dir, logging.Filter{JSON: true}, 1, true, w)
		w.Close()
	}()
	sc := bufio.NewScanner(r)
	want := func(event string) {
		t.Helper()
		if !sc.Scan() || sc.Text() != `{"event":"`+event+`"}` {
			t.Fatalf("want %s got %s, %v", event, sc.Text(), sc.Err())
		}
	}
	want("first")
	write(1, "ond\"}\n", os.O_APPEND)
	write(2, "{\"event\":\"third\"}\n", os.O_APPEND)
	if err := os.Remove(filepath.Join(dir, "service-2027-01-01.log")); err != nil {
		t.Fatal(err)
	}
	want("second")
	want("third")
	write(2, "{\"event\":\"4\"}\n", os.O_TRUNC)
	want("4")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
