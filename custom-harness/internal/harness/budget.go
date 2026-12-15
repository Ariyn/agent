package harness

import (
	"context"
	"errors"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

func toolKind(function Function) string {
	switch {
	case function.MCP:
		return "mcp"
	case function.Server == "internal":
		return "internal"
	default:
		return "local"
	}
}

func toolAction(kind string) string {
	switch kind {
	case "mcp":
		return budget.MCPTool
	case "internal":
		return budget.InternalTool
	default:
		return budget.LocalTool
	}
}

func planBudgetRequest(ctx context.Context, request responses.Request, registry map[string]Function, round int, finalize string) (responses.Request, int, string) {
	ledger := budget.From(ctx)
	if ledger == nil {
		return request, 0, ""
	}
	available := ledger.Available() - ledger.Weight(budget.ModelRequest)
	switch {
	case errors.Is(context.Cause(ctx), budget.ErrTime):
		return finalRequest(request), 0, "time"
	case round == maxModelRequests:
		return finalRequest(request), 0, "model_rounds"
	case finalize != "":
		return finalRequest(request), 0, finalize
	case ledger.WebOverrun():
		return finalRequest(request), 0, "hosted_overrun"
	case available < 0:
		return finalRequest(request), 0, "credits"
	}

	planned := request
	planned.Tools = nil
	planned.MaxToolCalls = 0
	webCalls := 0
	for _, tool := range request.Tools {
		switch typed := tool.(type) {
		case responses.WebSearchTool:
			webCalls = available / ledger.Weight(budget.WebSearch)
			if request.MaxToolCalls > 0 {
				webCalls = min(webCalls, request.MaxToolCalls)
			}
			if webCalls == 0 {
				continue
			}
			planned.MaxToolCalls = webCalls
		case responses.FunctionTool:
			if available < ledger.Weight(toolAction(toolKind(registry[typed.Name]))) {
				continue
			}
		default:
			continue
		}
		planned.Tools = append(planned.Tools, tool)
	}
	if len(request.Tools) > 0 && len(planned.Tools) == 0 {
		return finalRequest(request), 0, "credits"
	}
	return planned, webCalls, ""
}

func settledSearch(item responses.OutputItem) bool {
	return item.Type == "web_search_call" && item.Status != "in_progress" && item.Status != "searching"
}

func finalRequest(request responses.Request) responses.Request {
	request.Tools = nil
	request.MaxToolCalls = 0
	request.Instructions += " The exploration budget has ended. Give the final answer now using the evidence already available. " +
		"State which requested facts or checks remain unverified. Do not invent evidence."
	return request
}

// PreviewBudgetRequest builds the same first request as the live dispatcher.
func PreviewBudgetRequest(ctx context.Context, request responses.Request, functions []Function) responses.Request {
	registry := make(map[string]Function, len(functions))
	for _, function := range functions {
		registry[function.Definition.Name] = function
	}
	planned, _, _ := planBudgetRequest(ctx, request, registry, 1, "")
	return planned
}

// budgetHook is mandatory and can reject an attempt before execution.
// Fixed costs are paid once per attempt. Only web searches need settlement.
type budgetHook struct{}

func (budgetHook) Pre(ctx context.Context, s Step) error {
	switch s.Kind {
	case StepToolCall:
		// Unknown tools produce an error result without an execution attempt.
		if s.ToolKind == "" {
			return nil
		}
		return budget.Spend(ctx, toolAction(s.ToolKind))
	case StepModelRequest:
		ledger := budget.From(ctx)
		if s.FinalReason != "" && ledger != nil {
			ledger.StartFinal(ctx, s.FinalReason)
		} else if err := budget.Spend(ctx, budget.ModelRequest); err != nil {
			return err
		}
		if ledger != nil {
			ledger.ReserveWeb(ctx, s.WebSearchLimit)
		}
	}
	return nil
}

func (budgetHook) Post(ctx context.Context, s Step) {
	if s.Kind == StepModelRequest {
		if ledger := budget.From(ctx); ledger != nil {
			ledger.SettleWeb(ctx, s.WebSearchCalls, s.ResponseReceived)
		}
	}
}
