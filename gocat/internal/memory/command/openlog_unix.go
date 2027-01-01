//go:build !windows

package command

import "os"

func openLog(path string) (*os.File, error) { return os.Open(path) }
