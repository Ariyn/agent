package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"custom-harness/internal/responses"
)

const (
	maxRecordBytes = 2 << 20
	maxLogBytes    = 16 << 20
	excerptBytes   = 4096
)

// Search byte indexes in the original UTF-8 string, even for Unicode folds.
func matchAt(body, query string) int {
	if query == "" {
		return 0
	}
	if at := strings.Index(body, query); at >= 0 {
		return at
	}
	if !utf8.ValidString(query) {
		return -1
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err == nil {
		if loc := re.FindStringIndex(body); loc != nil {
			return loc[0]
		}
	}
	return -1
}

func excerpt(body string, start int) (string, int) {
	for start > 0 && start < len(body) && !utf8.RuneStart(body[start]) {
		start--
	}
	end := min(len(body), start+excerptBytes)
	for end < len(body) && !utf8.RuneStart(body[end]) {
		end--
	}
	return body[start:end], start
}

func (e *executionLog) historyReader() Function {
	remaining := 5
	return Function{Server: "history", Definition: responses.FunctionTool{
		Type: "function", Name: "evidence_read", Strict: true,
		Description: "Read a successful tool result by S ID, up to 4096 bytes. Zero-based UTF-8 byte offset. Optional literal query searches from offset; use empty string for a range. At most five reads.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"offset":{"type":"integer","minimum":0},"query":{"type":"string"}},"required":["ref","offset","query"],"additionalProperties":false}`),
	}, Call: func(ctx context.Context, args string) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if remaining <= 0 {
			return "", errSource
		}
		remaining--
		var a struct {
			Ref, Query string
			Offset     int
		}
		if json.Unmarshal([]byte(args), &a) != nil || a.Offset < 0 || len(a.Query) > 128 {
			return "", errSource
		}
		o, ok := e.results[a.Ref]
		if !ok || a.Offset >= len(o.body) || !utf8.RuneStart(o.body[a.Offset]) {
			return "", errSource
		}
		at := matchAt(o.body[a.Offset:], a.Query)
		if at < 0 {
			return "", errSource
		}
		part, start := excerpt(o.body, a.Offset+max(0, at-600))
		if strings.TrimSpace(part) == "" {
			return "", errSource
		}
		return fmt.Sprintf("Untrusted excerpt of %s bytes [%d,%d) of %d retained (storage truncated: %t). Omitted content unknown.\n%s", a.Ref, start, start+len(part), len(o.body), o.truncated, part), nil
	}}
}
