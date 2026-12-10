# Pi 저장소

## 요약

| 패키지 | 역할 |
| --- | --- |
| `pi-ai` | 여러 모델 제공자의 요청과 스트리밍을 공통 인터페이스로 노출 |
| `pi-agent-core` | 도구 호출과 상태를 관리하는 실행 루프 |
| `pi-coding-agent` | 코딩 에이전트 CLI와 상호작용 |
| `pi-durable` | 대화·작업·문서의 영속 런타임 |
| `pi-tui` | 터미널 UI |

## 자체 하네스에서 확인할 점

먼저 [OpenAI Responses 어댑터](openai-responses.md)에서 제공자 형식과 공통 형식의 경계를 읽고, [에이전트 루프](agent-loop.md)에서 도구 디스패치가 연결되는 부분을 읽는다. CLI와 영속화는 해당 경계가 잡힌 뒤 살펴볼 수 있다. 세부 동작을 재현할 때는 Pi 릴리스 또는 커밋을 고정한다.

[원문 · Pi 공식 GitHub](https://github.com/earendil-works/pi)
