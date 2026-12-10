# Function calling

## 요약

- Responses 요청의 `tools`에 함수 이름, 설명, 인자 스키마를 선언한다. 모델은 이름과 JSON 인자 문자열을 담은 `function_call` 항목을 0개 이상 반환할 수 있다.
- 애플리케이션이 함수를 실행하고, 각 호출의 `call_id`를 그대로 담은 `function_call_output`을 다음 요청에 넣는다. 이 과정은 모델이 추가 호출 없이 응답할 때까지 이어진다.
- `strict: true`는 지원하는 JSON Schema의 형태를 강제한다. 각 객체에 `additionalProperties: false`를 두고 모든 속성을 `required`에 포함한다. 선택값은 필요에 따라 `null`을 허용한다.

## 자체 하네스에서 확인할 점

첫 루프에서는 읽기 전용 `read` 하나를 등록한다. 완료된 호출의 이름, 인자 스키마, 워크스페이스 범위를 확인하고, 성공이나 실패를 호출별 결과로 기록한다. 모델이 한 응답에서 두 호출을 반환해도 각각의 결과가 정확한 `call_id`에 연결되는지 확인한다.

[원문 · Function calling](https://developers.openai.com/api/docs/guides/function-calling)
