# Unlocking the Codex harness: App Server

## 요약

- App Server는 Codex Core 세션을 호스팅하는 프로세스이자 외부 클라이언트용 양방향 JSON-RPC 인터페이스다. 스레드 관리자가 Core 세션을 관리하고 메시지 처리기가 Core 이벤트를 클라이언트 알림으로 변환한다.
- Thread에는 여러 Turn이 있고, Turn의 메시지·명령 실행·파일 변경 등은 Item으로 표현된다. 클라이언트는 `item/started`, `item/completed`, `turn/completed`를 관찰한다.
- 실행 중 승인이나 입력이 필요하면 서버가 클라이언트에 요청할 수 있다. 문서에는 저장된 스레드를 여는 `thread/resume`과 실행 중 취소를 요청하는 `turn/interrupt`가 명시돼 있다. [Codex App Server 프로토콜](https://learn.chatgpt.com/docs/app-server)

## 자체 하네스에서 확인할 점

오래 걸리는 작업은 시작 응답과 진행 이벤트, 최종 상태를 각각 표현한다. UI가 끊겼다가 연결된 뒤 동일한 작업 상태를 복원하는 경우와, 취소를 요청한 뒤 실제 종료 상태를 받는 경우를 확인한다.

[원문 · Unlocking the Codex harness: how we built the App Server](https://openai.com/index/unlocking-the-codex-harness/)
