package harness

import (
	"bytes"
	"context"
	"encoding/json"

	"custom-harness/internal/responses"
)

type StepKind string

const (
	StepModelRequest StepKind = "model_request"
	StepToolCall     StepKind = "tool_call"
)

// Step is a snapshot of one model request or logical tool call (including retries).
// Input and Output may contain sensitive, unredacted data.
type Step struct {
	RunID         string          `json:"run_id"`
	Seq           int             `json:"seq"`
	Round         int             `json:"round"`
	Kind          StepKind        `json:"kind"`
	Server        string          `json:"server,omitempty"`
	Input         json.RawMessage `json:"input,omitempty"`
	Output        json.RawMessage `json:"output,omitempty"`
	Error         string          `json:"error,omitempty"`
	SnapshotError string          `json:"snapshot_error,omitempty"`
}

// StepHook observes execution synchronously in registration order.
// Post also runs on errors, including cancellation.
type StepHook struct {
	Pre  func(context.Context, Step)
	Post func(context.Context, Step)
}

type stepHooks struct {
	runID string
	seq   int
	hooks []StepHook
}

func (h *stepHooks) begin(ctx context.Context, round int, kind StepKind, server string, input any) Step {
	if len(h.hooks) == 0 {
		return Step{}
	}
	h.seq++
	s := Step{RunID: h.runID, Seq: h.seq, Round: round, Kind: kind, Server: server}
	s.Input = s.snapshot(input)
	for _, hook := range h.hooks {
		if hook.Pre != nil {
			hook.Pre(ctx, s.clone())
		}
	}
	return s
}

func (h *stepHooks) end(ctx context.Context, s Step, output any, err error) {
	if len(h.hooks) == 0 {
		return
	}
	s.Output = s.snapshot(output)
	if err != nil {
		s.Error = err.Error()
	}
	for _, hook := range h.hooks {
		if hook.Post != nil {
			hook.Post(ctx, s.clone())
		}
	}
}

func (s Step) clone() Step {
	s.Input = bytes.Clone(s.Input)
	s.Output = bytes.Clone(s.Output)
	return s
}

func (s *Step) snapshot(value any) json.RawMessage {
	// Keep provider fields that are absent from the typed projections.
	switch v := value.(type) {
	case responses.Response:
		if len(v.Raw) > 0 {
			return v.Raw
		}
	case responses.OutputItem:
		if len(v.Raw) > 0 {
			return v.Raw
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		s.SnapshotError = err.Error()
	}
	return data
}
