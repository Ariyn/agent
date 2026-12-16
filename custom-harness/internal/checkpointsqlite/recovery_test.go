package checkpointsqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
	"custom-harness/internal/responses"
)

// The fixture records the provider's call ID with the external effect.
func noteTool(dir string) harness.Function {
	return harness.Function{Definition: responses.FunctionTool{Type: "function", Name: "append_note"}, Call: func(ctx context.Context, args string) (string, error) {
		f, err := os.OpenFile(filepath.Join(dir, "notes"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		_, err = f.WriteString("note-123 hello\n")
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil && os.Getenv("NOTE_CRASH_DIR") != "" {
			os.Exit(42)
		}
		return "confirmed", err
	}}
}

func TestNoteChild(t *testing.T) {
	dir := os.Getenv("NOTE_CRASH_DIR")
	if dir == "" {
		return
	}
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := budget.Load("../../budget.example.json")
	if err != nil {
		t.Fatal(err)
	}
	ctx, _ = budget.Start(ctx, cfg)
	funcs := []harness.Function{noteTool(dir)}
	req := responses.Request{}
	harness.ConfigureFunctions(&req, funcs)
	respond := func(context.Context, responses.Request, func(responses.StreamEvent)) (responses.Response, error) {
		var r responses.Response
		err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"function_call","call_id":"note-123","name":"append_note","arguments":"{}"}]}`), &r)
		return r, err
	}
	job, err := harness.NewJob(db, req, respond, funcs, func(e harness.Event) {
		if e.Type == "run.started" {
			fmt.Print(e.RunID)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = job.Run(ctx, 2)
	t.Fatal("expected termination inside tool", err)
}

func TestInterruptedWriteRecovery(t *testing.T) {
	for _, mode := range []string{"external", "manual", "absent"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			ctx := t.Context()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNoteChild$")
			cmd.Env = append(os.Environ(), "NOTE_CRASH_DIR="+dir)
			out, err := cmd.CombinedOutput()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 42 {
				t.Fatalf("child %v %s", err, out)
			}
			id := string(out)
			db, err := Open(ctx, filepath.Join(dir, "db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			c, err := db.Load(ctx, id)
			if err != nil || c.Revision() != 3 || c.StepSeq() != 2 || c.InFlight() == nil || c.Budget().Spent != 13 {
				t.Fatal(c, err)
			}
			file := filepath.Join(dir, "notes")
			if mode == "absent" {
				if err := os.Truncate(file, 0); err != nil {
					t.Fatal(err)
				}
			}
			tool := noteTool(dir)
			if mode != "manual" {
				tool.Recover = func(ctx context.Context, s harness.Step) (harness.Recovery, error) {
					data, err := os.ReadFile(file)
					if err != nil {
						return harness.Recovery{}, err
					}
					if len(data) == 0 {
						return harness.Recovery{Action: harness.Retry}, nil
					}
					if string(data) == s.CallID+" hello\n" {
						return harness.Recovery{Action: harness.Reuse, Output: "confirmed"}, nil
					}
					return harness.Recovery{Action: harness.Block}, nil
				}
			}
			respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
				data, _ := json.Marshal(r.Input)
				if !strings.Contains(string(data), "confirmed") {
					t.Fatalf("missing evidence %s", data)
				}
				return responses.Response{Status: "completed"}, nil
			}
			j, err := harness.RestoreJob(ctx, db, c, func(context.Context) (harness.Runtime, error) {
				return harness.Runtime{Functions: []harness.Function{tool}, Respond: respond, Emit: func(harness.Event) {}}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "manual" {
				if _, _, err := j.Run(ctx, 1); !errors.Is(err, harness.ErrRecoveryBlocked) {
					t.Fatal(err)
				}
				current, err := db.Load(ctx, id)
				before, _ := c.MarshalBinary()
				after, _ := current.MarshalBinary()
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("blocked job changed", err)
				}
				d := harness.Recovery{Action: harness.Reuse, Output: "confirmed"}
				if !errors.Is(j.Resolve(2, d), harness.ErrCheckpointConflict) {
					t.Fatal("stale decision")
				}
				if err := j.Resolve(3, d); err != nil {
					t.Fatal(err)
				}
			}
			if _, done, err := j.Run(ctx, 1); err != nil || done {
				t.Fatal(err, done)
			}
			saved, err := db.Load(ctx, id)
			wantCost, wantRev := 13, 4
			if mode == "absent" {
				wantCost++
				wantRev++
			}
			if err != nil || saved.StepSeq() != 2 || saved.Revision() != wantRev || saved.InFlight() != nil || saved.Budget().Spent != wantCost {
				t.Fatal(err, saved)
			}
			if err := db.Save(ctx, c); !errors.Is(err, harness.ErrCheckpointConflict) {
				t.Fatal("stale write", err)
			}
			if _, _, err := j.Run(ctx, 1); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(file)
			if err != nil || string(data) != "note-123 hello\n" {
				t.Fatalf("unexpected notes %q: %v", data, err)
			}
		})
	}
}
