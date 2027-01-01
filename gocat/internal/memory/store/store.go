package store

import (
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"

	_ "modernc.org/sqlite"
)

const SchemaVersion = 6

type Store struct {
	DB   *sql.DB
	Path string
}

// Begin starts a transaction through the store boundary. Callers still own
// the transaction's business-level lifetime, while the database handle stays
// encapsulated in this package.
func (s *Store) Begin() (*sql.Tx, error) { return s.DB.Begin() }

func Open(dataDir string) (*Store, error) {
	dbPath, err := filepath.Abs(filepath.Join(dataDir, "knowledge.db"))
	if err != nil {
		return nil, err
	}
	path := filepath.ToSlash(dbPath)
	// A drive belongs in the URI path (file:///C:/...), never the authority.
	if len(filepath.VolumeName(dbPath)) == 2 && path[1] == ':' {
		path = "/" + path
	}
	u := &url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(FULL)")
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{DB: db, Path: dbPath}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

func (s *Store) migrate() error {
	var ver int
	if err := s.DB.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil {
		return err
	}
	if ver > SchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported %d", ver, SchemaVersion)
	}
	for next := ver + 1; next <= SchemaVersion; next++ {
		tx, err := s.DB.Begin()
		if err != nil {
			return err
		}
		migration, ok := migrations[next]
		if !ok {
			_ = tx.Rollback()
			return fmt.Errorf("missing migration %d", next)
		}
		if _, err := tx.Exec(migration); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d: %w", next, err)
		}
		if next == 5 {
			if err := backfillCharCounts(tx, filepath.Dir(s.Path)); err != nil {
				tx.Rollback()
				return fmt.Errorf("backfill character counts: %w", err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, next)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", next, err)
		}
	}
	return nil
}

var migrations = map[int]string{
	1: schemaV1,
	2: `
CREATE TABLE memory_sessions(
 session TEXT PRIMARY KEY, enabled INTEGER NOT NULL DEFAULT 1, policy INTEGER NOT NULL DEFAULT 0,
 checkpoint TEXT NOT NULL DEFAULT '', pending TEXT NOT NULL DEFAULT '', checked INTEGER NOT NULL DEFAULT 0,
 active_since INTEGER NOT NULL DEFAULT 0, hint TEXT NOT NULL DEFAULT '', priority INTEGER NOT NULL DEFAULT 60
);
CREATE TABLE memory_ranges(
 task_id TEXT PRIMARY KEY REFERENCES memory_tasks(id), session TEXT NOT NULL, policy INTEGER NOT NULL, scope TEXT NOT NULL,
 checkpoint TEXT NOT NULL, boundary TEXT NOT NULL, digest TEXT NOT NULL, covered INTEGER NOT NULL DEFAULT 0,
 verified INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE memory_exclusions(
 session TEXT NOT NULL, started INTEGER NOT NULL, ended INTEGER, document TEXT NOT NULL DEFAULT ''
);
CREATE INDEX excluded_session ON memory_exclusions(session);
ALTER TABLE memory_tasks ADD COLUMN usage_json TEXT NOT NULL DEFAULT '{}';
`,
	3: `ALTER TABLE memory_tasks ADD COLUMN context_text TEXT NOT NULL DEFAULT '';`,
	4: `
ALTER TABLE memory_sessions ADD COLUMN scope TEXT NOT NULL DEFAULT '';
ALTER TABLE memory_sessions ADD COLUMN activated INTEGER NOT NULL DEFAULT 0;
ALTER TABLE memory_exclusions ADD COLUMN message TEXT NOT NULL DEFAULT '';
ALTER TABLE memory_ranges ADD COLUMN checks TEXT NOT NULL DEFAULT '[]';
-- v3 identified remote sessions by instance/project/session. Preserve published
-- revisions verbatim, but collapse mutable controls by instance/session.
CREATE TEMP TABLE moved AS
 WITH old AS (SELECT session,substr(session,8) AS rest FROM memory_sessions WHERE session GLOB 'remote/*/*/*'),
 parts AS (SELECT session,substr(rest,1,instr(rest,'/')-1) AS device,substr(rest,instr(rest,'/')+1) AS tail FROM old)
 SELECT session AS old,'remote/'||device||'/'||substr(tail,instr(tail,'/')+1) AS stable,
 'remote/'||device||'/'||substr(tail,1,instr(tail,'/')-1) AS scope FROM parts;
UPDATE memory_exclusions SET session=(SELECT stable FROM moved WHERE old=session) WHERE session IN (SELECT old FROM moved);
UPDATE memory_tasks SET status='cancelled',lease_owner=NULL,lease_until=NULL WHERE id IN
 (SELECT pending FROM memory_sessions JOIN moved ON session=old) AND status IN ('queued','running','waiting_for_source','failed');
INSERT INTO memory_sessions(session,enabled,policy,checkpoint,pending,scope,activated)
 SELECT stable,min(m.enabled),max(m.policy)+1,CASE WHEN count(DISTINCT m.checkpoint)=1 THEN min(m.checkpoint) ELSE '' END,
 coalesce(max(CASE WHEN t.status='committing' THEN m.pending END),''),min(x.scope),coalesce(min(CAST(ss.value AS INTEGER)),0)
 FROM moved x JOIN memory_sessions m ON m.session=x.old LEFT JOIN memory_tasks t ON t.id=m.pending
 LEFT JOIN service_state ss ON ss.key='proactive:'||x.scope GROUP BY stable;
DELETE FROM memory_sessions WHERE session IN (SELECT old FROM moved);
DROP TABLE moved;`,
	5: `
ALTER TABLE documents ADD COLUMN char_count INTEGER NOT NULL DEFAULT 0 CHECK(char_count >= 0);
CREATE TABLE document_stats (
 document_id TEXT PRIMARY KEY REFERENCES documents(id) ON DELETE CASCADE,
 last_accessed_at TEXT,
 access_count INTEGER NOT NULL DEFAULT 0 CHECK(access_count >= 0)
);
INSERT INTO document_stats(document_id) SELECT id FROM documents;
CREATE TRIGGER initialize_document_stats AFTER INSERT ON documents BEGIN
 INSERT INTO document_stats(document_id) VALUES(NEW.id);
END;`,
	6: `
CREATE TABLE memory_embeddings (
 document_id TEXT NOT NULL REFERENCES documents(id) ON DELETE CASCADE,
 model TEXT NOT NULL,
 input_hash TEXT NOT NULL,
 vector BLOB NOT NULL,
 PRIMARY KEY(document_id,model,input_hash)
) WITHOUT ROWID;
CREATE TRIGGER invalidate_embeddings AFTER UPDATE OF status,version,content_hash ON documents
WHEN NEW.status!='active' OR NEW.version!=OLD.version OR NEW.content_hash!=OLD.content_hash
BEGIN
 DELETE FROM memory_embeddings WHERE document_id=NEW.id;
END;`,
}

const schemaV1 = `
CREATE TABLE IF NOT EXISTS documents (
  id TEXT PRIMARY KEY,
  path TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  summary TEXT NOT NULL,
  type TEXT NOT NULL,
  tags_json TEXT NOT NULL DEFAULT '[]',
  links_json TEXT NOT NULL DEFAULT '[]',
  sources_json TEXT NOT NULL DEFAULT '[]',
  visibility TEXT NOT NULL CHECK (visibility IN ('private', 'allowlist', 'public')),
  status TEXT NOT NULL CHECK (status IN ('active', 'pending_review', 'updating', 'archived', 'deleted')),
  content_hash TEXT NOT NULL,
  version INTEGER NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  verified_at TEXT,
  applicability_json TEXT NOT NULL DEFAULT '{}',
  valid_from TEXT,
  valid_until TEXT,
  deleted_at TEXT
);

CREATE TABLE IF NOT EXISTS attachments (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id),
  relative_path TEXT NOT NULL UNIQUE,
  original_name TEXT NOT NULL,
  media_type TEXT,
  size_bytes INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  extraction_status TEXT NOT NULL DEFAULT 'not_started'
    CHECK (extraction_status IN ('not_started', 'available', 'unsupported', 'failed')),
  extracted_text_path TEXT,
  extraction_hash TEXT,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS revisions (
  id TEXT PRIMARY KEY,
  document_id TEXT NOT NULL REFERENCES documents(id),
  base_version INTEGER,
  new_version INTEGER NOT NULL,
  operation TEXT NOT NULL,
  reason TEXT,
  source_task_id TEXT,
  before_hash TEXT,
  after_hash TEXT NOT NULL,
  snapshot_path TEXT NOT NULL,
  metadata_json TEXT NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE(document_id, new_version)
);

CREATE TABLE IF NOT EXISTS memory_tasks (
  id TEXT PRIMARY KEY,
  request_key TEXT NOT NULL UNIQUE,
  kind TEXT NOT NULL CHECK (kind IN ('submit', 'maintenance')),
  status TEXT NOT NULL CHECK (status IN ('queued', 'running', 'waiting_for_source', 'committing', 'completed', 'failed', 'cancelled')),
  priority INTEGER NOT NULL DEFAULT 50,
  content TEXT,
  hint TEXT,
  caller_id TEXT NOT NULL,
  source_client TEXT,
  source_session_id TEXT,
  source_message_id TEXT,
  source_boundary TEXT,
  target_document_id TEXT,
  requested_visibility TEXT NOT NULL DEFAULT 'private'
    CHECK (requested_visibility IN ('private', 'allowlist', 'public')),
  attachments_json TEXT NOT NULL DEFAULT '[]',
  attempts INTEGER NOT NULL DEFAULT 0,
  lease_until TEXT,
  lease_owner TEXT,
  result_documents_json TEXT NOT NULL DEFAULT '[]',
  result_summary TEXT,
  result_uncertainties_json TEXT NOT NULL DEFAULT '[]',
  file_operations_json TEXT NOT NULL DEFAULT '[]',
  plan_json TEXT,
  error TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS memory_tasks_ready ON memory_tasks(status, priority, created_at);
CREATE INDEX IF NOT EXISTS revisions_by_document ON revisions(document_id, new_version);
CREATE INDEX IF NOT EXISTS attachments_by_document ON attachments(document_id);
CREATE INDEX IF NOT EXISTS documents_search_scope ON documents(status, visibility, valid_from, valid_until);

CREATE TABLE IF NOT EXISTS audit_events (
  id TEXT PRIMARY KEY,
  actor_type TEXT NOT NULL,
  actor_id TEXT NOT NULL,
  action TEXT NOT NULL,
  target_type TEXT NOT NULL,
  target_id TEXT NOT NULL,
  task_id TEXT,
  details TEXT NOT NULL,
  created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS service_state (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS purge_tombstones (
  document_id TEXT PRIMARY KEY,
  purged_at TEXT NOT NULL,
  purge_event_id TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('pending', 'completed'))
);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_fts USING fts5(
  record_kind UNINDEXED,
  record_id UNINDEXED,
  document_id UNINDEXED,
  version UNINDEXED,
  valid_from UNINDEXED,
  valid_until UNINDEXED,
  section,
  char_start UNINDEXED,
  char_end UNINDEXED,
  source_locator UNINDEXED,
  title,
  tags,
  summary,
  body,
  tokenize = 'unicode61'
);
`
