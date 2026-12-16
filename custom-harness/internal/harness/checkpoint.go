package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

// executionState is owned by the loop while running and by the checkpoint
// while paused. No live clients, functions or contexts belong to it.
type executionState struct {
	revision          int
	inFlight          *Step
	runID             string
	bindings          string
	workspace         string
	eventSeq, stepSeq int
	request           responses.Request
	pending           []responses.OutputItem
	seenCalls         map[string]bool
	finalize          string
	result            Result
	done              bool
}

// Checkpoint contains execution data only, without runtime bindings.
type Checkpoint struct {
	state    executionState
	budget   budget.Snapshot
	deadline time.Time
}

// MemoryJob keeps one continuation and a fixed set of runtime bindings.
// Keep tool resources open through the last Run. A failed run is terminal.
type MemoryJob struct {
	running   atomic.Bool
	mu        sync.Mutex
	saved     Checkpoint
	store     CheckpointStore
	respond   Respond
	functions []Function
	emit      func(Event)
	hooks     []StepHook
	failed    error
	decision  *Recovery
}

func NewMemoryJob(request responses.Request, respond Respond, functions []Function, emit func(Event), hooks ...StepHook) (*MemoryJob, error) {
	return NewJob(nil, request, respond, functions, emit, hooks...)
}

// NewJob synchronously saves each applied step when store is non-nil.
// The caller owns the store and must keep it open until execution ends.
func NewJob(store CheckpointStore, request responses.Request, respond Respond, functions []Function, emit func(Event), hooks ...StepHook) (*MemoryJob, error) {
	// Preserve typed tool definitions for planning, but own the initial input bytes.
	input := slices.Clone(request.Input)
	for i, v := range input {
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		input[i] = json.RawMessage(data)
	}
	request.Input = input
	request.Include = slices.Clone(request.Include)
	request.Tools = slices.Clone(request.Tools)
	for i, v := range request.Tools {
		if tool, ok := v.(responses.FunctionTool); ok {
			tool.Parameters = slices.Clone(tool.Parameters)
			request.Tools[i] = tool
		}
	}
	bindings, err := bindingDigest(functions)
	if err != nil {
		return nil, err
	}
	var workspace string
	for _, f := range functions {
		if f.workspace != nil {
			workspace, err = filepath.Abs(f.workspace.Name())
			if err != nil {
				return nil, err
			}
			workspace, err = filepath.EvalSymlinks(workspace)
			if err != nil {
				return nil, err
			}
			break
		}
	}
	return &MemoryJob{store: store, saved: Checkpoint{state: executionState{request: request, bindings: bindings, workspace: workspace}}, respond: respond, functions: slices.Clone(functions), emit: emit, hooks: slices.Clone(hooks)}, nil
}

// Run executes up to maxSteps more steps (zero means through completion).
// A pause returns an empty result, done=false and no error.
func (j *MemoryJob) Run(ctx context.Context, maxSteps int) (Result, bool, error) {
	if !j.running.CompareAndSwap(false, true) {
		return Result{}, false, errors.New("job already running")
	}
	defer j.running.Store(false)
	if maxSteps < 0 {
		return Result{}, false, errors.New("negative step limit")
	}
	c := &j.saved
	if c.state.done || j.failed != nil {
		return c.state.result, c.state.done, j.failed
	}
	if c.state.runID == "" {
		c.deadline, _ = ctx.Deadline()
	} else {
		if job := telemetry.FromContext(ctx); job != nil && job.ID != c.state.runID {
			return Result{}, false, errors.New("checkpoint job ID mismatch")
		}
		ctx = c.budget.Restore(ctx)
		if !c.deadline.IsZero() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, c.deadline)
			defer cancel()
		}
	}
	var recovery Recovery
	if c.state.inFlight != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, false, err
		}
		var err error
		recovery, err = j.recoverStep(ctx)
		if err != nil {
			return Result{}, false, err
		}
	}
	var save func(executionState) error
	if j.store != nil {
		save = func(state executionState) error {
			balances := budget.From(ctx).Snapshot()
			if state.inFlight != nil && state.inFlight.Kind == StepModelRequest {
				balances = balances.Interrupted()
			}
			snapshot, err := (Checkpoint{state: state, deadline: c.deadline, budget: balances}).detached()
			if err == nil {
				err = j.store.Save(ctx, snapshot)
			}
			if err != nil {
				return fmt.Errorf("save checkpoint after step %d: %w", state.stepSeq, err)
			}
			return nil
		}
	}
	result, err := runLoop(ctx, &c.state, maxSteps, j.respond, j.functions, j.emit, nil, j.hooks, save, recovery)
	j.mu.Lock()
	c.budget = budget.From(ctx).Snapshot()
	j.mu.Unlock()
	j.failed = err
	if !c.state.done && err == nil {
		return Result{}, false, nil
	}
	return result, c.state.done, err
}

// Budget returns the last saved balance between Run calls.
func (j *MemoryJob) Budget() budget.Summary {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.saved.budget.Summary()
}
