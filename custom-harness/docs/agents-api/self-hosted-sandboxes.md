# Agents API Self-hosted sandboxes

## 요약

- 자체 실행 환경에서 `codex exec-server`가 명령·파일·로컬 MCP 요청을 처리한다. 환경 ID와 제한된 환경 키로 등록하고, 실행기가 시작한 아웃바운드 WebSocket에서 요청과 결과를 교환한다.
- 한 세션에는 전용 환경 ID와 실행기가 필요하다. 환경 이미지는 재사용할 수 있다. 실행기는 연결이 끊기면 재연결하고, 애플리케이션이 환경의 준비와 종료를 관리한다.
- 가이드는 워크스페이스에 접근하는 실행기용 키와 애플리케이션의 일반 OpenAI API 키를 분리한다. 자체 호스팅 운영자는 실행 환경에 남아야 할 파일도 관리한다.

## 자체 하네스에서 확인할 점

전송 연결 복구와 실행 결과 확정을 별개의 상태로 다룬다. 연결이 끊어지기 직전에 파일을 쓴 작업을 예로 들어, 다시 연결한 실행기가 결과를 조회할 수 있는지와 같은 요청이 중복 실행되지 않는지를 확인한다.

[원문 · Self-hosted sandboxes](https://developers.openai.com/api/docs/guides/agents-api/environments/self-hosted)
