package opencode

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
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
	cfgInfo, err := os.Stat(info.Config)
	if err != nil {
		t.Fatal(err)
	}
	if cfgInfo.Mode().Perm() != 0o600 {
		t.Fatalf("generated config should be 0600, got %o", cfgInfo.Mode().Perm())
	}
	agentInfo, err := os.Stat(info.AgentFile)
	if err != nil {
		t.Fatal(err)
	}
	if agentInfo.Mode().Perm() != 0o600 {
		t.Fatalf("generated agent should be 0600, got %o", agentInfo.Mode().Perm())
	}
}
