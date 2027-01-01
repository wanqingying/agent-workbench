package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gocat/internal/memory/config"
	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
)

type SubmitResult struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
}

func (s *Service) Submit(ctx context.Context, in model.SubmitInput) (SubmitResult, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	logger := logging.FromContext(ctx, "service.tasks")
	if p, err := s.Policy(in.SourceSessionID); err != nil {
		return SubmitResult{}, err
	} else if !p.Enabled {
		return SubmitResult{}, ErrForbidden
	}

	if strings.TrimSpace(in.Content) == "" {
		logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "empty_content")
		return SubmitResult{}, fmt.Errorf("%w: content is required", ErrInvalid)
	}
	if len(in.Attachments) > 0 && strings.HasPrefix(in.SourceClient, "remote:") && HasExplicitPurgeIntent(in.Content) {
		return SubmitResult{}, fmt.Errorf("%w: submit permanent deletion and file uploads separately", ErrInvalid)
	}
	in.ContextText = strings.TrimSpace(in.ContextText)
	if ContainsLikelySecret(in.Content) || ContainsLikelySecret(in.Hint) || ContainsLikelySecret(in.ContextText) {
		logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "credential_detected")
		return SubmitResult{}, fmt.Errorf("%w: submission appears to contain credentials", ErrInvalid)
	}
	if len(in.Content)+len(in.Hint)+len(in.ContextText) > 256*1024 {
		logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "too_large")
		return SubmitResult{}, fmt.Errorf("%w: submission text is too large", ErrInvalid)
	}
	vis := strings.TrimSpace(in.RequestedVisibility)
	if vis == "" {
		vis = "private"
	}
	if !validVisibility(vis) {
		logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "invalid_visibility")
		return SubmitResult{}, fmt.Errorf("%w: invalid requested_visibility", ErrInvalid)
	}
	caller := in.CallerID
	if caller == "" {
		caller = config.OwnerID
	}
	if caller != config.OwnerID {
		logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "forbidden")
		return SubmitResult{}, ErrForbidden
	}
	in.SourceBoundary = strings.TrimSpace(in.SourceBoundary)
	in.SourceMessageID = strings.TrimSpace(in.SourceMessageID)
	if in.SourceBoundary == "" && in.SourceMessageID != "" {
		in.SourceBoundary = in.SourceMessageID
	}
	if in.Priority <= 0 {
		in.Priority = 50
	}
	reqKey := in.RequestKeyOverride
	if reqKey == "" {
		reqKey = computeRequestKey(in, caller)
	}
	if existing, err := store.GetTaskByRequestKey(s.store.DB, reqKey); err == nil {
		logger.Info("task submission deduplicated", "event", "task_submit_duplicate", "task_id", existing.ID, "status", existing.Status)
		return SubmitResult{TaskID: existing.ID, Status: existing.Status}, nil
	}

	taskID := ids.New("tsk")
	logger = logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks")
	var staged []model.TaskAttachment
	var totalBytes int64
	for i, a := range in.Attachments {
		if i >= 20 {
			logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "too_many_attachments")
			return SubmitResult{}, fmt.Errorf("%w: too many attachments", ErrInvalid)
		}
		ta, err := s.stageAttachment(taskID, a)
		if err != nil {
			logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "attachment_rejected")
			s.removeTaskInbox(taskID)
			return SubmitResult{}, err
		}
		totalBytes += ta.SizeBytes
		if totalBytes > s.cfg.MaxAttachmentBytes*4 {
			logger.Warn("task submission rejected", "event", "task_submit_rejected", "reason", "attachments_too_large")
			s.removeTaskInbox(taskID)
			return SubmitResult{}, fmt.Errorf("%w: total attachments too large", ErrInvalid)
		}
		staged = append(staged, ta)
	}

	tx, err := s.store.Begin()
	if err != nil {
		s.removeTaskInbox(taskID)
		return SubmitResult{}, err
	}
	defer tx.Rollback()
	nowStr := now()
	t := model.Task{
		ID: taskID, RequestKey: reqKey, Kind: "submit", Status: "queued", Priority: in.Priority,
		Content: strings.TrimSpace(in.Content), Hint: strings.TrimSpace(in.Hint), CallerID: caller,
		SourceClient: in.SourceClient, SourceSessionID: in.SourceSessionID, SourceMessageID: in.SourceMessageID,
		SourceBoundary: in.SourceBoundary, TargetDocumentID: in.TargetDocumentID, RequestedVisibility: vis,
		Attachments: staged, ResultDocuments: []string{}, ResultUncertainties: []string{},
		FileOperations: []json.RawMessage{}, CreatedAt: nowStr, UpdatedAt: nowStr,
	}
	if _, err := tx.Exec(`INSERT INTO memory_tasks(id,request_key,kind,status,priority,content,hint,caller_id,source_client,source_session_id,source_message_id,source_boundary,target_document_id,requested_visibility,attachments_json,attempts,result_documents_json,result_uncertainties_json,file_operations_json,created_at,updated_at,context_text)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,'[]','[]','[]',?,?,?)`,
		t.ID, t.RequestKey, t.Kind, t.Status, t.Priority, t.Content, t.Hint, t.CallerID,
		nullString(t.SourceClient), nullString(t.SourceSessionID), nullString(t.SourceMessageID), nullString(t.SourceBoundary),
		nullString(t.TargetDocumentID), t.RequestedVisibility, mustJSON(staged), nowStr, nowStr, in.ContextText); err != nil {
		s.removeTaskInbox(taskID)
		return SubmitResult{}, err
	}
	paused := false
	if t.TargetDocumentID != "" {
		d, err := queryOneDocument(tx, `SELECT `+documentCols+` FROM documents WHERE id=?`, t.TargetDocumentID)
		if err != nil {
			s.removeTaskInbox(taskID)
			return SubmitResult{}, fmt.Errorf("%w: target_document_id", ErrInvalid)
		}
		if d.Status == "updating" || d.Status == "deleted" {
			s.removeTaskInbox(taskID)
			return SubmitResult{}, fmt.Errorf("%w: target document is not available", ErrInvalid)
		}
		if d.Status != "pending_review" {
			if _, err := tx.Exec(`UPDATE documents SET status='pending_review', updated_at=? WHERE id=?`, nowStr, d.ID); err != nil {
				s.removeTaskInbox(taskID)
				return SubmitResult{}, err
			}
			if _, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='document' AND document_id=?`, d.ID); err != nil {
				s.removeTaskInbox(taskID)
				return SubmitResult{}, err
			}
			if err := s.Audit(tx, "service", caller, "recall_paused", "document", d.ID, taskID, map[string]any{"reason": "explicit_correction_or_forget"}); err != nil {
				s.removeTaskInbox(taskID)
				return SubmitResult{}, err
			}
			paused = true
		}
	}
	if err := s.indexTaskFTS(tx, t); err != nil {
		s.removeTaskInbox(taskID)
		return SubmitResult{}, err
	}
	if err := s.Audit(tx, "client", caller, "task_submitted", "task", taskID, taskID, map[string]any{
		"source_client": in.SourceClient, "source_session_id": in.SourceSessionID, "source_message_id": in.SourceMessageID,
		"attachments": len(staged), "requested_visibility": vis,
	}); err != nil {
		s.removeTaskInbox(taskID)
		return SubmitResult{}, err
	}
	if err := tx.Commit(); err != nil {
		s.removeTaskInbox(taskID)
		return SubmitResult{}, err
	}
	if paused {
		logger.Info("document recall paused", "event", "document_recall_paused", "document_id", t.TargetDocumentID, "reason", "explicit_correction_or_forget")
	}
	logger.Info("task submitted", "event", "task_submitted", "status", "queued",
		"attachments", len(staged), "target_document_id", t.TargetDocumentID,
		"session_id", in.SourceSessionID, "requested_visibility", vis)
	return SubmitResult{TaskID: taskID, Status: "queued"}, nil
}

func computeRequestKey(in model.SubmitInput, caller string) string {
	parts := []string{caller, in.SourceClient, in.SourceSessionID, in.SourceMessageID, in.SourceBoundary}
	if strings.TrimSpace(in.SourceSessionID) == "" && strings.TrimSpace(in.SourceMessageID) == "" {
		parts = append(parts, in.Content, in.Hint, in.TargetDocumentID, in.RequestedVisibility)
		for _, a := range in.Attachments {
			parts = append(parts, a.Path, a.OriginalName)
			if a.Upload != nil {
				parts = append(parts, sha256Hex(a.Upload))
			}
		}
	}
	if in.ContextText != "" {
		// Preserve legacy keys for submissions without context.
		parts = append(parts, "context", in.ContextText)
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return "req_" + hex.EncodeToString(sum[:])
}

func sanitizeExt(name, mediaType string) string {
	ext := strings.ToLower(filepath.Ext(name))
	valid := true
	for i, r := range ext {
		if i == 0 && r == '.' {
			continue
		}
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			valid = false
			break
		}
	}
	if valid && len(ext) > 1 && len(ext) <= 12 {
		return ext
	}
	if mediaType != "" {
		if exts, _ := mime.ExtensionsByType(mediaType); len(exts) > 0 {
			return strings.ToLower(exts[0])
		}
	}
	return ".bin"
}

func (s *Service) stageAttachment(taskID string, in model.AttachmentInput) (model.TaskAttachment, error) {
	if in.Upload != nil {
		name := in.OriginalName
		if in.Path != "" || name == "" || name == "." || name == ".." || len(name) > 255 || strings.TrimSpace(name) != name ||
			strings.ContainsAny(name, `/\:`) || strings.IndexFunc(name, unicode.IsControl) >= 0 || ContainsLikelySecret(name) {
			return model.TaskAttachment{}, fmt.Errorf("%w: invalid attachment name", ErrInvalid)
		}
		if int64(len(in.Upload)) > s.cfg.MaxAttachmentBytes {
			return model.TaskAttachment{}, fmt.Errorf("%w: attachment exceeds maximum size", ErrInvalid)
		}
		if ContainsLikelySecret(string(in.Upload)) {
			return model.TaskAttachment{}, fmt.Errorf("%w: attachment appears to contain credentials", ErrInvalid)
		}
		mt := http.DetectContentType(in.Upload)
		if !utf8.Valid(in.Upload) {
			if isTextExtractable("", name) {
				return model.TaskAttachment{}, fmt.Errorf("%w: text attachment requires UTF-8", ErrInvalid)
			}
			if strings.HasPrefix(mt, "text/") {
				mt = "application/octet-stream"
			}
		}
		return s.saveAttachment(taskID, name, mt, in.Upload)
	}
	if strings.TrimSpace(in.Path) == "" {
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment path is required", ErrInvalid)
	}
	rawPath := in.Path
	if !filepath.IsAbs(rawPath) {
		abs, err := filepath.Abs(rawPath)
		if err != nil {
			return model.TaskAttachment{}, fmt.Errorf("%w: attachment path", ErrInvalid)
		}
		rawPath = abs
	}
	realPath, err := filepath.EvalSymlinks(rawPath)
	if err != nil {
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment cannot be read", ErrInvalid)
	}
	if s.isSensitiveAttachmentPath(realPath) {
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment is inside a protected service directory", ErrForbidden)
	}
	roots := make([]string, 0, len(s.cfg.AttachmentRoots))
	for _, r := range s.cfg.AttachmentRoots {
		if rr, err := filepath.EvalSymlinks(r); err == nil {
			roots = append(roots, rr)
		} else if abs, err := filepath.Abs(r); err == nil {
			roots = append(roots, abs)
		}
	}
	if !isUnderRoot(realPath, roots) {
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment path is outside allowed roots", ErrForbidden)
	}
	f, err := os.Open(realPath)
	if err != nil {
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment cannot be read", ErrInvalid)
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment must be a regular file", ErrInvalid)
	}
	if st.Size() > s.cfg.MaxAttachmentBytes {
		_ = f.Close()
		return model.TaskAttachment{}, fmt.Errorf("%w: attachment exceeds maximum size", ErrInvalid)
	}
	data, err := readLimited(f, s.cfg.MaxAttachmentBytes)
	_ = f.Close()
	if err != nil {
		return model.TaskAttachment{}, fmt.Errorf("%w: read attachment: %v", ErrInvalid, err)
	}
	mediaType := strings.TrimSpace(in.MediaType)
	if mediaType == "" {
		mediaType = http.DetectContentType(data)
		if st, err := mime.ExtensionsByType(mediaType); err == nil && len(st) == 0 {
			mediaType = mime.TypeByExtension(filepath.Ext(realPath))
		}
	}
	origName := strings.TrimSpace(in.OriginalName)
	if origName == "" {
		origName = filepath.Base(realPath)
	}
	origName = filepath.Base(origName)
	return s.saveAttachment(taskID, origName, mediaType, data)
}

func (s *Service) saveAttachment(taskID, origName, mediaType string, data []byte) (model.TaskAttachment, error) {
	attID := ids.New("att")
	stagedRel := filepath.ToSlash(filepath.Join("inbox", "attachments", taskID, attID+sanitizeExt(origName, mediaType)))
	abs, err := s.safeDataPath(stagedRel)
	if err != nil {
		return model.TaskAttachment{}, err
	}
	if err := atomicWriteFile(abs, data, 0o600); err != nil {
		return model.TaskAttachment{}, err
	}
	return model.TaskAttachment{
		ID: attID, StagedPath: stagedRel, OriginalName: origName, MediaType: mediaType,
		SizeBytes: int64(len(data)), ContentHash: sha256Hex(data),
	}, nil
}

type AttachmentPage struct {
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset,omitempty"`
}

// Only read staged bytes identified by this task, never a path from the agent.
func (s *Service) ReadTaskAttachment(ctx context.Context, taskID, attachmentID string, offset int) (AttachmentPage, error) {
	t, err := store.GetTask(s.store.DB, taskID)
	if err != nil {
		return AttachmentPage{}, err
	}
	until, err := time.Parse(time.RFC3339Nano, t.LeaseUntil)
	if err != nil || t.Kind != "submit" || t.Status != "running" || t.LeaseOwner != WorkerOwner || !time.Now().Before(until) {
		return AttachmentPage{}, ErrForbidden
	}
	for _, a := range t.Attachments {
		if a.ID != attachmentID {
			continue
		}
		if !isTextExtractable(a.MediaType, a.OriginalName) {
			return AttachmentPage{}, fmt.Errorf("%w: unsupported attachment format", ErrInvalid)
		}
		path, err := s.safeDataPath(a.StagedPath)
		if err != nil {
			return AttachmentPage{}, err
		}
		data, err := os.ReadFile(path)
		if err != nil || sha256Hex(data) != a.ContentHash {
			return AttachmentPage{}, ErrUnavailable
		}
		if !utf8.Valid(data) || ContainsLikelySecret(string(data)) {
			return AttachmentPage{}, ErrForbidden
		}
		if offset < 0 || offset > len(data) || (offset < len(data) && !utf8.RuneStart(data[offset])) {
			return AttachmentPage{}, ErrInvalid
		}
		end := min(offset+16384, len(data))
		page := AttachmentPage{}
		if end < len(data) {
			for !utf8.RuneStart(data[end]) {
				end--
			}
			page.NextOffset = end
		}
		page.Text = string(data[offset:end])
		return page, nil
	}
	return AttachmentPage{}, ErrNotFound
}

func (s *Service) removeTaskInbox(taskID string) {
	_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, "inbox", "attachments", taskID))
}

func (s *Service) ClaimTask(ctx context.Context, owner string, leaseSeconds int) (model.Task, error) {
	return s.claim(ctx, owner, leaseSeconds, s.scope(), "")
}
func (s *Service) claim(ctx context.Context, owner string, leaseSeconds int, scope, target string) (model.Task, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if leaseSeconds < 30 {
		leaseSeconds = s.cfg.WorkerLeaseSeconds
	}
	tx, err := s.store.Begin()
	if err != nil {
		return model.Task{}, err
	}
	defer tx.Rollback()
	nowStr := now()
	leaseOut := time.Now().UTC().Add(time.Duration(leaseSeconds) * time.Second).Format(time.RFC3339Nano)
	deferOrdinary := false
	if s.cfg.DailyTokens > 0 {
		var ordinary bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_tasks WHERE kind='maintenance' AND priority>=60 AND (status='queued' OR (status='running' AND lease_until<?)))`, nowStr).Scan(&ordinary); err != nil {
			return model.Task{}, err
		}
		if ordinary {
			var used int
			if err := tx.QueryRow(`SELECT coalesce(sum(json_extract(j.value,'$.tokens')),0) FROM memory_tasks t,json_each(t.usage_json) j WHERE json_extract(j.value,'$.day')=?`, nowStr[:10]).Scan(&used); err != nil {
				return model.Task{}, err
			}
			deferOrdinary = used >= s.cfg.DailyTokens
			if deferOrdinary && s.budgetLoggedDay != nowStr[:10] {
				s.budgetLoggedDay = nowStr[:10]
				logging.FromContext(ctx, "service.tasks").Info("普通整理已因软预算延后", "event", "budget_deferred", "used_tokens", used, "daily_tokens", s.cfg.DailyTokens)
			}
		}
	}
	t, err := store.QueryTask(tx, `SELECT `+taskCols+` FROM memory_tasks
		WHERE ((status='queued') OR (status='running' AND lease_until IS NOT NULL AND lease_until < ?))
		AND NOT EXISTS(SELECT 1 FROM memory_sessions WHERE session=source_session_id AND NOT enabled)
		AND (?='' OR (id=? AND kind='maintenance' AND source_client='increment'))
 AND (kind='submit' OR coalesce(source_client,'')<>'increment' OR EXISTS(SELECT 1 FROM memory_ranges r WHERE r.task_id=memory_tasks.id AND r.scope=?))
		AND (kind='submit' OR priority<60 OR NOT ?)
		ORDER BY priority ASC, created_at ASC LIMIT 1`, nowStr, target, target, scope, deferOrdinary)
	if errors.Is(err, ErrNotFound) || errors.Is(err, store.ErrNotFound) {
		return model.Task{}, ErrNoTask
	}
	if err != nil {
		return model.Task{}, err
	}
	tlog := logging.FromContext(logging.WithTaskID(ctx, t.ID), "service.tasks")
	if t.Attempts+1 > s.cfg.WorkerMaxAttempts {
		if _, err := tx.Exec(`UPDATE memory_tasks SET status='failed', error=?, lease_owner=NULL, lease_until=NULL, updated_at=? WHERE id=?`,
			"maximum attempts exceeded", nowStr, t.ID); err != nil {
			return model.Task{}, err
		}
		if err := s.deleteTaskFTS(tx, t.ID); err != nil {
			return model.Task{}, err
		}
		if err := tx.Commit(); err != nil {
			return model.Task{}, err
		}
		tlog.Warn("task failed after maximum attempts", "event", "task_failed_max_attempts", "attempts", t.Attempts)
		return model.Task{}, ErrNoTask
	}
	if t.Kind == "maintenance" && t.SourceClient == "increment" {
		owner = fmt.Sprintf("%s:%d", owner, t.Attempts+1)
		if _, err = tx.Exec(`UPDATE memory_ranges SET covered=0,verified=0,checks='[]' WHERE task_id=?`, t.ID); err != nil {
			return model.Task{}, err
		}
	}
	s.sourceReadMu.Lock()
	delete(s.sourceReads, t.ID)
	s.sourceReadMu.Unlock()
	_, err = tx.Exec(`UPDATE memory_tasks SET status='running', lease_owner=?, lease_until=?, attempts=attempts+1, error=NULL, updated_at=? WHERE id=?`,
		owner, leaseOut, nowStr, t.ID)
	if err != nil {
		return model.Task{}, err
	}
	t.Status = "running"
	t.LeaseOwner = owner
	t.LeaseUntil = leaseOut
	t.Attempts++
	t.Error = ""
	t.UpdatedAt = nowStr
	if err := s.Audit(tx, "agent", owner, "task_claimed", "task", t.ID, t.ID, map[string]any{"attempt": t.Attempts}); err != nil {
		return model.Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Task{}, err
	}
	tlog.Info("task claimed", "event", "task_claimed", "owner", owner, "attempt", t.Attempts, "lease_until", leaseOut)
	return t, nil
}

func (s *Service) HeartbeatTask(ctx context.Context, taskID, owner string, leaseSeconds int) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if leaseSeconds < 30 {
		leaseSeconds = s.cfg.WorkerLeaseSeconds
	}
	until := time.Now().UTC().Add(time.Duration(leaseSeconds) * time.Second).Format(time.RFC3339Nano)
	res, err := s.store.DB.Exec(`UPDATE memory_tasks SET lease_until=?, updated_at=? WHERE id=? AND lease_owner=? AND status='running' AND lease_until>?`, until, now(), taskID, owner, now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (s *Service) MarkWaitingForSource(ctx context.Context, taskID, owner, reason string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE memory_tasks SET status='waiting_for_source', error=?, lease_owner=NULL, lease_until=NULL, updated_at=?
		WHERE id=? AND lease_owner=? AND status='running' AND lease_until>?`, strings.TrimSpace(reason), now(), taskID, owner, now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	if err := s.Audit(tx, "agent", owner, "task_waiting_for_source", "task", taskID, taskID, map[string]any{"reason": strings.TrimSpace(reason)}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Info("task waiting for source", "event", "task_waiting_for_source")
	return nil
}

func (s *Service) FailTask(ctx context.Context, taskID, owner, message string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE memory_tasks SET status='failed', error=?, lease_owner=NULL, lease_until=NULL, updated_at=?
		WHERE id=? AND lease_owner=? AND status='running' AND lease_until>?`, strings.TrimSpace(message), now(), taskID, owner, now())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	if err := s.deleteTaskFTS(tx, taskID); err != nil {
		return err
	}
	if err := s.Audit(tx, "agent", owner, "task_failed", "task", taskID, taskID, map[string]any{"reason": strings.TrimSpace(message)}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Warn("task failed", "event", "task_failed")
	return nil
}

func (s *Service) TaskStatus(ctx context.Context, taskID string) (model.TaskStatusResult, error) {
	t, err := store.GetTask(s.store.DB, taskID)
	if err != nil {
		return model.TaskStatusResult{}, err
	}
	logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Debug("task status queried", "event", "task_status_queried", "status", t.Status)
	out := model.TaskStatusResult{Task: t}
	out.Task.PlanJSON = nil
	out.Task.FileOperations = nil
	hidden := false
	for _, id := range t.ResultDocuments {
		if d, err := queryOneDocument(s.store.DB, `SELECT `+documentCols+` FROM documents WHERE id=?`, id); err == nil {
			if d.Status != "active" && d.Status != "archived" {
				hidden = true
				continue
			}
			out.Documents = append(out.Documents, d)
		} else {
			hidden = true
		}
	}
	if hidden {
		out.Task.Content = ""
		out.Task.Hint = ""
		out.Task.ResultSummary = ""
		out.Task.ResultUncertainties = nil
		out.Task.Attachments = nil
		return out, nil
	}
	revs, err := listRevisionsTx(s.store.DB, `SELECT `+revisionCols+` FROM revisions WHERE source_task_id=? ORDER BY new_version ASC`, taskID)
	if err == nil {
		out.Revisions = revs
	}
	return out, nil
}

func (s *Service) GetTaskForAgent(ctx context.Context, taskID string) (model.Task, error) {
	t, err := store.GetTask(s.store.DB, taskID)
	// Keep evidence out of general task queries, public status and pending FTS.
	if err == nil && t.Kind == "submit" {
		err = s.store.DB.QueryRowContext(ctx, `SELECT context_text FROM memory_tasks WHERE id=?`, taskID).Scan(&t.ContextText)
	}
	if err == nil {
		logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Debug("task fetched for agent", "event", "task_fetched_for_agent", "status", t.Status)
	}
	return t, err
}

func (s *Service) ServiceState(ctx context.Context, key string) (string, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.GetState(s.store.DB, key)
}

func (s *Service) SetServiceState(ctx context.Context, key, value string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.SetState(s.store.DB, key, value)
}

func (s *Service) ReleaseTaskForRetry(ctx context.Context, taskID, owner, message string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := queryOneTask(tx, `SELECT `+taskCols+` FROM memory_tasks WHERE id=?`, taskID)
	if err != nil {
		return err
	}
	if t.LeaseOwner != owner || t.Status != "running" || t.LeaseUntil <= now() {
		return ErrConflict
	}
	if t.Attempts >= s.cfg.WorkerMaxAttempts {
		if _, err := tx.Exec(`UPDATE memory_tasks SET status='failed', error=?, lease_owner=NULL, lease_until=NULL, updated_at=? WHERE id=?`, message, now(), taskID); err != nil {
			return err
		}
		if err := s.deleteTaskFTS(tx, taskID); err != nil {
			return err
		}
		if err := s.Audit(tx, "service", owner, "task_failed", "task", taskID, taskID, map[string]any{"reason": message}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Warn("task failed after retry", "event", "task_failed_retry_exhausted", "attempts", t.Attempts)
		return nil
	}
	if _, err := tx.Exec(`UPDATE memory_tasks SET status='queued', error=?, lease_owner=NULL, lease_until=NULL, updated_at=? WHERE id=?`, message, now(), taskID); err != nil {
		return err
	}
	if err := s.Audit(tx, "service", owner, "task_requeued", "task", taskID, taskID, map[string]any{"reason": message}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Info("task requeued", "event", "task_requeued", "attempts", t.Attempts)
	return nil
}

func (s *Service) CompleteTaskNoWrite(ctx context.Context, taskID, owner, summary string, uncertainties, resultDocs []string) error {
	if ContainsLikelySecret(summary) || ContainsLikelySecret(strings.Join(uncertainties, "\n")) {
		return ErrInvalid
	}
	if err := s.verifyIncrement(ctx, taskID, owner, nil); err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if resultDocs == nil {
		resultDocs = []string{}
	}
	if uncertainties == nil {
		uncertainties = []string{}
	}
	if strings.TrimSpace(summary) == "" {
		summary = "已提交处理结果"
	}
	if err = s.validateRange(ctx, tx, taskID); err != nil {
		return err
	}
	var uploaded bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_tasks WHERE id=? AND source_client LIKE 'remote:%' AND json_array_length(attachments_json)>0)`, taskID).Scan(&uploaded); err != nil {
		return err
	}
	if uploaded {
		return fmt.Errorf("%w: save uploaded files via memory_plan_submit or wait for clarification", ErrInvalid)
	}
	res, err := tx.Exec(`UPDATE memory_tasks SET status='completed', result_documents_json=?, result_summary=?, result_uncertainties_json=?,
		lease_owner=NULL, lease_until=NULL, error=NULL, plan_json=NULL, updated_at=?
		WHERE id=? AND lease_owner=? AND status='running'`,
		mustJSON(resultDocs), summary, mustJSON(uncertainties), now(), taskID, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	if err := s.deleteTaskFTS(tx, taskID); err != nil {
		return err
	}
	if err := s.finishRange(tx, taskID); err != nil {
		return err
	}
	if err := s.Audit(tx, "agent", ManagerActor, "task_completed", "task", taskID, taskID, map[string]any{"documents": resultDocs, "no_write": true}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	logging.FromContext(logging.WithTaskID(ctx, taskID), "service.tasks").Info("task completed", "event", "task_completed", "result_document_count", len(resultDocs))
	return nil
}

func (s *Service) RecoverPendingCommits(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.recoverCommittingTasks(ctx)
}

type StatusSummary struct {
	TasksByStatus map[string]int `json:"tasks_by_status"`
	Documents     int            `json:"documents"`
	PendingPurges int            `json:"pending_purges"`
	ObjectStore   bool           `json:"object_store_configured"`
}

func (s *Service) StatusSummary(ctx context.Context) (StatusSummary, error) {
	out := StatusSummary{TasksByStatus: map[string]int{}, ObjectStore: s.objects != nil}
	rows, err := s.store.DB.Query(`SELECT status, count(*) FROM memory_tasks GROUP BY status`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var status string
		var n int
		if err := rows.Scan(&status, &n); err != nil {
			rows.Close()
			return out, err
		}
		out.TasksByStatus[status] = n
	}
	rows.Close()
	_ = s.store.DB.QueryRow(`SELECT count(*) FROM documents WHERE status<>'deleted'`).Scan(&out.Documents)
	_ = s.store.DB.QueryRow(`SELECT count(*) FROM purge_tombstones WHERE status='pending'`).Scan(&out.PendingPurges)
	return out, nil
}

var _ = sql.ErrNoRows
