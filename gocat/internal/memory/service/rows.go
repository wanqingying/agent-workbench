package service

import (
	"database/sql"

	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
)

// These aliases keep the service's transaction orchestration readable while
// making the SQL column lists and row mapping owned by the store package.
const documentCols = store.DocumentColumns
const documentColsD = store.DocumentColumnsD
const revisionCols = store.RevisionColumns
const attachmentCols = store.AttachmentColumns
const taskCols = store.TaskColumns

func scanDocumentRow(sc interface{ Scan(...any) error }) (model.Document, error) {
	return store.ScanDocumentRow(sc)
}

func scanDocuments(rows *sql.Rows) ([]model.Document, error) {
	return store.ScanDocuments(rows)
}

func queryOneDocument(tx DBTX, query string, args ...any) (model.Document, error) {
	d, err := store.QueryDocument(tx, query, args...)
	if err == store.ErrNotFound {
		return d, ErrNotFound
	}
	return d, err
}

func listDocumentsTx(tx DBTX, query string, args ...any) ([]model.Document, error) {
	return store.ListDocuments(tx, query, args...)
}

func scanRevisionRow(sc interface{ Scan(...any) error }) (model.Revision, error) {
	return store.ScanRevisionRow(sc)
}

func listRevisionsTx(tx DBTX, query string, args ...any) ([]model.Revision, error) {
	return store.ListRevisions(tx, query, args...)
}

func listAttachmentsTx(tx DBTX, docID string) ([]model.Attachment, error) {
	return store.ListAttachments(tx, docID)
}

func scanAttachmentRows(rows *sql.Rows) ([]model.Attachment, error) {
	// This path is retained for callers that already own a Rows cursor.
	var out []model.Attachment
	defer rows.Close()
	for rows.Next() {
		var a model.Attachment
		if err := rows.Scan(&a.ID, &a.DocumentID, &a.RelativePath, &a.OriginalName, &a.MediaType, &a.SizeBytes,
			&a.ContentHash, &a.ExtractionStatus, &a.ExtractedTextPath, &a.ExtractionHash, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func scanTaskRow(sc interface{ Scan(...any) error }) (model.Task, error) {
	return store.ScanTaskRow(sc)
}
func queryOneTask(tx DBTX, query string, args ...any) (model.Task, error) {
	t, err := store.QueryTask(tx, query, args...)
	if err == store.ErrNotFound {
		return t, ErrNotFound
	}
	return t, err
}
func listTasksTx(tx DBTX, query string, args ...any) ([]model.Task, error) {
	return store.ListTasks(tx, query, args...)
}
