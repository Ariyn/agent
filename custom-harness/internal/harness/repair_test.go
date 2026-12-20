package harness

import (
	"context"
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"custom-harness/internal/budget"
	"custom-harness/internal/responses"
)

func TestFetchPolicy(t *testing.T) {
	for _, s := range []string{"10.2.3.4", "100.64.0.1", "127.0.0.1", "169.254.169.254", "192.168.1.1", "172.20.0.1", "::1", "fc00::1", "::ffff:127.0.0.1", "168.63.129.16"} {
		if publicIPv4(netip.MustParseAddr(s).Unmap()) {
			t.Fatal(s)
		}
	}
	if !publicIPv4(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public IP denied")
	}
	for _, s := range []string{"http://example.org", "https://example.org:8080", "https://user@example.org", "file:///etc/passwd", "https://agent"} {
		u, _ := url.Parse(s)
		if validSource(u) {
			t.Fatal(s)
		}
	}
	if got := pageText(strings.NewReader("<script>hidden</script><style>hidden</style><b>가격</b> 2,000원 &amp; 품절")); got != "가격 2,000원 & 품절" {
		t.Fatal(got)
	}
	_, e := CollectEvidence(t.Context())
	if _, err := e.webFetch().Call(t.Context(), `{"ref":"https://example.org"}`); err == nil {
		t.Fatal("accepted arbitrary URL")
	}
}

func TestReviewRepair(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		calls      int
	}{
		{"better", "42", 3}, {"same", "41", 3}, {"error", "41", 3}, {"budget", "41", 1}, {"timeout", "41", 1}, {"verified", "41", 1}, {"unchanged", "41", 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, e := CollectEvidence(t.Context())
			if tc.mode == "budget" {
				ctx, _ = budget.Start(ctx, &budget.Config{Credits: 2, Weights: map[string]int{budget.ModelRequest: 1}})
			}
			if tc.mode == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
			}
			plan := ExecutionPlan{AcceptanceCriteria: []AcceptanceCriterion{{ID: "AC1"}}}
			message := func(text string) responses.Response {
				var resp responses.Response
				b, _ := json.Marshal(text)
				if err := json.Unmarshal([]byte(`{"status":"completed","usage":{"input_tokens":5},"output":[{"type":"message","content":[{"type":"output_text","text":`+string(b)+`}]}]}`), &resp); err != nil {
					t.Fatal(err)
				}
				return resp
			}
			result := Result{Response: message("41")}
			calls := 0
			respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
				calls++
				if len(r.Tools) != 0 || len(r.Input) != 1 {
					t.Fatal("context leak")
				}
				if calls == 2 {
					if r.Text == nil || string(r.Text.Format) != patchFormat {
						t.Fatal("not repair")
					}
					if tc.mode == "unchanged" {
						return message(`{"patches":[]}`), nil
					}
					return message(`{"patches":[{"criterion_id":"AC1","operation":"replace","original":"41","replacement":"42","evidence_refs":["request"]}]}`), nil
				}
				if calls == 3 && tc.mode == "error" {
					return message("{}"), nil
				}
				comparison := "initial"
				if calls == 3 {
					comparison = "same"
					if tc.mode == "better" {
						comparison = "better"
					}
					data, _ := json.Marshal(r.Input)
					if !strings.Contains(string(data), "original_answer") || !strings.Contains(string(data), "41") || !strings.Contains(string(data), "42") {
						t.Fatal(string(data))
					}
				}
				status := "unmet"
				if tc.mode == "verified" || calls == 3 && tc.mode == "better" {
					status = "met"
				}
				return message(`{"checks":[{"criterion_id":"AC1","target":"41","comparison":"` + comparison + `","status":"` + status + `","refs":["answer"],"finding":"math","next_action":"calculate","requires_observation":false}],"request_gaps":[]}`), nil
			}
			e.Review(ctx, "fixture", "6*7", plan, &result, respond, func(Event) {}, true, false)
			if calls != tc.calls || result.Response.Text() != tc.want || result.Usage.InputTokens != 5*calls {
				t.Fatalf("calls %d answer %s usage %d", calls, result.Response.Text(), result.Usage.InputTokens)
			}
		})
	}
}
func TestRejectRegression(t *testing.T) {
	a := verification{Checks: []check{{ID: "a", Status: "met"}, {ID: "b", Status: "unmet"}}}
	b := verification{Checks: []check{{ID: "a", Status: "unverifiable", Comparison: "same"}, {ID: "b", Status: "met", Comparison: "better", Refs: []string{"answer"}}}}
	if improved(a, b) {
		t.Fatal("regression")
	}
}

func TestRepairUsesOnlyCitationReader(t *testing.T) {
	ctx, e := CollectEvidence(t.Context())
	e.add(observation{ID: "W1", Kind: "citation", Body: "http://localhost/"})
	r := Result{}
	message := func(value string) responses.Response {
		var out responses.Response
		raw, _ := json.Marshal(value)
		if err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":`+string(raw)+`}]}]}`), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	r.Response = message("draft")
	n := 0
	respond := func(_ context.Context, req responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		n++
		switch n {
		case 2:
			if !slices.Equal(ToolNames(req), []string{"web_fetch"}) {
				t.Fatal(ToolNames(req))
			}
			var out responses.Response
			if err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"function_call","name":"web_fetch","call_id":"fetch","arguments":"{\"ref\":\"W1\",\"focus\":\"\"}"}]}`), &out); err != nil {
				t.Fatal(err)
			}
			return out, nil
		case 3:
			if len(req.Tools) != 0 || !strings.HasPrefix(req.Input[len(req.Input)-1].(responses.FunctionCallOutput).Output, "[R2]") {
				t.Fatal("expected isolated final round")
			}
			return message(`{"patches":[{"criterion_id":"AC1","operation":"replace","original":"draft","replacement":"revision","evidence_refs":["answer"]}]}`), nil
		default:
			comparison := "initial"
			if n == 4 {
				comparison = "same"
			}
			return message(`{"checks":[{"criterion_id":"AC1","target":"draft","comparison":"` + comparison + `","status":"unverifiable","refs":[],"finding":"no source","next_action":"read","requires_observation":true}],"request_gaps":[]}`), nil
		}
	}
	e.Review(ctx, "fixture", "read", ExecutionPlan{AcceptanceCriteria: []AcceptanceCriterion{{ID: "AC1"}}}, &r, respond, func(Event) {}, true, true)
	if n != 4 || r.Response.Text() != "draft" || len(e.records) != 2 || e.records[1].Success || e.records[1].Parent != "W1" || e.records[1].Phase != "repair" || e.records[1].CallID != "fetch" {
		t.Fatal(n, e.records)
	}
}

func TestVerificationAndRepairWindows(t *testing.T) {
	for _, tc := range []struct{ left, verify, repair time.Duration }{
		{150, 45, 45}, {58, 45, 31}, {47, 45, 20}, {46, 44, 19},
		{35, 33, 8}, {34, 32, 7}, {30, 28, 3}, {27, 25, 0}, {5, 3, 0}, {1, 0, 0},
	} {
		left := tc.left * time.Second
		if got := stageWindow(left, verificationLimit, responseReserve); got != tc.verify*time.Second {
			t.Errorf("remaining %s verification %s", left, got)
		}
		if got := stageWindow(left, repairLimit, reverificationReserve+responseReserve); got != tc.repair*time.Second {
			t.Errorf("remaining %s repair %s", left, got)
		}
	}
}
