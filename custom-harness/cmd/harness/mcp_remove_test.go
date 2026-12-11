package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
)

func TestMCPRemoveUnreachableServer(t *testing.T) {
	path := emptyToolsFile(t)
	missingCommand := filepath.Join(filepath.Dir(path), "missing-mcp-server")
	manifest := toolConfig{
		Servers: map[string]mcpServerConfig{
			"stale": {Transport: "stdio", Command: missingCommand},
			"kept":  {Transport: "streamable_http", URL: startEchoMCP(t)},
		},
		Tools: []toolDeclaration{
			{Name: "stale_one", Kind: "mcp", Server: "stale", Tool: "one"},
			{Name: "keep_echo", Kind: "mcp", Server: "kept", Tool: "echo"},
			{Name: "stale_two", Kind: "mcp", Server: "stale", Tool: "two"},
			{Name: "web_search", Kind: "hosted", Type: "web_search"},
			{Name: mcpRemoveName, Kind: "mcp", Server: "stale", Tool: "legacy_alias"},
		},
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	config := runConfig{model: "example", toolsPath: path, tools: manifest, webSearchMode: "disabled"}
	if _, _, cleanup, err := config.prepare(t.Context(), "test"); err == nil {
		cleanup()
		t.Fatal("ordinary run should report the unreachable server")
	}

	config.manageTools = true
	request, functions, cleanup, err := config.prepare(t.Context(), "remove stale")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(functions) != 3 || functions[0].Definition.Name != "keep_echo" || functions[2].Definition.Name != mcpRemoveName {
		t.Fatalf("unexpected management tool list: %v", request.Tools)
	}
	if strings.Count(request.Instructions, `MCP server "stale"`) != 1 {
		t.Fatalf("missing or repeated unavailable server notice: %q", request.Instructions)
	}
	remove := functions[2].Call
	text, err := remove(t.Context(), `{"server":"stale"}`)
	if err != nil {
		t.Fatal(err)
	}
	var result mcpRemoveResult
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	if result.Status != "removed" || result.Server != "stale" || result.EffectiveFrom != "next_run" || !slices.Equal(result.Tools, []string{"stale_one", "stale_two", mcpRemoveName}) {
		t.Fatalf("unexpected removal result: %s", text)
	}
	stored, err := loadTools(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Servers) != 1 || stored.Servers["kept"].URL != manifest.Servers["kept"].URL || !slices.Equal(stored.Tools, []toolDeclaration{manifest.Tools[1], manifest.Tools[3]}) {
		t.Fatalf("unexpected persisted manifest: %+v", stored)
	}
	if len(config.tools.Servers) != 2 || len(config.tools.Tools) != 5 {
		t.Fatal("removal mutated the active run snapshot")
	}
	before := readToolsBytes(t, path)
	text, err = remove(t.Context(), `{"server":"stale"}`)
	if err != nil || !strings.Contains(text, `"status":"already_absent"`) || !bytes.Equal(before, readToolsBytes(t, path)) {
		t.Fatalf("repeated removal changed the manifest or failed: %q, %v", text, err)
	}
	if _, err := remove(t.Context(), `{"server":"kept","tool":"keep_echo"}`); err == nil || !bytes.Equal(before, readToolsBytes(t, path)) {
		t.Fatal("invalid arguments modified the manifest or were accepted")
	}

	var response responses.Response
	if err := json.Unmarshal([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"Removed"}]}]}`), &response); err != nil {
		t.Fatal(err)
	}
	apiResult, err := agentResponse(harness.Result{
		Response:  response,
		ToolCalls: []harness.ToolCall{{Server: "internal", Name: mcpRemoveName, Status: "completed"}},
	}, config)
	if err != nil || apiResult.ToolCalls == nil || len(*apiResult.ToolCalls) != 1 || (*apiResult.ToolCalls)[0].Tool != mcpRemoveName {
		t.Fatalf("HTTP response failed to include mcp_remove: %+v, %v", apiResult, err)
	}

	config.tools, config.manageTools = stored, false
	_, nextFunctions, closeNext, err := config.prepare(t.Context(), "next request")
	if err != nil {
		t.Fatal(err)
	}
	defer closeNext()
	if len(nextFunctions) != 1 || nextFunctions[0].Definition.Name != "keep_echo" {
		t.Fatal("next run did not preserve the remaining tool")
	}
}
