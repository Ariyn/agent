# Responses streaming events

## 요약

- `response.output_item.added`는 항목에 대한 스트림의 시작을 알린다. `response.output_text.delta`와 `response.function_call_arguments.delta`는 텍스트와 함수 인자를 점진적으로 전달한다.
- `response.function_call_arguments.done`은 인자가 확정됐음을, `response.output_item.done`은 출력 항목이 확정됐음을 알린다. `item_id`와 `output_index`로 조각을 대응시키고, 함수 실행 결과를 돌려줄 때는 완료된 호출의 `call_id`를 사용한다.
- `response.completed`, `response.failed`, `response.incomplete`는 모델 응답의 종료 상태를 구분한다. 성공한 응답에 실행해야 할 호출이 들어 있다면 하네스는 루프를 계속한다.

## 자체 하네스에서 확인할 점

Go SSE 파서는 텍스트 조각을 화면에 전달하고 확정된 항목은 상태 저장에 넘긴다. 첫 구현은 성공한 응답의 최종 출력에서 호출을 추출한 뒤 도구를 실행하는 방식으로 검증한다. 중간 연결 종료, 완료 이벤트 없는 EOF, 여러 항목의 이벤트가 섞이는 경우를 각각 재현한다.

[원문 · Responses streaming events](https://developers.openai.com/api/reference/resources/responses/streaming-events)
