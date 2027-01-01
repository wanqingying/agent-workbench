package collector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"gocat/internal/memory/config"
)

func TestManagerReuseRestartAndPrivacy(t *testing.T) {
	dir, workspace := t.TempDir(), t.TempDir()
	var created, waits atomic.Int32
	var unavailable atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if unavailable.Load() {
			w.WriteHeader(503)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/api/session/")
		if strings.HasSuffix(r.URL.Path, "/wait") {
			waits.Add(1)
			w.WriteHeader(204)
			return
		}
		if r.Method == "POST" {
			id = fmt.Sprintf("manager-%d", created.Add(1))
		}
		json.NewEncoder(w).Encode(map[string]any{"id": id, "agent": "memory-manager", "location": map[string]string{"directory": workspace}, "time": map[string]int{"busy": 2, "idle": 1}})
	}))
	defer server.Close()
	start := func() *client {
		c, err := newClient(config.Config{OpenCodeURL: server.URL}, "https://example.org", "test")
		if err != nil {
			t.Fatal(err)
		}
		c.controlDir = dir
		c.workspace = workspace
		return c
	}
	c := start()
	check := func(epoch, expected string) {
		t.Helper()
		id, err := c.manager(t.Context(), epoch)
		if err != nil || id != expected {
			t.Fatal(id, err)
		}
	}
	check("", "manager-1")
	check("", "manager-1")
	c = start()
	check("", "manager-1")
	if created.Load() != 1 || waits.Load() != 2 {
		t.Fatal(created.Load(), waits.Load())
	}
	unavailable.Store(true)
	if _, err := c.manager(t.Context(), ""); err == nil {
		t.Fatal("must not create on transport error")
	}
	unavailable.Store(false)
	check("", "manager-1")
	check("forgotten", "manager-2")
	check("forgotten", "manager-2")
	if _, err := c.work(t.Context(), "memory_switch", "ses", "", []byte(`{"toggle":true}`)); err != nil || !c.blocked("ses") {
		t.Fatal(err)
	}
	c = start()
	if !c.blocked("ses") {
		t.Fatal("offline boundary lost")
	}
	check("forgotten", "manager-3")
}

func TestQueuePromotesCorrectionAndCoalesces(t *testing.T) {
	q := newQueue()
	q.add(candidate{id: "one"}, false)
	q.add(candidate{id: "two"}, false)
	q.add(candidate{id: "two", updated: 3}, true)
	if j, ok := q.next(); !ok || j.id != "two" || j.updated != 3 {
		t.Fatal(j)
	}
	if j, ok := q.next(); !ok || j.id != "one" {
		t.Fatal(j)
	}
	if _, ok := q.next(); ok {
		t.Fatal("duplicate")
	}
}
