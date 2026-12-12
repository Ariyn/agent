package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"custom-harness/internal/telemetry"
	"go.opentelemetry.io/otel/propagation"
)

const maxRequestBytes = 16 << 10

type Usage struct {
	InputTokens           int `json:"input_tokens"`
	CachedInputTokens     int `json:"cached_input_tokens"`
	CacheWriteInputTokens int `json:"cache_write_input_tokens"`
	OutputTokens          int `json:"output_tokens"`
	ReasoningOutputTokens int `json:"reasoning_output_tokens"`
}

type WebSearch struct {
	Query string `json:"query"`
}

type ToolCall struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
	Status string `json:"status"`
}

type Result struct {
	Response    string       `json:"response"`
	Usage       *Usage       `json:"usage"`
	WebSearches *[]WebSearch `json:"webSearches,omitempty"`
	ToolCalls   *[]ToolCall  `json:"toolCalls,omitempty"`
}

// NewHandler implements the JSON HTTP contract used by the Node service.
func NewHandler(shutdown context.Context, token string, timeout time.Duration, run func(context.Context, string) (Result, error)) (http.Handler, error) {
	return NewObservedHandler(shutdown, token, timeout, run, nil)
}

func NewObservedHandler(shutdown context.Context, token string, timeout time.Duration, run func(context.Context, string) (Result, error), observer *telemetry.Provider) (http.Handler, error) {
	if token == "" || hasTokenWhitespace(token) {
		return nil, errors.New("API token must be a non-empty single token")
	}
	if timeout <= 0 {
		return nil, errors.New("timeout must be positive")
	}
	if run == nil {
		return nil, errors.New("run function is required")
	}
	if shutdown == nil {
		shutdown = context.Background()
	}
	api := &handler{shutdown: shutdown, tokenHash: sha256.Sum256([]byte(token)), timeout: timeout, run: run, observer: observer}
	return api, nil
}

type handler struct {
	shutdown  context.Context
	tokenHash [sha256.Size]byte
	timeout   time.Duration
	run       func(context.Context, string) (Result, error)
	observer  *telemetry.Provider
	mu        sync.Mutex
	running   bool
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.RequestURI {
	case "/healthz":
		h.health(w, r)
	case "/v1/run":
		h.runPrompt(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"}, nil)
	}
}

func (h *handler) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"}, nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"}, nil)
}

func (h *handler) runPrompt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"}, nil)
		return
	}
	if !h.authorized(r.Header.Get("Authorization")) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"}, map[string]string{"www-authenticate": "Bearer", "connection": "close"})
		return
	}
	contentType := strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0])
	if !strings.EqualFold(contentType, "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "expected_json"}, map[string]string{"connection": "close"})
		return
	}
	if r.ContentLength > maxRequestBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request_too_large"}, map[string]string{"connection": "close"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"}, nil)
		return
	}
	if len(body) > maxRequestBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request_too_large"}, map[string]string{"connection": "close"})
		return
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json"}, nil)
		return
	}
	object, isObject := value.(map[string]any)
	prompt, isString := object["prompt"].(string)
	if !isObject || !isString || strings.TrimSpace(prompt) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "prompt_required"}, nil)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	h.mu.Lock()
	if h.running || h.shutdown.Err() != nil {
		busy := h.running && h.shutdown.Err() == nil
		h.mu.Unlock()
		if busy {
			h.observer.RejectBusy(r.Context())
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "agent_unavailable"}, map[string]string{"retry-after": "1"})
		return
	}
	h.running = true
	h.mu.Unlock()
	defer func() { h.mu.Lock(); h.running = false; h.mu.Unlock() }()

	deadline, stopDeadline := context.WithTimeout(r.Context(), h.timeout)
	ctx, cancel := context.WithCancel(deadline)
	stopShutdown := context.AfterFunc(h.shutdown, cancel)
	defer func() { stopShutdown(); cancel(); stopDeadline() }()
	ctx = propagation.TraceContext{}.Extract(ctx, propagation.HeaderCarrier(r.Header))
	ctx, job := h.observer.StartJob(ctx, "http", prompt)
	w.Header().Set("X-Job-ID", job.ID)
	result, err := h.run(ctx, prompt)
	disconnected := r.Context().Err() != nil
	expired := errors.Is(deadline.Err(), context.DeadlineExceeded)
	shuttingDown := h.shutdown.Err() != nil
	jobErr := err
	if stop := ctx.Err(); stop != nil && !errors.Is(jobErr, stop) {
		jobErr = errors.Join(jobErr, stop)
	}
	job.Finish(jobErr, result.Response)
	switch {
	case disconnected:
		return
	case expired:
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{"error": "agent_timeout"}, nil)
	case shuttingDown:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "agent_unavailable"}, map[string]string{"retry-after": "1"})
	case err != nil:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "agent_failed"}, nil)
	default:
		writeJSON(w, http.StatusOK, result, nil)
	}
}

func (h *handler) authorized(header string) bool {
	parts := strings.Split(header, " ")
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" || hasTokenWhitespace(parts[1]) {
		return false
	}
	digest := sha256.Sum256([]byte(parts[1]))
	return subtle.ConstantTimeCompare(digest[:], h.tokenHash[:]) == 1
}

func hasTokenWhitespace(value string) bool {
	for _, r := range value {
		if unicode.IsSpace(r) || r == '\uFEFF' {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, body any, headers map[string]string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
