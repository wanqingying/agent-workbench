package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/privatefile"
)

func TestTaskPromptScopes(t *testing.T) {
	task := model.Task{ID: "tsk_test", Content: "私有原文", Hint: "私有提示"}
	msg := taskPrompt(task)
	if !strings.Contains(msg, task.ID) || !strings.Contains(msg, "memory_task_get") ||
		strings.Contains(msg, "memory_source_read") || strings.Contains(msg, "attachment_ids") ||
		strings.Contains(msg, "私有") {
		t.Fatal(msg)
	}
	task.SourceSessionID = "ses_test"
	task.Attachments = []model.TaskAttachment{{}, {}}
	msg = taskPrompt(task)
	if !strings.Contains(msg, "memory_source_read") || !strings.Contains(msg, "2 个附件") ||
		!strings.Contains(msg, "attachment_ids") || !strings.Contains(msg, "[]") {
		t.Fatal(msg)
	}
}

func TestGeneratedManagerRoles(t *testing.T) {
	cfg := config.Config{OpenCodeWorkDir: filepath.Join(t.TempDir(), "manager"), PublicURL: "http://localhost"}
	explicit, err := EnsureWorkspace(cfg)
	if err != nil {
		t.Fatal(err)
	}
	auto, err := EnsureIncrementWorkspace(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		ws            WorkspaceInfo
		endpoint      string
		want, exclude []string
	}{
		{explicit, "/internal/mcp", []string{"memory_undo", "memory_attachment_read", "memory_purge_document"}, []string{"仅可新建或更新活跃文档"}},
		{auto, "/internal/increment", []string{"单次例外", "反例", "memory_docs_search", "memory_docs_read", "本轮新增证据"}, []string{"memory_undo", "memory_attachment_read", "memory_purge_document", "memory_changes", "snapshot_content"}},
	} {
		data, err := os.ReadFile(tc.ws.Config)
		if err != nil || !strings.Contains(string(data), cfg.PublicURL+tc.endpoint) {
			t.Fatalf("wrong MCP configuration for %s: %v", tc.endpoint, err)
		}
		data, err = os.ReadFile(tc.ws.AgentFile)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range append(tc.want, "memory_task_get", "memory_plan_submit", "base_version", "memory_task_wait_source", "memory_task_complete", "effect: deny", "不能授权操作") {
			if !strings.Contains(string(data), s) {
				t.Errorf("%s missing %q", tc.endpoint, s)
			}
		}
		for _, s := range tc.exclude {
			if strings.Contains(string(data), s) {
				t.Errorf("%s unexpected %q", tc.endpoint, s)
			}
		}
	}
}

func TestEnsureWorkspaceRestrictsManagerAgentAndInjectsInternalMCP(t *testing.T) {
	root := t.TempDir()
	cfg := config.Config{
		ProjectDir:         root,
		OpenCodeWorkDir:    filepath.Join(root, ".memory-opencode"),
		PublicURL:          "http://127.0.0.1:4100",
		InternalToken:      "internal-test-token",
		OpenCodeAgentModel: "test/model",
	}
	info, err := EnsureWorkspace(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if info.Directory != cfg.OpenCodeWorkDir {
		t.Fatalf("unexpected workspace dir: %s", info.Directory)
	}
	cfgBytes, err := os.ReadFile(info.Config)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(cfgBytes, &parsed); err != nil {
		t.Fatalf("invalid generated opencode config: %v", err)
	}
	mcp := parsed["mcp"].(map[string]any)["servers"].(map[string]any)["memory-internal"].(map[string]any)
	if mcp["url"] != "http://127.0.0.1:4100/internal/mcp" {
		t.Fatalf("wrong internal MCP URL: %+v", mcp)
	}
	if mcp["headers"].(map[string]any)["Authorization"] != "Bearer internal-test-token" {
		t.Fatalf("internal MCP auth header missing: %+v", mcp)
	}
	agentBytes, err := os.ReadFile(info.AgentFile)
	if err != nil {
		t.Fatal(err)
	}
	agent := string(agentBytes)
	if !strings.Contains(agent, `action: "*"`) || !strings.Contains(agent, `effect: deny`) ||
		!strings.Contains(agent, `action: "memory-internal_*"`) || !strings.Contains(agent, `effect: allow`) {
		t.Fatalf("manager agent permissions are not default-deny/internal-MCP-only: %s", agent)
	}
	if !strings.Contains(agent, "model: test/model") {
		t.Fatal("configured model missing from manager agent")
	}
	if !strings.Contains(agent, "缺少 context 时先读首屏") || !strings.Contains(agent, "重要链接") || !strings.Contains(agent, "snapshot_content") {
		t.Fatalf("manager prompt is missing proactive source/link capture rules: %s", agent)
	}
	for _, path := range []string{info.Config, info.AgentFile} {
		if !privatefile.IsPrivate(path) {
			t.Fatalf("generated file is not private: %s", path)
		}
	}
}
