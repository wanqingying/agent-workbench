package opencode

import (
	"strings"
	"testing"

	"gocat/internal/memory/model"
)

func TestSelectionOnlyForAutomaticIncrements(t *testing.T) {
	for _, session := range []string{"ses_local", "remote/home/ses_remote"} {
		task := model.Task{ID: "tsk_test", SourceSessionID: session, Kind: "maintenance", SourceClient: "increment"}
		prompt := IncrementPrompt(task, "attempt_test")
		for _, want := range []string{"快进合并", "维护入口", "启动顺序", "memory_task_complete", "reason", "memory_source_read", "attempt_test"} {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s: missing %s", session, want)
			}
		}
	}
	if strings.Contains(taskPrompt(model.Task{Kind: "submit", Content: "请保存此次快进合并记录"}), incrementSelection) {
		t.Fatal("explicit saves must not inherit automatic selection")
	}
}
