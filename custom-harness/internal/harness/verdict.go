package harness

import (
	"encoding/json"
	"errors"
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
	Target     *string  `json:"target"`
	Comparison string   `json:"comparison"`
	ID         string   `json:"criterion_id"`
	Status     string   `json:"status"`
	Refs       []string `json:"refs"`
	Finding    string   `json:"finding"`
	Next       *string  `json:"next_action"`
	External   *bool    `json:"requires_observation"`
}
type verification struct {
	Checks []check  `json:"checks"`
	Gaps   []string `json:"request_gaps"`
}

var errVerification = errors.New("invalid verification result")

func (v *verification) validate(text string, criteria []AcceptanceCriterion, records []observation) (string, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if !json.Valid([]byte(text)) || dec.Decode(v) != nil || !validItems(v.Gaps) || len(v.Checks) != len(criteria) {
		return "", errVerification
	}
	refs := map[string]observation{"answer": {}, "request": {}}
	for _, o := range records {
		refs[o.ID] = o
	}
	revision, unknown := len(v.Gaps) > 0, false
	for i := range v.Checks {
		c := &v.Checks[i]
		switch c.Comparison {
		case "initial", "better", "same", "worse":
		default:
			return "", errVerification
		}
		if c.Target == nil || c.ID != criteria[i].ID || strings.TrimSpace(c.Finding) == "" || c.Next == nil || c.External == nil || !validItems(c.Refs) || (c.Status != "unverifiable" && len(c.Refs) == 0) || (c.Status != "met" && strings.TrimSpace(*c.Next) == "") {
			return "", errVerification
		}
		observed := false
		for _, id := range c.Refs {
			o, ok := refs[id]
			if !ok {
				return "", errVerification
			}
			if o.Kind == "tool" && o.Success && !o.Truncated && strings.TrimSpace(o.Body) != "" {
				observed = true
			}
		}
		// A comparative preference must not override missing external support.
		if c.Comparison == "better" && *c.External && !observed {
			return "", errVerification
		}
		switch c.Status {
		case "met":
			if *c.External && !observed {
				c.Status = "unverifiable"
				c.Finding = "No complete successful tool observation supports this external claim."
				*c.Next = "Obtain direct evidence."
				unknown = true
			}
		case "unmet":
			revision = true
		case "unverifiable":
			unknown = true
		default:
			return "", errVerification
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
