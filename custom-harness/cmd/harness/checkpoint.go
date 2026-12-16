package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
)

func samePath(a, b string) bool {
	x, _ := filepath.Abs(a)
	y, _ := filepath.Abs(b)
	if x == y {
		return true
	}
	i, e := os.Stat(a)
	j, f := os.Stat(b)
	return e == nil && f == nil && os.SameFile(i, j)
}

func checkWorkspace(db, root string) error {
	if root == "" {
		return nil
	}
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	file, err := filepath.EvalSymlinks(db)
	if err != nil {
		return err
	}
	file, err = filepath.Abs(file)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return err
	}
	if filepath.IsLocal(rel) {
		return errors.New("keep -checkpoint-db outside the workspace")
	}
	return nil
}

// Report only committed steps. A tool.finished event precedes the SQLite write.
type cliStore struct {
	harness.CheckpointStore
	stderr io.Writer
}

func (s cliStore) Save(ctx context.Context, c harness.Checkpoint) error {
	if err := s.CheckpointStore.Save(ctx, c); err != nil {
		return err
	}
	if f := c.InFlight(); f != nil {
		fmt.Fprintf(s.stderr, "checkpoint_running=%d revision=%d\n", f.Seq, c.Revision())
		return nil
	}
	fmt.Fprintf(s.stderr, "checkpoint_saved=%d\n", c.StepSeq())
	return nil
}

type resolution struct {
	revision int
	action   harness.RecoveryAction
	path     string
}

func (config runConfig) runCheckpointed(ctx context.Context, prompt string, db harness.CheckpointStore, saved harness.Checkpoint, emit func(harness.Event), stderr io.Writer, choice *resolution) (harness.Result, error) {
	store := cliStore{db, stderr}
	// Only the built-in workspace binding is reconnected. Never auto-start MCP.
	config.playwrightOrigin = ""
	var err error
	config.tools, err = loadTools("")
	if err != nil {
		return harness.Result{}, err
	}
	var cleanup func()
	defer func() {
		if cleanup != nil {
			cleanup()
		}
	}()
	var last harness.Event
	sink := func(e harness.Event) { last = e; emit(e) }
	var job *harness.MemoryJob
	if saved.JobID() != "" {
		job, err = harness.RestoreJob(ctx, store, saved, func(setup context.Context) (harness.Runtime, error) {
			_, functions, closeTools, err := config.prepare(setup, "")
			cleanup = closeTools
			return harness.Runtime{Respond: config.respond, Functions: functions, Emit: sink}, err
		})
	} else {
		ctx, _ = budget.Start(ctx, config.budget)
		if err := budget.Spend(ctx, budget.Prepare); err != nil {
			return harness.Result{}, err
		}
		request, functions, closeTools, errPrepare := config.prepareJob(ctx, prompt)
		if errPrepare != nil {
			return harness.Result{}, errPrepare
		}
		cleanup = closeTools
		job, err = harness.NewJob(store, request, config.respond, functions, sink)
	}
	if err != nil {
		return harness.Result{}, err
	}
	if choice != nil {
		decision := harness.Recovery{Action: choice.action}
		if choice.action == harness.Reuse {
			body, err := os.ReadFile(choice.path)
			if err != nil {
				return harness.Result{}, err
			}
			decision.Output = string(body)
		}
		if err := job.Resolve(choice.revision, decision); err != nil {
			return harness.Result{}, err
		}
	}
	result, done, err := job.Run(ctx, 0)
	if summary := job.Budget(); done && summary.Limit > 0 {
		emit(harness.Event{RunID: last.RunID, Seq: last.Seq + 1, Type: "budget.finished", Budget: &summary})
	}
	return result, err
}
