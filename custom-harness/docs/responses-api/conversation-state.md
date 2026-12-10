# Conversation state

## 요약

| 방식 | 이어가는 방법 |
| --- | --- |
| 입력 직접 관리 | 필요한 과거 입력과 출력 항목을 다음 `input`에 재전달한다. |
| `previous_response_id` | 이전 응답 ID를 지정해 체인을 잇는다. 최상위 `instructions`는 필요한 요청마다 다시 보낸다. |
| Conversations API | `conversation`을 지정해 서버가 관리하는 대화 항목을 재사용한다. |

문자열로 렌더링한 대화와 API의 구조화된 대화 이력은 별도의 데이터다. 직접 관리할 때는 도구 호출·결과와 함께 모델에 필요한 응답 항목을 보존한다. 추론 모델에서 `store: false`로 재전달하는 경우 `reasoning.encrypted_content`를 포함하는 API 설정을 확인한다.

## 자체 하네스에서 확인할 점

같은 입력으로 두 요청을 잇고, 워크스페이스 상태와 도구 실행 기록을 하네스가 따로 관리하는지 확인한다. 응답 ID 연쇄를 추가할 때는 이전 ID를 사용할 수 없을 경우 저장된 구조화 입력으로 복원할 수 있게 한다.

[원문 · Conversation state](https://developers.openai.com/api/docs/guides/conversation-state)
