package harness

import (
	"encoding/json"
	"strings"
)

const verificationFormat = `{
"type":"json_schema","name":"verification","strict":true,
"schema":{"type":"object","additionalProperties":false,"required":["checks","request_gaps"],
"properties":{"request_gaps":{"type":"array","items":{"type":"string"}},
"checks":{"type":"array","items":{"type":"object","additionalProperties":false,
"required":["target","comparison","criterion_id","status","refs","finding","next_action","requires_observation"],
"properties":{"target":{"type":"string"},"comparison":{"type":"string","enum":["initial","better","same","worse"]},
"criterion_id":{"type":"string"},"status":{"type":"string","enum":["met","unmet","unverifiable"]},
"refs":{"type":"array","items":{"type":"string"}},"finding":{"type":"string"},"next_action":{"type":"string"},
"requires_observation":{"type":"boolean"}}}}}}}`

type check struct {
	Target     string   `json:"target"`
	Comparison string   `json:"comparison"`
	ID         string   `json:"criterion_id"`
	Status     string   `json:"status"`
	Refs       []string `json:"refs"`
	Finding    string   `json:"finding"`
	Next       *string  `json:"next_action"`
	External   *bool    `json:"requires_observation"`
}
type verification struct {
	warnings []verificationFailure
	Checks   []check  `json:"checks"`
	Gaps     []string `json:"request_gaps"`
}

// Only fixed codes and one-based positions cross the telemetry boundary.
// Never include model text, arbitrary IDs or decoder errors here.
type verificationFailure struct {
	reason string
	check  int
	ref    int
}

func (f *verificationFailure) Error() string { return "verification: " + f.reason }

func (v *verification) validate(text string, criteria []AcceptanceCriterion, records []observation) (string, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if !json.Valid([]byte(text)) {
		return "", &verificationFailure{reason: "invalid_json"}
	}
	if dec.Decode(v) != nil {
		return "", &verificationFailure{reason: "invalid_schema"}
	}
	if !validItems(v.Gaps) {
		return "", &verificationFailure{reason: "invalid_request_gaps"}
	}
	if len(v.Checks) != len(criteria) {
		return "", &verificationFailure{reason: "check_count_mismatch"}
	}
	refs := map[string]observation{"answer": {}, "request": {}}
	for _, o := range records {
		refs[o.ID] = o
	}
	revision, unknown := len(v.Gaps) > 0, false
	for i := range v.Checks {
		c := &v.Checks[i]
		fail := func(reason string) (string, error) { return "", &verificationFailure{reason: reason, check: i + 1} }
		switch c.Comparison {
		case "initial", "better", "same", "worse":
		default:
			return fail("invalid_comparison")
		}
		switch {
		case c.ID != criteria[i].ID:
			return fail("criterion_id_mismatch")
		case strings.TrimSpace(c.Finding) == "":
			return fail("missing_finding")
		case c.Next == nil:
			return fail("missing_next_action")
		case c.External == nil:
			return fail("missing_observation_flag")
		case c.Refs == nil:
			return fail("missing_refs")
		case c.Status != "met" && c.Status != "unmet" && c.Status != "unverifiable":
			return fail("invalid_status")
		}
		warning := verificationFailure{check: i + 1}
		if len(c.Refs) == 0 && (c.Status != "unverifiable" || c.Comparison == "better") {
			warning.reason = "empty_refs"
		}
		observed := false
		for j, id := range c.Refs {
			o, ok := refs[id]
			if !ok {
				warning.reason, warning.ref = "unknown_ref", j+1
				break
			}
			if o.Kind == "tool" && o.Success && !o.Truncated && strings.TrimSpace(o.Body) != "" {
				observed = true
			}
		}
		if warning.reason == "" && *c.External && !observed && (c.Status == "met" || c.Comparison == "better") {
			warning.reason = "missing_observation"
		}
		if warning.reason != "" {
			v.warnings = append(v.warnings, warning)
			c.Status = "unverifiable"
			c.Refs = []string{}
			c.Finding = "The cited evidence does not support a reliable verdict."
			if strings.TrimSpace(*c.Next) == "" {
				*c.Next = "Obtain direct evidence for this criterion."
			}
			// Preserve initial and worse so phase and regression checks still apply.
			if c.Comparison == "better" {
				c.Comparison = "same"
			}
		}
		if c.Status != "met" && strings.TrimSpace(*c.Next) == "" {
			return fail("empty_next_action")
		}
		switch c.Status {
		case "unmet":
			revision = true
		case "unverifiable":
			unknown = true
		}
	}
	if revision {
		return "needs_revision", nil
	}
	if unknown {
		return "inconclusive", nil
	}
	return "verified", nil
}
