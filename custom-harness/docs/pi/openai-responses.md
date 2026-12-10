# Pi의 openai-responses.ts

## 요약

- 이 어댑터는 공통 문맥과 모델 옵션으로 Responses 요청을 만든다. `prepareResponsesPrompt`와 `processResponsesStream` 같은 공통 처리는 `openai-responses-shared.ts`에 위임한다.
- 요청 경로는 시간 제한과 취소 신호를 연결하고, 제공자 요청 재시도 처리와 스트림 이벤트 정규화를 호출한다.
- 스트림이 종료 상태를 제공하기 전에 끊기면 오류로 처리한다. 정상 종료에서는 정규화된 메시지와 종료 이유를 상위 실행 루프에 반환한다.

## 자체 하네스에서 확인할 점

Go 어댑터는 제공자별 요청과 이벤트를 변환하는 책임을 맡기고, 도구 실행과 세션 정책은 루프에 둔다. 정규화된 실행 이벤트와 함께, 다음 Responses 요청에 필요한 식별자와 구조화 출력 항목을 보존하는지 확인한다.

Pi `main`의 파일을 기준으로 요약했다.

[원문 · openai-responses.ts](https://github.com/earendil-works/pi/blob/main/packages/ai/src/api/openai-responses.ts)
