# Codex Agent

`@openai/codex-sdk`로 요청마다 새 스레드를 실행하는 HTTP 에이전트입니다. 기본 지침은 [src/agent.ts](src/agent.ts)에서 수정합니다. 초기 설정은 임시 작업 디렉터리, 읽기 전용 샌드박스, 셸 및 웹 검색 비활성화를 사용합니다. [공식 Codex SDK 문서](https://developers.openai.com/codex/sdk)

## 로컬 실행

Node.js 24 이상과 pnpm이 필요합니다.

```sh
pnpm install --frozen-lockfile
pnpm typecheck
(umask 077; test -f .env || cp .env.example .env)
```

`.env`에 OpenAI API 키인 `CODEX_API_KEY`와 서비스 호출에 사용할 `AGENT_API_TOKEN`을 설정한 뒤 `pnpm start`를 실행합니다. 토큰은 `openssl rand -hex 32`로 생성할 수 있습니다. 모델을 지정하려면 `CODEX_MODEL`을 설정합니다.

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

## Docker로 실행

```sh
docker build -t codex-agent:local .
docker run --rm -p 127.0.0.1:8080:8080 --env-file .env -e HOST=0.0.0.0 codex-agent:local
```
