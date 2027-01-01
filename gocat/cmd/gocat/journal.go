package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"gocat/internal/memory/logging"
	"gocat/internal/memory/runlock"
)

type event struct {
	Time      time.Time  `json:"time"`
	PID       int        `json:"pid"`
	Module    string     `json:"module"`
	State     string     `json:"state"`
	ErrorKind string     `json:"error_kind,omitempty"`
	LastScan  *time.Time `json:"last_successful_scan,omitempty"`
}

type journal struct {
	mu     sync.Mutex
	lock   *runlock.Lock
	dir    string
	events []event
}

func stateRoot() (string, error) {
	if dir := os.Getenv("GOCAT_STATE_DIR"); dir != "" {
		return dir, nil
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		var err error
		base, err = os.UserConfigDir()
		if err != nil {
			return "", err
		}
	}
	return filepath.Join(base, "gocat", "runs"), nil
}

// One private directory per invocation: an independent test server or a
// failed duplicate start must never overwrite a live server's status.
func startJournal() (*journal, error) {
	root, err := stateRoot()
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	prune(root)
	dir, err := os.MkdirTemp(root, time.Now().UTC().Format("run-20060102T150405.000000000-"))
	if err != nil {
		return nil, err
	}
	lock, err := runlock.Acquire(dir)
	if err != nil {
		return nil, err
	}
	return &journal{dir: dir, lock: lock}, nil
}

var runName = regexp.MustCompile(`^run-\d{8}T\d{6}\.\d{9}-\d+$`)

func runs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		if !e.IsDir() || !runName.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if info, err := os.Lstat(filepath.Join(dir, "run")); err != nil || !info.IsDir() {
			continue
		}
		path := filepath.Join(dir, "events.json")
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func prune(root string) {
	paths, _ := runs(root)
	for i := 0; i < len(paths)-29; i++ {
		dir := filepath.Dir(paths[i])
		lock, err := runlock.Acquire(dir)
		if err != nil {
			continue
		}
		// Only remove our own known files, never unrelated directory contents.
		os.Remove(paths[i])
		lock.Release()
		os.Remove(filepath.Join(dir, "run", "service.lock"))
		os.Remove(filepath.Join(dir, "run"))
		os.Remove(dir)
	}
}

func (j *journal) record(name, state string, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	e := event{Time: time.Now().UTC(), PID: os.Getpid(), Module: name, State: state, ErrorKind: logging.ErrorKind(err)}
	switch {
	case errors.Is(err, runlock.ErrAlreadyLocked):
		e.ErrorKind = "already_running"
	case errors.Is(err, syscall.EADDRINUSE):
		e.ErrorKind = "address_in_use"
	}
	log.Printf("module=%s state=%s error_kind=%s", name, state, e.ErrorKind)
	if j.lock == nil {
		return
	}
	j.events = append(j.events, e)
	j.publish()
}

func (j *journal) health(name string, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.events) - 1; i >= 0; i-- {
		e := &j.events[i]
		if e.Module != name {
			continue
		}
		if e.State != "running" && e.State != "degraded" {
			return
		}
		if err != nil {
			e.State = "degraded"
			e.ErrorKind = logging.ErrorKind(err)
		} else {
			now := time.Now().UTC()
			e.State = "running"
			e.ErrorKind = ""
			e.LastScan = &now
		}
		j.publish()
		return
	}
}

func (j *journal) publish() {
	b, _ := json.Marshal(j.events)
	tmp := filepath.Join(j.dir, "events.tmp")
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		log.Printf("write module status: %v", err)
		return
	}
	if err := os.Rename(tmp, filepath.Join(j.dir, "events.json")); err != nil {
		log.Printf("publish module status: %v", err)
	}
}

func report(args []string, out io.Writer) error {
	if len(args) > 2 || len(args) == 2 && modules[args[1]] == nil {
		return errors.New("expected status or logs with an optional module name")
	}
	root, err := stateRoot()
	if err != nil {
		return err
	}
	result := []event{}
	paths, err := runs(root)
	if err != nil {
		return err
	}
	for _, file := range paths {
		b, err := os.ReadFile(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		var entries []event
		if err = json.Unmarshal(b, &entries); err != nil {
			return err
		}
		if args[0] == "status" {
			lock, err := runlock.Acquire(filepath.Dir(file))
			if err == nil {
				lock.Release()
				continue
			}
			if !errors.Is(err, runlock.ErrAlreadyLocked) {
				return err
			}
		}
		for i, e := range entries {
			if len(args) == 2 && e.Module != args[1] {
				continue
			}
			if args[0] == "status" && superseded(entries[i+1:], e.Module) {
				continue
			}
			result = append(result, e)
		}
	}
	return json.NewEncoder(out).Encode(result)
}

func superseded(entries []event, module string) bool {
	for _, e := range entries {
		if e.Module == module {
			return true
		}
	}
	return false
}
