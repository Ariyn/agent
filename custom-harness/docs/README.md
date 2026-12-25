# Custom Harness 참고 문서

처음 읽는다면 [내 에이전트 이해하기](understanding-my-agent.md)에서 시작한다. 파일을 읽는 요청 하나로 모델과 Go 코드가 주고받는 데이터, 루프의 종료 조건, 결과를 검증하는 방법을 따라간다.

[Agent Harness Engineering](Agent%20Harness%20Engineering%20-%20Pi,%20Codex%20Core,%20Agents%20API,%20Responses%20API.md)에서 참조한 19개 자료를 요약했다. 각 요약에는 해당 자료의 출처와 자체 하네스에서 확인할 사항을 담았다.

[실습 로드맵](roadmap.md)은 Go CLI에서 시작해 당시 Codex SDK 서비스와 비교했던 초기 전환 과정의 기록이다.

[하네스 평가 기준선 설계](../../evals/README.md)는 고정 평가 문제 15개와 반복 측정 및 비교 방법을 정의한다.

[계획과 완료 기준 실험](plan-and-acceptance-experiment.md)은 사전에 생성한 기준으로 Go CLI 검색 결과를 평가한 실행을 기록한다.

[단일 실행 루프와 실행 기록](evidence.md)은 HTTP 요청에서 큰 도구 출력과 웹 자료를 확인하는 방법을 설명한다.

[HTTP 작업을 위한 Supabase 저장소 설계](supabase.md)는 작업 재개와 근거 조회를 위한 저장 방식, 인증 경계, 장애 복구 기준을 정의한다.

실행 지표와 eBPF 검토는 [관측성 설계](observability.md)에, 잡별 샘플링과 기록 형식은 [잡 단위 로그와 트레이스 설계](job-logs-and-traces.md)에 정리했다.

Go로 최소 루프를 읽는 순서는 [Function calling](responses-api/function-calling.md) → [Responses streaming events](responses-api/streaming-events.md) → [Pi agent-loop.ts](pi/agent-loop.md)다.

## Responses API

- [Function calling](responses-api/function-calling.md)
- [Responses streaming events](responses-api/streaming-events.md)
- [Conversation state](responses-api/conversation-state.md)
- [Compaction](responses-api/compaction.md)
- [Tool search](responses-api/tool-search.md)
- [Using tools](responses-api/using-tools.md)
- [Responses API의 컴퓨터 실행 환경](responses-api/computer-environment.md)

## Pi

- [Pi 저장소](pi/overview.md)
- [Pi의 agent-loop.ts](pi/agent-loop.md)
- [Pi의 openai-responses.ts](pi/openai-responses.md)

## Codex Core

- [Unrolling the Codex agent loop](codex-core/unrolling-the-codex-agent-loop.md)
- [Unlocking the Codex harness: App Server](codex-core/app-server.md)
- [Codex 공개 저장소](codex-core/repository.md)

## Agents API

- [Agents API Architecture](agents-api/architecture.md)
- [Agents API Self-hosted sandboxes](agents-api/self-hosted-sandboxes.md)
- [OpenAI API 문서 포털](agents-api/openai-api-docs-index.md)

## 자체 모델 서빙

- [vLLM](model-serving/vllm.md)
- [Hugging Face Transformers](model-serving/transformers.md)
- [XGrammar](model-serving/xgrammar.md)
