package harness

import (
	"strings"
	"testing"
)

func TestPlanValidation(t *testing.T) {
	const criterion = `{"id":"AC1","requirement":"sum","expected_evidence":["answer"]}`
	const valid = `{"goal":"calculate","constraints":[],"unknowns":[],"steps":["add"],"acceptance_criteria":[` + criterion + `]}`
	if _, err := parsePlan(valid); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		valid + valid,
		strings.Replace(valid, "calculate", " ", 1),
		strings.Replace(valid, `"unknowns":[],`, "", 1),
		strings.Replace(valid, `["add"]`, "[]", 1),
		strings.Replace(valid, `"constraints":[]`, `"constraints":null`, 1),
		strings.Replace(valid, criterion, "", 1),
		strings.Replace(valid, criterion, criterion+","+strings.Replace(criterion, "AC1", " AC1 ", 1), 1),
		strings.Replace(valid, "answer", " ", 1),
		strings.Replace(valid, `"id":`, `"extra":true,"id":`, 1),
	} {
		if _, err := parsePlan(invalid); err == nil {
			t.Errorf("accepted %s", invalid)
		}
	}
}
