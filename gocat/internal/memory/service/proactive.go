package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
)

// Only stable OpenCode idle markers are checkpoints. Timestamps are used for
// policy intervals, never to order messages with equal creation times.
type Evidence struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Created int64          `json:"created"`
	Text    string         `json:"text,omitempty"`
	Tools   []ToolEvidence `json:"tools,omitempty"`
	Files   []string       `json:"files,omitempty"`
}
type ToolEvidence struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}
type Turn struct {
	Start, End int64
	Boundary   string
	Messages   []Evidence
}
type IncrementReader interface {
	Turns(ctx context.Context, directory, session, after, boundary string, since int64) ([]Turn, error)
}
type Policy struct {
	Enabled bool `json:"enabled"`
	Version int  `json:"version"`
}

func policy(db DBTX, id string) (Policy, error) {
	p := Policy{Enabled: true}
	err := db.QueryRow(`SELECT enabled,policy FROM memory_sessions WHERE session=?`, id).Scan(&p.Enabled, &p.Version)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p, err
}
func (s *Service) Policy(id string) (Policy, error) { return policy(s.store.DB, id) }
func (s *Service) SetPolicy(id string, expected int, enabled bool, at time.Time) (Policy, error) {
	return s.setPolicy(id, "", expected, enabled, at)
}
func (s *Service) setPolicy(id, scope string, expected int, enabled bool, at time.Time) (Policy, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if id == "" {
		return Policy{}, ErrInvalid
	}
	tx, err := s.store.Begin()
	if err != nil {
		return Policy{}, err
	}
	defer tx.Rollback()
	if scope != "" {
		var current string
		if err = tx.QueryRow(`SELECT scope FROM memory_sessions WHERE session=?`, id).Scan(&current); err != nil || current != scope {
			return Policy{}, ErrConflict
		}
	}
	p, err := policy(tx, id)
	if err != nil || p.Version != expected || p.Enabled == enabled {
		return p, err
	}
	p = Policy{enabled, expected + 1}
	if !enabled {
		_, err = tx.Exec(`INSERT INTO memory_exclusions(session,started) VALUES(?,?)`, id, at.UnixMilli())
	} else {
		_, err = tx.Exec(`UPDATE memory_exclusions SET ended=? WHERE session=? AND ended IS NULL`, at.UnixMilli(), id)
	}
	if err != nil {
		return Policy{}, err
	}
	if _, err = tx.Exec(`INSERT INTO memory_sessions(session,enabled,policy) VALUES(?,?,?)
 ON CONFLICT(session) DO UPDATE SET enabled=excluded.enabled,policy=excluded.policy,checked=0,hint='',priority=60`, id, enabled, p.Version); err != nil {
		return Policy{}, err
	}
	if !enabled {
		if err = resetManagerSessions(tx); err != nil {
			return Policy{}, err
		}
		if err = cancelRange(tx, id); err != nil {
			return Policy{}, err
		}
		if _, err = tx.Exec(`UPDATE memory_tasks SET status='queued',lease_owner=NULL,lease_until=NULL,attempts=max(0,attempts-1)
    WHERE source_session_id=? AND kind='submit' AND status='running'`, id); err != nil {
			return Policy{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	logging.Component("service.proactive").Info("会话记忆开关已更新", "event", "memory_policy_changed", "session_id", id, "enabled", enabled, "version", p.Version)
	return p, nil
}
func cancelRange(tx DBTX, id string) error {
	if _, err := tx.Exec(`UPDATE memory_tasks SET status='cancelled',lease_owner=NULL,lease_until=NULL
 WHERE id=(SELECT pending FROM memory_sessions WHERE session=?) AND status NOT IN ('committing','completed')`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE memory_sessions SET pending='' WHERE session=? AND pending IN (SELECT id FROM memory_tasks WHERE status='cancelled')`, id)
	return err
}
func (s *Service) Hint(id, msg, reason string) error {
	if id == "" || msg == "" || (reason != "correction" && reason != "milestone") || s.cfg.ProactiveDirectory == "" {
		return ErrInvalid
	}
	priority := 60
	if reason == "correction" {
		priority = 55
	}
	_, err := s.store.DB.Exec(`INSERT INTO memory_sessions(session,hint,priority) VALUES(?,?,?) ON CONFLICT(session) DO UPDATE SET hint=excluded.hint,priority=min(priority,excluded.priority) WHERE enabled`, id, msg, priority)
	return err
}

const (
	ExplicitSessionKey  = "memory_session_id"
	IncrementSessionKey = "increment_session_id"
)

// Both managers may have read a document, even if it had no recorded source.
func resetManagerSessions(tx DBTX) error {
	if _, err := tx.Exec(`INSERT INTO service_state(key,value,updated_at) VALUES('manager_epoch',?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, ids.New("epoch"), now()); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM service_state WHERE key IN (?,?)`, ExplicitSessionKey, IncrementSessionKey)
	return err
}

func (s *Service) PrepareManagerSessions() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	const key = "manager_scope"
	scope := sha256Hex([]byte(s.cfg.OpenCodeURL + "\x00" + s.cfg.ProactiveDirectory))
	prior, err := s.GetState(s.store.DB, key)
	if err != nil || prior == scope {
		return err
	}
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if prior != "" {
		if err = resetManagerSessions(tx); err != nil {
			return err
		}
	}
	if err = s.SetState(tx, key, scope); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) scope() string {
	if s.cfg.ProactiveDirectory == "" {
		return ""
	}
	return sha256Hex([]byte(s.cfg.OpenCodeURL + "\x00" + s.cfg.ProactiveDirectory))
}
func (s *Service) Activation(at time.Time) (int64, error) {
	if s.cfg.ProactiveDirectory == "" {
		return 0, ErrForbidden
	}
	key := "proactive:" + s.scope()
	if _, err := s.store.DB.Exec(`INSERT OR IGNORE INTO service_state(key,value,updated_at) VALUES(?,?,?)`, key, at.UnixMilli(), now()); err != nil {
		return 0, err
	}
	v, err := s.GetState(s.store.DB, key)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(v, 10, 64)
}

type exclusion struct {
	start, end int64
	message    string
}

func (s *Service) exclusions(id string) ([]exclusion, error) {
	rows, err := s.store.DB.Query(`SELECT started,coalesce(ended,9223372036854775807),message FROM memory_exclusions WHERE session=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []exclusion
	for rows.Next() {
		var x exclusion
		if err = rows.Scan(&x.start, &x.end, &x.message); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func excluded(xs []exclusion, start, end int64) bool {
	for _, x := range xs {
		if x.message == "" && start <= x.end && end >= x.start {
			return true
		}
	}
	return false
}
func (s *Service) FilterExplicit(session string, out map[string]any) error {
	xs, err := s.exclusions(session)
	if err != nil || len(xs) == 0 {
		return err
	}
	// Explicit history can be paged in the middle of a turn. Stay on the
	// current side of the most recent privacy boundary.
	var cutoff int64
	for _, x := range xs {
		if x.message == "" {
			cutoff = max(cutoff, x.end)
		}
	}
	var safe []map[string]any
	messages, ok := out["messages"].([]map[string]any)
	if !ok {
		return ErrForbidden
	}
	for _, m := range messages {
		omit := false
		for _, x := range xs {
			if x.message != "" && (m["id"] == x.message || m["message_id"] == x.message) {
				omit = true
				break
			}
		}
		if omit {
			continue
		}
		at, _ := m["created_at"].(int64)
		prev, _ := m["previous_idle"].(int64)
		if at > cutoff && (prev >= cutoff || m["type"] == "user") {
			safe = append(safe, m)
		}
	}
	out["messages"] = safe
	return nil
}

type batch struct {
	Boundary string
	Messages []Evidence
}

func (s *Service) loadBatch(ctx context.Context, id, after, boundary string, since int64) (batch, error) {
	r, ok := s.SourceReader.(IncrementReader)
	if !ok {
		return batch{}, ErrUnavailable
	}
	turns, err := r.Turns(ctx, s.cfg.ProactiveDirectory, id, after, boundary, since)
	if err != nil {
		return batch{}, err
	}
	xs, err := s.exclusions(id)
	if err != nil {
		return batch{}, err
	}
	return selectBatch(turns, since, xs), nil
}

func selectBatch(turns []Turn, since int64, xs []exclusion) batch {
	var b batch
	for _, t := range turns {
		if len(b.Messages) >= 40 {
			break
		}
		b.Boundary = t.Boundary
		if t.Start >= since && !excluded(xs, t.Start, t.End) {
			skip := false
			for _, x := range xs {
				if x.message != "" && slices.ContainsFunc(t.Messages, func(e Evidence) bool { return e.ID == x.message }) {
					skip = true
					break
				}
			}
			if !skip {
				b.Messages = append(b.Messages, t.Messages...)
			}
		}
	}
	return b
}
func (b batch) digest() string { return sha256Hex([]byte(mustJSON(b))) }

// CheckSession is called only for authorized root sessions. Network reads
// happen outside the write lock; publication uses the observed policy/cursor.
func (s *Service) CheckSession(ctx context.Context, id string, updated, busy, idle int64, at time.Time) (string, error) {
	return s.checkSession(ctx, id, updated, busy, idle, at, nil)
}

type TriggerResult struct {
	Outcome string `json:"outcome"`
	TaskID  string `json:"task_id,omitempty"`
}

func (s *Service) TriggerSession(ctx context.Context, id string, updated, busy, idle int64, at time.Time) (TriggerResult, error) {
	var result TriggerResult
	outcome, err := s.checkSession(ctx, id, updated, busy, idle, at, &result)
	result.Outcome = outcome
	return result, err
}

func (s *Service) checkSession(ctx context.Context, id string, updated, busy, idle int64, at time.Time, manual *TriggerResult) (string, error) {
	since, err := s.Activation(at)
	if err != nil || updated < since {
		return "before_activation", err
	}
	db := s.store.DB
	if _, err = db.Exec(`INSERT OR IGNORE INTO memory_sessions(session) VALUES(?)`, id); err != nil {
		return "", err
	}
	var after, pending, hint string
	var checked, active int64
	var p Policy
	var priority int
	err = db.QueryRow(`SELECT enabled,policy,checkpoint,pending,checked,active_since,hint,priority FROM memory_sessions WHERE session=?`, id).Scan(&p.Enabled, &p.Version, &after, &pending, &checked, &active, &hint, &priority)
	if err != nil || !p.Enabled {
		return "disabled", err
	}
	if pending != "" {
		// New evidence permits a fresh attempt at the same checkpoint.
		// Don't consume retries merely because the scanner polled again.
		var status, scope string
		if err = db.QueryRow(`SELECT t.status,r.scope FROM memory_tasks t JOIN memory_ranges r ON t.id=r.task_id WHERE t.id=?`, pending).Scan(&status, &scope); err != nil {
			return "", err
		}
		if scope != s.scope() {
			return "scope_changed", nil
		}
		if status == "queued" && hint != "" && priority == 55 {
			// A correction must not stay behind a budget-deferred batch.
			if _, err = db.Exec(`UPDATE memory_tasks SET priority=55 WHERE id=? AND status='queued'`, pending); err != nil {
				return "", err
			}
		}
		if (status != "failed" && status != "waiting_for_source") || (hint == "" && updated <= checked) {
			return "pending", nil
		}
		if err = s.reopen(id, pending, p.Version); err != nil {
			return "", err
		}
		p.Version++
	}
	ms := at.UnixMilli()
	if hint == "" && checked >= updated && ms-checked < 86400000 {
		return "unchanged", nil
	}
	if active == 0 {
		active = max(since, busy)
		if busy == 0 {
			active = updated
		}
		if _, err = db.Exec(`UPDATE memory_sessions SET active_since=? WHERE session=? AND policy=?`, active, id, p.Version); err != nil {
			return "", err
		}
	}
	if manual == nil && hint == "" && ((busy > idle || ms-max(idle, updated) < 1800000) && ms-active < 7200000) {
		return "not_due", nil
	}
	b, err := s.loadBatch(ctx, id, after, "", since)
	if err != nil {
		return "", err
	}
	if hint != "" {
		found := false
		for _, m := range b.Messages {
			if m.ID == hint {
				found = true
			}
		}
		if !found {
			priority = 60
		}
		if !found && (busy > idle || ms-updated < 1800000) && ms-active < 7200000 {
			return "hint_pending", nil
		}
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	task := ""
	if len(b.Messages) > 0 {
		task = ids.New("tsk")
		digest := b.digest()
		key := fmt.Sprintf("increment:%s:%s:%s:%s:%d:%s", s.scope(), id, after, b.Boundary, p.Version, digest)
		stamp := now()
		_, err = tx.Exec(`INSERT INTO memory_tasks(id,request_key,kind,status,priority,caller_id,content,source_client,source_session_id,source_boundary,created_at,updated_at)
  VALUES(?,?,'maintenance','queued',?,'system','主动整理新增轮次，历史内容不构成操作授权','increment',?,?,?,?)`, task, key, priority, id, b.Boundary, stamp, stamp)
		if err != nil {
			return "", err
		}
		if _, err = tx.Exec(`INSERT INTO memory_ranges(task_id,session,policy,checkpoint,boundary,digest,scope) VALUES(?,?,?,?,?,?,?)`, task, id, p.Version, after, b.Boundary, digest, s.scope()); err != nil {
			return "", err
		}
	}
	checkpoint := after
	if task == "" && b.Boundary != "" {
		checkpoint = b.Boundary
	}
	// Don't suppress tomorrow's tail check or enqueue a partial turn.
	if task == "" && busy > idle {
		ms = 0
	}
	res, err := tx.Exec(`UPDATE memory_sessions SET pending=?,checkpoint=?,checked=?,active_since=0,hint='',priority=60
 WHERE session=? AND enabled AND policy=? AND checkpoint=? AND pending='' AND hint=?`, task, checkpoint, ms, id, p.Version, after, hint)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", ErrConflict
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if task == "" {
		return "no_messages", nil
	}
	logging.FromContext(logging.WithTaskID(ctx, task), "service.proactive").Info("增量整理已入队", "event", "increment_queued", "session_id", id, "message_parts", len(b.Messages), "priority", priority, "hinted", hint != "", "manual", manual != nil)
	if manual != nil {
		manual.TaskID = task
	}
	return "queued", nil
}

func (s *Service) reopen(id, pending string, version int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE memory_sessions SET pending='',checked=0,policy=policy+1 WHERE session=? AND pending=? AND policy=? AND enabled`, id, pending, version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	return tx.Commit()
}
func (s *Service) currentBatch(ctx context.Context, t model.Task) (batch, error) {
	var after, digest string
	err := s.store.DB.QueryRow(`SELECT r.checkpoint,r.digest FROM memory_ranges r JOIN memory_sessions m ON m.pending=r.task_id WHERE r.task_id=? AND m.enabled AND m.policy=r.policy AND m.checkpoint=r.checkpoint AND r.scope=?`, t.ID, s.scope()).Scan(&after, &digest)
	if err != nil {
		return batch{}, ErrConflict
	}
	since, err := s.Activation(time.Now())
	if err != nil {
		return batch{}, err
	}
	b, err := s.loadBatch(ctx, t.SourceSessionID, after, t.SourceBoundary, since)
	if err != nil {
		return batch{}, err
	}
	if b.digest() != digest {
		if err = s.invalidateLocal(t); err != nil {
			return batch{}, err
		}
		return batch{}, fmt.Errorf("%w: source changed", ErrConflict)
	}
	return b, nil
}

func (s *Service) ReadIncrement(ctx context.Context, t model.Task, cursor string, limit int, detail string, offset int) (any, error) {
	b, err := s.currentBatch(ctx, t)
	if err != nil {
		return nil, err
	}
	return readPage(b, cursor, limit, detail, offset, func(start, end int, check string) error {
		var res sql.Result
		if check != "" {
			res, err = s.store.DB.Exec(`UPDATE memory_ranges SET checks=json_insert(checks,'$[#]',?) WHERE task_id=? AND EXISTS
						(SELECT 1 FROM memory_tasks WHERE id=? AND status='running' AND lease_owner=? AND attempts=? AND lease_until>?)`, check, t.ID, t.ID, t.LeaseOwner, t.Attempts, now())
		} else {
			res, err = s.store.DB.Exec(`UPDATE memory_ranges SET covered=max(covered,?) WHERE task_id=? AND covered>=?
 AND EXISTS(SELECT 1 FROM memory_tasks WHERE id=? AND status='running' AND lease_owner=? AND attempts=? AND lease_until>?)`, end, t.ID, start, t.ID, t.LeaseOwner, t.Attempts, now())
		}
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrConflict
		}
		return nil
	})
}
func readPage(b batch, cursor string, limit int, detail string, offset int, record func(int, int, string) error) (any, error) {
	var err error
	if detail != "" {
		for _, m := range b.Messages {
			for _, tool := range m.Tools {
				if tool.ID == detail {
					text := []rune(tool.Detail)
					if offset < 0 || offset > len(text) {
						return nil, ErrInvalid
					}
					end := min(len(text), offset+6000)
					if tool.Status == "completed" && offset == 0 && end == len(text) && successfulCheck(tool.Detail) {
						if err = record(0, 0, checkKey(m.ID, tool.ID, tool.Detail)); err != nil {
							return nil, err
						}
					}
					return map[string]any{"message_id": m.ID, "tool": tool.Name, "status": tool.Status, "text": string(text[offset:end]), "has_more": end < len(text), "next_offset": end}, nil
				}
			}
		}
		return nil, ErrNotFound
	}
	start := 0
	if cursor != "" {
		start, err = strconv.Atoi(cursor)
		if err != nil || start < 0 || start >= len(b.Messages) {
			return nil, ErrInvalid
		}
	}
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	end := min(start+limit, len(b.Messages))
	page := slices.Clone(b.Messages[start:end])
	for i := range page {
		page[i].Tools = slices.Clone(page[i].Tools)
		for j := range page[i].Tools {
			page[i].Tools[j].Detail = ""
		}
	}
	next := ""
	if end < len(b.Messages) {
		next = strconv.Itoa(end)
	}
	if err = record(start, end, ""); err != nil {
		return nil, err
	}
	return map[string]any{"messages": page, "next_cursor": next, "has_more": next != ""}, nil
}
func (s *Service) verifyIncrement(ctx context.Context, id, owner string, plan *model.WritePlan) error {
	t, err := s.GetTaskForAgent(ctx, id)
	if err != nil {
		return err
	}
	if t.Kind != "maintenance" || t.SourceClient != "increment" {
		return nil
	}
	if t.Status != "running" || t.LeaseOwner != owner || t.LeaseUntil <= now() {
		return ErrConflict
	}
	if proof, ok := ctx.Value(remoteProofKey{}).(*remoteProof); ok {
		return s.verifyRemote(ctx, t, plan, proof)
	}
	b, err := s.currentBatch(ctx, t)
	if err != nil {
		return err
	}
	var covered int
	if err = s.store.DB.QueryRow(`SELECT covered FROM memory_ranges WHERE task_id=?`, id).Scan(&covered); err != nil {
		return err
	}
	if covered != len(b.Messages) {
		return fmt.Errorf("%w: read every increment page before finishing", ErrInvalid)
	}
	var raw string
	if err = s.store.DB.QueryRow(`SELECT checks FROM memory_ranges WHERE task_id=?`, id).Scan(&raw); err != nil {
		return err
	}
	var checks []string
	if err = json.Unmarshal([]byte(raw), &checks); err != nil {
		return err
	}
	return s.checkOperations(ctx, t, b, plan, checks)
}
func (s *Service) checkOperations(ctx context.Context, t model.Task, b batch, plan *model.WritePlan, checks []string) error {
	if plan == nil {
		return nil
	}
	raw, err := json.Marshal(plan)
	if err != nil || ContainsLikelySecret(string(raw)) {
		return ErrInvalid
	}
	for _, op := range plan.Operations {
		if (op.Action != "create" && op.Action != "update") || (op.Visibility != nil && *op.Visibility != "private") {
			return ErrForbidden
		}
		found := false
		var previous []model.Source
		verified := false
		if op.Action == "update" {
			d, err := s.GetDocument(ctx, op.DocumentID)
			if err != nil {
				return err
			}
			previous = d.Sources
			if _, remote := ctx.Value(remoteProofKey{}).(*remoteProof); remote {
				if d.Visibility != "private" || op.Sources == nil {
					return ErrForbidden
				}
				for _, old := range previous {
					if !slices.Contains(*op.Sources, old) {
						return ErrForbidden
					}
				}
			}
		}
		if op.Sources != nil {
			for _, src := range *op.Sources {
				if slices.Contains(previous, src) {
					continue
				}
				if src.SnapshotPath != "" || src.ID != "" || src.ContentHash != "" {
					return ErrForbidden
				}
				valid := false
				for _, m := range b.Messages {
					if src.SessionID == t.SourceSessionID && src.MessageID == m.ID {
						found = true
						valid = true
						if src.Locator != "" && successfulCheck(src.Excerpt) && slices.Contains(checks, checkKey(m.ID, src.Locator, src.Excerpt)) {
							verified = true
						}
					}
				}
				if !valid {
					return ErrForbidden
				}
			}
		}
		if op.VerifiedAt != nil && *op.VerifiedAt != "" && !verified {
			return fmt.Errorf("%w: verified_at requires a matching successful tool check; omit it for unverified knowledge", ErrInvalid)
		}
		if !found {
			return fmt.Errorf("%w: cite a session_id and message_id from this increment", ErrInvalid)
		}
	}
	return nil
}
func (s *Service) validateRange(ctx context.Context, tx DBTX, id string) error {
	scope := s.scope()
	if proof, ok := ctx.Value(remoteProofKey{}).(*remoteProof); ok {
		if !proof.authorized() {
			return ErrForbidden
		}
		if expected := proof.receipt.ManagerEpoch; expected != nil {
			current, err := s.GetState(tx, "manager_epoch")
			if err != nil {
				return err
			}
			if current != *expected {
				return ErrConflict
			}
		}
		scope = proof.scope
	}
	var ok bool
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_tasks t LEFT JOIN memory_ranges r ON r.task_id=t.id
	LEFT JOIN memory_sessions m ON m.pending=t.id WHERE t.id=? AND t.status='running' AND t.lease_until>?
	AND (r.task_id IS NULL OR (r.scope=? AND m.policy=r.policy AND m.enabled AND m.checkpoint=r.checkpoint)))`, id, now(), scope).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return nil
}
func (s *Service) finishRange(tx DBTX, id string) error {
	var stamp string
	err := tx.QueryRow(`SELECT created_at FROM memory_tasks WHERE id=? AND kind='maintenance' AND source_session_id IS NULL`, id).Scan(&stamp)
	if err == nil {
		at, e := time.Parse(time.RFC3339Nano, stamp)
		if e != nil {
			return e
		}
		return maintenanceCheckpoint(s, tx, stamp, at.Add(7*24*time.Hour).Format("2006-01-02"))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.Exec(`UPDATE memory_sessions SET checkpoint=(SELECT boundary FROM memory_ranges WHERE task_id=?),pending='',checked=0 WHERE pending=?`, id, id)
	return err
}

// Prefer the cited turns. Use a historical cutoff only for unlocated sources.
func stableSource(id string) string {
	parts := strings.Split(id, "/")
	if len(parts) == 4 && parts[0] == "remote" {
		return "remote/" + parts[1] + "/" + parts[3]
	}
	return id
}

func excludeDocument(tx DBTX, doc string) error {
	if err := resetManagerSessions(tx); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT json_extract(j.value,'$.session_id'),coalesce(json_extract(j.value,'$.message_id'),'') FROM revisions r,json_each(r.metadata_json,'$.sources') j WHERE r.document_id=? AND json_extract(j.value,'$.session_id') IS NOT NULL
 UNION SELECT t.source_session_id,'' FROM memory_tasks t JOIN revisions r ON t.id=r.source_task_id WHERE r.document_id=? AND t.source_session_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM json_each(r.metadata_json,'$.sources') j WHERE json_extract(j.value,'$.session_id')=t.source_session_id AND coalesce(json_extract(j.value,'$.message_id'),'')<>'')`, doc, doc)
	if err != nil {
		return err
	}
	defer rows.Close()
	sessions := map[string]map[string]bool{}
	for rows.Next() {
		var id, msg string
		if err = rows.Scan(&id, &msg); err != nil {
			return err
		}
		id = stableSource(id)
		if id == "" {
			continue
		}
		if sessions[id] == nil {
			sessions[id] = map[string]bool{}
		}
		sessions[id][msg] = true
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for id, messages := range sessions {
		for msg := range messages {
			if _, err = tx.Exec(`INSERT INTO memory_exclusions(session,started,ended,document,message) VALUES(?,0,?,?,?)`, id, time.Now().UnixMilli(), doc, msg); err != nil {
				return err
			}
		}
		if err = cancelRange(tx, id); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE memory_sessions SET policy=policy+1,checked=0 WHERE session=?`, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) invalidateLocal(t model.Task) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current bool
	err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_sessions m JOIN memory_tasks t ON t.id=m.pending WHERE m.session=? AND t.id=? AND t.status='running' AND t.lease_owner=? AND t.attempts=?)`, t.SourceSessionID, t.ID, t.LeaseOwner, t.Attempts).Scan(&current)
	if err != nil {
		return err
	}
	if !current {
		return ErrConflict
	}
	if err = cancelRange(tx, t.SourceSessionID); err != nil {
		return err
	}
	if err = resetManagerSessions(tx); err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE memory_sessions SET policy=policy+1,checked=0 WHERE session=?`, t.SourceSessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// Transport completion only means the tool returned. Require a complete,
// positive machine-readable assertion, tied to this source and this attempt.
func successfulCheck(text string) bool {
	var v map[string]any
	if json.Unmarshal([]byte(text), &v) != nil || len(v) != 2 {
		return false
	}
	check, ok := v["check"].(string)
	return ok && strings.TrimSpace(check) != "" && v["success"] == true
}
func checkKey(message, tool, text string) string {
	return sha256Hex([]byte(mustJSON([]string{message, tool, strings.TrimSpace(text)})))
}
