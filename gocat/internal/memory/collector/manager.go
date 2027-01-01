package collector

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gocat/internal/memory/opencode"
	"gocat/internal/memory/service"
)

// One serial executor owns this file. Persist the identity, never the model
// transcript, a device credential or the short-lived attempt handle.
type managerRef struct{ ID, Epoch, Workspace, Server, Model string }

func (c *client) manager(ctx context.Context, epoch string) (string, error) {
	// A pending offline close must also invalidate a cached manager before the
	// center sees it. The scope fingerprint contains no transcript or token.
	local, err := os.ReadFile(filepath.Join(c.controlDir, "privacy-generation"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	epoch = fmt.Sprintf("%x", sha256.Sum256([]byte(epoch+"\x00"+string(local)+"\x00"+c.access)))
	path := filepath.Join(c.controlDir, "manager.json")
	want := managerRef{Epoch: epoch, Workspace: c.workspace, Server: c.cfg.OpenCodeURL, Model: c.cfg.OpenCodeAgentModel}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	var prev managerRef
	if json.Unmarshal(data, &prev) == nil && prev.ID != "" {
		id := prev.ID
		prev.ID = ""
		if prev == want {
			sess, e := c.source.GetSession(ctx, id)
			if e != nil && !errors.Is(e, service.ErrNotFound) {
				return "", e
			}
			if e == nil && sess.ID == id && sess.Location.Directory == c.workspace && sess.Agent == opencode.ManagerAgentID && sess.Time.Archived == 0 && sess.ParentID == "" && sess.Fork == nil {
				if sess.Time.Busy > sess.Time.Idle {
					if e = c.source.Wait(ctx, id); e != nil {
						return "", e
					}
				}
				return id, nil
			}
		}
	}
	sess, err := c.source.CreateSession(ctx, "个人知识主动整理", opencode.ManagerAgentID, c.workspace)
	if err != nil {
		return "", err
	}
	if sess.ID == "" || sess.Location.Directory != c.workspace || sess.Agent != opencode.ManagerAgentID {
		return "", service.ErrForbidden
	}
	want.ID = sess.ID
	data, err = json.Marshal(want)
	if err != nil {
		return "", err
	}
	return sess.ID, privateFile(path, data)
}
