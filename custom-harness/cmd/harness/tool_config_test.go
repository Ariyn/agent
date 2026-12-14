package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestToolsFileReplacesDefaultTools(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tools.json")
	if err := os.WriteFile(path, []byte(`{"tools":[{"name":"read_fixture","kind":"local","handler":"read_file"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(env, nil, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	args := []string{"-tools-file", path, "-env-file", env, "-workspace", dir, "-web-search", "live", "-model", "example", "-prompt", "test", "-dry-run"}
	if err := run(t.Context(), args, &stdout, io.Discard); err != nil {
		t.Fatal(err)
	}
	var request struct {
		Tools        []responses.FunctionTool `json:"tools"`
		MaxToolCalls *int                     `json:"max_tool_calls"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Tools) != 1 || request.Tools[0].Name != "read_fixture" || request.MaxToolCalls != nil {
		t.Fatalf("unexpected request: %s", stdout.Bytes())
	}
}

func TestToolConfigRejectsInvalidBindings(t *testing.T) {
	for _, tt := range []struct {
		name, manifest, want string
	}{
		{"duplicate tool", `{"tools":[{"name":"read","kind":"local","handler":"read_file"},{"name":"read","kind":"local","handler":"read_file"}]}`, "duplicate tool name"},
		{"unknown server", `{"tools":[{"name":"echo","kind":"mcp","server":"missing","tool":"echo"}]}`, "unknown MCP server"},
		{"missing transport", `{"mcp_servers":{"echo":{"url":"https://example.com/mcp"}},"tools":[]}`, "unknown transport"},
		{"stdio with URL", `{"mcp_servers":{"echo":{"transport":"stdio","url":"https://example.com/mcp"}},"tools":[]}`, "stdio uses a command"},
		{"HTTP with command", `{"mcp_servers":{"echo":{"transport":"streamable_http","command":"echo"}},"tools":[]}`, "streamable_http uses a URL"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseTools([]byte(tt.manifest))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestToolConfigRejectsInvalidRetryPolicies(t *testing.T) {
	const tool = `{"mcp_servers":{"fixture":{"transport":"streamable_http","url":"https://example.com/mcp"}},"tools":[{"name":"lookup","kind":"mcp","server":"fixture","tool":"lookup","retry":`
	for _, tc := range []struct{ policy, want string }{
		{`{"max_attempts":2,"on":["connection_refused"]}`, "requires read_only"},
		{`{"read_only":true,"max_attempts":3,"on":["connection_refused"]}`, "max_attempts must be 2"},
		{`{"read_only":true,"max_attempts":2,"on":["connection_refused"],"backoff_ms":120001}`, "backoff_ms"},
		{`{"read_only":true,"max_attempts":2,"on":["response_timeout"]}`, "unsupported or duplicate"},
	} {
		if _, err := parseTools([]byte(tool + tc.policy + `}]}`)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("policy %s: got %v, want %q", tc.policy, err, tc.want)
		}
	}
	const stdio = `{"mcp_servers":{"fixture":{"transport":"stdio","command":"fixture"}},"tools":[{"name":"lookup","kind":"mcp","server":"fixture","tool":"lookup","retry":{"read_only":true,"max_attempts":2,"on":["connection_refused"]}}]}`
	if _, err := parseTools([]byte(stdio)); err == nil || !strings.Contains(err.Error(), "requires a streamable_http MCP tool") {
		t.Fatalf("stdio retry got %v", err)
	}
}

func startEchoMCP(t *testing.T) string {
	t.Helper()
	httpServer := httptest.NewServer(echoMCPHandler(nil))
	t.Cleanup(httpServer.Close)
	return httpServer.URL
}

func echoMCPHandler(opts *mcp.ServerOptions) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, opts)
	server.AddTool(&mcp.Tool{
		Name: "echo", Description: "Echo the text", InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
	}, func(_ context.Context, request *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var input struct{ Text string }
		if err := json.Unmarshal(request.Params.Arguments, &input); err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: input.Text}}}, nil
	})
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
}

func TestDeclaredHTTPMCPToolRoundTrip(t *testing.T) {
	manifest := `{"mcp_servers":{"fixture":{"transport":"streamable_http","url":"` + startEchoMCP(t) + `"}},` +
		`"tools":[{"name":"public_echo","kind":"mcp","server":"fixture","tool":"echo","retry":{"read_only":true,"max_attempts":2,"on":["connection_refused"],"backoff_ms":10}},{"name":"web_search","kind":"hosted","type":"web_search"}]}`
	tools, err := parseTools([]byte(manifest))
	if err != nil {
		t.Fatal(err)
	}
	config := runConfig{model: "example-model", webSearchMode: "live", maxToolCalls: 12, tools: tools}
	request, functions, cleanup, err := config.prepare(t.Context(), "Call public_echo")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(request.Tools) != 2 || len(functions) != 1 || functions[0].Definition.Name != "public_echo" {
		t.Fatalf("unexpected tool registrations %v", request.Tools)
	}
	if retry := functions[0].Retry; retry == nil || retry.MaxAttempts != 2 || retry.BackoffMS != 10 {
		t.Fatalf("unexpected retry policy %+v", retry)
	}
	web, ok := request.Tools[1].(responses.WebSearchTool)
	if !ok || web.Type != "web_search" || !web.ExternalWebAccess || request.MaxToolCalls != 12 {
		t.Fatalf("unexpected hosted tool settings: %+v, budget %d", request.Tools[1], request.MaxToolCalls)
	}
	respond := func(_ context.Context, req responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		var response responses.Response
		if len(req.Input) == 1 {
			err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"function_call","status":"completed","call_id":"call_1","name":"public_echo","arguments":"{\"text\":\"from MCP\"}"}]}`), &response)
			return response, err
		}
		output, ok := req.Input[len(req.Input)-1].(responses.FunctionCallOutput)
		if !ok || output.CallID != "call_1" || !strings.Contains(output.Output, `"text":"from MCP"`) {
			t.Fatalf("unexpected tool output %+v", req.Input[len(req.Input)-1])
		}
		err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"Done"}]}]}`), &response)
		return response, err
	}
	result, err := harness.Run(t.Context(), request, respond, functions, func(harness.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if result.FinalRound != 2 || result.Response.Text() != "Done" {
		t.Fatalf("unexpected run result %+v", result)
	}
	apiResult, err := agentResponse(result, config)
	if err != nil || apiResult.ToolCalls == nil || len(*apiResult.ToolCalls) != 1 {
		t.Fatalf("missing MCP call in API result: %+v, %v", apiResult, err)
	}
	call := (*apiResult.ToolCalls)[0]
	if call.Server != "fixture" || call.Tool != "public_echo" || call.Status != "completed" {
		t.Fatalf("unexpected MCP call %+v", call)
	}
}
