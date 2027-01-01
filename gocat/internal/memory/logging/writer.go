package logging

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"gocat/internal/memory/privatefile"
)

const (
	filePrefix  = "service-"
	fileSuffix  = ".log"
	currentLink = "current.log"
	dateLayout  = "2006-01-02"
)

type dailyWriter struct {
	mu            sync.Mutex
	dir           string
	retentionDays int
	now           func() time.Time
	date          string
	path          string
	file          *os.File
	closed        bool
	lastWarn      time.Time
}

func newDailyWriter(dir string, retentionDays int, now func() time.Time) (*dailyWriter, error) {
	if retentionDays < 1 {
		retentionDays = 14
	}
	if now == nil {
		now = time.Now
	}
	w := &dailyWriter{dir: dir, retentionDays: retentionDays, now: now}
	if err := w.rotateLocked(w.now()); err != nil {
		w.warnLocked(err)
	}
	return w, nil
}

func (w *dailyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, os.ErrClosed
	}
	now := w.now()
	if w.file == nil || now.UTC().Format(dateLayout) != w.date {
		if err := w.rotateLocked(now); err != nil {
			w.warnLocked(err)
			return 0, err
		}
	}
	n, err := w.file.Write(p)
	if err != nil {
		w.warnLocked(err)
		_ = w.file.Close()
		w.file = nil
		return n, err
	}
	return n, nil
}

func (w *dailyWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func (w *dailyWriter) currentPath() string {
	return filepath.Join(w.dir, currentLink)
}

func (w *dailyWriter) rotateLocked(now time.Time) error {
	if w.file != nil {
		_ = w.file.Sync()
		_ = w.file.Close()
		w.file = nil
	}
	day := now.UTC().Format(dateLayout)
	if err := os.MkdirAll(w.dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(w.dir, filePrefix+day+fileSuffix)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	if err := privatefile.Protect(path); err != nil {
		f.Close()
		return fmt.Errorf("protect log file: %w", err)
	}
	w.file = f
	w.date = day
	w.path = path
	if err := atomicSymlink(filePrefix+day+fileSuffix, filepath.Join(w.dir, currentLink)); err != nil {
		w.warnLocked(err)
	}
	w.pruneLocked(now)
	return nil
}

func (w *dailyWriter) pruneLocked(now time.Time) {
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		w.warnLocked(err)
		return
	}
	cutoff := now.UTC().AddDate(0, 0, -(w.retentionDays - 1)).Format(dateLayout)
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, filePrefix) || !strings.HasSuffix(name, fileSuffix) {
			continue
		}
		day := strings.TrimSuffix(strings.TrimPrefix(name, filePrefix), fileSuffix)
		if _, err := time.Parse(dateLayout, day); err != nil {
			continue
		}
		if day < cutoff {
			if err := os.Remove(filepath.Join(w.dir, name)); err != nil && !os.IsNotExist(err) {
				w.warnLocked(err)
			}
		}
	}
}

func (w *dailyWriter) warnLocked(err error) {
	now := time.Now()
	if now.Sub(w.lastWarn) < time.Minute {
		return
	}
	w.lastWarn = now
	_, _ = fmt.Fprintf(os.Stderr, `{"ts":%q,"level":"warn","service":%q,"component":"logging","event":"log_file_error","msg":"log file operation failed","error_kind":%q}`+"\n", now.UTC().Format(time.RFC3339Nano), ServiceName, ErrorKind(err))
}

func atomicSymlink(target, link string) error {
	tmp := fmt.Sprintf("%s.tmp-%d", link, os.Getpid())
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		if runtime.GOOS != "windows" {
			return err
		}
		// Windows without Developer Mode may require elevation for symlinks.
		if err := os.Link(filepath.Join(filepath.Dir(link), target), tmp); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func ListLogFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, filePrefix) || !strings.HasSuffix(name, fileSuffix) {
			continue
		}
		day := strings.TrimSuffix(strings.TrimPrefix(name, filePrefix), fileSuffix)
		if _, err := time.Parse(dateLayout, day); err != nil {
			continue
		}
		files = append(files, filepath.Join(dir, name))
	}
	sort.Strings(files)
	return files, nil
}
