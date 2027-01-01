package service

import (
	"strings"
	"testing"
)

func TestCredentialDetection(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"普通知识：部署前先运行测试。", false},
		{"password: hunter2", true},
		{"Authorization: Bearer abcdefghijklmnop", true},
		{"api_key=sk-1234567890abcdefghijklmnop", true},
		{"-----BEGIN OPENSSH PRIVATE KEY-----\nabc", true},
		{"token mention without value", false},
		{`{"api_key": "supersecretvalue", "password": "hunter2"}`, true},
		{`{"Authorization":"Bearer abcdefghijklmnop"}`, true},
	}
	for _, tc := range cases {
		if got := ContainsLikelySecret(tc.text); got != tc.want {
			t.Errorf("ContainsLikelySecret(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestSanitizeEvidenceRedactsJSONCredentialsWithoutDroppingOtherFields(t *testing.T) {
	input := `{"api_key": "supersecretvalue", "password": "hunter2", "note": "普通调研记录"}`
	got := SanitizeEvidence(input)
	if strings.Contains(got, "supersecretvalue") || strings.Contains(got, "hunter2") {
		t.Fatalf("JSON credentials survived sanitization: %s", got)
	}
	if !strings.Contains(got, "普通调研记录") {
		t.Fatalf("unrelated field was removed: %s", got)
	}
	if !ContainsLikelySecret(`password: "hunter2"`) {
		t.Fatal("quoted password assignment was not detected")
	}
}

func TestExplicitPurgeIntentGuard(t *testing.T) {
	positives := []string{
		"请彻底删除这篇资料", "把这条记录永久删除", "这篇资料不可恢复，删掉吧",
		"please permanently delete this document", "make sure this is unrecoverable",
	}
	for _, s := range positives {
		if !HasExplicitPurgeIntent(s) {
			t.Errorf("expected explicit purge intent: %q", s)
		}
	}
	negatives := []string{
		"删除这条记录", "请遗忘这篇资料", "归档这篇手册", "把这篇资料移到回收站",
		"忘记之前说过的这个习惯", "route this to soft delete",
	}
	for _, s := range negatives {
		if HasExplicitPurgeIntent(s) {
			t.Errorf("ordinary deletion was misclassified as permanent purge: %q", s)
		}
	}
}
