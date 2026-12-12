package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"custom-harness/internal/harness"
	"custom-harness/internal/httpapi"
	"custom-harness/internal/telemetry"
)

func serve(ctx context.Context, addr, token string, config runConfig, emit func(harness.Event), log io.Writer, observer *telemetry.Provider) error {
	handler, err := httpapi.NewObservedHandler(ctx, token, 120*time.Second, func(ctx context.Context, prompt string) (httpapi.Result, error) {
		requestConfig := config
		if config.toolsPath != "" {
			_, phase := telemetry.Begin(ctx, "harness.settings", "settings", "prepare", nil)
			tools, err := loadTools(config.toolsPath)
			err = telemetry.At(err, "prepare", "tool_setup_error")
			phase.End(err, nil)
			if err != nil {
				fmt.Fprintln(log, "harness run:", err)
				return httpapi.Result{}, err
			}
			requestConfig.tools = tools
		}
		result, err := requestConfig.run(ctx, prompt, emit)
		if err != nil {
			fmt.Fprintln(log, "harness run:", err)
			return httpapi.Result{}, err
		}
		return agentResponse(result, requestConfig)
	}, observer)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	fmt.Fprintf(log, "Custom harness listening on %s\n", listener.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(stop); err != nil {
			server.Close()
			return err
		}
		return nil
	}
}

func agentResponse(run harness.Result, config runConfig) (httpapi.Result, error) {
	response := httpapi.Result{Response: run.Response.Text()}
	if response.Response == "" {
		return response, telemetry.At(errors.New("model response has no text"), "model", "model_error")
	}
	if run.HasUsage {
		response.Usage = &httpapi.Usage{
			InputTokens:           run.Usage.InputTokens,
			CachedInputTokens:     run.Usage.InputTokensDetails.CachedTokens,
			CacheWriteInputTokens: run.Usage.InputTokensDetails.CacheWriteTokens,
			OutputTokens:          run.Usage.OutputTokens,
			ReasoningOutputTokens: run.Usage.OutputTokensDetails.ReasoningTokens,
		}
	}
	var webSearch bool
	mcpTools := make(map[string]bool)
	for _, tool := range config.tools.Tools {
		if !config.toolEnabled(tool) {
			continue
		}
		switch tool.Kind {
		case "hosted":
			webSearch = true
		case "mcp":
			mcpTools[tool.Name] = true
		}
	}
	if webSearch {
		searches := make([]httpapi.WebSearch, 0, len(run.WebSearches))
		for _, query := range run.WebSearches {
			searches = append(searches, httpapi.WebSearch{Query: query})
		}
		response.WebSearches = &searches
	}
	if len(mcpTools) != 0 || config.manageTools {
		calls := make([]httpapi.ToolCall, 0, len(run.ToolCalls))
		for _, call := range run.ToolCalls {
			if mcpTools[call.Name] || (config.manageTools && (call.MCP || isMCPManagementTool(call.Name))) {
				calls = append(calls, httpapi.ToolCall{Server: call.Server, Tool: call.Name, Status: call.Status})
			}
		}
		response.ToolCalls = &calls
	}
	return response, nil
}
