package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

type RecoveryAction string

const (
	Reuse RecoveryAction = "reuse"
	Retry RecoveryAction = "retry"
	Block RecoveryAction = "block"
)

type Recovery struct {
	Action RecoveryAction
	Output string
}

var ErrRecoveryBlocked = errors.New("execution outcome unknown")

func (c Checkpoint) Revision() int { return max(c.state.revision, c.StepSeq()) }
func (c Checkpoint) InFlight() *Step {
	if c.state.inFlight == nil {
		return nil
	}
	s := c.state.inFlight.clone()
	return &s
}

func sameCall(input json.RawMessage, call responses.OutputItem) bool {
	var stored responses.OutputItem
	return json.Unmarshal(input, &stored) == nil && stored.CallID == call.CallID && stored.Name == call.Name && stored.Arguments == call.Arguments
}

// Resolve applies a caller's decision to one specific interrupted attempt.
// It does not execute the step or change the durable record until Run.
func (j *MemoryJob) Resolve(revision int, d Recovery) error {
	if !j.running.CompareAndSwap(false, true) {
		return errors.New("job already running")
	}
	defer j.running.Store(false)
	step := j.saved.state.inFlight
	if step == nil || revision != j.saved.Revision() {
		return ErrCheckpointConflict
	}
	if d.Action != Retry && !(d.Action == Reuse && step.Kind == StepToolCall) {
		return errors.New("expected retry or reuse of a tool result")
	}
	j.decision = &d
	return nil
}

func (j *MemoryJob) recoverStep(ctx context.Context) (Recovery, error) {
	s := j.saved.InFlight()
	var d Recovery
	if j.decision != nil {
		d = *j.decision
	} else if s.Kind == StepToolCall {
		for _, f := range j.functions {
			if f.Definition.Name == s.Tool && f.Recover != nil {
				var err error
				d, err = f.Recover(ctx, *s)
				if err != nil {
					return Recovery{}, fmt.Errorf("%w: %w", ErrRecoveryBlocked, err)
				}
				break
			}
		}
	}
	switch d.Action {
	case Retry:
		if s.Kind == StepModelRequest {
			if s.Round >= maxModelRequests || s.FinalReason != "" {
				return Recovery{}, fmt.Errorf("%w: final model allowance consumed", ErrRecoveryBlocked)
			}
		} else if err := budget.Check(ctx, toolAction(s.ToolKind)); err != nil {
			return Recovery{}, fmt.Errorf("%w: %w", ErrRecoveryBlocked, err)
		}
	case Reuse:
		if s.Kind != StepToolCall {
			return Recovery{}, ErrRecoveryBlocked
		}
	default:
		return Recovery{}, fmt.Errorf("%w: %s step %d revision %d", ErrRecoveryBlocked, s.Kind, s.Seq, j.saved.Revision())
	}
	return d, nil
}
