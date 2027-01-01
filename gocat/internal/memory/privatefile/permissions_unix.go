//go:build !windows

package privatefile

import "os"

func protect(path string) error                  { return os.Chmod(path, 0600) }
func restricted(_ string, info os.FileInfo) bool { return info.Mode().Perm() == 0600 }
