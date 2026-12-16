package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

func TestWeightedBudgetCarriesAcrossRoundsAndReservesFinalAnswer(t *testing.T) {
	ctx, ledger := budget.Start(context.Background(), testBudget(48))
	calls := 0
	function := Function{
		Definition: responses.FunctionTool{Type: "function", Name: "read_file"},
		Call: func(context.Context, string) (string, error) {
			calls++
			return "evidence", nil
		},
	}
	request := responses.Request{Tools: []any{responses.WebSearchTool{Type: "web_search"}}, MaxToolCalls: 4}
	ConfigureFunctions(&request, []Function{function})
	round := 0
	respond := func(_ context.Context, request responses.Request, emit func(responses.StreamEvent)) (responses.Response, error) {
		round++
		switch round {
		case 1, 2:
			wantLimit := []int{4, 2}[round-1]
			if request.MaxToolCalls != wantLimit || len(request.Tools) != 2 {
				t.Fatalf("round %d request = %+v", round, request)
			}
			items := []string{`{"type":"web_search_call","id":"ws_first","action":{"type":"search","queries":["one","two"]}}`}
			if round == 2 {
				items = append(items, `{"type":"web_search_call","id":"ws_second","status":"failed"}`,
					`{"type":"web_search_call","id":"ws_pending","status":"searching","action":{"type":"search","queries":["not executed"]}}`)
			}
			items = append(items, fmt.Sprintf(`{"type":"function_call","name":"read_file","call_id":"read_%d","arguments":"{}"}`, round))
			if round == 2 {
				items = append(items, `{"type":"function_call","name":"read_file","call_id":"read_blocked","arguments":"{}"}`)
			}
			response := budgetResponse(t, items...)
			emit(responses.StreamEvent{Type: "response.output_item.done", Item: &response.Output[0]})
			return response, nil
		case 3:
			if len(request.Tools) != 0 || request.MaxToolCalls != 0 || !strings.Contains(request.Instructions, "final answer") {
				t.Fatalf("final request = %+v", request)
			}
			output := request.Input[len(request.Input)-1].(responses.FunctionCallOutput)
			if output.CallID != "read_blocked" || !strings.Contains(output.Output, "credit budget exhausted") {
				t.Fatalf("blocked call output = %+v", output)
			}
			return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"final answer"}]}`), nil
		default:
			t.Fatalf("unexpected round %d", round)
			return responses.Response{}, nil
		}
	}
	// Without the one-point prepare charge, both local calls would fit.
	if err := budget.Spend(ctx, budget.Prepare); err != nil {
		t.Fatal(err)
	}
	result, err := Run(ctx, request, respond, []Function{function}, func(Event) {})
	if err != nil || result.Response.Text() != "final answer" || calls != 2 {
		t.Fatalf("answer %q, tool calls %d, error %v", result.Response.Text(), calls, err)
	}
	summary := ledger.Summary()
	if summary.FinalAnswerReason != "credits" || summary.Spent != 48 || summary.Remaining != 0 ||
		summary.Actions[budget.WebSearch] != (budget.Usage{Count: 3, Credits: 9}) || summary.WebCallsOverLimit != 0 {
		t.Fatalf("budget = %+v", summary)
	}
	if len(result.WebSearches) != 4 {
		t.Fatalf("completed queries = %v", result.WebSearches)
	}
}

func TestBudgetStopsExplorationEarlyAndRetainsFinalDeadline(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 1100*time.Millisecond)
	defer cancel()
	ctx, ledger := budget.Start(parent, testBudget(30))
	request := responses.Request{Tools: []any{responses.WebSearchTool{Type: "web_search"}}}
	round := 0
	respond := func(ctx context.Context, request responses.Request, emit func(responses.StreamEvent)) (responses.Response, error) {
		round++
		if round == 1 {
			if request.MaxToolCalls != 2 {
				t.Fatalf("expected two reserved searches, got %d", request.MaxToolCalls)
			}
			emit(responses.StreamEvent{Type: "response.output_text.delta", Delta: "partial draft"})
			<-ctx.Done()
			return responses.Response{}, ctx.Err()
		}
		deadline, _ := ctx.Deadline()
		parentDeadline, _ := parent.Deadline()
		if round != 2 || !deadline.Equal(parentDeadline) || ctx.Err() != nil || len(request.Tools) != 0 {
			t.Fatalf("unexpected final round %d, deadline %v, request %+v", round, deadline, request)
		}
		payload, err := json.Marshal(request.Input)
		if err != nil || !strings.Contains(string(payload), "partial draft") {
			t.Fatalf("missing interrupted draft: %s (%v)", payload, err)
		}
		return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"follow-up"}]}`), nil
	}
	result, err := Run(ctx, request, respond, nil, func(Event) {})
	if err != nil || result.Response.Text() != "follow-up" {
		t.Fatalf("answer %q, error %v", result.Response.Text(), err)
	}
	summary := ledger.Summary()
	if summary.FinalAnswerReason != "time" || summary.WebCallsUnconfirmed != 2 || summary.Remaining != 0 ||
		summary.Spent != 24 || summary.UnconfirmedCredits != 6 || summary.Actions[budget.WebSearch].Count != 0 {
		t.Fatalf("budget = %+v", summary)
	}
}

func testBudget(credits int) *budget.Config {
	return &budget.Config{Credits: credits, FinalAnswerSeconds: 1, Weights: map[string]int{
		budget.Prepare: 1, budget.ModelRequest: 12, budget.LocalTool: 1, budget.InternalTool: 4,
		budget.MCPConnect: 4, budget.MCPListTools: 4, budget.MCPTool: 4, budget.WebSearch: 3,
	}}
}

func budgetResponse(t *testing.T, items ...string) responses.Response {
	t.Helper()
	var response responses.Response
	if err := json.Unmarshal([]byte(`{"status":"completed","output":[`+strings.Join(items, ",")+`]}`), &response); err != nil {
		t.Fatal(err)
	}
	return response
}
