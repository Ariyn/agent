# Custom Harness

Go 1.24 이상에서 실행한다. CLI는 `POST https://api.openai.com/v1/responses`에 비스트리밍 요청 한 건을 보낸다.

## 실행

저장소 루트에서 실행한다. `-dry-run`을 붙이면 API를 호출하지 않고 요청 본문을 출력한다.

```sh
go -C custom-harness run ./cmd/harness -model gpt-6-luna -prompt 'Reply with only OK.'
go -C custom-harness run ./cmd/harness -model gpt-6-luna -prompt 'Reply with only OK.' -dry-run
```

CLI는 현재 디렉터리의 `.env`를 읽는다. `custom-harness`에 `.env`가 없으면 저장소 루트의 `.env`를 사용한다. `-env-file`로 경로를 직접 지정할 수 있다. 키는 프로세스 환경을 먼저 확인하고, 각 위치에서 `OPENAI_API_KEY`, `CODEX_API_KEY` 순으로 찾는다. 모델은 `-model`, 프로세스 환경, `.env` 순으로 확인하며 환경과 파일에서는 `OPENAI_MODEL`, `CODEX_MODEL`을 지원한다.

기본 출력은 응답의 텍스트다. `-json`을 붙이면 토큰 사용량과 출력 항목이 담긴 API 응답 전체를 확인할 수 있다. `-instructions`로 기본 지침을 바꿀 수 있다.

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

`go -C custom-harness test ./...`로 요청 형태, 환경 설정, API 오류 처리를 로컬에서 검증할 수 있다. 이어지는 실습은 [로드맵](docs/roadmap.md)을 참고한다.
