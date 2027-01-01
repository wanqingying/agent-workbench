package api

import (
	"encoding/json"
	"testing"
	"time"

	"gocat/internal/memory/model"
)

func TestAdminCommandAndEdits(t *testing.T) {
	_, svc, cfg, _ := newTestAPI(t)
	post := func(route, session, token string, args any, want int) []byte {
		t.Helper()
		code, raw := httpPost(t, cfg.PublicURL+"/internal/admin/"+route, token, args, map[string]string{
			"X-Memory-Source-Session-ID": session, "X-Memory-Source-Message-ID": "msg_test"})
		if code != want {
			t.Fatalf("%s: got %d want %d: %s", route, code, want, raw)
		}
		return []byte(raw)
	}
	on := map[string]bool{"enabled": true}
	post("control", "ses_a", cfg.ToolToken, on, 401)
	post("control", "ses_a", cfg.InternalToken, on, 401)
	enable := func() string {
		var g struct {
			Token string
			Until time.Time
		}
		if err := json.Unmarshal(post("control", "ses_a", cfg.AdminToken, on, 200), &g); err != nil || g.Token == "" || time.Until(g.Until) < 29*time.Minute || time.Until(g.Until) > 30*time.Minute {
			t.Fatal("bad grant")
		}
		return g.Token
	}
	token := enable()
	status := map[string]string{"action": "status"}
	post("edit", "ses_b", token, status, 403)
	post("edit", "ses_a", cfg.ToolToken, status, 403)
	token2 := enable()
	post("edit", "ses_a", token, status, 403)
	edit := func(op map[string]any, want int) model.Task {
		t.Helper()
		raw := post("edit", "ses_a", token2, map[string]any{"action": "apply", "content": "整理测试笔记", "plan": map[string]any{"summary": "手动编辑", "operations": []any{op}}}, want)
		var out model.TaskStatusResult
		if want == 200 && (json.Unmarshal(raw, &out) != nil || out.Task.Status != "completed" || len(out.Task.ResultDocuments) != 1) {
			t.Fatalf("unexpected: %s", raw)
		}
		return out.Task
	}
	create := map[string]any{"action": "create", "title": "测试笔记", "summary": "测试概要", "body": "原文", "type": "note"}
	created := edit(create, 200)
	id := created.ResultDocuments[0]
	if retry := edit(create, 200); retry.ID != created.ID || retry.ResultDocuments[0] != id {
		t.Error("retry created another task or document")
	}
	op := map[string]any{"action": "update", "document_id": id, "base_version": 1, "body": "第二版"}
	update := edit(op, 200)
	if edit(op, 200).ID != update.ID {
		t.Fatal("update retry lost task identity")
	}
	op["body"] = "过期修改"
	edit(op, 409)
	post("edit", "ses_a", token2, map[string]string{"action": "undo", "original_task_id": update.ID, "content": "撤销修改"}, 200)
	doc, err := svc.ReadDocument(t.Context(), model.ReadRequest{DocumentID: id})
	if err != nil || doc.Document.Version != 3 || doc.Body != "原文" {
		t.Fatalf("undo: %q %v", doc.Body, err)
	}
	edit(map[string]any{"action": "archive", "document_id": id, "base_version": 3}, 200)
	edit(map[string]any{"action": "update", "document_id": id, "base_version": 4}, 200)
	edit(map[string]any{"action": "soft_delete", "document_id": id, "base_version": 5}, 200)
	post("edit", "ses_a", token2, map[string]string{"action": "read", "document_id": id}, 200)
	edit(map[string]any{"action": "restore", "document_id": id, "base_version": 6}, 200)
	edit(map[string]any{"action": "archive", "document_id": id, "base_version": 7}, 200)
	reopen := edit(map[string]any{"action": "update", "document_id": id, "base_version": 8, "body": "重新激活"}, 200)
	post("edit", "ses_a", token2, map[string]string{"action": "undo", "original_task_id": reopen.ID, "content": "撤销激活"}, 200)
	doc, err = svc.ReadDocument(t.Context(), model.ReadRequest{DocumentID: id})
	if err != nil || doc.Document.Status != "archived" || doc.Body != "原文" {
		t.Fatalf("undo archive state: %s %q %v", doc.Document.Status, doc.Body, err)
	}
	edit(map[string]any{"action": "purge", "document_id": id}, 400)
	edit(map[string]any{"action": "update", "visibility": "public", "document_id": id, "base_version": 10}, 403)
	post("control", "ses_a", cfg.AdminToken, map[string]bool{"enabled": false}, 200)
	edit(op, 403)
	token2 = enable()
	p, err := svc.SetPolicy("ses_a", 0, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	edit(op, 403)
	post("control", "ses_a", cfg.AdminToken, on, 403)
	if _, err := svc.SetPolicy("ses_a", p.Version, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	edit(op, 403)
}

func TestAdminMergeUndo(t *testing.T) {
	_, svc, cfg, _ := newTestAPI(t)
	token, _, err := svc.SetAdmin("ses_merge", true)
	if err != nil {
		t.Fatal(err)
	}
	send := func(args any, want int) model.Task {
		t.Helper()
		code, raw := httpPost(t, cfg.PublicURL+"/internal/admin/edit", token, args, map[string]string{
			"X-Memory-Source-Session-ID": "ses_merge", "X-Memory-Source-Message-ID": "msg_merge"})
		var out model.TaskStatusResult
		if code != want || (want == 200 && (json.Unmarshal([]byte(raw), &out) != nil || out.Task.Status != "completed")) {
			t.Fatalf("got %d want %d: %s", code, want, raw)
		}
		return out.Task
	}
	apply := func(want int, ops ...any) model.Task {
		t.Helper()
		return send(map[string]any{"action": "apply", "content": "整理", "plan": map[string]any{"summary": "整理", "operations": ops}}, want)
	}
	first := apply(200, map[string]any{"action": "create", "title": "A", "summary": "A", "body": "原文 A"})
	a := first.ResultDocuments[0]
	links := []model.Link{{DocumentID: a, Relation: "related"}}
	b := apply(200, map[string]any{"action": "create", "title": "B", "summary": "B", "body": "原文 B", "links": links}).ResultDocuments[0]
	send(map[string]any{"action": "undo", "content": "撤销新建", "original_task_id": first.ID}, 409)
	remove := map[string]any{"action": "soft_delete", "document_id": a, "base_version": 1}
	update := map[string]any{"action": "update", "document_id": b, "base_version": 1, "body": "合并", "links": links}
	apply(400, update, remove)
	update["links"] = []model.Link{}
	merged := apply(200, update, remove)
	undo := map[string]any{"action": "undo", "content": "撤销合并", "original_task_id": merged.ID}
	if send(undo, 200).ID != send(undo, 200).ID {
		t.Fatal("undo retry lost task identity")
	}
	for id, body := range map[string]string{a: "原文 A", b: "原文 B"} {
		doc, err := svc.ReadDocument(t.Context(), model.ReadRequest{DocumentID: id})
		if err != nil || doc.Body != body || doc.Document.Version != 3 || (id == b && (len(doc.Document.Links) != 1 || doc.Document.Links[0] != links[0])) {
			t.Fatalf("merge not reverted: %+v %v", doc, err)
		}
	}
}
