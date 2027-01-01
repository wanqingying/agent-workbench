package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Use the same per-directory identity even when the path exceeds AF_UNIX limits.
func pipeAddress(path string) (string, string, error) {
	p, err := filepath.Abs(path)
	if err != nil {
		return "", "", err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", "", err
	}
	sid := user.User.Sid.String()
	return fmt.Sprintf(`\\.\pipe\gocat-memory-%s-%x`, sid, sha256.Sum256([]byte(strings.ToLower(p)))), sid, nil
}

func listenInternal(path string) (net.Listener, error) {
	name, sid, err := pipeAddress(path)
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(name, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")"})
}

func dialInternal(ctx context.Context, path string) (net.Conn, error) {
	name, _, err := pipeAddress(path)
	if err != nil {
		return nil, err
	}
	return winio.DialPipeContext(ctx, name)
}
