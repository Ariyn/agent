package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/harness"
	"custom-harness/internal/httpapi"
	"custom-harness/internal/responses"
)

const fixtureVerdict = `{"checks":[{"criterion_id":"AC1","target":"","comparison":"initial","status":"met","refs":["request","answer"],"finding":"6 times 7 is 42","next_action":"","requires_observation":false}],"request_gaps":[]}`

func TestObserveHTTP(t *testing.T) {
	for _, tc := range []struct {
		mode, status   string
		credits, calls int
	}{
		{"valid", "verified", 37, 3}, {"invalid", "verification_error", 37, 3}, {"ref", "verification_error", 37, 3}, {"comparison", "verification_error", 37, 3}, {"disconnect", "verification_error", 37, 3}, {"credits", "skipped_budget", 36, 2}, {"deadline", "skipped_budget", 60, 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			capture, observer := startOTLP(t, "100", "fixture-secret")
			b, err := budget.Load("../../budget.example.json")
			if err != nil {
				t.Fatal(err)
			}
			b.Credits = tc.credits
			timeout := time.Minute
			if tc.mode == "deadline" {
				timeout = 4 * time.Second
				b = nil
			}
			config := runConfig{model: "fixture", apiKey: "test", requirePlan: true, observeVerification: true, budget: b, webSearchMode: "disabled"}
			calls := 0
			config.client = &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				var req responses.Request
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatal(err)
				}
				answer := "42"
				switch calls {
				case 1:
					answer = fixturePlan
				case 2:
					if !strings.Contains(req.Instructions, harness.EvidenceInstructions) {
						t.Fatal("missing instructions")
					}
				case 3:
					data, _ := json.Marshal(req.Input)
					if req.Text == nil || !strings.Contains(string(req.Text.Format), "verification") || req.Stream || req.Store || len(req.Tools) > 0 || len(req.Input) != 1 || !strings.Contains(string(data), "AC1") || !strings.Contains(string(data), "42") || strings.Contains(string(data), "execution_plan") {
						t.Fatal(string(data))
					}
					answer = fixtureVerdict
					if tc.mode == "invalid" {
						answer = "{}"
					}
					if tc.mode == "ref" {
						answer = strings.Replace(fixtureVerdict, `"answer"`, `"private-invalid-id"`, 1)
					}
					if tc.mode == "comparison" {
						answer = strings.Replace(fixtureVerdict, "initial", "same", 1)
					}
					if tc.mode == "disconnect" {
						return nil, io.ErrUnexpectedEOF
					}
				default:
					t.Fatal("extra model request")
				}
				body, _ := json.Marshal(map[string]any{"status": "completed", "output": modelAnswer(answer), "usage": map[string]int{"input_tokens": 11, "output_tokens": 2}})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
			})}
			var status, reason string
			spent := 0
			h := observedFixture(t, observer, config, timeout, func(e harness.Event) {
				if strings.HasPrefix(e.Type, "verification.") {
					status, reason = e.Status, e.Reason
				}
				if e.Budget != nil {
					spent = e.Budget.Spent
				}
			})
			w := runFixture(h, "6*7", "")
			if err := observer.Close(); err != nil {
				t.Fatal(err)
			}
			paid := tc.calls
			if tc.mode == "disconnect" {
				paid--
			}
			var result httpapi.Result
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Response != "42" || result.Usage == nil || result.Usage.InputTokens != 11*paid || capture.sum("harness.model.tokens") != int64(13*paid) || calls != tc.calls || status != tc.status || (b != nil && spent != 1+12*calls) {
				t.Fatalf("calls %d status %s spent %d body %s", calls, status, spent, w.Body.String())
			}
			wantReason := map[string]string{"invalid": "invalid_request_gaps", "ref": "unknown_ref", "comparison": "comparison_phase_mismatch", "disconnect": "model_error"}[tc.mode]
			if reason != wantReason {
				t.Fatalf("event reason %q, want %q", reason, wantReason)
			}
			if wantReason != "" {
				found := false
				for _, span := range capture.spans {
					if span.Name == "harness.verify" && field(span.Attributes, "reason") == wantReason {
						found = true
					}
				}
				if !found {
					t.Fatal("missing verifier span reason")
				}
			}
			for _, l := range capture.logs {
				if strings.Contains(l.String(), "private-invalid-id") {
					t.Fatal("invalid reference leaked")
				}
				if field(l.Attributes, "verdict") == tc.status {
					if field(l.Attributes, "reason") != wantReason {
						t.Fatal("log and event reasons differ")
					}
					if tc.mode == "ref" {
						if field(l.Attributes, "failure_stage") != "validation" {
							t.Fatal("wrong failure stage")
						}
						values := map[string]int64{}
						for _, a := range l.Attributes {
							values[a.Key] = a.Value.GetIntValue()
						}
						if values["check_position"] != 1 || values["ref_position"] != 2 || values["expected_checks"] != 1 || values["received_checks"] != 1 {
							t.Fatal(values)
						}
					}
					return
				}
			}
			t.Fatal("missing verification log")
		})
	}
}
func TestVerifierMode(t *testing.T) {
	t.Setenv("HARNESS_PLANNER_MODE", "off")
	for _, mode := range []string{"observe", "required"} {
		t.Setenv("HARNESS_VERIFIER_MODE", mode)
		err := run(t.Context(), []string{"-listen", "127.0.0.1:0", "-model", "fixture"}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "HARNESS_VERIFIER_MODE") {
			t.Fatal(err)
		}
	}
}

func TestHTTPJobTimeout(t *testing.T) {
	for _, c := range []runConfig{{}, {requirePlan: true}, {requirePlan: true, observeVerification: true}} {
		if c.jobTimeout() != 120*time.Second {
			t.Fatal("default deadline changed")
		}
	}
	c := runConfig{requirePlan: true, observeVerification: true, repair: true}
	if c.jobTimeout() != 150*time.Second {
		t.Fatal("repair deadline")
	}
}

func TestHTTPRepairReturnsOnlyPatchedAnswer(t *testing.T) {
	capture, observer := startOTLP(t, "100", "fixture-secret")
	c := runConfig{model: "fixture", apiKey: "test", requirePlan: true, observeVerification: true, repair: true, webSearchMode: "disabled"}
	initial := strings.NewReplacer(`"met"`, `"unmet"`, `"target":""`, `"target":"41"`, `"next_action":""`, `"next_action":"calculate"`).Replace(fixtureVerdict)
	replies := []string{fixturePlan, "41", initial, `{"patches":[{"criterion_id":"AC1","operation":"replace","original":"41","replacement":"42","evidence_refs":["request"]}]}`, strings.Replace(fixtureVerdict, "initial", "better", 1)}
	n := 0
	c.client = &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if n >= len(replies) {
			t.Fatal("extra model request")
		}
		var req responses.Request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		if n == 3 && (req.Text == nil || !strings.Contains(string(req.Text.Format), "answer_patches")) {
			t.Fatal("missing patch schema")
		}
		body, _ := json.Marshal(map[string]any{"status": "completed", "output": modelAnswer(replies[n]), "usage": map[string]int{"input_tokens": 11, "output_tokens": 2}})
		n++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	h := observedFixture(t, observer, c, 150*time.Second, func(harness.Event) {})
	w := runFixture(h, "6*7", "")
	if err := observer.Close(); err != nil {
		t.Fatal(err)
	}
	var result httpapi.Result
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Response != "42" || strings.Contains(w.Body.String(), "patches") || n != 5 || result.Usage == nil || result.Usage.InputTokens != 55 || capture.sum("harness.model.tokens") != 65 {
		t.Fatal(n, w.Body.String())
	}
	for _, l := range capture.logs {
		if field(l.Attributes, "selection") == "revised" {
			return
		}
	}
	t.Fatal("repair selection missing")
}
