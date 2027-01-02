// Package collector runs the OpenCode side of proactive memory. Only the
// center owns the knowledge database, write queue, and durable checkpoints.
package collector

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gocat/internal/lifecycle"
	"gocat/internal/memory/api"
	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/opencode"
	"gocat/internal/memory/privatefile"
	"gocat/internal/memory/runlock"
	"gocat/internal/memory/service"
)

type request = api.IncrementRequest
type checkpoint struct {
	updated int64
	after   string
	version int
	day     int64
}
type client struct {
	access                           string
	queue                            *workQueue
	corrections                      map[string]string
	cfg                              config.Config
	source                           *opencode.Client
	http                             *http.Client
	endpoint, token, hash, workspace string
	bind                             func(api.LocalAttempt) (string, func())
	active                           map[string]int64
	controls                         sync.Mutex
	hints                            map[string]string
	wake                             chan struct{}
	controlDir                       string
}

func newClient(cfg config.Config, center, token string) (*client, error) {
	u, err := url.Parse(center)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" && u.Path != "/" || token == "" {
		return nil, errors.New("set MEMORY_CENTER_URL to the HTTPS origin and provide MEMORY_COLLECTOR_TOKEN")
	}
	local, err := url.Parse(cfg.OpenCodeURL)
	if err != nil || local.Scheme != "http" || !net.ParseIP(local.Hostname()).IsLoopback() || local.User != nil {
		return nil, errors.New("client requires a loopback OPENCODE_URL")
	}
	src := opencode.NewClient(cfg.OpenCodeURL, cfg.OpenCodeUsername, cfg.OpenCodePassword)
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	src.HTTP.CheckRedirect = noRedirect
	return &client{queue: newQueue(), cfg: cfg, source: src, http: &http.Client{Timeout: 60 * time.Second, CheckRedirect: noRedirect}, endpoint: strings.TrimSuffix(center, "/") + "/v1/increments", token: token, hash: fmt.Sprintf("%x", sha256.Sum256([]byte(cfg.ProactiveDirectory))), active: map[string]int64{}}, nil
}

func (c *client) call(ctx context.Context, q request, out any) error {
	q.DirectoryHash = c.hash
	body, err := json.Marshal(q)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return service.ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("center %s: HTTP %d", q.Action, resp.StatusCode)
	}
	if h, ok := ctx.Value(noticeHeader{}).(http.Header); ok && resp.StatusCode == 200 && resp.Header.Get("X-Memory-Notice") != "" {
		h.Set("X-Memory-Notice", resp.Header.Get("X-Memory-Notice"))
	}
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

// One GoCat process and one loopback listener per OpenCode installation.
// Project workers keep their own activation cursor, hints and offline controls.
func projectDirs(single, list string) ([]string, error) {
	if list == "" && single != "" {
		return []string{single}, nil
	}
	if single != "" || list == "" {
		return nil, errors.New("set exactly one of MEMORY_PROACTIVE_DIRECTORY or MEMORY_PROACTIVE_DIRECTORIES")
	}
	dirs := filepath.SplitList(list)
	seen := map[string]bool{}
	for i, dir := range dirs {
		if !filepath.IsAbs(dir) {
			return nil, errors.New("each project must be an absolute directory")
		}
		dir = filepath.Clean(dir)
		if seen[dir] {
			return nil, errors.New("duplicate project directory")
		}
		seen[dir] = true
		dirs[i] = dir
	}
	if len(dirs) == 0 {
		return nil, service.ErrInvalid
	}
	return dirs, nil
}

func autoDiscovery(flag, single, list string) (bool, error) {
	switch flag {
	case "":
		return single == "" && list == "", nil
	case "true", "1":
		if single != "" || list != "" {
			return false, errors.New("clear directory restrictions before enabling device discovery")
		}
		return true, nil
	case "false", "0":
		return false, nil
	default:
		return false, errors.New("invalid MEMORY_AUTO_DISCOVER; use true or false")
	}
}

func Serve(ctx context.Context) error {
	cfg, err := config.Read()
	if err != nil {
		return err
	}
	list := os.Getenv("MEMORY_PROACTIVE_DIRECTORIES")
	auto, err := autoDiscovery(os.Getenv("MEMORY_AUTO_DISCOVER"), cfg.ProactiveDirectory, list)
	if err != nil {
		return err
	}
	var dirs []string
	if !auto {
		dirs, err = projectDirs(cfg.ProactiveDirectory, list)
	}
	if err != nil {
		return err
	}
	center, token := os.Getenv("MEMORY_CENTER_URL"), os.Getenv("MEMORY_COLLECTOR_TOKEN")
	host, _, err := net.SplitHostPort(cfg.PublicAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("client requires loopback MEMORY_PUBLIC_ADDR")
	}
	ln, err := net.Listen("tcp", cfg.PublicAddr)
	if err != nil {
		return err
	}
	defer ln.Close()
	cfg.PublicURL = "http://" + ln.Addr().String()
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	// The device connection carries no project hash until routed.
	cfg.ProactiveDirectory = ""
	device, err := newClient(cfg, center, token)
	if err != nil {
		return err
	}
	device.hash = ""
	device.wake = make(chan struct{}, 1)
	instance, _, _ := strings.Cut(token, ".")
	prefix := device.endpoint + "\x00" + instance + "\x00"
	key := func(hash string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(prefix+hash)))[:24] }
	deviceDir := filepath.Join(base, "gocat", "device-"+key(""))
	device.controlDir = deviceDir
	lock, err := runlock.Acquire(deviceDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	workToken, err := localToken(filepath.Join(deviceDir, "tool-token"))
	if err != nil {
		return err
	}
	cfg.InternalToken, err = localToken(filepath.Join(deviceDir, "manager-token"))
	if err != nil {
		return err
	}
	// Keep the manager endpoint stable across directory reordering. Every attempt
	// has a fresh manager session and its own handler bound to one project.
	cfg.ProactiveDirectory = ""
	cfg.OpenCodeWorkDir = filepath.Join(base, "gocat", "manager-"+key(""))
	ws, err := opencode.EnsureIncrementWorkspace(cfg)
	if err != nil {
		return err
	}
	handler, bind := api.LocalTools(cfg.IncrementToken())
	queue := newQueue()
	slices.Sort(dirs)
	access := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(dirs, "\x00")+"\x00"+token)))
	projects := map[string]*client{}
	var mu sync.Mutex
	resolve := func(dir string) *client {
		mu.Lock()
		defer mu.Unlock()
		if c := projects[dir]; c != nil {
			return c
		}
		if !filepath.IsAbs(dir) || dir == ws.Directory || (!auto && !slices.Contains(dirs, dir)) {
			return nil
		}
		local := cfg
		local.ProactiveDirectory = dir
		c, err := newClient(local, center, token)
		if err != nil {
			return nil
		}
		c.source = device.source
		c.http = device.http
		c.controlDir = deviceDir
		c.queue = queue
		c.access = access
		if err := migrateControls(filepath.Join(base, "gocat", "client-"+key(c.hash)), deviceDir); err != nil {
			return nil
		}
		c.workspace = ws.Directory
		c.bind = bind
		c.hints = map[string]string{}
		c.wake = device.wake
		if !auto {
			c.wake = make(chan struct{}, 1)
		}
		projects[dir] = c
		return c
	}
	for _, dir := range dirs {
		if resolve(dir) == nil {
			return errors.New("cannot initialize project")
		}
	}
	log.Printf("memory client: auto discovery=%t; local tool token file %s", auto, filepath.Join(deviceDir, "tool-token"))
	mux := http.NewServeMux()
	mux.Handle("/internal/increment", handler)
	mux.Handle("/api/tools/", projectHandler(workToken, resolve, device))
	srv := http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	run, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	// Limit concurrent manager runs across projects, including after resume.
	lifecycle.Ready(ctx)
	workers.Go(func() { queue.run(run) })
	if auto {
		workers.Go(func() { device.watchDevice(run, resolve) })
	}
	for _, dir := range dirs {
		c := resolve(dir)
		workers.Go(func() { c.watch(run) })
	}
	select {
	case <-ctx.Done():
	case err = <-done:
	}
	cancel()
	srv.Close()
	workers.Wait()
	return err
}

func (c *client) watch(ctx context.Context) {
	var delay time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		case <-c.wake:
		}
		if info, err := os.Stat(c.cfg.ProactiveDirectory); err != nil || !info.IsDir() {
			c.queue.health(ctx, c.hash, service.ErrUnavailable)
			log.Printf("memory client: unavailable directory %s", c.hash[:12])
			delay = time.Minute
			continue
		}
		err := c.scan(ctx, time.Now())
		c.queue.health(ctx, c.hash, err)
		if err != nil {
			log.Printf("memory client scan incomplete: project=%s error=%s", c.hash[:12], service.ErrorKind(err))
			delay = min(5*time.Minute, max(15*time.Second, delay*2))
		} else {
			delay = 5 * time.Minute
		}
	}
}

func localToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		token := rand.Text()
		return token, privateFile(path, []byte(token))
	}
	if err != nil {
		return "", err
	}
	if len(b) < 24 {
		return "", service.ErrInvalid
	}
	return string(b), privatefile.Protect(path)
}

func (c *client) scan(ctx context.Context, at time.Time) error {
	// Activate even when the project has no sessions yet.
	var since int64
	if err := c.call(ctx, request{Action: "activate", At: at.UnixMilli()}, &since); err != nil {
		return err
	}
	var failures []error
	err := c.source.WalkSessions(ctx, c.cfg.ProactiveDirectory, func(page []opencode.Session) error {
		failures = append(failures, c.scanPage(ctx, at, since, page))
		return nil
	})
	return errors.Join(err, errors.Join(failures...))
}

func (c *client) scanPage(ctx context.Context, at time.Time, since int64, page []opencode.Session) error {

	var failures []error
	var ids []string
	for _, s := range page {
		if s.Eligible(c.cfg.ProactiveDirectory) && (s.Time.Updated >= since || c.blocked(s.ID)) {
			ids = append(ids, s.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var states map[string]service.Progress
	if err := c.call(ctx, request{Action: "progress", Sessions: ids, At: at.UnixMilli()}, &states); err != nil {
		return err
	}
	for _, s := range page {
		p, ok := states[s.ID]
		if !ok || !s.Eligible(c.cfg.ProactiveDirectory) {
			continue
		}
		if c.blocked(s.ID) {
			if err := c.syncOff(ctx, s.ID, p.Policy); err != nil {
				failures = append(failures, err)
			}
			continue
		}
		if !p.Enabled {
			continue
		}
		if (p.Status == "waiting_for_source" || p.Status == "failed") && s.Time.Updated <= p.Checked && c.hint(s.ID) == "" {
			continue
		}
		if c.active[s.ID] == 0 {
			c.active[s.ID] = max(since, s.Time.Busy)
			if s.Time.Busy == 0 {
				c.active[s.ID] = s.Time.Updated
			}
		}
		ms := at.UnixMilli()
		due := p.Pending != "" || (s.Time.Busy <= s.Time.Idle && ms-max(s.Time.Updated, s.Time.Idle) >= 1800000) || ms-c.active[s.ID] >= 7200000
		if !due && c.hint(s.ID) == "" {
			continue
		}
		c.queue.add(candidate{c, s.ID, p, s.Time.Updated, due}, c.correction(s.ID) != "")
		delete(c.active, s.ID)
	}
	return errors.Join(failures...)
}

// The first discovery request fixes the cutoff even on a brand new device.
// One paginated listing covers all projects; no filesystem traversal.
func (c *client) discover(ctx context.Context, at time.Time, resolve func(string) *client) error {
	var since int64
	if err := c.call(ctx, request{Action: "discover", At: at.UnixMilli()}, &since); err != nil {
		return err
	}
	var failures []error
	err := c.source.WalkSessions(ctx, "", func(page []opencode.Session) error {
		groups := map[string][]opencode.Session{}
		for _, s := range page {
			dir := s.Location.Directory
			if (s.Time.Updated >= since || c.controlDir != "" && c.blocked(s.ID)) && filepath.IsAbs(dir) && s.Eligible(dir) {
				groups[dir] = append(groups[dir], s)
			}
		}
		for dir, sessions := range groups {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			project := resolve(dir)
			if project == nil {
				continue
			}
			if err := project.scanPage(ctx, at, since, sessions); err != nil {
				failures = append(failures, err)
			}
		}
		return nil
	})
	return errors.Join(err, errors.Join(failures...))
}
func (c *client) watchDevice(ctx context.Context, resolve func(string) *client) {
	var delay time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		case <-c.wake:
		}
		err := c.discover(ctx, time.Now(), resolve)
		lifecycle.Health(ctx, err)
		if err != nil {
			log.Printf("memory device discovery incomplete: %s", service.ErrorKind(err))
			delay = min(5*time.Minute, max(15*time.Second, delay*2))
		} else {
			delay = 5 * time.Minute
		}
	}
}

func (c *client) collect(ctx context.Context, id string, p service.Progress) (*service.LocalBatch, error) {
	if c.blocked(id) {
		return nil, service.ErrForbidden
	}
	turns, err := c.source.Turns(ctx, c.cfg.ProactiveDirectory, id, p.After, p.Boundary, p.Since)
	if err != nil {
		return nil, err
	}
	return service.Collect(turns, p)
}

func (c *client) process(ctx context.Context, id string, p service.Progress, updated int64, due bool) error {
	batch, err := c.collect(ctx, id, p)
	if err != nil || batch.Manifest.Boundary == "" {
		return err
	}
	var t model.Task
	if c.blocked(id) {
		return service.ErrForbidden
	}
	manifest := batch.Manifest
	if !due && !slices.Contains(manifest.Messages, c.hint(id)) {
		return nil
	}
	manifest.Updated = updated
	manifest.Correction = slices.Contains(manifest.Messages, c.correction(id))
	if err = c.call(ctx, request{Action: "register", Session: id, Manifest: &manifest}, &t); err != nil || t.ID == "" {
		return err
	}
	c.clearHint(id, batch.Manifest.Messages)
	p.Boundary = batch.Manifest.Boundary
	run, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	q := request{Session: id, Task: t.ID, Owner: t.LeaseOwner}
	var epoch, sessionID string
	q.Action = "manager"
	if err = c.call(run, q, &epoch); err == nil {
		sessionID, err = c.manager(run, epoch)
	}
	q.Action = "heartbeat"
	q.Epoch = &epoch
	var mu sync.Mutex
	finished := false
	attempt, release := c.bind(func(toolCtx context.Context, name string, input any) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if finished || run.Err() != nil || c.blocked(id) {
			return nil, service.ErrForbidden
		}
		return c.tool(toolCtx, q, t, p, batch, input, &finished)
	})
	defer release()
	go func() {
		tick := time.NewTicker(4 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-tick.C:
				hb := q
				hb.Action = "heartbeat"
				if c.call(run, hb, nil) != nil {
					cancel()
					return
				}
			}
		}
	}()
	if err == nil {
		err = c.call(run, q, nil)
	}
	if err == nil && c.blocked(id) {
		err = service.ErrForbidden
	}
	if err == nil {
		err = c.source.Prompt(run, sessionID, opencode.IncrementPrompt(t, attempt)+"\n新增来源必须用本次任务的 source_session_id，excerpt 填已读消息或工具结果中逐字摘录的短句，不填 snapshot_content。")
	}
	if err == nil {
		err = c.source.Wait(run, sessionID)
		usageErr := c.source.RecordManagerUsage(run, sessionID, t, func(_ string, u map[string]service.Usage) error {
			usage := q
			usage.Attempt = t.Attempts
			usage.Action = "usage"
			usage.Usage = u
			return c.call(run, usage, nil)
		})
		if usageErr != nil {
			log.Print("memory client: manager usage unavailable")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if finished {
		return nil
	}
	finished = true
	q.Action = "retry"
	return errors.Join(service.ErrUnavailable, err, c.call(ctx, q, nil))
}

func (c *client) tool(ctx context.Context, q request, t model.Task, p service.Progress, batch *service.LocalBatch, input any, finished *bool) (any, error) {
	var out any
	switch in := input.(type) {
	case service.TagQuery:
		q.Action = "tags"
		q.Tags = &in
		err := c.call(ctx, q, &out)
		return out, err
	case api.SearchInput:
		q.Action = "search"
		q.Search = &in
		err := c.call(ctx, q, &out)
		return out, err
	case api.DocsReadInput:
		if in.IncludeDeleted != nil && *in.IncludeDeleted {
			return nil, service.ErrForbidden
		}
		q.Action = "read"
		q.Read = &api.ReadInput{DocumentID: in.DocumentID, Section: in.Section, Version: in.Version, IncludeSources: in.IncludeSources, IncludeRelated: in.IncludeRelated}
		err := c.call(ctx, q, &out)
		return out, err
	}
	raw, err := json.Marshal(input)
	var target api.TaskIDInput
	if err != nil || json.Unmarshal(raw, &target) != nil || target.TaskID != t.ID {
		return nil, service.ErrForbidden
	}
	q.Action = "heartbeat"
	if c.blocked(q.Session) {
		return nil, service.ErrForbidden
	}
	if err = c.call(ctx, q, nil); err != nil {
		return nil, err
	}
	var plan *model.WritePlan
	switch in := input.(type) {
	case api.TaskIDInput:
		t.LeaseOwner = ""
		t.RequestKey = ""
		return t, nil
	case api.SourceReadInput:
		return batch.Read(in.Cursor, in.Limit, in.ToolID, in.Offset)
	case api.PlanSubmitInput:
		plan = &model.WritePlan{Summary: in.Summary, Operations: in.Operations, Uncertainties: in.Uncertainties}
	case api.CompleteTaskInput:
	case api.WaitSourceInput:
		q.Action = "wait"
	case api.FailTaskInput:
		q.Action = "retry"
	default:
		return nil, service.ErrForbidden
	}
	if q.Action == "heartbeat" {
		fresh, err := c.collect(ctx, q.Session, p)
		if err != nil {
			return nil, err
		}
		receipt, err := batch.Result(fresh, t.SourceSessionID, plan)
		if err != nil {
			return nil, err
		}
		q.Action = "finish"
		q.Receipt = &receipt
	}
	if c.blocked(q.Session) {
		return nil, service.ErrForbidden
	}
	if err = c.call(ctx, q, nil); err != nil {
		return nil, err
	}
	*finished = true
	if q.Action == "finish" {
		q.Action = "committed"
	}
	return map[string]string{"status": q.Action, "task_id": t.ID}, nil
}
