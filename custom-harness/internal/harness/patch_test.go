package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"custom-harness/internal/responses"
)

func TestPatchValidation(t *testing.T) {
	if !json.Valid([]byte(patchFormat)) {
		t.Fatal("invalid schema")
	}
	empty := ""
	checkList := verification{Checks: []check{{ID: "A", Status: "unmet", Target: &empty}, {ID: "B", Status: "met"}}}
	patch := answerPatch{ID: "A", Operation: "replace", Original: "값", Replacement: "새 값", Refs: []string{"answer"}}
	for _, tc := range []struct {
		name, answer string
		change       func(*answerPatch)
	}{
		{"repeated", "값과 값", nil}, {"absent", "내용", nil},
		{"unknown ref", "값", func(p *answerPatch) { p.Refs = []string{"R4"} }},
		{"no ref", "값", func(p *answerPatch) { p.Refs = nil }},
		{"met", "값", func(p *answerPatch) { p.ID = "B" }},
		{"unknown", "값", func(p *answerPatch) { p.ID = "C" }},
		{"delete", "값", func(p *answerPatch) { p.Replacement = "" }},
		{"unknown op", "값", func(p *answerPatch) { p.Operation = "append" }},
		{"number", "42", func(p *answerPatch) { p.Original = "42"; p.Replacement = "43원" }},
		{"missing field", `{"a":1,"b":2}`, func(p *answerPatch) { p.Original = `{"a":1,"b":2}`; p.Replacement = `{"a":1}` }},
		{"wrong type", `{"a":1}`, func(p *answerPatch) { p.Original = "1"; p.Replacement = `"2"` }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := patch
			if tc.change != nil {
				tc.change(&p)
			}
			b, _ := json.Marshal(map[string]any{"patches": []answerPatch{p}})
			if _, err := applyPatches(tc.answer, string(b), checkList, nil); err == nil {
				t.Fatal("accepted invalid patch")
			}
		})
	}
	q := patch
	q.Original = "가격 값"
	b, _ := json.Marshal(map[string]any{"patches": []answerPatch{patch, q}})
	if got, err := applyPatches("가격 값", string(b), checkList, nil); err == nil || got != "" {
		t.Fatal("overlap", got)
	}
	if !sameJSONShape(`{"a":[1]}`, `{"a":[2]}`) {
		t.Fatal("valid structured change rejected")
	}
}

func TestRepairStockPreservesPriceTable(t *testing.T) {
	const costs = "\n| 도료 | 가격 |\n| 은색 | 5,580원 |\n도료 합계 84,420원 · 총액 381,070원"
	const draft = "박스 구매 가능\n도료 목록" + costs
	const revised = "박스 재고 확인 중\n도료 목록 (각 1병 기준)" + costs
	ctx, e := CollectEvidence(t.Context())
	message := func(s string) responses.Response {
		return responses.Response{Status: "completed", Output: []responses.OutputItem{{Type: "message", Content: []responses.OutputContent{{Type: "output_text", Text: s}}}}}
	}
	result := Result{Response: message(draft)}
	n := 0
	respond := func(_ context.Context, req responses.Request, _ func(responses.StreamEvent)) (responses.Response, error) {
		n++
		switch n {
		case 1:
			return message(`{"checks":[{"criterion_id":"AC1","status":"unverifiable","comparison":"initial","target":"구매 가능","refs":["answer"],"finding":"재고 확인 필요","next_action":"조회","requires_observation":true},{"criterion_id":"AC2","status":"unmet","comparison":"initial","target":"도료 목록","refs":["answer"],"finding":"수량 누락","next_action":"수량 표시","requires_observation":false}],"request_gaps":[]}`), nil
		case 2:
			e.add(observation{ID: "R2", Kind: "tool", Source: "web_fetch", Body: "재고 확인 중", Success: true})
			return message(`{"patches":[{"criterion_id":"AC2","operation":"insert_after","original":"도료 목록","replacement":" (각 1병 기준)","evidence_refs":["answer"]},{"criterion_id":"AC1","operation":"replace","original":"구매 가능","replacement":"재고 확인 중","evidence_refs":["R2"]}]}`), nil
		case 3:
			var pair struct {
				Original string `json:"original_answer"`
				Answer   string
				Evidence []observation
			}
			if json.Unmarshal([]byte(req.Input[0].(responses.InputMessage).Content[0].Text), &pair) != nil || pair.Original != draft || pair.Answer != revised || len(pair.Evidence) != 1 || pair.Evidence[0].ID != "R2" {
				t.Fatal(pair)
			}
			return message(`{"checks":[{"criterion_id":"AC1","status":"unverifiable","comparison":"better","target":"","refs":["R2"],"finding":"재고 단정 해소","next_action":"재확인","requires_observation":true},{"criterion_id":"AC2","status":"met","comparison":"better","target":"","refs":["answer"],"finding":"수량 명시","next_action":"","requires_observation":false}],"request_gaps":[]}`), nil
		}
		t.Fatal("extra request")
		return responses.Response{}, nil
	}
	e.Review(ctx, "fixture", "가격과 재고", ExecutionPlan{AcceptanceCriteria: []AcceptanceCriterion{{ID: "AC1"}, {ID: "AC2"}}}, &result, respond, func(Event) {}, true, false)
	if n != 3 || result.Response.Text() != revised || strings.Contains(result.Response.Text(), "patches") {
		t.Fatal(n, result.Response.Text())
	}
}
