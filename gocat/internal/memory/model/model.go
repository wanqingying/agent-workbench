package model

import (
	"encoding/json"
	"time"
)

type Link struct {
	DocumentID string `json:"document_id"`
	Relation   string `json:"relation"`
}

type Source struct {
	ID              string `json:"id,omitempty"`
	Kind            string `json:"kind"`
	Locator         string `json:"locator,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
	MessageID       string `json:"message_id,omitempty"`
	Boundary        string `json:"boundary,omitempty"`
	CapturedAt      string `json:"captured_at,omitempty"`
	SnapshotPath    string `json:"snapshot_path,omitempty"`
	ContentHash     string `json:"content_hash,omitempty"`
	Author          string `json:"author,omitempty"`
	MaterialDate    string `json:"material_date,omitempty"`
	Excerpt         string `json:"excerpt,omitempty"`
	URL             string `json:"url,omitempty"`
	SnapshotContent string `json:"snapshot_content,omitempty"`
}

type Document struct {
	ID            string         `json:"id"`
	Path          string         `json:"path"`
	Title         string         `json:"title"`
	Summary       string         `json:"summary"`
	Type          string         `json:"type"`
	Tags          []string       `json:"tags"`
	Links         []Link         `json:"links"`
	Sources       []Source       `json:"sources"`
	Visibility    string         `json:"visibility"`
	Status        string         `json:"status"`
	ContentHash   string         `json:"content_hash"`
	CharCount     int            `json:"char_count"`
	Version       int            `json:"version"`
	CreatedAt     string         `json:"created_at"`
	UpdatedAt     string         `json:"updated_at"`
	VerifiedAt    string         `json:"verified_at,omitempty"`
	Applicability map[string]any `json:"applicability"`
	ValidFrom     string         `json:"valid_from,omitempty"`
	ValidUntil    string         `json:"valid_until,omitempty"`
	DeletedAt     string         `json:"deleted_at,omitempty"`
}

type Attachment struct {
	ID                string `json:"id"`
	DocumentID        string `json:"document_id"`
	RelativePath      string `json:"relative_path"`
	OriginalName      string `json:"original_name"`
	MediaType         string `json:"media_type,omitempty"`
	SizeBytes         int64  `json:"size_bytes"`
	ContentHash       string `json:"content_hash"`
	ExtractionStatus  string `json:"extraction_status"`
	ExtractedTextPath string `json:"extracted_text_path,omitempty"`
	ExtractionHash    string `json:"extraction_hash,omitempty"`
	CreatedAt         string `json:"created_at"`
}

type TaskAttachment struct {
	ID           string `json:"id"`
	StagedPath   string `json:"staged_path"`
	OriginalName string `json:"original_name"`
	MediaType    string `json:"media_type,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	ContentHash  string `json:"content_hash"`
}

type Task struct {
	ID                  string            `json:"id"`
	RequestKey          string            `json:"request_key"`
	Kind                string            `json:"kind"`
	Status              string            `json:"status"`
	Priority            int               `json:"priority"`
	Content             string            `json:"content,omitempty"`
	Hint                string            `json:"hint,omitempty"`
	ContextText         string            `json:"context,omitempty"`
	CallerID            string            `json:"caller_id"`
	SourceClient        string            `json:"source_client,omitempty"`
	SourceSessionID     string            `json:"source_session_id,omitempty"`
	SourceMessageID     string            `json:"source_message_id,omitempty"`
	SourceBoundary      string            `json:"source_boundary,omitempty"`
	TargetDocumentID    string            `json:"target_document_id,omitempty"`
	RequestedVisibility string            `json:"requested_visibility"`
	Attachments         []TaskAttachment  `json:"attachments"`
	Attempts            int               `json:"attempts"`
	LeaseUntil          string            `json:"lease_until,omitempty"`
	LeaseOwner          string            `json:"lease_owner,omitempty"`
	ResultDocuments     []string          `json:"result_documents"`
	ResultSummary       string            `json:"result_summary,omitempty"`
	ResultUncertainties []string          `json:"result_uncertainties"`
	FileOperations      []json.RawMessage `json:"file_operations"`
	PlanJSON            json.RawMessage   `json:"-"`
	Error               string            `json:"error,omitempty"`
	CreatedAt           string            `json:"created_at"`
	UpdatedAt           string            `json:"updated_at"`
}

type Revision struct {
	ID           string          `json:"id"`
	DocumentID   string          `json:"document_id"`
	BaseVersion  *int            `json:"base_version,omitempty"`
	NewVersion   int             `json:"new_version"`
	Operation    string          `json:"operation"`
	Reason       string          `json:"reason,omitempty"`
	SourceTaskID string          `json:"source_task_id,omitempty"`
	BeforeHash   string          `json:"before_hash,omitempty"`
	AfterHash    string          `json:"after_hash"`
	SnapshotPath string          `json:"snapshot_path"`
	MetadataJSON json.RawMessage `json:"metadata"`
	CreatedAt    string          `json:"created_at"`
}

type SessionEvent struct {
	ID        string
	Type      string
	SessionID string
	MessageID string
	Created   time.Time
	Text      string
}

type SearchRequest struct {
	Query string   `json:"query"`
	Tags  []string `json:"tags,omitempty"`
	Type  []string `json:"type,omitempty"`
	AsOf  string   `json:"as_of,omitempty"`
	Limit int      `json:"limit,omitempty"`
}

type SearchResult struct {
	DocumentID     string         `json:"document_id,omitempty"`
	RevisionID     string         `json:"revision_id,omitempty"`
	TaskID         string         `json:"task_id,omitempty"`
	AttachmentID   string         `json:"attachment_id,omitempty"`
	AttachmentName string         `json:"attachment_name,omitempty"`
	RecordType     string         `json:"record_type"`
	Pending        bool           `json:"pending"`
	TaskStatus     string         `json:"task_status,omitempty"`
	Title          string         `json:"title"`
	Summary        string         `json:"summary,omitempty"`
	Type           string         `json:"type,omitempty"`
	Tags           []string       `json:"tags,omitempty"`
	Version        int            `json:"version,omitempty"`
	VerifiedAt     string         `json:"verified_at,omitempty"`
	Applicability  map[string]any `json:"applicability,omitempty"`
	ValidFrom      string         `json:"valid_from,omitempty"`
	ValidUntil     string         `json:"valid_until,omitempty"`
	Section        string         `json:"section,omitempty"`
	CharStart      int            `json:"char_start,omitempty"`
	CharCount      int            `json:"char_count,omitempty"`
	CharEnd        int            `json:"char_end,omitempty"`
	Snippet        string         `json:"snippet"`
	Sources        []Source       `json:"sources,omitempty"`
	Score          float64        `json:"score,omitempty"`
}

type CreateDocument struct {
	Title         string         `json:"title"`
	Summary       string         `json:"summary"`
	Type          string         `json:"type"`
	Body          string         `json:"body"`
	Tags          []string       `json:"tags,omitempty"`
	Links         []Link         `json:"links,omitempty"`
	Sources       []Source       `json:"sources,omitempty"`
	Visibility    string         `json:"visibility,omitempty"`
	Status        string         `json:"status,omitempty"`
	VerifiedAt    string         `json:"verified_at,omitempty"`
	Applicability map[string]any `json:"applicability,omitempty"`
	ValidFrom     string         `json:"valid_from,omitempty"`
	ValidUntil    string         `json:"valid_until,omitempty"`
	Reason        string         `json:"reason,omitempty"`
}

type PlanOperation struct {
	RestoreArchived bool            `json:"-"` // derived from a historical revision during undo
	Action          string          `json:"action"`
	DocumentID      string          `json:"document_id,omitempty"`
	BaseVersion     *int            `json:"base_version,omitempty"`
	Title           *string         `json:"title,omitempty"`
	Summary         *string         `json:"summary,omitempty"`
	Type            *string         `json:"type,omitempty"`
	Body            *string         `json:"body,omitempty"`
	Tags            *[]string       `json:"tags,omitempty"`
	Links           *[]Link         `json:"links,omitempty"`
	Sources         *[]Source       `json:"sources,omitempty"`
	Visibility      *string         `json:"visibility,omitempty"`
	Applicability   *map[string]any `json:"applicability,omitempty"`
	ValidFrom       *string         `json:"valid_from,omitempty"`
	ValidUntil      *string         `json:"valid_until,omitempty"`
	VerifiedAt      *string         `json:"verified_at,omitempty"`
	AttachmentIDs   []string        `json:"attachment_ids,omitempty"`
	Reason          string          `json:"reason,omitempty"`
}

type WritePlan struct {
	Summary       string          `json:"summary"`
	Uncertainties []string        `json:"uncertainties,omitempty"`
	Operations    []PlanOperation `json:"operations"`
}

type SubmitInput struct {
	Content             string            `json:"content"`
	Hint                string            `json:"hint,omitempty"`
	ContextText         string            `json:"context,omitempty"`
	TargetDocumentID    string            `json:"target_document_id,omitempty"`
	Attachments         []AttachmentInput `json:"attachments,omitempty"`
	RequestedVisibility string            `json:"requested_visibility,omitempty"`
	Priority            int               `json:"priority,omitempty"`
	SourceClient        string            `json:"source_client,omitempty"`
	SourceSessionID     string            `json:"source_session_id,omitempty"`
	SourceMessageID     string            `json:"source_message_id,omitempty"`
	SourceBoundary      string            `json:"source_boundary,omitempty"`
	CallerID            string            `json:"caller_id,omitempty"`
	RequestKeyOverride  string            `json:"request_key,omitempty"`
}

type AttachmentInput struct {
	// Only the authenticated remote adapter may supply bytes directly.
	Upload       []byte `json:"-"`
	Path         string `json:"path"`
	OriginalName string `json:"original_name,omitempty"`
	MediaType    string `json:"media_type,omitempty"`
}

type ReadRequest struct {
	Version        int    `json:"version,omitempty"`
	DocumentID     string `json:"document_id"`
	Section        string `json:"section,omitempty"`
	IncludeSources bool   `json:"include_sources,omitempty"`
	IncludeRelated bool   `json:"include_related,omitempty"`
}

type RelatedDocument struct {
	DocumentID string `json:"document_id"`
	Title      string `json:"title"`
	Summary    string `json:"summary,omitempty"`
	Relation   string `json:"relation"`
	Status     string `json:"status,omitempty"`
}

type ReadResult struct {
	Document       Document          `json:"document"`
	Body           string            `json:"body"`
	Attachments    []Attachment      `json:"attachments,omitempty"`
	Related        []RelatedDocument `json:"related,omitempty"`
	ExtractedText  map[string]string `json:"extracted_text,omitempty"`
	SourceEvidence map[string]string `json:"source_evidence,omitempty"`
}

type TaskStatusResult struct {
	Task      Task       `json:"task"`
	Documents []Document `json:"documents,omitempty"`
	Revisions []Revision `json:"revisions,omitempty"`
}
