package harness

import (
	"context"
	"errors"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

type interruptStore struct {
	CheckpointStore
	fail int
	last Checkpoint
}

func (s *interruptStore) Save(_ context.Context, c Checkpoint) error {
	if c.Revision() == s.fail {
		return ErrCheckpointConflict
	}
	s.last = c
	return nil
}

func TestInterruptedSearchReservation(t *testing.T) {
	ctx, _ := budget.Start(t.Context(), testBudget(60))
	req := responses.Request{Tools: []any{responses.WebSearchTool{Type: "web_search"}}, MaxToolCalls: 2}
	store := &interruptStore{fail: 1}
	attempts := 0
	respond := func(context.Context, responses.Request, func(responses.StreamEvent)) (responses.Response, error) {
		attempts++
		if attempts == 1 {
			return responses.Response{}, errors.New("connection closed")
		}
		return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`), nil
	}
	emit := func(Event) {}
	job, err := NewJob(store, req, respond, nil, emit)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := job.Run(ctx, 0); !errors.Is(err, ErrCheckpointConflict) || attempts != 0 {
		t.Fatal(err, attempts)
	}
	store.fail = 0
	ctx, _ = budget.Start(t.Context(), testBudget(60))
	job, err = NewJob(store, req, respond, nil, emit)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := job.Run(ctx, 0); err == nil {
		t.Fatal("expected interruption")
	}
	c := store.last
	if c.InFlight() == nil || c.Revision() != 1 || c.Budget().WebCallsUnconfirmed != 2 || c.Budget().Remaining != 42 {
		t.Fatal(c.Budget())
	}
	job, err = RestoreJob(ctx, store, c, func(context.Context) (Runtime, error) { return Runtime{Respond: respond, Emit: emit}, nil })
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := job.Run(ctx, 0); !errors.Is(err, ErrRecoveryBlocked) || attempts != 1 {
		t.Fatal(err, attempts)
	}
	if err := job.Resolve(c.Revision(), Recovery{Action: Retry}); err != nil {
		t.Fatal(err)
	}
	result, done, err := job.Run(ctx, 0)
	if err != nil || !done || result.FinalRound != 2 || attempts != 2 || job.Budget().Remaining != 30 || job.Budget().WebCallsUnconfirmed != 2 {
		t.Fatal(err, job.Budget())
	}
}
