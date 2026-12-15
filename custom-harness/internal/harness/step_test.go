package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"custom-harness/internal/responses"
)

func TestStepHooks(t *testing.T) {
	var order []string
	var posts []Step
	mutate := func(_ context.Context, s Step) {
		s.Input[0] = '!'
		if len(s.Output) > 0 {
			s.Output[0] = '!'
		}
	}
	observe := StepHook{
		Pre: func(_ context.Context, s Step) {
			order = append(order, "pre")
			if !json.Valid(s.Input) || s.Output != nil {
				t.Fatalf("bad pre: %+v", s)
			}
		},
		Post: func(_ context.Context, s Step) {
			order = append(order, "post")
			posts = append(posts, s)
		},
	}
	const call = `{"type":"function_call","name":"read","call_id":"x","arguments":"{}","extra":42}`
	raw := json.RawMessage(`{"status":"completed","output":[` + call + `]}`)
	respond := func(_ context.Context, req responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		order = append(order, "model")
		if len(req.Input) > 0 {
			return responses.Response{}, context.Canceled
		}
		var resp responses.Response
		if err := json.Unmarshal(raw, &resp); err != nil {
			t.Fatal(err)
		}
		resp.Raw = raw
		return resp, nil
	}
	tool := Function{Definition: responses.FunctionTool{Name: "read"}, Server: "local", Call: func(context.Context, string) (string, error) {
		order = append(order, "tool")
		return "partial", errors.New("read failed")
	}}
	_, err := Run(t.Context(), responses.Request{Model: "test"}, respond, []Function{tool}, func(Event) {}, StepHook{Pre: mutate, Post: mutate}, observe)
	if !errors.Is(err, context.Canceled) || strings.Join(order, " ") != "pre model post pre tool post pre model post" {
		t.Fatalf("%v %v", err, order)
	}
	for i, s := range posts {
		if s.Seq != i+1 || s.Round != 1+i/2 || s.RunID == "" || s.RunID != posts[0].RunID || !json.Valid(s.Input) || !json.Valid(s.Output) {
			t.Fatalf("bad step: %+v", s)
		}
	}
	if posts[0].Kind != StepModelRequest || string(posts[0].Output) != string(raw) || posts[0].Error != "" ||
		posts[1].Kind != StepToolCall || string(posts[1].Input) != call || posts[1].Server != "local" || string(posts[1].Output) != `"partial"` || posts[1].Error != "read failed" ||
		posts[2].Error != context.Canceled.Error() {
		t.Fatalf("unexpected results: %+v", posts)
	}
}

func TestDefaultObservationWithAndWithoutCustomHooks(t *testing.T) {
	for _, custom := range []bool{false, true} {
		var hooks []StepHook
		if custom {
			hooks = append(hooks, StepHook{Post: func(_ context.Context, s Step) {
				if s.Usage != nil {
					s.Usage.InputTokens = 999
				}
			}})
		}
		var u responses.Usage
		u.InputTokens, u.OutputTokens = 5, 3
		u.InputTokensDetails.CachedTokens = 2
		u.InputTokensDetails.CacheWriteTokens = 1
		u.OutputTokensDetails.ReasoningTokens = 1
		respond := func(_ context.Context, req responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
			resp := responses.Response{Status: "completed", Usage: &u}
			if len(req.Input) == 0 {
				resp.Output = []responses.OutputItem{{Type: "function_call", Name: "read", CallID: "c", Arguments: "{}"}}
			} else {
				resp.Status = "incomplete"
			}
			return resp, nil
		}
		tool := Function{Definition: responses.FunctionTool{Name: "read"}, Server: "local", Call: func(context.Context, string) (string, error) { return "ok", nil }}
		var starts []Event
		result, err := Run(t.Context(), responses.Request{}, respond, []Function{tool}, func(e Event) {
			if e.Type == "tool.started" {
				starts = append(starts, e)
			}
		}, hooks...)
		if err == nil || len(starts) != 1 || starts[0].Tool != "read" || starts[0].CallID != "c" || starts[0].Server != "local" || starts[0].Round != 1 {
			t.Fatalf("custom=%t: %v, events %+v", custom, err, starts)
		}
		got := result.Usage
		if !result.HasUsage || got.InputTokens != 10 || got.OutputTokens != 6 || got.InputTokensDetails.CachedTokens != 4 || got.InputTokensDetails.CacheWriteTokens != 2 || got.OutputTokensDetails.ReasoningTokens != 2 || u.InputTokens != 5 {
			t.Fatalf("custom=%t: usage %+v, original %+v", custom, got, u)
		}
	}
}
