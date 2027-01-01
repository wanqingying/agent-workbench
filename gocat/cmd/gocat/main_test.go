package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestServeIsolatesFailureAndWaitsForShutdown(t *testing.T) {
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

func TestValidateBeforeStarting(t *testing.T) {
	for _, names := range [][]string{nil, {"a", "a"}, {"a", "unknown"}} {
		if err := serve(t.Context(), names, map[string]module{"a": func(context.Context) error { t.Error("unexpected start"); return nil }}); err == nil {
			t.Fatal(names)
		}
	}
}
