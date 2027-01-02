package config

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"gocat/internal/memory/privatefile"
)

// AllProjects is a distinct center authorization scope, never a filesystem path.
const AllProjects = "*"

// Keep the two OpenCode locations siblings so they cannot inherit each other's MCP config.
func (c Config) IncrementWorkDir() string { return filepath.Clean(c.OpenCodeWorkDir) + "-increment" }

func (c Config) IncrementToken() string {
	if c.InternalToken == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(c.InternalToken))
	mac.Write([]byte("memory-increment/v1\x00" + c.OpenCodeURL + "\x00" + c.ProactiveDirectory))
	return hex.EncodeToString(mac.Sum(nil))
}

const (
	OwnerID        = "owner"
	DefaultDataDir = "/workspace/.opencode/personal-knowledge"
	R2Endpoint     = "https://12fe5338781939c4d1929577bb948f4f.r2.cloudflarestorage.com"
	R2Bucket       = "agentdocmem"
	R2AccessKeyID  = "b31075f6ed584c44afcad7f303073b76"
	R2Region       = "auto"
)

type Config struct {
	DataDir                string
	ProjectDir             string
	SemanticEnabled        bool
	CloudflareAccountID    string `json:"-"`
	WorkersAIToken         string `json:"-"`
	OpenCodeURL            string
	OpenCodeUsername       string
	OpenCodePassword       string
	PublicAddr             string
	RemoteMCPPort          string
	RemoteMCPHost          string
	PublicURL              string
	OpenCodeAgentModel     string
	InternalSocket         string
	ToolToken              string
	InternalToken          string
	AdminToken             string `json:"-"`
	BackupRetain           int
	BackupDailyUTC         string
	BackupEnabled          bool
	BackupDir              string
	R2Endpoint             string
	R2Bucket               string
	R2AccessKeyID          string
	R2SecretAccessKey      string
	R2Region               string
	WorkerEnabled          bool
	ProactiveDirectory     string
	DailyTokens            int
	WorkerLeaseSeconds     int
	WorkerMaxAttempts      int
	WorkerPollMilliseconds int
	MaintenanceEnabled     bool
	MaintenanceInterval    time.Duration
	OpenCodeWorkDir        string
	AttachmentRoots        []string
	MaxRequestBytes        int64
	MaxAttachmentBytes     int64
	ToolPort               int
	LogDir                 string
	LogLevel               string
	LogRetentionDays       int
	LogConsole             bool
}

func Load() (Config, error) {
	cfg, err := Read()
	if err != nil {
		return Config{}, err
	}
	if err := cfg.EnsureDirs(); err != nil {
		return Config{}, err
	}
	if err := cfg.EnsureTokens(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Read resolves settings without creating a database directory or credentials.
func Read() (Config, error) {
	root, err := projectRoot()
	if err != nil {
		return Config{}, err
	}
	path := filepath.Join(root, ".env")
	if err := godotenv.Load(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		// Parse errors may contain the original line, including credentials.
		return Config{}, fmt.Errorf("cannot read or parse %s", path)
	}
	openCodeURL := envOr("OPENCODE_URL", "")
	if openCodeURL == "" {
		openCodeURL = discoverOpenCode()
	}
	dataDir := envOr("MEMORY_DATA_DIR", DefaultDataDir)
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(root, dataDir)
	}
	cfg := Config{
		DataDir:                dataDir,
		ProjectDir:             envOr("MEMORY_PROJECT_DIR", root),
		SemanticEnabled:        envBool("MEMORY_SEMANTIC_ENABLED", false),
		CloudflareAccountID:    envOr("CLOUDFLARE_ACCOUNT_ID", ""),
		WorkersAIToken:         envOr("CF_API_TOKEN_WORKERAI", ""),
		OpenCodeURL:            strings.TrimRight(openCodeURL, "/"),
		OpenCodeUsername:       envOr("OPENCODE_SERVER_USERNAME", "opencode"),
		OpenCodePassword:       envOr("OPENCODE_SERVER_PASSWORD", ""),
		PublicAddr:             envOr("MEMORY_PUBLIC_ADDR", "127.0.0.1:4100"),
		RemoteMCPPort:          envOr("MEMORY_REMOTE_MCP_PORT", ""),
		RemoteMCPHost:          envOr("MEMORY_REMOTE_MCP_HOST", ""),
		OpenCodeAgentModel:     strings.TrimSpace(os.Getenv("MEMORY_AGENT_MODEL")),
		BackupRetain:           envInt("MEMORY_BACKUP_RETAIN", 7),
		BackupDailyUTC:         envOr("MEMORY_BACKUP_DAILY_UTC", "02:00"),
		BackupEnabled:          envBool("MEMORY_BACKUP_ENABLED", false),
		BackupDir:              envOr("MEMORY_BACKUP_DIR", ""),
		R2Endpoint:             R2Endpoint,
		R2Bucket:               R2Bucket,
		R2AccessKeyID:          R2AccessKeyID,
		R2SecretAccessKey:      envOr("R2_SECRET_ACCESS_KEY", envOr("AWS_SECRET_ACCESS_KEY", "")),
		R2Region:               R2Region,
		WorkerEnabled:          envBool("MEMORY_WORKER_ENABLED", false),
		ProactiveDirectory:     strings.TrimSpace(os.Getenv("MEMORY_PROACTIVE_DIRECTORY")),
		DailyTokens:            envInt("MEMORY_DAILY_TOKENS", 0),
		WorkerLeaseSeconds:     envInt("MEMORY_WORKER_LEASE_SECONDS", 900),
		WorkerMaxAttempts:      envInt("MEMORY_WORKER_MAX_ATTEMPTS", 3),
		WorkerPollMilliseconds: envInt("MEMORY_WORKER_POLL_MS", 1500),
		MaintenanceEnabled:     envBool("MEMORY_MAINTENANCE_ENABLED", false),
		MaintenanceInterval:    time.Duration(envInt("MEMORY_MAINTENANCE_SECONDS", 300)) * time.Second,
		OpenCodeWorkDir:        envOr("MEMORY_OPENCODE_WORKDIR", ""),
		AttachmentRoots:        splitList(envOr("MEMORY_ATTACHMENT_ROOTS", "/workspace,/tmp/opencode")),
		MaxRequestBytes:        int64(envInt("MEMORY_MAX_REQUEST_BYTES", 2<<20)),
		MaxAttachmentBytes:     int64(envInt("MEMORY_MAX_ATTACHMENT_BYTES", 32<<20)),
		LogDir:                 envOr("MEMORY_LOG_DIR", ""),
		LogLevel:               envOr("MEMORY_LOG_LEVEL", "info"),
		LogRetentionDays:       envInt("MEMORY_LOG_RETENTION_DAYS", 14),
		LogConsole:             envBool("MEMORY_LOG_CONSOLE", true),
	}
	if cfg.OpenCodeAgentModel == "" && os.Getenv("MEMORY_MODE") != "client" {
		cfg.OpenCodeAgentModel = "openai/gpt-6.3-astra"
	}
	if cfg.LogDir == "" {
		cfg.LogDir = filepath.Join(cfg.DataDir, "logs")
	}
	if absLog, err := filepath.Abs(cfg.LogDir); err == nil {
		cfg.LogDir = absLog
	}
	if cfg.LogRetentionDays < 1 {
		cfg.LogRetentionDays = 14
	}
	cfg.PublicURL = envOr("MEMORY_PUBLIC_URL", loopbackURL(cfg.PublicAddr))
	cfg.InternalSocket = filepath.Join(cfg.DataDir, "run", "internal.sock")
	if cfg.OpenCodeWorkDir == "" {
		cfg.OpenCodeWorkDir = filepath.Join(cfg.ProjectDir, ".memory-opencode")
	}
	// OpenCode returns an absolute location when a persisted session is read.
	workDir, err := filepath.Abs(cfg.OpenCodeWorkDir)
	if err != nil {
		return Config{}, err
	}
	cfg.OpenCodeWorkDir = workDir
	if cfg.BackupDir == "" {
		cfg.BackupDir = filepath.Join(cfg.DataDir, "backups")
	}
	if cfg.BackupRetain < 1 {
		cfg.BackupRetain = 7
	}
	if cfg.WorkerLeaseSeconds < 30 {
		cfg.WorkerLeaseSeconds = 900
	}
	if cfg.ProactiveDirectory == AllProjects {
		if os.Getenv("MEMORY_MODE") == "client" {
			return cfg, fmt.Errorf("MEMORY_PROACTIVE_DIRECTORY=* is server-only; use MEMORY_AUTO_DISCOVER for clients")
		}
	} else if cfg.ProactiveDirectory != "" {
		if !filepath.IsAbs(cfg.ProactiveDirectory) {
			return Config{}, fmt.Errorf("MEMORY_PROACTIVE_DIRECTORY must be an absolute path")
		}
		cfg.ProactiveDirectory = filepath.Clean(cfg.ProactiveDirectory)
	}
	if cfg.WorkerMaxAttempts < 1 {
		cfg.WorkerMaxAttempts = 3
	}
	return cfg, nil
}

func projectRoot() (string, error) {
	if dir := envOr("MEMORY_PROJECT_DIR", ""); dir != "" {
		return filepath.Abs(dir)
	}
	if exe, err := os.Executable(); err == nil && filepath.Base(filepath.Dir(exe)) == "bin" {
		return filepath.Dir(filepath.Dir(exe)), nil
	}
	return os.Getwd()
}

func (c *Config) EnsureDirs() error {
	dirs := []string{
		c.DataDir,
		filepath.Join(c.DataDir, "documents"),
		filepath.Join(c.DataDir, "trash"),
		filepath.Join(c.DataDir, "inbox", "attachments"),
		filepath.Join(c.DataDir, "exports"),
		filepath.Join(c.DataDir, "backups"),
		filepath.Join(c.DataDir, "run"),
		filepath.Join(c.DataDir, "tmp"),
		filepath.Join(c.DataDir, "config"),
		c.BackupDir,
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("create data dir %s: %w", d, err)
		}
	}
	return nil
}

func (c *Config) EnsureTokens() error {
	tool, err := ensureToken(filepath.Join(c.DataDir, "config", "tool-token"))
	if err != nil {
		return err
	}
	internal, err := ensureToken(filepath.Join(c.DataDir, "config", "internal-token"))
	if err != nil {
		return err
	}
	c.ToolToken = tool
	c.InternalToken = internal
	c.AdminToken, err = ensureToken(filepath.Join(c.DataDir, "config", "admin-token"))
	return err
}

func ensureToken(path string) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		t := strings.TrimSpace(string(b))
		if len(t) >= 32 {
			return t, privatefile.Protect(path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	t := hex.EncodeToString(buf)
	if err := privatefile.Write(path, []byte(t+"\n")); err != nil {
		return "", err
	}
	return t, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func envBool(key string, fallback bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func loopbackURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}
