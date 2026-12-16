package harness

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

// Runtime contains caller-owned resources. Keep them open until the job ends.
type Runtime struct {
	Respond   Respond
	Functions []Function
	Emit      func(Event)
	Hooks     []StepHook
}

var ErrRestoreEnvironment = errors.New("checkpoint runtime unavailable")

// RestoreJob attaches a fresh runtime without running a step or saving anything.
// connect validates credentials and opens resources only for unfinished jobs.
// Its context is for setup only. The caller owns cleanup, including on failure.
func RestoreJob(ctx context.Context, store CheckpointStore, c Checkpoint, connect func(context.Context) (Runtime, error)) (*MemoryJob, error) {
	saved, err := c.detached()
	if err != nil {
		return nil, err
	}
	j := &MemoryJob{saved: saved, store: store}
	if saved.Done() {
		return j, nil
	}
	if job := telemetry.FromContext(ctx); job != nil && job.ID != saved.JobID() {
		return nil, fmt.Errorf("%w: job ID mismatch", ErrRestoreEnvironment)
	}
	if !saved.deadline.IsZero() {
		if !time.Now().Before(saved.deadline) {
			return nil, context.DeadlineExceeded
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, saved.deadline)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if connect == nil {
		return nil, fmt.Errorf("%w: missing connector", ErrRestoreEnvironment)
	}
	// Setup cannot debit the caller's ledger or the saved job.
	rt, err := connect(budget.Snapshot{}.Restore(ctx))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreEnvironment, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rt.Respond == nil || rt.Emit == nil {
		return nil, fmt.Errorf("%w: missing responder or event sink", ErrRestoreEnvironment)
	}
	digest, err := bindingDigest(rt.Functions)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRestoreEnvironment, err)
	}
	if digest != saved.state.bindings {
		return nil, fmt.Errorf("%w: tool bindings or workspace changed", ErrRestoreEnvironment)
	}
	available := make(map[string]bool)
	for _, f := range rt.Functions {
		if f.Call == nil {
			return nil, fmt.Errorf("%w: missing implementation for %q", ErrRestoreEnvironment, f.Definition.Name)
		}
		available[f.Definition.Name] = true
	}
	for _, tool := range saved.state.request.Tools {
		if f, ok := tool.(responses.FunctionTool); ok && !available[f.Name] {
			return nil, fmt.Errorf("%w: missing tool %q", ErrRestoreEnvironment, f.Name)
		}
	}
	for _, call := range saved.state.pending {
		if !available[call.Name] {
			return nil, fmt.Errorf("%w: missing pending tool %q", ErrRestoreEnvironment, call.Name)
		}
	}
	j.respond, j.emit = rt.Respond, rt.Emit
	j.functions, j.hooks = slices.Clone(rt.Functions), slices.Clone(rt.Hooks)
	return j, nil
}

// Hash stable configuration only. Never persist clients, handles or credentials.
func bindingDigest(functions []Function) (string, error) {
	if len(functions) == 0 {
		return "", nil
	}
	type binding struct {
		Definition        responses.FunctionTool
		Server, Workspace string
		MCP               bool
		Retry             *RetryPolicy
	}
	bindings := make(map[string]binding, len(functions))
	for _, f := range functions {
		name := f.Definition.Name
		if _, exists := bindings[name]; exists {
			return "", fmt.Errorf("duplicate tool %q", name)
		}
		b := binding{Definition: f.Definition, Server: f.Server, MCP: f.MCP, Retry: f.Retry}
		if f.workspace != nil || (name == "read_file" && f.Server == "workspace") {
			if f.workspace == nil {
				return "", errors.New("missing workspace")
			}
			info, err := f.workspace.Stat(".")
			if err != nil {
				return "", err
			}
			path, err := filepath.Abs(f.workspace.Name())
			if err != nil {
				return "", err
			}
			path, err = filepath.EvalSymlinks(path)
			if err != nil {
				return "", err
			}
			current, err := os.Stat(path)
			if err != nil {
				return "", err
			}
			if !os.SameFile(info, current) {
				return "", errors.New("workspace path changed")
			}
			b.Workspace = path
		}
		bindings[name] = b
	}
	data, err := json.Marshal(bindings)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(data)), nil
}
