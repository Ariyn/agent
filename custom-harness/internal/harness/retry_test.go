package harness

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMCPToolRetry(t *testing.T) {
	for _, tc := range []struct {
		name            string
		dialErr         error
		failBoth        bool
		abortResponse   bool
		noPolicy        bool
		credits         int
		wantAttempts    int
		wantReceived    int32
		wantAttemptLogs int
		wantCause       string
		wantSkipped     bool
		wantSuccess     bool
	}{
		{name: "connection refused", dialErr: syscall.ECONNREFUSED, credits: 40, wantAttempts: 2, wantReceived: 1, wantAttemptLogs: 2, wantCause: connectionRefused, wantSuccess: true},
		{name: "connect timeout", dialErr: os.ErrDeadlineExceeded, credits: 40, wantAttempts: 2, wantReceived: 1, wantAttemptLogs: 2, wantCause: connectTimeout, wantSuccess: true},
		{name: "both dials fail", dialErr: syscall.ECONNREFUSED, failBoth: true, credits: 40, wantAttempts: 2, wantAttemptLogs: 2, wantCause: connectionRefused},
		{name: "retry budget exhausted", dialErr: syscall.ECONNREFUSED, credits: 36, wantAttempts: 1, wantAttemptLogs: 1, wantCause: connectionRefused, wantSkipped: true},
		{name: "response dropped after POST", abortResponse: true, credits: 40, wantAttempts: 1, wantReceived: 1, wantAttemptLogs: 1},
		{name: "no policy", dialErr: syscall.ECONNREFUSED, noPolicy: true, credits: 40, wantAttempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calling, failedDial atomic.Bool
			var received atomic.Int32
			mcpServer := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
			mcpServer.AddTool(&mcp.Tool{Name: "lookup", InputSchema: json.RawMessage(`{"type":"object"}`)},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "fixture result"}}}, nil
				})
			handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpServer }, nil)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calling.Load() && r.Method == http.MethodPost {
					received.Add(1)
					if tc.abortResponse {
						panic(http.ErrAbortHandler)
					}
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			dialer := &net.Dialer{}
			httpTransport := &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					if calling.Load() && tc.dialErr != nil && (tc.failBoth || failedDial.CompareAndSwap(false, true)) {
						return nil, &net.OpError{Op: "dial", Net: network, Err: tc.dialErr}
					}
					return dialer.DialContext(ctx, network, address)
				},
			}
			ctx, ledger := budget.Start(t.Context(), testBudget(tc.credits))
			bind, closeSession, err := ConnectMCP(ctx, "fixture", &mcp.StreamableClientTransport{
				Endpoint: server.URL, DisableStandaloneSSE: true,
				HTTPClient: &http.Client{Transport: httpTransport, Timeout: time.Second},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession()
			tools, err := bind(ctx, map[string]string{"lookup": "lookup"}, false)
			if err != nil {
				t.Fatal(err)
			}
			tool := tools["lookup"]
			if !tc.noPolicy {
				tool.Retry = &RetryPolicy{ReadOnly: true, MaxAttempts: 2, On: []string{connectionRefused, connectTimeout}, BackoffMS: 1}
			}
			request := responses.NewTextRequest("example", "", "check inventory")
			ConfigureFunctions(&request, []Function{tool})
			respond := func(_ context.Context, request responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
				if len(request.Input) == 1 {
					calling.Store(true)
					return budgetResponse(t, `{"type":"function_call","name":"lookup","call_id":"call_lookup","arguments":"{}"}`), nil
				}
				calling.Store(false)
				output, ok := request.Input[len(request.Input)-1].(responses.FunctionCallOutput)
				want := "MCP tool result unavailable"
				if tc.wantSuccess {
					want = "fixture result"
				}
				if !ok || output.CallID != "call_lookup" || !strings.Contains(output.Output, want) {
					t.Fatalf("tool output = %+v, want %q", output, want)
				}
				return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`), nil
			}
			var attempts []Event
			var skipped bool
			result, err := Run(ctx, request, respond, []Function{tool}, func(event Event) {
				switch event.Type {
				case "tool.attempt.finished":
					attempts = append(attempts, event)
				case "tool.retry_skipped":
					if event.Reason != "credits" {
						t.Fatalf("unexpected skip: %+v", event)
					}
					skipped = true
				}
			})
			if err != nil || result.Response.Text() != "done" || len(result.ToolCalls) != 1 || result.FinalRound != 2 {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			charged := ledger.Summary().Actions[budget.MCPTool]
			if charged.Count != tc.wantAttempts || charged.Credits != 4*tc.wantAttempts ||
				received.Load() != tc.wantReceived || len(attempts) != tc.wantAttemptLogs || skipped != tc.wantSkipped {
				t.Fatalf("charged %+v, server received %d, attempts %+v, skipped %t", charged, received.Load(), attempts, skipped)
			}
			if len(attempts) > 0 && (attempts[0].Reason != tc.wantCause || attempts[0].Attempt != 1) {
				t.Fatalf("first attempt = %+v", attempts[0])
			}
			if len(attempts) == 2 && (attempts[1].Attempt != 2 || (attempts[1].Status == "completed") != tc.wantSuccess) {
				t.Fatalf("second attempt = %+v", attempts[1])
			}
		})
	}
}

func TestRetryBackoffMustFitExplorationDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	dialErr := &url.Error{Op: "Post", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}
	var called int
	tool := Function{
		Retry: &RetryPolicy{ReadOnly: true, MaxAttempts: 2, On: []string{connectionRefused}, BackoffMS: 2000},
		Call: func(context.Context, string) (string, error) {
			called++
			return "", dialErr
		},
	}
	var events []string
	_, err := invokeTool(ctx, tool, "mcp", "{}", Event{}, func(event Event) {
		events = append(events, event.Type+"/"+event.Reason)
	}, func() error { t.Fatal("unexpected retry"); return nil })
	if err != dialErr || called != 1 || !slices.Equal(events, []string{"tool.attempt.finished/connection_refused", "tool.retry_skipped/deadline"}) {
		t.Fatalf("error %v, calls %d, events %v", err, called, events)
	}
}
