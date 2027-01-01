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
	"sync"
	"time"
	"unicode/utf8"

	"gocat/internal/memory/config"
	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/markdown"
	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
	"gocat/internal/memory/tokenizer"
)

const (
	OwnerID      = "owner"
	WorkerOwner  = "memory-worker"
	ManagerActor = "memory-manager"
)

var (
	ErrNotFound    = errors.New("not found")
	ErrConflict    = errors.New("version conflict")
	ErrInvalid     = errors.New("invalid input")
	ErrForbidden   = errors.New("forbidden")
	ErrFileDrift   = errors.New("file content has changed outside service")
	ErrUnavailable = errors.New("service unavailable")
	ErrNoTask      = errors.New("no task available")
)

type Service struct {
	semantic        *semanticIndex
	cfg             config.Config
	store           *store.Store
	writeMu         sync.Mutex
	adminGrants     map[string]adminGrant // protected by writeMu; never persisted
	budgetLoggedDay string                // protected by writeMu; avoid logging on every poll
	backupMu        sync.Mutex
	objects         ObjectStore
	// SourceReader optionally reads OpenCode session history for the internal
	// memory-agent tool. It is injected by the application wiring.
	SourceReader SourceReader

	sourceReadMu sync.Mutex
	sourceReads  map[string]bool
}

func (s *Service) SetObjectStore(o ObjectStore) { s.objects = o }
func (s *Service) ObjectStore() ObjectStore     { return s.objects }

// MarkSourceRead records that the memory manager has successfully inspected
// the source history for a task in this service process. The guard is
// advisory to the database and resets on restart, forcing a fresh read after
// recovery rather than accepting an unverified plan.
func (s *Service) MarkSourceRead(taskID string) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return
	}
	s.sourceReadMu.Lock()
	defer s.sourceReadMu.Unlock()
	if s.sourceReads == nil {
		s.sourceReads = map[string]bool{}
	}
	s.sourceReads[taskID] = true
}

func (s *Service) HasSourceRead(taskID string) bool {
	s.sourceReadMu.Lock()
	defer s.sourceReadMu.Unlock()
	return s.sourceReads[strings.TrimSpace(taskID)]
}

type SourceReader interface {
	ReadSession(ctx context.Context, sessionID string, boundary string, cursor string, limit int) (map[string]any, error)
}

func New(cfg config.Config, st *store.Store) *Service {
	return &Service{cfg: cfg, store: st}
}

func (s *Service) Config() config.Config { return s.cfg }
func (s *Service) Close() error          { return s.store.Close() }

func ErrorKind(err error) string {
	switch {
	case errors.Is(err, ErrInvalid):
		return "invalid"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrUnavailable):
		return "unavailable"
	case errors.Is(err, ErrFileDrift):
		return "file_drift"
	case errors.Is(err, ErrNoTask):
		return "no_task"
	default:
		return logging.ErrorKind(err)
	}
}

type DBTX interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
	Prepare(query string) (*sql.Stmt, error)
}

func now() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func normDate(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if len(v) >= 10 {
		if _, err := time.Parse("2006-01-02", v[:10]); err == nil {
			return v[:10], nil
		}
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.UTC().Format("2006-01-02"), nil
	}
	return "", fmt.Errorf("%w: expected date YYYY-MM-DD", ErrInvalid)
}

func normTimestamp(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if _, err := time.Parse(time.RFC3339, v); err == nil {
		return v, nil
	}
	if d, err := time.Parse("2006-01-02", v); err == nil {
		return d.UTC().Format(time.RFC3339), nil
	}
	return "", fmt.Errorf("%w: expected timestamp or date", ErrInvalid)
}

func normTags(tags []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if len([]rune(t)) > 80 {
			t = string([]rune(t)[:80])
		}
		if _, ok := seen[t]; ok {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

func validVisibility(v string) bool {
	return v == "private" || v == "allowlist" || v == "public"
}

func validDocType(v string) bool {
	switch v {
	case "fact", "note", "research", "decision", "procedure", "journal", "reference":
		return true
	}
	return false
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (s *Service) Audit(tx DBTX, actorType, actorID, action, targetType, targetID, taskID string, details map[string]any) error {
	return s.AuditWithID(tx, ids.New("aud"), actorType, actorID, action, targetType, targetID, taskID, details)
}

func (s *Service) AuditWithID(tx DBTX, id, actorType, actorID, action, targetType, targetID, taskID string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	_, err := tx.Exec(`INSERT INTO audit_events(id,actor_type,actor_id,action,target_type,target_id,task_id,details,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		id, actorType, actorID, action, targetType, targetID, taskID, mustJSON(details), now())
	return err
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Service) SetState(tx DBTX, key, value string) error {
	_, err := tx.Exec(`INSERT INTO service_state(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, key, value, now())
	return err
}

func (s *Service) GetState(tx DBTX, key string) (string, error) {
	var v string
	err := tx.QueryRow(`SELECT value FROM service_state WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// Recover runs startup cleanup and file-operation recovery. It must finish
// before the API starts serving.
func (s *Service) Recover(ctx context.Context) error {
	logger := logging.FromContext(ctx, "service.recovery")
	start := time.Now()
	logger.Info("recovery started", "event", "recovery_started")
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.recoverCommittingTasks(ctx); err != nil {
		logger.Error("recover committing tasks failed", "event", "recovery_failed", "stage", "committing_tasks", "error_kind", ErrorKind(err))
		return err
	}
	if err := s.cleanupOrphanTmp(); err != nil {
		logger.Error("cleanup orphan temp failed", "event", "recovery_failed", "stage", "orphan_tmp", "error_kind", ErrorKind(err))
		return err
	}
	// Requeue tasks left running by this single-instance service; no other
	// process owns their leases after a restart.
	res, _ := s.store.DB.Exec(`UPDATE memory_tasks SET status='queued', lease_until=NULL, lease_owner=NULL, updated_at=?
		WHERE status='running'`, now())
	requeued := int64(0)
	if res != nil {
		requeued, _ = res.RowsAffected()
	}
	// Recover pending permanent purges. A failed marker upload keeps the
	// document hidden and will be retried by the maintenance loop.
	if err := s.retryPendingPurgesLocked(ctx); err != nil {
		logger.Error("pending purge retry deferred", "event", "pending_purge_retry_deferred", "error_kind", ErrorKind(err))
	}
	s.cleanupInboxOrphans()
	// Verify that active documents still match their recorded current files.
	if err := s.scanForDrift(ctx); err != nil {
		logger.Error("drift scan failed", "event", "recovery_failed", "stage", "drift_scan", "error_kind", ErrorKind(err))
		return err
	}
	logger.Info("recovery completed", "event", "recovery_completed", "duration_ms", time.Since(start).Milliseconds(), "requeued_tasks", requeued)
	return nil
}

func (s *Service) cleanupOrphanTmp() error {
	tmpRoot := filepath.Join(s.cfg.DataDir, "tmp")
	entries, err := os.ReadDir(tmpRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(tmpRoot, e.Name()))
	}
	return nil
}

func (s *Service) cleanupInboxOrphans() {
	root := filepath.Join(s.cfg.DataDir, "inbox", "attachments")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var count int
		_ = s.store.DB.QueryRow(`SELECT count(*) FROM memory_tasks WHERE id=?`, e.Name()).Scan(&count)
		if count == 0 {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
			continue
		}
		// Clean unreferenced files inside a live task's inbox directory.
		dir := filepath.Join(root, e.Name())
		files, _ := os.ReadDir(dir)
		var refs []byte
		_ = s.store.DB.QueryRow(`SELECT attachments_json FROM memory_tasks WHERE id=?`, e.Name()).Scan(&refs)
		text := string(refs)
		for _, f := range files {
			name := f.Name()
			if !strings.Contains(text, filepath.ToSlash(filepath.Join("inbox", "attachments", e.Name(), name))) {
				_ = os.RemoveAll(filepath.Join(dir, name))
			}
		}
	}
}

// ---- FTS helpers ---------------------------------------------------------

func firstSourceLocator(sources []model.Source) string {
	for _, src := range sources {
		if src.Locator != "" {
			return src.Locator
		}
		if src.URL != "" {
			return src.URL
		}
		if src.SessionID != "" {
			return src.SessionID + ":" + src.MessageID
		}
	}
	return ""
}

func ftsSectionRows(kind, recordID, docID string, version int, validFrom, validUntil, sourceLocator string, d model.Document, body string) []struct {
	section          string
	start, end       int
	title, tags, sum string
	body             string
} {
	var rows []struct {
		section          string
		start, end       int
		title, tags, sum string
		body             string
	}
	titleTok := tokenizer.IndexText(d.Title)
	tagsTok := tokenizer.IndexText(strings.Join(d.Tags, " "))
	sumTok := tokenizer.IndexText(d.Summary)
	sections := markdown.Parse(body)
	if len(sections) == 0 {
		sections = []markdown.Section{{Index: 0, Title: "", DirectBody: body, DirectStart: 0, DirectEnd: utf8.RuneCountInString(body)}}
	}
	for _, sec := range sections {
		text := sec.DirectBody
		// A document with only headings still needs a searchable row.
		if strings.TrimSpace(text) == "" && len(sections) > 1 {
			continue
		}
		rows = append(rows, struct {
			section          string
			start, end       int
			title, tags, sum string
			body             string
		}{
			section: sec.Title, start: sec.DirectStart, end: sec.DirectEnd,
			title: titleTok, tags: tagsTok, sum: sumTok, body: tokenizer.IndexText(text),
		})
	}
	if len(rows) == 0 {
		rows = append(rows, struct {
			section          string
			start, end       int
			title, tags, sum string
			body             string
		}{section: "", start: 0, end: utf8.RuneCountInString(body), title: titleTok, tags: tagsTok, sum: sumTok, body: tokenizer.IndexText(body)})
	}
	return rows
}

func insertFTS(tx DBTX, kind, recordID, docID string, version int, validFrom, validUntil, section string, start, end int, sourceLocator, titleTok, tagsTok, sumTok, bodyTok string) error {
	_, err := tx.Exec(`INSERT INTO memory_fts(record_kind,record_id,document_id,version,valid_from,valid_until,section,char_start,char_end,source_locator,title,tags,summary,body)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		kind, recordID, docID, version, validFrom, validUntil, section, start, end, sourceLocator, titleTok, tagsTok, sumTok, bodyTok)
	return err
}

func (s *Service) indexDocumentCurrent(tx DBTX, d model.Document, body string, attachments []model.Attachment) error {
	if _, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='document' AND document_id=?`, d.ID); err != nil {
		return err
	}
	if d.Status != "active" {
		return nil
	}
	locator := firstSourceLocator(d.Sources)
	rows := ftsSectionRows("document", d.ID, d.ID, d.Version, d.ValidFrom, d.ValidUntil, locator, d, body)
	for _, r := range rows {
		if err := insertFTS(tx, "document", d.ID, d.ID, d.Version, d.ValidFrom, d.ValidUntil, r.section, r.start, r.end, locator, r.title, r.tags, r.sum, r.body); err != nil {
			return err
		}
	}
	for _, att := range attachments {
		if att.ExtractionStatus != "available" || att.ExtractedTextPath == "" {
			continue
		}
		extracted, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(att.ExtractedTextPath)))
		if err != nil {
			continue
		}
		text := string(extracted)
		if err := insertFTS(tx, "document", d.ID, d.ID, d.Version, d.ValidFrom, d.ValidUntil,
			"附件："+att.OriginalName, 0, utf8.RuneCountInString(text),
			firstSourceLocator(d.Sources), tokenizer.IndexText(d.Title), tokenizer.IndexText(strings.Join(d.Tags, " ")),
			tokenizer.IndexText(d.Summary), tokenizer.IndexText(text)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) indexRevisionFTS(tx DBTX, rev model.Revision, d model.Document, body string) error {
	if _, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='revision' AND record_id=?`, rev.ID); err != nil {
		return err
	}
	locator := firstSourceLocator(d.Sources)
	rows := ftsSectionRows("revision", rev.ID, d.ID, rev.NewVersion, d.ValidFrom, d.ValidUntil, locator, d, body)
	for _, r := range rows {
		if err := insertFTS(tx, "revision", rev.ID, d.ID, rev.NewVersion, d.ValidFrom, d.ValidUntil, r.section, r.start, r.end, locator, r.title, r.tags, r.sum, r.body); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) indexTaskFTS(tx DBTX, t model.Task) error {
	if _, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='task' AND record_id=?`, t.ID); err != nil {
		return err
	}
	if t.TargetDocumentID != "" {
		return nil
	}
	body := strings.TrimSpace(t.Content + "\n" + t.Hint)
	for _, a := range t.Attachments {
		body += "\n" + a.OriginalName
	}
	return insertFTS(tx, "task", t.ID, "", 0, "", "", "", 0, 0, "",
		tokenizer.IndexText("待整理提交"), "", tokenizer.IndexText(t.Hint), tokenizer.IndexText(body))
}

func (s *Service) deleteTaskFTS(tx DBTX, id string) error {
	_, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='task' AND record_id=?`, id)
	return err
}

func (s *Service) deleteDocumentFTS(tx DBTX, id string) error {
	_, err := tx.Exec(`DELETE FROM memory_fts WHERE document_id=? OR (record_kind='task' AND record_id IN (SELECT '') )`, id)
	return err
}

func (s *Service) rebuildAllFTS() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.store.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM memory_fts`); err != nil {
		return err
	}
	docs, err := listDocumentsTx(tx, `SELECT `+documentCols+` FROM documents`)
	if err != nil {
		return err
	}
	for _, d := range docs {
		body, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(d.Path)))
		if err != nil {
			continue
		}
		atts, _ := listAttachmentsTx(tx, d.ID)
		if err := s.indexDocumentCurrent(tx, d, string(body), atts); err != nil {
			return err
		}
	}
	revs, err := listRevisionsTx(tx, `SELECT `+revisionCols+` FROM revisions`)
	if err != nil {
		return err
	}
	for _, r := range revs {
		var d model.Document
		if err := json.Unmarshal(r.MetadataJSON, &d); err != nil {
			continue
		}
		body, err := os.ReadFile(filepath.Join(s.cfg.DataDir, filepath.FromSlash(r.SnapshotPath)))
		if err != nil {
			continue
		}
		if err := s.indexRevisionFTS(tx, r, d, string(body)); err != nil {
			return err
		}
	}
	tasks, err := listTasksTx(tx, `SELECT `+taskCols+` FROM memory_tasks WHERE status IN ('queued','running','waiting_for_source') AND kind='submit'`)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := s.indexTaskFTS(tx, t); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) scanForDrift(ctx context.Context) error {
	rows, err := s.store.DB.Query(`SELECT ` + documentCols + ` FROM documents WHERE status IN ('active','archived')`)
	if err != nil {
		return err
	}
	docs, err := scanDocuments(rows)
	if err != nil {
		return err
	}
	for _, d := range docs {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if _, err := s.verifyDocumentFile(&d, false); err != nil && errors.Is(err, ErrFileDrift) {
			// Recover already owns writeMu. Calling the public locking wrapper
			// here would deadlock because sync.Mutex is not re-entrant.
			s.markDriftLocked(&d, driftReason(err))
		}
	}
	return nil
}

func (s *Service) verifyDocumentFile(d *model.Document, mutate bool) (string, error) {
	abs, err := s.safeDataPath(d.Path)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		if mutate {
			s.markDrift(d, "missing_file")
		}
		return "", fmt.Errorf("%w: %v", ErrFileDrift, err)
	}
	h := sha256Hex(b)
	if h != d.ContentHash {
		if mutate {
			s.markDrift(d, "hash_mismatch")
		}
		return "", fmt.Errorf("%w: expected %s got %s", ErrFileDrift, d.ContentHash, h)
	}
	return string(b), nil
}

func (s *Service) markDrift(d *model.Document, reason string) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.markDriftLocked(d, reason)
}

func driftReason(err error) string {
	if strings.Contains(err.Error(), "missing") {
		return "missing_file"
	}
	return "hash_mismatch"
}

func (s *Service) markDriftLocked(d *model.Document, reason string) {
	tx, err := s.store.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	// A query may have selected an older version before a concurrent commit.
	// Only quarantine the exact revision whose file failed verification.
	res, err := tx.Exec(`UPDATE documents SET status='pending_review', updated_at=? WHERE id=? AND status=? AND version=? AND content_hash=?`, now(), d.ID, d.Status, d.Version, d.ContentHash)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return
	}
	if _, err := tx.Exec(`DELETE FROM memory_fts WHERE record_kind='document' AND document_id=?`, d.ID); err != nil {
		return
	}
	_ = s.Audit(tx, "service", "owner", "file_drift_detected", "document", d.ID, "", map[string]any{"reason": reason})
	if err := tx.Commit(); err == nil {
		logging.Component("service.drift").Warn("external file drift detected", "event", "document_drift_detected",
			"document_id", d.ID, "reason", reason, "previous_status", d.Status)
	}
}
