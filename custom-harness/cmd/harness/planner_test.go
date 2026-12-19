package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
	"custom-harness/internal/httpapi"
	"custom-harness/internal/responses"
)

const fixturePlan = `{"goal":"fixture-secret","steps":["calculate"],"constraints":["digits"],"unknowns":[],"acceptance_criteria":[{"id":"AC1","requirement":"correct","expected_evidence":["product"]}]}`

func TestHTTPPlanner(t *testing.T) {
	for _, mode := range []string{"off", "required", "invalid", "refused", "incomplete", "budget", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			capture, observer := startOTLP(t, "100", "fixture-secret")
			config := runConfig{model: "fixture", apiKey: "test", requirePlan: mode != "off", stream: true, webSearchMode: "live"}
			var err error
			config.budget, err = budget.Load("../../budget.example.json")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "budget" {
				config.budget.Credits = 13
			}
			calls := 0
			config.client = &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				var req responses.Request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatal(err)
				}
				planning := config.requirePlan && calls == 1
				payload := map[string]any{"status": "completed", "output": modelAnswer("42"), "usage": map[string]int{"input_tokens": 11, "output_tokens": 2}}
				if planning {
					if req.Text == nil || !strings.Contains(string(req.Text.Format), "execution_plan") || req.Stream || req.Store || len(req.Tools) != 0 || len(req.Input) != 1 || !strings.Contains(req.Instructions, "web_search") {
						t.Fatalf("unexpected plan request: %+v", req)
					}
					payload["output"] = modelAnswer(fixturePlan)
					switch mode {
					case "invalid":
						payload["output"] = modelAnswer("{}")
					case "refused":
						payload["output"] = []any{map[string]any{"type": "message", "content": []any{map[string]string{"type": "refusal", "refusal": "no"}}}}
					case "incomplete":
						payload["status"] = "incomplete"
					case "timeout":
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
				} else {
					inputCount := 1
					if config.requirePlan {
						inputCount++
					}
					if req.Text != nil || !req.Stream || len(req.Tools) == 0 || len(req.Input) != inputCount {
						t.Fatalf("unexpected executor request: %+v", req)
					}
					data, _ := json.Marshal(req.Input)
					if !strings.Contains(string(data), "6*7") || strings.Contains(string(data), "fixture-secret") != config.requirePlan {
						t.Fatalf("executor input: %s", data)
					}
					payload = map[string]any{"type": "response.completed", "response": payload}
				}
				b, _ := json.Marshal(payload)
				body := string(b)
				if !planning {
					body = "data: " + body + "\n\n"
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			var events []harness.Event
			timeout := time.Minute
			if mode == "timeout" {
				timeout = 100 * time.Millisecond
				config.budget = nil
			}
			h := observedFixture(t, observer, config, timeout, func(e harness.Event) { events = append(events, e) })
			w := runFixture(h, "6*7", "")
			if err := observer.Close(); err != nil {
				t.Fatal(err)
			}
			wantCalls, wantStatus := 1, 502
			switch mode {
			case "budget":
				wantCalls = 0
			case "timeout":
				wantStatus = 504
			case "off":
				wantStatus = 200
			case "required":
				wantStatus = 200
				wantCalls = 2
			}
			if w.Code != wantStatus || calls != wantCalls || strings.Contains(w.Body.String(), "fixture-secret") {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, calls, w.Body.String())
			}
			for i, e := range events {
				if e.Seq != i+1 || e.RunID != w.Header().Get("X-Job-ID") {
					t.Fatalf("unrelated event %+v", e)
				}
			}
			if wantStatus != 200 {
				if !slices.ContainsFunc(events, func(e harness.Event) bool { return e.Type == "plan.failed" }) {
					t.Fatal(events)
				}
				return
			}
			var result httpapi.Result
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Response != "42" || result.Usage == nil || result.Usage.InputTokens != 11*calls || result.Usage.OutputTokens != 2*calls {
				t.Fatal(w.Body.String())
			}
			if capture.sum("harness.model.tokens") != int64(13*calls) {
				t.Fatal("usage counted incorrectly")
			}
			if events[len(events)-1].Budget.Spent != 1+12*calls {
				t.Fatal("wrong credits")
			}
			var planSpan []byte
			for _, span := range capture.spans {
				if span.Name == "harness.plan" {
					planSpan = span.SpanId
				}
				if strings.Contains(span.String(), "fixture-secret") {
					t.Fatal("plan leaked to span")
				}
			}
			if (planSpan != nil) != config.requirePlan {
				t.Fatal("unexpected plan span")
			}
			if config.requirePlan {
				child, logged := false, false
				for _, span := range capture.spans {
					if span.Name == "model.request" && slices.Equal(span.ParentSpanId, planSpan) {
						child = true
					}
				}
				for _, l := range capture.logs {
					if strings.Contains(l.String(), "fixture-secret") {
						t.Fatal("unmasked plan")
					}
					if field(l.Attributes, "event") == "plan.generated" && strings.Contains(field(l.Attributes, "plan"), "AC1") {
						logged = true
					}
				}
				if !child || !logged {
					t.Fatalf("child=%v logged=%v", child, logged)
				}
			}
		})
	}
}

func TestPlanSurvivesToolRefresh(t *testing.T) {
	config := managedEchoConfig(t, startCountedMCP(t).url)
	config.requirePlan = true
	config.client = scriptedModel(t,
		func(req modelRequest) []map[string]any { return modelAnswer(fixturePlan) },
		func(req modelRequest) []map[string]any {
			if len(req.Input) != 2 || strings.Count(req.Instructions, harness.PlanInstructions) != 1 {
				t.Fatal("missing initial plan")
			}
			return modelCalls(t, mcpRemoveName, "remove", map[string]string{"server": "keep"})
		},
		func(req modelRequest) []map[string]any {
			req.checkTools(t, mcpAddName, mcpRemoveName, "web_search")
			req.checkOutput(t, "remove", `"activation":"pending"`)
			if len(req.Input) != 4 || strings.Count(req.Instructions, harness.PlanInstructions) != 1 {
				t.Fatal("lost or duplicated plan")
			}
			return modelAnswer("ok")
		})
	result, err := config.run(t.Context(), "remove keep", func(harness.Event) {})
	if err != nil || result.FinalRound != 2 || result.Response.Text() != "ok" {
		t.Fatalf("rounds=%d, err=%v", result.FinalRound, err)
	}
}

func TestInvalidPlannerMode(t *testing.T) {
	t.Setenv("HARNESS_PLANNER_MODE", "auto")
	err := run(t.Context(), []string{"-listen", "127.0.0.1:0", "-model", "fixture"}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "HARNESS_PLANNER_MODE") {
		t.Fatalf("unexpected error: %v", err)
	}
}
