package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"custom-harness/internal/responses"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func OpenPlaywright(ctx context.Context, origin, script string) ([]Function, func(), error) {
	target, err := url.Parse(origin)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") ||
		target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.ForceQuery ||
		target.Fragment != "" || (target.Path != "" && target.Path != "/") {
		return nil, nil, errors.New("PLAYWRIGHT_ORIGIN must be an HTTP(S) origin without credentials or a path")
	}
	script, err = filepath.Abs(script)
	if err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(script); err != nil {
		return nil, nil, fmt.Errorf("locate Playwright MCP script: %w", err)
	}

	home, err := os.MkdirTemp("", "custom-harness-browser-")
	if err != nil {
		return nil, nil, fmt.Errorf("prepare Playwright MCP directory: %w", err)
	}
	cmd := exec.Command("node", script)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + home,
		"PLAYWRIGHT_ORIGIN=" + origin,
		"PLAYWRIGHT_BROWSERS_PATH=0",
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "custom-harness-playwright", Version: "1"}, nil)
	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	session, err := client.Connect(initCtx, &mcp.CommandTransport{Command: cmd, TerminateDuration: time.Second}, nil)
	if err != nil {
		os.RemoveAll(home)
		return nil, nil, fmt.Errorf("connect Playwright MCP: %w", err)
	}
	closeSession := func() {
		session.Close()
		os.RemoveAll(home)
	}

	var functions []Function
	for tool, err := range session.Tools(initCtx, nil) {
		if err != nil {
			closeSession()
			return nil, nil, fmt.Errorf("list Playwright tools: %w", err)
		}
		switch tool.Name {
		case "read_page", "browser_observe", "browser_click", "browser_type", "browser_scroll":
		default:
			continue
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			closeSession()
			return nil, nil, fmt.Errorf("encode Playwright tool schema: %w", err)
		}
		functions = append(functions, Function{
			Definition: responses.FunctionTool{
				Type: "function", Name: tool.Name, Description: tool.Description, Parameters: schema, Strict: false,
			},
			Server: "playwright",
			Call: func(ctx context.Context, arguments string) (string, error) {
				return callPlaywright(ctx, session, tool.Name, arguments)
			},
		})
	}
	if len(functions) != 5 {
		closeSession()
		return nil, nil, errors.New("Playwright MCP did not expose the expected browser tools")
	}
	return functions, closeSession, nil
}

func callPlaywright(ctx context.Context, session *mcp.ClientSession, name, arguments string) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &fields); err != nil || fields == nil {
		return "", errors.New("Playwright tool arguments must be a JSON object")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: fields})
	if err != nil {
		return "", fmt.Errorf("Playwright result unavailable; observe the current page before retrying an action: %w", err)
	}
	if result.IsError {
		for _, item := range result.Content {
			if text, ok := item.(*mcp.TextContent); ok && text.Text != "" {
				return "", errors.New(text.Text)
			}
		}
		return "", errors.New("Playwright tool returned an error")
	}
	if result.StructuredContent == nil {
		return "", errors.New("Playwright tool returned no structured result")
	}
	payload, err := json.Marshal(result.StructuredContent)
	return string(payload), err
}
