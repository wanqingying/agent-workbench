package collector

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gocat/internal/memory/service"
)

func privateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (c *client) offFile(id string) string {
	return filepath.Join(c.controlDir, fmt.Sprintf("off-%x", sha256.Sum256([]byte(id))))
}
func (c *client) blocked(id string) bool {
	_, err := os.Stat(c.offFile(id))
	return !errors.Is(err, os.ErrNotExist)
}
func (c *client) hint(id string) string {
	c.controls.Lock()
	defer c.controls.Unlock()
	return c.hints[id]
}
func (c *client) clearHint(id string, ids []string) {
	c.controls.Lock()
	defer c.controls.Unlock()
	if slices.Contains(ids, c.hints[id]) {
		delete(c.hints, id)
	}
}

func (c *client) syncOff(ctx context.Context, id string, p service.Policy) error {
	c.controls.Lock()
	defer c.controls.Unlock()
	return c.syncOffLocked(ctx, id, p)
}
func (c *client) syncOffLocked(ctx context.Context, id string, p service.Policy) error {
	b, err := os.ReadFile(c.offFile(id))
	if err != nil {
		return err
	}
	at, err := strconv.ParseInt(string(b), 10, 64)
	if err != nil {
		return err
	}
	if p.Enabled {
		p.Enabled = false
		var result service.Policy
		if err = c.call(ctx, request{Action: "policy", Policy: &p, Session: id, At: at}, &result); err != nil {
			return err
		}
		if result.Enabled {
			return service.ErrConflict
		}
	}
	return os.Remove(c.offFile(id))
}

func projectHandler(token string, resolve func(string) *client, device *client) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "POST" || len(r.Header.Values("Origin")) != 0 || token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		id := r.Header.Get("X-Memory-Source-Session-ID")
		if id == "" {
			http.Error(w, "missing session", 400)
			return
		}
		sess, err := device.source.GetSession(r.Context(), id)
		if err != nil || sess.ID != id || !sess.Eligible(sess.Location.Directory) {
			http.Error(w, "unauthorized session", 403)
			return
		}
		c := resolve(sess.Location.Directory)
		if c == nil {
			http.Error(w, "unauthorized session", 403)
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/api/tools/")
		input, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil || !json.Valid(input) {
			http.Error(w, "invalid input", 400)
			return
		}
		out, err := c.work(r.Context(), action, id, r.Header.Get("X-Memory-Source-Message-ID"), input)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
}

func (c *client) work(ctx context.Context, action, id, msg string, raw []byte) (any, error) {
	at := time.Now().UnixMilli()
	if action == "memory_switch" {
		c.controls.Lock()
		defer c.controls.Unlock()
		var in struct {
			Enabled *bool `json:"enabled"`
			Version int   `json:"version"`
		}
		if json.Unmarshal(raw, &in) != nil {
			return nil, service.ErrInvalid
		}
		if in.Enabled != nil && !*in.Enabled {
			if !c.blocked(id) {
				if err := privateFile(c.offFile(id), []byte(strconv.FormatInt(at, 10))); err != nil {
					return nil, err
				}
			}
			delete(c.hints, id)
		}
		var states map[string]service.Progress
		if err := c.call(ctx, request{Action: "progress", Sessions: []string{id}, At: at}, &states); err != nil {
			if c.blocked(id) {
				return map[string]any{"enabled": false, "pending": true}, nil
			}
			// The plugin reads before toggling. Allow disabling even while offline.
			if in.Enabled == nil {
				return service.Policy{Enabled: true}, nil
			}
			return nil, err
		}
		p := states[id].Policy
		if c.blocked(id) {
			if err := c.syncOffLocked(ctx, id, p); err != nil {
				return map[string]any{"enabled": false, "pending": true}, nil
			}
			if p.Enabled {
				p.Version++
				p.Enabled = false
			}
		}
		if in.Enabled == nil || !*in.Enabled {
			return p, nil
		}
		var result service.Policy
		err := c.call(ctx, request{Action: "policy", Session: id, At: at, Policy: &service.Policy{Enabled: true, Version: in.Version}}, &result)
		if err == nil && !result.Enabled {
			err = service.ErrConflict
		}
		return result, err
	}
	if c.blocked(id) {
		return nil, service.ErrForbidden
	}
	switch action {
	case "memory_hint":
		if msg == "" {
			return nil, service.ErrInvalid
		}
		var states map[string]service.Progress
		if err := c.call(ctx, request{Action: "progress", Sessions: []string{id}, At: at}, &states); err != nil || !states[id].Enabled {
			return nil, service.ErrForbidden
		}
		c.controls.Lock()
		c.hints[id] = msg
		c.controls.Unlock()
		select {
		case c.wake <- struct{}{}:
		default:
		}
		return map[string]bool{"hinted": true}, nil
	case "memory_submit":
		var in struct {
			Attachments []json.RawMessage `json:"attachments"`
			Visibility  string            `json:"requested_visibility"`
		}
		if json.Unmarshal(raw, &in) != nil || len(in.Attachments) > 0 || in.Visibility != "" && in.Visibility != "private" {
			return nil, errors.New("client supports private text submissions only")
		}
	case "memory_search", "memory_read", "memory_status", "memory_activity":
	default:
		return nil, service.ErrForbidden
	}
	var out any
	err := c.call(ctx, request{Action: action, Session: id, At: at, Work: raw}, &out)
	return out, err
}
