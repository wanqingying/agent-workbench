package runlock

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
)

var ErrAlreadyLocked = errors.New("service already running")

type Lock struct{ f *os.File }

func Acquire(dataDir string) (*Lock, error) {
	path := filepath.Join(dataDir, "run", "service.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	err = windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, ErrAlreadyLocked
		}
		return nil, err
	}
	return &Lock{f: f}, nil
}
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	f := l.f
	l.f = nil
	err := windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
	return errors.Join(err, f.Close())
}
