package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/config"
	"gocat/internal/memory/ids"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
)

type Server struct {
	attempts        sync.Map
	bound           *model.Task
	svc             *service.Service
	cfg             config.Config
	publicMCP       *mcp.Server
	internalMCP     *mcp.Server
	publicMCPHTTP   http.Handler
	internalMCPHTTP http.Handler
	httpMux         *http.ServeMux
	internalMux     *http.ServeMux
	TriggerSession  func(context.Context, string) (service.TriggerResult, error)
}

func New(svc *service.Service, cfg config.Config) *Server {
	s := &Server{svc: svc, cfg: cfg}
	s.publicMCP = s.newPublicMCPServer(false)
	s.internalMCP = s.newInternalMCPServer(false)
	s.publicMCPHTTP = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return s.publicMCP }, nil)
	s.internalMCPHTTP = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return s.internalMCP }, nil)
	s.httpMux = http.NewServeMux()
	s.httpMux.HandleFunc("/health", s.handleHealth)
	s.httpMux.Handle("/mcp", s.requireBearer(cfg.ToolToken, s.publicMCPHTTP))
	// OpenCode runs locally and currently consumes the internal MCP over HTTP.
	// Keep this compatibility endpoint loopback-only; the administrative HTTP
	// endpoints below remain available only on the Unix socket.
	s.httpMux.Handle("/internal/mcp", s.requireLoopback(s.requireBearer(cfg.InternalToken, s.internalMCPHTTP)))
	if cfg.ProactiveDirectory != "" {
		inc := s.newInternalMCPServer(true)
		h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return inc }, nil)
		s.httpMux.Handle("/internal/increment", s.requireLoopback(s.requireBearer(cfg.IncrementToken(), h)))
	}
	s.httpMux.Handle("/api/tools/", s.requireBearer(cfg.ToolToken, http.HandlerFunc(s.handleHTTPTool)))
	s.httpMux.Handle("/internal/admin/control", s.requireLoopback(s.requireBearer(cfg.AdminToken, http.HandlerFunc(s.adminControl))))
	s.httpMux.Handle("/internal/admin/edit", s.requireLoopback(http.HandlerFunc(s.adminEdit)))
	s.internalMux = http.NewServeMux()
	s.internalMux.HandleFunc("/health", s.handleHealth)
	s.internalMux.Handle("/internal/mcp", s.requireBearer(cfg.InternalToken, s.internalMCPHTTP))
	s.internalMux.HandleFunc("/status", s.handleInternalStatus)
	s.internalMux.HandleFunc("/backup", s.handleInternalBackup)
	s.internalMux.HandleFunc("POST /trigger", s.handleTrigger)
	s.internalMux.HandleFunc("/retry-purges", s.handleInternalRetryPurges)
	s.internalMux.HandleFunc("/recover-commits", s.handleInternalRecoverCommits)
	return s
}

var localSessionID = regexp.MustCompile(`^ses_[a-zA-Z0-9_-]{1,128}$`)

func (s *Server) handleTrigger(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("session")
	if !localSessionID.MatchString(id) {
		http.Error(w, "expected a local ses_ session ID", http.StatusBadRequest)
		return
	}
	if s.TriggerSession == nil {
		http.Error(w, "discovery unavailable", http.StatusServiceUnavailable)
		return
	}
	result, err := s.TriggerSession(r.Context(), id)
	if err != nil {
		http.Error(w, service.ErrorKind(err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

// The transport persists. Resolve each tool call by its prompt's unique attempt
// ID, never by whichever task happens to be running when a call arrives.
func (s *Server) BindAttempt(t model.Task) (string, func()) {
	if t.Kind != "maintenance" || t.SourceClient != "increment" {
		return "", func() {}
	}
	id := ids.New("attempt")
	s.attempts.Store(id, &Server{svc: s.svc, cfg: s.cfg, bound: &t})
	return id, func() { s.attempts.Delete(id) }
}

type Runtime struct {
	remoteServer   *http.Server
	remoteLn       net.Listener
	publicServer   *http.Server
	internalServer *http.Server
	tcpLn          net.Listener
	internalLn     net.Listener
}

func (s *Server) Start() (*Runtime, error) {
	if err := validateRemote(s.cfg); err != nil {
		return nil, err
	}
	tcpLn, err := net.Listen("tcp", s.cfg.PublicAddr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", s.cfg.PublicAddr, err)
	}
	internalLn, err := listenInternal(s.cfg.InternalSocket)
	if err != nil {
		tcpLn.Close()
		return nil, fmt.Errorf("listen internal: %w", err)
	}
	rt := &Runtime{
		publicServer:   &http.Server{Handler: requestLog(s.httpMux), ReadHeaderTimeout: 10 * time.Second},
		internalServer: &http.Server{Handler: requestLog(s.internalMux), ReadHeaderTimeout: 10 * time.Second},
		tcpLn:          tcpLn, internalLn: internalLn,
	}
	if port := s.cfg.RemoteMCPPort; port != "" {
		ln, err := net.Listen("tcp4", net.JoinHostPort("0.0.0.0", port))
		if err != nil {
			internalLn.Close()
			tcpLn.Close()
			return nil, fmt.Errorf("listen remote MCP: %w", err)
		}
		rt.remoteLn = ln
		rt.remoteServer = &http.Server{Handler: s.RemoteHandler(), ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 30 * time.Second, WriteTimeout: time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
		logging.Component("http").Info("remote MCP listening", "event", "remote_mcp_started", "port", port)
		go func() {
			if err := rt.remoteServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logging.Component("http").Error("remote MCP stopped", "event", "http_server_stopped", "error_kind", service.ErrorKind(err))
			}
		}()
	}
	go func() {
		if err := rt.publicServer.Serve(tcpLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logging.Component("http").Error("public HTTP server stopped", "event", "http_server_stopped", "listener", "public", "error_kind", service.ErrorKind(err))
		}
	}()
	go func() {
		if err := rt.internalServer.Serve(internalLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logging.Component("http").Error("internal socket server stopped", "event", "http_server_stopped", "listener", "internal", "error_kind", service.ErrorKind(err))
		}
	}()
	return rt, nil
}

func (r *Runtime) Addr() string { return r.tcpLn.Addr().String() }

const httpShutdownGrace = 3 * time.Second

func (r *Runtime) Close(ctx context.Context) error {
	sctx, cancel := context.WithTimeout(ctx, httpShutdownGrace)
	defer cancel()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error
	shutdown := func(name string, srv *http.Server) {
		if srv == nil {
			return
		}
		if err := srv.Shutdown(sctx); err != nil {
			logging.Component("http").Warn("HTTP server graceful shutdown incomplete; forcing close",
				"event", "http_server_shutdown_forced", "listener", name, "error_kind", service.ErrorKind(err))
			_ = srv.Close()
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}
	}
	wg.Add(3)
	go func() { defer wg.Done(); shutdown("remote", r.remoteServer) }()
	go func() { defer wg.Done(); shutdown("public", r.publicServer) }()
	go func() { defer wg.Done(); shutdown("internal", r.internalServer) }()
	wg.Wait()
	if r.remoteLn != nil {
		_ = r.remoteLn.Close()
	}
	if r.tcpLn != nil {
		_ = r.tcpLn.Close()
	}
	if r.internalLn != nil {
		_ = r.internalLn.Close()
	}
	return errors.Join(errs...)
}

func (s *Server) requireBearer(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimSpace(r.Header.Get("Authorization"))
		expected := "Bearer " + token
		if token == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireLoopback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "loopback required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := ids.New("req")
		w.Header().Set("X-Request-ID", requestID)
		ctx := logging.WithRequestID(r.Context(), requestID)
		r = r.WithContext(ctx)
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		duration := time.Since(start)
		logger := logging.FromContext(ctx, "http")
		route := r.Pattern
		switch route {
		case "/health", "/mcp", "/internal/mcp", "/internal/increment", "/api/tools/", "/status", "/backup", "/retry-purges", "/recover-commits", "remote_mcp":
		default:
			route = "unmatched"
		}
		method := r.Method
		switch method {
		case "POST", "GET", "HEAD", "DELETE", "OPTIONS", "PUT", "PATCH":
		default:
			method = "OTHER"
		}
		attrs := []any{
			"event", "http_request", "method", method, "route", route,
			"status", status, "duration_ms", duration.Milliseconds(),
		}
		switch {
		case status >= 500:
			logger.Error("http request failed", attrs...)
		case status >= 400:
			logger.Warn("http request rejected", attrs...)
		case duration >= 2*time.Second:
			logger.Info("slow HTTP request", attrs...)
		default:
			logger.Debug("http request", attrs...)
		}
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "personal-knowledge-memory"})
}

func (s *Server) handleHTTPTool(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/api/tools/")
	s.handleToolHTTP(w, r, name)
}

func (s *Server) handleInternalStatus(w http.ResponseWriter, r *http.Request) {
	sum, err := s.svc.StatusSummary(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok", "summary": sum, "data_dir": s.cfg.DataDir,
		"backup_enabled": s.cfg.BackupEnabled, "backup_retain": s.cfg.BackupRetain,
	})
}

func (s *Server) handleInternalBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	res, err := s.svc.BackupNow(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleInternalRetryPurges(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if err := s.svc.RetryPendingPurges(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleInternalRecoverCommits(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	if err := s.svc.RecoverPendingCommits(r.Context()); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

// InternalStatus over the Unix socket is used by the CLI/health checks.
func (s *Server) InternalGetStatus(ctx context.Context) (map[string]any, error) {
	client := internalHTTPClient(s.cfg.InternalSocket, 30*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://unix/status", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		return out, fmt.Errorf("status HTTP %d", resp.StatusCode)
	}
	return out, nil
}

// InternalPost invokes a management endpoint over the local Unix socket. The
// caller controls the timeout through ctx; a zero client timeout is used so a
// large backup upload is not cut off by the short status-check timeout.
func InternalPost(ctx context.Context, socketPath, path string) ([]byte, error) {
	client := internalHTTPClient(socketPath, 0)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://unix"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("internal %s HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func internalHTTPClient(socketPath string, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialInternal(ctx, socketPath)
			},
		},
	}
}
