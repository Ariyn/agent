package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestHandler(t *testing.T, shutdown context.Context, timeout time.Duration, run func(context.Context, string) (Result, error)) http.Handler {
	t.Helper()
	h, err := NewHandler(shutdown, "secret-token", timeout, run)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func request(handler http.Handler, method, path, authorization, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func TestRoutesAuthAndResultJSON(t *testing.T) {
	h := newTestHandler(t, context.Background(), time.Second, func(_ context.Context, prompt string) (Result, error) {
		if prompt != "hello" {
			t.Fatalf("prompt = %q", prompt)
		}
		empty := []WebSearch{}
		return Result{Response: "world", Usage: &Usage{
			InputTokens: 4, CachedInputTokens: 2, CacheWriteInputTokens: 1, OutputTokens: 3, ReasoningOutputTokens: 2,
		}, WebSearches: &empty}, nil
	})
	for _, tc := range []struct {
		method, path string
		want         int
	}{{"GET", "/healthz", 200}, {"GET", "/healthz?ready=1", 404}, {"GET", "/%68ealthz", 404}, {"GET", "/missing", 404}, {"GET", "/v1/run", 404}, {"POST", "/v1/run?prompt=x", 404}, {"POST", "/v1/%72un", 404}} {
		w := request(h, tc.method, tc.path, "", "")
		if w.Code != tc.want {
			t.Errorf("%s %s status=%d want %d", tc.method, tc.path, w.Code, tc.want)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s missing no-store", tc.method, tc.path)
		}
	}
	unauthorized := request(h, "POST", "/v1/run", "Bearer wrong", `{"prompt":"hello"}`)
	if unauthorized.Code != 401 || unauthorized.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("unauthorized response: %d %#v", unauthorized.Code, unauthorized.Header())
	}
	w := request(h, "POST", "/v1/run", "bEaReR secret-token", `{"prompt":"hello"}`)
	if w.Code != 200 {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"response", "usage", "webSearches"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing JSON key %q", key)
		}
	}
	if _, ok := got["toolCalls"]; ok {
		t.Error("toolCalls should be omitted when nil")
	}
	var usage map[string]int
	if err := json.Unmarshal(got["usage"], &usage); err != nil {
		t.Fatal(err)
	}
	if usage["input_tokens"] != 4 || usage["cached_input_tokens"] != 2 || usage["cache_write_input_tokens"] != 1 ||
		usage["output_tokens"] != 3 || usage["reasoning_output_tokens"] != 2 {
		t.Errorf("usage keys/values: %#v", usage)
	}
	var searches []WebSearch
	if err := json.Unmarshal(got["webSearches"], &searches); err != nil || searches == nil || len(searches) != 0 {
		t.Errorf("empty webSearches must be []: %#v, %v", searches, err)
	}
}

func TestInputValidationAndSize(t *testing.T) {
	calls := 0
	h := newTestHandler(t, context.Background(), time.Second, func(context.Context, string) (Result, error) { calls++; return Result{Response: "ok"}, nil })
	for _, tc := range []struct {
		name, body, contentType string
		want                    int
	}{
		{"wrong content type", `{}`, "text/plain", 415},
		{"bad json", `{`, "application/json", 400},
		{"missing prompt", `{}`, "application/json", 400},
		{"blank prompt", `{"prompt":"  "}`, "application/json", 400},
		{"array", `[]`, "application/json", 400},
		{"primitive", `"hello"`, "application/json", 400},
		{"null", `null`, "application/json", 400},
		{"wrong prompt type", `{"prompt":7}`, "application/json", 400},
		{"wrong prompt case", `{"Prompt":"hello"}`, "application/json", 400},
	} {
		r := httptest.NewRequest("POST", "/v1/run", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer secret-token")
		r.Header.Set("Content-Type", tc.contentType)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s status=%d want=%d", tc.name, w.Code, tc.want)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s missing no-store", tc.name)
		}
	}
	tooLarge := `{"prompt":"` + strings.Repeat("x", maxRequestBytes) + `"}`
	r := httptest.NewRequest("POST", "/v1/run", strings.NewReader(tooLarge))
	r.Header.Set("Authorization", "Bearer secret-token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 413 {
		t.Fatalf("oversized status=%d want 413", w.Code)
	}
	if calls != 0 {
		t.Fatalf("run called %d times for invalid inputs", calls)
	}
}

func TestBusyRequestAndShutdownCancellation(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	var received context.Context
	h := newTestHandler(t, context.Background(), time.Second, func(ctx context.Context, _ string) (Result, error) {
		received = ctx
		close(started)
		<-finish
		return Result{Response: "ok"}, nil
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(h, "POST", "/v1/run", "Bearer secret-token", `{"prompt":"first"}`) }()
	<-started
	busy := request(h, "POST", "/v1/run", "Bearer secret-token", `{"prompt":"second"}`)
	if busy.Code != 503 || busy.Header().Get("Retry-After") != "1" {
		t.Fatalf("busy response: %d %#v", busy.Code, busy.Header())
	}
	close(finish)
	if response := <-done; response.Code != 200 {
		t.Fatalf("first response status=%d", response.Code)
	}
	if received == nil {
		t.Fatal("run did not receive context")
	}
}

func TestShutdownCancelsRunAndReturnsUnavailable(t *testing.T) {
	shutdown, stop := context.WithCancel(context.Background())
	started := make(chan struct{})
	h := newTestHandler(t, shutdown, time.Second, func(ctx context.Context, _ string) (Result, error) {
		close(started)
		<-ctx.Done()
		return Result{}, ctx.Err()
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(h, "POST", "/v1/run", "Bearer secret-token", `{"prompt":"hello"}`) }()
	<-started
	stop()
	w := <-done
	if w.Code != 503 {
		t.Fatalf("shutdown status=%d body=%s", w.Code, w.Body)
	}
}

func TestTimeoutAndFailureStatuses(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(context.Context, string) (Result, error)
		want int
	}{
		{"timeout", func(ctx context.Context, _ string) (Result, error) { <-ctx.Done(); return Result{}, ctx.Err() }, 504},
		{"late result", func(ctx context.Context, _ string) (Result, error) {
			<-ctx.Done()
			return Result{Response: "too late"}, nil
		}, 504},
		{"failure", func(context.Context, string) (Result, error) { return Result{}, errors.New("failed") }, 502},
	} {
		h := newTestHandler(t, context.Background(), 10*time.Millisecond, tc.run)
		w := request(h, "POST", "/v1/run", "Bearer secret-token", `{"prompt":"hello"}`)
		if w.Code != tc.want {
			t.Errorf("%s status=%d want=%d body=%s", tc.name, w.Code, tc.want, w.Body)
		}
	}
}

func TestDisconnectCancelsRunAndReleasesSlot(t *testing.T) {
	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	started, stopped := make(chan struct{}), make(chan struct{})
	h := newTestHandler(t, context.Background(), time.Second, func(ctx context.Context, prompt string) (Result, error) {
		if prompt == "second" {
			return Result{Response: "ok"}, nil
		}
		close(started)
		<-ctx.Done()
		return Result{}, ctx.Err()
	})
	r := httptest.NewRequestWithContext(ctx, "POST", "/v1/run", strings.NewReader(`{"prompt":"first"}`))
	r.Header.Set("Authorization", "Bearer secret-token")
	r.Header.Set("Content-Type", "application/json")
	go func() {
		h.ServeHTTP(httptest.NewRecorder(), r)
		close(stopped)
	}()
	<-started
	disconnect()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("run did not stop after disconnect")
	}
	if w := request(h, "POST", "/v1/run", "Bearer secret-token", `{"prompt":"second"}`); w.Code != 200 {
		t.Fatalf("next request got %d", w.Code)
	}
}

func TestNewHandlerValidatesConfiguration(t *testing.T) {
	for _, tc := range []struct {
		token   string
		timeout time.Duration
		run     func(context.Context, string) (Result, error)
	}{
		{"", time.Second, func(context.Context, string) (Result, error) { return Result{}, nil }},
		{"has space", time.Second, func(context.Context, string) (Result, error) { return Result{}, nil }},
		{"has unicode space", time.Second, func(context.Context, string) (Result, error) { return Result{}, nil }},
		{"secret", 0, func(context.Context, string) (Result, error) { return Result{}, nil }},
		{"secret", time.Second, nil},
	} {
		if tc.token == "has unicode space" {
			tc.token = "has\u00a0space"
		}
		if _, err := NewHandler(context.Background(), tc.token, tc.timeout, tc.run); err == nil {
			t.Errorf("expected invalid config error")
		}
	}
}

func TestTimeoutTakesPrecedenceWhenShutdownAlsoOccurs(t *testing.T) {
	shutdown, stop := context.WithCancel(context.Background())
	started := make(chan struct{})
	h := newTestHandler(t, shutdown, 20*time.Millisecond, func(ctx context.Context, _ string) (Result, error) {
		close(started)
		<-ctx.Done()
		time.Sleep(40 * time.Millisecond)
		return Result{}, ctx.Err()
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- request(h, "POST", "/v1/run", "Bearer secret-token", `{"prompt":"hello"}`) }()
	<-started
	stop()
	w := <-done
	if w.Code != 504 {
		t.Fatalf("timeout and shutdown status=%d body=%s", w.Code, w.Body)
	}
}
