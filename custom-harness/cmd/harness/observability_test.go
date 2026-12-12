package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"custom-harness/internal/harness"
	"custom-harness/internal/httpapi"
	"custom-harness/internal/telemetry"

	logexport "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	metricexport "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	traceexport "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	logpb "go.opentelemetry.io/proto/otlp/logs/v1"
	metricpb "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

func TestJobTelemetryThroughHTTP(t *testing.T) {
	for _, rate := range []string{"100", "0"} {
		t.Run("sample_"+rate, func(t *testing.T) {
			const secret = "fixture-config-secret"
			const inboundTrace = "11111111111111111111111111111111"
			capture, observer := startOTLP(t, rate, secret)
			inventory := startEchoMCP(t)
			config := runConfig{model: "fixture", apiKey: "test", stream: true, webSearchMode: "disabled", toolsPath: emptyToolsFile(t), manageTools: true}
			round := 0
			config.client = &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
				_ = r.Body.Close()
				round++
				var items []map[string]any
				var prefix string
				switch round {
				case 1:
					items = modelCalls(t, mcpAddName, "add", map[string]any{
						"server":     "inventory",
						"connection": map[string]string{"transport": "streamable_http", "url": inventory},
						"tools":      []map[string]string{{"name": "lookup_stock", "tool": "echo"}},
					})
				case 2:
					items = modelCalls(t, "lookup_stock", "lookup", map[string]string{"text": secret})
				case 3:
					items = modelCalls(t, mcpRemoveName, "remove", map[string]string{"server": "inventory"})
				case 4:
					items = modelAnswer("answer " + secret)
					prefix = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"answer " + secret + "\"}\n\n"
				default:
					t.Fatal("unexpected extra model round")
				}
				terminal, err := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{
					"id": "resp_fixture", "status": "completed", "output": items,
					"usage": map[string]any{"input_tokens": 10, "output_tokens": 4, "input_tokens_details": map[string]int{"cached_tokens": 3}},
				}})
				if err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"req_fixture"}},
					Body: io.NopCloser(strings.NewReader(prefix + "data: " + string(terminal) + "\n\n"))}, nil
			})}
			var events []harness.Event
			handler := observedFixture(t, observer, config, time.Second*5, func(event harness.Event) { events = append(events, event) })
			response := runFixture(handler, secret, "00-"+inboundTrace+"-2222222222222222-00")
			jobID := response.Header().Get("X-Job-ID")
			if response.Code != 200 || jobID == "" || !strings.Contains(response.Body.String(), "answer "+secret) {
				t.Fatalf("unexpected HTTP response: %d %s", response.Code, response.Body.String())
			}
			for _, event := range events {
				if event.RunID != jobID {
					t.Fatalf("legacy event ID %q differs from X-Job-ID %q", event.RunID, jobID)
				}
			}
			if err := observer.Close(); err != nil {
				t.Fatal(err)
			}
			if capture.sum("harness.job.finished") != 1 || capture.sum("harness.model.tokens") != 56 || capture.sum("harness.model.cached_input_tokens") != 12 {
				t.Fatalf("missing unsampled counts: %v", capture.metrics)
			}
			if rate == "0" {
				if len(capture.logs) != 0 || len(capture.spans) != 0 {
					t.Fatal("an unselected job exported logs or spans")
				}
				return
			}
			root := capture.root(t, jobID)
			if len(root.Links) != 1 || hex.EncodeToString(root.Links[0].TraceId) != inboundTrace || hex.EncodeToString(root.TraceId) == inboundTrace {
				t.Fatal("the job must start its own trace linked to the incoming trace")
			}
			var names []string
			for _, record := range capture.logs {
				if field(record.Attributes, "job_id") != jobID || !slices.Equal(record.TraceId, root.TraceId) || len(record.SpanId) != 8 {
					t.Fatal("a log is missing job-to-span correlation")
				}
				if strings.Contains(record.String(), secret) {
					t.Fatal("a log exported the configured secret")
				}
				names = append(names, field(record.Attributes, "event"))
			}
			for _, name := range []string{"run.started", "prepare.started", "mcp.connect.finished", "mcp.list_tools.finished", "model.first_text", "tool.finished", "tools.refreshed", "cleanup.finished", "run.finished"} {
				if !slices.Contains(names, name) {
					t.Fatalf("missing %q from %v", name, names)
				}
			}
			for _, span := range capture.spans {
				if strings.Contains(span.String(), secret) || !slices.Equal(span.TraceId, root.TraceId) {
					t.Fatal("a span exported the secret or lost correlation")
				}
			}
		})
	}
}

func TestJobTelemetryDistinguishesTimeoutStages(t *testing.T) {
	capture, observer := startOTLP(t, "100")
	stages := make(map[string]string)
	for _, stage := range []string{"model", "mcp_prepare"} {
		config := runConfig{model: "fixture", webSearchMode: "disabled", tools: toolConfig{Tools: []toolDeclaration{}}}
		config.client = &http.Client{Transport: modelTransport(func(r *http.Request) (*http.Response, error) {
			_ = r.Body.Close()
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		if stage == "mcp_prepare" {
			mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				select {
				case <-r.Context().Done():
				case <-time.After(time.Second):
				}
			}))
			t.Cleanup(mcp.Close)
			config.tools.Servers = map[string]mcpServerConfig{"slow": {Transport: "streamable_http", URL: mcp.URL}}
			config.tools.Tools = append(config.tools.Tools, toolDeclaration{Name: "slow", Kind: "mcp", Server: "slow", Tool: "echo"})
		}
		response := runFixture(observedFixture(t, observer, config, 60*time.Millisecond, func(harness.Event) {}), "timeout check", "")
		if response.Code != 504 || response.Header().Get("X-Job-ID") == "" {
			t.Fatalf("%s returned %d without expected attribution: %s", stage, response.Code, response.Body.String())
		}
		stages[response.Header().Get("X-Job-ID")] = stage
	}
	if err := observer.Close(); err != nil {
		t.Fatal(err)
	}
	for jobID, stage := range stages {
		root := capture.root(t, jobID)
		if field(root.Attributes, "stage") != stage || field(root.Attributes, "outcome") != "timeout" {
			t.Fatalf("expected timeout in %s: %v", stage, root.Attributes)
		}
		var terminal bool
		for _, record := range capture.logs {
			attrs := record.Attributes
			if field(attrs, "job_id") == jobID && field(attrs, "event") == "run.finished" {
				terminal = field(attrs, "stage") == stage && field(attrs, "reason") == "deadline_exceeded"
			}
		}
		if !terminal {
			t.Fatalf("missing terminal log for %s timeout", stage)
		}
	}
	if capture.sum("harness.job.stopped") != 2 {
		t.Fatal("both timed-out jobs must appear in the stop counter")
	}
}

func TestOTLPRejectionDoesNotFailAJob(t *testing.T) {
	var exports atomic.Int64
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exports.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer collector.Close()
	observer, err := telemetry.New(t.Context(), collector.URL, "test", "100")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := httpapi.NewObservedHandler(t.Context(), "fixture-token", time.Second, func(context.Context, string) (httpapi.Result, error) {
		return httpapi.Result{Response: "ok"}, nil
	}, observer)
	if err != nil {
		t.Fatal(err)
	}
	response := runFixture(handler, "test", "")
	if response.Code != 200 || response.Header().Get("X-Job-ID") == "" {
		t.Fatalf("collector rejection changed the job response: %s", response.Body.String())
	}
	_ = observer.Close()
	if exports.Load() < 3 {
		t.Fatal("logs, traces and metrics must all attempt export despite backend rejection")
	}
}

func observedFixture(t *testing.T, observer *telemetry.Provider, config runConfig, timeout time.Duration, emit func(harness.Event)) http.Handler {
	t.Helper()
	handler, err := httpapi.NewObservedHandler(t.Context(), "fixture-token", timeout, func(ctx context.Context, prompt string) (httpapi.Result, error) {
		result, err := config.run(ctx, prompt, emit)
		if err != nil {
			return httpapi.Result{}, err
		}
		return agentResponse(result, config)
	}, observer)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func runFixture(handler http.Handler, prompt, parent string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"prompt": prompt})
	request := httptest.NewRequest(http.MethodPost, "/v1/run", strings.NewReader(string(body)))
	request.Header.Set("Authorization", "Bearer fixture-token")
	request.Header.Set("Content-Type", "application/json")
	if parent != "" {
		request.Header.Set("traceparent", parent)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

type otlpCapture struct {
	mu      sync.Mutex
	logs    []*logpb.LogRecord
	spans   []*tracepb.Span
	metrics []*metricpb.Metric
}

func startOTLP(t *testing.T, rate string, secrets ...string) (*otlpCapture, *telemetry.Provider) {
	t.Helper()
	capture := &otlpCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		capture.mu.Lock()
		defer capture.mu.Unlock()
		if err := capture.ingest(r.URL.Path, data); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	t.Cleanup(server.Close)
	observer, err := telemetry.New(t.Context(), server.URL, "test", rate, secrets...)
	if err != nil {
		t.Fatal(err)
	}
	return capture, observer
}

func (c *otlpCapture) ingest(path string, data []byte) error {
	switch path {
	case "/v1/logs":
		var body logexport.ExportLogsServiceRequest
		if err := proto.Unmarshal(data, &body); err != nil {
			return err
		}
		for _, res := range body.ResourceLogs {
			for _, scope := range res.ScopeLogs {
				c.logs = append(c.logs, scope.LogRecords...)
			}
		}
	case "/v1/traces":
		var body traceexport.ExportTraceServiceRequest
		if err := proto.Unmarshal(data, &body); err != nil {
			return err
		}
		for _, res := range body.ResourceSpans {
			for _, scope := range res.ScopeSpans {
				c.spans = append(c.spans, scope.Spans...)
			}
		}
	case "/v1/metrics":
		var body metricexport.ExportMetricsServiceRequest
		if err := proto.Unmarshal(data, &body); err != nil {
			return err
		}
		for _, res := range body.ResourceMetrics {
			for _, scope := range res.ScopeMetrics {
				c.metrics = append(c.metrics, scope.Metrics...)
			}
		}
	default:
		return fmt.Errorf("unexpected OTLP path %q", path)
	}
	return nil
}

func field(fields []*commonpb.KeyValue, name string) string {
	for _, item := range fields {
		if item.Key == name {
			return item.Value.GetStringValue()
		}
	}
	return ""
}

func (c *otlpCapture) root(t *testing.T, id string) *tracepb.Span {
	t.Helper()
	for _, span := range c.spans {
		if span.Name == "harness.job" && field(span.Attributes, "job_id") == id {
			return span
		}
	}
	t.Fatalf("missing root span for %q", id)
	return nil
}

func (c *otlpCapture) sum(name string) int64 {
	var count int64
	for _, metric := range c.metrics {
		if metric.Name == name {
			for _, point := range metric.GetSum().GetDataPoints() {
				count += point.GetAsInt()
			}
		}
	}
	return count
}
