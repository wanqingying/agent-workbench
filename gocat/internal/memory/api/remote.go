package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/config"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
	"golang.org/x/time/rate"
)

type deviceKey struct{}

var deviceName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func validateRemote(cfg config.Config) error {
	if cfg.RemoteMCPHost == "" && cfg.RemoteMCPPort == "" {
		return nil
	}
	port, err := strconv.ParseUint(cfg.RemoteMCPPort, 10, 16)
	if err != nil || port == 0 || !regexp.MustCompile(`^[a-z0-9-]+(\.[a-z0-9-]+)+$`).MatchString(cfg.RemoteMCPHost) {
		return errors.New("remote MCP needs a dedicated lowercase hostname and port (1-65535)")
	}
	host, _, err := net.SplitHostPort(cfg.PublicAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("local MCP must stay on loopback when enabling remote MCP")
	}
	return nil
}

// RemoteHandler serves only the external, reverse-proxy protected API.
// Resolve a random device token by digest on each request. Removing the
// registration revokes subsequent calls, including on existing connections.
func (s *Server) RemoteHandler() http.Handler {
	srv := s.newPublicMCPServer(true)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		// The explicit Host check below also applies to loopback proxy connections.
		&mcp.StreamableHTTPOptions{Stateless: true, DisableLocalhostProtection: true, MaxRequestBodyBytes: s.cfg.MaxRequestBytes})
	// Fixed service-wide budgets: no reliance on client-controlled IP headers.
	ingress, calls := rate.NewLimiter(30, 60), rate.NewLimiter(5, 20)
	collectors := rate.NewLimiter(10, 40)
	return requestLog(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Pattern = "remote_mcp"
		w.Header().Set("Cache-Control", "no-store")
		collector := r.URL.EscapedPath() == "/v1/increments"
		if (!collector && r.URL.EscapedPath() != "/mcp") || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		// TLS terminates at Railway. Never publish this port via a raw TCP proxy.
		if !strings.EqualFold(r.Host, s.cfg.RemoteMCPHost) || len(r.Header.Values("X-Forwarded-Proto")) != 1 || r.Header.Get("X-Forwarded-Proto") != "https" || len(r.Header.Values("Origin")) != 0 {
			http.Error(w, "forbidden", 403)
			return
		}
		if !ingress.Allow() {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limited", 429)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		name, key, _ := strings.Cut(token, ".")
		if !ok || !deviceName.MatchString(name) || len(key) != 64 || len(r.Header.Values("Authorization")) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		sum := sha256.Sum256([]byte(token))
		if collector {
			if !collectors.Allow() {
				w.Header().Set("Retry-After", "1")
				http.Error(w, "rate limited", 429)
				return
			}
			r.Header.Del("Authorization")
			s.incrementRequest(w, r, name, hex.EncodeToString(sum[:]))
			return
		}
		b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "config", "devices", name))
		if err != nil || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(string(b))), []byte(hex.EncodeToString(sum[:]))) != 1 {
			http.Error(w, "unauthorized", 401)
			return
		}
		if !calls.Allow() {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "rate limited", 429)
			return
		}
		r.Header.Del("Authorization")
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), deviceKey{}, name)))
	}))
}

type remoteInput struct {
	Content          string       `json:"content"`
	Hint             string       `json:"hint,omitempty"`
	ContextText      string       `json:"context,omitempty" jsonschema:"必要的背景、步骤和验证摘录；仅作证据，禁止凭据"`
	TargetDocumentID string       `json:"target_document_id,omitempty"`
	Attachments      []remoteFile `json:"attachments,omitempty" jsonschema:"实际文件内容，最多20个；禁止路径和凭据"`
}

type remoteFile struct {
	Name   string  `json:"name" jsonschema:"原始文件名，不能包含路径"`
	Text   *string `json:"text,omitempty" jsonschema:"UTF-8 文件原文，与 base64 二选一"`
	Base64 *string `json:"base64,omitempty" jsonschema:"原始字节的标准 Base64，与 text 二选一；不要手工推算编码"`
}

func (s *Server) remoteSubmit(ctx context.Context, in remoteInput) (any, error) {
	name, _ := ctx.Value(deviceKey{}).(string)
	if name == "" {
		return nil, service.ErrForbidden
	}
	if len(in.Attachments) > 20 {
		return nil, fmt.Errorf("%w: too many attachments", service.ErrInvalid)
	}
	sub := SubmitInput{Content: in.Content, Hint: in.Hint, ContextText: in.ContextText, TargetDocumentID: in.TargetDocumentID}
	for _, f := range in.Attachments {
		if (f.Text == nil) == (f.Base64 == nil) {
			return nil, fmt.Errorf("%w: provide exactly one of text or base64", service.ErrInvalid)
		}
		var data []byte
		if f.Text != nil {
			data = []byte(*f.Text)
		} else {
			var err error
			data, err = base64.StdEncoding.Strict().DecodeString(*f.Base64)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid attachment base64", service.ErrInvalid)
			}
		}
		sub.Attachments = append(sub.Attachments, model.AttachmentInput{OriginalName: f.Name, Upload: data})
	}
	return s.Submit(ctx, sub, sourceContext{SourceClient: "remote:" + name})
}
