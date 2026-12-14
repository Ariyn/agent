package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
)

const mcpAddName = "mcp_add"

type mcpAddInput struct {
	Server     string `json:"server"`
	Connection *struct {
		Transport string `json:"transport"`
		URL       string `json:"url"`
	} `json:"connection"`
	Tools []struct {
		Name string `json:"name"`
		Tool string `json:"tool"`
	} `json:"tools"`
}

type mcpAddResult struct {
	Status        string   `json:"status"`
	Server        string   `json:"server"`
	Tools         []string `json:"tools"`
	AvailableFrom string   `json:"available_from"`
	Activation    string   `json:"activation,omitempty"`
}

func (config runConfig) mcpAddFunction() harness.Function {
	return harness.Function{
		Definition: responses.FunctionTool{
			Type: "function",
			Name: mcpAddName,
			Description: "Register selected MCP tools and queue them for the next model round. For a new server, supply a Streamable HTTP connection. " +
				"For a server already in the manifest, supply only its name and the tools to expose.",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"server": {"type": "string", "description": "Server name in the tool manifest"},
					"connection": {
						"type": "object",
						"properties": {
							"transport": {"type": "string", "enum": ["streamable_http"]},
							"url": {"type": "string", "description": "MCP endpoint URL"}
						},
						"required": ["transport", "url"],
						"additionalProperties": false
					},
					"tools": {
						"type": "array",
						"minItems": 1,
						"items": {
							"type": "object",
							"properties": {
								"name": {"type": "string", "description": "Tool name exposed to the model"},
								"tool": {"type": "string", "description": "Name listed by the MCP server"}
							},
							"required": ["name", "tool"],
							"additionalProperties": false
						}
					}
				},
				"required": ["server", "tools"],
				"additionalProperties": false
			}`),
		},
		Server: "internal",
		Call: func(ctx context.Context, arguments string) (string, error) {
			var input mcpAddInput
			if err := decodeStrictJSON([]byte(arguments), &input); err != nil {
				return "", fmt.Errorf("invalid mcp_add arguments: %w", err)
			}
			result, err := config.addMCP(ctx, input)
			if err != nil {
				return "", err
			}
			body, err := json.Marshal(result)
			return string(body), err
		},
	}
}

func (config runConfig) addMCP(ctx context.Context, input mcpAddInput) (mcpAddResult, error) {
	if !config.manageTools || config.toolsPath == "" {
		return mcpAddResult{}, errors.New("mcp_add requires -manage-tools and -tools-file")
	}
	if !functionName.MatchString(input.Server) || len(input.Tools) == 0 {
		return mcpAddResult{}, errors.New("mcp_add requires a valid server name and at least one tool")
	}
	bindings := make(map[string]string, len(input.Tools))
	result := mcpAddResult{Status: "already_exists", Server: input.Server, AvailableFrom: "next_run"}
	for _, tool := range input.Tools {
		if !functionName.MatchString(tool.Name) || isMCPManagementTool(tool.Name) || strings.TrimSpace(tool.Tool) == "" {
			return mcpAddResult{}, fmt.Errorf("invalid MCP tool binding %q", tool.Name)
		}
		if _, exists := bindings[tool.Name]; exists {
			return mcpAddResult{}, fmt.Errorf("duplicate MCP tool name %q", tool.Name)
		}
		bindings[tool.Name] = tool.Tool
		result.Tools = append(result.Tools, tool.Name)
	}
	if input.Connection != nil && input.Connection.Transport != "streamable_http" {
		return mcpAddResult{}, errors.New("new MCP connections must use streamable_http; reference a configured STDIO server by name")
	}

	var closeSession func()
	defer func() {
		if closeSession != nil {
			closeSession()
		}
	}()
	lock, err := lockToolsFile(ctx, config.toolsPath)
	if err != nil {
		return mcpAddResult{}, fmt.Errorf("lock tools file: %w", err)
	}
	defer lock.Close()
	latest, err := loadTools(config.toolsPath)
	if err != nil {
		return mcpAddResult{}, err
	}
	server, exists := latest.Servers[input.Server]
	if input.Connection != nil {
		if exists && (server.Transport != input.Connection.Transport || server.URL != input.Connection.URL) {
			return mcpAddResult{}, fmt.Errorf("MCP server %q already has a different connection", input.Server)
		}
		if !exists {
			server = mcpServerConfig{Transport: input.Connection.Transport, URL: input.Connection.URL}
			if latest.Servers == nil {
				latest.Servers = make(map[string]mcpServerConfig)
			}
			latest.Servers[input.Server] = server
		}
	} else if !exists {
		return mcpAddResult{}, fmt.Errorf("MCP server %q requires a connection", input.Server)
	}

	registered := make(map[string]toolDeclaration, len(latest.Tools))
	for _, tool := range latest.Tools {
		registered[tool.Name] = tool
	}
	for _, name := range result.Tools {
		tool := toolDeclaration{Name: name, Kind: "mcp", Server: input.Server, Tool: bindings[name]}
		if existing, ok := registered[name]; ok {
			if existing.Kind != tool.Kind || existing.Server != tool.Server || existing.Tool != tool.Tool {
				return mcpAddResult{}, fmt.Errorf("tool %q already has a different binding", name)
			}
			continue
		}
		latest.Tools = append(latest.Tools, tool)
		result.Status = "added"
	}
	if result.Status == "already_exists" {
		result.AvailableFrom, result.Activation = config.scheduleToolRefresh(ctx, latest, input.Server)
		return result, nil
	}
	if err := latest.validate(); err != nil {
		return mcpAddResult{}, fmt.Errorf("invalid updated tools configuration: %w", err)
	}
	config.tools = latest
	if !config.toolEnabled(toolDeclaration{Kind: "mcp", Server: input.Server}) {
		return mcpAddResult{}, fmt.Errorf("MCP server %q is disabled for this run", input.Server)
	}
	_, closeSession, err = config.bindMCP(ctx, input.Server, bindings, true)
	if err != nil {
		return mcpAddResult{}, fmt.Errorf("verify MCP server %q: %w", input.Server, err)
	}
	if err := saveToolsFile(ctx, config.toolsPath, latest); err != nil {
		return mcpAddResult{}, fmt.Errorf("save tools file: %w", err)
	}
	result.AvailableFrom, result.Activation = config.scheduleToolRefresh(ctx, latest, input.Server)
	return result, nil
}
