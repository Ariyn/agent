# Compaction

## 요약

- 자동 압축은 요청의 `context_management`에 지정한 `compact_threshold`를 기준으로 서버가 실행한다. 스트림의 압축 항목이나 `previous_response_id`를 통해 다음 요청을 잇는다.
- 별도 `POST /v1/responses/compact` 호출은 이후 요청에 사용할 압축된 입력 항목 배열을 돌려준다. 수동으로 이력을 관리하는 경우 그 배열을 보존하고 이후 교환 내용을 이어 붙인다.
- 암호화된 압축 항목은 API에 전달할 상태다. 도구 부작용, 사용자 승인, 재개 위치 같은 애플리케이션 상태는 하네스에서 관리한다.

## 자체 하네스에서 확인할 점

압축 전후 동일한 작업을 이어가면서 후속 도구 선택, 필요한 파일 경로 기억, 입력 토큰 수를 비교한다. 직접 유지하는 이력에서는 도구 호출과 그 결과 사이를 자르지 않도록 확인한다.

[원문 · Compaction](https://developers.openai.com/api/docs/guides/compaction)
