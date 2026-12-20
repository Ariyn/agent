package harness

import (
	"encoding/json"
	"slices"
	"strings"
)

const patchFormat = `{
 "type":"json_schema","name":"answer_patches","strict":true,
 "schema":{"type":"object","additionalProperties":false,"required":["patches"],
 "properties":{"patches":{"type":"array","items":{
 "type":"object","additionalProperties":false,
 "required":["criterion_id","operation","original","replacement","evidence_refs"],
 "properties":{
 "criterion_id":{"type":"string"},"operation":{"type":"string","enum":["replace","insert_after"]},
 "original":{"type":"string"},"replacement":{"type":"string"},
 "evidence_refs":{"type":"array","items":{"type":"string"}}
 }}}}}}`

type answerPatch struct {
	ID          string   `json:"criterion_id"`
	Operation   string   `json:"operation"`
	Original    string   `json:"original"`
	Replacement string   `json:"replacement"`
	Refs        []string `json:"evidence_refs"`
}

type patchFailure struct {
	reason   string
	position int
}

func (f *patchFailure) Error() string { return "patch: " + f.reason }

// Resolve every anchor against the same immutable draft before writing anything.
func applyPatches(answer, text string, report verification, records []observation) (string, error) {
	var batch struct {
		Patches []answerPatch `json:"patches"`
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if len(text) > 64<<10 || !json.Valid([]byte(text)) || dec.Decode(&batch) != nil || batch.Patches == nil || len(batch.Patches) > 16 {
		return "", &patchFailure{reason: "invalid_batch"}
	}
	// A criterion can affect multiple passages. Target is a hint for the model only.
	eligible := map[string]bool{}
	for _, c := range report.Checks {
		if c.Status == "unmet" || c.Status == "unverifiable" {
			eligible[c.ID] = true
		}
	}
	if len(report.Gaps) > 0 {
		eligible["request_gap"] = true
	}
	refs := map[string]bool{"request": true, "answer": true}
	for _, o := range records {
		refs[o.ID] = true
	}
	type edit struct {
		start, end int
		position   int
		value      string
	}
	edits := make([]edit, 0, len(batch.Patches))
	for i, p := range batch.Patches {
		fail := func(reason string) (string, error) { return "", &patchFailure{reason: reason, position: i + 1} }
		if !eligible[p.ID] {
			return fail("ineligible_criterion")
		}
		if strings.TrimSpace(p.Original) == "" || strings.TrimSpace(p.Replacement) == "" || len(p.Refs) == 0 || len(p.Original) > 2048 || len(p.Replacement) > 4096 {
			return fail("invalid_edit")
		}
		for _, id := range p.Refs {
			if !refs[id] {
				return fail("unknown_ref")
			}
		}
		start := strings.Index(answer, p.Original)
		if start < 0 {
			return fail("anchor_not_found")
		}
		if strings.Contains(answer[start+1:], p.Original) {
			return fail("ambiguous_anchor")
		}
		if p.Original == answer && len(answer) > 256 && p.Operation == "replace" {
			return fail("full_replacement")
		}
		value := p.Replacement
		switch p.Operation {
		case "replace":
		case "insert_after":
			value = p.Original + value
		default:
			return fail("invalid_operation")
		}
		edits = append(edits, edit{start: start, end: start + len(p.Original), position: i + 1, value: value})
	}
	slices.SortFunc(edits, func(a, b edit) int { return a.start - b.start })
	var out strings.Builder
	pos := 0
	for _, edit := range edits {
		if edit.start < pos {
			return "", &patchFailure{reason: "overlapping_edits", position: edit.position}
		}
		out.WriteString(answer[pos:edit.start])
		out.WriteString(edit.value)
		pos = edit.end
	}
	out.WriteString(answer[pos:])
	revised := out.String()
	if strings.TrimSpace(revised) != revised || !sameJSONShape(answer, revised) {
		return "", &patchFailure{reason: "invalid_result_format"}
	}
	return revised, nil
}

// Preserve JSON containers, existing keys and scalar types. The verifier
// still checks user-specific format requirements and semantic constraints.
func sameJSONShape(before, after string) bool {
	var a, b any
	decode := func(s string, v *any) bool {
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		return json.Valid([]byte(s)) && d.Decode(v) == nil
	}
	if !decode(before, &a) {
		return true
	}
	if !decode(after, &b) {
		return false
	}
	return compatibleJSON(a, b)
}

func compatibleJSON(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok {
			return false
		}
		for key, v := range x {
			if w, ok := y[key]; !ok || !compatibleJSON(v, w) {
				return false
			}
		}
	case []any:
		y, ok := b.([]any)
		if !ok || len(y) < len(x) {
			return false
		}
		for i, v := range x {
			if !compatibleJSON(v, y[i]) {
				return false
			}
		}
	case json.Number:
		_, ok := b.(json.Number)
		return ok
	case string:
		_, ok := b.(string)
		return ok
	case bool:
		_, ok := b.(bool)
		return ok
	default:
		return b == nil
	}
	return true
}
