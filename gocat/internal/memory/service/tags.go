package service

import (
	"context"
	"fmt"
	"strings"
)

type TagQuery struct {
	Query     string `json:"query,omitempty" jsonschema:"标签名包含的文字，英文忽略大小写"`
	RelatedTo string `json:"related_to,omitempty" jsonschema:"按原值指定一个标签，只统计同篇出现的其他标签"`
	Limit     int    `json:"limit,omitempty" jsonschema:"默认 20，最多 100"`
	Offset    int    `json:"offset,omitempty" jsonschema:"跳过的标签数，默认 0"`
}

type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

type TagPage struct {
	Tags       []TagCount `json:"tags"`
	NextOffset int        `json:"next_offset,omitempty"`
}

func (s *Service) Tags(ctx context.Context, q TagQuery) (TagPage, error) {
	page := TagPage{Tags: []TagCount{}}
	if q.Offset < 0 || q.Limit < 0 || q.Limit > 100 {
		return page, fmt.Errorf("%w: offset must be nonnegative and limit must be 0..100", ErrInvalid)
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	rows, err := s.store.DB.QueryContext(ctx, `
		SELECT t.value, count(DISTINCT d.id) AS n
		FROM documents d, json_each(d.tags_json) t
		WHERE d.status='active'
		  AND (COALESCE(d.valid_from,'')='' OR d.valid_from<=date('now'))
		  AND (COALESCE(d.valid_until,'')='' OR d.valid_until>=date('now'))
		  AND t.type='text' AND trim(t.value)<>''
		  AND instr(lower(t.value),lower(?1))>0
		  AND (?2='' OR (t.value<>?2 AND EXISTS (SELECT 1 FROM json_each(d.tags_json) WHERE value=?2)))
		GROUP BY t.value ORDER BY n DESC, t.value LIMIT ?3 OFFSET ?4`,
		strings.TrimSpace(q.Query), q.RelatedTo, q.Limit+1, q.Offset)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Tags) == q.Limit {
			page.NextOffset = q.Offset + q.Limit
			break
		}
		var item TagCount
		if err := rows.Scan(&item.Tag, &item.Count); err != nil {
			return page, err
		}
		page.Tags = append(page.Tags, item)
	}
	return page, rows.Err()
}
