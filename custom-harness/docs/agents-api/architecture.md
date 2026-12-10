# Agents API Architecture

## 요약

- OpenAI가 호스팅하는 Codex 하네스가 모델과 도구 루프를 실행하고 세션을 관리한다. 애플리케이션 서버는 작업 제출, 이벤트 수신, 애플리케이션 등록 함수 처리를 담당한다.
- 실행 환경은 `none`, `openai_hosted`, `self_hosted`로 설정할 수 있다. 별도 실행 환경이 필요한 경우 워크스페이스, 명령 실행, 파일을 그 환경이 제공한다.
- 자체 호스팅을 선택한 애플리케이션은 실행기 준비, 연결, 종료, 필요한 파일 보존을 맡는다. OpenAI가 하네스와 세션을 운영하는 경계는 그대로 적용된다.

## 자체 하네스에서 확인할 점

환경을 별도 구성 요소로 둔다면 실행 요청과 결과, 준비 상태, 취소, 종료를 어떤 인터페이스에 둘지 정한다. 파일 보존과 작업 기록은 재연결이나 프로세스 교체 시 각각 확인한다.

[원문 · Agents API Architecture](https://developers.openai.com/api/docs/guides/agents-api/architecture)
