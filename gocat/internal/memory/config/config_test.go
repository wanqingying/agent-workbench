package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManagerModel(t *testing.T) {
	t.Setenv("MEMORY_PROJECT_DIR", t.TempDir())
	t.Setenv("MEMORY_PROACTIVE_DIRECTORY", "")
	for _, mode := range []string{"", "server", "client"} {
		t.Setenv("MEMORY_MODE", mode)
		for _, model := range []string{"", "test/custom"} {
			t.Setenv("MEMORY_AGENT_MODEL", model)
			want := model
			if mode != "client" && model == "" {
				want = "openai/gpt-6.3-astra"
			}
			if cfg, err := Read(); err != nil || cfg.OpenCodeAgentModel != want {
				t.Fatalf("mode=%q model=%q: got %q, want %q, err=%v", mode, model, cfg.OpenCodeAgentModel, want, err)
			}
		}
	}
}

func TestAllProjectsIsCenterOnly(t *testing.T) {
	t.Setenv("MEMORY_PROJECT_DIR", t.TempDir())
	t.Setenv("MEMORY_MODE", "server")
	t.Setenv("MEMORY_PROACTIVE_DIRECTORY", "*")
	if cfg, err := Read(); err != nil || cfg.ProactiveDirectory != AllProjects {
		t.Fatalf("center scope: %q %v", cfg.ProactiveDirectory, err)
	}
	t.Setenv("MEMORY_MODE", "client")
	if _, err := Read(); err == nil {
		t.Fatal("client accepted center scope")
	}
}

func TestReadProjectEnv(t *testing.T) {
	root := t.TempDir()
	t.Setenv("MEMORY_PROJECT_DIR", root)
	t.Setenv("OPENCODE_SERVER_PASSWORD", "inherited")
	for _, key := range []string{"MEMORY_DATA_DIR", "OPENCODE_URL"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	settings := "MEMORY_DATA_DIR='test data'\nOPENCODE_URL=http://localhost:4321/\nOPENCODE_SERVER_PASSWORD=file\n"
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.OpenCodePassword != "inherited" || cfg.OpenCodeURL != "http://localhost:4321" {
		t.Fatal("process environment or explicit URL did not take precedence")
	}
	if cfg.DataDir != filepath.Join(root, "test data") {
		t.Fatal("relative path did not resolve against project root")
	}
	if _, err := os.Stat(cfg.DataDir); !os.IsNotExist(err) {
		t.Fatal("reading plugin settings should not initialize service data")
	}
}

func TestServePort(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"/bin/opencode", "serve", "--hostname", "127.0.0.1", "--port", "44515"}, "44515"},
		{[]string{"opencode", "serve", "--port=4321"}, "4321"},
		{[]string{"other", "serve", "--port=4321"}, ""},
		{[]string{"opencode", "serve", "--port=65536"}, ""},
	} {
		if got := servePort(tc.args); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.args, got, tc.want)
		}
	}
}
