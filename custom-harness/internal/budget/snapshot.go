package budget

import (
	"context"
	"maps"
)

// Snapshot owns a copy of the job's pricing and counters, including held credits.
type Snapshot struct{ ledger *Ledger }

func (l *Ledger) Snapshot() Snapshot {
	if l == nil {
		return Snapshot{}
	}
	copy := *l
	config := *l.config
	config.Weights = maps.Clone(config.Weights)
	copy.config = &config
	copy.actions = maps.Clone(l.actions)
	return Snapshot{&copy}
}

// Restore replaces any unrelated budget on the continuation context.
func (s Snapshot) Restore(ctx context.Context) context.Context {
	return context.WithValue(ctx, ledgerKey{}, s.ledger.Snapshot().ledger)
}

func (s Snapshot) Summary() Summary {
	if s.ledger == nil {
		return Summary{}
	}
	summary := s.ledger.Summary()
	summary.Actions = maps.Clone(summary.Actions)
	return summary
}

// Interrupted conservatively holds outstanding reservations in the recovery
// copy only. The live request still settles its actual searches on completion.
func (s Snapshot) Interrupted() Snapshot {
	if s.ledger == nil || s.ledger.webReserve == 0 {
		return s
	}
	out := s.ledger.Snapshot()
	l := out.ledger
	l.unconfirmed += l.webReserve / l.Weight(WebSearch)
	l.webReserve = 0
	return out
}
