# Agent Harness

Go로 OpenAI Responses API를 직접 호출하는 HTTP 에이전트입니다. 모델과 도구의 실행 순서, 예산, 재시도, 중단된 작업의 복구를 하네스에서 관리합니다.

[로컬 실행](#로컬-실행) · [하네스 가이드](custom-harness/README.md)

HTTP 서버에서 [Planner](custom-harness/docs/planner.md)를 사용하려면 `HARNESS_PLANNER_MODE=required`를 설정합니다. 기본값은 `off`입니다. 활성화하면 실행 전 모델을 한 번 더 호출해 계획과 완료 기준을 생성합니다. 유효한 계획을 얻지 못하면 실행을 중단합니다. HTTP 응답의 `usage`에는 두 단계의 사용량이 합산됩니다.

## 실행 구조

```mermaid
flowchart LR
    Client["클라이언트"] -->|8081| Go["Go HTTP 서버"]
    Go --> Loop["모델과 도구 실행 루프"]
    Loop <--> API["OpenAI Responses API"]
    Loop <--> Tools["도구 레지스트리"]
    Tools <--> Browser["Playwright MCP"]
    Tools <--> Local["로컬 파일 읽기"]
    Loop --> OTel["OpenTelemetry"]
```

브라우저 조작이 필요할 때만 [Playwright MCP 서버](src/playwright-mcp.ts)를 사용합니다. 파일 읽기는 작업 디렉터리를 지정했을 때만 활성화됩니다.

## 실행 중 어떤 결정을 내리는가

| 상황 | Go 하네스의 동작 | 구현과 검증 |
| --- | --- | --- |
| 검색 응답이 중간에 끊김 | 호출 전에 예산을 예약합니다. 실제 사용량을 확인할 수 없는 검색 점수는 따로 집계해 다시 쓰지 않습니다. | [예산 처리](custom-harness/internal/harness/budget.go) · [테스트](custom-harness/internal/harness/budget_test.go) |
| 외부 도구가 일시적으로 실패함 | 읽기 전용 도구에 재시도 정책을 지정할 수 있습니다. 재시도 전 남은 시간과 예산을 확인합니다. | [재시도 정책](custom-harness/internal/harness/retry.go) · [테스트](custom-harness/internal/harness/retry_test.go) |
| 한 응답에서 MCP 도구 추가와 실행을 함께 요청함 | 현재 응답의 호출은 기존 도구 목록으로 처리합니다. 변경된 목록은 다음 모델 요청부터 적용합니다. | [도구 갱신](custom-harness/cmd/harness/round_tools.go) · [테스트](custom-harness/cmd/harness/round_tools_test.go) |
| CLI 작업이 호출 도중 종료됨 | SQLite에 저장한 단계부터 재개합니다. 파일은 다시 읽을 수 있지만 실행 여부가 불확실한 모델 요청은 보류합니다. | [복구 로직](custom-harness/internal/harness/recovery.go) · [테스트](custom-harness/internal/harness/recovery_test.go) |

실행 과정을 따라가려면 [HTTP 요청 처리](custom-harness/internal/httpapi/) → [실행 루프](custom-harness/internal/harness/loop.go) → [Responses API 클라이언트](custom-harness/internal/responses/) 순으로 읽을 수 있습니다. [관측성 코드](custom-harness/internal/telemetry/)는 작업별 로그와 트레이스를 연결하고 실행 지표를 수집합니다.

## GHCR 이미지

`main`에 푸시하면 GitHub Actions가 Go 테스트와 HTTP 컨테이너 점검을 거쳐 Linux amd64 및 arm64 이미지를 게시합니다. 태그에는 전체 커밋 SHA를 사용합니다. [공개 GHCR 이미지](https://github.com/Ariyn/agent/pkgs/container/agent)는 로그인 없이 내려받을 수 있습니다. 게시가 완료된 커밋에서 아래 명령을 실행합니다. 호스트 환경에 `OPENAI_API_KEY`, `AGENT_API_TOKEN`, `OPENAI_MODEL`을 먼저 설정하세요.

```sh
docker run --rm -p 127.0.0.1:8081:8081 \
  -e OPENAI_API_KEY -e AGENT_API_TOKEN -e OPENAI_MODEL \
  "ghcr.io/ariyn/agent:sha-$(git rev-parse HEAD)"
```

직접 빌드하려면 저장소 루트에서 `docker build -t harness:local .`을 실행합니다. 위 명령의 이미지 이름을 `harness:local`로 바꾸면 됩니다.

상태 확인 주소는 `http://127.0.0.1:8081/healthz`입니다. 기본 이미지에는 Go 실행 파일과 CA 인증서만 포함합니다. Playwright MCP에는 별도의 브라우저 실행 환경이 필요합니다.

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

루트 `.env`에 `OPENAI_API_KEY`를 설정하고, 위에서 생성한 값을 `AGENT_API_TOKEN`에 넣습니다. 계정에서 사용할 수 있는 모델 ID를 `OPENAI_MODEL`에 지정합니다.

```sh
go -C custom-harness run ./cmd/harness -env-file ../.env -listen 127.0.0.1:8081
```

[HTTP 호출 예제](custom-harness/README.md#http-서비스)를 참고하세요. `GET /healthz`로 상태를 확인할 수 있습니다. `POST /v1/run`은 Bearer 토큰과 JSON 본문 `{"prompt":"..."}`을 받아 `response`와 `usage`를 반환합니다. 요청 본문은 최대 16 KiB, 동시 실행은 인스턴스당 1건, 실행 시간은 기본 120초이며 HTTP 자동 보완을 활성화하면 최대 150초입니다.

### 테스트

```sh
go -C custom-harness test ./...
```

브라우저 통합 테스트에는 Node.js 24 이상과 pnpm이 필요합니다.

```sh
pnpm install --frozen-lockfile
pnpm typecheck
PLAYWRIGHT_BROWSERS_PATH=0 pnpm exec playwright install --only-shell chromium
pnpm test:browser
```

[브라우저 테스트 환경](custom-harness/README.md#playwright와-웹-검색) · [검색 평가 실행기](evals/run.py)

## 구현 범위와 다음 과제

- **작업 재개** · [SQLite 체크포인트](custom-harness/docs/memory-checkpoint.md)는 Unix 환경에서 기본 도구를 쓰는 CLI 작업에서 사용할 수 있습니다. [HTTP 작업 저장과 재개](custom-harness/docs/supabase.md)는 설계 단계입니다.
- **완료 판단** · [계획과 완료 기준을 먼저 만드는 실험](custom-harness/docs/plan-and-acceptance-experiment.md)을 진행했습니다. [계획 생성](custom-harness/docs/planner.md)과 [실행 근거 수집](custom-harness/docs/evidence.md)을 하네스에 통합하는 작업은 남아 있습니다.
