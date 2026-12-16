package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

type recordingStore struct {
	CheckpointStore
	saved  []Checkpoint
	failAt int
}

func (s *recordingStore) Save(_ context.Context, c Checkpoint) error {
	if c.InFlight() != nil {
		return nil
	}
	if c.StepSeq() == s.failAt {
		return ErrCheckpointConflict
	}
	s.saved = append(s.saved, c)
	return nil
}

func TestAutomaticStepCheckpoints(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		failAt, models, tools int
	}{
		{"complete", 0, 2, 2}, {"model save failed", 1, 1, 0}, {"tool save failed", 2, 1, 1}, {"final save failed", 4, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := budget.Start(t.Context(), testBudget(60))
			store := &recordingStore{failAt: tc.failAt}
			models, tools := 0, 0
			respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
				models++
				if models == 1 {
					return budgetResponse(t, `{"type":"function_call","name":"read","call_id":"a","arguments":"{}"}`, `{"type":"function_call","name":"read","call_id":"b","arguments":"{}"}`), nil
				}
				if len(store.saved) != 3 {
					t.Fatal("model ran before tool results were saved")
				}
				return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`), nil
			}
			tool := Function{Definition: responses.FunctionTool{Type: "function", Name: "read"}, Call: func(context.Context, string) (string, error) {
				tools++
				if len(store.saved) != tools {
					t.Fatal("tool ran before checkpoint")
				}
				return "evidence", nil
			}}
			var req responses.Request
			ConfigureFunctions(&req, []Function{tool})
			var lifecycle []string
			job, err := NewJob(store, req, respond, []Function{tool}, func(e Event) {
				if strings.HasPrefix(e.Type, "run.") {
					lifecycle = append(lifecycle, e.Type)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			_, done, err := job.Run(ctx, 0)
			if models != tc.models || tools != tc.tools || !slices.Equal(lifecycle, []string{"run.started", "run.finished"}) {
				t.Fatal(models, tools, lifecycle)
			}
			if tc.failAt != 0 {
				if done || !errors.Is(err, ErrCheckpointConflict) || len(store.saved) != tc.failAt-1 {
					t.Fatal(done, err, len(store.saved))
				}
				return
			}
			if !done || err != nil || len(store.saved) != 4 {
				t.Fatal(done, err, len(store.saved))
			}
			for i, c := range store.saved {
				if c.StepSeq() != i+1 || c.Done() != (i == 3) || len(c.state.pending) != []int{2, 1, 0, 0}[i] || c.Budget().Spent != []int{12, 13, 14, 26}[i] {
					t.Fatal(i, c)
				}
			}
			mid := store.saved[1].state
			if mid.pending[0].CallID != "b" || len(mid.request.Input) != 3 || !strings.Contains(string(mid.request.Input[2].(json.RawMessage)), "evidence") {
				t.Fatal(mid)
			}
		})
	}
}
