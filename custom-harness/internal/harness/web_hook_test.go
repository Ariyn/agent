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
			hook := StepHook{Post: func(_ context.Context, s Step) {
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
