package service

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gocat/internal/memory/model"
)

type aiTransport func(*http.Request) (*http.Response, error)

func (fn aiTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestWorkersAIProtocol(t *testing.T) {
	if unsafeEmbeddingText("max_output_tokens: 4096") {
		t.Fatal("token count misclassified as credential")
	}
	account := strings.Repeat("a", 32)
	s, _, _ := newTestService(t)
	s.cfg.CloudflareAccountID = account
	s.cfg.WorkersAIToken = "fake-test-credential"
	if s.PrepareSemanticSearch() != nil {
		t.Fatal("credentials alone must not opt in")
	}
	s.cfg.SemanticEnabled = true
	if s.PrepareSemanticSearch() == nil {
		t.Fatal("missing loop")
	}
	w := &workersAI{account: account, token: s.cfg.WorkersAIToken, client: &http.Client{}}
	calls := 0
	w.client.Transport = aiTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != "https://api.cloudflare.com/client/v4/accounts/"+account+"/ai/run/"+encoderModel || r.Header.Get("Authorization") != "Bearer "+w.token {
			t.Error("incorrect Workers AI request")
		}
		var payload map[string][]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 1 {
			t.Fatal("unexpected body")
		}
		kind := "documents"
		if calls == 2 {
			kind = "queries"
		}
		if len(payload[kind]) != 3-calls {
			t.Fatalf("wrong %s batch", kind)
		}
		var data []vector
		for i := range payload[kind] {
			v := vector{}
			v[i] = 2
			data = append(data, v)
		}
		b, _ := json.Marshal(map[string]any{"success": true, "result": map[string]any{"data": data}})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, nil
	})
	rows, err := w.encode(t.Context(), "documents", []string{"旅行", "做饭"})
	if err != nil || len(rows) != 2 || rows[1][1] != 1 {
		t.Fatalf("normalization or row order: %v", err)
	}
	idx := &semanticIndex{encode: w.encode}
	for range 2 {
		if v := idx.query(t.Context(), "travel"); v == nil || v[0] != 1 {
			t.Fatal("bad query")
		}
	}
	if idx.query(t.Context(), "password: fake-value") != nil || idx.query(t.Context(), "CF_API_TOKEN_WORKERAI=example") != nil || idx.query(t.Context(), w.token) != nil || calls != 2 {
		t.Fatal("query cache or credential guard failed")
	}
	for _, body := range []string{`{}`, `{"success":false}`, `{"success":true,"result":{"data":[[1]]}}`, `{"success":true,"result":{"data":[]}}`} {
		w.retryAt = time.Time{}
		w.client.Transport = aiTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		if _, err = w.encode(t.Context(), "queries", []string{"test"}); err == nil {
			t.Fatal("accepted malformed response")
		}
	}
}

func TestHybridSearchLifecycle(t *testing.T) {
	s, _, allowed := newTestService(t)
	ctx := t.Context()
	att := filepath.Join(allowed, "guide.txt")
	var text strings.Builder
	for i := range 20 {
		fmt.Fprintf(&text, "段落编号%d%s", i, strings.Repeat("普通说明", 90))
	}
	text.WriteString("温度调节说明")
	if err := os.WriteFile(att, []byte(text.String()), 0600); err != nil {
		t.Fatal(err)
	}
	id := submitTask(t, s, model.SubmitInput{Content: "保存说明书", Attachments: []model.AttachmentInput{{Path: att, OriginalName: "guide.txt", MediaType: "text/plain"}}})
	claimTask(t, s, id, WorkerOwner)
	status := applyPlan(t, s, id, WorkerOwner, model.WritePlan{Summary: "添加笔记", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("家用电器"), Summary: pstr("冰箱说明书"), Type: pstr("note"), Tags: ptags([]string{"设备"}), Body: pstr("# 使用\n冷藏食物"),
	}}})
	doc := status.Documents[0]
	stale, err := s.GetDocument(ctx, doc.ID)
	if err != nil {
		t.Fatal(err)
	}
	stale.Version--
	s.markDrift(&stale, "hash_mismatch")
	if d, err := s.GetDocument(ctx, doc.ID); err != nil || d.Status != "active" {
		t.Fatal("stale query quarantined new revision")
	}
	var batches, queries atomic.Int32
	fn := func(ctx context.Context, kind string, texts []string) ([]*vector, error) {
		if kind == "queries" {
			queries.Add(1)
		} else {
			batch := batches.Add(1)
			if batch == 2 {
				return nil, ErrUnavailable
			}
			if batch > 2 && strings.Contains(texts[0], "冰箱说明书") {
				t.Fatal("replayed completed batch")
			}
		}
		if len(texts) > embeddingBatch {
			t.Error("batch exceeded limit")
		}
		var list []*vector
		for _, x := range texts {
			v := &vector{0, 1}
			if strings.Contains(x, "温度调节") || strings.Contains(x, "冰箱") || strings.Contains(x, "temperature") {
				v = &vector{1, 0}
			}
			list = append(list, v)
		}
		return list, nil
	}
	s.semantic = &semanticIndex{encode: fn}
	if n, err := s.refreshSemantic(ctx); err == nil || n != 0 {
		t.Fatal("partial index published")
	}
	var saved int
	if err := s.store.DB.QueryRow(`SELECT COUNT(*) FROM memory_embeddings`).Scan(&saved); err != nil || saved != embeddingBatch {
		t.Fatalf("persisted batch: %d, %v", saved, err)
	}
	if n, err := s.refreshSemantic(ctx); err != nil || n != 1 || batches.Load() < 2 {
		t.Fatalf("index %d: %v batches=%d", n, err, batches.Load())
	}
	before := batches.Load()
	s.semantic = &semanticIndex{encode: fn}
	if _, err := s.refreshSemantic(ctx); err != nil || batches.Load() != before {
		t.Fatalf("cache not reused: %v", err)
	}
	search := func(req model.SearchRequest) []model.SearchResult {
		t.Helper()
		hits, err := s.Search(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return hits
	}
	req := model.SearchRequest{Query: "adjust temperature", Tags: []string{"设备"}}
	hits := search(req)
	if len(hits) != 1 || hits[0].DocumentID != doc.ID || hits[0].AttachmentID == "" || hits[0].CharStart == 0 || !strings.Contains(hits[0].Snippet, "温度调节") {
		t.Fatalf("incorrect semantic attachment: %+v", hits)
	}
	if len(search(model.SearchRequest{Query: req.Query, Type: []string{"research"}})) != 0 || len(search(model.SearchRequest{Query: req.Query, Tags: []string{"不存在"}})) != 0 {
		t.Fatal("filter bypass")
	}
	before = queries.Load()
	search(model.SearchRequest{Query: "historic temperature", AsOf: "2025-01-01"})
	if queries.Load() != before {
		t.Fatal("historical query sent to AI")
	}
	if len(search(model.SearchRequest{Query: "zzqxv98765 temperature"})) != 0 {
		t.Fatal("missing identifier matched")
	}
	s.semantic.encode = func(context.Context, string, []string) ([]*vector, error) { return nil, ErrUnavailable }
	if len(search(model.SearchRequest{Query: "冰箱说明书"})) != 1 {
		t.Fatal("FTS fallback failed")
	}
	s.semantic.encode = fn
	for _, change := range []string{"version=version+1", "status='archived'", "status='deleted'"} {
		if _, err := s.store.DB.Exec(`UPDATE documents SET `+change+` WHERE id=?`, doc.ID); err != nil {
			t.Fatal(err)
		}
		if len(search(req)) != 0 {
			t.Fatalf("stale vector returned after %s", change)
		}
		var n int
		if err := s.store.DB.QueryRow(`SELECT COUNT(*) FROM memory_embeddings`).Scan(&n); err != nil || n != 0 {
			t.Fatal("stale persisted vector")
		}
		if change == "version=version+1" {
			if _, err := s.refreshSemantic(ctx); err != nil || len(search(req)) != 1 {
				t.Fatal("could not reuse unchanged parts")
			}
		}
	}
}

func TestSemanticQueryTimeout(t *testing.T) {
	s, _, _ := newTestService(t)
	var calls atomic.Int32
	w := &workersAI{account: strings.Repeat("a", 32), token: "mock-token", client: &http.Client{
		Transport: aiTransport(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}),
	}}
	s.semantic = &semanticIndex{encode: w.encode}
	for _, q := range []string{"slow query", "subsequent query"} {
		if _, err := s.Search(t.Context(), model.SearchRequest{Query: q}); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("expected timeout followed by cooldown")
	}
}

func TestSensitiveDocumentStaysLocal(t *testing.T) {
	s, _, _ := newTestService(t)
	id := submitTask(t, s, model.SubmitInput{Content: "保存说明书"})
	claimTask(t, s, id, WorkerOwner)
	doc := applyPlan(t, s, id, WorkerOwner, model.WritePlan{Summary: "新增", Operations: []model.PlanOperation{{
		Action: "create", Title: pstr("本地文档"), Summary: pstr("仅用于测试"), Type: pstr("note"), Body: pstr("CF_API_TOKEN_WORKERAI=sample"),
	}}}).Documents[0]
	s.semantic = &semanticIndex{encode: func(_ context.Context, kind string, _ []string) ([]*vector, error) {
		if kind != "queries" {
			t.Error("sensitive content was sent")
		}
		return []*vector{{1}}, nil
	}}
	for range 2 {
		if n, err := s.refreshSemantic(t.Context()); err != nil || n != 0 {
			t.Fatalf("exclusion: %d, %v", n, err)
		}
		if entry, ok := s.semantic.docs.Load(doc.ID); !ok || len(entry.(*indexedDocument).parts) > 0 {
			t.Fatal("exclusion not remembered")
		}
		hits, err := s.Search(t.Context(), model.SearchRequest{Query: "本地文档"})
		if err != nil || len(hits) != 1 {
			t.Fatal("excluded document lost FTS")
		}
	}
}

func TestLongQueryCannotOverrideSemanticMatchWithRawBM25(t *testing.T) {
	s, _, _ := newTestService(t)
	s.semantic = &semanticIndex{}
	lex := map[string]*searchCandidate{}
	var ids []string
	for i, title := range []string{"文件上传", "其他说明"} {
		id := submitTask(t, s, model.SubmitInput{Content: title, SourceMessageID: fmt.Sprintf("q%d", i)})
		claimTask(t, s, id, WorkerOwner)
		doc := applyPlan(t, s, id, WorkerOwner, model.WritePlan{Summary: "新增", Operations: []model.PlanOperation{{
			Action: "create", Title: pstr(title), Summary: pstr(title), Type: pstr("note"), Body: pstr(title),
		}}}).Documents[0]
		d, err := s.GetDocument(t.Context(), doc.ID)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
		s.semantic.docs.Store(d.ID, &indexedDocument{version: d.Version, hash: d.ContentHash, parts: []indexedPart{{v: &vector{0.6 - float32(i)*0.1, 0.25}}}})
		if i == 1 {
			lex[d.ID] = &searchCandidate{doc: d, bestRank: -35}
		}
	}
	req := model.SearchRequest{Query: "How do I upload files to the remote memory service?"}
	if got := s.fuseSearch(&vector{1}, req, "2027-01-01", lex, ids[1:]); len(got) == 0 || got[0] != ids[0] {
		t.Fatalf("raw BM25 dominated: %v", got)
	}
	lex = map[string]*searchCandidate{ids[1]: {doc: lex[ids[1]].doc, bestRank: -35}}
	if got := s.fuseSearch(&vector{0, 1}, req, "2027-01-01", lex, ids[1:]); len(got) != 0 {
		t.Fatal("weak incidental overlap returned")
	}
}
