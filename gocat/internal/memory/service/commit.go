package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
)

type storedPrevious struct {
	Status    string `json:"status"`
	UpdatedAt string `json:"updated_at"`
}

type commitAttachment struct {
	Attachment model.Attachment `json:"attachment"`
	StagedPath string           `json:"staged_path,omitempty"`
}

type commitOperation struct {
	Action          string             `json:"action"`
	DocumentID      string             `json:"document_id"`
	Previous        *storedPrevious    `json:"previous,omitempty"`
	Final           model.Document     `json:"final"`
	BodyHash        string             `json:"body_hash"`
	RevisionID      string             `json:"revision_id"`
	BeforeHash      string             `json:"before_hash,omitempty"`
	SnapshotPath    string             `json:"snapshot_path"`
	RevisionOp      string             `json:"revision_op"`
	Reason          string             `json:"reason,omitempty"`
	Operation       string             `json:"-"`
	NewAttachments  []model.Attachment `json:"new_attachments,omitempty"`
	StagedBodyPath  string             `json:"staged_body_path,omitempty"`
	StagedSnapPath  string             `json:"staged_snapshot_path,omitempty"`
	AttachmentFiles []commitAttachment `json:"attachment_files,omitempty"`
}

type commitFileOp struct {
	Kind         string `json:"kind"` // write_file | move_dir
	StagedPath   string `json:"staged_path,omitempty"`
	TargetPath   string `json:"target_path,omitempty"`
	ExpectedHash string `json:"expected_hash,omitempty"`
	SrcPath      string `json:"src_path,omitempty"`
	DstPath      string `json:"dst_path,omitempty"`
	Stage        string `json:"stage"`
}

type commitPlan struct {
	TaskID        string            `json:"task_id"`
	Summary       string            `json:"summary"`
	Uncertainties []string          `json:"uncertainties"`
	Operations    []commitOperation `json:"operations"`
	Files         []commitFileOp    `json:"files"`
}

func (s *Service) SubmitPlan(ctx context.Context, taskID, owner string, plan model.WritePlan) error {
	if err := s.verifyIncrement(ctx, taskID, owner, &plan); err != nil {
		logging.FromContext(logging.WithTaskID(ctx, taskID), "service.commit").Warn("increment validation failed", "event", "plan_rejected", "reason", "increment_validation", "error_kind", ErrorKind(err))
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	logger := logging.FromContext(logging.WithTaskID(ctx, taskID), "service.commit")
	t, err := queryOneTask(s.store.DB, `SELECT `+taskCols+` FROM memory_tasks WHERE id=?`, taskID)
	if err != nil {
		return err
	}
	if t.Status != "running" || t.LeaseOwner != owner {
		logger.Warn("write plan rejected", "event", "plan_rejected", "reason", "task_not_running")
		return ErrConflict
	}
	return s.commitLocked(ctx, t, plan, nil)
}

// Interactive edits enter durable storage only at the committing boundary.
// A crash before that point must never enqueue an edit for the worker.
func (s *Service) commitLocked(ctx context.Context, t model.Task, plan model.WritePlan, admin *adminGrant) error {
	taskID, owner := t.ID, t.LeaseOwner
	logger := logging.FromContext(logging.WithTaskID(ctx, taskID), "service.commit")
	start := time.Now()
	if len(plan.Operations) == 0 {
		logger.Warn("write plan rejected", "event", "plan_rejected", "reason", "no_operations")
		return fmt.Errorf("%w: plan has no operations", ErrInvalid)
	}
	if len(plan.Operations) > 32 {
		logger.Warn("write plan rejected", "event", "plan_rejected", "reason", "too_many_operations")
		return fmt.Errorf("%w: too many operations", ErrInvalid)
	}
	logger.Info("write plan received", "event", "plan_received", "operations", len(plan.Operations))
	cp, err := s.prepareCommitPlan(t, plan)
	if err != nil {
		logger.Warn("write plan preparation failed", "event", "plan_rejected", "reason", "prepare_failed", "error_kind", ErrorKind(err))
		_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, "tmp", taskID))
		return err
	}
	cpJSON, _ := json.Marshal(cp)
	filesJSON, _ := json.Marshal(cp.Files)
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowStr := now()
	if admin != nil {
		if !time.Now().Before(admin.until) || ctx.Err() != nil {
			s.cleanupTaskWorkspace(taskID)
			return ErrForbidden
		}
		if _, err := tx.Exec(`INSERT INTO memory_tasks(id,request_key,kind,status,priority,content,hint,caller_id,source_client,source_session_id,source_message_id,source_boundary,requested_visibility,attachments_json,attempts,result_documents_json,result_uncertainties_json,file_operations_json,created_at,updated_at,lease_owner,lease_until)
			VALUES(?,?,'submit','running',50,?,'',?,?,?,?,?,'private','[]',1,'[]','[]','[]',?,?,?,?)`,
			taskID, t.RequestKey, t.Content, t.CallerID, t.SourceClient, t.SourceSessionID, t.SourceMessageID, t.SourceMessageID, nowStr, nowStr, owner, admin.until.UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}
	if err = s.validateRange(ctx, tx, taskID); err != nil {
		return err
	}
	res, err := tx.Exec(`UPDATE memory_tasks SET status='committing', plan_json=?, file_operations_json=?, updated_at=?
		WHERE id=? AND status='running' AND lease_owner=?`, string(cpJSON), string(filesJSON), nowStr, taskID, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		logger.Warn("write plan rejected", "event", "plan_rejected", "reason", "task_changed_during_planning")
		return ErrConflict
	}
	for _, op := range cp.Operations {
		if op.Previous != nil {
			r, err := tx.Exec(`UPDATE documents SET status='updating', updated_at=? WHERE id=? AND status=?`, nowStr, op.DocumentID, op.Previous.Status)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n != 1 {
				logger.Warn("write plan rejected", "event", "plan_rejected", "reason", "document_changed", "document_id", op.DocumentID)
				return fmt.Errorf("%w: document %s changed while planning", ErrConflict, op.DocumentID)
			}
		} else {
			f := op.Final
			_, err := tx.Exec(`INSERT INTO documents(id,path,title,summary,type,tags_json,links_json,sources_json,visibility,status,content_hash,version,created_at,updated_at,verified_at,applicability_json,valid_from,valid_until,deleted_at)
				VALUES(?,?,?,?,?,?,?,?,?,'updating',?,?,?,?,?,?,?,?,NULL)`,
				f.ID, f.Path, f.Title, f.Summary, f.Type, mustJSON(f.Tags), mustJSON(f.Links), mustJSON(f.Sources), f.Visibility,
				f.ContentHash, f.Version, f.CreatedAt, nowStr, nullString(f.VerifiedAt), mustJSON(f.Applicability), nullString(f.ValidFrom), nullString(f.ValidUntil))
			if err != nil {
				return err
			}
		}
	}
	if err := s.Audit(tx, "agent", owner, "plan_commit_started", "task", taskID, taskID, map[string]any{"operations": len(cp.Operations), "files": len(cp.Files)}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, "tmp", taskID))
		return err
	}
	logger.Info("plan commit started", "event", "plan_commit_started", "operations", len(cp.Operations), "file_operations", len(cp.Files))
	if err := s.publishFileOps(ctx, taskID, &cp); err != nil {
		logger.Error("plan file publish failed", "event", "plan_publish_failed", "error_kind", ErrorKind(err))
		return err
	}
	if err := s.finalizeCommit(ctx, taskID, &cp); err != nil {
		logger.Error("plan finalize failed", "event", "plan_finalize_failed", "error_kind", ErrorKind(err))
		return err
	}
	s.cleanupTaskWorkspace(taskID)
	logger.Info("plan committed", "event", "plan_committed", "operations", len(cp.Operations),
		"result_document_count", len(cp.Operations), "duration_ms", time.Since(start).Milliseconds())
	return nil
}

func (s *Service) cleanupTaskWorkspace(taskID string) {
	_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, "tmp", taskID))
	s.removeTaskInbox(taskID)
}

func (s *Service) stageFile(taskID, relName string, data []byte) (string, string, error) {
	rel := filepath.ToSlash(filepath.Join("tmp", taskID, "files", relName))
	abs, err := s.safeDataPath(rel)
	if err != nil {
		return "", "", err
	}
	if err := atomicWriteFile(abs, data, 0o600); err != nil {
		return "", "", err
	}
	return rel, sha256Hex(data), nil
}

func (s *Service) prepareCommitPlan(t model.Task, plan model.WritePlan) (commitPlan, error) {
	cp := commitPlan{TaskID: t.ID, Summary: strings.TrimSpace(plan.Summary), Uncertainties: plan.Uncertainties}
	if cp.Uncertainties == nil {
		cp.Uncertainties = []string{}
	}
	taskAtts := map[string]model.TaskAttachment{}
	for _, a := range t.Attachments {
		taskAtts[a.ID] = a
	}
	usedTaskAtts := map[string]bool{}
	seenDocs := map[string]bool{}
	nowStr := now()
	for _, po := range plan.Operations {
		action := strings.ToLower(strings.TrimSpace(po.Action))
		if t.Kind == "maintenance" && action != "update" && action != "create" && action != "archive" {
			return cp, ErrForbidden
		}
		if action == "" {
			return cp, fmt.Errorf("%w: operation action is required", ErrInvalid)
		}
		if seenDocs[po.DocumentID] && po.DocumentID != "" {
			return cp, fmt.Errorf("%w: duplicate document operation in one plan", ErrInvalid)
		}
		var existing model.Document
		var hasExisting bool
		if action != "create" {
			if strings.TrimSpace(po.DocumentID) == "" {
				return cp, fmt.Errorf("%w: document_id is required for %s", ErrInvalid, action)
			}
			d, err := queryOneDocument(s.store.DB, `SELECT `+documentCols+` FROM documents WHERE id=?`, po.DocumentID)
			if err != nil {
				return cp, fmt.Errorf("%w: target document %s not found", ErrInvalid, po.DocumentID)
			}
			existing, hasExisting = d, true
			if t.LeaseOwner == adminOwner && existing.Status == "pending_review" {
				return cp, ErrConflict
			}
			if t.Kind == "maintenance" && existing.Status != "active" {
				return cp, ErrForbidden
			}
			seenDocs[po.DocumentID] = true
		}
		if po.BaseVersion != nil && hasExisting && *po.BaseVersion != existing.Version {
			return cp, fmt.Errorf("%w: document %s expected version %d, current %d", ErrConflict, po.DocumentID, *po.BaseVersion, existing.Version)
		}
		if action != "create" && po.BaseVersion == nil {
			return cp, fmt.Errorf("%w: base_version is required for %s", ErrInvalid, action)
		}

		op := commitOperation{Action: action}
		switch action {
		case "create":
			op.DocumentID = ids.New("doc")
			seenDocs[op.DocumentID] = true
			d := model.Document{
				ID: op.DocumentID, Status: "active", Version: 1, CreatedAt: nowStr, UpdatedAt: nowStr,
				Visibility: "private", Type: "note", Tags: []string{}, Links: []model.Link{}, Sources: []model.Source{},
				Applicability: map[string]any{}, Path: "documents/" + op.DocumentID + "/document.md",
			}
			if po.Title != nil {
				d.Title = strings.TrimSpace(*po.Title)
			}
			if po.Summary != nil {
				d.Summary = strings.TrimSpace(*po.Summary)
			}
			if po.Type != nil {
				d.Type = strings.TrimSpace(*po.Type)
			}
			if po.Tags != nil {
				d.Tags = normTags(*po.Tags)
			}
			if po.Links != nil {
				d.Links = *po.Links
			}
			if po.Sources != nil {
				d.Sources = *po.Sources
			}
			if po.Visibility != nil && strings.TrimSpace(*po.Visibility) != "" {
				d.Visibility = strings.TrimSpace(*po.Visibility)
			} else if t.RequestedVisibility != "" {
				d.Visibility = t.RequestedVisibility
			}
			if po.VerifiedAt != nil {
				v, err := normTimestamp(*po.VerifiedAt)
				if err != nil {
					return cp, err
				}
				d.VerifiedAt = v
			}
			if d.VerifiedAt == "" && t.Kind == "submit" && d.Type != "procedure" {
				d.VerifiedAt = nowStr
			}
			if po.Applicability != nil {
				d.Applicability = *po.Applicability
			}
			if d.Applicability == nil {
				d.Applicability = map[string]any{}
			}
			if po.ValidFrom != nil {
				v, err := normDate(*po.ValidFrom)
				if err != nil {
					return cp, err
				}
				d.ValidFrom = v
			}
			if po.ValidUntil != nil {
				v, err := normDate(*po.ValidUntil)
				if err != nil {
					return cp, err
				}
				d.ValidUntil = v
			}
			if po.Body == nil {
				return cp, fmt.Errorf("%w: body is required for create", ErrInvalid)
			}
			if err := validateDocumentMetadata(&d); err != nil {
				return cp, err
			}
			body := *po.Body
			if strings.TrimSpace(body) == "" {
				return cp, fmt.Errorf("%w: body must not be empty", ErrInvalid)
			}
			if ContainsLikelySecret(body) || ContainsLikelySecret(d.Title) || ContainsLikelySecret(d.Summary) {
				return cp, fmt.Errorf("%w: document content appears to contain credentials", ErrInvalid)
			}
			op.Final = d
			op.BodyHash = sha256Hex([]byte(body))
			op.BeforeHash = ""
			op.RevisionOp = "create"
			op.Reason = po.Reason
			// attach task attachments
			attIDs := po.AttachmentIDs
			if attIDs == nil {
				for _, a := range t.Attachments {
					attIDs = append(attIDs, a.ID)
				}
			}
			if err := s.prepareAttachments(&op, &cp, t.ID, attIDs, taskAtts, usedTaskAtts, false); err != nil {
				return cp, err
			}
			if err := s.prepareSources(&op, &cp, t.ID, body); err != nil {
				return cp, err
			}
			if err := s.stageOperationBody(&op, &cp, t.ID, body); err != nil {
				return cp, err
			}
		case "update":
			if !hasExisting {
				return cp, fmt.Errorf("%w: update target not found", ErrInvalid)
			}
			switch existing.Status {
			case "active", "archived", "pending_review":
			default:
				return cp, fmt.Errorf("%w: document %s is %s", ErrConflict, existing.ID, existing.Status)
			}
			_ = os.MkdirAll(filepath.Join(s.cfg.DataDir, "documents", existing.ID), 0o700)
			body, err := s.verifyDocumentFile(&existing, false)
			if err != nil {
				return cp, err
			}
			d := existing
			d.Version = existing.Version + 1
			d.Status = "active"
			d.UpdatedAt = nowStr
			d.DeletedAt = ""
			if po.Title != nil {
				d.Title = strings.TrimSpace(*po.Title)
			}
			if po.Summary != nil {
				d.Summary = strings.TrimSpace(*po.Summary)
			}
			if po.Type != nil {
				d.Type = strings.TrimSpace(*po.Type)
			}
			if po.Tags != nil {
				d.Tags = normTags(*po.Tags)
			}
			if po.Links != nil {
				d.Links = *po.Links
			}
			if po.Sources != nil {
				d.Sources = *po.Sources
			}
			if po.Visibility != nil && strings.TrimSpace(*po.Visibility) != "" {
				d.Visibility = strings.TrimSpace(*po.Visibility)
			}
			if po.Applicability != nil {
				d.Applicability = *po.Applicability
			}
			if d.Applicability == nil {
				d.Applicability = map[string]any{}
			}
			if po.ValidFrom != nil {
				v, err := normDate(*po.ValidFrom)
				if err != nil {
					return cp, err
				}
				d.ValidFrom = v
			}
			if po.ValidUntil != nil {
				v, err := normDate(*po.ValidUntil)
				if err != nil {
					return cp, err
				}
				d.ValidUntil = v
			}
			if t.SourceClient == "increment" && (po.Body != nil || po.Summary != nil || po.Title != nil || po.Type != nil) {
				d.VerifiedAt = ""
			}
			if po.VerifiedAt != nil {
				v, err := normTimestamp(*po.VerifiedAt)
				if err != nil {
					return cp, err
				}
				d.VerifiedAt = v
			}
			if po.Body != nil {
				body = *po.Body
				if strings.TrimSpace(body) == "" {
					return cp, fmt.Errorf("%w: body must not be empty", ErrInvalid)
				}
			}
			if ContainsLikelySecret(body) || ContainsLikelySecret(d.Title) || ContainsLikelySecret(d.Summary) {
				return cp, fmt.Errorf("%w: document content appears to contain credentials", ErrInvalid)
			}
			if err := validateDocumentMetadata(&d); err != nil {
				return cp, err
			}
			op.DocumentID = existing.ID
			op.Previous = &storedPrevious{Status: existing.Status, UpdatedAt: existing.UpdatedAt}
			op.Final = d
			op.BodyHash = sha256Hex([]byte(body))
			op.BeforeHash = existing.ContentHash
			op.RevisionOp = "update"
			op.Reason = po.Reason
			if err := s.prepareAttachments(&op, &cp, t.ID, po.AttachmentIDs, taskAtts, usedTaskAtts, true); err != nil {
				return cp, err
			}
			if err := s.prepareSources(&op, &cp, t.ID, body); err != nil {
				return cp, err
			}
			if err := s.stageOperationBody(&op, &cp, t.ID, body); err != nil {
				return cp, err
			}
		case "archive":
			if !hasExisting {
				return cp, fmt.Errorf("%w: archive target not found", ErrInvalid)
			}
			if existing.Status != "active" && existing.Status != "pending_review" {
				return cp, fmt.Errorf("%w: only active documents can be archived", ErrConflict)
			}
			body, err := s.verifyDocumentFile(&existing, false)
			if err != nil {
				return cp, err
			}
			d := existing
			d.Status = "archived"
			d.Version = existing.Version + 1
			d.UpdatedAt = nowStr
			op.DocumentID = existing.ID
			op.Previous = &storedPrevious{Status: existing.Status, UpdatedAt: existing.UpdatedAt}
			op.Final = d
			op.BodyHash = existing.ContentHash
			op.BeforeHash = existing.ContentHash
			op.RevisionOp = "archive"
			op.Reason = po.Reason
			if err := s.stageSnapshotOnly(&op, &cp, t.ID, body); err != nil {
				return cp, err
			}
		case "soft_delete":
			if !hasExisting {
				return cp, fmt.Errorf("%w: delete target not found", ErrInvalid)
			}
			if existing.Status == "deleted" || existing.Status == "updating" {
				return cp, fmt.Errorf("%w: document is %s", ErrConflict, existing.Status)
			}
			body, err := s.verifyDocumentFile(&existing, false)
			if err != nil {
				return cp, err
			}
			d := existing
			oldPrefix := "documents/" + d.ID
			newPrefix := "trash/" + d.ID
			d.Status = "deleted"
			d.Version = existing.Version + 1
			d.UpdatedAt = nowStr
			d.DeletedAt = nowStr
			d.Path = newPrefix + "/document.md"
			d.Sources = rewriteSourcesPrefix(d.Sources, oldPrefix, newPrefix)
			op.DocumentID = existing.ID
			op.Previous = &storedPrevious{Status: existing.Status, UpdatedAt: existing.UpdatedAt}
			op.Final = d
			op.BodyHash = existing.ContentHash
			op.BeforeHash = existing.ContentHash
			op.RevisionOp = "soft_delete"
			op.Reason = po.Reason
			cp.Files = append(cp.Files, commitFileOp{Kind: "move_dir", SrcPath: oldPrefix, DstPath: newPrefix, Stage: "pending"})
			if err := s.stageRevisionForPath(&op, &cp, t.ID, body, newPrefix); err != nil {
				return cp, err
			}
		case "restore":
			if !hasExisting {
				return cp, fmt.Errorf("%w: restore target not found", ErrInvalid)
			}
			if existing.Status != "deleted" {
				return cp, fmt.Errorf("%w: only soft-deleted documents can be restored", ErrConflict)
			}
			body, err := s.verifyDocumentFile(&existing, false)
			if err != nil {
				return cp, err
			}
			oldPrefix := "trash/" + existing.ID
			newPrefix := "documents/" + existing.ID
			d := existing
			d.Status = "active"
			d.Version = existing.Version + 1
			d.UpdatedAt = nowStr
			d.DeletedAt = ""
			d.Path = newPrefix + "/document.md"
			d.Sources = rewriteSourcesPrefix(d.Sources, oldPrefix, newPrefix)
			op.DocumentID = existing.ID
			op.Previous = &storedPrevious{Status: existing.Status, UpdatedAt: existing.UpdatedAt}
			op.Final = d
			op.BodyHash = existing.ContentHash
			op.BeforeHash = existing.ContentHash
			op.RevisionOp = "restore"
			op.Reason = po.Reason
			cp.Files = append(cp.Files, commitFileOp{Kind: "move_dir", SrcPath: oldPrefix, DstPath: newPrefix, Stage: "pending"})
			if err := s.stageRevisionForPath(&op, &cp, t.ID, body, newPrefix); err != nil {
				return cp, err
			}
		default:
			return cp, fmt.Errorf("%w: unsupported operation action %q", ErrInvalid, action)
		}
		if po.RestoreArchived && op.Final.Status == "active" {
			op.Final.Status = "archived"
		}
		op.RevisionID = ids.New("rev")
		op.SnapshotPath = directoryOf(op.Final.Path) + "/revisions/" + fmt.Sprintf("%06d.md", op.Final.Version)
		op.StagedSnapPath = filepath.ToSlash(filepath.Join("tmp", t.ID, "files", fmt.Sprintf("snapshot-%s-%06d.md", op.DocumentID, op.Final.Version)))
		cp.Operations = append(cp.Operations, op)
	}
	if strings.HasPrefix(t.SourceClient, "remote:") && len(usedTaskAtts) != len(taskAtts) {
		return cp, fmt.Errorf("%w: assign every uploaded file to one document via attachment_ids", ErrInvalid)
	}
	return cp, s.validatePrepareLinks(cp)
}

func directoryOf(path string) string {
	i := strings.LastIndex(path, "/")
	if i < 0 {
		return "."
	}
	return path[:i]
}

func (s *Service) validatePrepareLinks(cp commitPlan) error {
	// Resolve links against the final batch, regardless of operation order.
	final := make(map[string]string, len(cp.Operations))
	var replaced []string
	for _, op := range cp.Operations {
		final[op.DocumentID] = op.Final.Status
		if op.Action == "update" || op.Action == "soft_delete" {
			replaced = append(replaced, op.DocumentID)
		}
	}
	for _, op := range cp.Operations {
		switch op.Action {
		case "create", "update", "restore":
			if err := s.validateLinks(&op.Final, final); err != nil {
				return err
			}
		case "soft_delete":
			if !strings.HasPrefix(op.Reason, "撤销自动整理 ") && !strings.HasPrefix(op.Reason, "撤销手动整理 ") {
				continue
			}
			// Updates replace their old links; archived documents keep theirs.
			var dependent bool
			if err := s.store.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM documents d,json_each(d.links_json) l
				WHERE d.status<>'deleted' AND json_extract(l.value,'$.document_id')=?
				AND d.id NOT IN (SELECT value FROM json_each(?)))`,
				op.DocumentID, mustJSON(replaced)).Scan(&dependent); err != nil {
				return err
			}
			if dependent {
				return fmt.Errorf("%w: dependent documents", ErrConflict)
			}
		}
	}
	return nil
}

func validateDocumentMetadata(d *model.Document) error {
	if strings.TrimSpace(d.Title) == "" {
		return fmt.Errorf("%w: title is required", ErrInvalid)
	}
	if len([]rune(d.Title)) > 200 {
		return fmt.Errorf("%w: title is too long", ErrInvalid)
	}
	if strings.TrimSpace(d.Summary) == "" {
		return fmt.Errorf("%w: summary is required", ErrInvalid)
	}
	if len([]rune(d.Summary)) > 1000 {
		return fmt.Errorf("%w: summary is too long", ErrInvalid)
	}
	if !validDocType(d.Type) {
		return fmt.Errorf("%w: invalid document type %q", ErrInvalid, d.Type)
	}
	if !validVisibility(d.Visibility) {
		return fmt.Errorf("%w: invalid visibility %q", ErrInvalid, d.Visibility)
	}
	if d.ValidFrom != "" && d.ValidUntil != "" && d.ValidUntil < d.ValidFrom {
		return fmt.Errorf("%w: valid_until precedes valid_from", ErrInvalid)
	}
	if d.Tags == nil {
		d.Tags = []string{}
	}
	d.Tags = normTags(d.Tags)
	if d.Links == nil {
		d.Links = []model.Link{}
	}
	seen := map[string]bool{}
	for i := range d.Links {
		l := &d.Links[i]
		l.DocumentID = strings.TrimSpace(l.DocumentID)
		l.Relation = strings.TrimSpace(l.Relation)
		if l.DocumentID == "" || l.Relation == "" {
			return fmt.Errorf("%w: each link needs document_id and relation", ErrInvalid)
		}
		if l.DocumentID == d.ID {
			return fmt.Errorf("%w: document cannot link to itself", ErrInvalid)
		}
		key := l.DocumentID + "\x00" + l.Relation
		if seen[key] {
			return fmt.Errorf("%w: duplicate document link", ErrInvalid)
		}
		seen[key] = true
	}
	if d.Sources == nil {
		d.Sources = []model.Source{}
	}
	if d.Applicability == nil {
		d.Applicability = map[string]any{}
	}
	return nil
}

func (s *Service) validateLinks(d *model.Document, final map[string]string) error {
	for _, l := range d.Links {
		if status, changed := final[l.DocumentID]; changed {
			if status == "deleted" {
				return fmt.Errorf("%w: link target %s is deleted by this plan", ErrInvalid, l.DocumentID)
			}
			continue
		}
		target, err := queryOneDocument(s.store.DB, `SELECT `+documentCols+` FROM documents WHERE id=?`, l.DocumentID)
		if err != nil {
			return fmt.Errorf("%w: link target %s not found", ErrInvalid, l.DocumentID)
		}
		if target.Status == "deleted" || target.Status == "updating" {
			return fmt.Errorf("%w: link target %s is not available", ErrInvalid, l.DocumentID)
		}
	}
	return nil
}

func (s *Service) stageOperationBody(op *commitOperation, cp *commitPlan, taskID, body string) error {
	// Stage snapshot and, for create/update that may change body, document.md.
	op.StagedBodyPath, op.BodyHash, _ = s.stageFile(taskID, "body-"+op.DocumentID+".md", []byte(body))
	// stageFile uses the existing snapshot naming for snapshots separately.
	snapPath := filepath.ToSlash(filepath.Join("tmp", taskID, "files", fmt.Sprintf("snapshot-%s-%06d.md", op.DocumentID, op.Final.Version)))
	snapAbs, _ := s.safeDataPath(snapPath)
	if err := atomicWriteFile(snapAbs, []byte(body), 0o600); err != nil {
		return err
	}
	op.StagedSnapPath = snapPath
	op.Final.ContentHash = op.BodyHash
	op.SnapshotPath = directoryOf(op.Final.Path) + "/revisions/" + fmt.Sprintf("%06d.md", op.Final.Version)
	cp.Files = append(cp.Files,
		commitFileOp{Kind: "write_file", StagedPath: op.StagedBodyPath, TargetPath: op.Final.Path, ExpectedHash: op.BodyHash, Stage: "pending"},
		commitFileOp{Kind: "write_file", StagedPath: op.StagedSnapPath, TargetPath: op.SnapshotPath, ExpectedHash: op.BodyHash, Stage: "pending"},
	)
	// Evidence/source files were staged in prepareSources and appended as file ops.
	return nil
}

func (s *Service) stageSnapshotOnly(op *commitOperation, cp *commitPlan, taskID, body string) error {
	snapPath := filepath.ToSlash(filepath.Join("tmp", taskID, "files", fmt.Sprintf("snapshot-%s-%06d.md", op.DocumentID, op.Final.Version)))
	snapAbs, err := s.safeDataPath(snapPath)
	if err != nil {
		return err
	}
	if err := atomicWriteFile(snapAbs, []byte(body), 0o600); err != nil {
		return err
	}
	op.StagedSnapPath = snapPath
	op.SnapshotPath = directoryOf(op.Final.Path) + "/revisions/" + fmt.Sprintf("%06d.md", op.Final.Version)
	cp.Files = append(cp.Files, commitFileOp{Kind: "write_file", StagedPath: op.StagedSnapPath, TargetPath: op.SnapshotPath, ExpectedHash: op.BodyHash, Stage: "pending"})
	return nil
}

func (s *Service) stageRevisionForPath(op *commitOperation, cp *commitPlan, taskID, body, docDir string) error {
	snapPath := filepath.ToSlash(filepath.Join("tmp", taskID, "files", fmt.Sprintf("snapshot-%s-%06d.md", op.DocumentID, op.Final.Version)))
	snapAbs, err := s.safeDataPath(snapPath)
	if err != nil {
		return err
	}
	if err := atomicWriteFile(snapAbs, []byte(body), 0o600); err != nil {
		return err
	}
	op.StagedSnapPath = snapPath
	op.SnapshotPath = docDir + "/revisions/" + fmt.Sprintf("%06d.md", op.Final.Version)
	cp.Files = append(cp.Files, commitFileOp{Kind: "write_file", StagedPath: op.StagedSnapPath, TargetPath: op.SnapshotPath, ExpectedHash: op.BodyHash, Stage: "pending"})
	return nil
}

func (s *Service) prepareAttachments(op *commitOperation, cp *commitPlan, taskID string, attIDs []string, taskAtts map[string]model.TaskAttachment, used map[string]bool, keepExisting bool) error {
	seen := map[string]bool{}
	for _, id := range attIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ta, ok := taskAtts[id]
		if !ok {
			return fmt.Errorf("%w: task attachment %s not found", ErrInvalid, id)
		}
		if used[id] {
			return fmt.Errorf("%w: task attachment %s attached to multiple documents。create 省略 attachment_ids 会接收全部附件；请逐篇指定互不重复的 attachment_ids，不接收的填 []", ErrInvalid, id)
		}
		used[id] = true
		srcAbs, err := s.safeDataPath(ta.StagedPath)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(srcAbs)
		if err != nil {
			return fmt.Errorf("%w: staged attachment missing", ErrInvalid)
		}
		if sha256Hex(data) != ta.ContentHash {
			return fmt.Errorf("%w: staged attachment hash mismatch", ErrInvalid)
		}
		attID := ids.New("att")
		ext := sanitizeExt(ta.OriginalName, ta.MediaType)
		base := "documents/" + op.DocumentID
		targetRel := filepath.ToSlash(filepath.Join(base, "attachments", attID+ext))
		stagedRel, hash, err := s.stageAttachmentFile(taskID, "att-"+attID+ext, data)
		if err != nil {
			return err
		}
		att := model.Attachment{
			ID: attID, DocumentID: op.DocumentID, RelativePath: targetRel, OriginalName: ta.OriginalName,
			MediaType: ta.MediaType, SizeBytes: int64(len(data)), ContentHash: hash, CreatedAt: now(),
			ExtractionStatus: "unsupported",
		}
		// Plain-text extraction keeps original and derived text separate.
		if isTextExtractable(ta.MediaType, ta.OriginalName) && utf8.Valid(data) {
			text := string(data)
			if ContainsLikelySecret(text) {
				return fmt.Errorf("%w: text attachment appears to contain credentials", ErrInvalid)
			}
			textRel := filepath.ToSlash(filepath.Join(base, "attachments", attID+".txt"))
			textStaged, textHash, err := s.stageAttachmentFile(taskID, "att-text-"+attID+".txt", []byte(text))
			if err != nil {
				return err
			}
			att.ExtractionStatus = "available"
			att.ExtractedTextPath = textRel
			att.ExtractionHash = textHash
			cp.Files = append(cp.Files, commitFileOp{Kind: "write_file", StagedPath: textStaged, TargetPath: textRel, ExpectedHash: textHash, Stage: "pending"})
		}
		cp.Files = append(cp.Files, commitFileOp{Kind: "write_file", StagedPath: stagedRel, TargetPath: targetRel, ExpectedHash: hash, Stage: "pending"})
		op.NewAttachments = append(op.NewAttachments, att)
	}
	return nil
}

func (s *Service) stageAttachmentFile(taskID, name string, data []byte) (string, string, error) {
	rel := filepath.ToSlash(filepath.Join("tmp", taskID, "files", name))
	abs, err := s.safeDataPath(rel)
	if err != nil {
		return "", "", err
	}
	if err := atomicWriteFile(abs, data, 0o600); err != nil {
		return "", "", err
	}
	return rel, sha256Hex(data), nil
}

func isTextExtractable(mediaType, name string) bool {
	mt := strings.ToLower(mediaType)
	if strings.HasPrefix(mt, "text/") || mt == "application/json" || strings.HasSuffix(mt, "+json") || mt == "application/xml" || strings.HasSuffix(mt, "+xml") {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".txt", ".csv", ".json", ".xml", ".yaml", ".yml", ".log", ".tsv":
		return true
	}
	return false
}

func (s *Service) prepareSources(op *commitOperation, cp *commitPlan, taskID, body string) error {
	base := "documents/" + op.DocumentID
	for i := range op.Final.Sources {
		src := &op.Final.Sources[i]
		src.ID = strings.TrimSpace(src.ID)
		if strings.ContainsAny(src.ID, `/\`) || src.ID == "." || src.ID == ".." {
			return fmt.Errorf("%w: invalid source identifier", ErrInvalid)
		}
		if src.ID == "" {
			src.ID = ids.New("src")
		}
		if strings.TrimSpace(src.Kind) == "" {
			return fmt.Errorf("%w: source kind is required", ErrInvalid)
		}
		if src.CapturedAt == "" {
			src.CapturedAt = now()
		} else {
			tv, err := normTimestamp(src.CapturedAt)
			if err != nil {
				return err
			}
			src.CapturedAt = tv
		}
		if src.MaterialDate != "" {
			dv, err := normDate(src.MaterialDate)
			if err != nil {
				return err
			}
			src.MaterialDate = dv
		}
		src.Excerpt = sanitizeEvidence(src.Excerpt)
		if strings.TrimSpace(src.SnapshotContent) != "" {
			content := sanitizeEvidence(src.SnapshotContent)
			rel := filepath.ToSlash(filepath.Join(base, "evidence", src.ID+".md"))
			staged, hash, err := s.stageFile(taskID, "evidence-"+src.ID+".md", []byte(content))
			if err != nil {
				return err
			}
			src.SnapshotPath = rel
			src.ContentHash = hash
			cp.Files = append(cp.Files, commitFileOp{Kind: "write_file", StagedPath: staged, TargetPath: rel, ExpectedHash: hash, Stage: "pending"})
		} else if src.SnapshotPath != "" {
			if !strings.HasPrefix(src.SnapshotPath, base+"/") {
				return fmt.Errorf("%w: source snapshot_path must be inside document directory", ErrInvalid)
			}
			abs, err := s.safeDataPath(src.SnapshotPath)
			if err != nil {
				return err
			}
			if _, err := os.Stat(abs); err != nil {
				return fmt.Errorf("%w: source snapshot does not exist", ErrInvalid)
			}
			if src.ContentHash == "" {
				h, err := sha256File(abs)
				if err != nil {
					return err
				}
				src.ContentHash = h
			}
		}
		src.SnapshotContent = ""
	}
	return nil
}

func rewriteSourcesPrefix(sources []model.Source, oldPrefix, newPrefix string) []model.Source {
	out := make([]model.Source, len(sources))
	copy(out, sources)
	for i := range out {
		if strings.HasPrefix(out[i].SnapshotPath, oldPrefix+"/") {
			out[i].SnapshotPath = newPrefix + strings.TrimPrefix(out[i].SnapshotPath, oldPrefix)
		}
	}
	return out
}

func (s *Service) publishFileOps(ctx context.Context, taskID string, cp *commitPlan) error {
	logger := logging.FromContext(logging.WithTaskID(ctx, taskID), "service.commit")
	for i := range cp.Files {
		op := &cp.Files[i]
		if op.Stage == "published" {
			continue
		}
		var err error
		switch op.Kind {
		case "move_dir":
			err = s.publishMoveDir(op)
		case "write_file":
			err = s.publishWriteFile(op)
		default:
			err = fmt.Errorf("unknown file operation kind %q", op.Kind)
		}
		if err != nil {
			return fmt.Errorf("task %s file operation %d: %w", taskID, i, err)
		}
		op.Stage = "published"
		b, _ := json.Marshal(cp.Files)
		if _, dbErr := s.store.DB.Exec(`UPDATE memory_tasks SET file_operations_json=?, updated_at=? WHERE id=?`, string(b), now(), taskID); dbErr != nil {
			return dbErr
		}
		logger.Debug("file operation published", "event", "file_operation_published", "index", i, "kind", op.Kind)
	}
	return nil
}

func (s *Service) publishWriteFile(op *commitFileOp) error {
	targetAbs, err := s.safeDataPath(op.TargetPath)
	if err != nil {
		return err
	}
	if fileExists(targetAbs) {
		h, err := sha256File(targetAbs)
		if err == nil && h == op.ExpectedHash {
			return nil
		}
	}
	stagedAbs, err := s.safeDataPath(op.StagedPath)
	if err != nil {
		return err
	}
	h, err := sha256File(stagedAbs)
	if err != nil {
		return fmt.Errorf("staged file unavailable: %w", err)
	}
	if h != op.ExpectedHash {
		return fmt.Errorf("staged file hash mismatch")
	}
	if err := os.MkdirAll(filepath.Dir(targetAbs), 0o700); err != nil {
		return err
	}
	return os.Rename(stagedAbs, targetAbs)
}

func (s *Service) publishMoveDir(op *commitFileOp) error {
	srcAbs, err := s.safeDataPath(op.SrcPath)
	if err != nil {
		return err
	}
	dstAbs, err := s.safeDataPath(op.DstPath)
	if err != nil {
		return err
	}
	srcExists := fileExists(srcAbs)
	dstExists := fileExists(dstAbs)
	if !srcExists && dstExists {
		return nil
	}
	if !srcExists && !dstExists {
		return fmt.Errorf("source directory missing")
	}
	if dstExists {
		return fmt.Errorf("destination directory already exists")
	}
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0o700); err != nil {
		return err
	}
	return os.Rename(srcAbs, dstAbs)
}

func (s *Service) finalizeCommit(ctx context.Context, taskID string, cp *commitPlan) error {
	logger := logging.FromContext(logging.WithTaskID(ctx, taskID), "service.commit")
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowStr := now()
	var task model.Task
	task, err = queryOneTask(tx, `SELECT `+taskCols+` FROM memory_tasks WHERE id=?`, taskID)
	if err != nil {
		return err
	}
	if task.Status != "committing" {
		return fmt.Errorf("%w: task is %s", ErrConflict, task.Status)
	}
	var resultDocs []string
	actor := "memory-manager"
	if task.LeaseOwner == adminOwner {
		actor = adminOwner
	}
	for i := range cp.Operations {
		op := &cp.Operations[i]
		d := op.Final
		d.UpdatedAt = nowStr
		if d.Applicability == nil {
			d.Applicability = map[string]any{}
		}
		if d.Tags == nil {
			d.Tags = []string{}
		}
		if d.Links == nil {
			d.Links = []model.Link{}
		}
		if d.Sources == nil {
			d.Sources = []model.Source{}
		}
		// Existing source snapshot paths may have moved with the document.
		if op.Previous != nil {
			oldPrefix, newPrefix := pathPrefixesForMove(op)
			if oldPrefix != "" && newPrefix != "" && oldPrefix != newPrefix {
				if err := rewriteDocumentPathsTx(tx, op.DocumentID, oldPrefix, newPrefix); err != nil {
					return err
				}
			}
		}
		body, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(d.Path)))
		if err != nil {
			return fmt.Errorf("read finalized document %s: %w", d.ID, err)
		}
		d.CharCount = utf8.RuneCount(body)
		if _, err := tx.Exec(`UPDATE documents SET path=?,title=?,summary=?,type=?,tags_json=?,links_json=?,sources_json=?,visibility=?,status=?,content_hash=?,char_count=?,version=?,updated_at=?,verified_at=?,applicability_json=?,valid_from=?,valid_until=?,deleted_at=? WHERE id=?`,
			d.Path, d.Title, d.Summary, d.Type, mustJSON(d.Tags), mustJSON(d.Links), mustJSON(d.Sources), d.Visibility, d.Status,
			d.ContentHash, d.CharCount, d.Version, nowStr, nullString(d.VerifiedAt), mustJSON(d.Applicability), nullString(d.ValidFrom), nullString(d.ValidUntil), nullString(d.DeletedAt), d.ID); err != nil {
			return err
		}
		for _, a := range op.NewAttachments {
			a.CreatedAt = nowStr
			if _, err := tx.Exec(`INSERT INTO attachments(id,document_id,relative_path,original_name,media_type,size_bytes,content_hash,extraction_status,extracted_text_path,extraction_hash,created_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?)`, a.ID, a.DocumentID, a.RelativePath, a.OriginalName, nullString(a.MediaType), a.SizeBytes, a.ContentHash,
				a.ExtractionStatus, nullString(a.ExtractedTextPath), nullString(a.ExtractionHash), nowStr); err != nil {
				return err
			}
		}
		var baseVersion any
		if op.Previous != nil {
			baseVersion = d.Version - 1
		}
		meta, _ := json.Marshal(d)
		if _, err := tx.Exec(`INSERT INTO revisions(id,document_id,base_version,new_version,operation,reason,source_task_id,before_hash,after_hash,snapshot_path,metadata_json,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, op.RevisionID, d.ID, baseVersion, d.Version, op.RevisionOp, nullString(op.Reason), taskID,
			nullString(op.BeforeHash), d.ContentHash, op.SnapshotPath, string(meta), nowStr); err != nil {
			return err
		}
		if err := s.Audit(tx, "agent", actor, "document_"+op.RevisionOp, "document", d.ID, taskID, map[string]any{"version": d.Version, "status": d.Status}); err != nil {
			return err
		}
		atts, err := listAttachmentsTx(tx, d.ID)
		if err != nil {
			return err
		}
		if err := s.indexDocumentCurrent(tx, d, string(body), atts); err != nil {
			return err
		}
		if snap, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(op.SnapshotPath))); err == nil {
			rev := model.Revision{ID: op.RevisionID, DocumentID: d.ID, NewVersion: d.Version}
			if err := s.indexRevisionFTS(tx, rev, d, string(snap)); err != nil {
				return err
			}
		}
		resultDocs = append(resultDocs, d.ID)
	}
	if resultDocs == nil {
		resultDocs = []string{}
	}
	if cp.Summary == "" {
		cp.Summary = "已整理提交"
	}
	if _, err := tx.Exec(`UPDATE memory_tasks SET status='completed', result_documents_json=?, result_summary=?, result_uncertainties_json=?, plan_json=NULL, lease_owner=NULL, lease_until=NULL, error=NULL, updated_at=? WHERE id=?`,
		mustJSON(resultDocs), cp.Summary, mustJSON(cp.Uncertainties), nowStr, taskID); err != nil {
		return err
	}
	if err := s.deleteTaskFTS(tx, taskID); err != nil {
		return err
	}
	for _, op := range cp.Operations {
		if op.Action == "soft_delete" {
			if err := excludeDocument(tx, op.DocumentID); err != nil {
				return err
			}
		}
	}
	if err := s.finishRange(tx, taskID); err != nil {
		return err
	}
	if err := s.Audit(tx, "agent", actor, "task_completed", "task", taskID, taskID, map[string]any{"documents": resultDocs}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, op := range cp.Operations {
		logger.Info("document committed", "event", "document_committed", "document_id", op.DocumentID,
			"operation", op.RevisionOp, "version", op.Final.Version, "status", op.Final.Status, "revision_id", op.RevisionID)
	}
	return nil
}

func pathPrefixesForMove(op *commitOperation) (string, string) {
	switch op.RevisionOp {
	case "soft_delete":
		return "documents/" + op.DocumentID, "trash/" + op.DocumentID
	case "restore":
		return "trash/" + op.DocumentID, "documents/" + op.DocumentID
	}
	return "", ""
}

func rewriteDocumentPathsTx(tx DBTX, docID, oldPrefix, newPrefix string) error {
	oldSlash := oldPrefix + "/"
	newSlash := newPrefix + "/"
	n := len(oldSlash)
	if _, err := tx.Exec(`UPDATE attachments SET
		relative_path = CASE WHEN substr(relative_path,1,?)=? THEN ? || substr(relative_path,?) ELSE relative_path END,
		extracted_text_path = CASE WHEN extracted_text_path IS NOT NULL AND substr(extracted_text_path,1,?)=? THEN ? || substr(extracted_text_path,?) ELSE extracted_text_path END
		WHERE document_id=?`, n, oldSlash, newSlash, n+1, n, oldSlash, newSlash, n+1, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE revisions SET snapshot_path = CASE WHEN substr(snapshot_path,1,?)=? THEN ? || substr(snapshot_path,?) ELSE snapshot_path END WHERE document_id=?`,
		n, oldSlash, newSlash, n+1, docID); err != nil {
		return err
	}
	row := tx.QueryRow(`SELECT sources_json FROM documents WHERE id=?`, docID)
	var raw string
	if err := row.Scan(&raw); err == nil {
		var srcs []model.Source
		if json.Unmarshal([]byte(raw), &srcs) == nil {
			srcs = rewriteSourcesPrefix(srcs, oldPrefix, newPrefix)
			if _, err := tx.Exec(`UPDATE documents SET sources_json=? WHERE id=?`, mustJSON(srcs), docID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) recoverCommittingTasks(ctx context.Context) error {
	logger := logging.FromContext(ctx, "service.commit")
	tasks, err := listTasksTx(s.store.DB, `SELECT `+taskCols+` FROM memory_tasks WHERE status='committing' ORDER BY created_at`)
	if err != nil {
		return err
	}
	if len(tasks) > 0 {
		logger.Info("recovering committing tasks", "event", "commit_recovery_started", "task_count", len(tasks))
	}
	for _, t := range tasks {
		tlog := logging.FromContext(logging.WithTaskID(ctx, t.ID), "service.commit")
		if len(t.PlanJSON) == 0 {
			tlog.Warn("commit recovery failed", "event", "commit_recovery_failed", "reason", "missing_plan")
			_ = s.failCommittingTask(ctx, t.ID, "missing commit plan", false)
			continue
		}
		var cp commitPlan
		if err := json.Unmarshal(t.PlanJSON, &cp); err != nil {
			tlog.Warn("commit recovery failed", "event", "commit_recovery_failed", "reason", "invalid_plan")
			_ = s.failCommittingTask(ctx, t.ID, "invalid commit plan", false)
			continue
		}
		// Restore persisted file-operation stages from task row.
		if len(t.FileOperations) > 0 {
			var files []commitFileOp
			if json.Unmarshal([]byte(mustJSONFromRaw(t.FileOperations)), &files) == nil {
				cp.Files = files
			}
		}
		// Check whether every file is already published or can be published now.
		if err := s.publishFileOps(ctx, t.ID, &cp); err != nil {
			anyPublished := false
			for _, f := range cp.Files {
				if f.Stage == "published" {
					anyPublished = true
					break
				}
			}
			tlog.Error("commit recovery file publish failed", "event", "commit_recovery_failed", "stage", "publish", "error_kind", ErrorKind(err))
			_ = s.failCommittingTask(ctx, t.ID, "recovery failed: "+err.Error(), anyPublished)
			continue
		}
		if err := s.finalizeCommit(ctx, t.ID, &cp); err != nil {
			tlog.Error("commit recovery finalize failed", "event", "commit_recovery_failed", "stage", "finalize", "error_kind", ErrorKind(err))
			_ = s.failCommittingTask(ctx, t.ID, "finalize recovery failed: "+err.Error(), true)
			continue
		}
		s.cleanupTaskWorkspace(t.ID)
		tlog.Info("commit recovery completed", "event", "commit_recovery_completed")
	}
	return nil
}

func mustJSONFromRaw(raw []json.RawMessage) []byte {
	b, _ := json.Marshal(raw)
	return b
}

func (s *Service) failCommittingTask(ctx context.Context, taskID, message string, keepHidden bool) error {
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t, err := queryOneTask(tx, `SELECT `+taskCols+` FROM memory_tasks WHERE id=?`, taskID)
	if err != nil {
		return err
	}
	if !keepHidden && len(t.PlanJSON) > 0 {
		var cp commitPlan
		if json.Unmarshal(t.PlanJSON, &cp) == nil {
			for _, op := range cp.Operations {
				if op.Previous != nil {
					_, _ = tx.Exec(`UPDATE documents SET status=?, updated_at=? WHERE id=? AND status='updating'`, op.Previous.Status, op.Previous.UpdatedAt, op.DocumentID)
				} else {
					_, _ = tx.Exec(`DELETE FROM documents WHERE id=? AND status='updating'`, op.DocumentID)
				}
			}
		}
	}
	status := "failed"
	clearPlan := true
	if keepHidden {
		// Keep the commit plan and the committing state so startup recovery can
		// retry an interrupted publish/finalize operation. The task has no lease
		// while it is waiting for recovery and remains hidden from reads.
		status = "committing"
		clearPlan = false
	}
	planClause := "plan_json=NULL"
	if !clearPlan {
		planClause = "plan_json=plan_json"
	}
	if _, err := tx.Exec(`UPDATE memory_tasks SET status=?, error=?, lease_owner=NULL, lease_until=NULL, `+planClause+`, updated_at=? WHERE id=?`,
		status, message, now(), taskID); err != nil {
		return err
	}
	_ = s.deleteTaskFTS(tx, taskID)
	_ = s.Audit(tx, "service", "owner", "task_recovery_failed", "task", taskID, taskID, map[string]any{"reason": message, "kept_hidden": keepHidden})
	if err := tx.Commit(); err != nil {
		return err
	}
	if !keepHidden {
		s.cleanupTaskWorkspace(taskID)
	}
	logging.FromContext(logging.WithTaskID(ctx, taskID), "service.commit").Warn("commit task failed", "event", "commit_task_failed", "kept_hidden", keepHidden, "recoverable", keepHidden)
	return nil
}

var _ = sql.ErrNoRows
var _ = errors.Is
var _ = context.Background
