package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
)

func TestRemoteDevices(t *testing.T) {
	s, svc, cfg, rt := newTestAPI(t)
	if rt.remoteLn != nil {
		t.Fatal("remote enabled by default")
	}
	cfg.RemoteMCPHost = "memory.example.org"
	cfg.RemoteMCPPort = "4101"
	if err := validateRemote(cfg); err != nil {
		t.Fatal(err)
	}
	bad := cfg
	bad.PublicAddr = "0.0.0.0:4100"
	if validateRemote(bad) == nil || validateRemote(config.Config{RemoteMCPPort: "4101"}) == nil {
		t.Fatal("accepted incomplete or unsafe config")
	}
	s = New(svc, cfg)
	handler := s.RemoteHandler()
	dir := filepath.Join(cfg.DataDir, "config", "devices")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	register := func(name string) string {
		token := name + "." + strings.Repeat("a", 64)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(token)))), 0600); err != nil {
			t.Fatal(err)
		}
		return token
	}
	home, office := register("home"), register("office")
	check := func(path, token, proto string) int {
		r := httptest.NewRequest("POST", "http://memory.example.org"+path, nil)
		r.Header.Set("X-Forwarded-Proto", proto)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	if got := check("/v1/increments", home, "https"); got != 401 {
		t.Fatalf("ordinary MCP granted collector rights: %d", got)
	}
	for _, path := range []string{"/internal/mcp", "/internal/increment", "/api/tools/memory_submit", "/status", "/backup", "/health"} {
		if check(path, home, "https") != 404 {
			t.Fatal(path)
		}
	}
	if check("/mcp", home, "http") != 403 || check("/mcp", cfg.ToolToken, "https") != 401 || check("/mcp", "home."+strings.Repeat("b", 64), "https") != 401 {
		t.Fatal("transport/auth")
	}
	gateway := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = cfg.RemoteMCPHost
		r.Header.Set("X-Forwarded-Proto", "https")
		handler.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	ctx := context.Background()
	connect := func(token string) *mcp.ClientSession {
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: gateway.URL + "/mcp", DisableStandaloneSSE: true, HTTPClient: &http.Client{Transport: authRoundTripper{token: token, base: gateway.Client().Transport}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	a, b := connect(home), connect(office)
	defer a.Close()
	defer b.Close()
	tools, err := a.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	if tags, err := a.CallTool(ctx, &mcp.CallToolParams{Name: "memory_tags", Arguments: map[string]any{}}); err != nil || tags.IsError {
		t.Fatal(tags, err)
	}
	rejected, err := a.CallTool(ctx, &mcp.CallToolParams{Name: "memory_submit", Arguments: map[string]any{"content": "禁止附件", "attachments": []any{map[string]string{"path": "/tmp/a"}}}})
	if err == nil && !rejected.IsError {
		t.Fatal("remote path accepted")
	}
	for _, bad := range []map[string]any{
		{"name": "../x", "text": "x"}, {"name": "doc.md", "base64": "!"},
		{"name": "x", "text": "a", "base64": "YQ=="}, {"name": "x"},
		{"name": "x.json", "text": `{"password":"test"}`},
		{"name": "x.bin", "base64": base64.StdEncoding.EncodeToString([]byte("password=test"))},
	} {
		rejected, err = a.CallTool(ctx, &mcp.CallToolParams{Name: "memory_submit", Arguments: map[string]any{"content": "存档", "attachments": []any{bad}}})
		if err == nil && !rejected.IsError {
			t.Fatal("invalid upload accepted")
		}
	}
	const evidence = "工作端验收：蓝色铅笔每盒37支"
	md := strings.Repeat("中", 5500) + "验收完成\n"
	const report = `{"count":37}`
	binary := []byte{255}
	files := []map[string]string{{"name": "报告.md", "text": md}, {"name": "evidence.json", "base64": base64.StdEncoding.EncodeToString([]byte(report))}, {"name": "data.bin", "base64": base64.StdEncoding.EncodeToString(binary)}}
	req := &mcp.CallToolParams{Name: "memory_submit", Arguments: map[string]any{"content": "请记住蓝色铅笔", "context": evidence, "attachments": files}}
	result, err := a.CallTool(ctx, req)
	if err != nil || result.IsError {
		t.Fatalf("submit: %v %v", result, err)
	}
	retry, err := a.CallTool(ctx, req)
	if err != nil || retry.IsError || mcpText(t, retry) != mcpText(t, result) {
		t.Fatalf("duplicate: %v", err)
	}
	files[0]["text"] = "updated"
	changed, err := a.CallTool(ctx, req)
	if err != nil || changed.IsError || mcpText(t, changed) == mcpText(t, result) {
		t.Fatalf("different bytes deduplicated: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "home")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ListTools(ctx, nil); err == nil {
		t.Fatal("revocation ineffective")
	}
	result, err = b.CallTool(ctx, &mcp.CallToolParams{Name: "memory_search", Arguments: map[string]any{"query": "蓝色铅笔"}})
	if err != nil || result.IsError || !strings.Contains(mcpText(t, result), "蓝色铅笔") || strings.Contains(mcpText(t, result), "37支") {
		t.Fatalf("search: %v %v", result, err)
	}
	task, err := svc.ClaimTask(ctx, service.WorkerOwner, 900)
	if err != nil || task.SourceClient != "remote:home" || task.SourceSessionID != "" {
		t.Fatalf("source: %+v %v", task, err)
	}
	if len(task.Attachments) != 3 {
		t.Fatal("missing staged files")
	}
	read := func(i, offset int) (service.AttachmentPage, error) {
		page, e := s.internalAttachmentRead(ctx, attachmentReadInput{TaskID: task.ID, AttachmentID: task.Attachments[i].ID, Offset: offset})
		if e != nil {
			return service.AttachmentPage{}, e
		}
		return page.(service.AttachmentPage), nil
	}
	first, e := read(0, 0)
	if e != nil || first.NextOffset == 0 {
		t.Fatal("missing next offset", e)
	}
	last, e := read(0, first.NextOffset)
	if e != nil || last.NextOffset != 0 || first.Text+last.Text != md {
		t.Fatal("incorrect UTF-8 pagination", e)
	}
	if page, e := read(1, 0); e != nil || page.Text != report {
		t.Fatal("json read", e)
	}
	if _, e := read(2, 0); e == nil {
		t.Fatal("binary exposed as text")
	}
	if _, e := read(0, 1); e == nil {
		t.Fatal("accepted invalid UTF-8 offset")
	}
	if e := svc.CompleteTaskNoWrite(ctx, task.ID, service.WorkerOwner, "done", nil, nil); e == nil {
		t.Fatal("uploaded files discarded")
	}
	got, err := s.internalTaskGet(ctx, TaskIDInput{TaskID: task.ID})
	if err != nil || got.(model.Task).ContextText != evidence || got.(model.Task).Content != "请记住蓝色铅笔" {
		t.Fatalf("missing evidence: %v", err)
	}
	if _, err = s.internalSourceRead(ctx, SourceReadInput{TaskID: task.ID}); err == nil {
		t.Fatal("remote source read allowed")
	}
	if st, e := svc.TaskStatus(ctx, task.ID); e != nil || st.Task.ContextText != "" {
		t.Fatal("public status exposed context", e)
	}
	var plan PlanSubmitInput
	if err = json.Unmarshal([]byte(`{"summary":"整理验收结果","operations":[{"action":"create","title":"蓝色铅笔","summary":"验收结果","body":"每盒37支"}]}`), &plan); err != nil {
		t.Fatal(err)
	}
	plan.TaskID = task.ID
	plan.Operations[0].AttachmentIDs = []string{}
	if _, err = s.internalPlanSubmit(ctx, plan); err == nil {
		t.Fatal("allowed dropped files")
	}
	plan.Operations[0].AttachmentIDs = nil
	if _, err = s.internalPlanSubmit(ctx, plan); err != nil {
		t.Fatal(err)
	}
	if _, e := read(0, 0); e == nil {
		t.Fatal("completed task readable")
	}
	st, e := svc.TaskStatus(ctx, task.ID)
	if e != nil || len(st.Documents) != 1 {
		t.Fatal("missing document", e)
	}
	doc, e := svc.ReadDocument(ctx, model.ReadRequest{DocumentID: st.Documents[0].ID})
	if e != nil || len(doc.Attachments) != 3 {
		t.Fatal("missing originals", e)
	}
	want := map[string]string{"报告.md": md, "evidence.json": report, "data.bin": string(binary)}
	for _, att := range doc.Attachments {
		data, e := os.ReadFile(filepath.Join(cfg.DataDir, att.RelativePath))
		if e != nil || string(data) != want[att.OriginalName] {
			t.Fatal("bytes changed", e)
		}
		delete(want, att.OriginalName)
	}
	if len(want) != 0 {
		t.Fatal("missing file")
	}
	t.Run("client script", func(t *testing.T) {
		name := "python3"
		if runtime.GOOS == "windows" {
			name = "python"
		}
		python, e := exec.LookPath(name)
		if e != nil {
			t.Skip(name + " unavailable")
		}
		dir := t.TempDir()
		ca := filepath.Join(dir, "ca.pem")
		if e = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: gateway.Certificate().Raw}), 0600); e != nil {
			t.Fatal(e)
		}
		file := filepath.Join(dir, "真实文档.md")
		if e = os.WriteFile(file, []byte(md), 0600); e != nil {
			t.Fatal(e)
		}
		cmd := exec.CommandContext(t.Context(), python, "../../../scripts/submit-files.py", "--content", "请保存这份文档", file)
		cmd.Env = []string{"SSL_CERT_FILE=" + ca, "MEMORY_DEVICE_TOKEN=" + office, "MEMORY_MCP_URL=" + gateway.URL + "/mcp", "PYTHONUTF8=1"}
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("submit script: %v %s", e, out)
		}
		var sub service.SubmitResult
		if e = json.Unmarshal(out, &sub); e != nil {
			t.Fatal(e)
		}
		got, e := svc.GetTaskForAgent(ctx, sub.TaskID)
		if e != nil || len(got.Attachments) != 1 || got.Attachments[0].OriginalName != "真实文档.md" || got.Attachments[0].ContentHash != fmt.Sprintf("%x", sha256.Sum256([]byte(md))) {
			t.Fatal("uploaded file mismatch", e)
		}
	})
	for range 80 {
		if check("/mcp", "", "https") == 429 {
			return
		}
	}
	t.Fatal("missing rate limit")
}
