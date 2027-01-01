package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"gocat/internal/memory/logging"
)

const (
	encoderModel   = "@cf/qwen/qwen3-embedding-0.6b"
	encoderVersion = encoderModel + "/v1"
	embeddingBatch = 16
)

type vector [1024]float32
type encodeFunc func(context.Context, string, []string) ([]*vector, error)

// Shell assignments such as CF_API_TOKEN_WORKERAI=... do not have a
// word boundary before TOKEN. Check the whole input before chunking.
var credentialEnv = regexp.MustCompile(`(?i)\b(?:[A-Z0-9_]+_)?(?:API_?KEY|TOKEN|SECRET|PASSWORD|PASSWD|PRIVATE_KEY)(?:_[A-Z0-9_]+)?["']?\s*[:=]\s*\S`)

func unsafeEmbeddingText(text string) bool {
	return ContainsLikelySecret(text) || credentialEnv.MatchString(text)
}

func (s *Service) excludeFromEmbedding(text string) bool {
	return unsafeEmbeddingText(text) || (s.cfg.WorkersAIToken != "" && strings.Contains(text, s.cfg.WorkersAIToken))
}

func decodeVector(b []byte) (*vector, error) {
	var v vector
	if len(b) != len(v)*4 {
		return nil, ErrInvalid
	}
	var norm float32
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
		norm += v[i] * v[i]
	}
	if !(norm > 0.99 && norm < 1.01) {
		return nil, ErrInvalid
	}
	return &v, nil
}

type workersAI struct {
	client         *http.Client
	account, token string
	mu             sync.Mutex
	retryAt        time.Time
}

func (w *workersAI) encode(ctx context.Context, kind string, texts []string) (out []*vector, err error) {
	if len(texts) == 0 || len(texts) > embeddingBatch || (kind != "queries" && kind != "documents") {
		return nil, ErrInvalid
	}
	for _, text := range texts {
		if text == "" || unsafeEmbeddingText(text) || strings.Contains(text, w.token) {
			return nil, ErrForbidden
		}
	}
	w.mu.Lock()
	blocked := time.Now().Before(w.retryAt)
	w.mu.Unlock()
	if blocked {
		return nil, ErrUnavailable
	}
	defer func() {
		if err != nil && ctx.Err() != context.Canceled {
			w.mu.Lock()
			w.retryAt = time.Now().Add(time.Minute)
			w.mu.Unlock()
		}
	}()
	payload, err := json.Marshal(map[string][]string{kind: texts})
	if err != nil {
		return nil, ErrInvalid
	}
	url := "https://api.cloudflare.com/client/v4/accounts/" + w.account + "/ai/run/" + encoderModel
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(payload))
	if err != nil {
		return nil, ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+w.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: Workers AI HTTP %d", ErrUnavailable, resp.StatusCode)
	}
	var response struct {
		Success bool
		Result  struct{ Data [][]float32 }
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&response) != nil || !response.Success || len(response.Result.Data) != len(texts) {
		return nil, ErrUnavailable
	}
	for _, row := range response.Result.Data {
		var v vector
		if len(row) != len(v) {
			return nil, ErrUnavailable
		}
		var norm float64
		for _, x := range row {
			norm += float64(x) * float64(x)
		}
		if norm == 0 {
			return nil, ErrUnavailable
		}
		length := math.Sqrt(norm)
		for i, x := range row {
			v[i] = float32(float64(x) / length)
		}
		out = append(out, &v)
	}
	return out, nil
}

// Prepare once before publishing the service. The returned loop is only
// started after successful HTTP startup; maintenance commands never call AI.
func (s *Service) PrepareSemanticSearch() func(context.Context) {
	if !s.cfg.SemanticEnabled {
		return nil
	}
	log := logging.FromContext(context.Background(), "service.semantic")
	if !regexp.MustCompile(`^[a-fA-F0-9]{32}$`).MatchString(s.cfg.CloudflareAccountID) || s.cfg.WorkersAIToken == "" {
		log.Warn("Workers AI configuration missing; using FTS5", "event", "semantic_unavailable")
		return nil
	}
	w := &workersAI{account: s.cfg.CloudflareAccountID, token: s.cfg.WorkersAIToken, client: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	s.semantic = &semanticIndex{encode: w.encode}
	return func(ctx context.Context) {
		first := true
		for ctx.Err() == nil {
			n, err := s.refreshSemantic(ctx)
			delay := 15 * time.Second
			if err != nil {
				log.Warn("semantic index refresh incomplete", "event", "semantic_refresh_failed", "error_kind", ErrorKind(err), "updated", n)
				delay = time.Minute
			} else if first || n > 0 {
				indexed, excluded := 0, 0
				s.semantic.docs.Range(func(_, v any) bool {
					if len(v.(*indexedDocument).parts) == 0 {
						excluded++
					} else {
						indexed++
					}
					return true
				})
				log.Info("semantic index refreshed", "event", "semantic_refreshed", "updated", n, "model", encoderVersion, "indexed", indexed, "excluded", excluded)
				first = false
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}
}

type cachedQuery struct {
	v     *vector
	until time.Time
}

func (idx *semanticIndex) query(ctx context.Context, text string) *vector {
	if unsafeEmbeddingText(text) {
		return nil
	}
	text = clipText(text, 2048)
	key := sha256Hex([]byte(text))
	idx.mu.Lock()
	hit := idx.queries[key]
	idx.mu.Unlock()
	if time.Now().Before(hit.until) {
		return hit.v
	}
	call, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
	defer cancel()
	rows, err := idx.encode(call, "queries", []string{text})
	if err != nil {
		return nil
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.queries == nil || len(idx.queries) >= 128 {
		idx.queries = make(map[string]cachedQuery)
	}
	idx.queries[key] = cachedQuery{rows[0], time.Now().Add(10 * time.Minute)}
	return rows[0]
}
