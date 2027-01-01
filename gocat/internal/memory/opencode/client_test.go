package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadSessionReturnsLatestBoundaryHistoryAcrossPagesAndContinuesOlder(t *testing.T) {
	type queryRecord struct{ cursor, order string }
	var queries []queryRecord
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/session/ses_test/message" {
			http.NotFound(w, r)
			return
		}
		cursor := r.URL.Query().Get("cursor")
		order := r.URL.Query().Get("order")
		queries = append(queries, queryRecord{cursor: cursor, order: order})
		if cursor != "" && order != "" {
			http.Error(w, `{"message":"Cursor cannot be combined with order"}`, http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch cursor {
		case "":
			if order != "desc" {
				http.Error(w, "first page must request latest-first", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{
				"data":[{"id":"m4","type":"user","text":"提交后的消息不应出现","time":{"created":4}}],
				"cursor":{"previous":null,"next":"older-1"}
			}`))
		case "older-1":
			_, _ = w.Write([]byte(`{
				"data":[
					{"id":"m3","type":"assistant","content":[{"type":"text","text":"提交边界消息"}],"time":{"created":3}},
					{"id":"m2","type":"assistant","content":[{"type":"text","text":"提交边界前的回答"}],"time":{"created":2}}
				],
				"cursor":{"previous":"newer-1","next":"older-2"}
			}`))
		case "older-2":
			_, _ = w.Write([]byte(`{
				"data":[{"id":"m1","type":"user","text":"更早的背景","time":{"created":1}}],
				"cursor":{"previous":"older-1","next":null}
			}`))
		default:
			http.Error(w, "unexpected cursor", http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL, "", "")
	page1, err := client.ReadSession(context.Background(), "ses_test", "m3", "", 20)
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if page1["has_more"] != true || page1["next_cursor"] != "older-2" {
		t.Fatalf("unexpected pagination metadata: %+v", page1)
	}
	first, _ := json.Marshal(page1["messages"])
	if !strings.Contains(string(first), "提交边界前的回答") || !strings.Contains(string(first), "提交边界消息") {
		t.Fatalf("missing latest boundary history: %s", first)
	}
	if strings.Contains(string(first), "提交后的消息") {
		t.Fatalf("messages after boundary leaked: %s", first)
	}
	if !strings.Contains(string(first), `"m2"`) || !strings.Contains(string(first), `"m3"`) ||
		strings.Index(string(first), `"m2"`) > strings.Index(string(first), `"m3"`) {
		t.Fatalf("messages should be chronological inside a page: %s", first)
	}
	page2, err := client.ReadSession(context.Background(), "ses_test", "m3", "older-2", 20)
	if err != nil {
		t.Fatalf("older page: %v", err)
	}
	if page2["has_more"] != false || !strings.Contains(fmt.Sprint(page2["messages"]), "更早的背景") {
		t.Fatalf("unexpected older page: %+v", page2)
	}
	if len(queries) != 3 || queries[0].cursor != "" || queries[0].order != "desc" {
		t.Fatalf("unexpected requests: %+v", queries)
	}
	if queries[1].cursor != "older-1" || queries[1].order != "" || queries[2].cursor != "older-2" || queries[2].order != "" {
		t.Fatalf("cursor requests must not include order: %+v", queries)
	}
}

func TestReadSessionMissingBoundaryFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","type":"user","text":"没有边界"}],"cursor":{"previous":null,"next":null}}`))
	}))
	defer srv.Close()
	client := NewClient(srv.URL, "", "")
	if _, err := client.ReadSession(context.Background(), "ses_test", "m_missing", "", 20); err == nil {
		t.Fatal("missing boundary should fail instead of returning unbounded history")
	}
}

func TestReadSessionSanitizesJSONCredentialsInToolOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"data":[{
				"id":"m1",
				"type":"assistant",
				"content":[{"type":"tool","name":"bash","state":{"status":"completed","input":{"command":"echo ok"},"content":[{"text":"{\"password\":\"hunter2\",\"note\":\"保留这条说明\"}"}]}}],
				"time":{"created":1}
			}],
			"cursor":{"previous":null,"next":null}
		}`))
	}))
	defer srv.Close()
	client := NewClient(srv.URL, "", "")
	page, err := client.ReadSession(context.Background(), "ses_test", "", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(page["messages"])
	if strings.Contains(string(b), "hunter2") {
		t.Fatalf("JSON credential leaked in source history: %s", b)
	}
	if !strings.Contains(string(b), "保留这条说明") {
		t.Fatalf("unrelated tool output was dropped: %s", b)
	}
}

func TestReadSessionExtractsLinksFromVisibleHistory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{
			"data":[{
				"id":"m1",
				"type":"assistant",
				"content":[
					{"type":"text","text":"参考 https://en.uesp.net/wiki/Skyrim:Daedric_Quests 和 https://magicskyrim.net/archives/14533，重复 https://magicskyrim.net/archives/14533。"},
					{"type":"tool","name":"webfetch","state":{"status":"completed","input":{"url":"https://en.uesp.net/wiki/Skyrim:Daedric_Artifacts"},"content":[{"type":"text","text":"来源 https://magicskyrim.net/archives/14533。"}]}}
				],
				"time":{"created":1}
			}],
			"cursor":{"previous":null,"next":null}
		}`))
	}))
	defer srv.Close()
	client := NewClient(srv.URL, "", "")
	page, err := client.ReadSession(context.Background(), "ses_test", "", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	msgs, _ := page["messages"].([]map[string]any)
	if len(msgs) != 1 {
		t.Fatalf("unexpected messages: %+v", page)
	}
	links, _ := msgs[0]["links"].([]string)
	want := []string{
		"https://en.uesp.net/wiki/Skyrim:Daedric_Quests",
		"https://magicskyrim.net/archives/14533",
		"https://en.uesp.net/wiki/Skyrim:Daedric_Artifacts",
	}
	if len(links) != len(want) {
		t.Fatalf("unexpected links: %+v", links)
	}
	for i, w := range want {
		if links[i] != w {
			t.Fatalf("link[%d]=%q want %q (all: %+v)", i, links[i], w, links)
		}
	}
}

func TestWaitUsesTaskContextNotShortRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/experimental/session/ses_test/wait" {
			http.NotFound(w, r)
			return
		}
		time.Sleep(80 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	client := NewClient(srv.URL, "", "")
	client.HTTP.Timeout = 20 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := client.Wait(ctx, "ses_test"); err != nil {
		t.Fatalf("long wait should ignore short normal request timeout: %v", err)
	}
}
