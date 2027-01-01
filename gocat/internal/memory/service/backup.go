package service

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
	"gocat/internal/memory/store"
)

type backupFileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupManifest struct {
	SchemaVersion int               `json:"schema_version"`
	BackupID      string            `json:"backup_id"`
	CreatedAt     string            `json:"created_at"`
	SnapshotSeq   int64             `json:"snapshot_seq"`
	DocumentIDs   []string          `json:"document_ids"`
	Files         []backupFileEntry `json:"files"`
	ArchiveSHA256 string            `json:"archive_sha256"`
	ArchiveSize   int64             `json:"archive_size"`
}

type BackupResult struct {
	BackupID  string `json:"backup_id"`
	Archive   string `json:"archive_key"`
	Manifest  string `json:"manifest_key"`
	Size      int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
	Retained  int    `json:"retained"`
	CreatedAt string `json:"created_at"`
}

func backupArchiveKey(id string) string  { return "backups/" + id + "/backup.tar.gz" }
func backupManifestKey(id string) string { return "backups/" + id + "/manifest.json" }

func (s *Service) BackupNow(ctx context.Context) (res BackupResult, err error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	logger := logging.FromContext(ctx, "service.backup")
	if s.objects == nil {
		logger.Error("backup failed", "event", "backup_failed", "reason", "no_object_store")
		return BackupResult{}, fmt.Errorf("%w: no backup object store configured", ErrUnavailable)
	}
	backupID := ids.New("bk")
	stage := "purge_markers"
	start := time.Now()
	logger.Info("backup started", "event", "backup_started", "backup_id", backupID)
	defer func() {
		if err != nil {
			logger.Error("backup failed", "event", "backup_failed", "backup_id", backupID, "stage", stage, "duration_ms", time.Since(start).Milliseconds(), "error_kind", ErrorKind(err))
		} else {
			logger.Info("backup completed", "event", "backup_completed", "backup_id", backupID,
				"size_bytes", res.Size, "retained", res.Retained, "duration_ms", time.Since(start).Milliseconds())
		}
	}()
	createdAt := now()
	tmpDir := filepath.Join(s.cfg.DataDir, "tmp", "backup-"+backupID)
	payloadDir := filepath.Join(tmpDir, "payload")
	archivePath := filepath.Join(tmpDir, "backup.tar.gz")
	defer os.RemoveAll(tmpDir)

	s.writeMu.Lock()
	if err := s.syncPurgeMarkersLocked(ctx); err != nil {
		s.writeMu.Unlock()
		return BackupResult{}, fmt.Errorf("ensure purge markers before backup: %w", err)
	}
	stage = "snapshot"
	manifest, err := s.buildBackupSnapshotLocked(backupID, createdAt, payloadDir)
	seqToSave := manifest.SnapshotSeq
	if err == nil {
		_, err = s.store.DB.Exec(`INSERT INTO service_state(key,value,updated_at) VALUES('backup_seq',?,?)
			ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, fmt.Sprint(seqToSave), now())
	}
	s.writeMu.Unlock()
	if err != nil {
		return BackupResult{}, err
	}
	logger.Info("backup snapshot captured", "event", "backup_snapshot_captured", "backup_id", backupID,
		"files", len(manifest.Files), "documents", len(manifest.DocumentIDs), "snapshot_seq", seqToSave)
	stage = "archive"
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupResult{}, err
	}
	if err := atomicWriteFile(filepath.Join(payloadDir, "manifest.json"), manifestBytes, 0o600); err != nil {
		return BackupResult{}, err
	}
	archiveHash, archiveSize, err := createBackupArchive(payloadDir, archivePath)
	if err != nil {
		return BackupResult{}, err
	}
	manifest.ArchiveSHA256 = archiveHash
	manifest.ArchiveSize = archiveSize
	sidecar, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return BackupResult{}, err
	}
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		return BackupResult{}, err
	}
	archKey := backupArchiveKey(backupID)
	manKey := backupManifestKey(backupID)
	stage = "upload_archive"
	if err := putVerified(ctx, s.objects, archKey, archiveBytes, "application/gzip"); err != nil {
		return BackupResult{}, err
	}
	stage = "upload_manifest"
	if err := putVerified(ctx, s.objects, manKey, sidecar, "application/json"); err != nil {
		return BackupResult{}, err
	}
	stage = "retention"
	s.writeMu.Lock()
	retained, err := s.pruneBackupsLocked(ctx)
	s.writeMu.Unlock()
	if err != nil {
		return BackupResult{}, err
	}
	return BackupResult{
		BackupID: backupID, Archive: archKey, Manifest: manKey, Size: archiveSize,
		SHA256: archiveHash, Retained: len(retained), CreatedAt: createdAt,
	}, nil
}

func (s *Service) buildBackupSnapshotLocked(backupID, createdAt, payloadDir string) (backupManifest, error) {
	if err := os.MkdirAll(payloadDir, 0o700); err != nil {
		return backupManifest{}, err
	}
	dbDest := filepath.Join(payloadDir, "knowledge.db")
	// VACUUM INTO produces a consistent snapshot of the database, including WAL state.
	if _, err := s.store.DB.Exec(`VACUUM INTO '` + strings.ReplaceAll(dbDest, "'", "''") + `'`); err != nil {
		return backupManifest{}, fmt.Errorf("database snapshot: %w", err)
	}
	// Copy persistent file trees at the same write barrier.
	for _, dir := range []string{"documents", "trash", "inbox"} {
		src := filepath.Join(s.cfg.DataDir, dir)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := copyTree(src, filepath.Join(payloadDir, dir)); err != nil {
			return backupManifest{}, err
		}
	}
	var seq int64
	_ = s.store.DB.QueryRow(`SELECT COALESCE(CAST(value AS INTEGER),0) FROM service_state WHERE key='backup_seq'`).Scan(&seq)
	seq++
	docRows, err := s.store.DB.Query(`SELECT id FROM documents ORDER BY id`)
	if err != nil {
		return backupManifest{}, err
	}
	docIDs := []string{}
	for docRows.Next() {
		var id string
		if err := docRows.Scan(&id); err != nil {
			docRows.Close()
			return backupManifest{}, err
		}
		docIDs = append(docIDs, id)
	}
	if err := docRows.Err(); err != nil {
		docRows.Close()
		return backupManifest{}, err
	}
	docRows.Close()
	files := []backupFileEntry{}
	err = filepath.WalkDir(payloadDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in backup payload: %s", path)
		}
		rel, err := filepath.Rel(payloadDir, path)
		if err != nil {
			return err
		}
		h, err := sha256File(path)
		if err != nil {
			return err
		}
		st, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, backupFileEntry{Path: filepath.ToSlash(rel), Size: st.Size(), SHA256: h})
		return nil
	})
	if err != nil {
		return backupManifest{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return backupManifest{
		SchemaVersion: store.SchemaVersion, BackupID: backupID, CreatedAt: createdAt,
		SnapshotSeq: seq, DocumentIDs: docIDs, Files: files,
	}, nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink in persistent data: %s", path)
		}
		return copyFileAtomic(path, target, 0o600)
	})
}

func createBackupArchive(payloadDir, archivePath string) (string, int64, error) {
	out, err := os.OpenFile(archivePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", 0, err
	}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(payloadDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(payloadDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if d.IsDir() {
			hdr.Name += "/"
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			return nil
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, f)
		f.Close()
		return copyErr
	})
	if err != nil {
		_ = tw.Close()
		_ = gz.Close()
		_ = out.Close()
		return "", 0, err
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = out.Close()
		return "", 0, err
	}
	if err := gz.Close(); err != nil {
		_ = out.Close()
		return "", 0, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return "", 0, err
	}
	if err := out.Close(); err != nil {
		return "", 0, err
	}
	h, err := sha256File(archivePath)
	if err != nil {
		return "", 0, err
	}
	st, err := os.Stat(archivePath)
	if err != nil {
		return "", 0, err
	}
	return h, st.Size(), nil
}

func (s *Service) pruneBackupsLocked(ctx context.Context) ([]backupManifest, error) {
	objs, err := s.objects.List(ctx, "backups/")
	if err != nil {
		return nil, err
	}
	type group struct {
		archive  string
		manifest string
	}
	groups := map[string]*group{}
	for _, o := range objs {
		rest := strings.TrimPrefix(o.Key, "backups/")
		parts := strings.SplitN(rest, "/", 2)
		if len(parts) != 2 {
			continue
		}
		g := groups[parts[0]]
		if g == nil {
			g = &group{}
			groups[parts[0]] = g
		}
		switch parts[1] {
		case "backup.tar.gz":
			g.archive = o.Key
		case "manifest.json":
			g.manifest = o.Key
		}
	}
	var valid []*group
	var manifests []backupManifest
	for id, g := range groups {
		if g.manifest == "" {
			// Orphan archive from interrupted upload.
			if g.archive != "" {
				_ = s.objects.Delete(ctx, g.archive)
			}
			delete(groups, id)
			continue
		}
		b, err := s.objects.Get(ctx, g.manifest)
		if err != nil {
			return nil, err
		}
		var m backupManifest
		if err := json.Unmarshal(b, &m); err != nil {
			_ = s.objects.Delete(ctx, g.manifest)
			if g.archive != "" {
				_ = s.objects.Delete(ctx, g.archive)
			}
			delete(groups, id)
			continue
		}
		valid = append(valid, g)
		manifests = append(manifests, m)
	}
	sort.Slice(manifests, func(i, j int) bool { return manifests[i].CreatedAt > manifests[j].CreatedAt })
	retain := s.cfg.BackupRetain
	if retain < 1 {
		retain = 7
	}
	var retained []backupManifest
	var retainedGroups []*group
	for i, m := range manifests {
		if i < retain {
			retained = append(retained, m)
			for _, g := range valid {
				if strings.HasSuffix(g.manifest, "/"+m.BackupID+"/manifest.json") {
					retainedGroups = append(retainedGroups, g)
					break
				}
			}
		}
	}
	deleteIDs := map[string]bool{}
	for _, m := range retained {
		deleteIDs[m.BackupID] = true
	}
	for _, g := range valid {
		if g.archive != "" && strings.HasSuffix(g.manifest, "/manifest.json") {
			id := strings.TrimSuffix(strings.TrimPrefix(g.manifest, "backups/"), "/manifest.json")
			if !deleteIDs[id] {
				_ = s.objects.Delete(ctx, g.archive)
				_ = s.objects.Delete(ctx, g.manifest)
			}
		}
	}
	// Prune purge markers only after old backups have been deleted.
	if err := s.prunePurgeMarkersLocked(ctx, retained); err != nil {
		return nil, err
	}
	return retained, nil
}

func extractBackupArchive(archivePath, dest string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(filepath.FromSlash(hdr.Name))
		if name == "." || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) || filepath.IsAbs(name) {
			return fmt.Errorf("unsafe archive path %q", hdr.Name)
		}
		target := filepath.Join(dest, name)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, io.LimitReader(tr, hdr.Size+1))
			closeErr := out.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("unsupported archive entry type for %q", hdr.Name)
		}
	}
	return nil
}

func (s *Service) RestoreBackup(ctx context.Context, backupID, targetDir string, force bool) (err error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	logger := logging.FromContext(ctx, "service.backup")
	start := time.Now()
	logger.Info("restore started", "event", "restore_started", "backup_id", backupID, "target_dir", targetDir, "force", force)
	defer func() {
		if err != nil {
			logger.Error("restore failed", "event", "restore_failed", "backup_id", backupID, "duration_ms", time.Since(start).Milliseconds(), "error_kind", ErrorKind(err))
		} else {
			logger.Info("restore completed", "event", "restore_completed", "backup_id", backupID, "duration_ms", time.Since(start).Milliseconds())
		}
	}()
	if s.objects == nil {
		return fmt.Errorf("%w: no backup object store configured", ErrUnavailable)
	}
	manBytes, err := s.objects.Get(ctx, backupManifestKey(backupID))
	if err != nil {
		return fmt.Errorf("read backup manifest: %w", err)
	}
	var manifest backupManifest
	if err := json.Unmarshal(manBytes, &manifest); err != nil {
		return err
	}
	logger.Info("restore manifest loaded", "event", "restore_manifest_loaded", "backup_id", backupID,
		"documents", len(manifest.DocumentIDs), "files", len(manifest.Files), "created_at", manifest.CreatedAt)
	archiveBytes, err := s.objects.Get(ctx, backupArchiveKey(backupID))
	if err != nil {
		return err
	}
	if int64(len(archiveBytes)) != manifest.ArchiveSize || sha256Hex(archiveBytes) != manifest.ArchiveSHA256 {
		return fmt.Errorf("archive verification failed")
	}
	parent := filepath.Dir(targetDir)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(parent, ".memory-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	archivePath := filepath.Join(tmpDir, "backup.tar.gz")
	if err := os.WriteFile(archivePath, archiveBytes, 0o600); err != nil {
		return err
	}
	payload := filepath.Join(tmpDir, "payload")
	if err := os.MkdirAll(payload, 0o700); err != nil {
		return err
	}
	if err := extractBackupArchive(archivePath, payload); err != nil {
		return err
	}
	for _, f := range manifest.Files {
		p := filepath.Join(payload, filepath.FromSlash(f.Path))
		st, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("restored file missing %s: %w", f.Path, err)
		}
		if st.Size() != f.Size {
			return fmt.Errorf("restored file size mismatch %s", f.Path)
		}
		h, err := sha256File(p)
		if err != nil || h != f.SHA256 {
			return fmt.Errorf("restored file hash mismatch %s", f.Path)
		}
	}
	inner, err := os.ReadFile(filepath.Join(payload, "manifest.json"))
	if err != nil {
		return err
	}
	var innerManifest backupManifest
	if err := json.Unmarshal(inner, &innerManifest); err != nil {
		return err
	}
	if innerManifest.BackupID != manifest.BackupID || len(innerManifest.Files) != len(manifest.Files) {
		return fmt.Errorf("manifest mismatch inside archive")
	}
	// Fetch purge markers before replacing target directory. A missing
	// marker is allowed for backups created before markers were introduced,
	// but any other read/decoding error must fail closed to avoid
	// resurrecting permanently purged documents.
	var markers []purgeMarker
	mb, found, err := getOptionalObject(ctx, s.objects, purgeMarkerKey)
	if err != nil {
		return fmt.Errorf("read purge markers: %w", err)
	}
	if found {
		var mf purgeMarkerFile
		if err := json.Unmarshal(mb, &mf); err != nil {
			return fmt.Errorf("decode purge markers: %w", err)
		}
		markers = mf.Markers
		logger.Info("restore purge markers loaded", "event", "restore_purge_markers_loaded", "count", len(markers))
	}
	if exists, _ := os.Stat(targetDir); exists != nil {
		if !force {
			entries, _ := os.ReadDir(targetDir)
			if len(entries) > 0 {
				return fmt.Errorf("%w: target directory is not empty; use --force to replace", ErrConflict)
			}
		} else {
			entries, _ := os.ReadDir(targetDir)
			for _, e := range entries {
				if err := os.RemoveAll(filepath.Join(targetDir, e.Name())); err != nil {
					return err
				}
			}
		}
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}
	err = filepath.WalkDir(payload, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(payload, path)
		if err != nil {
			return err
		}
		if rel == "." || rel == "manifest.json" {
			return nil
		}
		dst := filepath.Join(targetDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o700)
		}
		return os.Rename(path, dst)
	})
	if err != nil {
		return err
	}
	// Apply purge markers against the restored data before it can be served.
	cfg := s.cfg
	cfg.DataDir = targetDir
	cfg.BackupDir = filepath.Join(targetDir, "backups")
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	st2, err := store.Open(targetDir)
	if err != nil {
		return err
	}
	svc2 := New(cfg, st2)
	if err := svc2.SetState(st2.DB, "restore_review", backupID); err != nil {
		st2.Close()
		return err
	}
	if err := svc2.ApplyPurgeMarkers(ctx, markers); err != nil {
		st2.Close()
		return err
	}
	if err := svc2.rebuildOrVerifyAfterRestore(ctx); err != nil {
		st2.Close()
		return err
	}
	if err := st2.Close(); err != nil {
		return err
	}
	_ = s
	_ = sql.ErrNoRows
	_ = hex.EncodeToString
	_ = model.Document{}
	_ = time.Now
	return nil
}

func (s *Service) rebuildOrVerifyAfterRestore(ctx context.Context) error {
	start := time.Now()
	logger := logging.FromContext(ctx, "service.backup")
	logger.Info("post-restore verification started", "event", "restore_verify_started")
	// Rebuild derived index from restored files to guard against index drift.
	if err := s.rebuildAllFTS(); err != nil {
		logger.Error("post-restore verification failed", "event", "restore_verify_failed", "error_kind", ErrorKind(err))
		return err
	}
	logger.Info("post-restore verification completed", "event", "restore_verify_completed", "duration_ms", time.Since(start).Milliseconds())
	return nil
}

func getOptionalObject(ctx context.Context, store ObjectStore, key string) ([]byte, bool, error) {
	data, err := store.Get(ctx, key)
	if err == nil {
		return data, true, nil
	}
	if errors.Is(err, ErrObjectNotFound) {
		return nil, false, nil
	}
	return nil, false, err
}
