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
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestManagedRunRefreshesMCPBetweenRounds(t *testing.T) {
	keep, inventory := startCountedMCP(t), startCountedMCP(t)
	config := managedEchoConfig(t, keep.url)
	var events []harness.Event
	config.client = scriptedModel(t,
		func(req modelRequest) []map[string]any {
			req.checkTools(t, "keep_echo", mcpAddName, mcpRemoveName, "web_search")
			return modelCalls(t, mcpAddName, "add", map[string]any{
				"server":     "inventory",
				"connection": map[string]string{"transport": "streamable_http", "url": inventory.url},
				"tools":      []map[string]string{{"name": "lookup_stock", "tool": "echo"}},
			})
		},
		func(req modelRequest) []map[string]any {
			req.checkTools(t, "keep_echo", "lookup_stock", mcpAddName, mcpRemoveName, "web_search")
			req.checkOutput(t, "add", `"activation":"pending"`)
			return modelCalls(t, "lookup_stock", "call_added", map[string]string{"text": "added-result"})
		},
		func(req modelRequest) []map[string]any {
			req.checkTools(t, "keep_echo", "lookup_stock", mcpAddName, mcpRemoveName, "web_search")
			req.checkOutput(t, "call_added", "added-result")
			calls := modelCalls(t, mcpRemoveName, "remove", map[string]string{"server": "inventory"})
			return append(calls, modelCalls(t, "lookup_stock", "same_round", map[string]string{"text": "same-round-result"})...)
		},
		func(req modelRequest) []map[string]any {
			req.checkTools(t, "keep_echo", mcpAddName, mcpRemoveName, "web_search")
			req.checkOutput(t, "remove", `"effective_from":"next_round"`)
			req.checkOutput(t, "same_round", "same-round-result")
			if inventory.closed.Load() != 1 || keep.closed.Load() != 0 {
				t.Fatal("only the removed server's session should be closed at the round boundary")
			}
			return modelCalls(t, "keep_echo", "call_kept", map[string]string{"text": "kept-result"})
		},
		func(req modelRequest) []map[string]any {
			req.checkOutput(t, "call_kept", "kept-result")
			return modelAnswer("complete")
		},
	)
	result, err := config.run(t.Context(), "test", func(event harness.Event) { events = append(events, event) })
	if err != nil || result.Response.Text() != "complete" {
		t.Fatalf("unexpected run result: %q, %v", result.Response.Text(), err)
	}
	if keep.started.Load() != 1 || inventory.started.Load() != 1 || keep.closed.Load() != 1 || inventory.closed.Load() != 1 {
		t.Fatalf("each server should open and close once, got keep (%d, %d), inventory (%d, %d)",
			keep.started.Load(), keep.closed.Load(), inventory.started.Load(), inventory.closed.Load())
	}
	var refreshed []int
	for _, event := range events {
		if event.Type == "tools.refreshed" {
			refreshed = append(refreshed, event.Round)
		}
	}
	if !slices.Equal(refreshed, []int{1, 3}) {
		t.Fatalf("unexpected refresh boundaries: %v", refreshed)
	}
	apiResult, err := agentResponse(result, config)
	if err != nil || apiResult.ToolCalls == nil {
		t.Fatalf("missing HTTP tool results: %v", err)
	}
	var names []string
	for _, call := range *apiResult.ToolCalls {
		names = append(names, call.Tool)
	}
	if !slices.Equal(names, []string{mcpAddName, "lookup_stock", mcpRemoveName, "lookup_stock", "keep_echo"}) {
		t.Fatalf("unexpected HTTP tool calls: %v", names)
	}
}

func TestManagedRunKeepsActiveToolsWhenRefreshFails(t *testing.T) {
	keep, inventory := startCountedMCP(t), startCountedMCP(t)
	config := managedEchoConfig(t, keep.url)
	var failed bool
	config.client = scriptedModel(t,
		func(req modelRequest) []map[string]any {
			// Another editor adds a server after this run has loaded its active tools.
			latest, err := loadTools(config.toolsPath)
			if err != nil {
				t.Fatal(err)
			}
			latest.Servers["broken"] = mcpServerConfig{Transport: "stdio", Command: filepath.Join(t.TempDir(), "missing")}
			latest.Tools = append(latest.Tools, toolDeclaration{Name: "broken_echo", Kind: "mcp", Server: "broken", Tool: "echo"})
			if err := saveToolsFile(t.Context(), config.toolsPath, latest); err != nil {
				t.Fatal(err)
			}
			return modelCalls(t, mcpAddName, "add", map[string]any{
				"server":     "inventory",
				"connection": map[string]string{"transport": "streamable_http", "url": inventory.url},
				"tools":      []map[string]string{{"name": "lookup_stock", "tool": "echo"}},
			})
		},
		func(req modelRequest) []map[string]any {
			req.checkTools(t, "keep_echo", mcpAddName, mcpRemoveName, "web_search")
			req.checkOutput(t, "add", `"status":"added"`)
			if !strings.Contains(req.Instructions, "could not be activated") {
				t.Fatal("next model request must disclose the refresh failure")
			}
			if inventory.closed.Load() != 1 || keep.closed.Load() != 0 {
				t.Fatal("failed refresh must close the staged session and preserve the active one")
			}
			return modelCalls(t, "keep_echo", "call_kept", map[string]string{"text": "still-active"})
		},
		func(req modelRequest) []map[string]any {
			req.checkOutput(t, "call_kept", "still-active")
			return modelAnswer("retained")
		},
	)
	result, err := config.run(t.Context(), "test", func(event harness.Event) {
		failed = failed || event.Type == "tools.refresh_failed"
	})
	if err != nil || !failed || result.Response.Text() != "retained" {
		t.Fatalf("unexpected failed-refresh run: %q, failed=%t, %v", result.Response.Text(), failed, err)
	}
	stored, err := loadTools(config.toolsPath)
	if err != nil || stored.Servers["inventory"].URL != inventory.url {
		t.Fatalf("refresh failure lost the saved registration: %v", err)
	}
}

func TestBudgetChargesMCPAndResetsForEachJob(t *testing.T) {
	echo := startCountedMCP(t)
	config := managedEchoConfig(t, echo.url)
	config.webSearchMode = "disabled"
	settings, err := budget.Load("../../budget.example.json")
	if err != nil {
		t.Fatal(err)
	}
	settings.Credits = 37
	config.budget = settings
	for range 2 {
		config.client = scriptedModel(t,
			func(req modelRequest) []map[string]any {
				return modelCalls(t, "keep_echo", "echo", map[string]string{"text": "budgeted-evidence"})
			},
			func(req modelRequest) []map[string]any {
				if len(req.Tools) != 0 {
					t.Fatalf("final request exposed tools: %v", req.Tools)
				}
				req.checkOutput(t, "echo", "budgeted-evidence")
				return modelAnswer("complete")
			},
		)
		var summary *budget.Summary
		result, err := config.run(t.Context(), "test", func(event harness.Event) {
			if event.Budget != nil {
				summary = event.Budget
			}
		})
		if err != nil || result.Response.Text() != "complete" {
			t.Fatalf("unexpected result: %q, %v", result.Response.Text(), err)
		}
		if summary == nil || summary.Spent != 37 || summary.FinalAnswerReason != "credits" {
			t.Fatalf("unexpected budget: %+v", summary)
		}
		for _, action := range []string{budget.MCPConnect, budget.MCPListTools, budget.MCPTool} {
			if summary.Actions[action] != (budget.Usage{Count: 1, Credits: 4}) {
				t.Fatalf("%s budget = %+v", action, summary.Actions[action])
			}
		}
	}
	if echo.started.Load() != 2 || echo.closed.Load() != 2 {
		t.Fatalf("sessions started %d, closed %d", echo.started.Load(), echo.closed.Load())
	}
}

type countedMCP struct {
	url     string
	started atomic.Int32
	closed  atomic.Int32
}

func startCountedMCP(t *testing.T) *countedMCP {
	t.Helper()
	stats := &countedMCP{}
	handler := echoMCPHandler(&mcp.ServerOptions{InitializedHandler: func(context.Context, *mcp.InitializedRequest) {
		stats.started.Add(1)
	}})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			stats.closed.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	stats.url = server.URL
	return stats
}

func managedEchoConfig(t *testing.T, url string) runConfig {
	t.Helper()
	path := emptyToolsFile(t)
	manifest := toolConfig{
		Servers: map[string]mcpServerConfig{"keep": {Transport: "streamable_http", URL: url}},
		Tools: []toolDeclaration{
			{Name: "keep_echo", Kind: "mcp", Server: "keep", Tool: "echo"},
			{Name: "web_search", Kind: "hosted", Type: "web_search"},
		},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return runConfig{model: "example", apiKey: "test", tools: manifest, toolsPath: path, manageTools: true, webSearchMode: "live", maxToolCalls: 12}
}

type modelRequest struct {
	Instructions string
	Tools        []struct{ Name, Type string }
	Input        []responses.FunctionCallOutput
	MaxToolCalls int `json:"max_tool_calls"`
}

func (req modelRequest) checkTools(t *testing.T, expected ...string) {
	t.Helper()
	var names []string
	for _, tool := range req.Tools {
		if tool.Type == "function" {
			names = append(names, tool.Name)
		} else {
			names = append(names, tool.Type)
		}
	}
	if !slices.Equal(names, expected) || req.MaxToolCalls != 12 {
		t.Fatalf("got tools %v and budget %d, want %v and 12", names, req.MaxToolCalls, expected)
	}
}

func (req modelRequest) checkOutput(t *testing.T, callID, text string) {
	t.Helper()
	for _, item := range req.Input {
		if item.Type == "function_call_output" && item.CallID == callID && strings.Contains(item.Output, text) {
			return
		}
	}
	t.Fatalf("missing output for %q containing %q", callID, text)
}

type modelTransport func(*http.Request) (*http.Response, error)

func (f modelTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func scriptedModel(t *testing.T, rounds ...func(modelRequest) []map[string]any) *http.Client {
	t.Helper()
	index := 0
	return &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
		if index == len(rounds) {
			t.Fatal("unexpected extra model request")
		}
		var request modelRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		items := rounds[index](request)
		index++
		body, err := json.Marshal(map[string]any{"status": "completed", "output": items})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body))}, nil
	})}
}

func modelCalls(t *testing.T, name, id string, arguments any) []map[string]any {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	return []map[string]any{{"type": "function_call", "status": "completed", "name": name, "call_id": id, "arguments": string(encoded)}}
}

func modelAnswer(text string) []map[string]any {
	return []map[string]any{{"type": "message", "content": []map[string]string{{"type": "output_text", "text": text}}}}
}
