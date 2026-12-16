package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

var (
	ErrCheckpointNotFound = errors.New("checkpoint not found")
	ErrCheckpointConflict = errors.New("stale or conflicting checkpoint")
)

// CheckpointStore keeps one latest snapshot per job. Equal writes are idempotent.
type CheckpointStore interface {
	Save(context.Context, Checkpoint) error
	Load(context.Context, string) (Checkpoint, error)
}

func (c Checkpoint) Workspace() string      { return c.state.workspace }
func (c Checkpoint) Model() string          { return c.state.request.Model }
func (c Checkpoint) Streaming() bool        { return c.state.request.Stream }
func (c Checkpoint) JobID() string          { return c.state.runID }
func (c Checkpoint) StepSeq() int           { return c.state.stepSeq }
func (c Checkpoint) Done() bool             { return c.state.done }
func (c Checkpoint) Budget() budget.Summary { return c.budget.Summary() }

// Checkpoint captures only an explicitly paused or completed job.
func (j *MemoryJob) Checkpoint() (Checkpoint, error) {
	if !j.running.CompareAndSwap(false, true) {
		return Checkpoint{}, errors.New("job already running")
	}
	defer j.running.Store(false)
	if j.failed != nil {
		return Checkpoint{}, fmt.Errorf("failed job: %w", j.failed)
	}
	return j.saved.detached()
}

// A store may retain the checkpoint after the next step mutates the job.
func (c Checkpoint) detached() (Checkpoint, error) {
	data, err := c.MarshalBinary()
	if err != nil {
		return Checkpoint{}, err
	}
	return DecodeCheckpoint(data)
}

type checkpointData struct {
	Revision          int
	InFlight          *Step  `json:",omitempty"`
	Workspace         string `json:",omitempty"`
	Version           int
	JobID             string
	Bindings          string `json:",omitempty"`
	StepSeq, EventSeq int
	Deadline          time.Time
	Request           json.RawMessage
	Pending           []json.RawMessage
	Seen              map[string]bool
	Finalize          string
	Result            Result
	RequestID         string
	RawResponse       json.RawMessage
	Budget            budget.Snapshot
	Done              bool
}

func (c Checkpoint) MarshalBinary() ([]byte, error) {
	s := c.state
	if s.runID == "" || s.stepSeq < 1 {
		return nil, errors.New("no completed step to save")
	}
	req, err := json.Marshal(s.request)
	if err != nil {
		return nil, err
	}
	v := checkpointData{
		Workspace: s.workspace, Version: 2, Revision: c.Revision(), InFlight: s.inFlight, JobID: s.runID, Bindings: s.bindings, StepSeq: s.stepSeq, EventSeq: s.eventSeq,
		Deadline: c.deadline, Request: req, Seen: s.seenCalls, Finalize: s.finalize,
		Result: s.result, RequestID: s.result.Response.RequestID,
		RawResponse: s.result.Response.Raw, Budget: c.budget, Done: s.done,
	}
	if len(v.RawResponse) > 0 {
		// The provider's original response already contains all output items.
		v.Result.Response.Output = nil
	}
	for _, item := range s.pending {
		raw := item.Raw
		if len(raw) == 0 {
			raw, err = json.Marshal(item)
			if err != nil {
				return nil, err
			}
		}
		v.Pending = append(v.Pending, raw)
	}
	return json.Marshal(v)
}

func DecodeCheckpoint(data []byte) (Checkpoint, error) {
	var v checkpointData
	if err := json.Unmarshal(data, &v); err != nil {
		return Checkpoint{}, fmt.Errorf("decode checkpoint: %w", err)
	}
	if v.Version == 1 && v.InFlight == nil {
		v.Revision = v.StepSeq
	} else if v.Version != 2 || v.Revision < v.StepSeq {
		return Checkpoint{}, fmt.Errorf("unsupported checkpoint version %d", v.Version)
	}
	if v.JobID == "" || v.StepSeq < 1 || v.EventSeq < 1 || v.Seen == nil || v.Result.FinalRound < 1 || v.Result.FinalRound > v.StepSeq || (v.Done && len(v.Pending) > 0) {
		return Checkpoint{}, errors.New("invalid checkpoint state")
	}
	req, err := decodeRequest(v.Request)
	if err != nil {
		return Checkpoint{}, err
	}
	s := executionState{
		revision: v.Revision, inFlight: v.InFlight, workspace: v.Workspace, runID: v.JobID, bindings: v.Bindings, stepSeq: v.StepSeq, eventSeq: v.EventSeq, request: req,
		seenCalls: v.Seen, finalize: v.Finalize, result: v.Result, done: v.Done,
	}
	s.result.Response.RequestID = v.RequestID
	// A nil RawMessage is encoded as JSON null. Keep the typed output in that case.
	if len(v.RawResponse) > 0 && string(v.RawResponse) != "null" {
		s.result.Response.Raw = v.RawResponse
		var raw responses.Response
		if err := json.Unmarshal(v.RawResponse, &raw); err != nil {
			return Checkpoint{}, err
		}
		s.result.Response.Output = raw.Output
	}
	pendingIDs := map[string]bool{}
	for _, raw := range v.Pending {
		var item responses.OutputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return Checkpoint{}, err
		}
		if item.Type != "function_call" || item.CallID == "" || !v.Seen[item.CallID] || pendingIDs[item.CallID] {
			return Checkpoint{}, errors.New("invalid pending call")
		}
		pendingIDs[item.CallID] = true
		s.pending = append(s.pending, item)
	}
	if f := s.inFlight; f != nil {
		if s.done || f.Seq != s.stepSeq || f.RunID != s.runID || f.Round != s.result.FinalRound || len(f.Input) == 0 || f.SnapshotError != "" {
			return Checkpoint{}, errors.New("invalid in-flight step")
		}
		switch f.Kind {
		case StepToolCall:
			if len(s.pending) == 0 || s.pending[0].CallID != f.CallID || s.pending[0].Name != f.Tool || !sameCall(f.Input, s.pending[0]) {
				return Checkpoint{}, errors.New("invalid in-flight tool")
			}
		case StepModelRequest:
			if len(s.pending) != 0 {
				return Checkpoint{}, errors.New("unexpected pending calls")
			}
		default:
			return Checkpoint{}, errors.New("unknown in-flight kind")
		}
	}
	return Checkpoint{state: s, budget: v.Budget, deadline: v.Deadline}, nil
}

// Keep provider-owned input JSON opaque. The budget planner needs concrete tool types.
func decodeRequest(data []byte) (responses.Request, error) {
	var req responses.Request
	if len(data) == 0 || data[0] != '{' {
		return req, errors.New("missing checkpoint request")
	}
	wire := struct {
		*responses.Request
		Input []json.RawMessage `json:"input"`
		Tools []json.RawMessage `json:"tools"`
	}{Request: &req}
	if err := json.Unmarshal(data, &wire); err != nil {
		return req, err
	}
	if wire.Input != nil {
		req.Input = make([]any, len(wire.Input))
	}
	for i, item := range wire.Input {
		req.Input[i] = item
	}
	for _, raw := range wire.Tools {
		var tag struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &tag); err != nil {
			return req, err
		}
		switch tag.Type {
		case "function":
			var t responses.FunctionTool
			if err := json.Unmarshal(raw, &t); err != nil {
				return req, err
			}
			req.Tools = append(req.Tools, t)
		case "web_search":
			var t responses.WebSearchTool
			if err := json.Unmarshal(raw, &t); err != nil {
				return req, err
			}
			req.Tools = append(req.Tools, t)
		default:
			return req, fmt.Errorf("unsupported checkpoint tool %q", tag.Type)
		}
	}
	return req, nil
}
