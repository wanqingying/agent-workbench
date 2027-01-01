package runlock

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestExclusiveDataDirectoryLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	l1, err := Acquire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(dir); !errors.Is(err, ErrAlreadyLocked) {
		t.Fatalf("second lock should fail: %v", err)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	l2, err := Acquire(dir)
	if err != nil {
		t.Fatalf("lock should be reacquirable after release: %v", err)
	}
	if err := l2.Release(); err != nil {
		t.Fatal(err)
	}
}
