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
	Step      int       `json:"step"`
	Round     int       `json:"round"`
	Phase     string    `json:"phase"`
	CallID    string    `json:"call_id,omitempty"`
	Input     string    `json:"input_hint,omitempty"`
	Parent    string    `json:"parent_ref,omitempty"`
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
	executionLog
}

// One append-only, masked log per job. Never retain full model requests,
// reasoning, or raw tool arguments. Snapshots can be rebuilt without replay.
type executionLog struct {
	records  []observation
	seen     map[string]bool
	overflow bool
	webCount int
	secrets  []string
}

func CollectEvidence(ctx context.Context, secrets ...string) (context.Context, *Evidence) {
	e := &Evidence{executionLog: executionLog{seen: map[string]bool{}, secrets: secrets}}
	return context.WithValue(ctx, evidenceKey{}, e), e
}
func evidenceFrom(ctx context.Context) *Evidence {
	e, _ := ctx.Value(evidenceKey{}).(*Evidence)
	return e
}
func (e *executionLog) add(o observation) {
	if len(e.records) >= 256 {
		e.overflow = true
		return
	}
	o.At = time.Now().UTC()
	o.Body, o.Truncated = telemetry.MaskPayload(o.Body, e.secrets...)
	o.Source = e.metadata(o.Source)
	o.CallID = e.metadata(o.CallID)
	e.records = append(e.records, o)
}
func (e *executionLog) metadata(value string) string {
	if len(value) > 256 {
		return ""
	}
	return telemetry.MaskText(value, e.secrets...)
}

func (e *Evidence) origin(s Step) observation {
	phase := "executor"
	if len(e.attempts) > 0 {
		phase = "repair"
	}
	return observation{Step: s.Seq, Round: s.Round, Phase: phase, CallID: s.CallID}
}

// A tool input identifies what was attempted. Only output is an observation.
func (e *Evidence) recordTool(s Step, args, output string, err error) string {
	if e == nil {
		return ""
	}
	o := e.origin(s)
	prefix := "S"
	if o.Phase == "repair" {
		prefix = "R"
	}
	o.ID = fmt.Sprintf("%s%d", prefix, s.Seq)
	o.Kind, o.Source, o.Success, o.Body = "tool", s.Tool, err == nil, output
	var input struct {
		Path string `json:"path,omitempty"`
		Ref  string `json:"ref,omitempty"`
	}
	if json.Unmarshal([]byte(args), &input) == nil {
		if s.Server == "web" && s.Tool == "web_fetch" {
			for _, prior := range e.records {
				if prior.Kind == "citation" && prior.ID == input.Ref {
					o.Parent = prior.ID
					break
				}
			}
		}
		if s.Server == "workspace" && s.Tool == "read_file" && input.Path != "" && len(input.Path) <= 256 {
			o.Input = telemetry.MaskText(input.Path, e.secrets...)
		}
	}
	e.add(o)
	return o.ID
}

func (e *Evidence) web(s Step, item responses.OutputItem) {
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
		o := e.origin(s)
		o.CallID = item.ID
		o.ID = fmt.Sprintf("W%d", e.webCount)
		o.Kind, o.Source, o.Success, o.Body = kind, "web_search", item.Status == "completed", body
		e.add(o)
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
func (e *executionLog) snapshot(answer string) []observation {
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
	for priority := 0; priority < 6; priority++ {
		for i, o := range e.records {
			p := 5
			if cited(o) {
				p = 0
			} else if o.Kind == "tool" && o.Phase == "repair" {
				p = 1
			} else if o.Kind == "tool" && sources[o.Source] {
				p = 2
			} else if o.Kind == "tool" {
				p = 3
			} else if o.Kind == "citation" {
				p = 4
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
