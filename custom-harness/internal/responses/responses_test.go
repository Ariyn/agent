package responses

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateSendsTypedInput(t *testing.T) {
	const wantBody = `{"model":"example-model","instructions":"Stay brief.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Say OK."}]}],"stream":false,"store":false}`
	const apiResult = `{"status":"completed","output":[{"type":"reasoning"},{"type":"message","phase":"commentary","content":[{"type":"output_text","text":"Working"}]},{"type":"message","phase":"final_answer","content":[{"type":"output_text","text":"OK"}]}],"usage":{"total_tokens":15}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-api-key" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("missing authorization or JSON content type")
		}
		body, err := io.ReadAll(r.Body)
		var compact bytes.Buffer
		if err != nil || json.Compact(&compact, body) != nil || compact.String() != wantBody {
			t.Errorf("unexpected request body: %s", body)
		}
		fmt.Fprintln(w, apiResult)
	}))
	defer server.Close()

	request := NewTextRequest("example-model", "Stay brief.", "Say OK.")
	result, err := Create(context.Background(), server.Client(), server.URL+"/v1/responses", "test-api-key", request)
	if err != nil {
		t.Fatal(err)
	}
	if err := result.CompletionError(); err != nil {
		t.Fatal(err)
	}
	if result.Text() != "OK" || strings.TrimSpace(string(result.Raw)) != apiResult {
		t.Fatalf("unexpected API result: %s", result.Raw)
	}
}

func TestCreateReportsStatusAndCodeWithoutProviderMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("x-request-id", "req_fake")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintln(w, `{"error":{"code":"invalid_api_key","message":"Invalid key: test-api-key"}}`)
	}))
	defer server.Close()

	_, err := Create(context.Background(), server.Client(), server.URL, "test-api-key", Request{})
	if err == nil || err.Error() != "Responses API returned HTTP 401 (code=invalid_api_key, request_id=req_fake)" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIncompleteResponseReportsReason(t *testing.T) {
	var result Response
	if err := json.Unmarshal([]byte(`{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}`), &result); err != nil {
		t.Fatal(err)
	}
	if err := result.CompletionError(); err == nil || !strings.Contains(err.Error(), "max_output_tokens") {
		t.Fatalf("unexpected completion error: %v", err)
	}
}
