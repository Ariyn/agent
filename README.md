# Agent Harness

같은 작업을 **TypeScript 기반 Codex SDK 서비스**와 **Go로 직접 구현한 에이전트 하네스**에 요청하고, 도구 호출 과정과 최종 결과를 비교하는 프로젝트입니다.

실행 루프를 설계할 때 다룬 질문은 두 가지입니다. 검색 도중 연결이 끊기면 이미 쓴 예산을 어떻게 계산할까? 작업을 재개할 때 어떤 호출을 다시 실행해도 될까? 이 결정을 코드로 제어하고 검증하기 위해 Go에서 Responses API를 직접 호출하는 실행 루프를 만들었습니다.

[실험 결과](#실험-결과) · [로컬 실행](#로컬-실행) · [Go 하네스 가이드](custom-harness/README.md) · [SDK 실행 가이드](docs/sdk.md)

## 실행 구조

두 서비스는 같은 `POST /v1/run` 요청을 받습니다. 호출자는 포트만 바꿔 같은 프롬프트를 보낼 수 있습니다. SDK는 요청마다 새 스레드를 만들고, Go 하네스는 모델 응답을 읽어 도구를 실행한 뒤 그 결과를 다음 모델 요청에 포함합니다.

```mermaid
flowchart LR
    Client["클라이언트 · 평가 실행기"] -->|8080| SDK["TypeScript · Codex SDK"]
    Client -->|8081| Go["Go · HTTP 서버"]
    SDK --> Runtime["Codex 런타임"]
    Go --> Loop["모델과 도구 실행 루프"]
    Runtime <--> API["OpenAI Responses API"]
    Loop <--> API
    Runtime <--> Browser["Playwright MCP"]
    Loop <--> Tools["도구 레지스트리"]
    Tools <--> Browser
    Tools <--> Local["로컬 파일 읽기"]
    Loop --> OTel["OpenTelemetry"]
```

웹 검색은 모델이 사용하는 내장 도구입니다. 브라우저가 필요한 작업은 두 구현 모두 [Playwright MCP 서버](src/playwright-mcp.ts)를 사용합니다. Go의 파일 읽기는 작업 디렉터리를 지정했을 때만 활성화됩니다.

## 실행 중 어떤 결정을 내리는가

| 상황 | Go 하네스의 동작 | 구현과 검증 |
| --- | --- | --- |
| 검색 응답이 중간에 끊김 | 호출 전에 예산을 예약합니다. 실제 사용량을 확인할 수 없는 검색 점수는 따로 집계해 다시 쓰지 않습니다. | [예산 처리](custom-harness/internal/harness/budget.go) · [테스트](custom-harness/internal/harness/budget_test.go) |
| 외부 도구가 일시적으로 실패함 | 읽기 전용 도구에 재시도 정책을 지정할 수 있습니다. 재시도 전 남은 시간과 예산을 확인합니다. | [재시도 정책](custom-harness/internal/harness/retry.go) · [테스트](custom-harness/internal/harness/retry_test.go) |
| 한 응답에서 MCP 도구 추가와 실행을 함께 요청함 | 현재 응답의 호출은 기존 도구 목록으로 처리합니다. 변경된 목록은 다음 모델 요청부터 적용합니다. | [도구 갱신](custom-harness/cmd/harness/round_tools.go) · [테스트](custom-harness/cmd/harness/round_tools_test.go) |
| CLI 작업이 호출 도중 종료됨 | SQLite에 저장한 단계부터 재개합니다. 파일은 다시 읽을 수 있지만 실행 여부가 불확실한 모델 요청은 보류합니다. | [복구 로직](custom-harness/internal/harness/recovery.go) · [테스트](custom-harness/internal/harness/recovery_test.go) |

실행 과정을 따라가려면 [HTTP 요청 처리](custom-harness/internal/httpapi/) → [실행 루프](custom-harness/internal/harness/loop.go) → [Responses API 클라이언트](custom-harness/internal/responses/) 순으로 읽을 수 있습니다. [관측성 코드](custom-harness/internal/telemetry/)는 작업별 로그와 트레이스를 연결하고 실행 지표를 수집합니다.

## 실험 결과

2026년 12월 11일에 두 서비스를 별도 포트에서 같은 모델(`gpt-6-luna`)로 실행했습니다. 브라우저 조작 시험은 서비스마다 작업 보드를 초기화한 뒤 진행했습니다.

| 작업 | Go 하네스 | Codex SDK |
| --- | --- | --- |
| 작업 보드 읽기 → 추가 → 완료 | 14.5초 · 완료 확인 | 20.9초 · 완료 확인 |
| 공식 문서 검색 | 6.5초 · 링크 반환 | 9.4초 · 링크 반환 |
| 웹 검색 후 로컬 페이지 제목 확인 | 9.1초 · 검색 후 페이지 읽기 순서 확인 | 15.4초 · 두 도구 호출 확인 |
| 제품 구성·가격·재고 조사 | 90.6초 · 품질 5/8점 | 두 번 모두 120초 제한 도달 · HTTP 504 |

**요청 완료와 답변 품질을 따로 평가했습니다.** 긴 조사에서 Go 서비스는 HTTP 200을 반환했지만 제품 구성품 하나를 누락했고, 배송비 포함 여부와 판매처 확인 시점도 일부만 명시했습니다. SDK는 완료된 답변이 없어 채점하지 않았습니다.

표의 시간은 개별 실행에서 관측한 값입니다. 표본이 적고 두 런타임의 검색 설정에 따라 외부 접근 범위가 달라질 수 있어, 일반적인 성능 차이를 판단하려면 반복 측정이 필요합니다.

[실험 조건과 원본 기록](custom-harness/docs/roadmap.md#5단계-검증-기록) · [평가 기준](evals/necron-parade-ready.json) · [평가 실행기](evals/run.py)

## 로컬 실행

### API 키 없이 첫 요청 살펴보기

Go 1.25 이상이 필요합니다. 저장소 루트에서 실행하세요. `-dry-run`은 모델을 호출하지 않고 첫 요청 JSON을 출력합니다. `tools`에서 파일 읽기 도구의 입력 형식을 확인할 수 있습니다.

```sh
go -C custom-harness run ./cmd/harness -dry-run \
  -model gpt-6-luna -web-search disabled -workspace testdata/workspace \
  -prompt 'fixture.txt의 배포 환경 이름을 알려줘.'
```

### HTTP 서비스 실행

```sh
(umask 077; test -f .env || cp .env.example .env)
openssl rand -hex 32
```

루트 `.env`에 `OPENAI_API_KEY`를 설정하고, 위에서 생성한 값을 `AGENT_API_TOKEN`에 넣습니다. Go 서비스를 실행하려면 계정에서 사용할 수 있는 모델 ID를 `CODEX_MODEL`에 지정합니다. SDK 서비스도 이 값을 사용합니다.

| 서비스 | 준비 및 실행 | 요청 예제 |
| --- | --- | --- |
| Go · 8081 | `go -C custom-harness run ./cmd/harness -env-file ../.env -listen 127.0.0.1:8081` | [curl로 호출](custom-harness/README.md#http-서비스) |
| TypeScript · 8080 | Node.js 24 이상에서 `pnpm install --frozen-lockfile` 후 `pnpm start` | [Node.js로 호출](docs/sdk.md#로컬-실행) |

두 서비스 모두 `GET /healthz`로 상태를 확인할 수 있습니다. `POST /v1/run`은 Bearer 토큰과 JSON 본문 `{"prompt":"..."}`을 받아 `response`와 `usage`를 반환합니다. 요청 본문은 최대 16 KiB, 동시 실행은 인스턴스당 1건, 실행 시간은 최대 120초입니다.

### 테스트

```sh
go -C custom-harness test ./...

pnpm install --frozen-lockfile
pnpm typecheck
PLAYWRIGHT_BROWSERS_PATH=0 pnpm exec playwright install --only-shell chromium
pnpm test:browser
```

[로컬 작업 보드](docs/sdk.md#로컬-작업-보드)에서 브라우저 조작을 재현하거나 [검색 평가 가이드](docs/sdk.md#검색-에이전트-평가)를 따라 두 서비스의 결과를 비교할 수 있습니다.

## 구현 범위와 다음 과제

- **작업 재개** · [SQLite 체크포인트](custom-harness/docs/memory-checkpoint.md)는 Unix 환경에서 기본 도구를 쓰는 CLI 작업에서 사용할 수 있습니다. [HTTP 작업 저장과 재개](custom-harness/docs/supabase.md)는 설계 단계입니다.
- **완료 판단** · [계획과 완료 기준을 먼저 만드는 실험](custom-harness/docs/plan-and-acceptance-experiment.md)을 진행했습니다. [계획 생성](custom-harness/docs/planner.md)과 [실행 근거 수집](custom-harness/docs/evidence.md)을 하네스에 통합하는 작업은 남아 있습니다.
