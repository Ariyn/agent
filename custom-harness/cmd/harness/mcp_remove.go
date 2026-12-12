package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
)

const mcpRemoveName = "mcp_remove"

func isMCPManagementTool(name string) bool {
	return name == mcpAddName || name == mcpRemoveName
}

type mcpRemoveResult struct {
	Status        string   `json:"status"`
	Server        string   `json:"server"`
	Tools         []string `json:"tools"`
	EffectiveFrom string   `json:"effective_from"`
	Activation    string   `json:"activation,omitempty"`
}

func (config runConfig) mcpRemoveFunction() harness.Function {
	return harness.Function{
		Definition: responses.FunctionTool{
			Type:        "function",
			Name:        mcpRemoveName,
			Description: "Remove an MCP server and all its exposed tools from the manifest and queue the removal for the next model round.",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"server": {"type": "string", "description": "Exact server name in the tool manifest"}
				},
				"required": ["server"],
				"additionalProperties": false
			}`),
			Strict: true,
		},
		Server: "internal",
		Call: func(ctx context.Context, arguments string) (string, error) {
			var input struct {
				Server string `json:"server"`
			}
			if err := decodeStrictJSON([]byte(arguments), &input); err != nil {
				return "", fmt.Errorf("invalid mcp_remove arguments: %w", err)
			}
			result, err := config.removeMCP(ctx, input.Server)
			if err != nil {
				return "", err
			}
			body, err := json.Marshal(result)
			return string(body), err
		},
	}
}

func (config runConfig) removeMCP(ctx context.Context, server string) (mcpRemoveResult, error) {
	if !config.manageTools || config.toolsPath == "" {
		return mcpRemoveResult{}, errors.New("mcp_remove requires -manage-tools and -tools-file")
	}
	if !functionName.MatchString(server) {
		return mcpRemoveResult{}, errors.New("mcp_remove requires a valid server name")
	}
	lock, err := lockToolsFile(ctx, config.toolsPath)
	if err != nil {
		return mcpRemoveResult{}, fmt.Errorf("lock tools file: %w", err)
	}
	defer lock.Close()
	latest, err := loadTools(config.toolsPath)
	if err != nil {
		return mcpRemoveResult{}, err
	}
	result := mcpRemoveResult{
		Status: "already_absent", Server: server, Tools: []string{}, EffectiveFrom: "next_run",
	}
	if _, exists := latest.Servers[server]; !exists {
		result.EffectiveFrom, result.Activation = config.scheduleToolRefresh(ctx, latest, server)
		return result, nil
	}
	delete(latest.Servers, server)
	remaining := latest.Tools[:0]
	for _, tool := range latest.Tools {
		if tool.Kind == "mcp" && tool.Server == server {
			result.Tools = append(result.Tools, tool.Name)
			continue
		}
		remaining = append(remaining, tool)
	}
	latest.Tools = remaining
	if err := saveToolsFile(ctx, config.toolsPath, latest); err != nil {
		return mcpRemoveResult{}, fmt.Errorf("save tools file: %w", err)
	}
	result.Status = "removed"
	result.EffectiveFrom, result.Activation = config.scheduleToolRefresh(ctx, latest, server)
	return result, nil
}
