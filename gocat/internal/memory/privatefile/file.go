// Package privatefile protects per-user state before writing its contents.
package privatefile

import (
	"os"
	"path/filepath"
)

func Protect(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &os.PathError{Op: "protect", Path: path, Err: os.ErrInvalid}
	}
	if restricted(path, info) {
		return nil
	}
	return protect(path)
}

func Write(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = Protect(f.Name()); err == nil {
		_, err = f.Write(data)
	}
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

func IsPrivate(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && restricted(path, info)
}
