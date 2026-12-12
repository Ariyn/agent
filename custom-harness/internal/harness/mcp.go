package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type MCPBinder func(ctx context.Context, bindings map[string]string, refreshCatalog bool) (map[string]Function, error)

func ConnectMCP(ctx context.Context, server string, transport mcp.Transport) (MCPBinder, func(), error) {
	if err := budget.Spend(ctx, budget.MCPConnect); err != nil {
		return nil, nil, err
	}
	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "custom-harness", Version: "1"}, nil)
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connect: %w", err)
	}

	var catalog map[string]*mcp.Tool
	bind := func(ctx context.Context, bindings map[string]string, refreshCatalog bool) (map[string]Function, error) {
		refresh := refreshCatalog || catalog == nil
		for _, remoteName := range bindings {
			refresh = refresh || catalog[remoteName] == nil
		}
		if refresh {
			listCtx, phase := telemetry.Begin(ctx, "mcp.list_tools", "mcp.list_tools", "", telemetry.Fields{"server": server, "stage": "mcp_prepare"})
			listCtx, cancel := context.WithTimeout(listCtx, 15*time.Second)
			defer cancel()
			next := make(map[string]*mcp.Tool)
			params := &mcp.ListToolsParams{}
			for {
				if err := budget.Spend(listCtx, budget.MCPListTools); err != nil {
					phase.End(err, nil)
					return nil, fmt.Errorf("list tools: %w", err)
				}
				page, err := session.ListTools(listCtx, params)
				if err != nil {
					phase.End(err, nil)
					return nil, fmt.Errorf("list tools: %w", err)
				}
				for _, tool := range page.Tools {
					next[tool.Name] = tool
				}
				if page.NextCursor == "" {
					break
				}
				params.Cursor = page.NextCursor
			}
			catalog = next
			phase.End(nil, telemetry.Fields{"tool_count": len(catalog)})
		}
		functions := make(map[string]Function, len(bindings))
		for name, remoteName := range bindings {
			tool, ok := catalog[remoteName]
			if !ok {
				return nil, fmt.Errorf("tool %q for %q was not listed by the server", remoteName, name)
			}
			schema, err := json.Marshal(tool.InputSchema)
			if err != nil {
				return nil, fmt.Errorf("encode schema for %q: %w", remoteName, err)
			}
			functions[name] = Function{
				Definition: responses.FunctionTool{Type: "function", Name: name, Description: tool.Description, Parameters: schema},
				Server:     server,
				MCP:        true,
				Call: func(ctx context.Context, arguments string) (string, error) {
					return callMCP(ctx, session, remoteName, arguments)
				},
			}
		}
		return functions, nil
	}
	return bind, func() { session.Close() }, nil
}

func callMCP(ctx context.Context, session *mcp.ClientSession, name, arguments string) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &fields); err != nil || fields == nil {
		return "", errors.New("MCP tool arguments must be a JSON object")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: fields})
	if err != nil {
		return "", fmt.Errorf("MCP tool result unavailable: %w", err)
	}
	if result.IsError {
		for _, item := range result.Content {
			if text, ok := item.(*mcp.TextContent); ok && text.Text != "" {
				return "", errors.New(text.Text)
			}
		}
		return "", errors.New("MCP tool returned an error")
	}
	if result.StructuredContent != nil {
		payload, err := json.Marshal(result.StructuredContent)
		return string(payload), err
	}
	payload, err := json.Marshal(result.Content)
	return string(payload), err
}
