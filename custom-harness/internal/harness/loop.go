package harness

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"custom-harness/internal/responses"
)

const maxModelRequests = 24

type Function struct {
	Definition responses.FunctionTool
	Server     string
	Call       func(context.Context, string) (string, error)
	MCP        bool
}

type Event struct {
	RunID      string   `json:"run_id"`
	Seq        int      `json:"seq"`
	Round      int      `json:"round,omitempty"`
	Type       string   `json:"type"`
	Status     string   `json:"status,omitempty"`
	ResponseID string   `json:"response_id,omitempty"`
	CallID     string   `json:"call_id,omitempty"`
	Tool       string   `json:"tool,omitempty"`
	Server     string   `json:"server,omitempty"`
	Action     string   `json:"action,omitempty"`
	Query      string   `json:"query,omitempty"`
	Delta      string   `json:"delta,omitempty"`
	ToolNames  []string `json:"tool_names,omitempty"`
}

type ToolCall struct {
	Server string
	Name   string
	Status string
	MCP    bool
}

type Result struct {
	Response    responses.Response
	Usage       responses.Usage
	HasUsage    bool
	WebSearches []string
	ToolCalls   []ToolCall
	FinalRound  int
}

type Respond func(context.Context, responses.Request, func(responses.StreamEvent)) (responses.Response, error)

func ConfigureFunctions(request *responses.Request, functions []Function) {
	for _, function := range functions {
		request.Tools = append(request.Tools, function.Definition)
	}
	if len(functions) != 0 {
		request.Include = append(request.Include, "reasoning.encrypted_content")
	}
}

func Run(ctx context.Context, request responses.Request, respond Respond, functions []Function, emit func(Event)) (Result, error) {
	return RunWithToolRefresh(ctx, request, respond, functions, emit, nil)
}

// RefreshTools runs after all calls from a model response have completed. It may
// update the request and return the matching functions for the next response.
// A nil list keeps the current registry. An error must leave the request intact.
type RefreshTools func(context.Context, *responses.Request) ([]Function, error)

func RunWithToolRefresh(ctx context.Context, request responses.Request, respond Respond, functions []Function, emit func(Event), refresh RefreshTools) (result Result, err error) {
	registry := make(map[string]Function, len(functions))
	register := func(functions []Function) {
		clear(registry)
		for _, function := range functions {
			registry[function.Definition.Name] = function
		}
	}
	register(functions)
	runID := rand.Text()
	seq := 0
	record := func(event Event) {
		seq++
		event.RunID, event.Seq = runID, seq
		emit(event)
	}
	record(Event{Type: "run.started"})
	defer func() {
		record(Event{Type: "run.finished", Status: eventStatus(err)})
	}()

	seenCalls := make(map[string]bool)
	for round := 1; ; round++ {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.FinalRound = round
		start := Event{Round: round, Type: "model.started"}
		if refresh != nil {
			for _, tool := range request.Tools {
				switch def := tool.(type) {
				case responses.FunctionTool:
					start.ToolNames = append(start.ToolNames, def.Name)
				case responses.WebSearchTool:
					start.ToolNames = append(start.ToolNames, def.Type)
				}
			}
		}
		record(start)
		foundSearchCalls := make(map[string]bool)
		recordSearch := func(item responses.OutputItem) {
			if item.Type != "web_search_call" || item.Action == nil {
				return
			}
			if item.ID != "" {
				if foundSearchCalls[item.ID] {
					return
				}
				foundSearchCalls[item.ID] = true
			}
			record(Event{Round: round, Type: "web_search.action", Status: item.Status, CallID: item.ID, Action: item.Action.Type})
			if item.Action.Type != "search" {
				return
			}
			queries := item.Action.Queries
			if len(queries) == 0 {
				queries = []string{item.Action.Query}
			}
			for _, query := range queries {
				if query != "" {
					result.WebSearches = append(result.WebSearches, query)
					record(Event{Round: round, Type: "web_search.completed", Status: "completed", Query: query})
				}
			}
		}
		response, err := respond(ctx, request, func(event responses.StreamEvent) {
			switch {
			case event.Type == "response.output_text.delta":
				record(Event{Round: round, Type: "model.text.delta", Delta: event.Delta})
			case event.Type == "response.output_item.done" && event.Item != nil:
				recordSearch(*event.Item)
			}
		})
		result.Response = response
		if err != nil {
			record(Event{Round: round, Type: "model.finished", Status: eventStatus(err)})
			return result, err
		}
		if response.Usage != nil {
			result.HasUsage = true
			result.Usage.InputTokens += response.Usage.InputTokens
			result.Usage.OutputTokens += response.Usage.OutputTokens
			result.Usage.InputTokensDetails.CachedTokens += response.Usage.InputTokensDetails.CachedTokens
			result.Usage.InputTokensDetails.CacheWriteTokens += response.Usage.InputTokensDetails.CacheWriteTokens
			result.Usage.OutputTokensDetails.ReasoningTokens += response.Usage.OutputTokensDetails.ReasoningTokens
		}
		for _, item := range response.Output {
			recordSearch(item)
		}
		record(Event{Round: round, Type: "model.finished", Status: response.Status, ResponseID: response.ID})
		if err := response.CompletionError(); err != nil {
			return result, err
		}

		var calls []responses.OutputItem
		for _, item := range response.Output {
			if item.Type != "function_call" {
				continue
			}
			if strings.TrimSpace(item.CallID) == "" || (item.Status != "" && item.Status != "completed") {
				return result, errors.New("model returned an incomplete function call")
			}
			if seenCalls[item.CallID] {
				return result, fmt.Errorf("model repeated function call ID %q", item.CallID)
			}
			seenCalls[item.CallID] = true
			calls = append(calls, item)
		}
		if len(calls) == 0 {
			return result, nil
		}
		if len(registry) == 0 {
			return result, errors.New("model requested a function call with local tools disabled")
		}
		if round == maxModelRequests {
			return result, fmt.Errorf("model request limit reached (%d)", maxModelRequests)
		}

		for _, item := range response.Output {
			request.Input = append(request.Input, item.Raw)
		}
		for _, call := range calls {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			function, found := registry[call.Name]
			event := Event{Round: round, Type: "tool.started", Tool: call.Name, CallID: call.CallID, Server: function.Server}
			record(event)
			output, toolErr := "", errors.New("unknown tool")
			if found {
				output, toolErr = function.Call(ctx, call.Arguments)
			}
			event.Type, event.Status = "tool.finished", "completed"
			if toolErr != nil {
				event.Status = "failed"
				message, err := json.Marshal(map[string]string{"error": toolErr.Error()})
				if err != nil {
					return result, err
				}
				output = string(message)
			}
			if err := ctx.Err(); err != nil {
				event.Status = eventStatus(err)
				record(event)
				return result, err
			}
			record(event)
			result.ToolCalls = append(result.ToolCalls, ToolCall{Server: function.Server, Name: call.Name, Status: event.Status, MCP: function.MCP})
			request.Input = append(request.Input, responses.FunctionCallOutput{
				Type:   "function_call_output",
				CallID: call.CallID,
				Output: output,
			})
		}
		if refresh != nil {
			next, err := refresh(ctx, &request)
			if err != nil {
				if ctx.Err() != nil {
					return result, ctx.Err()
				}
				record(Event{Round: round, Type: "tools.refresh_failed", Status: "failed"})
				notice := " The saved MCP settings could not be activated in this run. Use the currently listed tools."
				if !strings.Contains(request.Instructions, notice) {
					request.Instructions += notice
				}
			} else if next != nil {
				register(next)
				record(Event{Round: round, Type: "tools.refreshed", Status: "completed"})
			}
		}
	}
}

func eventStatus(err error) string {
	switch {
	case err == nil:
		return "completed"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}
