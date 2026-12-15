package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

func TestMemoryJobResumeBetweenFileReads(t *testing.T) {
	dir := t.TempDir()
	for _, file := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("value-"+file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	tool := ReadFile(root)
	read := tool.Call
	reads, models := 0, 0
	tool.Call = func(ctx context.Context, args string) (string, error) { reads++; return read(ctx, args) }
	req := responses.Request{Input: []any{"read both"}}
	ConfigureFunctions(&req, []Function{tool})
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		models++
		var resp responses.Response
		switch models {
		case 1:
			resp = budgetResponse(t, `{"type":"reasoning","encrypted_content":"opaque"}`, `{"type":"function_call","name":"read_file","call_id":"a","arguments":"{\"path\":\"a\"}"}`, `{"type":"function_call","name":"read_file","call_id":"b","arguments":"{\"path\":\"b\"}"}`)
		case 2:
			raw, _ := json.Marshal(r.Input)
			if len(r.Input) != 6 || !strings.Contains(string(raw), "opaque") {
				t.Fatalf("restored input %s", raw)
			}
			for i, id := range []string{"a", "b"} {
				out := r.Input[4+i].(responses.FunctionCallOutput)
				if out.CallID != id || !strings.Contains(out.Output, "value-"+id) {
					t.Fatalf("output %+v", out)
				}
			}
			resp = budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`)
		default:
			t.Fatal("repeated model request")
		}
		resp.Usage = &responses.Usage{InputTokens: 5}
		return resp, nil
	}
	ctx, original := budget.Start(t.Context(), testBudget(60))
	if err := budget.Spend(ctx, budget.Prepare); err != nil {
		t.Fatal(err)
	}
	var id string
	var events, steps int
	job, err := NewMemoryJob(req, respond, []Function{tool}, func(e Event) {
		events++
		if id == "" {
			id = e.RunID
		}
		if id == "" || id != e.RunID || e.Seq != events {
			t.Fatalf("unexpected event %+v", e)
		}
	}, StepHook{Post: func(_ context.Context, s Step) {
		steps++
		if s.Seq != steps || s.RunID != id {
			t.Fatalf("unexpected step %+v", s)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int{47, 46, 45} {
		_, done, err := job.Run(ctx, 1)
		if err != nil || done || models != 1 || reads != i || job.Budget().Remaining != want {
			t.Fatalf("pause %d: %v %v %d reads, %+v", i, done, err, reads, job.Budget())
		}
		if i == 1 {
			if err := root.Remove("a"); err != nil {
				t.Fatal(err)
			}
		}
		ctx, _ = budget.Start(t.Context(), testBudget(1000))
	}
	for range 2 {
		result, done, err := job.Run(t.Context(), 0)
		if err != nil || !done || models != 2 || reads != 2 || steps != 4 || result.FinalRound != 2 || result.Usage.InputTokens != 10 || len(result.ToolCalls) != 2 || result.Response.Text() != "done" || job.Budget().Remaining != 33 || original.Summary().Remaining != 47 {
			t.Fatalf("result %+v err %v budget %+v", result, err, job.Budget())
		}
	}
}

func TestMemoryJobResumesFinalization(t *testing.T) {
	ctx, _ := budget.Start(t.Context(), testBudget(60))
	attempts := 0
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		attempts++
		if attempts == 1 {
			return responses.Response{Status: "completed"}, nil
		}
		if !strings.Contains(r.Instructions, "final answer") {
			t.Fatal("lost finalization reason")
		}
		return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"done"}]}`), nil
	}
	job, err := NewMemoryJob(responses.Request{}, respond, nil, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, done, err := job.Run(ctx, 1); err != nil || done {
		t.Fatal(done, err)
	}
	if _, done, err := job.Run(t.Context(), 0); err != nil || !done || job.Budget().FinalAnswerReason != "no_answer" {
		t.Fatal(done, err, job.Budget())
	}
}

func TestMemoryJobResumeAfterRead(t *testing.T) {
	root, err := os.OpenRoot("../../testdata/workspace")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	tool := ReadFile(root)
	var req responses.Request
	ConfigureFunctions(&req, []Function{tool})
	ctx, _ := budget.Start(t.Context(), testBudget(60))
	if err := budget.Spend(ctx, budget.Prepare); err != nil {
		t.Fatal(err)
	}
	models := 0
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		models++
		if models == 1 {
			return budgetResponse(t, `{"type":"function_call","name":"read_file","call_id":"file","arguments":"{\"path\":\"fixture.txt\"}"}`), nil
		}
		out := r.Input[1].(responses.FunctionCallOutput)
		if out.CallID != "file" || !strings.Contains(out.Output, "deployment_env=staging-lab") {
			t.Fatalf("missing evidence %+v", out)
		}
		return budgetResponse(t, `{"type":"message","content":[{"type":"output_text","text":"staging-lab"}]}`), nil
	}
	job, err := NewMemoryJob(req, respond, []Function{tool}, func(Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if _, done, err := job.Run(ctx, 2); err != nil || done || job.Budget().Remaining != 46 {
		t.Fatal(done, err, job.Budget())
	}
	result, done, err := job.Run(t.Context(), 0)
	b := job.Budget()
	if err != nil || !done || models != 2 || result.Response.Text() != "staging-lab" || b.Remaining != 34 || b.Actions[budget.ModelRequest].Count != 2 || b.Actions[budget.LocalTool].Count != 1 {
		t.Fatal(done, err, b)
	}
}
