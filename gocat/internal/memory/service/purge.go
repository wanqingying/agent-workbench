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

	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
)

const purgeMarkerKey = "purge/tombstones.json"

type purgeMarker struct {
	DocumentID   string `json:"document_id"`
	PurgedAt     string `json:"purged_at"`
	PurgeEventID string `json:"purge_event_id"`
}

type purgeMarkerFile struct {
	Version   int           `json:"version"`
	UpdatedAt string        `json:"updated_at"`
	Markers   []purgeMarker `json:"markers"`
}

func (s *Service) localPurgeMarkerPath() string {
	return filepath.Join(s.cfg.DataDir, "config", "purge-markers.json")
}

func (s *Service) syncPurgeMarkersLocked(ctx context.Context) error {
	rows, err := s.store.DB.Query(`SELECT document_id,purged_at,purge_event_id FROM purge_tombstones ORDER BY purged_at,document_id`)
	if err != nil {
		return err
	}
	pf := purgeMarkerFile{Version: 1, UpdatedAt: now(), Markers: []purgeMarker{}}
	for rows.Next() {
		var m purgeMarker
		if err := rows.Scan(&m.DocumentID, &m.PurgedAt, &m.PurgeEventID); err != nil {
			rows.Close()
			return err
		}
		pf.Markers = append(pf.Markers, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	data, err := json.MarshalIndent(pf, "", "  ")
	if err != nil {
		return err
	}
	if s.objects != nil {
		if err := putVerified(ctx, s.objects, purgeMarkerKey, data, "application/json"); err != nil {
			return fmt.Errorf("sync purge markers: %w", err)
		}
		logging.FromContext(ctx, "service.purge").Debug("purge markers synced", "event", "purge_markers_synced", "store", "r2_s3", "count", len(pf.Markers))
		return nil
	}
	p := s.localPurgeMarkerPath()
	if err := atomicWriteFile(p, data, 0o600); err != nil {
		return err
	}
	got, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	if sha256Hex(got) != sha256Hex(data) {
		return fmt.Errorf("verify local purge markers: hash mismatch")
	}
	logging.FromContext(ctx, "service.purge").Debug("purge markers synced", "event", "purge_markers_synced", "store", "local_file", "count", len(pf.Markers))
	return nil
}

func (s *Service) preparePurgeLocked(docID, actor string) (string, error) {
	tx, err := s.store.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var existingStatus string
	var existingEvent string
	err = tx.QueryRow(`SELECT status FROM purge_tombstones WHERE document_id=?`, docID).Scan(&existingStatus)
	_ = tx.QueryRow(`SELECT purge_event_id FROM purge_tombstones WHERE document_id=?`, docID).Scan(&existingEvent)
	if existingStatus == "completed" {
		var count int
		_ = tx.QueryRow(`SELECT count(*) FROM documents WHERE id=?`, docID).Scan(&count)
		if count == 0 {
			return existingEvent, nil
		}
	}
	if _, err := queryOneDocument(tx, `SELECT `+documentCols+` FROM documents WHERE id=?`, docID); err != nil {
		if errors.Is(err, ErrNotFound) && existingStatus != "" {
			// A pending deletion may have removed files/rows before crashing;
			// continue completing the tombstone.
		} else {
			return "", err
		}
	}
	eventID := ids.New("aud")
	nowStr := now()
	if _, err := tx.Exec(`UPDATE documents SET status='updating', updated_at=? WHERE id=?`, nowStr, docID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='document' AND document_id=?`, docID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO purge_tombstones(document_id,purged_at,purge_event_id,status) VALUES(?,?,?,'pending')
		ON CONFLICT(document_id) DO UPDATE SET purged_at=excluded.purged_at, purge_event_id=excluded.purge_event_id, status='pending'`,
		docID, nowStr, eventID); err != nil {
		return "", err
	}
	if err := s.AuditWithID(tx, eventID, actor, "owner", "document_purge_requested", "document", docID, "", map[string]any{}); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return eventID, nil
}

// PurgeDocument permanently deletes one document. The caller must be the
// active memory-worker task, and that task's original user text must contain
// an explicit irreversible-deletion request; the model-supplied confirmed
// boolean alone is not sufficient authorization.
func (s *Service) PurgeDocument(ctx context.Context, taskID, docID, actor string, confirmed bool) error {
	logger := logging.FromContext(logging.WithDocumentID(logging.WithTaskID(ctx, taskID), docID), "service.purge")
	if !confirmed {
		logger.Warn("permanent purge denied", "event", "document_purge_denied", "reason", "confirmation_required")
		return fmt.Errorf("%w: explicit user confirmation is required for permanent deletion", ErrForbidden)
	}
	if strings.TrimSpace(taskID) == "" {
		logger.Warn("permanent purge denied", "event", "document_purge_denied", "reason", "missing_task_id")
		return fmt.Errorf("%w: task_id is required for permanent deletion", ErrForbidden)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if actor == "" {
		actor = "memory-manager"
	}
	task, err := queryOneTask(s.store.DB, `SELECT `+taskCols+` FROM memory_tasks WHERE id=?`, taskID)
	if err != nil {
		logger.Warn("permanent purge denied", "event", "document_purge_denied", "reason", "task_not_found")
		return fmt.Errorf("%w: purge task not found", ErrForbidden)
	}
	if task.Kind != "submit" || task.Status != "running" || task.LeaseOwner != WorkerOwner {
		logger.Warn("permanent purge denied", "event", "document_purge_denied", "reason", "task_not_active")
		return fmt.Errorf("%w: purge requires an active memory-worker task", ErrForbidden)
	}
	if !HasExplicitPurgeIntent(task.Content) {
		logger.Warn("permanent purge denied", "event", "document_purge_denied", "reason", "explicit_user_intent_missing")
		return fmt.Errorf("%w: the user's original words do not explicitly request irreversible deletion", ErrForbidden)
	}
	logger.Info("permanent purge started", "event", "document_purge_started", "actor", actor)
	if _, err := s.preparePurgeLocked(docID, actor); err != nil {
		logger.Error("permanent purge preparation failed", "event", "document_purge_failed", "stage", "prepare", "error_kind", ErrorKind(err))
		return err
	}
	if err := s.syncPurgeMarkersLocked(ctx); err != nil {
		logger.Error("permanent purge marker sync failed", "event", "document_purge_failed", "stage", "marker_sync", "error_kind", ErrorKind(err))
		return err
	}
	if err := s.completePurgeLocked(ctx, docID, taskID); err != nil {
		logger.Error("permanent purge failed", "event", "document_purge_failed", "stage", "complete", "error_kind", ErrorKind(err))
		return err
	}
	logger.Info("permanent purge completed", "event", "document_purge_completed", "actor", actor)
	return nil
}

func (s *Service) completePurgeLocked(ctx context.Context, docID, keepTaskID string) error {
	// Remove online document directories before clearing database rows.
	for _, rel := range []string{"documents/" + docID, "trash/" + docID} {
		abs, err := s.safeDataPath(rel)
		if err != nil {
			return err
		}
		if err := removeIfExists(abs); err != nil {
			return err
		}
	}
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Find and scrub tasks referencing this document.
	if err := excludeDocument(tx, docID); err != nil {
		return err
	}
	taskSet := map[string]bool{}
	if keepTaskID != "" {
		taskSet[keepTaskID] = true
	}
	sourceRows, err := tx.Query(`SELECT DISTINCT source_task_id FROM revisions WHERE document_id=? AND source_task_id IS NOT NULL AND source_task_id<>''`, docID)
	if err == nil {
		for sourceRows.Next() {
			var id string
			if sourceRows.Scan(&id) == nil {
				taskSet[id] = true
			}
		}
		sourceRows.Close()
	}
	taskRows, err := tx.Query(`SELECT id, status FROM memory_tasks
		WHERE target_document_id=?
		   OR EXISTS (SELECT 1 FROM json_each(result_documents_json) WHERE json_each.value=?)
		   OR (plan_json IS NOT NULL AND instr(plan_json, ?) > 0)
		   OR (file_operations_json IS NOT NULL AND instr(file_operations_json, ?) > 0)`,
		docID, docID, docID, docID)
	if err == nil {
		for taskRows.Next() {
			var id, status string
			if taskRows.Scan(&id, &status) == nil {
				taskSet[id] = true
			}
		}
		taskRows.Close()
	}
	var taskIDs []string
	for id := range taskSet {
		taskIDs = append(taskIDs, id)
		var status, rawResults string
		if err := tx.QueryRow(`SELECT status, COALESCE(result_documents_json,'[]') FROM memory_tasks WHERE id=?`, id).Scan(&status, &rawResults); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return err
		}
		var resultDocs []string
		_ = json.Unmarshal([]byte(rawResults), &resultDocs)
		keptResults := make([]string, 0, len(resultDocs))
		for _, rid := range resultDocs {
			if rid != docID {
				keptResults = append(keptResults, rid)
			}
		}
		if _, err := tx.Exec(`UPDATE memory_tasks SET content=NULL, hint=NULL, context_text='', source_session_id=NULL, source_message_id=NULL,
			source_boundary=NULL, attachments_json='[]', result_documents_json=?, result_summary=NULL,
			result_uncertainties_json='[]', updated_at=? WHERE id=?`,
			mustJSON(keptResults), now(), id); err != nil {
			return err
		}
		if status == "queued" || status == "running" || status == "waiting_for_source" || status == "committing" {
			if id == keepTaskID {
				// The memory-manager is still running this task and will mark
				// it completed after reporting the purge result.
				continue
			}
			if _, err := tx.Exec(`UPDATE memory_tasks SET status='cancelled', error='document permanently purged', lease_owner=NULL, lease_until=NULL, file_operations_json='[]', plan_json=NULL, updated_at=? WHERE id=?`, now(), id); err != nil {
				return err
			}
		}
		if err := s.deleteTaskFTS(tx, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM memory_fts WHERE document_id=?`, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM attachments WHERE document_id=?`, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM revisions WHERE document_id=?`, docID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM documents WHERE id=?`, docID); err != nil {
		return err
	}
	// Remove links from other documents that pointed at the purged document,
	// recording a normal revision for each metadata change instead of silently
	// mutating links_json in place.
	rows, err := tx.Query(`SELECT `+documentCols+` FROM documents WHERE links_json LIKE ?`, "%"+docID+"%")
	if err != nil {
		return err
	}
	type linkUpdate struct {
		doc   model.Document
		links []model.Link
	}
	var updates []linkUpdate
	for rows.Next() {
		d, err := scanDocumentRow(rows)
		if err != nil {
			rows.Close()
			return err
		}
		var kept []model.Link
		changed := false
		for _, l := range d.Links {
			if l.DocumentID == docID {
				changed = true
				continue
			}
			kept = append(kept, l)
		}
		if kept == nil {
			kept = []model.Link{}
		}
		if changed {
			updates = append(updates, linkUpdate{doc: d, links: kept})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	nowStr := now()
	for _, u := range updates {
		bodyAbs, err := s.safeDataPath(u.doc.Path)
		if err != nil {
			return err
		}
		body, err := os.ReadFile(bodyAbs)
		if err != nil {
			return fmt.Errorf("read document %s while cleaning purged link: %w", u.doc.ID, err)
		}
		d := u.doc
		d.Links = u.links
		d.Version = u.doc.Version + 1
		d.UpdatedAt = nowStr
		revID := ids.New("rev")
		snapshotRel := directoryOf(d.Path) + "/revisions/" + fmt.Sprintf("%06d.md", d.Version)
		snapshotAbs, err := s.safeDataPath(snapshotRel)
		if err != nil {
			return err
		}
		if err := atomicWriteFile(snapshotAbs, body, 0o600); err != nil {
			return err
		}
		meta, _ := json.Marshal(d)
		if _, err := tx.Exec(`INSERT INTO revisions(id,document_id,base_version,new_version,operation,reason,source_task_id,before_hash,after_hash,snapshot_path,metadata_json,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			revID, d.ID, u.doc.Version, d.Version, "purge_link_cleanup", "referenced document permanently purged", nil,
			nullString(u.doc.ContentHash), d.ContentHash, snapshotRel, string(meta), nowStr); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE documents SET links_json=?,version=?,updated_at=? WHERE id=?`, mustJSON(d.Links), d.Version, nowStr, d.ID); err != nil {
			return err
		}
		if err := s.Audit(tx, "service", "owner", "document_purge_link_cleanup", "document", d.ID, "", map[string]any{"version": d.Version, "removed_document_id": docID}); err != nil {
			return err
		}
		atts, err := listAttachmentsTx(tx, d.ID)
		if err != nil {
			return err
		}
		if err := s.indexDocumentCurrent(tx, d, string(body), atts); err != nil {
			return err
		}
		rev := model.Revision{ID: revID, DocumentID: d.ID, NewVersion: d.Version}
		if err := s.indexRevisionFTS(tx, rev, d, string(body)); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE purge_tombstones SET status='completed' WHERE document_id=?`, docID); err != nil {
		return err
	}
	if err := s.Audit(tx, "service", "owner", "document_purged", "document", docID, "", map[string]any{}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, id := range taskIDs {
		s.removeTaskInbox(id)
		_ = os.RemoveAll(filepath.Join(s.cfg.DataDir, "tmp", id))
	}
	logging.FromContext(ctx, "service.purge").Debug("permanent purge data completed", "event", "document_purge_data_completed", "document_id", docID)
	return nil
}

func (s *Service) retryPendingPurgesLocked(ctx context.Context) error {
	rows, err := s.store.DB.Query(`SELECT document_id FROM purge_tombstones WHERE status='pending' ORDER BY purged_at`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) == 0 {
		return nil
	}
	logging.FromContext(ctx, "service.purge").Info("retrying pending purges", "event", "pending_purge_retry_started", "count", len(ids))
	if err := s.syncPurgeMarkersLocked(ctx); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.completePurgeLocked(ctx, id, ""); err != nil {
			logging.FromContext(logging.WithDocumentID(ctx, id), "service.purge").Error("pending purge retry failed", "event", "pending_purge_retry_failed", "error_kind", ErrorKind(err))
			return err
		}
	}
	logging.FromContext(ctx, "service.purge").Info("pending purges retried", "event", "pending_purge_retry_completed", "count", len(ids))
	return nil
}

func (s *Service) RetryPendingPurges(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.retryPendingPurgesLocked(ctx)
}

// PrunePurgeMarkers removes completed markers only after no retained backup
// manifest still includes the purged document.
func (s *Service) prunePurgeMarkersLocked(ctx context.Context, retainedManifests []backupManifest) error {
	rows, err := s.store.DB.Query(`SELECT document_id FROM purge_tombstones WHERE status='completed'`)
	if err != nil {
		return err
	}
	var completed []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		completed = append(completed, id)
	}
	rows.Close()
	if len(completed) == 0 {
		return nil
	}
	inBackup := map[string]bool{}
	for _, m := range retainedManifests {
		for _, id := range m.DocumentIDs {
			inBackup[id] = true
		}
	}
	changed := false
	pruned := 0
	for _, id := range completed {
		if inBackup[id] {
			continue
		}
		if _, err := s.store.DB.Exec(`DELETE FROM purge_tombstones WHERE document_id=? AND status='completed'`, id); err != nil {
			return err
		}
		changed = true
		pruned++
	}
	if changed {
		if err := s.syncPurgeMarkersLocked(ctx); err != nil {
			return err
		}
		logging.FromContext(ctx, "service.purge").Info("purge markers pruned", "event", "purge_markers_pruned", "count", pruned)
	}
	return nil
}

// ApplyPurgeMarkers is used during restore before serving reads. It deletes
// every document listed in the independent R2/local purge list.
func (s *Service) ApplyPurgeMarkers(ctx context.Context, markers []purgeMarker) error {
	logger := logging.FromContext(ctx, "service.purge")
	if len(markers) > 0 {
		logger.Info("applying purge markers", "event", "purge_markers_apply_started", "count", len(markers))
	}
	for _, m := range markers {
		if strings.TrimSpace(m.DocumentID) == "" {
			continue
		}
		if err := s.completePurgeLocked(ctx, m.DocumentID, ""); err != nil {
			logger.Error("apply purge marker failed", "event", "purge_marker_apply_failed", "document_id", m.DocumentID, "error_kind", ErrorKind(err))
			return err
		}
		_, _ = s.store.DB.Exec(`INSERT INTO purge_tombstones(document_id,purged_at,purge_event_id,status) VALUES(?,?,?,'completed')
			ON CONFLICT(document_id) DO UPDATE SET purged_at=excluded.purged_at, purge_event_id=excluded.purge_event_id, status='completed'`,
			m.DocumentID, m.PurgedAt, m.PurgeEventID)
	}
	if len(markers) > 0 {
		logger.Info("purge markers applied", "event", "purge_markers_apply_completed", "count", len(markers))
	}
	return nil
}

// GetPurgeMarkers returns the marker file contents for restore/tests.
func (s *Service) GetPurgeMarkers(ctx context.Context) ([]purgeMarker, error) {
	rows, err := s.store.DB.Query(`SELECT document_id,purged_at,purge_event_id FROM purge_tombstones ORDER BY purged_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []purgeMarker
	for rows.Next() {
		var m purgeMarker
		if err := rows.Scan(&m.DocumentID, &m.PurgedAt, &m.PurgeEventID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

var (
	_ = sql.ErrNoRows
	_ = time.Now
)
