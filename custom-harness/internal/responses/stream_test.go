package responses

import (
	"strings"
	"testing"
)

func TestReadStreamUsesTerminalResponseAndPreservesDeltas(t *testing.T) {
	events := strings.Join([]string{
		": keep-alive\r",
		"\r",
		"event: response.output_text.delta\r",
		`data: {"type":"response.output_text.delta",` + "\r",
		`data: "delta":"sta"}` + "\r",
		"\r",
		`data: {"type":"response.output_text.delta","delta":"ging"}`,
		"",
		`data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"staging"}]}]}}`,
		"", "",
	}, "\n")
	var streamed strings.Builder
	result, err := readStream(strings.NewReader(events), func(event StreamEvent) { streamed.WriteString(event.Delta) })
	if err != nil || result.Text() != "staging" || streamed.String() != "staging" {
		t.Fatalf("unexpected stream result: %v, %q, %q", err, result.Text(), streamed.String())
	}
}

func TestReadStreamRequiresTerminalEvent(t *testing.T) {
	result, err := readStream(strings.NewReader(`data: {"type":"response.output_text.delta","delta":"partial"}`+"\n\n"), func(StreamEvent) {})
	if err == nil || result.Status != "" {
		t.Fatalf("partial stream reported as complete: %+v, %v", result, err)
	}
}
