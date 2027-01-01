package service

import (
	"context"
	"fmt"
	"time"

	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
)

func (s *Service) RebuildFTS(ctx context.Context) error {
	start := time.Now()
	logger := logging.FromContext(ctx, "service.maintenance")
	logger.Info("rebuild FTS started", "event", "rebuild_fts_started")
	if err := s.rebuildAllFTS(); err != nil {
		logger.Error("rebuild FTS failed", "event", "rebuild_fts_failed", "error_kind", ErrorKind(err))
		return err
	}
	logger.Info("rebuild FTS completed", "event", "rebuild_fts_completed", "duration_ms", time.Since(start).Milliseconds())
	return nil
}

func (s *Service) EnsureWeeklyMaintenanceTask(ctx context.Context) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	nowStr := now()
	last, _ := s.GetState(s.store.DB, "last_maintenance_check")
	if last != "" {
		if t, err := time.Parse(time.RFC3339Nano, last); err == nil && time.Since(t) < 7*24*time.Hour {
			return false, nil
		}
	}
	tx, err := s.store.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	cutoff, err := s.GetState(tx, "last_maintenance_success")
	if err != nil {
		return false, err
	}
	if cutoff == "" {
		cutoff = time.Now().UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
	}
	previousDue, err := s.GetState(tx, "last_maintenance_due")
	if err != nil {
		return false, err
	}
	due := time.Now().UTC().Add(7 * 24 * time.Hour).Format("2006-01-02")
	var count int
	var candidates string
	err = tx.QueryRow(`SELECT count(*),json_group_array(id) FROM documents
		WHERE status='active'
		  AND (updated_at >= ? OR (valid_until > ? AND valid_until <= ?))`, cutoff, previousDue, due).Scan(&count, &candidates)
	if err != nil {
		return false, err
	}
	created := false
	if count > 0 {
		year, week := time.Now().UTC().ISOWeek()
		bucket := fmt.Sprintf("%d-W%02d", year, week)
		reqKey := "maintenance-" + bucket
		var existing int
		if err = tx.QueryRow(`SELECT count(*) FROM memory_tasks WHERE request_key=? OR (kind='maintenance' AND source_session_id IS NULL AND status IN ('queued','running','committing'))`, reqKey).Scan(&existing); err != nil {
			return false, err
		}
		if existing == 0 {
			taskID := ids.New("tsk")
			content := fmt.Sprintf("每周增量核对：检查 %s 以来新增或修改的知识，以及有效期在 %s 前到期的条目，核对来源失效、明显重复、索引状态和事实冲突。只在有证据时提交修订或归档计划。", cutoff[:10], due)
			_, err := tx.Exec(`INSERT INTO memory_tasks(id,request_key,kind,status,priority,content,hint,caller_id,requested_visibility,attachments_json,attempts,result_documents_json,result_uncertainties_json,file_operations_json,created_at,updated_at)
				VALUES(?,?,'maintenance','queued',80,?,?,?,?, '[]',0,'[]','[]','[]',?,?)`,
				taskID, reqKey, content, "候选文档编号："+candidates, "system", "private", nowStr, nowStr)
			if err != nil {
				return false, err
			}
			if err := s.Audit(tx, "service", "owner", "maintenance_task_created", "task", taskID, taskID, map[string]any{"candidates": count}); err != nil {
				return false, err
			}
			logging.FromContext(ctx, "service.maintenance").Info("weekly maintenance task created", "event", "weekly_task_created",
				"task_id", taskID, "candidate_documents", count)
			created = true
		}
	} else if err = maintenanceCheckpoint(s, tx, nowStr, due); err != nil {
		return false, err
	}
	if err := s.SetState(tx, "last_maintenance_check", nowStr); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return created, nil
}

func maintenanceCheckpoint(s *Service, tx DBTX, stamp, due string) error {
	if err := s.SetState(tx, "last_maintenance_success", stamp); err != nil {
		return err
	}
	return s.SetState(tx, "last_maintenance_due", due)
}
