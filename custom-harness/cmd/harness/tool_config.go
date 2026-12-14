package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"custom-harness/internal/harness"
)

//go:embed tools.default.json
var defaultTools []byte

var functionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type toolConfig struct {
	Servers map[string]mcpServerConfig `json:"mcp_servers,omitempty"`
	Tools   []toolDeclaration          `json:"tools"`
}

type toolDeclaration struct {
	Name    string               `json:"name"`
	Kind    string               `json:"kind"`
	Handler string               `json:"handler,omitempty"`
	Server  string               `json:"server,omitempty"`
	Tool    string               `json:"tool,omitempty"`
	Type    string               `json:"type,omitempty"`
	Retry   *harness.RetryPolicy `json:"retry,omitempty"`
}

type mcpServerConfig struct {
	Transport string   `json:"transport"`
	Preset    string   `json:"preset,omitempty"`
	Command   string   `json:"command,omitempty"`
	Args      []string `json:"args,omitempty"`
	URL       string   `json:"url,omitempty"`
}

func loadTools(path string) (toolConfig, error) {
	data := defaultTools
	if path != "" {
		var err error
		data, err = os.ReadFile(path)
		if err != nil {
			return toolConfig{}, fmt.Errorf("read tools file: %w", err)
		}
	}
	config, err := parseTools(data)
	if err != nil {
		return toolConfig{}, fmt.Errorf("invalid tools configuration: %w", err)
	}
	return config, nil
}

func parseTools(data []byte) (toolConfig, error) {
	var config toolConfig
	if err := decodeStrictJSON(data, &config); err != nil {
		return config, err
	}
	return config, config.validate()
}

func decodeStrictJSON(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON object")
	}
	return nil
}

func (config toolConfig) validate() error {
	if config.Tools == nil {
		return errors.New("tools must be an array")
	}
	for name, server := range config.Servers {
		if !functionName.MatchString(name) {
			return fmt.Errorf("invalid MCP server name %q", name)
		}
		if err := server.validate(); err != nil {
			return fmt.Errorf("MCP server %q: %w", name, err)
		}
	}
	names := make(map[string]bool, len(config.Tools))
	for _, tool := range config.Tools {
		if !functionName.MatchString(tool.Name) || names[tool.Name] {
			return fmt.Errorf("invalid or duplicate tool name %q", tool.Name)
		}
		names[tool.Name] = true
		if err := tool.validate(config.Servers); err != nil {
			return fmt.Errorf("tool %q: %w", tool.Name, err)
		}
	}
	return nil
}

func (tool toolDeclaration) validate(servers map[string]mcpServerConfig) error {
	switch tool.Kind {
	case "local":
		if _, ok := workspaceHandlers[tool.Handler]; !ok {
			return fmt.Errorf("unknown local handler %q", tool.Handler)
		}
		if tool.Server != "" || tool.Tool != "" || tool.Type != "" {
			return errors.New("local tool uses a handler")
		}
	case "mcp":
		if _, ok := servers[tool.Server]; !ok {
			return fmt.Errorf("unknown MCP server %q", tool.Server)
		}
		if strings.TrimSpace(tool.Tool) == "" || tool.Handler != "" || tool.Type != "" {
			return errors.New("MCP tool requires a server and tool name")
		}
	case "hosted":
		if tool.Name != "web_search" || tool.Type != "web_search" || tool.Handler != "" || tool.Server != "" || tool.Tool != "" {
			return errors.New("hosted tool requires name and type web_search")
		}
	default:
		return fmt.Errorf("unknown kind %q", tool.Kind)
	}
	if tool.Retry != nil {
		if tool.Kind != "mcp" || servers[tool.Server].Transport != "streamable_http" {
			return errors.New("retry requires a streamable_http MCP tool")
		}
		return tool.Retry.Validate()
	}
	return nil
}

func (server mcpServerConfig) validate() error {
	switch server.Transport {
	case "stdio":
		if server.URL != "" {
			return errors.New("stdio uses a command or preset")
		}
		if server.Preset == "playwright" && server.Command == "" && len(server.Args) == 0 {
			return nil
		}
		if server.Preset != "" || strings.TrimSpace(server.Command) == "" {
			return errors.New("stdio requires a command or the playwright preset")
		}
	case "streamable_http":
		if server.Command != "" || len(server.Args) != 0 || server.Preset != "" {
			return errors.New("streamable_http uses a URL")
		}
		endpoint, err := url.Parse(server.URL)
		if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
			endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" {
			return errors.New("streamable_http requires an HTTP(S) MCP URL without credentials or a fragment")
		}
	default:
		return fmt.Errorf("unknown transport %q", server.Transport)
	}
	return nil
}
