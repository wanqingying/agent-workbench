package service

import (
	"encoding/json"
	"fmt"
	"time"
)

type DailyActivity struct {
	Day      string `json:"day"`
	Inputs   int    `json:"input"`
	Outputs  int    `json:"output"`
	Tasks    int    `json:"measured_tasks"`
	Sessions int    `json:"measured_sessions"`
}

func (s *Service) Daily(day string) (DailyActivity, error) {
	out := DailyActivity{Day: day}
	err := s.store.DB.QueryRow(`SELECT coalesce(sum(json_extract(j.value,'$.input')),0),
	coalesce(sum(json_extract(j.value,'$.output')),0),count(distinct t.id),count(distinct t.source_session_id)
	FROM memory_tasks t,json_each(t.usage_json) j WHERE json_extract(j.value,'$.day')=?`, day).Scan(&out.Inputs, &out.Outputs, &out.Tasks, &out.Sessions)
	return out, err
}

// The plugin receives aggregate notices only. Avoid exposing titles, source
// text or failure output from another session.
func (s *Service) Notice() (string, error) { return s.notice("notice") }
func (s *Service) DeviceNotice(instance string) (string, error) {
	if !identifier.MatchString(instance) {
		return "", ErrInvalid
	}
	return s.notice("notice:" + instance)
}
func (s *Service) notice(key string) (string, error) {
	var failed, waiting, late int
	err := s.store.DB.QueryRow(`SELECT count(*) FILTER(WHERE t.status='failed'),
	count(*) FILTER(WHERE t.status='waiting_for_source'),
	count(*) FILTER(WHERE t.status='queued' AND t.created_at<?)
	FROM memory_sessions m JOIN memory_tasks t ON t.id=m.pending WHERE m.enabled`, time.Now().UTC().Add(-24*time.Hour).Format(time.RFC3339Nano)).Scan(&failed, &waiting, &late)
	if err != nil {
		return "", err
	}
	msg := ""
	if failed+waiting+late > 0 {
		msg = fmt.Sprintf("个人记忆：%d 个整理失败、%d 个等待补证、%d 个积压超过一天。可用 memory_activity 查看。", failed, waiting, late)
	}
	if s.cfg.DailyTokens > 0 {
		usage, err := s.Daily(now()[:10])
		if err != nil {
			return "", err
		}
		if usage.Inputs+usage.Outputs >= s.cfg.DailyTokens {
			msg += " 今日记忆软预算已达到，普通整理和周维护延后。"
		}
	}
	for _, item := range []struct{ key, text string }{{"discovery_error", "会话检查异常，已保留原进度。"}, {"backup_error", "定时备份失败，请检查备份日志。"}} {
		v, err := s.GetState(s.store.DB, item.key)
		if err != nil {
			return "", err
		}
		if v != "" {
			msg += " " + item.text
		}
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	last, err := s.GetState(s.store.DB, key)
	if err != nil || last == msg {
		return "", err
	}
	return msg, s.SetState(s.store.DB, key, msg)
}

type Usage struct {
	Day    string `json:"day"`
	Model  string `json:"model"`
	Input  int    `json:"input"`
	Output int    `json:"output"`
	Tokens int    `json:"tokens"`
}

func (s *Service) RecordUsage(task string, usage map[string]Usage) error {
	if len(usage) == 0 {
		return ErrUnavailable
	}
	res, err := s.store.DB.Exec(`UPDATE memory_tasks SET usage_json=json_patch(usage_json,?) WHERE id=?`, mustJSON(usage), task)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

type ActivityQuery struct {
	Task    string `json:"task_id,omitempty"`
	Session string `json:"session_id,omitempty"`
	Since   string `json:"since,omitempty"`
}
type Change struct {
	Task      string          `json:"task_id"`
	Session   string          `json:"session_id,omitempty"`
	Status    string          `json:"status"`
	Updated   string          `json:"updated"`
	Attempts  int             `json:"attempts"`
	Summary   string          `json:"summary,omitempty"`
	Revisions json.RawMessage `json:"revisions"`
	Usage     json.RawMessage `json:"usage"`
}

func (s *Service) Activity(q ActivityQuery) ([]Change, error) {
	if q.Since != "" {
		if _, err := time.Parse("2006-01-02", q.Since); err != nil {
			return nil, ErrInvalid
		}
	}
	rows, err := s.store.DB.Query(`SELECT t.id,coalesce(t.source_session_id,''),t.status,t.updated_at,t.attempts,
 CASE WHEN EXISTS(SELECT 1 FROM revisions r JOIN documents d ON d.id=r.document_id WHERE r.source_task_id=t.id AND d.status NOT IN ('active','archived')) THEN '' ELSE coalesce(t.result_summary,'') END,
 (SELECT json_group_array(json_object('document_id',r.document_id,'before',r.base_version,'after',r.new_version,'current',d.version,'operation',r.operation,'sources',json_extract(r.metadata_json,'$.sources')))
 FROM revisions r JOIN documents d ON d.id=r.document_id WHERE r.source_task_id=t.id AND d.status IN ('active','archived')),nullif(t.usage_json,'{}')
 FROM memory_tasks t WHERE (?='' OR t.id=?) AND (?='' OR t.source_session_id=?) AND t.updated_at>=? ORDER BY t.updated_at DESC LIMIT 30`, q.Task, q.Task, q.Session, q.Session, q.Since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		var c Change
		var rev, usage []byte
		if err = rows.Scan(&c.Task, &c.Session, &c.Status, &c.Updated, &c.Attempts, &c.Summary, &rev, &usage); err != nil {
			return nil, err
		}
		c.Revisions = rev
		c.Usage = usage
		out = append(out, c)
	}
	return out, rows.Err()
}
