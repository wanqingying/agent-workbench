package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"errors"
	"strings"
	"time"

	"gocat/internal/memory/ids"
	"gocat/internal/memory/model"
)

const adminOwner = "memory-admin"

type adminGrant struct {
	token  string
	until  time.Time
	policy int
}

// SetAdmin is reachable only via the dedicated loopback command credential.
func (s *Service) SetAdmin(session string, enable bool) (string, time.Time, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if strings.TrimSpace(session) == "" {
		return "", time.Time{}, ErrInvalid
	}
	now := time.Now()
	for id, g := range s.adminGrants {
		if id == session || !now.Before(g.until) {
			delete(s.adminGrants, id)
		}
	}
	if !enable {
		return "", time.Time{}, nil
	}
	p, err := s.Policy(session)
	if err != nil || !p.Enabled {
		return "", time.Time{}, ErrForbidden
	}
	if s.adminGrants == nil {
		s.adminGrants = make(map[string]adminGrant)
	}
	g := adminGrant{rand.Text(), now.Add(30 * time.Minute), p.Version}
	s.adminGrants[session] = g
	return g.token, g.until, nil
}

type AdminInput struct {
	Action   string          `json:"action"`
	Content  string          `json:"content"`
	Plan     model.WritePlan `json:"plan"`
	Original string          `json:"original_task_id"`
	Document string          `json:"document_id"`
}

func (s *Service) Admin(ctx context.Context, session, message, token string, in AdminInput) (any, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	g, ok := s.adminGrants[session]
	if !ok || !time.Now().Before(g.until) || subtle.ConstantTimeCompare([]byte(token), []byte(g.token)) != 1 {
		return nil, ErrForbidden
	}
	p, err := s.Policy(session)
	if err != nil || !p.Enabled || p.Version != g.policy {
		delete(s.adminGrants, session)
		return nil, ErrForbidden
	}
	if in.Action == "status" {
		return map[string]any{"until": g.until}, nil
	}
	if in.Action == "read" {
		return s.ReadDocumentInternal(ctx, model.ReadRequest{DocumentID: in.Document, IncludeSources: true}, true)
	}
	if message == "" || strings.TrimSpace(in.Content) == "" || len(in.Content) > 256*1024 || ContainsLikelySecret(in.Content) {
		return nil, ErrInvalid
	}
	t := model.Task{ID: ids.New("tsk"), Kind: "submit", Status: "running", CallerID: OwnerID,
		SourceClient: adminOwner, LeaseOwner: adminOwner, SourceSessionID: session, SourceMessageID: message,
		Content: in.Content, RequestedVisibility: "private"}
	// A message may carry multiple edits. Resolve a replay before constructing
	// undo operations or checking versions already advanced by the first call.
	t.RequestKey = adminOwner + ":" + sha256Hex([]byte(mustJSON([]any{session, message, in})))
	var previous string
	err = s.store.DB.QueryRowContext(ctx, `SELECT id FROM memory_tasks WHERE request_key=?`, t.RequestKey).Scan(&previous)
	if err == nil {
		return s.TaskStatus(ctx, previous)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var plan model.WritePlan
	switch in.Action {
	case "undo":
		if err := s.undoPlan(ctx, t, in.Original, in.Document, &plan); err != nil {
			return nil, err
		}
	case "apply":
		plan = in.Plan
		for _, op := range plan.Operations {
			switch op.Action {
			case "create", "update", "archive", "restore", "soft_delete":
			default:
				return nil, ErrInvalid
			}
			if op.Visibility != nil || len(op.AttachmentIDs) > 0 {
				return nil, ErrForbidden
			}
		}
	default:
		return nil, ErrInvalid
	}
	if ContainsLikelySecret(mustJSON(plan)) {
		return nil, ErrInvalid
	}
	if err := s.commitLocked(ctx, t, plan, &g); err != nil {
		return nil, err
	}
	return s.TaskStatus(ctx, t.ID)
}
