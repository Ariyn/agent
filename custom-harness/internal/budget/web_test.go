package budget

import (
	"errors"
	"testing"
)

func TestInterruptedWebHoldsOnlyUnobservedCredits(t *testing.T) {
	ctx, l := Start(t.Context(), &Config{Credits: 21, Weights: map[string]int{ModelRequest: 12, WebSearch: 3}})
	l.ReserveWeb(ctx, 3)
	l.SettleWeb(ctx, 1, false)
	s := l.Summary()
	if s.Spent != 3 || s.Actions[WebSearch] != (Usage{Count: 1, Credits: 3}) || s.UnconfirmedCredits != 6 || s.WebCallsUnconfirmed != 2 || s.Remaining != 12 {
		t.Fatalf("unexpected settlement: %+v", s)
	}
	if err := Spend(ctx, WebSearch); !errors.Is(err, ErrCredits) {
		t.Fatalf("held credits available: %v", err)
	}
	l.StartFinal(ctx, "credits")
	if s := l.Summary(); s.Spent != 15 || s.UnconfirmedCredits != 6 || s.Remaining != 0 {
		t.Fatalf("final settlement: %+v", s)
	}
}

func TestLaterSearchDoesNotReleaseInterruptedBudget(t *testing.T) {
	ctx, l := Start(t.Context(), &Config{Credits: 30, Weights: map[string]int{ModelRequest: 12, WebSearch: 3}})
	l.ReserveWeb(ctx, 3)
	l.SettleWeb(ctx, 1, false)
	l.ReserveWeb(ctx, 3)
	l.SettleWeb(ctx, 1, true)
	// Only the second request releases its two unused search slots.
	s := l.Summary()
	if s.Spent != 6 || s.UnconfirmedCredits != 6 || s.ConsumedCredits != 12 || s.Remaining != 18 || l.Available() != 6 {
		t.Fatalf("after both requests: %+v, available %d", s, l.Available())
	}
	l.StartFinal(ctx, "time")
	if s := l.Summary(); s.ConsumedCredits != 24 || s.Remaining != 6 || s.Spent != 18 || s.UnconfirmedCredits != 6 {
		t.Fatalf("after final answer: %+v", s)
	}
}
