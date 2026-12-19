# Codex SDK 서비스 실행 가이드

모든 명령은 저장소 루트에서 실행합니다. [프로젝트 개요](../README.md) · [Go 하네스 실행 가이드](../custom-harness/README.md)

`@openai/codex-sdk`로 요청마다 새 스레드를 실행하는 HTTP 에이전트입니다. 기본 지침은 [src/agent.ts](../src/agent.ts)에서 수정합니다. 임시 작업 디렉터리와 읽기 전용 샌드박스를 사용하며 셸은 비활성화합니다. 내장 웹 검색은 기본적으로 `live`입니다. [공식 Codex SDK 문서](https://developers.openai.com/codex/sdk)

## 로컬 실행

Node.js 24 이상과 pnpm이 필요합니다.

```sh
pnpm install --frozen-lockfile
pnpm typecheck
(umask 077; test -f .env || cp .env.example .env)
```

TypeScript SDK 서비스와 [Go 하네스](../custom-harness/README.md#http-서비스)는 저장소 루트의 `.env`에 설정한 `OPENAI_API_KEY`를 함께 사용합니다. 두 HTTP 서비스 모두 요청 인증에 `AGENT_API_TOKEN`을 사용합니다. `openssl rand -hex 32`로 생성한 값을 이 항목에 넣습니다. 모델을 지정하려면 `CODEX_MODEL`을 설정합니다.

`pnpm start`로 SDK 서비스를 시작한 뒤, 다른 터미널에서 저장소 루트로 이동해 다음 명령을 실행합니다.

```sh
curl -fsS http://127.0.0.1:8080/healthz
node --env-file=.env --input-type=module <<'JS'
const response = await fetch("http://127.0.0.1:8080/v1/run", {
  method: "POST",
  headers: {
    "authorization": `Bearer ${process.env.AGENT_API_TOKEN}`,
    "content-type": "application/json",
  },
  body: JSON.stringify({ prompt: "이 에이전트의 역할을 한 문장으로 소개해줘." }),
});
console.log(response.status, await response.json());
JS
```

`POST /v1/run`은 `response`와 SDK의 `usage`를 반환합니다. 요청 본문은 최대 16 KiB이고, 인스턴스당 한 턴을 최대 120초 동안 실행합니다. 다른 턴이 실행 중이면 `503`을 반환합니다.

## Live 검색과 Playwright 함께 사용

`CODEX_WEB_SEARCH_MODE`는 `live`, `indexed`, `cached`, `disabled`를 받습니다. 공개 웹의 최신 정보와 출처는 내장 검색으로 찾고, 렌더링된 화면을 확인하거나 사이트를 조작할 때는 Playwright를 사용합니다. [Codex 웹 검색 설정](https://learn.chatgpt.com/docs/web-search#configure-local-web-search)

로컬 작업 보드와 함께 쓰려면 아래 두 값을 `.env`에 설정하고 에이전트를 시작합니다.

```dotenv
CODEX_WEB_SEARCH_MODE=live
PLAYWRIGHT_ORIGIN=http://127.0.0.1:8767
```

예제 프롬프트는 “Codex SDK의 웹 검색 옵션을 공식 문서에서 찾아 링크를 달아줘. 이어서 로컬 작업 보드에서 ‘Playwright 통합 검증’의 완료 상태를 확인해줘”입니다.

검색이 활성화된 응답에는 SDK가 보고한 검색 이벤트의 검색어가 `webSearches`에 포함됩니다. Playwright를 설정하면 브라우저 호출은 기존 `toolCalls`에서 확인할 수 있습니다.

## Playwright 도구 실험

Codex는 표준 입출력(STDIO)으로 [Playwright MCP 서버](../src/playwright-mcp.ts)를 시작합니다. MCP의 `tools/list`에서 `read_page`의 입력 스키마를 읽고, `tools/call`로 도구를 호출합니다.

```sh
PLAYWRIGHT_BROWSERS_PATH=0 pnpm exec playwright install --only-shell chromium
```

로컬 `.env`에 `PLAYWRIGHT_ORIGIN=https://example.com`을 추가하고 서비스를 다시 시작합니다. 위 HTTP 예시의 프롬프트를 “Playwright의 read_page로 https://example.com/을 열고 제목과 본문 첫 문장을 알려줘”로 바꿔 실행합니다.

`read_page`는 `{ "url": "https://example.com/" }`을 받아 URL, 제목, 렌더링된 본문 텍스트, 본문이 잘렸는지를 반환합니다. 브라우저는 지정한 오리진의 GET과 HEAD 요청으로 동작하며, 리디렉션은 따라가지 않습니다. 실험이 켜진 경우 HTTP 응답의 `toolCalls`에 MCP 서버명, 도구명, 실행 상태가 포함됩니다.

### 화면 관찰과 조작

브라우저 조작 도구는 한 `POST /v1/run` 동안 같은 탭을 사용합니다. 첫 호출에서 `browser_observe`에 URL을 넘겨 페이지를 엽니다.

| 도구 | 입력과 동작 |
| --- | --- |
| `browser_observe` | `{ url?, query? }`. 현재 뷰포트의 접근성 요소를 역할, 짧은 이름, 요소 참조와 함께 최대 24개 반환합니다. `query`로 결과를 좁힐 수 있습니다. |
| `browser_click` | `{ ref }`. 관찰한 요소를 클릭합니다. |
| `browser_type` | `{ ref, text }`. 관찰한 입력 필드의 텍스트를 바꿉니다. |
| `browser_scroll` | `{ deltaY, ref? }`. 픽셀 단위로 문서를 스크롤합니다. `ref`가 있으면 요소를 포함한 가장 가까운 스크롤 영역을 사용합니다. 양수는 아래로 이동합니다. |

조작 후에는 `browser_observe`를 다시 호출해 새 요소 참조를 받습니다. Codex는 클릭, 입력, 스크롤 도구를 개별 승인 대화 없이 호출합니다. 조작 세션은 지정한 오리진의 HTTP 요청을 허용하므로 폼 제출과 같은 동작도 시도할 수 있습니다. 관찰 범위는 최상위 문서이며, 탭은 에이전트 실행이 끝날 때 닫힙니다.

`pnpm test:browser`는 로컬 테스트 페이지에서 요소 관찰, 입력, 클릭, 스크롤, 이전 참조 거부를 검증합니다.

### 로컬 작업 보드

```sh
python3 test/fixtures/browser-board.py
```

[로컬 작업 보드](http://127.0.0.1:8767/)에서 작업을 추가하고, 스크롤되는 목록에서 상세 대화상자를 열고, 완료 처리할 수 있습니다. 검색, 상태 필터, 실행 기록으로 결과를 확인합니다. 작업과 기록은 서버 프로세스가 실행되는 동안 유지됩니다.

에이전트로 테스트할 때는 `PLAYWRIGHT_ORIGIN=http://127.0.0.1:8767`을 설정합니다. 예제 프롬프트는 “작업 보드에서 브라우저 검증 작업을 추가하고, 목록을 스크롤해 찾은 뒤 상세 화면에서 완료 처리해줘. 완료 필터와 실행 기록에서 결과를 확인해줘”입니다.

## 검색 에이전트 평가

[네크론 퍼레이드 레디 평가 사례](../evals/necron-parade-ready.json)는 질문, 2026년 12월 10일 기준 조사 결과와 출처, 채점 기준을 담고 있습니다. 실행기는 질문만 에이전트에 보내고 응답 원문, 검색·브라우저 기록, 토큰 사용량, 지연을 JSON으로 저장합니다. `AGENT_API_TOKEN`은 실행 환경에 설정합니다.

```sh
python3 evals/run.py --label live-only --out /tmp/necron-live.json
python3 evals/run.py --label live-playwright --out /tmp/necron-playwright.json
python3 evals/run.py --replay /tmp/necron-live.json --out /tmp/necron-live-replayed.json
```

두 평가 사이에 서비스를 재시작해 첫 실행에서는 `PLAYWRIGHT_ORIGIN`을 비우고, 둘째 실행에서는 조사 대상 판매처의 오리진 하나를 설정합니다. 같은 모델·추론 수준·코드 버전을 사용하고, 가격과 재고가 바뀔 수 있으므로 같은 시간대에 반복합니다. `--url`로 별도 인스턴스의 `/v1/run`을 지정해도 됩니다. `--replay`는 네트워크 호출 없이 같은 사례 버전으로 자동 점검을 다시 계산합니다.

제품명, 공식 도메인 링크, 검색·브라우저 호출 수는 자동으로 점검합니다. `review_pending`이면 사례의 네 항목을 각각 0~2점으로 채점하고 결과 JSON의 `manual_review`에 `{"score": 2, "evidence": "응답에서 확인한 문장이나 링크"}` 형태로 기록합니다. 가격과 재고는 실행 시점의 판매처 근거로 판단합니다. 품질 점수와 토큰·지연을 함께 비교하고, `execution_error`는 실행 실패로 집계합니다.

현재 응답은 검색과 브라우저 호출을 두 배열로 반환합니다. 전환 순서를 평가하려면 두 도구의 순서가 보존된 이벤트 기록과, 브라우저에서만 답을 찾을 수 있는 고정 테스트 페이지를 사용합니다.

## Docker로 실행

아래 명령은 SDK 서비스 컨테이너를 실행합니다. Chromium을 사용하는 도구 실험은 위의 로컬 실행 절차를 따릅니다.

```sh
docker build -t codex-agent:local .
docker run --rm -p 127.0.0.1:8080:8080 --env-file .env -e HOST=0.0.0.0 -e PLAYWRIGHT_ORIGIN= codex-agent:local
```
