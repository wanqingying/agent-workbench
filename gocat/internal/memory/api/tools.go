package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gocat/internal/memory/logging"
	"gocat/internal/memory/model"
	"gocat/internal/memory/service"
)

const tagsDescription = "查当前有效笔记的标签和文档数，按频次降序。可按名称或共现标签筛选，空参数浏览，按 next_offset 续查。"

func (s *Server) Tags(ctx context.Context, in service.TagQuery) (any, error) {
	if s.bound != nil && !s.authorized(ctx, s.bound.ID) {
		return nil, service.ErrForbidden
	}
	return s.svc.Tags(ctx, in)
}

type SearchInput struct {
	Query string   `json:"query" jsonschema:"natural language query"`
	Tags  []string `json:"tags,omitempty" jsonschema:"documents must contain all listed tags"`
	Type  []string `json:"type,omitempty" jsonschema:"filter by document type"`
	AsOf  string   `json:"as_of,omitempty" jsonschema:"date YYYY-MM-DD for historical validity search"`
	Limit int      `json:"limit,omitempty" jsonschema:"maximum results (default 5, max 20)"`
}

type ReadInput struct {
	Version        int    `json:"version,omitempty" jsonschema:"revision returned by historical search; omit for latest"`
	DocumentID     string `json:"document_id" jsonschema:"stable document id"`
	Section        string `json:"section,omitempty" jsonschema:"optional Markdown section heading"`
	IncludeSources *bool  `json:"include_sources,omitempty" jsonschema:"include source metadata and evidence references"`
	IncludeRelated *bool  `json:"include_related,omitempty" jsonschema:"include related document summaries"`
}

type SubmitInput struct {
	Content             string                  `json:"content" jsonschema:"user's original words to remember, correct, or forget"`
	Hint                string                  `json:"hint,omitempty" jsonschema:"optional locating hint"`
	ContextText         string                  `json:"context,omitempty" jsonschema:"必要的背景、步骤和验证摘录；仅作证据，禁止凭据"`
	TargetDocumentID    string                  `json:"target_document_id,omitempty" jsonschema:"only when user explicitly points to a reliable document id"`
	Attachments         []model.AttachmentInput `json:"attachments,omitempty" jsonschema:"attachment paths from allowed local roots"`
	RequestedVisibility string                  `json:"requested_visibility,omitempty" jsonschema:"private, allowlist, or public; default private"`
}

type StatusInput struct {
	TaskID string `json:"task_id" jsonschema:"task id returned by memory_submit"`
}

func boolVal(p *bool) bool { return p != nil && *p }

func (s *Server) Search(ctx context.Context, in SearchInput) (any, error) {
	results, err := s.svc.Search(ctx, model.SearchRequest{
		Query: in.Query, Tags: in.Tags, Type: in.Type, AsOf: in.AsOf, Limit: in.Limit,
	})
	if err != nil {
		return nil, err
	}
	// Keep full evidence available via memory_read; pending items and
	// historical snapshots may have no equivalent current document.
	for i := range results {
		r := &results[i]
		if in.AsOf == "" && r.RecordType == "document" && !r.Pending {
			r.Sources = nil
			r.Score = 0
			if r.Snippet == r.Summary {
				r.Snippet = ""
			}
		}
	}
	return map[string]any{"query": in.Query, "count": len(results), "results": results}, nil
}

func (s *Server) Read(ctx context.Context, in ReadInput) (any, error) {
	return s.svc.ReadDocument(ctx, model.ReadRequest{
		DocumentID: in.DocumentID, Version: in.Version, Section: in.Section,
		IncludeSources: boolVal(in.IncludeSources), IncludeRelated: boolVal(in.IncludeRelated),
	})
}

func (s *Server) Submit(ctx context.Context, in SubmitInput, src sourceContext) (any, error) {
	return s.svc.Submit(ctx, model.SubmitInput{
		Content: in.Content, Hint: in.Hint, ContextText: in.ContextText, TargetDocumentID: in.TargetDocumentID,
		Attachments: in.Attachments, RequestedVisibility: in.RequestedVisibility,
		CallerID:     service.OwnerID,
		SourceClient: src.SourceClient, SourceSessionID: src.SourceSessionID,
		SourceMessageID: src.SourceMessageID, SourceBoundary: src.SourceBoundary,
	})
}

func (s *Server) Status(ctx context.Context, in StatusInput) (any, error) {
	return s.svc.TaskStatus(ctx, in.TaskID)
}

type sourceContext struct {
	SourceClient    string
	SourceSessionID string
	SourceMessageID string
	SourceBoundary  string
}

func sourceFromHTTP(r *http.Request) sourceContext {
	messageID := r.Header.Get("X-Memory-Source-Message-ID")
	boundary := r.Header.Get("X-Memory-Source-Boundary")
	if boundary == "" {
		boundary = messageID
	}
	client := r.Header.Get("X-Memory-Source-Client")
	if client == "" || client == "memory-admin" {
		client = "opencode"
	}
	return sourceContext{
		SourceClient: client, SourceSessionID: r.Header.Get("X-Memory-Source-Session-ID"),
		SourceMessageID: messageID, SourceBoundary: boundary,
	}
}

func (s *Server) adminControl(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if r.Method != http.MethodPost || decodeJSONBody(r, &in, 1024) != nil || in.Enabled == nil {
		writeError(w, service.ErrInvalid)
		return
	}
	token, until, err := s.svc.SetAdmin(sourceFromHTTP(r).SourceSessionID, *in.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"token": token, "until": until})
}

func (s *Server) adminEdit(w http.ResponseWriter, r *http.Request) {
	var in service.AdminInput
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || r.Method != http.MethodPost || decodeJSONBody(r, &in, s.cfg.MaxRequestBytes) != nil {
		writeError(w, service.ErrInvalid)
		return
	}
	src := sourceFromHTTP(r)
	result, err := s.svc.Admin(r.Context(), src.SourceSessionID, src.SourceMessageID, token, in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

// addJSONTool registers a typed MCP tool whose result is JSON text content.
func addJSONTool[In any](srv *mcp.Server, name, description string, fn func(context.Context, In) (any, error)) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: description}, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		logger := logging.FromContext(ctx, "mcp.tool")
		out, err := fn(ctx, in)
		duration := time.Since(start).Milliseconds()
		if err != nil {
			logger.Warn("MCP tool call failed", "event", "mcp_tool_call", "tool", name,
				"outcome", "error", "error_kind", service.ErrorKind(err), "duration_ms", duration)
			return errorToolResult(err), nil, nil
		}
		b, err := json.Marshal(out)
		if err != nil {
			logger.Error("MCP tool result encoding failed", "event", "mcp_tool_call", "tool", name,
				"outcome", "error", "error_kind", "encoding", "duration_ms", duration)
			return errorToolResult(err), nil, nil
		}
		logger.Info("MCP tool call succeeded", "event", "mcp_tool_call", "tool", name,
			"outcome", "ok", "duration_ms", duration)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
	})
}

func errorToolResult(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}},
	}
}

func (s *Server) newPublicMCPServer(remote bool) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "personal-knowledge-memory", Version: "0.1.0"}, &mcp.ServerOptions{
		Instructions: "Personal knowledge base tools. Search before reading; submit user-requested remembering/correction/forgetting asynchronously. Search results marked pending are unprocessed submissions, not verified facts.",
	})
	addJSONTool(srv, "memory_search", "检索个人知识库，返回带出处和片段的结果。待整理提交会明确标记为 pending。", s.Search)
	addJSONTool(srv, "memory_tags", tagsDescription, s.Tags)
	addJSONTool(srv, "memory_read", "按稳定编号读取完整文档或指定 Markdown 章节；可附带来源与关联文档摘要。", s.Read)
	const submitDescription = "用户明确要求保存、纠正或遗忘时，content 只填用户原话。后台无法回看工作会话；遇到“刚才的流程”等指代，须用 context 补足项目、关键对话、操作步骤、失败原因和验证结果，区分原文与总结。只附相关摘录，排除凭据和未授权内容；hint 仅定位。"
	if remote {
		addJSONTool(srv, "memory_submit", submitDescription+"保存文件时用 attachments 逐项传 name 和完整 text 或 base64。文件已包含的材料无需重复填 context。无法获取原文时不要用摘要冒充文件。禁止传路径。", s.remoteSubmit)
	} else {
		addJSONTool(srv, "memory_submit", submitDescription, func(ctx context.Context, in SubmitInput) (any, error) {
			return s.Submit(ctx, in, sourceContext{SourceClient: "mcp"})
		})
	}
	addJSONTool(srv, "memory_status", "查询记忆任务状态、处理摘要、关联文档和修订结果。", s.Status)
	return srv
}

func decodeJSONBody(r *http.Request, dst any, maxBytes int64) error {
	defer r.Body.Close()
	lr := http.MaxBytesReader(nil, r.Body, maxBytes)
	dec := json.NewDecoder(lr)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: invalid JSON body: %v", service.ErrInvalid, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, service.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, service.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, service.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, service.ErrNoTask):
		status = http.StatusNotFound
	}
	writeJSON(w, status, map[string]any{"error": err.Error(), "code": status})
}

func (s *Server) handleToolHTTP(w http.ResponseWriter, r *http.Request, name string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	ctx := r.Context()
	logger := logging.FromContext(ctx, "http.tool")
	start := time.Now()
	var out any
	var err error
	src := sourceFromHTTP(r)
	logger = logger.With("session_id", src.SourceSessionID)
	if name != "memory_switch" {
		p, e := s.svc.Policy(src.SourceSessionID)
		if e != nil {
			writeError(w, e)
			return
		}
		if !p.Enabled {
			writeError(w, service.ErrForbidden)
			return
		}
	}
	switch name {
	case "memory_switch":
		var in struct {
			Toggle  bool  `json:"toggle"`
			Enabled *bool `json:"enabled"`
			Version *int  `json:"version"`
		}
		if src.SourceSessionID == "" {
			err = service.ErrInvalid
			break
		}
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			if in.Toggle {
				p, e := s.svc.Policy(src.SourceSessionID)
				if e != nil {
					err = e
				} else {
					result, e := s.svc.SetPolicy(src.SourceSessionID, p.Version, !p.Enabled, time.Now())
					err = e
					out = map[string]any{"enabled": result.Enabled, "version": result.Version, "toggled": true}
				}
			} else if in.Enabled == nil {
				out, err = s.svc.Policy(src.SourceSessionID)
			} else if in.Version == nil {
				err = service.ErrInvalid
			} else {
				out, err = s.svc.SetPolicy(src.SourceSessionID, *in.Version, *in.Enabled, time.Now())
			}
		}
	case "memory_activity":
		var q service.ActivityQuery
		if err = decodeJSONBody(r, &q, s.cfg.MaxRequestBytes); err == nil {
			changes, e := s.svc.Activity(q)
			if e != nil {
				err = e
				break
			}
			day := q.Since
			if day == "" {
				day = time.Now().UTC().Format("2006-01-02")
			}
			daily, e := s.svc.Daily(day)
			err = e
			out = map[string]any{"changes": changes, "global_daily_usage": daily, "soft_budget": s.cfg.DailyTokens, "discovery_enabled": s.cfg.ProactiveDirectory != "" && s.cfg.WorkerEnabled}
		}
	case "memory_hint":
		var in struct {
			Reason string `json:"reason"`
		}
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			err = s.svc.Hint(src.SourceSessionID, src.SourceMessageID, in.Reason)
			out = map[string]bool{"received": err == nil}
		}
	case "memory_tags":
		var in service.TagQuery
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			out, err = s.Tags(ctx, in)
		}
	case "memory_search":
		var in SearchInput
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			out, err = s.Search(ctx, in)
		}
	case "memory_read":
		var in ReadInput
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			out, err = s.Read(ctx, in)
		}
	case "memory_submit":
		var in SubmitInput
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			out, err = s.Submit(ctx, in, sourceFromHTTP(r))
		}
	case "memory_status":
		var in StatusInput
		if err = decodeJSONBody(r, &in, s.cfg.MaxRequestBytes); err == nil {
			out, err = s.Status(ctx, in)
		}
	default:
		logger.Warn("unknown HTTP tool", "event", "http_tool_call", "outcome", "not_found", "duration_ms", time.Since(start).Milliseconds())
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "unknown tool"})
		return
	}
	if err != nil {
		logger.Warn("HTTP tool call failed", "event", "http_tool_call", "tool", name,
			"outcome", "error", "error_kind", service.ErrorKind(err), "duration_ms", time.Since(start).Milliseconds())
		writeError(w, err)
		return
	}
	logger.Info("HTTP tool call succeeded", "event", "http_tool_call", "tool", name,
		"outcome", "ok", "duration_ms", time.Since(start).Milliseconds())
	if src.SourceSessionID != "" && name != "memory_switch" {
		if msg, e := s.svc.Notice(); e == nil && msg != "" {
			w.Header().Set("X-Memory-Notice", url.QueryEscape(msg))
		}
	}
	writeJSON(w, http.StatusOK, out)
}
