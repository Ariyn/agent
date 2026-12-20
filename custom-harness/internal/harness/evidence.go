package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"custom-harness/internal/responses"
	"custom-harness/internal/telemetry"
)

const EvidenceInstructions = " When format permits, cite relevant tool result labels like [S2, S4] beside supported facts. Use only labels prefixed by the harness. Cite web sources by URL. Explain missing evidence. Preserve exact output requirements."

type observation struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Source    string    `json:"source"`
	At        time.Time `json:"observed_at"`
	Success   bool      `json:"success"`
	Truncated bool      `json:"truncated"`
	Body      string    `json:"body"`
}
type evidenceKey struct{}
type Evidence struct {
	attempts []attempt
	records  []observation
	seen     map[string]bool
	overflow bool
	webCount int
	secrets  []string
}

func CollectEvidence(ctx context.Context, secrets ...string) (context.Context, *Evidence) {
	e := &Evidence{seen: map[string]bool{}, secrets: secrets}
	return context.WithValue(ctx, evidenceKey{}, e), e
}
func evidenceFrom(ctx context.Context) *Evidence {
	e, _ := ctx.Value(evidenceKey{}).(*Evidence)
	return e
}
func (e *Evidence) add(o observation) {
	if len(e.records) >= 256 {
		e.overflow = true
		return
	}
	o.At = time.Now().UTC()
	body, cut := telemetry.MaskPayload(o.Body, e.secrets...)
	o.Truncated = cut || len(body) > 4096
	o.Body = strings.ToValidUTF8(body[:min(len(body), 4096)], "")
	e.records = append(e.records, o)
}
func (e *Evidence) tool(s Step, output string, err error) string {
	if e == nil {
		return output
	}
	id := fmt.Sprintf("S%d", s.Seq)
	if len(e.attempts) > 0 {
		id = "R" + id[1:]
	}
	e.add(observation{ID: id, Kind: "tool", Source: s.Tool, Success: err == nil, Body: output})
	return "[" + id + "]\n" + output
}
func (e *Evidence) web(item responses.OutputItem) {
	if e == nil || e.overflow || (item.Type != "web_search_call" && item.Type != "message") {
		return
	}
	if item.ID != "" {
		if e.seen[item.ID] {
			return
		}
		e.seen[item.ID] = true
	}
	add := func(kind, body string) {
		e.webCount++
		e.add(observation{ID: fmt.Sprintf("W%d", e.webCount), Kind: kind, Source: "web_search", Success: item.Status == "completed", Body: body})
	}
	if item.Type == "web_search_call" {
		data, _ := json.Marshal(item.Action)
		add("search", string(data))
	}
	for _, part := range item.Content {
		for _, a := range part.Annotations {
			if a.URL != "" {
				add("citation", a.URL)
			}
		}
	}
}

// Keep metadata for omitted records. Allocate body space to cited tools and
// other observations from those tools before unrelated records.
func (e *Evidence) snapshot(answer string) []observation {
	out := make([]observation, len(e.records))
	sources := map[string]bool{}
	cited := func(o observation) bool {
		if o.Kind != "tool" {
			return false
		}
		for rest := answer; ; {
			_, tail, ok := strings.Cut(rest, o.ID)
			if !ok {
				return false
			}
			if tail == "" || tail[0] < '0' || tail[0] > '9' {
				return true
			}
			rest = tail
		}
	}
	for _, o := range e.records {
		if cited(o) {
			sources[o.Source] = true
		}
	}
	remaining := 32 << 10
	for priority := 0; priority < 3; priority++ {
		for i, o := range e.records {
			p := 2
			if cited(o) {
				p = 0
			} else if sources[o.Source] {
				p = 1
			}
			if p != priority {
				continue
			}
			if len(o.Body) > remaining {
				end := remaining
				for end > 0 && !utf8.RuneStart(o.Body[end]) {
					end--
				}
				o.Body = o.Body[:end]
				o.Truncated = true
			}
			remaining -= len(o.Body)
			out[i] = o
		}
	}
	return out
}
