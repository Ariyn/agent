# Custom Harness

Go 1.25 이상에서 실행한다. 모델 요청은 `POST https://api.openai.com/v1/responses`로 직접 보낸다.

## 실행 원칙

**작업은 기본적으로 [HTTP 서비스](#http-서비스)에 `POST /v1/run` 요청을 보내 실행한다.** 새 기능을 설계하고 구현할 때도 HTTP 요청 경로를 우선한다. CLI에서 프롬프트를 직접 실행하는 방식은 테스트용으로만 사용한다.

## CLI 테스트

저장소 루트에서 실행한다. `-dry-run`을 붙이면 API를 호출하지 않고 요청 본문을 출력한다.

```sh
go -C custom-harness run ./cmd/harness -model gpt-6-luna -web-search disabled -prompt 'Reply with only OK.'
go -C custom-harness run ./cmd/harness -model gpt-6-luna -web-search disabled -prompt 'Reply with only OK.' -dry-run
```

CLI는 현재 디렉터리의 `.env`를 읽는다. `custom-harness`에 `.env`가 없으면 저장소 루트의 `.env`를 사용한다. `-env-file`로 경로를 직접 지정할 수 있다. `OPENAI_API_KEY`는 프로세스 환경을 먼저 확인하고, 값이 없으면 `.env`에서 읽는다. 모델은 `-model`, 프로세스 환경, `.env` 순으로 확인하며 환경과 파일에서는 `OPENAI_MODEL`, `CODEX_MODEL`을 지원한다.

기본 출력은 최종 답변의 텍스트다. `-json`을 붙이면 마지막 모델 응답의 토큰 사용량과 출력 항목을 포함한 API 응답 전체를 확인할 수 있다. `-instructions`로 기본 지침을 바꿀 수 있다.

## CLI 체크포인트와 재개

Unix에서 기본 도구를 쓰는 CLI 잡은 SQLite에 Step마다 상태를 저장할 수 있다. 아래 예시는 저장소 루트에서 실행한다. 첫 실행의 표준 오류에 표시된 `job_id`를 `JOB_ID` 셸 변수에 넣는다.

```sh
go -C custom-harness run ./cmd/harness --checkpoint-db jobs.db \
  --model gpt-6-luna --workspace testdata/workspace --budget-file budget.example.json \
  --prompt 'fixture.txt의 배포 환경 이름을 알려줘'
go -C custom-harness run ./cmd/harness --checkpoint-db jobs.db --resume "$JOB_ID"
```

- `checkpoint_saved=N`이 출력되면 N번째 Step까지 저장됐다. 재개 시 저장된 모델, 도구 입력, 작업 폴더, 예산과 최초 마감 시각을 유지한다. 진행 중인 잡에는 API 키가 필요하다. 완료된 잡은 API 키 없이 저장된 답변을 출력한다.
- 새 프로세스는 기존 잡 ID로 새 트레이스를 시작한다. 같은 잡을 동시에 실행하면 잠금 오류를 반환한다. 실행 중 DB 옆의 `.lock` 파일을 지우지 않는다. 프로세스 종료 시 잠금은 자동 해제된다.
- 원본 입력과 도구 출력이 평문으로 저장된다. 작업 폴더 밖의 비공개 경로에 DB를 두고 직접 만든 신뢰할 수 있는 DB만 재개한다. HTTP 서비스, MCP와 사용자 정의 도구 목록은 이 모드에서 지원하지 않는다.
- 호출 전 저장한 `checkpoint_running`만 남아 있으면 `read_file`은 다시 읽고 모델 요청은 보류한다. 첫 저장 전에는 재개할 상태가 없다. [체크포인트 동작과 제약](docs/memory-checkpoint.md)

## 요청 JSON

```json
{
  "model": "gpt-6-luna",
  "instructions": "You are an engineering assistant. Respond in the user's language and state any assumptions that affect your answer.",
  "input": [
    {
      "type": "message",
      "role": "user",
      "content": [
        {
          "type": "input_text",
          "text": "Reply with only OK."
        }
      ]
    }
  ],
  "stream": false,
  "store": false
}
```

`instructions`에는 하네스 지침을 넣고 `input`에는 사용자 메시지를 구조화된 항목으로 넣는다. `stream: false`는 응답 전체를 JSON으로 받고, `store: false`는 나중에 API로 조회할 모델 응답을 저장하는 옵션을 끈다. API 키는 `Authorization: Bearer …` 헤더로 전달한다. [Responses API 요청 명세](https://developers.openai.com/api/reference/resources/responses/methods/create)

## 읽기 전용 도구

```sh
go -C custom-harness run ./cmd/harness -model gpt-6-luna \
  -workspace testdata/workspace -prompt 'fixture.txt의 배포 환경 이름을 알려줘.'
```

`-workspace`를 지정하면 요청에 `read_file`의 함수 정의가 추가된다. `-dry-run`을 붙이면 이 정의까지 포함한 첫 요청을 볼 수 있다. 함수는 지정한 디렉터리 내부의 상대 경로로 최대 64 KiB의 UTF-8 일반 파일을 읽으며, 호출 ID와 성공 여부를 표준 오류에 기록한다.

첫 요청에는 아래 필드가 추가된다.

```json
{
  "tools": [
    {
      "type": "function",
      "name": "read_file",
      "description": "Read a UTF-8 text file (at most 64 KiB) from the workspace using a relative path.",
      "parameters": {
        "type": "object",
        "properties": {
          "path": {
            "type": "string",
            "description": "Path relative to the workspace, for example fixture.txt."
          }
        },
        "required": ["path"],
        "additionalProperties": false
      },
      "strict": true
    }
  ],
  "include": ["reasoning.encrypted_content"]
}
```

모델이 `function_call`을 내보내면 하네스가 인자를 확인하고 파일을 읽는다. 다음 `input`은 기존 입력, 직전 모델 출력 항목, 호출별 결과 순서로 구성한다. 호출이 여러 개면 모델이 반환한 순서대로 실행한다. 모델이 새 호출 없이 응답을 완료하면 루프가 끝난다. 한 실행은 모델 요청 최대 24회, 전체 제한 시간은 120초다. [Function calling](https://developers.openai.com/api/docs/guides/function-calling)

```json
{
  "type": "function_call_output",
  "call_id": "call_example",
  "output": "{\"path\":\"fixture.txt\",\"text\":\"deployment_env=staging-lab\\n\"}"
}
```

## 스트리밍과 실행 기록

CLI에 `-stream`을 붙이면 모델의 SSE 텍스트를 받는 대로 표시한다. `-events /tmp/harness-events.jsonl`은 실행 ID와 일련번호가 붙은 모델 요청, 텍스트 조각, 검색, 도구 시작·종료, 최종 상태를 JSONL로 추가한다. 도구는 해당 모델 응답이 정상 완료된 뒤에 실행한다. `-json`을 같이 사용하면 표준 출력은 최종 API JSON으로 유지된다.

CLI의 종료 신호와 HTTP 연결 종료는 실행 컨텍스트를 취소한다. HTTP 서버는 Responses API의 SSE를 내부적으로 소비하고 기존 호출자에게 JSON으로 응답한다.

메트릭과 잡별 로그·트레이스의 수집 설계는 [관측성 문서](docs/observability.md)를 참고한다.

## Playwright와 웹 검색

저장소 루트에서 기존 Playwright를 준비한 뒤 로컬 작업 보드를 시작한다.

```sh
PLAYWRIGHT_BROWSERS_PATH=0 pnpm exec playwright install --only-shell chromium
python3 test/fixtures/browser-board.py
```

다른 셸에서 같은 작업 보드를 읽는다.

```sh
PLAYWRIGHT_ORIGIN=http://127.0.0.1:8767 go -C custom-harness run ./cmd/harness \
  -model gpt-6-luna -stream -prompt 'read_page로 http://127.0.0.1:8767/의 제목을 알려줘.'
```

`PLAYWRIGHT_ORIGIN`을 설정하면 실행마다 기존 [Playwright MCP 서버](../src/playwright-mcp.ts)를 STDIO로 연결한다. `read_page`와 화면 관찰·스크롤·입력·클릭은 기존 서버의 오리진 규칙을 따르며 관찰과 조작은 실행 중 같은 탭을 사용한다. 모듈 디렉터리 밖에서 바이너리를 실행할 때는 `-playwright-mcp`로 스크립트 경로를 지정할 수 있다.

웹 검색은 `-web-search` 또는 `CODEX_WEB_SEARCH_MODE`로 설정한다. 미지정 시 CLI의 기본값은 `disabled`이고 HTTP 서버의 기본값은 `live`다. `live`는 외부 웹 접근을 허용한다. `cached`와 `indexed`는 Responses API의 캐시·인덱스 전용 모드로 실행한다. Codex의 `indexed`는 검색 인덱스가 허용하는 외부 접근도 지원하므로 Go의 `indexed`가 허용하는 접근 범위는 더 좁다. [Responses 웹 검색](https://developers.openai.com/api/docs/guides/tools-web-search), [Codex 웹 검색](https://learn.chatgpt.com/docs/web-search)

웹 검색을 켜면 모델 응답 한 건당 Responses 내장 도구 호출 상한은 기본 12회다. `-max-tool-calls`로 조정할 수 있고, `-max-tool-calls 0`은 API 기본 동작을 사용한다. JSONL의 `web_search.action`은 도구 호출 단위이고, `web_search.completed`는 검색어 단위다. [Responses API 요청 명세](https://developers.openai.com/api/reference/resources/responses/methods/create)

라이브 검색의 `web_fetch`는 이번 실행에서 관측한 공개 HTTPS URL을 쿼리 문자열까지 그대로 받는다. `focus`는 유니코드 문자 128개까지이며 빈 문자열이면 처음부터 읽는다. 입력 오류(`invalid_arguments`, `invalid_url`, `focus_too_long`, `source_not_observed`)는 도구 자체의 5회 한도를 차감하지 않는다. 전체 실행 예산은 별도로 적용한다. 관측하지 않은 주소라면 기존 검색 결과에서 정확한 주소를 다시 선택한다.

유효한 조회는 캐시 적중과 네트워크 실패를 포함해 5회까지 허용한다. 이후에는 `fetch_limit_exceeded`를 반환한다. 접근 정책 위반은 `source_disallowed`, 통신 실패는 `network_error`, HTTP 상태 오류는 `http_error`, 본문 문제는 `unsupported_content`, `content_too_large`, `empty_content`로 구분한다. 모델에는 JSON의 `error`로, 실행 로그에는 `tool.finished`의 `fetch_error`로 기록한다.


### 잡 예산

`-budget-file`에 [JSON 설정 예시](budget.example.json)처럼 총점과 행동별 양의 정수 가중치를 지정한다. 예시의 총점은 60점이다. CLI와 HTTP 서버는 실행마다 새 잔액을 만들고, 전체 마감 120초와 실행 루프의 모델 요청 최대 24회도 적용한다.

```sh
go -C custom-harness run ./cmd/harness -budget-file budget.example.json \
  -stream -web-search live -events /tmp/harness-budget.jsonl \
  -prompt '최신 네크론 배틀포스의 구성과 국내 판매처를 조사해줘.'
```

- 점수는 잡의 실행량을 제한하는 단위다. `consumed_credits`는 한도에서 차감한 총점으로, 확인된 시도의 점수(`spent`)와 미확정 검색 점수(`unconfirmed_credits`)를 더한 값이다. 잡이 끝나도 미확정분을 사후 정산하지 않는다.
- 준비, 모델 요청, 로컬·내부 도구, MCP 연결, MCP 목록 조회 페이지, MCP 도구 호출을 같은 예산에서 뺀다. 실행 전에 확인하고, 이미 시작한 시도는 실패해도 청구한다. 도구 사용을 거절하면 해당 호출 결과로 사유를 전달한다.
- 웹 검색은 호출 가능한 수만큼 미리 확보하고, 응답당 한도와 잔액으로 계산한 값 중 작은 값을 `max_tool_calls`로 보낸다. 검색과 페이지 열기, 페이지 내 찾기를 각각 1회로 센다. 정상 수신한 응답은 실행이 끝난 항목으로 정산하며, 응답 수신이 중단되면 확인된 호출만 사용액(`spent`)에 포함한다. 미확정 예약분(`unconfirmed_credits`)은 잔액(`remaining`)에서 제외해 다시 쓰지 못하게 한다. 기존 `web_calls_charged_unconfirmed` 필드는 미확정 호출 수를 나타낸다. 제공자가 허용치보다 많은 실행을 반환하면 초과 호출 수를 기록하고 탐색을 닫는다.
- 최종 답변용 모델 요청 한 회분과 `final_answer_seconds`를 확보한다. 탐색 예산이 부족하거나 이 시간에 진입하면 도구를 닫고, 확보한 근거와 완료된 도구 결과를 바탕으로 답을 작성한다. 마지막 모델 요청 슬롯도 이 전환에 사용할 수 있다. 탐색 중 이미 최종 답변을 받으면 예약분은 잔액으로 남는다.
- `-events`의 `budget.finished`에서 잡의 총점·사용량·잔액, 행동별 호출 수·차감액, 최종 답변 전환 사유를 확인한다. 샘플링된 잡의 OpenTelemetry 로그와 트레이스에는 행동별 차감과 전환도 남는다.

`-budget-file`을 지정하지 않으면 기존 시간, 모델 요청 횟수, 응답당 도구 호출 제한을 사용한다.

#### 사용자 설정과 실행 중 변경 설계

현재 하네스는 CLI 또는 HTTP 서버를 시작할 때 JSON 정책을 읽는다. 이후에는 아래 규칙에 따라 사용자 설정과 실행 중 변경을 지원한다.

- 잡을 시작할 때 해당 요청의 설정, 사용자 기본값, 운영 기본값 순으로 예산을 선택한다. 최초 운영 기본값은 60점으로 두고, 요청한 총점과 가중치를 운영 정책 범위 안에서 검증한다. 기본값을 바꾸면 이후 시작하는 잡부터 적용한다.
- 실행 중에는 사용자가 승인한 변경이나 운영 정책이 허용한 자동 조정을 해당 잡에 적용한다. 새 한도는 이미 사용한 점수, 진행 중인 행동에 예약한 점수, 최종 답변에 필요한 점수를 모두 감당해야 한다. 이미 확보한 최종 답변 시간도 보호한다.
- 가중치 변경은 변경 이후에 시작한 행동부터 적용한다. 진행 중인 행동은 시작할 때 확보한 가중치로 정산한다. 최종 답변 단계에 들어간 뒤에는 예산이 늘어도 탐색을 재개하지 않는다.
- 잡 로그에 변경 전후 설정과 변경을 요청한 주체, 사유, 적용 시점, 잔액을 기록한다.

## 도구 선언

CLI와 HTTP 서비스는 같은 [기본 선언](cmd/harness/tools.default.json)을 사용한다. 실행자가 `-tools-file`을 지정하면 해당 JSON으로 도구 목록을 교체한다. `local`은 Go의 `handler`로 연결하고, `hosted`는 Responses 내장 도구를 요청에 추가한다. `mcp`는 선언의 `server`에서 원격 `tool`의 스키마를 조회해 모델에게 `name`으로 노출한다.

```json
{
  "mcp_servers": {
    "playwright": {"transport": "stdio", "preset": "playwright"},
    "remote": {"transport": "streamable_http", "url": "https://tools.example.com/mcp"}
  },
  "tools": [
    {"name": "read_file", "kind": "local", "handler": "read_file"},
    {"name": "read_page", "kind": "mcp", "server": "playwright", "tool": "read_page"},
    {"name": "lookup", "kind": "mcp", "server": "remote", "tool": "lookup"},
    {"name": "web_search", "kind": "hosted", "type": "web_search"}
  ]
}
```

- `stdio`는 서버 프로세스의 표준 입력과 출력에 연결한다. Playwright 프리셋은 `PLAYWRIGHT_ORIGIN`과 `-playwright-mcp` 설정을 사용한다. 다른 STDIO 서버는 `preset` 대신 `command`와 선택적인 `args`를 지정한다. 자식 프로세스에는 `PATH`를 전달한다.
- `streamable_http`는 `url`에 지정한 MCP 엔드포인트에 연결한다. 현재 설정은 별도 인증 헤더 없이 동작하는 엔드포인트를 지원한다. 두 전송 방식 모두 도구 목록 조회와 호출에는 같은 MCP 메서드를 사용한다. [MCP 전송 명세](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)

`read_file`은 `-workspace`가 있어야 활성화된다. Playwright 프리셋은 `PLAYWRIGHT_ORIGIN`을 설정해야 활성화된다. `web_search`는 기존 웹 검색 모드와 호출 상한을 적용한다. `-dry-run`은 MCP 서버에서 도구 스키마를 조회한 뒤 Responses 요청을 출력한다.

### 도구별 재시도

`-tools-file`의 `tools` 목록에서 읽기 전용 Streamable HTTP MCP 도구에 `retry`를 지정할 수 있다. 예를 들어 위 목록의 `lookup` 선언을 다음처럼 수정한다.

```json
{
  "name": "lookup",
  "kind": "mcp",
  "server": "remote",
  "tool": "lookup",
  "retry": {
    "read_only": true,
    "max_attempts": 2,
    "on": ["connection_refused", "connect_timeout"],
    "backoff_ms": 500
  }
}
```

운영자가 읽기 전용임을 확인한 도구에 `read_only`를 설정한다. `max_attempts: 2`는 최초 호출과 재시도 한 번을 뜻한다. 위 오류가 연결을 얻기 전에 발생하면 지정한 시간만큼 기다려 재시도한다. 연결을 얻은 뒤의 오류는 모델에 전달한다. `retry`를 생략하면 한 번 호출한다.

재시도 대기 전과 호출 직전에 잡의 남은 시간과 예산을 확인한다. 실제 시도마다 도구 가중치가 차감되며, 재시도가 차단되면 첫 오류를 모델에 전달한다. JSONL의 `tool.attempt.finished`와 `tool.retry_skipped`에서 각 시도와 생략 사유를 확인할 수 있다. 모델에는 원래 호출 ID로 결과 한 건을 전달한다.

### 내부 도구로 MCP 추가 및 제거

`-manage-tools`와 기존 `-tools-file`을 함께 지정하면 하네스가 모델에 `mcp_add`와 `mcp_remove`를 제공한다. 등록 목록을 새로 시작하려면 도구 파일에 `{"tools":[]}`를 저장한다. `-listen`과 함께 쓰면 서비스 토큰으로 인증된 요청에도 관리 도구가 노출된다.

```sh
go -C custom-harness run ./cmd/harness -model gpt-6-luna \
  -tools-file tools.json -manage-tools \
  -prompt 'https://tools.example.com/mcp를 inventory 서버로 등록하고 lookup을 lookup_stock으로 노출해줘.'
```

`mcp_add`는 `server`, 추가할 `tools`의 노출 이름 `name`과 서버 도구 이름 `tool`, 새 HTTP 서버의 `connection`을 받는다. 기존 서버의 도구를 등록할 때는 `connection`을 생략한다. STDIO 서버의 실행 명령은 도구 파일에서 미리 지정한다.

서버의 도구 목록을 확인한 뒤 서버와 도구 설정을 함께 저장한다. 같은 설정을 반복하면 `already_exists`를 반환하며, 이름 충돌이나 검증 실패 시 기존 설정을 보존한다.

`mcp_remove`에 `{"server":"inventory"}`를 전달하면 해당 서버와 연결된 모든 도구 선언을 함께 삭제한다. 관리 모드에서는 서버가 응답하지 않아도 제거할 수 있다. 이미 제거된 서버를 다시 요청하면 `already_absent`를 반환한다.

추가와 제거는 같은 실행의 **다음 모델 라운드**부터 적용된다. 모델 응답 하나에서 함께 요청된 호출들은 그 응답에 사용한 도구 목록으로 처리한다. 이후 모델에 보낼 도구 정의와 실행 레지스트리를 함께 갱신하고 기존 MCP 연결을 재사용한다. 제거한 서버의 연결은 갱신 시점에 닫는다.

관리 도구의 `activation: "pending"`은 저장된 설정의 반영이 대기 중임을 뜻한다. 갱신에 실패하면 해당 실행은 기존 도구 목록을 사용하고, 모델에 실패를 알린다. JSONL의 `tools.refreshed`와 `tools.refresh_failed`로 결과를 확인할 수 있다.

## HTTP 서비스

저장소 루트에서 다음 명령으로 기존 `.env`가 없을 때만 예시 파일을 복사한다.

```sh
(umask 077; test -f .env || cp .env.example .env)
```

루트 `.env`의 `OPENAI_API_KEY`에 OpenAI API 키를, `AGENT_API_TOKEN`에 `openssl rand -hex 32`로 생성한 값을 넣는다. 아래 예제는 서버와 클라이언트가 같은 파일을 읽도록 서버에 루트 파일을 명시한다.

```sh
go -C custom-harness run ./cmd/harness -model gpt-6-luna \
  -env-file ../.env -listen 127.0.0.1:8081 -events /tmp/harness-http-events.jsonl
```

다른 터미널에서 저장소 루트로 이동해 실행한다. 괄호 안에서만 직접 작성한 셸 호환 `.env`를 읽는다. 서버를 실행한 환경에서 `AGENT_API_TOKEN`을 별도로 지정했다면 같은 값을 사용한다.

```sh
curl -fsS http://127.0.0.1:8081/healthz
(
  . ./.env || exit 1
  : "${AGENT_API_TOKEN:?Set AGENT_API_TOKEN in .env}"
  printf 'Authorization: Bearer %s\n' "$AGENT_API_TOKEN" |
    curl -fsS http://127.0.0.1:8081/v1/run \
      -H @- -H 'Content-Type: application/json' \
      -d '{"prompt":"Reply with only OK."}'
)
```

`POST /v1/run`은 `response`와 전체 모델 왕복의 `usage`를 반환한다. [웹 검색과 도구](docs/evidence.md)를 사용하면 각각 `webSearches`, `toolCalls`도 포함한다. 서비스는 요청 본문 16 KiB, 인스턴스당 동시 실행 1건, 요청당 120초 제한과 기존 오류 응답을 적용한다.

`go -C custom-harness test ./...`로 도구 왕복, 파일 경계, SSE와 취소, HTTP 계약을 검증할 수 있다. [검색 평가 실행기](../evals/run.py)는 기본적으로 로컬 8081 포트의 `/v1/run`을 호출한다. 이어지는 실습은 [로드맵](docs/roadmap.md)을 참고한다.
