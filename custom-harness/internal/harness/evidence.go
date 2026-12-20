package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

const maxEntries = 256

type record struct {
	body      string
	truncated bool
}

type executionLogKey struct{}

// Keep only successful tool results and the set of observed source URLs.
// Search metadata cannot consume the capacity reserved for tool results.
type executionLog struct {
	results       map[string]record
	sources       map[string]bool
	retained      int
	secrets       []string
	reader, fetch Function
	needsReader   bool
}

func WithExecutionLog(ctx context.Context, secrets ...string) context.Context {
	log := &executionLog{results: make(map[string]record), sources: make(map[string]bool), secrets: secrets}
	return context.WithValue(ctx, executionLogKey{}, log)
}

func logFrom(ctx context.Context) *executionLog {
	log, _ := ctx.Value(executionLogKey{}).(*executionLog)
	return log
}

func (e *executionLog) toolOutput(seq int, output string, err error) string {
	if e == nil {
		return output
	}
	large := len(output) > telemetry.MaxPayloadBytes
	if err != nil || len(e.results) >= maxEntries || e.retained >= maxLogBytes {
		if !large {
			return output
		}
		preview, _ := telemetry.MaskPayloadLimit(output, excerptBytes, e.secrets...)
		return "Partial tool output (not retained; omitted content unknown):\n" + preview
	}
	body, cut := telemetry.MaskPayloadLimit(output, min(maxRecordBytes, maxLogBytes-e.retained), e.secrets...)
	if len(body) == 0 {
		if large {
			return "Tool output omitted (no retained bytes)."
		}
		return output
	}
	id := fmt.Sprintf("S%d", seq)
	e.results[id] = record{body: body, truncated: cut}
	e.retained += len(body)
	if !large {
		return "[" + id + "]\n" + output
	}
	preview, _ := excerpt(body, 0)
	e.needsReader = true
	return fmt.Sprintf("[%s] Preview of %d retained bytes (storage truncated: %t). Use evidence_read for retained content only.\n%s", id, len(body), cut, preview)
}

func (e *executionLog) web(item responses.OutputItem) {
	if e == nil || len(e.sources) >= maxEntries {
		return
	}
	add := func(url string) {
		if url != "" && len(url) <= 2048 && len(e.sources) < maxEntries && !e.sources[url] && !strings.Contains(url, "[REDACTED]") && telemetry.MaskText(url, e.secrets...) == url {
			e.sources[url] = true
		}
	}
	switch item.Type {
	case "web_search_call":
		if item.Status == "completed" && item.Action != nil {
			for _, src := range item.Action.Sources {
				add(src.URL)
			}
		}
	case "message":
		for _, part := range item.Content {
			for _, a := range part.Annotations {
				add(a.URL)
			}
		}
	}
}

// Register optional readers on the next model round, including after MCP refresh.
// Keep the same closures so refreshing tools cannot reset per-job limits.
func (e *executionLog) enableReaders(req *responses.Request, registry map[string]Function) {
	if e == nil {
		return
	}
	install := func(f Function) {
		name := f.Definition.Name
		if _, exists := registry[name]; exists {
			return
		}
		registry[name] = f
		req.Tools = append(req.Tools, f.Definition)
		if !slices.Contains(req.Include, "reasoning.encrypted_content") {
			req.Include = append(req.Include, "reasoning.encrypted_content")
		}
	}
	if e.needsReader {
		if e.reader.Call == nil {
			e.reader = e.historyReader()
		}
		install(e.reader)
	}
	for _, tool := range req.Tools {
		if web, ok := tool.(responses.WebSearchTool); ok && web.ExternalWebAccess {
			if e.fetch.Call == nil {
				e.fetch = e.webFetch()
			}
			install(e.fetch)
			if !slices.Contains(req.Include, "web_search_call.action.sources") {
				req.Include = append(req.Include, "web_search_call.action.sources")
			}
			break
		}
	}
}
