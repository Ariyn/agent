package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"custom-harness/internal/responses"
)

func TestEvidenceLoop(t *testing.T) {
	ctx := WithExecutionLog(t.Context(), "sensitive")
	e := logFrom(ctx)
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
			raw = `{"status":"completed","output":[{"type":"web_search_call","id":"web","status":"completed","action":{"sources":[{"url":"https://example.org"},{"url":"https://example.org/sensitive"},{"url":"https://example.org/page"}]}},{"type":"message","content":[{"type":"output_text","text":"42","annotations":[{"url":"https://example.org"}]}]}]}`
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
	if err != nil || calls != 2 || result.Response.Text() != "42" || len(e.results) != 1 || !strings.Contains(e.results["S2"].body, "[REDACTED]") || len(e.sources) != 2 || !e.sources["https://example.org"] || !e.sources["https://example.org/page"] {
		t.Fatal(err, calls, e.results, e.sources)
	}
}

func TestSingleLoopReadsHistoryWithoutRepeatingTool(t *testing.T) {
	ctx := WithExecutionLog(t.Context())
	calls, reads := 0, 0
	fn := Function{Definition: responses.FunctionTool{Type: "function", Name: "read"}, Call: func(context.Context, string) (string, error) {
		reads++
		return strings.Repeat("x", 18000) + " PASS", nil
	}}
	req := responses.NewTextRequest("fixture", "", "check")
	ConfigureFunctions(&req, []Function{fn})
	respond := func(_ context.Context, r responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		calls++
		var raw string
		switch calls {
		case 1:
			if len(r.Tools) != 1 {
				t.Fatal(ToolNames(r))
			}
			raw = `{"status":"completed","output":[{"type":"function_call","name":"read","call_id":"first","arguments":"{}"}]}`
		case 2:
			output := r.Input[len(r.Input)-1].(responses.FunctionCallOutput).Output
			if !strings.Contains(output, "[S2]") || strings.Contains(output, "PASS") || len(r.Tools) != 2 {
				t.Fatal("missing preview or reader")
			}
			raw = `{"status":"completed","output":[{"type":"function_call","name":"evidence_read","call_id":"second","arguments":"{\"ref\":\"S2\",\"offset\":0,\"query\":\"PASS\"}"}]}`
		case 3:
			output := r.Input[len(r.Input)-1].(responses.FunctionCallOutput).Output
			if !strings.Contains(output, "PASS") || len(r.Tools) != 2 {
				t.Fatal(output)
			}
			raw = `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`
		default:
			t.Fatal("unrequested model call")
		}
		var out responses.Response
		err := json.Unmarshal([]byte(raw), &out)
		return out, err
	}
	result, err := Run(ctx, req, respond, []Function{fn}, func(Event) {})
	if err != nil || reads != 1 || calls != 3 || result.Response.Text() != "done" {
		t.Fatal(err, reads, calls)
	}
}

func TestReadersRequireCapabilities(t *testing.T) {
	e := logFrom(WithExecutionLog(t.Context()))
	registry := map[string]Function{}
	req := responses.NewTextRequest("fixture", "", "OK")
	e.enableReaders(&req, registry)
	if len(req.Tools) != 0 {
		t.Fatal(ToolNames(req))
	}
	req.Tools = []any{responses.WebSearchTool{Type: "web_search"}}
	e.enableReaders(&req, registry)
	if len(registry) != 0 {
		t.Fatal("indexed search exposed network reader")
	}
	req.Tools = []any{responses.WebSearchTool{Type: "web_search", ExternalWebAccess: true}}
	e.enableReaders(&req, registry)
	if len(registry) != 1 || registry["web_fetch"].Call == nil {
		t.Fatal(ToolNames(req))
	}
	if _, err := registry["web_fetch"].Call(t.Context(), `{"ref":"https://not-observed.invalid","focus":""}`); err == nil {
		t.Fatal("accepted unobserved source")
	}
}
