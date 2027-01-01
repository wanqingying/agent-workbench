package store

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"
)

// Use the committed snapshot even if an external edit has changed document.md.
// Never publish a partial migration when a historical body is unavailable.
func backfillCharCounts(tx *sql.Tx, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	rows, err := tx.Query(`SELECT id,snapshot_path,after_hash FROM revisions`)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := make(map[string]int)
	for rows.Next() {
		var id, path, hash string
		if err := rows.Scan(&id, &path, &hash); err != nil {
			return err
		}
		body, err := root.ReadFile(filepath.FromSlash(path))
		if err != nil {
			return fmt.Errorf("revision %s: %w", id, err)
		}
		if fmt.Sprintf("%x", sha256.Sum256(body)) != hash {
			return fmt.Errorf("revision %s: snapshot hash mismatch", id)
		}
		counts[id] = utf8.RuneCount(body)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, count := range counts {
		if _, err := tx.Exec(`UPDATE revisions SET metadata_json=json_set(metadata_json,'$.char_count',?) WHERE id=?`, count, id); err != nil {
			return err
		}
	}
	// A new document in a pending commit has no revision yet. Finalization
	// computes its count from the installed body, including on recovery.
	_, err = tx.Exec(`UPDATE documents SET char_count=(
		SELECT json_extract(metadata_json,'$.char_count') FROM revisions
		WHERE document_id=documents.id AND new_version=documents.version AND after_hash=documents.content_hash
	) WHERE status <> 'updating' OR EXISTS (SELECT 1 FROM revisions WHERE document_id=documents.id)`)
	return err
}
