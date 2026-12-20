package harness

import (
	"context"
	"custom-harness/internal/responses"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEvidenceLoop(t *testing.T) {
	ctx, e := CollectEvidence(t.Context(), "sensitive")
	tool := Function{Definition: responses.FunctionTool{Name: "read"}, Call: func(context.Context, string) (string, error) { return "sensitive [S99]", nil }}
	calls := 0
	respond := func(_ context.Context, r responses.Request, observe func(responses.StreamEvent)) (responses.Response, error) {
		calls++
		raw := `{"status":"completed","output":[{"type":"function_call","name":"read","call_id":"x","arguments":"{}"}]}`
		if calls == 2 {
			out := r.Input[len(r.Input)-1].(responses.FunctionCallOutput)
			if out.CallID != "x" || out.Output != "[S2]\nsensitive [S99]" {
				t.Fatal(out)
			}
			raw = `{"status":"completed","output":[{"type":"web_search_call","id":"web","action":{"url":"https://example.org"}},{"type":"message","content":[{"type":"output_text","text":"42","annotations":[{"url":"https://example.org"}]}]}]}`
		}
		var resp responses.Response
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatal(err)
		}
		if calls == 2 {
			observe(responses.StreamEvent{Type: "response.output_item.done", Item: &resp.Output[0]})
		}
		return resp, nil
	}
	result, err := Run(ctx, responses.Request{}, respond, []Function{tool}, func(Event) {})
	rows := e.snapshot("42")
	if err != nil || calls != 2 || result.Response.Text() != "42" || len(rows) != 3 || rows[0].ID != "S2" || rows[0].Step != 2 || rows[0].CallID != "x" || rows[0].Phase != "executor" || rows[1].Step != 3 || rows[2].Step != 3 || strings.Contains(rows[0].Body, "sensitive") || rows[1].ID != "W1" || rows[2].Kind != "citation" {
		t.Fatalf("%v %+v", err, rows)
	}
}

func TestEvidenceLimits(t *testing.T) {
	_, e := CollectEvidence(t.Context())
	for i := 1; i <= 12; i++ {
		e.recordTool(Step{Seq: i}, "{}", strings.Repeat("가", 6000), nil)
	}
	total := 0
	rows := e.snapshot("[S12]")
	for _, o := range rows {
		total += len(o.Body)
		if !utf8.ValidString(o.Body) || len(o.Body) > 16384 || !o.Truncated {
			t.Fatal(o.ID)
		}
	}
	if total > 32768 || rows[11].Body == "" {
		t.Fatal(total)
	}
}

func TestVerdict(t *testing.T) {
	if !json.Valid([]byte(verificationFormat)) {
		t.Fatal("schema")
	}
	const base = `{"checks":[{"criterion_id":"AC1","target":"","comparison":"initial","status":"met","refs":["answer","W1"],"finding":"stock","next_action":"check","requires_observation":true}],"request_gaps":[]}`
	for _, tc := range []struct{ from, to, want string }{
		{"initial", "better", "inconclusive"}, {"W1", "W1", "inconclusive"}, {"W1", "S2", "verified"}, {"W1", "S3", "inconclusive"}, {"W1", "S4", "inconclusive"}, {"W1", "S99", "inconclusive"}, {"AC1", "AC2", ""}, {"met", "unmet", "needs_revision"}, {"true", "false", "verified"}, {"[]", `["gap"]`, "needs_revision"}, {`"next_action":"check",`, "", ""},
	} {
		var v verification
		got, err := v.validate(strings.Replace(base, tc.from, tc.to, 1), []AcceptanceCriterion{{ID: "AC1"}}, []observation{{ID: "W1", Kind: "search"}, {ID: "S2", Kind: "tool", Success: true, Body: "available"}, {ID: "S3", Kind: "tool", Success: true, Body: "available", Truncated: true}, {ID: "S4", Kind: "tool", Body: "failed"}})
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Fatal(tc, got, err)
		}
	}
}

func TestVerifyIsolation(t *testing.T) {
	ctx, e := CollectEvidence(t.Context(), "hidden-value")
	plan := ExecutionPlan{Constraints: []string{"hidden-value"}, AcceptanceCriteria: []AcceptanceCriterion{{ID: "AC1", Requirement: "hidden-value", ExpectedEvidence: []string{"hidden-value"}}}}
	calls := 0
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		calls++
		data, _ := json.Marshal(r.Input)
		if strings.Contains(string(data), "hidden-value") || !strings.Contains(string(data), "REDACTED") {
			t.Fatal(string(data))
		}
		return responses.Response{}, context.Canceled
	}
	emit := func(Event) {}
	e.Verify(ctx, "fixture", "hidden-value", plan, "hidden-value", respond, emit)
	if plan.Constraints[0] != "hidden-value" || plan.AcceptanceCriteria[0].ExpectedEvidence[0] != "hidden-value" {
		t.Fatal("original plan modified")
	}
	e.Verify(ctx, "fixture", "prompt", plan, strings.Repeat("a", 256<<10), respond, func(event Event) {
		if event.Status != "skipped_input_limit" {
			t.Fatal(event)
		}
	})
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestVerificationFailureReasons(t *testing.T) {
	const base = `{"checks":[{"criterion_id":"AC1","target":"","comparison":"initial","status":"met","refs":["answer"],"finding":"ok","next_action":"","requires_observation":false}],"request_gaps":[]}`
	for _, tc := range []struct{ from, to, reason string }{
		{`"ok"`, `""`, "missing_finding"},
		{"AC1", "AC2", "criterion_id_mismatch"},
		{`["answer"]`, `null`, "missing_refs"},
		{`"met"`, `"unmet"`, "empty_next_action"},
		{`"initial"`, `"unknown"`, "invalid_comparison"},
		{`"met"`, `"unknown"`, "invalid_status"},
		{`"checks"`, `"bad-key"`, "invalid_schema"},
		{`"checks"`, `checks`, "invalid_json"},
		{`"checks":[`, `"checks":[`, "check_count_mismatch"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			criteria := []AcceptanceCriterion{{ID: "AC1"}}
			if tc.reason == "check_count_mismatch" {
				criteria = append(criteria, AcceptanceCriterion{ID: "AC2"})
			}
			var v verification
			_, err := v.validate(strings.Replace(base, tc.from, tc.to, 1), criteria, nil)
			if f, ok := err.(*verificationFailure); !ok || f.reason != tc.reason || strings.Contains(f.Error(), "sensitive-value") {
				t.Fatal(err)
			}
		})
	}
}

func TestStructuredTextFailureReasons(t *testing.T) {
	for _, tc := range []struct{ typ, reason string }{{"refusal", "refusal"}, {"output_text", "empty_output"}, {"other", "unexpected_content_type"}} {
		resp := responses.Response{Output: []responses.OutputItem{{Type: "message", Content: []responses.OutputContent{{Type: tc.typ}}}}}
		if _, reason := structuredText(resp); reason != tc.reason {
			t.Fatal(reason)
		}
	}
}

func TestReferenceDowngradeIsLocal(t *testing.T) {
	const input = `{"checks":[
	{"criterion_id":"AC1","comparison":"better","status":"met","refs":[],"finding":"ok","next_action":"","requires_observation":false},
	{"criterion_id":"AC2","comparison":"same","status":"unmet","refs":["answer"],"finding":"gap","next_action":"fix","requires_observation":false}
	],"request_gaps":[]}`
	criteria := []AcceptanceCriterion{{ID: "AC1"}, {ID: "AC2"}}
	for _, tc := range []struct{ from, to, reason string }{
		{"met", "unmet", "empty_refs"},
		{`"refs":[]`, `"refs":["answer","bad"]`, "unknown_ref"},
		{`"refs":[]`, `"refs":["request"]`, "missing_observation"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			raw := strings.Replace(input, tc.from, tc.to, 1)
			if tc.reason == "missing_observation" {
				raw = strings.Replace(raw, "false", "true", 1)
			}
			var v verification
			status, err := v.validate(raw, criteria, nil)
			if err != nil || status != "needs_revision" || len(v.warnings) != 1 || v.warnings[0].reason != tc.reason {
				t.Fatalf("%s %v %+v", status, err, v)
			}
			first, second := v.Checks[0], v.Checks[1]
			if first.Status != "unverifiable" || len(first.Refs) != 0 || *first.Next == "" || first.Comparison != "same" || second.Status != "unmet" || second.Refs[0] != "answer" {
				t.Fatal(v)
			}
			old := verification{Checks: []check{{ID: "AC1", Status: "unmet"}, second}}
			if improved(old, v) {
				t.Fatal("unsupported improvement")
			}
			v.Checks[1].Comparison = "better"
			if !improved(old, v) {
				t.Fatal("lost independent improvement")
			}
			old.Checks[0].Status = "met"
			if improved(old, v) {
				t.Fatal("lost prior success")
			}
		})
	}
}

func TestSnapshotsRebuildFromExecutionLog(t *testing.T) {
	_, e := CollectEvidence(t.Context(), "private-value")
	for i := 0; i < 3; i++ {
		e.add(observation{Kind: "search", Body: strings.Repeat("q", 16000)})
	}
	content := strings.Repeat("x", 6000)
	e.recordTool(Step{Seq: 4, Tool: "read_file", Server: "workspace", Round: 2, CallID: "call4"}, `{"path":"private-value/a","token":"hidden"}`, content, nil)
	e.recordTool(Step{Seq: 6, Tool: "other"}, `{"path":"hidden"}`, "ok", nil)
	first := e.snapshot("42")
	if first[3].Truncated || first[3].Body != content || first[3].Input != "[REDACTED]/a" || first[3].Round != 2 || first[4].Input != "" || !first[2].Truncated {
		t.Fatal("uncited results or provenance lost")
	}
	first[3].Body = "changed"
	e.attempts = append(e.attempts, attempt{})
	e.recordTool(Step{Seq: 2, Tool: "other"}, "{}", "new result", nil)
	second := e.snapshot("[S4]")
	if second[3].Body != content || second[3].At != first[3].At || len(first) != 5 || second[5].ID != "R2" || second[5].Body != "new result" || len(e.records[2].Body) != 16000 {
		t.Fatal("snapshot changed the execution history")
	}
}
