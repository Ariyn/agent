# Codex 공개 저장소

## 요약

OpenAI의 Codex 저장소에는 Rust 기반 구현과 통합 진입점이 있다. 자체 하네스 설계를 읽을 때는 아래 경로에서 역할별로 출발할 수 있다.

- `codex-rs/core`에는 Codex 런타임 구현이 있다. [Core 디렉터리](https://github.com/openai/codex/tree/main/codex-rs/core)
- `codex-rs/app-server`에는 클라이언트와 런타임 사이의 서버 구현 및 README가 있다. [App Server 디렉터리](https://github.com/openai/codex/tree/main/codex-rs/app-server)

## 자체 하네스에서 확인할 점

같은 버전에서 세션 시작, turn 실행, 도구 이벤트, 종료 상태를 호출 경로로 따라간다. App Server가 외부에 공개하는 프로토콜과 Core 내부 자료형을 따로 살펴보면 자체 하네스에서 어떤 이벤트를 안정적인 계약으로 공개할지 판단하기 쉽다.

[원문 · Codex 공식 GitHub](https://github.com/openai/codex)
