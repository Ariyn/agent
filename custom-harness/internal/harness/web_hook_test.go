package harness

import (
	"context"
	"io"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

func TestWebSettlementBeforeCustomPost(t *testing.T) {
	for _, tc := range []struct {
		status         string
		observed, held int
	}{{"completed", 2, 0}, {"failed", 2, 0}, {"incomplete", 2, 0}, {"interrupted", 1, 2}} {
		t.Run(tc.status, func(t *testing.T) {
			ctx, ledger := budget.Start(t.Context(), testBudget(33))
			req := responses.Request{Tools: []any{responses.WebSearchTool{Type: "web_search"}}}
			received := tc.status != "interrupted"
			respond := func(_ context.Context, _ responses.Request, emit func(responses.StreamEvent)) (responses.Response, error) {
				resp := budgetResponse(t, `{"type":"web_search_call","id":"first"}`, `{"type":"web_search_call","id":"second"}`, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`)
				emit(responses.StreamEvent{Type: "response.output_item.done", Item: &resp.Output[0]})
				if !received {
					return responses.Response{}, io.ErrUnexpectedEOF
				}
				resp.Status = tc.status
				return resp, nil
			}
			posts := 0
			hook := StepHook{Pre: func(_ context.Context, s Step) {
				if s.WebSearchLimit != 3 || ledger.Available() != 0 || ledger.Summary().Spent != 12 {
					t.Fatalf("before request: step=%+v budget=%+v available=%d", s, ledger.Summary(), ledger.Available())
				}
			}, Post: func(_ context.Context, s Step) {
				posts++
				sum := ledger.Summary()
				if s.ResponseReceived != received || s.WebSearchCalls != tc.observed || sum.Actions[budget.WebSearch].Count != tc.observed || sum.WebCallsUnconfirmed != tc.held || sum.WebCallsOverLimit != 0 {
					t.Fatalf("step %+v, budget %+v", s, sum)
				}
			}}
			_, err := Run(ctx, req, respond, nil, func(Event) {}, hook)
			if posts != 1 || (err == nil) != (tc.status == "completed") {
				t.Fatalf("posts=%d err=%v", posts, err)
			}
		})
	}
}

func TestBudgetPreChargesBeforeObserversAndPreservesFinalAnswer(t *testing.T) {
	ctx, ledger := budget.Start(t.Context(), testBudget(25))
	calls := 0
	tool := Function{Definition: responses.FunctionTool{Type: "function", Name: "read"}, Call: func(context.Context, string) (string, error) {
		calls++
		return "ok", nil
	}}
	var req responses.Request
	ConfigureFunctions(&req, []Function{tool})
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		if len(r.Input) == 0 {
			return budgetResponse(t, `{"type":"function_call","name":"read","call_id":"a","arguments":"{}"}`, `{"type":"function_call","name":"read","call_id":"b","arguments":"{}"}`), nil
		}
		return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`), nil
	}
	want := []int{12, 13, 13, 25}
	hook := StepHook{Pre: func(_ context.Context, s Step) {
		if len(want) == 0 || ledger.Summary().Spent != want[0] {
			t.Fatalf("step %+v, budget %+v", s, ledger.Summary())
		}
		want = want[1:]
		if s.Kind == StepToolCall && s.ToolKind != "local" || s.Round == 2 && s.FinalReason != "credits" {
			t.Fatalf("unexpected step %+v", s)
		}
	}}
	result, err := Run(ctx, req, respond, []Function{tool}, func(Event) {}, hook)
	if err != nil || len(want) != 0 || calls != 1 || ledger.Summary().Remaining != 0 || len(result.ToolCalls) != 2 || result.ToolCalls[1].Status != "failed" {
		t.Fatalf("err=%v calls=%d tools=%+v budget=%+v", err, calls, result.ToolCalls, ledger.Summary())
	}
}
