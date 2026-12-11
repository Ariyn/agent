package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"custom-harness/internal/responses"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// OpenMCP binds publicly exposed function names to tools on one MCP session.
func OpenMCP(ctx context.Context, server string, transport mcp.Transport, bindings map[string]string) (map[string]Function, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "custom-harness", Version: "1"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("connect: %w", err)
	}
	closeSession := func() { session.Close() }

	available := make(map[string]*mcp.Tool)
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			closeSession()
			return nil, nil, fmt.Errorf("list tools: %w", err)
		}
		available[tool.Name] = tool
	}
	functions := make(map[string]Function, len(bindings))
	for name, remoteName := range bindings {
		tool, ok := available[remoteName]
		if !ok {
			closeSession()
			return nil, nil, fmt.Errorf("tool %q for %q was not listed by the server", remoteName, name)
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			closeSession()
			return nil, nil, fmt.Errorf("encode schema for %q: %w", remoteName, err)
		}
		functions[name] = Function{
			Definition: responses.FunctionTool{
				Type: "function", Name: name, Description: tool.Description, Parameters: schema,
			},
			Server: server,
			Call: func(ctx context.Context, arguments string) (string, error) {
				return callMCP(ctx, session, remoteName, arguments)
			},
		}
	}
	return functions, closeSession, nil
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
