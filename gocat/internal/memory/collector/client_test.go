package collector

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/api"
	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
	"gocat/internal/memory/store"
)

type auth struct{ token string }

func (a auth) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "Bearer "+a.token)
	return http.DefaultTransport.RoundTrip(r)
}

func TestAcrossEnvironments(t *testing.T) {
	ctx := t.Context()
	at := time.Now().Add(-time.Hour)
	ms := at.UnixMilli()
	cfg := config.Config{DataDir: t.TempDir(), BackupDir: t.TempDir(), WorkerMaxAttempts: 3, MaxRequestBytes: 2 << 20, RemoteMCPHost: "center.example.org"}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := service.New(cfg, st)
	center := api.New(svc, cfg).RemoteHandler()
	var offline atomic.Bool
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(503)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if bytes.Contains(raw, []byte("仅留原机")) {
			t.Error("uncited material uploaded")
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		r.Host = cfg.RemoteMCPHost
		r.Header.Set("X-Forwarded-Proto", "https")
		center.ServeHTTP(w, r)
	}))
	defer tls.Close()
	dir := t.TempDir()
	grants := filepath.Join(cfg.DataDir, "config", "collectors")
	if err = os.MkdirAll(grants, 0700); err != nil {
		t.Fatal(err)
	}
	localTools, bind := api.LocalTools("only-local")
	loop := httptest.NewServer(localTools)
	defer loop.Close()
	m := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	tools, err := m.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: loop.URL + "/internal/increment", DisableStandaloneSSE: true, HTTPClient: &http.Client{Transport: auth{"only-local"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tools.Close()
	secondDir := t.TempDir()
	var newProject atomic.Bool
	var calls atomic.Int32
	raw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		source := map[string]any{"id": "ses_same", "agent": "build", "location": map[string]string{"directory": dir}, "time": map[string]int64{"updated": ms + 10, "idle": ms + 10}}
		switch r.URL.Path {
		case "/api/session":
			if r.Method == "GET" {
				rows := []any{source}
				if newProject.Load() && !r.URL.Query().Has("directory") {
					rows = append(rows, map[string]any{"id": "new_session", "agent": "build", "location": map[string]string{"directory": secondDir}, "time": map[string]int64{"updated": time.Now().UnixMilli()}}, map[string]any{"id": "manager", "agent": "memory-manager", "location": map[string]string{"directory": dir + "/manager"}, "time": map[string]int64{"updated": ms + 1}})
				}
				enc.Encode(map[string]any{"data": rows})
			} else {
				var session map[string]any
				json.NewDecoder(r.Body).Decode(&session)
				session["id"] = "manager"
				enc.Encode(session)
			}
		case "/api/session/ses_same":
			enc.Encode(source)
		case "/api/session/ses_second":
			source["id"] = "ses_second"
			source["location"] = map[string]string{"directory": secondDir}
			enc.Encode(source)
		case "/api/session/ses_same/message":
			fmt.Fprintf(w, `{"data":[{"type":"idle","id":"idle1","time":{"created":%d}},{"type":"user","id":"msg1","time":{"created":%d},"text":"备份需要试恢复。仅留原机"}]}`, ms+10, ms+1)
		case "/api/session/manager/prompt":
			calls.Add(1)
			var prompt struct{ Text string }
			json.NewDecoder(r.Body).Decode(&prompt)
			task := regexp.MustCompile(`tsk_\w+`).FindString(prompt.Text)
			attempt := regexp.MustCompile(`attempt_[A-Z0-9]+`).FindString(prompt.Text)
			call := func(name string, args map[string]any) string {
				if name != "memory_tags" {
					args["task_id"] = task
				}
				res, err := tools.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: map[string]any{"attempt_id": attempt, "input": args}})
				if err != nil {
					t.Error(err)
					return ""
				}
				text := res.Content[0].(*mcp.TextContent).Text
				if res.IsError {
					t.Errorf("%s: %s", name, text)
				}
				return text
			}
			var taskInfo model.Task
			json.Unmarshal([]byte(call("memory_task_get", map[string]any{})), &taskInfo)
			if !strings.Contains(call("memory_tags", map[string]any{"query": "备份"}), `"tags"`) {
				t.Error("missing remote tag page")
			}
			if !strings.Contains(call("memory_source_read", map[string]any{}), "仅留原机") {
				t.Error("missing local source")
			}
			call("memory_plan_submit", map[string]any{"summary": "备份验收", "operations": []any{map[string]any{"action": "create", "title": "备份验收", "summary": "检查备份能否恢复", "body": "备份需要试恢复。", "type": "procedure", "valid_from": "2026-01-01", "sources": []any{map[string]string{"kind": "session", "session_id": taskInfo.SourceSessionID, "message_id": "msg1", "excerpt": "备份需要试恢复。"}}}}})
		case "/api/experimental/session/manager/wait":
			w.WriteHeader(204)
		case "/api/session/manager/message":
			w.Write([]byte(`{"data":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer raw.Close()
	setup := func(name string) *client {
		token := name + "." + strings.Repeat("a", 64)
		c, err := newClient(config.Config{OpenCodeURL: raw.URL, ProactiveDirectory: dir}, tls.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		c.bind = bind
		c.workspace = t.TempDir()
		c.controlDir = t.TempDir()
		c.http.Transport = tls.Client().Transport
		c.hints = map[string]string{}
		grant := api.Grant{Binding: service.Binding{Instance: name, Project: "pilot"}, DirectoryHash: c.hash, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(token)))}
		b, _ := json.Marshal(grant)
		if err = os.WriteFile(filepath.Join(grants, name+".json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, b := setup("home"), setup("office")
	wrong := a.hash
	a.hash = strings.Repeat("f", 64)
	if err := a.scan(ctx, at); err == nil {
		t.Fatal("accepted unbound directory")
	}
	a.hash = wrong
	if err = b.call(ctx, request{Action: "activate", At: ms}, nil); err != nil {
		t.Fatal(err)
	}
	if err = b.call(ctx, request{Action: "discover", At: ms}, nil); err == nil {
		t.Fatal("list grant allowed device discovery")
	}
	deviceGrant := api.Grant{Device: true, Binding: service.Binding{Instance: "home"}, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(a.token)))}
	grantJSON, _ := json.Marshal(deviceGrant)
	if err = os.WriteFile(filepath.Join(grants, "home.json"), grantJSON, 0600); err != nil {
		t.Fatal(err)
	}
	if err = a.call(ctx, request{Action: "discover", At: ms}, nil); err != nil {
		t.Fatal(err)
	}
	dynamic, err := newClient(config.Config{OpenCodeURL: raw.URL, ProactiveDirectory: secondDir}, tls.URL, a.token)
	if err != nil {
		t.Fatal(err)
	}
	dynamic.http.Transport = tls.Client().Transport
	dynamic.controlDir = t.TempDir()
	resolve := func(d string) *client {
		if d == dir {
			return a
		}
		if d == secondDir {
			return dynamic
		}
		t.Fatalf("unexpected directory %s", d)
		return nil
	}
	if err = a.discover(ctx, time.Now(), resolve); err != nil {
		t.Fatal(err)
	}
	job, ok := a.queue.next()
	if !ok || calls.Load() != 0 {
		t.Fatal("scanner did not defer model work")
	}
	a.queue.execute(ctx, job)
	newProject.Store(true)
	if err = a.discover(ctx, time.Now(), resolve); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	if job, ok := a.queue.next(); ok {
		a.queue.execute(ctx, job)
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate work")
	}
	if _, ok := dynamic.active["new_session"]; !ok {
		t.Fatal("new project missed")
	}
	if since, e := svc.RemoteActivation(service.Binding{Instance: "home", Project: "dir_" + dynamic.hash}, ms+100); e != nil || since != ms {
		t.Fatal("first turn would be skipped", since, e)
	}
	if err = os.Remove(filepath.Join(grants, "home.json")); err != nil {
		t.Fatal(err)
	}
	if err = a.scan(ctx, time.Now()); err == nil {
		t.Fatal("revoked instance scanned")
	}
	out, err := b.work(ctx, "memory_search", "ses_same", "", []byte(`{"query":"备份验收"}`))
	if err != nil || !strings.Contains(fmt.Sprint(out), "备份验收") {
		t.Fatal(out, err)
	}
	if _, err := b.work(ctx, "memory_tags", "ses_same", "", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	hits, err := svc.Search(ctx, model.SearchRequest{Query: "备份验收"})
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	doc, err := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: hits[0].DocumentID, IncludeSources: true})
	if err != nil || len(doc.SourceEvidence) != 1 || doc.Document.Sources[0].SessionID != "remote/home/ses_same" {
		t.Fatal(doc, err)
	}
	second, err := newClient(config.Config{OpenCodeURL: raw.URL, ProactiveDirectory: secondDir}, tls.URL, b.token)
	if err != nil {
		t.Fatal(err)
	}
	second.controlDir = t.TempDir()
	second.http.Transport = tls.Client().Transport
	if err = second.call(ctx, request{Action: "activate", At: ms}, nil); err == nil {
		t.Fatal("unexpected access before grant")
	}
	grant := api.Grant{Binding: service.Binding{Instance: "office", Project: "pilot"}, DirectoryHash: b.hash, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(b.token))), Projects: map[string]string{second.hash: "second"}}
	data, err := json.Marshal(grant)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(grants, "office.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = second.call(ctx, request{Action: "activate", At: ms}, nil); err != nil {
		t.Fatal(err)
	}
	work := projectHandler("work-only", func(d string) *client { return map[string]*client{dir: b, secondDir: second}[d] }, b)
	workCall := func(id string) int {
		req := httptest.NewRequest("POST", "/api/tools/memory_search", strings.NewReader(`{"query":"备份验收"}`))
		req.Header.Set("Authorization", "Bearer work-only")
		req.Header.Set("X-Memory-Source-Session-ID", id)
		rec := httptest.NewRecorder()
		work.ServeHTTP(rec, req)
		return rec.Code
	}
	if workCall("ses_same") != 200 || workCall("other") != 403 {
		t.Fatal("work session binding")
	}
	offline.Store(true)
	if _, err = b.work(ctx, "memory_switch", "ses_same", "", []byte(`{"enabled":false,"version":0}`)); err != nil || !b.blocked("ses_same") {
		t.Fatal(err)
	}
	offline.Store(false)
	if err = b.scan(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	p, err := svc.RemoteProgress(service.Binding{Instance: "office", Project: "pilot"}, "ses_same", ms)
	if err != nil || p.Enabled || p.After != "" || calls.Load() != 1 {
		t.Fatal(p, err)
	}
	if workCall("ses_same") == 200 {
		t.Fatal("disabled work session admitted")
	}
	if workCall("ses_second") != 200 {
		t.Fatal("other project unavailable")
	}
	var states map[string]service.Progress
	if err = second.call(ctx, request{Action: "progress", Sessions: []string{"ses_same"}, At: ms}, &states); err != nil || states["ses_same"].Enabled {
		t.Fatal("moved session lost its disabled policy", err)
	}
	if err = os.Remove(filepath.Join(grants, "office.json")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*client{b, second} {
		if c.call(ctx, request{Action: "activate", At: ms}, nil) == nil {
			t.Fatal("revoked device retained project")
		}
	}
}

func TestProjectDirs(t *testing.T) {
	for _, tc := range []struct {
		flag, list    string
		auto, invalid bool
	}{{"", "", true, false}, {"true", "", true, false}, {"", "existing", false, false}, {"false", "existing", false, false}, {"1", "existing", false, true}, {"typo", "", false, true}} {
		got, err := autoDiscovery(tc.flag, "", tc.list)
		if got != tc.auto || (err != nil) != tc.invalid {
			t.Fatal(tc, got, err)
		}
	}
	a, b := t.TempDir(), t.TempDir()
	sep := string(os.PathListSeparator)
	dirs, err := projectDirs("", a+sep+b)
	if err != nil || len(dirs) != 2 || dirs[0] != a || dirs[1] != b {
		t.Fatal(dirs, err)
	}
	for _, list := range []string{"", a + sep + a, a + sep + "relative", a + sep} {
		if _, err = projectDirs("", list); err == nil {
			t.Fatal(list)
		}
	}
	if _, err = projectDirs(a, b); err == nil {
		t.Fatal("ambiguous configuration")
	}
}
