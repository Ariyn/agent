package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPAddWritesOnlyValidatedBindings(t *testing.T) {
	url := startEchoMCP(t)
	path := emptyToolsFile(t)
	tools, err := loadTools(path)
	if err != nil {
		t.Fatal(err)
	}
	config := runConfig{model: "example", toolsPath: path, tools: tools}
	_, functions, cleanup, err := config.prepare(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if len(functions) != 0 {
		t.Fatalf("ordinary run exposed %d functions", len(functions))
	}

	config.manageTools = true
	_, functions, cleanup, err = config.prepare(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(functions) != 2 || functions[0].Definition.Name != mcpAddName || functions[1].Definition.Name != mcpRemoveName {
		t.Fatal("management run must expose mcp_add and mcp_remove")
	}
	add := functions[0].Call
	args := `{"server":"fixture","connection":{"transport":"streamable_http","url":"` + url + `"},"tools":[{"name":"public_echo","tool":"echo"}]}`
	for _, want := range []string{"added", "already_exists"} {
		text, err := add(t.Context(), args)
		if err != nil {
			t.Fatal(err)
		}
		var result mcpAddResult
		if err := json.Unmarshal([]byte(text), &result); err != nil {
			t.Fatal(err)
		}
		if result.Status != want || result.AvailableFrom != "next_run" {
			t.Fatalf("got %s, want %q and next_run", text, want)
		}
	}
	before := readToolsBytes(t, path)
	for _, tt := range []struct{ args, want string }{
		{`{"server":"fixture","tools":[{"name":"second_echo","tool":"echo"},{"name":"missing","tool":"missing"}]}`, "was not listed"},
		{`{"server":"fixture","tools":[{"name":"public_echo","tool":"other"}]}`, "different binding"},
		{strings.Replace(args, url, url+"/different", 1), "different connection"},
		{`{"server":"unregistered","connection":{"transport":"stdio","command":"test"},"tools":[{"name":"echo","tool":"echo"}]}`, "unknown field"},
	} {
		if _, err := add(t.Context(), tt.args); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Fatalf("got %v, want %q", err, tt.want)
		}
		if !bytes.Equal(before, readToolsBytes(t, path)) {
			t.Fatal("failed registration changed the manifest")
		}
	}
	if len(config.tools.Tools) != 0 || len(functions) != 2 {
		t.Fatal("registration mutated the active run")
	}

	config.manageTools = false
	config.tools, err = loadTools(path)
	if err != nil {
		t.Fatal(err)
	}
	_, functions, closeNext, err := config.prepare(t.Context(), "next request")
	if err != nil {
		t.Fatal(err)
	}
	defer closeNext()
	if len(functions) != 1 || functions[0].Definition.Name != "public_echo" {
		t.Fatal("next run did not expose the registered tool")
	}
	output, err := functions[0].Call(t.Context(), `{"text":"registered"}`)
	if err != nil || !strings.Contains(output, `"text":"registered"`) {
		t.Fatalf("MCP echo returned %q, %v", output, err)
	}
}

func TestMCPAddPreservesExistingRetryPolicy(t *testing.T) {
	path := emptyToolsFile(t)
	manifest := []byte(`{"mcp_servers":{"fixture":{"transport":"streamable_http","url":"https://example.com/mcp"}},"tools":[{"name":"lookup","kind":"mcp","server":"fixture","tool":"lookup","retry":{"read_only":true,"max_attempts":2,"on":["connection_refused"]}}]}`)
	if err := os.WriteFile(path, manifest, 0600); err != nil {
		t.Fatal(err)
	}
	config := runConfig{toolsPath: path, manageTools: true}
	output, err := config.mcpAddFunction().Call(t.Context(), `{"server":"fixture","tools":[{"name":"lookup","tool":"lookup"}]}`)
	if err != nil || !strings.Contains(output, `"status":"already_exists"`) || !bytes.Equal(manifest, readToolsBytes(t, path)) {
		t.Fatalf("MCP add returned %q, %v, or changed the saved retry policy", output, err)
	}
}

func TestConcurrentMCPAddsPreserveBothBindings(t *testing.T) {
	url := startEchoMCP(t)
	path := emptyToolsFile(t)
	config := runConfig{toolsPath: path, manageTools: true}
	add := config.mcpAddFunction().Call
	results := make(chan error, 2)
	for _, name := range []string{"first_echo", "second_echo"} {
		go func() {
			_, err := add(t.Context(), `{"server":"fixture","connection":{"transport":"streamable_http","url":"`+url+
				`"},"tools":[{"name":"`+name+`","tool":"echo"}]}`)
			results <- err
		}()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	tools, err := loadTools(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 2 || tools.Tools[0].Name == tools.Tools[1].Name {
		t.Fatalf("expected two distinct bindings, got %+v", tools.Tools)
	}
}

func emptyToolsFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tools.json")
	if err := os.WriteFile(path, []byte(`{"tools":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readToolsBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
