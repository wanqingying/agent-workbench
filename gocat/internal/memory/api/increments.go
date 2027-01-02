package api

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/ids"
	"gocat/internal/memory/service"
)

type LocalAttempt func(context.Context, string, any) (any, error)

// Only mount the per-attempt increment tools. No knowledge database,
// explicit manager, device token or administrative routes on the client.
func LocalTools(token string) (http.Handler, func(LocalAttempt) (string, func())) {
	s := &Server{}
	srv := s.newInternalMCPServer(true)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	mux := http.NewServeMux()
	mux.Handle("/internal/increment", s.requireLoopback(s.requireBearer(token, h)))
	return mux, func(fn LocalAttempt) (string, func()) {
		key := ids.New("attempt")
		s.attempts.Store(key, fn)
		return key, func() { s.attempts.Delete(key) }
	}
}

type Grant struct {
	Device bool `json:",omitempty"`
	service.Binding
	Digest, DirectoryHash string
	Projects              map[string]string `json:",omitempty"` // additional directory digest -> stable project ID
}

func (g Grant) binding(hash string) (service.Binding, bool) {
	b := g.Binding
	if g.Device {
		_, err := hex.DecodeString(hash)
		b.Project = "dir_" + hash
		return b, len(hash) == 64 && err == nil && b.Valid()
	}
	if len(hash) != 64 || len(g.DirectoryHash) != 64 || !b.Valid() {
		return service.Binding{}, false
	}
	seen := map[string]bool{b.Project: true}
	for key, project := range g.Projects {
		if key == g.DirectoryHash || len(key) != 64 || seen[project] || !deviceName.MatchString(project) {
			return service.Binding{}, false
		}
		seen[project] = true
	}
	if hash != g.DirectoryHash {
		b.Project = g.Projects[hash]
	}
	return b, b.Valid()
}

type IncrementRequest struct {
	Epoch                 *string         `json:",omitempty"`
	Attempt               int             `json:",omitempty"`
	Work                  json.RawMessage `json:",omitempty"`
	Action, DirectoryHash string
	Session, Task, Owner  string                   `json:",omitempty"`
	Sessions              []string                 `json:",omitempty"`
	At                    int64                    `json:",omitempty"`
	Policy                *service.Policy          `json:",omitempty"`
	Manifest              *service.Manifest        `json:",omitempty"`
	Receipt               *service.Receipt         `json:",omitempty"`
	Search                *SearchInput             `json:",omitempty"`
	Tags                  *service.TagQuery        `json:",omitempty"`
	Read                  *ReadInput               `json:",omitempty"`
	Usage                 map[string]service.Usage `json:",omitempty"`
}

func (s *Server) incrementRequest(w http.ResponseWriter, r *http.Request, name, digest string) {
	if r.Method != "POST" {
		http.Error(w, "POST required", 405)
		return
	}
	path := filepath.Join(s.cfg.DataDir, "config", "collectors", name+".json")
	var grant Grant
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &grant) != nil || grant.Instance != name || subtle.ConstantTimeCompare([]byte(grant.Digest), []byte(digest)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	authorized := func() bool {
		current, err := os.ReadFile(path)
		return err == nil && subtle.ConstantTimeCompare(current, data) == 1
	}
	var in IncrementRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, s.cfg.MaxRequestBytes))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid input", 400)
		return
	}
	if grant.Device && in.Action == "discover" {
		since, err := s.svc.RemoteActivation(service.Binding{Instance: name, Project: "device_activation"}, in.At)
		if err != nil {
			http.Error(w, "activation failed", 400)
			return
		}
		json.NewEncoder(w).Encode(since)
		return
	}
	binding, ok := grant.binding(in.DirectoryHash)
	if !ok {
		http.Error(w, "project mismatch", 403)
		return
	}
	if grant.Device && in.At > 0 && (in.Action == "activate" || in.Action == "progress" || in.Work != nil) {
		// A newly discovered project may already contain a completed first turn.
		in.At, err = s.svc.RemoteActivation(service.Binding{Instance: name, Project: "device_activation"}, in.At)
		if err != nil {
			http.Error(w, "activation failed", 500)
			return
		}
	}
	out, err := s.incrementAction(r.Context(), binding, in, authorized)
	if err != nil {
		status := 500
		switch {
		case errors.Is(err, service.ErrInvalid):
			status = 400
		case errors.Is(err, service.ErrForbidden):
			status = 403
		case errors.Is(err, service.ErrConflict), errors.Is(err, service.ErrNoTask):
			status = 409
		case errors.Is(err, service.ErrUnavailable):
			status = 503
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	if strings.HasPrefix(in.Action, "memory_") {
		if notice, e := s.svc.DeviceNotice(name); e == nil && notice != "" {
			w.Header().Set("X-Memory-Notice", url.QueryEscape(notice))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func (s *Server) incrementAction(ctx context.Context, b service.Binding, q IncrementRequest, authorized func() bool) (any, error) {
	switch q.Action {
	case "activate":
		return s.svc.RemoteActivation(b, q.At)
	case "progress":
		if len(q.Sessions) == 0 || len(q.Sessions) > 100 {
			return nil, service.ErrInvalid
		}
		out := map[string]service.Progress{}
		for _, id := range q.Sessions {
			p, err := s.svc.RemoteProgress(b, id, q.At)
			if err != nil {
				return nil, err
			}
			out[id] = p
		}
		return out, nil
	case "policy":
		if q.Policy == nil {
			return nil, service.ErrInvalid
		}
		return s.svc.RemotePolicy(b, q.Session, q.Policy.Version, q.Policy.Enabled, q.At)
	case "register":
		if q.Manifest == nil {
			return nil, service.ErrInvalid
		}
		return s.svc.RegisterRange(ctx, b, q.Session, *q.Manifest)
	case "memory_search", "memory_tags", "memory_read", "memory_submit", "memory_status", "memory_activity":
		p, err := s.svc.RemoteProgress(b, q.Session, q.At)
		if err != nil || !p.Enabled {
			return nil, service.ErrForbidden
		}
		switch q.Action {
		case "memory_tags":
			var v service.TagQuery
			if json.Unmarshal(q.Work, &v) == nil {
				return s.Tags(ctx, v)
			}
		case "memory_search":
			var v SearchInput
			if json.Unmarshal(q.Work, &v) == nil {
				return s.Search(ctx, v)
			}
		case "memory_read":
			var v ReadInput
			if json.Unmarshal(q.Work, &v) == nil {
				return s.Read(ctx, v)
			}
		case "memory_status":
			var v StatusInput
			if json.Unmarshal(q.Work, &v) == nil {
				return s.Status(ctx, v)
			}
		case "memory_activity":
			var v service.ActivityQuery
			if json.Unmarshal(q.Work, &v) == nil {
				if v.Session != "" {
					v.Session = "remote/" + b.Instance + "/" + v.Session
				}
				changes, err := s.svc.Activity(v)
				if err != nil {
					return nil, err
				}
				daily, err := s.svc.Daily(time.Now().UTC().Format("2006-01-02"))
				return map[string]any{"changes": changes, "global_daily_usage": daily, "soft_budget": s.cfg.DailyTokens, "discovery_enabled": true}, err
			}
		case "memory_submit":
			var v remoteInput
			if json.Unmarshal(q.Work, &v) == nil {
				return s.remoteSubmit(context.WithValue(ctx, deviceKey{}, b.Instance), v)
			}
		}
		return nil, service.ErrInvalid
	case "usage":
		return nil, s.svc.RemoteUsage(b, q.Session, q.Task, q.Attempt, q.Usage)
	}
	if err := s.svc.RemoteAttempt(b, q.Session, q.Task, q.Owner); err != nil {
		return nil, err
	}
	epoch, err := s.svc.ServiceState(ctx, "manager_epoch")
	if err != nil {
		return nil, err
	}
	if q.Action == "manager" {
		return epoch, nil
	}
	if q.Epoch != nil && *q.Epoch != epoch && q.Action != "retry" {
		return nil, service.ErrConflict
	}
	switch q.Action {
	case "heartbeat":
		return nil, s.svc.HeartbeatTask(ctx, q.Task, q.Owner, 900)
	case "finish":
		if q.Receipt != nil {
			q.Receipt.ManagerEpoch = q.Epoch
			return nil, s.svc.FinishRemote(ctx, b, q.Session, q.Task, q.Owner, *q.Receipt, authorized)
		}
	case "tags":
		if q.Tags != nil {
			return s.Tags(ctx, *q.Tags)
		}
	case "search":
		if q.Search != nil {
			return s.Search(ctx, *q.Search)
		}
	case "read":
		if q.Read != nil {
			return s.Read(ctx, *q.Read)
		}
	case "retry":
		return nil, s.svc.ReleaseTaskForRetry(ctx, q.Task, q.Owner, "远端整理未完成")
	case "wait":
		return nil, s.svc.MarkWaitingForSource(ctx, q.Task, q.Owner, "远端材料不足")
	}
	return nil, service.ErrInvalid
}
