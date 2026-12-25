# 내 에이전트 이해하기

> `fixture.txt`에서 `deployment_env` 값만 읽어서 답해 줘.

사용자가 보낸 요청은 하나다. 그런데 이 예제를 실행해 보니 **모델이 두 번 호출됐다.** 첫 번째 호출과 두 번째 호출 사이에 누가 무엇을 했을까?

오늘의 목표는 이 질문에 코드로 답하는 것이다. 먼저 세 역할을 구분해 두자.

- **모델**은 지금까지 받은 정보를 보고 답을 쓰거나 함수를 호출해 달라고 요청한다.
- **하네스**는 이 저장소의 Go 프로그램이다. 어떤 함수를 허용할지 정하고, 모델과 함수 사이에서 요청과 결과를 전달한다.
- **도구**는 파일 읽기처럼 구체적인 일을 수행한다. 이 예제에서는 Go 함수 하나가 도구다.

처음에는 **1~3절**까지만 따라가도 된다. Go 1.25 이상과 저장소가 있으면 여기까지는 API 키 없이 실습할 수 있다. 모든 명령은 저장소 루트에서 실행한다.

## 1. 첫 요청에 파일 내용이 들어 있을까?

먼저 예상해 보자. `-workspace`로 폴더를 지정하면 하네스가 그 안의 파일을 미리 읽어서 모델에 보낼까?

```sh
go -C custom-harness run ./cmd/harness -dry-run -stream \
  -model gpt-6-luna -web-search disabled -workspace testdata/workspace \
  -prompt 'fixture.txt에서 deployment_env 값만 읽어서 답해 줘.'
```

`-dry-run`은 첫 모델 요청의 JSON을 출력하고 멈춘다. `-stream`은 HTTP 서버와 같은 스트리밍 설정을 고른다. 출력에서 다음 세 곳만 찾는다.

| 필드 | 누가 정하나 | 눈으로 확인할 것 |
| --- | --- | --- |
| `instructions` | 하네스 | 기본 지침에 파일 내용을 신뢰하지 말라는 문장이 추가된다. |
| `input` | 사용자가 보낸 문장을 하네스가 변환 | 사용자 메시지 한 개가 있다. 파일의 실제 값은 없다. |
| `tools` | 하네스 | `read_file`이라는 이름과 필수 인자 `path`의 형식이 있다. |

이제 명령에서 `-workspace testdata/workspace`만 지우고 다시 실행한다. 기본 설정에서는 `read_file`이 사라진다. **질문은 같아도 모델이 선택할 수 있는 행동은 설정에 따라 달라진다.** 실제 값은 [예제 파일](../testdata/workspace/fixture.txt)에 있다.

[ReadFile](../internal/harness/read_file.go#L18)을 열면 이 역할 분담이 한 화면에 보인다. `Definition`은 모델에 전달할 사용 설명이고, `Call`은 하네스가 실행할 함수다.

## 2. 한 요청 안에서 무슨 일이 일어날까?

아래는 같은 질문을 로컬 HTTP 서버에서 실제 모델로 실행했을 때 관찰한 순서다. 설명을 위해 호출 ID와 메시지를 단순화했다.

```mermaid
sequenceDiagram
    participant U as 호출자
    participant H as Go 하네스
    participant M as 모델
    participant F as 파일 읽기 함수
    U->>H: POST /v1/run (prompt)
    H->>M: 1차 요청 · 질문과 도구 설명
    M-->>H: function_call · read_file, fixture.txt, call_A
    H->>F: 경로와 인자를 검사하고 파일 읽기
    F-->>H: deployment_env=staging-lab
    H->>M: 2차 요청 · 이전 입력과 모델 출력, call_A의 결과
    M-->>H: staging-lab
    H-->>U: JSON 응답과 누적 사용량
```

첫 번째 모델 응답의 핵심은 “이 함수를 이 인자로 실행해 달라”는 요청이다. Go 코드가 [작업 폴더 안의 경로인지 검사하고 파일을 읽은 뒤](../internal/harness/read_file.go#L50), 결과에 같은 `call_id`를 붙인다. 모델이 한꺼번에 두 파일을 요청해도 어떤 결과가 어느 요청에 해당하는지 구분할 수 있다.

**두 번째 호출에서 모델이 아는 것이 늘어난 이유**는 하네스가 다음 요청의 `input`을 이렇게 만들었기 때문이다.

```text
기존 입력         사용자 질문
+ 직전 모델 출력   function_call(call_A, read_file, fixture.txt) 등 원래 출력 항목
+ 도구 실행 결과   function_call_output(call_A, 파일에서 읽은 내용)
= 다음 요청의 input
```

첫 JSON에 `store: false`가 있어도 이 방식으로 한 작업 안에서 맥락을 이어간다. 별도의 `POST /v1/run`을 보내면 새 작업이 시작된다. 앞선 작업의 대화가 자동으로 붙지 않는다.

### 세 가지 숫자를 따로 세기

| 단위 | 이 예제에서 | 세는 방법 |
| --- | --- | --- |
| 작업(job) | 1개 | 하네스가 받아 실행한 사용자 요청. HTTP 응답의 `X-Job-ID`로 찾는다. |
| 라운드(round) | 2회 | 모델 요청이 시작될 때마다 한 라운드다. |
| 단계(step) | 3개 | 모델 요청 → 로컬 도구 호출 → 모델 요청. [Step 정의](../internal/harness/step.go#L13)를 참고한다. |

“OK만 답해 줘”처럼 첫 모델 응답에 바로 답이 오면 한 라운드로 끝날 수 있다. 반대로 첫 응답에서 파일 두 개를 함께 요청하면 하네스는 두 호출을 차례로 처리하고 결과를 모아서 보낸다. 이 경우에도 두 번째 라운드에서 끝날 수 있다.

## 3. 코드에서 루프를 직접 찾아보자

[loop.go의 runLoop](../internal/harness/loop.go#L102)는 길다. 우선 아래 세 값이 어떻게 바뀌는지만 따라간다.

- `request.Input`에는 다음 모델 요청에 보낼 내용이 쌓인다.
- `state.pending`에는 모델이 요청했고 하네스가 아직 처리하지 않은 함수 호출이 남는다.
- `state.done`은 작업을 끝내도 되는지 표시한다.

아래 표는 방금 본 예제의 실행 순서다. ③에서 ④로 갈 때 파일 위쪽으로 돌아가는 이유는 Go의 `for`문이 다시 시작되기 때문이다.

| 읽는 위치 | 이 순간에 일어나는 일 |
| --- | --- |
| [① 대기 중인 호출 확인](../internal/harness/loop.go#L195-L205) | 처음에는 `pending`이 비어 있어 도구 실행 부분을 건너뛴다. |
| [② 모델 요청](../internal/harness/loop.go#L416) | `respond`가 모델을 호출한다. 응답이 정상적으로 끝난 뒤 함수 요청을 처리한다. |
| [③ 다음 행동 결정](../internal/harness/loop.go#L510-L547) | `function_call`이 있다. 모델 출력 항목을 `Input`에 추가하고 함수 요청을 `pending`에 넣는다. |
| [④ 다시 위로 돌아가 실행](../internal/harness/loop.go#L195-L245) | 이제 `pending`에 항목이 있다. `registry[call.Name]`으로 함수를 찾아 호출한다. |
| [⑤ 결과 연결](../internal/harness/loop.go#L288-L299) | `function_call_output`을 `Input`에 추가하고 처리한 항목을 `pending`에서 뺀다. |
| [⑥ 두 번째 응답 처리](../internal/harness/loop.go#L524-L535) | ②와 ③을 다시 거친다. 이번에는 답이 있고 새 함수 호출이 없어 `done`이 참이 된다. [루프 상단](../internal/harness/loop.go#L181-L194)에서 반환한다. |

여기서 잠깐 멈추고 질문해 보자. **모델이 파일명을 틀렸다면 ⑤에서 어떻게 될까?**

<details>
<summary>예상한 뒤 답 확인하기</summary>

일반적인 파일 읽기 실패라면 하네스는 [오류를 담은 JSON](../internal/harness/loop.go#L260-L275)을 같은 호출의 결과로 넣는다. 다음 라운드의 모델은 다른 파일을 시도하거나 확인하지 못했다고 답할 수 있다. 연결 취소나 전체 마감 초과처럼 실행 자체를 멈춰야 하는 상황은 따로 처리한다.

</details>

### API 키 없이 두 번째 입력 검증하기

```sh
go -C custom-harness test -count=1 -v ./internal/harness \
  -run '^TestRunSendsToolResultsAfterOriginalOutputItems$'
```

[이 테스트](../internal/harness/loop_test.go#L19-L103)는 모델 역할을 하는 로컬 모의 서버를 사용한다. 파일 읽기는 실제 Go 함수가 수행한다. 첫 응답에서 정상 경로와 폴더 밖 경로를 **함께** 요청한다. 테스트의 `case 2`에서 왜 입력이 여섯 항목이어야 할까?

<details>
<summary>여섯 항목의 순서와 테스트가 증명하는 것</summary>

1. 사용자 메시지
2. 모델이 돌려준 `reasoning` 항목. 하네스가 내용을 해석하지 않고 그대로 전달한다.
3. `fixture.txt` 읽기 요청
4. `../outside.txt` 읽기 요청
5. 첫 호출의 성공 결과
6. 둘째 호출의 경로 거부 오류

같은 테스트가 두 모델 응답의 사용량도 합산한다. 입력 토큰은 10 + 20 = 30, 출력 토큰은 4 + 8 = 12다. 모두 테스트가 지정한 값이다. 이 테스트는 하네스가 주어진 호출을 처리하는 방식을 검증한다. 실제 모델이 어떤 행동을 선택할지는 별도 실험으로 확인한다.

</details>

**첫 공부는 여기서 마쳐도 된다.** 그림을 닫고 “누가 파일을 열었나?”, “두 번째 모델 요청에는 무엇이 더 들어갔나?”, “왜 세 번째 모델 요청이 없었나?”에 답해 보자.

## 4. 루프 바깥은 궁금한 순서대로 읽기

| 질문 | 찾아갈 코드와 관찰할 점 |
| --- | --- |
| 서버를 켤 때 무엇이 정해지나? | [main.go](../cmd/harness/main.go#L187-L214)에서 모델, 웹 검색, 작업 폴더, 스트리밍 설정을 확인한다. [기본 도구 목록](../cmd/harness/tools.default.json)과 [toolEnabled](../cmd/harness/run.go#L151)를 비교한다. |
| 사용자의 HTTP 요청은 어떻게 루프에 도착하나? | [runPrompt](../internal/httpapi/handler.go#L98-L160)의 `h.run`에 [serve](../cmd/harness/server.go#L18-L31)가 함수를 연결한다. 이 함수가 [runConfig.run](../cmd/harness/run.go#L280-L292)을 거쳐 `harness.Run`을 부른다. |
| 내 서버와 모델 서버는 무엇을 주고받나? | 내 서버는 `POST /v1/run`으로 `prompt`를 받는다. [NewTextRequest](../internal/responses/responses.go#L56)가 모델용 요청을 만들고 [respond](../cmd/harness/run.go#L327)가 `/v1/responses`를 호출한다. [모델 응답 스트림](../internal/responses/stream.go#L23)은 Go가 소비하고 사용자에게는 [최종 JSON](../cmd/harness/server.go#L57)을 보낸다. |
| 왜 파일을 읽었는데 HTTP 응답에 `toolCalls`가 없나? | [agentResponse](../cmd/harness/server.go#L72-L101)가 공개하는 호출 목록에는 로컬 `read_file`이 빠진다. `-events`로 남긴 기록에서 HTTP의 `X-Job-ID`와 같은 `run_id`를 찾아 `tool.started`와 `tool.finished`를 확인한다. |
| 루프가 끝났다고 답이 맞다는 뜻인가? | 종료 조건은 모델 응답의 형태를 본다. 정답과 도구 사용 조건은 별도 프로그램인 [Go 평가기의 grade](../cmd/eval/grade.go#L108)가 검사한다. 매 요청에서 독립적인 채점 모델이 실행되지는 않는다. |
| 무엇이 무한 반복을 막나? | [모델 요청 상한](../internal/harness/loop.go#L537-L542)은 24회, [작업 마감](../internal/budget/budget.go)은 120초다. 추가로 점수 예산을 설정하면 [남은 예산에 따라 도구를 제한하고 최종 답변 기회를 남긴다](../internal/harness/budget.go#L33-L94). |

실패를 조사할 때는 [HTTP 처리 코드](../internal/httpapi/handler.go#L139-L180)부터 본다. 다른 작업이 실행 중이면 새 요청에 503을 반환한다. 실행 오류는 502, 전체 시간 초과는 504로 구분한다. 502만으로는 어느 단계가 실패했는지 알 수 없으므로 같은 작업의 서버 오류와 이벤트를 함께 본다.

## 5. 선택 실습 · 도구가 실패한 작업도 성공할까?

[T04](../../evals/development/T04.json)는 기본 파일이 없으면 대체 파일을 사용하라고 요청한다. 실행 전 예상한 모델 요청 횟수와 파일 읽기 횟수를 적어 본다.

아래 명령은 실제 모델을 호출하므로 비용이 발생한다. 하네스를 직접 실행하면 [환경 변수와 `.env`를 순서대로 확인](../README.md#cli-테스트)한다. 반면 Go 평가기의 로컬 실행에는 셸 환경 변수 `OPENAI_API_KEY`가 필요하다. 평가기는 프로젝트의 `.env`를 직접 읽지 않는다. `-model`에는 계정에서 사용할 수 있는 모델을 지정한다.

```sh
study_dir=$(mktemp -d)
go -C custom-harness build -o "$study_dir/harness" ./cmd/harness
go -C custom-harness build -o "$study_dir/eval" ./cmd/eval
"$study_dir/eval" run -cases evals/development/T04.json \
  -harness "$study_dir/harness" -model gpt-6-luna \
  -revision study-local -out "$study_dir/result"
cat "$study_dir/result/T04.json"
```

평가기가 임시 작업 폴더와 로컬 HTTP 서버를 준비하고 `/v1/run`으로 질문을 보낸다. 결과에서 다음 세 곳을 비교한다.

| 확인할 곳 | 해석할 질문 |
| --- | --- |
| `run.agent_response.response` | 모델이 어떤 값을 답했나? |
| `run.evidence` | `model_requests`, `failed_reads`, `successful_reads`가 내 예상과 같은가? |
| `evaluation.status`와 `reason` | 정답과 실행 조건을 모두 충족했나? 증거가 빠진 것은 없나? |

한 번의 실제 실행에서는 모델 요청 3회, 파일 읽기 실패 1회, 성공 1회로 통과했다. 모델 호출 횟수는 달라질 수 있다. [평가기의 이벤트 수집 코드](../cmd/eval/capture.go#L40)는 파일명까지 기록하지 않는다. 따라서 이 결과로는 읽기 성공과 실패가 있었다는 사실까지 확인할 수 있다. 어떤 파일을 먼저 열었는지까지 증명하려면 무엇을 더 관찰해야 할까?

## 6. 다음 공부를 고르는 기준

지금 설명하기 어려운 질문을 하나만 고른다. 코드를 바꾸기 전에 **예상 → 관찰 → 예상이 빗나간 이유**를 세 줄로 적어 본다.

- **같은 질문인데 왜 도구가 달라질까?** [웹 검색과 Playwright](../README.md#playwright와-웹-검색)에서 모델 서비스가 실행하는 검색과 하네스가 MCP로 연결하는 브라우저를 비교한다.
- **큰 파일을 읽으면 다음 요청이 얼마나 커질까?** [실행 기록과 근거 재조회](evidence.md)에서 미리보기와 `evidence_read`의 관계를 본다.
- **서버가 꺼지면 어떤 상태가 남을까?** [CLI 체크포인트](memory-checkpoint.md)와 [HTTP 작업 저장 설계](supabase.md)를 구분한다. 지금 HTTP 요청은 SQLite에서 자동 재개되지 않는다.
- **한 번 잘한 행동을 계속 잘할까?** [평가 가이드](../../evals/README.md)에서 같은 문제를 반복하고 결과를 비교하는 방법을 본다.
