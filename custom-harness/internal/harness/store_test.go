package harness

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

func TestCheckpointRoundTrip(t *testing.T) {
	ctx, l := budget.Start(t.Context(), testBudget(60))
	l.ReserveWeb(ctx, 3)
	l.SettleWeb(ctx, 1, false)
	deadline := time.Now().Add(time.Minute)
	req := responses.NewTextRequest("model", "instructions", "prompt")
	req.Tools = []any{responses.WebSearchTool{Type: "web_search"}, responses.FunctionTool{Type: "function", Name: "read"}}
	req.Input = append(req.Input, json.RawMessage(`{"type":"reasoning","encrypted_content":"opaque"}`))
	item := budgetResponse(t, `{"type":"function_call","name":"read","call_id":"a","arguments":"{}"}`).Output[0]
	c := Checkpoint{deadline: deadline, budget: l.Snapshot(), state: executionState{
		runID: "job", eventSeq: 7, stepSeq: 2, request: req, pending: []responses.OutputItem{item}, seenCalls: map[string]bool{"a": true, "old": true},
		result: Result{FinalRound: 1, HasUsage: true, Usage: responses.Usage{InputTokens: 5}},
	}}
	data, err := c.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := DecodeCheckpoint(data)
	if err != nil {
		t.Fatal(err)
	}
	s := loaded.state
	if !loaded.deadline.Equal(deadline) || s.eventSeq != 7 || s.result.Usage.InputTokens != 5 || !s.seenCalls["old"] || len(s.pending) != 1 || s.pending[0].CallID != "a" || s.request.Model != "model" || len(s.request.Input) != 2 || len(s.request.Tools) != 2 {
		t.Fatalf("bad state %+v", s)
	}
	if _, ok := s.request.Tools[0].(responses.WebSearchTool); !ok {
		t.Fatal("missing web search tool")
	}
	if _, ok := s.request.Tools[1].(responses.FunctionTool); !ok {
		t.Fatal("missing function tool")
	}
	if got := budget.From(loaded.budget.Restore(context.Background())); got.Available() != l.Available() || got.Summary().WebCallsUnconfirmed != 2 {
		t.Fatal(got.Summary())
	}
}
