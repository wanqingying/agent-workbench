package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenEscapedPath(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := "知识库 # 100%"
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := os.Stat(filepath.Join(dir, "knowledge.db")); err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := s.DB.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatal(mode, err)
	}
}

func TestUpgradeV3RemoteIdentity(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(schemaV1 + migrations[2] + migrations[3] + `PRAGMA user_version=3;
 INSERT INTO memory_sessions(session,enabled,policy,checkpoint) VALUES('remote/pc/a/ses',0,1,'idle'),('remote/pc/b/ses',1,0,'idle'),('local',1,0,'local-idle');
 INSERT INTO memory_exclusions(session,started) VALUES('remote/pc/a/ses',42);`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var ok bool
	err = st.DB.QueryRow(`SELECT EXISTS(SELECT 1 FROM memory_sessions m JOIN memory_exclusions x USING(session) WHERE session='remote/pc/ses' AND NOT enabled AND policy=2 AND checkpoint='idle' AND started=42) AND EXISTS(SELECT 1 FROM memory_sessions WHERE session='local' AND checkpoint='local-idle')`).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestUpgradeV1KeepsExistingQueue(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "knowledge.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(schemaV1 + `PRAGMA user_version=1;
 INSERT INTO memory_tasks(id,request_key,kind,status,caller_id,content,created_at,updated_at)
 VALUES('old','old','submit','queued','owner','用户原话','2026','2026');`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		st, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		var version int
		if err = st.DB.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != SchemaVersion {
			t.Fatalf("%v %d", err, version)
		}
		task, err := GetTask(st.DB, "old")
		var evidence string
		if e := st.DB.QueryRow("SELECT context_text FROM memory_tasks WHERE id='old'").Scan(&evidence); e != nil || evidence != "" {
			t.Fatalf("unexpected migrated context: %q %v", evidence, e)
		}
		if err != nil || task.Status != "queued" || task.Content != "用户原话" {
			t.Fatalf("old submission lost: %v %+v", err, task)
		}
		if err = st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
