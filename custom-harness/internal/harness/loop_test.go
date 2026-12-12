package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"custom-harness/internal/responses"
)

func TestRunSendsToolResultsAfterOriginalOutputItems(t *testing.T) {
	workspace, err := os.OpenRoot("../../testdata/workspace")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()

	const reasoning = `{"type":"reasoning","id":"rs_test","encrypted_content":"opaque","summary":[]}`
	const read = `{"type":"function_call","id":"fc_test","status":"completed","call_id":"call_read","name":"read_file","arguments":"{\"path\":\"fixture.txt\"}"}`
	const escape = `{"type":"function_call","call_id":"call_escape","name":"read_file","arguments":"{\"path\":\"../outside.txt\"}"}`
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input   []json.RawMessage        `json:"input"`
			Tools   []responses.FunctionTool `json:"tools"`
			Include []string                 `json:"include"`
			Store   bool                     `json:"store"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(body.Tools) != 1 || body.Tools[0].Type != "function" || body.Tools[0].Name != "read_file" ||
			!body.Tools[0].Strict || len(body.Include) != 1 || body.Include[0] != "reasoning.encrypted_content" || body.Store {
			t.Error("missing read tool or stateless reasoning configuration")
		}
		switch requests.Add(1) {
		case 1:
			if len(body.Input) != 1 || bytes.Contains(body.Input[0], []byte("staging-lab")) {
				t.Error("the first request must only provide the user's prompt")
			}
			fmt.Fprintf(w, `{"status":"completed","output":[%s,%s,%s],"usage":{"input_tokens":10,"output_tokens":4,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3},"output_tokens_details":{"reasoning_tokens":1}}}`, reasoning, read, escape)
		case 2:
			if len(body.Input) != 6 {
				t.Errorf("second request has %d input items, want 6", len(body.Input))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for i, original := range []string{reasoning, read, escape} {
				if string(body.Input[i+1]) != original {
					t.Errorf("output item %d was not replayed intact: %s", i, body.Input[i+1])
				}
			}
			checkToolOutput(t, body.Input[4], "call_read", "text", "deployment_env=staging-lab\n")
			checkToolOutput(t, body.Input[5], "call_escape", "error", "path must be relative and stay within the workspace")
			fmt.Fprintln(w, `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"staging-lab"}]}],"usage":{"input_tokens":20,"output_tokens":8,"input_tokens_details":{"cached_tokens":5,"cache_write_tokens":7},"output_tokens_details":{"reasoning_tokens":2}}}`)
		default:
			t.Error("unexpected model follow-up")
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	request := responses.NewTextRequest("example-model", "", "What environment does fixture.txt use?")
	functions := []Function{ReadFile(workspace)}
	ConfigureFunctions(&request, functions)
	respond := func(ctx context.Context, request responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		return responses.Create(ctx, server.Client(), server.URL, "test-key", request)
	}
	var events []Event
	result, err := Run(context.Background(), request, respond, functions, func(event Event) { events = append(events, event) })
	if err != nil {
		t.Fatal(err)
	}
	if result.Response.Text() != "staging-lab" || requests.Load() != 2 {
		t.Fatalf("got %q after %d requests", result.Response.Text(), requests.Load())
	}
	if len(result.ToolCalls) != 2 || result.ToolCalls[0].Status != "completed" || result.ToolCalls[1].Status != "failed" {
		t.Fatalf("unexpected tool results: %v", result.ToolCalls)
	}
	usage := result.Usage
	if !result.HasUsage || usage.InputTokens != 30 || usage.OutputTokens != 12 ||
		usage.InputTokensDetails.CachedTokens != 7 || usage.InputTokensDetails.CacheWriteTokens != 10 ||
		usage.OutputTokensDetails.ReasoningTokens != 3 {
		t.Fatalf("usage was not added across model requests: %+v", usage)
	}
	if events[0].Type != "run.started" || events[len(events)-1].Type != "run.finished" ||
		events[len(events)-1].Status != "completed" {
		t.Fatalf("unexpected run events: %v", events)
	}
	for i, event := range events {
		if event.Seq != i+1 || event.RunID == "" || event.RunID != events[0].RunID {
			t.Fatalf("event out of order or misidentified: %+v", event)
		}
	}
}

func checkToolOutput(t *testing.T, raw json.RawMessage, id, field, want string) {
	t.Helper()
	var output responses.FunctionCallOutput
	if err := json.Unmarshal(raw, &output); err != nil {
		t.Errorf("decode tool result: %v", err)
		return
	}
	if output.Type != "function_call_output" || output.CallID != id {
		t.Errorf("tool result didn't match call %q: %s", id, raw)
	}
	var data map[string]string
	if err := json.Unmarshal([]byte(output.Output), &data); err != nil || data[field] != want {
		t.Errorf("tool result for %q: got %q, want %q", id, output.Output, want)
	}
}

func TestRunStopsBeforeExecutingCallBeyondRequestBudget(t *testing.T) {
	workspace, err := os.OpenRoot("../../testdata/workspace")
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()

	rounds := 0
	respond := func(context.Context, responses.Request, func(responses.StreamEvent)) (responses.Response, error) {
		rounds++
		body := fmt.Sprintf(`{"status":"completed","output":[{"type":"function_call","call_id":"call_%d","name":"read_file","arguments":"{\"path\":\"fixture.txt\"}"}]}`, rounds)
		var response responses.Response
		err := json.Unmarshal([]byte(body), &response)
		return response, err
	}
	result, err := Run(context.Background(), responses.Request{}, respond, []Function{ReadFile(workspace)}, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "model request limit reached") {
		t.Fatalf("expected request limit error, got %v", err)
	}
	if rounds != maxModelRequests || len(result.ToolCalls) != maxModelRequests-1 {
		t.Fatalf("budget was not applied before executing tools on round %d: %v", rounds, result.ToolCalls)
	}
}

func TestRunCancelsToolWithoutSendingAnotherRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	function := Function{
		Definition: responses.FunctionTool{Name: "cancel_here"},
		Call: func(ctx context.Context, _ string) (string, error) {
			cancel()
			return "", ctx.Err()
		},
	}
	rounds := 0
	respond := func(context.Context, responses.Request, func(responses.StreamEvent)) (responses.Response, error) {
		rounds++
		var response responses.Response
		err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"function_call","name":"cancel_here","call_id":"call_cancel","arguments":"{}"}]}`), &response)
		return response, err
	}
	var terminal Event
	_, err := Run(ctx, responses.Request{}, respond, []Function{function}, func(event Event) { terminal = event })
	if !errors.Is(err, context.Canceled) || rounds != 1 || terminal.Type != "run.finished" || terminal.Status != "cancelled" {
		t.Fatalf("cancellation did not stop the run: %v, %d model requests, %+v", err, rounds, terminal)
	}
}

func TestRunRecordsStreamedSearchOnce(t *testing.T) {
	respond := func(_ context.Context, _ responses.Request, emit func(responses.StreamEvent)) (responses.Response, error) {
		var response responses.Response
		if err := json.Unmarshal([]byte(`{"status":"completed","output":[{"type":"web_search_call","id":"ws_search","action":{"type":"search","queries":["one","two"]}},{"type":"web_search_call","id":"ws_open","action":{"type":"open_page"}}]}`), &response); err != nil {
			return response, err
		}
		emit(responses.StreamEvent{Type: "response.output_item.done", Item: &response.Output[0]})
		return response, nil
	}
	var actions []string
	result, err := Run(context.Background(), responses.Request{}, respond, nil, func(event Event) {
		if event.Type == "web_search.action" {
			actions = append(actions, event.Action)
		}
	})
	if err != nil || strings.Join(result.WebSearches, " ") != "one two" {
		t.Fatalf("unexpected search results: %v, %v", result.WebSearches, err)
	}
	if got := strings.Join(actions, " "); got != "search open_page" {
		t.Fatalf("unexpected actions: %v", actions)
	}
}
