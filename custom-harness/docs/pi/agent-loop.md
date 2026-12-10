# Pi의 agent-loop.ts

## 요약

- `runLoop`는 대화 상태를 준비하고 `streamAssistantResponse`로 모델을 호출한다. 함수 요청이 있으면 도구 배치를 실행하고 처리 결과를 다음 반복의 문맥에 넣는다.
- 에이전트 설정에 따라 순차 실행과 병렬 실행 경로가 있다. `getSteeringMessages`는 도중에 들어온 메시지를 반복 경계에서 읽고, `getFollowUpMessages`는 자연스럽게 끝날 시점에 후속 메시지를 확인한다.
- `prepareRequest`와 `finishTurn` 같은 훅은 호출 전 문맥 조정과 종료 결정을 주입할 수 있게 한다. 취소 신호와 오류도 루프가 처리한다.

## 자체 하네스에서 확인할 점

모델 호출, 도구 결과를 상태에 반영하는 시점, 작업 종료를 독립적으로 관찰할 수 있게 한다. 먼저 도구 한 개의 순차 루프와 취소를 검증하고, 사용자 개입을 추가할 때는 이미 실행 중인 호출과 대기 중인 호출의 처리를 정한다.

Pi `main`의 파일을 기준으로 요약했다.

[원문 · agent-loop.ts](https://github.com/earendil-works/pi/blob/main/packages/agent/src/agent-loop.ts)
