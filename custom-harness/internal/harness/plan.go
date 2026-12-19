package harness

import (
	"encoding/json"
	"errors"
	"strings"
)

type ExecutionPlan struct {
	Goal               string                `json:"goal"`
	Constraints        []string              `json:"constraints"`
	Unknowns           []string              `json:"unknowns"`
	Steps              []string              `json:"steps"`
	AcceptanceCriteria []AcceptanceCriterion `json:"acceptance_criteria"`
}

type AcceptanceCriterion struct {
	ID               string   `json:"id"`
	Requirement      string   `json:"requirement"`
	ExpectedEvidence []string `json:"expected_evidence"`
}

const planFormat = `{
 "type":"json_schema","name":"execution_plan","strict":true,
 "schema":{
  "type":"object","additionalProperties":false,
  "required":["goal","constraints","unknowns","steps","acceptance_criteria"],
  "properties":{
   "goal":{"type":"string"},
   "constraints":{"type":"array","items":{"type":"string"}},
   "unknowns":{"type":"array","items":{"type":"string"}},
   "steps":{"type":"array","items":{"type":"string"}},
   "acceptance_criteria":{"type":"array","items":{
    "type":"object","additionalProperties":false,
    "required":["id","requirement","expected_evidence"],
    "properties":{
     "id":{"type":"string"},"requirement":{"type":"string"},
     "expected_evidence":{"type":"array","items":{"type":"string"}}
    }
   }}
  }
 }
}`

var errInvalidPlan = errors.New("invalid execution plan")

func parsePlan(text string) (ExecutionPlan, error) {
	var p ExecutionPlan
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	if !json.Valid([]byte(text)) || dec.Decode(&p) != nil || strings.TrimSpace(p.Goal) == "" ||
		!validItems(p.Constraints) || !validItems(p.Unknowns) || len(p.Steps) == 0 || !validItems(p.Steps) || len(p.AcceptanceCriteria) == 0 {
		return ExecutionPlan{}, errInvalidPlan
	}
	seen := make(map[string]bool)
	for i := range p.AcceptanceCriteria {
		c := &p.AcceptanceCriteria[i]
		c.ID = strings.TrimSpace(c.ID)
		if c.ID == "" || seen[c.ID] || strings.TrimSpace(c.Requirement) == "" || len(c.ExpectedEvidence) == 0 || !validItems(c.ExpectedEvidence) {
			return ExecutionPlan{}, errInvalidPlan
		}
		seen[c.ID] = true
	}
	return p, nil
}

func validItems(items []string) bool {
	if items == nil {
		return false
	}
	for _, s := range items {
		if strings.TrimSpace(s) == "" {
			return false
		}
	}
	return true
}
