package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestTags(t *testing.T) {
	s, _, _ := newTestService(t)
	ctx := context.Background()
	_, err := s.store.DB.Exec(`INSERT INTO documents
		(id,path,title,summary,type,tags_json,visibility,status,content_hash,version,created_at,updated_at,valid_from,valid_until)
		SELECT id,id,id,'','note',tags,'private',status,'',1,'','',start,stop FROM (
			SELECT 'a' id,'["Godot","3D建模","建模方法","Godot"]' tags,'active' status,date('now') start,date('now') stop
			UNION ALL SELECT 'b','["Godot","动画"]','active',NULL,NULL
			UNION ALL SELECT 'c','["隐藏"]','archived',NULL,NULL
			UNION ALL SELECT 'd','["隐藏"]','pending_review',NULL,NULL
			UNION ALL SELECT 'e','["隐藏"]','deleted',NULL,NULL
			UNION ALL SELECT 'f','["隐藏"]','active',NULL,'2000-01-01'
			UNION ALL SELECT 'g','["隐藏"]','active','2999-01-01',NULL
		)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q    TagQuery
		want TagPage
	}{
		{TagQuery{Limit: 2}, TagPage{[]TagCount{{"Godot", 2}, {"3D建模", 1}}, 2}},
		{TagQuery{Limit: 2, Offset: 2}, TagPage{[]TagCount{{"动画", 1}, {"建模方法", 1}}, 0}},
		{TagQuery{RelatedTo: "3D建模"}, TagPage{[]TagCount{{"Godot", 1}, {"建模方法", 1}}, 0}},
		{TagQuery{Query: "建模", RelatedTo: "Godot"}, TagPage{[]TagCount{{"3D建模", 1}, {"建模方法", 1}}, 0}},
		{TagQuery{Query: "%"}, TagPage{[]TagCount{}, 0}},
		{TagQuery{RelatedTo: "godot"}, TagPage{[]TagCount{}, 0}},
	} {
		if got, err := s.Tags(ctx, tc.q); err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: got %+v, %v; want %+v", tc.q, got, err, tc.want)
		}
	}
	for _, q := range []TagQuery{{Offset: -1}, {Limit: -1}, {Limit: 101}} {
		if _, err := s.Tags(ctx, q); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", q, err)
		}
	}
}
