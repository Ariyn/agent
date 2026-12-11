# 계획과 완료 기준을 먼저 만드는 실험

2026년 12월 11일에 `gpt-6-luna`로 계획 작성, 검색 실행, 완료 기준 평가를 각각 한 번 호출했다. 계획과 평가는 Responses API에 직접 요청했고, 검색은 기존 Go CLI로 실행했다.

## 계획과 완료 기준 작성

`POST /v1/responses`에 사용자 요청을 `input`으로 전달하고 `text.format`으로 구조화된 출력을 요구했다. 응답의 `output_text`를 JSON으로 읽고 계획과 기준이 비어 있지 않은지, `id`가 고유한지 확인했다.

```json
{
  "model": "gpt-6-luna",
  "store": false,
  "instructions": "사용자 요청에서 실행 계획과 완료 기준을 작성하라. 완료 기준마다 충족 여부를 판단할 수 있는 근거를 명시하라. 이 호출에서는 계획과 기준만 작성하라.",
  "input": "최신 네크론 배틀포스의 국내 판매처, 가격, 재고 상태를 조사해줘.",
  "text": {
    "format": {
      "type": "json_schema",
      "name": "execution_plan",
      "strict": true,
      "schema": {
        "type": "object",
        "properties": {
          "plan": {"type": "array", "items": {"type": "string"}},
          "acceptance_criteria": {
            "type": "array",
            "items": {
              "type": "object",
              "properties": {
                "id": {"type": "string"},
                "requirement": {"type": "string"},
                "evidence_needed": {"type": "string"}
              },
              "required": ["id", "requirement", "evidence_needed"],
              "additionalProperties": false
            }
          }
        },
        "required": ["plan", "acceptance_criteria"],
        "additionalProperties": false
      }
    }
  }
}
```

계획은 최신 제품과 출시 시점 식별, 국내 상품 페이지 조사, 가격과 재고 및 주문 상태 확인, 확인 시점과 불일치를 포함한 표 작성 순이었다. 기준은 실행 전에 고정했다.

## 검색 실행과 평가

Go CLI의 `-prompt`에 원문과 생성된 계획 JSON을 함께 전달했다. `-web-search live -max-tool-calls 12 -stream -json`으로 실행하고 `-events`에 도구 호출을 기록했다. 실행 지침에는 한국 시간 기준 조사일을 넣고 각 판매처의 직접 상품 링크, 표시 가격, 재고 또는 버튼 상태를 답변에 담도록 했다. 웹 검색 호출은 검색 3회, 페이지 열기 6회, 페이지 내 찾기 2회였고 검색어는 총 12개였다.

별도 평가 호출에는 원문, 동일한 `acceptance_criteria`, 최종 답변, URL 인용 메타데이터, 웹 검색 액션을 전달했다. `text.format`의 `acceptance_review` 스키마는 `checks` 배열을 요구했다. 각 항목은 기존 기준의 `id`, `status`(`met`, `unmet`, `unverifiable`), `evidence`를 반환한다. 반환된 ID가 원래 기준과 개수 및 순서까지 일치하는지 확인했다.

| ID | 사전에 정한 근거 | 판정 | 평가 모델이 인용한 답변 내용 |
| --- | --- | --- | --- |
| AC1 | 출처, 제품명, 출시 시점 | `met` | 네크론 배틀포스 ‘네크로소어의 제자들’과 판매처 표시 출시일인 2026년 11월 27일을 제시했다. [워해머 커뮤니티 공개 자료](https://www.warhammer-community.com/ko-kr/articles/17yaxs02/new-battleforce-boxes-revealed-for-warhammer-40000/) |
| AC2 | 각 판매처의 직접 상품 링크와 표시 가격 | `met` | 퓨처스페이스와 리즈스튜디오는 272,000원, 펀포지와 하비카페 에이스, 포플러스는 306,000원으로 보고했다. |
| AC3 | 재고 표시, 주문 버튼 또는 판매처 확인 정보 | `met` | 4곳의 품절 표시를 보고했고 리즈스튜디오의 목록과 상세 페이지 간 재고 표기 불일치를 밝혔다. |
| AC4 | 가격과 재고 확인 날짜 또는 시각 | `met` | 조사 기준을 한국 시간 2026년 12월 11일로 명시했다. |

계획 호출은 4.68초, Go CLI 검색은 약 49초, 평가 호출은 18.72초였다. 세 응답 모두 `completed` 상태를 반환했다.

판정은 답변과 실행 기록을 대상으로 했다. 답변은 워해머 커뮤니티의 공개 자료와 국내 판매처 5곳을 인용했다. 워해머 공식 스토어는 답변에 등장하지 않았으며, 기준은 답변에 등장한 판매처별 가격과 재고 정보가 있는지 평가했다. 평가에 전달한 검색 액션에는 URL과 동작 유형이 담겼고, 가격과 재고를 독립 대조하려면 페이지에서 읽은 원문이 필요하다.
