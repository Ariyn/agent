# 학습 목적

모델 학습이나 GPU 추론 최적화보다, 이미 존재하는 모델을 이용해 에이전트 루프와 실행 환경을 설계하고 구현하는 데 집중한다. 네 가지 구현/서비스를 같은 추상화 수준으로 보지 않고 책임의 경계를 비교한다. 조사 기준: 2026-12-11. 공식 문서 및 공개 소스 중심.

## 1. 전체 구조

```mermaid
flowchart TD
    U[Application] <--> H[Harness]
    H <-->|Structured requests and events| S[Model serving interface]
    S <-->|Tokens| M[Model]
    H <-->|Actions and observations| E[Environment]
    E --> F[Filesystem and processes]
    E --> N[Network and external tools]
```

| 계층 | 책임 |
|---|---|
| Model | 추론, 행동 선택, 응답 생성 |
| Model serving/interface | 입력 직렬화, 도구 정의 전달, 구조화된 출력, 스트리밍 |
| Harness | 실행 루프, 상태 관리, 행동 공간 구성, 실행 정책, 복구 |
| Environment | 명령 실행, 파일, 네트워크, 격리 및 자원 제한 |
| Application | 사용자 인터페이스, 작업 제출, 승인, 결과 소비 |

| 대상 | 학습 관점 | 루프 실행 주체 |
|---|---|---|
| Responses API | 모델과 하네스 간 프로토콜 + 호스팅 도구 | 사용자 정의 함수는 클라이언트, 호스팅 도구는 서버 |
| Pi | 다중 모델 인터페이스와 최소 런타임 | Pi |
| Codex Core | 제품 수준의 Rust 에이전트 런타임 | Codex |
| Agents API | 관리형 하네스와 분리된 실행 환경 | OpenAI의 Codex 하네스 |

## 2. Responses API — 프로토콜부터 이해하기

### 필독 자료

- [Function calling](https://developers.openai.com/api/docs/guides/function-calling): 함수 스키마, 호출 인자, call_id, 결과 전달, strict mode.
- [Responses streaming events](https://developers.openai.com/api/reference/resources/responses/streaming-events): SSE 이벤트와 typed output item의 생명주기.
- [Conversation state](https://developers.openai.com/api/docs/guides/conversation-state): 직접 이력 전달, conversation 및 previous_response_id 활용.
- [Compaction](https://developers.openai.com/api/docs/guides/compaction): 서버 측 압축 및 별도 compact 요청.
- [Tool search](https://developers.openai.com/api/docs/guides/tools-tool-search): 지연 로딩과 동적 도구 발견.
- [Using tools](https://developers.openai.com/api/docs/guides/tools): 호스팅 도구, 원격 MCP, 프로그램 방식 도구 호출.
- [From model to agent: Equipping the Responses API with a computer environment](https://openai.com/index/equip-responses-api-computer-environment/) (2026-03-11): Shell과 컨테이너 환경을 결합한 실행 구조.

### 요청과 응답

요청은 instructions, input, tools 등을 포함한다. 함수 스키마는 모델이 학습한 표현으로 변환되어 입력에 반영된다. 일반적인 함수 호출에서 도구의 실제 구현은 전송하지 않는다.

```json
{
  "model": "<supported-model>",
  "stream": true,
  "store": false,
  "input": "main.go를 읽어줘",
  "tools": [{
    "type": "function",
    "name": "read",
    "description": "Read a workspace file",
    "parameters": {
      "type": "object",
      "properties": {"path": {"type": "string"}},
      "required": ["path"],
      "additionalProperties": false
    },
    "strict": true
  }]
}
```

위는 개념 설명용 요청이다. 모델 ID는 실제 지원 모델로 교체한다.

SSE에서는 response.output_item.added, response.output_text.delta, response.function_call_arguments.delta, response.output_item.done, response.completed 등의 이벤트를 통해 텍스트와 함수 호출을 구분한다. 스트리밍 도중 받은 불완전한 인자로 실행하지 말고 완료된 호출을 검증한다.

```mermaid
sequenceDiagram
    participant H as Harness
    participant R as Responses API
    participant E as Environment
    H->>R: Input and tool schemas
    R-->>H: function_call read(path)
    H->>E: Validate and execute
    E-->>H: File contents
    H->>R: Prior output items and function_call_output
    R-->>H: Text or further tool calls
```

call_id를 유지하고, 직접 컨텍스트를 구성한다면 필요한 reasoning item 등 제공자별 상태도 보존한다. store:false로 추론 상태를 재전달할 때는 모델과 API 설정에 맞는 encrypted reasoning content 처리도 확인해야 한다. 응답 완료와 전체 작업 완료는 다르다. 응답에 미처리 함수 호출이 남았다면 다음 루프를 진행한다.

호스팅된 도구는 API가 실행할 수 있지만 사용자 정의 함수는 애플리케이션이 실행한다. 따라서 Responses API는 자체 하네스의 모델 인터페이스로도, 부분 관리형 실행 환경으로도 활용 가능하다. 서버가 실제로 Codex Core를 사용하는지는 공개 자료만으로 단정할 수 없다.

### 연구 질문

- Tool registry와 모델에 노출된 tool set을 분리할 것인가?
- 정적 스키마 전체 노출과 tool search를 어떻게 비교할 것인가?
- 출력 JSON의 문법적 유효성과 행동의 의미적 정확성은 어떻게 구분하는가?
- 재시도, 스트리밍 중단 및 컨텍스트 압축 시 무엇을 보존해야 하는가?

## 3. Pi — 직접 구현하는 에이전트 런타임의 참고 사례

### 자료

- [Pi 공식 GitHub](https://github.com/earendil-works/pi)
- [agent-loop.ts](https://github.com/earendil-works/pi/blob/main/packages/agent/src/agent-loop.ts)
- [openai-responses.ts](https://github.com/earendil-works/pi/blob/main/packages/ai/src/api/openai-responses.ts)

저장소의 패키지 설명과 실제 파일 링크를 시작점으로 삼는다. main 브랜치는 변화하므로 정밀 분석 시 commit 또는 release tag를 고정한다.

| 패키지 | 학습할 책임 |
|---|---|
| pi-ai | 제공자별 API 요청 변환, 이벤트 정규화, 모델 선택 |
| pi-agent-core | 에이전트 루프, 도구 호출 및 상태 관리 |
| pi-coding-agent | 코딩 에이전트 기능과 사용자 상호작용 |
| pi-durable | 영속적 대화 및 작업 런타임 |
| pi-tui | 터미널 UI |

### 소스 읽기 순서

1. pi-ai의 메시지·도구·이벤트 자료형을 확인한다.
2. openai-responses.ts에서 공통 메시지가 OpenAI 요청으로 변환되는 경로와 스트리밍 처리를 추적한다.
3. agent-loop.ts에서 모델 호출, 도구 실행, 결과 추가, 다음 반복 및 종료의 경계를 찾는다.
4. 사용자 개입, 취소, 병렬 실행, 컨텍스트 변환이 추가되는 지점을 확인한다.
5. pi-coding-agent 및 pi-durable에서 세션, 압축, 확장, 영속화 책임을 조사한다.

Pi의 특징은 모델 제공자 어댑터와 실행 루프의 분리다. Responses API를 사용하더라도 그 위의 클라이언트 도구 루프는 자체 제어할 수 있다. Read/Write/Edit/Bash 같은 적은 수의 범용 도구를 활용하는 설계와 확장 도구를 비교한다.

## 4. Codex Core — 제품 수준 하네스

### 필독 자료

- [Unrolling the Codex agent loop](https://openai.com/index/unrolling-the-codex-agent-loop/) (2026-01-23): 모델 요청, 프롬프트 구성, SSE, 도구 호출, 컨텍스트 압축.
- [Unlocking the Codex harness: how we built the App Server](https://openai.com/index/unlocking-the-codex-harness/) (2026-02-04): Core, App Server, 스레드와 이벤트, 승인 및 클라이언트 통합.
- [Codex 공식 GitHub](https://github.com/openai/codex): Rust 구현. 저장소에서 codex-rs/core, app-server 및 관련 crate를 탐색한다.

### 아키텍처

```mermaid
flowchart TD
    A[CLI or external client] <-->|JSON-RPC| B[App Server]
    B --> C[Thread manager]
    C --> H[Codex Core session]
    H <-->|Responses protocol| M[Model endpoint]
    H --> P[Execution policy]
    P --> E[Sandbox and tools]
    H --> S[Thread persistence]
```

Codex Core는 에이전트 로직을 담는 라이브러리이자 스레드 단위 런타임이다. App Server는 외부 클라이언트에 실행 제어 및 진행 상황을 노출한다. SDK는 Core를 자유롭게 수정하기 위한 안정적인 라이브러리 인터페이스와는 구분한다.

App Server의 주요 단위:

- Thread: 여러 turn을 포함하는 지속적 세션.
- Turn: 사용자 입력에 의해 시작되는 하나의 작업.
- Item: 메시지, 도구 실행, 승인 요청, diff 등.
- Event: item/started, delta, item/completed, turn/completed 등의 변화.

연구 주제: 세션 복원과 이벤트 재연결, 승인에 의한 중지, 취소, OS 격리 및 실행 정책, 컨텍스트 압축, 동시 실행. 공개 글에서 설명하는 아키텍처와 실제 최신 소스를 구분하고 버전을 고정하여 검토한다.

## 5. Agents API — 하네스와 실행 환경 분리

### 필독 자료

- [Agents API Architecture](https://developers.openai.com/api/docs/guides/agents-api/architecture): Harness / Environment / Application server 경계.
- [Self-hosted sandboxes](https://developers.openai.com/api/docs/guides/agents-api/environments/self-hosted): codex exec-server, 연결, 환경 등록 및 실행 제어.
- [OpenAI API documentation index](https://developers.openai.com/api/docs): Agents 섹션의 세션, 함수 호출, 환경 생명주기 및 이벤트 자료로 확장한다.

공식 아키텍처 문서에서 Agents API의 하네스는 OpenAI가 호스팅하는 Codex 인스턴스로 설명된다. 실행 환경은 필요에 따라 없음(none), OpenAI 호스팅, 자체 호스팅으로 구성할 수 있다.

```mermaid
flowchart LR
    A[Application server] <-->|Tasks and events| H[Hosted harness]
    H <-->|Inference| M[Model]
    E[Self-hosted executor] <-->|Outbound WebSocket| H
    E --> F[Files and processes]
    E --> T[Local MCP]
```

자체 호스팅 환경에서는 codex exec-server가 제한된 자격 증명과 환경 ID로 등록하고, 외부 방향 WebSocket 연결을 통해 명령과 결과를 교환한다.

학습할 핵심은 하네스와 환경의 독립적인 생명주기 및 통신 계약이다. Control Plane / Data Plane 분리와 유사한 관점에서 분석할 수 있지만, 동일한 구현이라는 뜻은 아니다.

연구 질문:
- 연결 끊김과 작업 완료 이벤트 유실을 어떻게 구분하는가?
- 실행기 재등록, 재연결, 자격 증명 폐기 및 작업 취소는 어떻게 처리하는가?
- 세션 상태와 실제 workspace의 파일 상태를 별개로 보존해야 하는가?
- 비멱등 명령이 재시도될 때 중복 부작용을 어떻게 막는가?

## 6. 자체 호스팅 모델과의 연결 (보충)

모델 가중치와 모델 API는 구분한다. 하네스는 토큰 단위 추론 대신 구조화된 프로토콜을 이용할 수 있다. 자체 서빙에서는 모델에 맞는 chat template, tool-call parser 및 선택적으로 constrained decoding이 필요하다. 기존 엔진을 재사용하고 구현은 필수 범위에 한정한다.

- [vLLM](https://github.com/vllm-project/vllm): 모델 서빙, tool calling.
- [Hugging Face Transformers](https://github.com/huggingface/transformers): chat template과 토큰 생성.
- [XGrammar](https://github.com/mlc-ai/xgrammar): 문법 기반 생성 제약.

제약 디코딩이 모든 모델과 설정에서 적용되는 것은 아니며, 문법적으로 유효한 출력이 의미적으로 올바른 행동을 보장하지 않는다. OpenAI 내부 디코딩·직렬화 문법은 공개 API만으로 완전히 알 수 없다.

## 7. 직접 구현하며 학습하는 순서

| 단계 | 과제 | 읽을 자료 | 확인할 결과 |
|---|---|---|---|
| 1 | Go에서 Responses API 직접 호출 | Function calling, streaming events | 요청 및 typed event 기록 |
| 2 | 최소 tool loop 구현 | Pi agent-loop | read 호출 → 결과 재전달 → 응답 |
| 3 | 모델 제공자 어댑터 분리 | pi-ai | 공통 인터페이스와 provider-specific state |
| 4 | 상태 및 이벤트 기록 | Codex App Server | 세션 복원, 취소, 이벤트 재연결 |
| 5 | 컨텍스트/행동 공간 관리 | Compaction, Tool search, Codex loop | 토큰 사용량 및 도구 선택 비교 |
| 6 | 별도 실행기 구현 | Agents API Architecture, Self-hosted sandboxes | 원격 명령, 타임아웃, 연결 복구 |
| 7 | 격리 및 검증 | Codex 공개 구현 | 권한 거부, 부작용 관리, 실패 시 동작 |
| 8 | 비교 실험 | Pi와 Codex 구조 | 동일 모델·환경에서 성공률, 비용, 지연, 오류 비교 |

### 최소 루프의 의사 코드

```go
for {
    resp, err := model.Generate(ctx, state.Input(), registry.Visible())
    if err != nil {
        return err
    }
    state.Append(resp.Items)
    if !resp.SuccessfullyCompleted() {
        return handleFailure(resp)
    }
    if len(resp.ToolCalls) == 0 {
        return finish(resp)
    }
    for _, call := range resp.ToolCalls {
        result := executor.ValidateAndExecute(ctx, call)
        state.AppendToolResult(call.ID, result)
    }
}
```

설명용 의사 코드이며 실제 구현에서는 실행 예산, 사용자 취소, 결과 검증, 상태 저장, 오류 복구, 재시도 정책, 도구 실행의 중복 방지 등을 추가해야 한다.

### 최종 학습 기준

- 모델을 변경하지 않고 하네스 정책을 변경할 수 있다.
- 로컬과 원격 실행 환경을 동일한 계약으로 교체할 수 있다.
- 모든 실행을 구조화된 이벤트와 결과로 관찰할 수 있다.
- 실패 시 복구 여부와 실행 부작용을 명시적으로 다룬다.
- 모델의 최종 메시지를 무조건 작업 성공의 증거로 해석하지 않는다.

## 자료 검증 범위

공식 OpenAI 기술 블로그 3개, Responses 관련 가이드 및 이벤트 레퍼런스, Agents API Architecture와 Self-hosted sandboxes, Pi의 공개 저장소 및 두 핵심 파일 링크를 확인했다. Codex 저장소는 확인했으나 core 하위 디렉터리의 직접 열람에는 제한이 있었다. Pi와 Codex의 전체 소스 감사나 버전 고정 비교, API 실호출 실험은 수행하지 않았다. 자체 호스팅 모델 관련 링크는 보충 읽기용 프로젝트 진입점이다. 도식, 연구 질문, 학습 순서 및 의사 코드는 공식 명세를 그대로 옮긴 것이 아니라 학습 목적에 맞게 재구성한 내용이다.
