package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gocat/internal/memory/model"
)

// DBTX is implemented by *sql.DB and *sql.Tx. Store methods accept it so one
// service operation can compose several repository calls in one transaction.
type DBTX interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

var ErrNotFound = errors.New("not found")

const DocumentColumns = `id,path,title,summary,type,tags_json,links_json,sources_json,visibility,status,content_hash,char_count,version,created_at,updated_at,COALESCE(verified_at,''),applicability_json,COALESCE(valid_from,''),COALESCE(valid_until,''),COALESCE(deleted_at,'')`
const DocumentColumnsD = `d.id,d.path,d.title,d.summary,d.type,d.tags_json,d.links_json,d.sources_json,d.visibility,d.status,d.content_hash,d.char_count,d.version,d.created_at,d.updated_at,COALESCE(d.verified_at,''),d.applicability_json,COALESCE(d.valid_from,''),COALESCE(d.valid_until,''),COALESCE(d.deleted_at,'')`
const RevisionColumns = `id,document_id,base_version,new_version,operation,COALESCE(reason,''),COALESCE(source_task_id,''),COALESCE(before_hash,''),after_hash,snapshot_path,metadata_json,created_at`
const AttachmentColumns = `id,document_id,relative_path,original_name,COALESCE(media_type,''),size_bytes,content_hash,extraction_status,COALESCE(extracted_text_path,''),COALESCE(extraction_hash,''),created_at`
const TaskColumns = `id,request_key,kind,status,priority,COALESCE(content,''),COALESCE(hint,''),caller_id,COALESCE(source_client,''),COALESCE(source_session_id,''),COALESCE(source_message_id,''),COALESCE(source_boundary,''),COALESCE(target_document_id,''),requested_visibility,attachments_json,attempts,COALESCE(lease_until,''),COALESCE(lease_owner,''),result_documents_json,COALESCE(result_summary,''),result_uncertainties_json,file_operations_json,COALESCE(plan_json,''),COALESCE(error,''),created_at,updated_at`

func ScanDocumentRow(sc interface{ Scan(...any) error }) (model.Document, error) {
	var d model.Document
	var tags, links, sources, app string
	if err := sc.Scan(&d.ID, &d.Path, &d.Title, &d.Summary, &d.Type, &tags, &links, &sources, &d.Visibility, &d.Status, &d.ContentHash, &d.CharCount, &d.Version, &d.CreatedAt, &d.UpdatedAt, &d.VerifiedAt, &app, &d.ValidFrom, &d.ValidUntil, &d.DeletedAt); err != nil {
		return d, err
	}
	if err := json.Unmarshal([]byte(tags), &d.Tags); err != nil {
		return d, fmt.Errorf("decode tags: %w", err)
	}
	if d.Tags == nil {
		d.Tags = []string{}
	}
	if err := json.Unmarshal([]byte(links), &d.Links); err != nil {
		return d, fmt.Errorf("decode links: %w", err)
	}
	if d.Links == nil {
		d.Links = []model.Link{}
	}
	if err := json.Unmarshal([]byte(sources), &d.Sources); err != nil {
		return d, fmt.Errorf("decode sources: %w", err)
	}
	if d.Sources == nil {
		d.Sources = []model.Source{}
	}
	if err := json.Unmarshal([]byte(app), &d.Applicability); err != nil || d.Applicability == nil {
		d.Applicability = map[string]any{}
	}
	return d, nil
}

func QueryDocument(q DBTX, query string, args ...any) (model.Document, error) {
	d, err := ScanDocumentRow(q.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func GetDocument(q DBTX, id string) (model.Document, error) {
	return QueryDocument(q, `SELECT `+DocumentColumns+` FROM documents WHERE id=?`, id)
}
func ScanDocuments(rows *sql.Rows) ([]model.Document, error) {
	defer rows.Close()
	var out []model.Document
	for rows.Next() {
		d, err := ScanDocumentRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
func ListDocuments(q DBTX, query string, args ...any) ([]model.Document, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Document
	for rows.Next() {
		d, err := ScanDocumentRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func ScanRevisionRow(sc interface{ Scan(...any) error }) (model.Revision, error) {
	var r model.Revision
	var base sql.NullInt64
	var meta []byte
	if err := sc.Scan(&r.ID, &r.DocumentID, &base, &r.NewVersion, &r.Operation, &r.Reason, &r.SourceTaskID, &r.BeforeHash, &r.AfterHash, &r.SnapshotPath, &meta, &r.CreatedAt); err != nil {
		return r, err
	}
	if base.Valid {
		v := int(base.Int64)
		r.BaseVersion = &v
	}
	r.MetadataJSON = append([]byte(nil), meta...)
	return r, nil
}
func QueryRevision(q DBTX, query string, args ...any) (model.Revision, error) {
	r, err := ScanRevisionRow(q.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func GetRevision(q DBTX, documentID string, version int) (model.Revision, error) {
	return QueryRevision(q, `SELECT `+RevisionColumns+` FROM revisions WHERE document_id=? AND new_version=?`, documentID, version)
}

func ListDocumentRevisions(q DBTX, documentID string) ([]model.Revision, error) {
	return ListRevisions(q, `SELECT `+RevisionColumns+` FROM revisions WHERE document_id=? ORDER BY new_version DESC`, documentID)
}
func ListRevisions(q DBTX, query string, args ...any) ([]model.Revision, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Revision
	for rows.Next() {
		r, err := ScanRevisionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func ListAttachments(q DBTX, docID string) ([]model.Attachment, error) {
	rows, err := q.Query(`SELECT `+AttachmentColumns+` FROM attachments WHERE document_id=? ORDER BY created_at,id`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Attachment
	for rows.Next() {
		var a model.Attachment
		if err := rows.Scan(&a.ID, &a.DocumentID, &a.RelativePath, &a.OriginalName, &a.MediaType, &a.SizeBytes, &a.ContentHash, &a.ExtractionStatus, &a.ExtractedTextPath, &a.ExtractionHash, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func ScanTaskRow(sc interface{ Scan(...any) error }) (model.Task, error) {
	var t model.Task
	var attachments, results, uncertainties, fileOps, plan []byte
	if err := sc.Scan(&t.ID, &t.RequestKey, &t.Kind, &t.Status, &t.Priority, &t.Content, &t.Hint, &t.CallerID, &t.SourceClient, &t.SourceSessionID, &t.SourceMessageID, &t.SourceBoundary, &t.TargetDocumentID, &t.RequestedVisibility, &attachments, &t.Attempts, &t.LeaseUntil, &t.LeaseOwner, &results, &t.ResultSummary, &uncertainties, &fileOps, &plan, &t.Error, &t.CreatedAt, &t.UpdatedAt); err != nil {
		return t, err
	}
	_ = json.Unmarshal(attachments, &t.Attachments)
	if t.Attachments == nil {
		t.Attachments = []model.TaskAttachment{}
	}
	_ = json.Unmarshal(results, &t.ResultDocuments)
	if t.ResultDocuments == nil {
		t.ResultDocuments = []string{}
	}
	_ = json.Unmarshal(uncertainties, &t.ResultUncertainties)
	if t.ResultUncertainties == nil {
		t.ResultUncertainties = []string{}
	}
	_ = json.Unmarshal(fileOps, &t.FileOperations)
	if t.FileOperations == nil {
		t.FileOperations = []json.RawMessage{}
	}
	if len(plan) > 0 && strings.TrimSpace(string(plan)) != "" {
		t.PlanJSON = append([]byte(nil), plan...)
	}
	return t, nil
}
func QueryTask(q DBTX, query string, args ...any) (model.Task, error) {
	t, err := ScanTaskRow(q.QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func GetTask(q DBTX, id string) (model.Task, error) {
	return QueryTask(q, `SELECT `+TaskColumns+` FROM memory_tasks WHERE id=?`, id)
}

func GetTaskByRequestKey(q DBTX, requestKey string) (model.Task, error) {
	return QueryTask(q, `SELECT `+TaskColumns+` FROM memory_tasks WHERE request_key=?`, requestKey)
}
func ListTasks(q DBTX, query string, args ...any) ([]model.Task, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Task
	for rows.Next() {
		t, err := ScanTaskRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
