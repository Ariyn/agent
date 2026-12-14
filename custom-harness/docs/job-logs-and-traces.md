# 잡 단위 로그와 트레이스 설계

선택된 잡은 수락부터 자원 정리까지의 구조화 로그를 VictoriaLogs에 보내고, 같은 실행을 Jaeger에서 하나의 트레이스로 본다. 두 신호는 Go 하네스에서 한 번 정한 샘플링 결정을 공유한다. 메트릭은 모든 잡에서 집계한다. [관측성 개요와 메트릭](observability.md)

## 잡 식별과 샘플링

- HTTP는 인증과 요청 검증을 마치고 실행 슬롯을 확보한 시점, CLI는 실행 옵션과 환경을 확인한 시점에 `job_id`를 발급한다. 설정 읽기와 MCP 준비가 그 뒤에 진행되므로 모델 요청 전 실패도 같은 잡으로 추적할 수 있다. 기존 JSONL에는 같은 값을 `run_id`로 쓴다. HTTP는 수락한 잡의 응답 헤더 `X-Job-ID`로 식별자를 반환한다. 504에서도 이 헤더로 로그를 찾을 수 있다. [HTTP 요청 처리](../internal/httpapi/handler.go) · [Go 실행 진입점](../cmd/harness/run.go)
- 샘플링 비율은 0~100%를 0.01% 단위로 설정한다. `SHA-256(job_id)`의 앞 8바이트를 빅엔디언 정수로 읽고, 10,000으로 나눈 나머지가 설정한 기준값보다 작으면 선택한다. 예를 들어 5%의 기준값은 500이다. 결과를 잡 컨텍스트에 한 번 저장해 로그 전송과 루트 스팬 샘플러가 같이 읽는다. 스팬 자식은 부모의 결정을 따른다. [OpenTelemetry 트레이스 샘플러](https://opentelemetry.io/docs/specs/otel/trace/sdk/#parentbased)
- 잡마다 SDK가 발급한 `trace_id`를 쓴다. 수신 HTTP 요청에 유효한 상위 트레이스 컨텍스트가 들어오면 새 잡 루트에 스팬 링크로 연결한다. 잡 단위 샘플링은 새 루트에서 적용한다. 이번에 선택되지 않은 실패 잡의 건수와 중단 단계는 전수 메트릭에서 확인한다. [OpenTelemetry 스팬 링크](https://opentelemetry.io/docs/specs/otel/trace/api/#link) · [OpenTelemetry 헤드 샘플링](https://opentelemetry.io/docs/concepts/sampling/#head-sampling)

## VictoriaLogs 구조화 로그

선택된 잡의 로그는 단계별 계측 지점에서 함께 생성한다. `seq`는 원격으로 보낼 잡 로그에 부여하는 1부터 시작하는 연번이다. 시각은 UTC로 기록하고, `elapsed_ms`와 `duration_ms`는 단조 시계로 구한다. OTLP의 `TraceId`와 `SpanId`에는 현재 스팬 컨텍스트를 넣는다. VictoriaLogs 기본 매핑에서 이 값은 `trace_id`, `span_id` 필드로 조회된다. [OpenTelemetry 로그 데이터 모델](https://opentelemetry.io/docs/specs/otel/logs/data-model/) · [VictoriaLogs OTLP 필드 매핑](https://docs.victoriametrics.com/victorialogs/data-ingestion/opentelemetry/)

| 계측 지점 | 남기는 내용 |
| --- | --- |
| `run.started`, `prepare.started/finished` | 실행 방식, 모델, 시간 예산, 도구 준비 상태. MCP 연결과 `tools/list`는 서버별로 전송 방식, 소요 시간, 결과를 남김 |
| `model.started/finished`, `model.first_text` | 라운드, 모델, 제공한 도구 이름, 제공자가 반환한 요청·응답 ID, 왕복 시간, 첫 텍스트 수신 시점, 입력·출력·캐시 입력 토큰, 모델 종료 상태 |
| `tool.started/finished` | `call_id`, 도구 유형, 서버, 도구 이름, 마스킹한 인자·결과, 소요 시간, 오류 분류 |
| `web_search.action`, `web_search.completed` | Responses에서 관측한 검색 호출 ID, 동작 유형, 검색어와 반환된 출처 정보 |
| `tools.refreshed`, `tools.refresh_failed` | 설정 저장 결과와 현재 실행 반영 결과, 변경 전후 사용 가능한 도구 이름, 갱신 시간, 갱신에 반영한 관리 호출의 `call_ids` |
| `cleanup.started/finished`, `run.finished` | 세션 정리 결과, 최종 응답 또는 중단 원인, 중단이 발생한 단계, 실행 시간과 라운드·토큰 합계 |

아래는 도구 호출이 끝났을 때 VictoriaLogs에서 조회할 필드 예시다.

```json
{
  "_time": "2026-12-12T03:04:15.735Z",
  "_msg": "MCP tool finished",
  "severity_text": "INFO",
  "event": "tool.finished",
  "job_id": "job-example",
  "trace_id": "5b8efff798038103d269b633813fc60c",
  "span_id": "eee19b7ec3c1b174",
  "seq": "17",
  "stage": "tool",
  "round": "2",
  "call_id": "call_example",
  "tool_kind": "mcp",
  "server": "inventory",
  "tool": "lookup_stock",
  "elapsed_ms": "735",
  "duration_ms": "84",
  "outcome": "completed"
}
```

모델 입력·최종 출력, 도구 인자·결과와 오류 메시지는 내보내기 전에 마스킹한다. 인증 헤더, 키, 토큰, 암호화된 추론 데이터는 기록 대상에서 제외한다. 본문 필드당 16 KiB까지 남기고, 자른 경우 `payload_truncated`와 원래 바이트 수를 기록한다. 모델 응답은 첫 텍스트 시점과 모은 텍스트로 남기고, 중간에 끊긴 스트림은 그 시점까지 수집한 본문과 종료 상태를 기록한다.

`VL-Stream-Fields`는 `service.name`과 `deployment.environment.name`으로 지정한다. `job_id`, `trace_id`, `span_id`, `call_id`는 일반 검색 필드에 둔다. [VictoriaLogs 스트림 필드](https://docs.victoriametrics.com/victorialogs/keyconcepts/) · [VictoriaLogs OTLP 설정](https://docs.victoriametrics.com/victorialogs/data-ingestion/opentelemetry/)

## Jaeger 스팬 구조

```text
harness.job
├── harness.prepare
│   ├── mcp.connect
│   └── mcp.list_tools
├── harness.round
│   ├── model.request
│   ├── tool.call
│   └── tools.refresh
└── harness.cleanup
```

- 루트 `harness.job`에는 `job_id`, 실행 방식, 최종 `outcome`, 중단 `stage`와 `reason`을 둔다. 중단 단계는 정리를 시작하기 전에 확정한다. 루트는 취소와 타임아웃에서도 자원 정리가 끝난 뒤 닫는다.
- `harness.round`는 한 모델 요청에서 해당 응답의 도구 호출과 도구 목록 갱신까지를 묶는다. `model.request`는 요청 전송부터 응답 또는 스트림 종료까지, `tool.call`은 모델이 요청한 도구 호출 전체를 측정한다. 재시도 정책이 설정된 도구는 `tool.attempt` 하위 스팬에서 시도 번호와 결과를 볼 수 있다. 예산이나 시간 때문에 재시도를 건너뛰면 `tool.retry_skipped` 로그에 사유를 남긴다. 내장 검색 동작의 내부 소요 시간 대신, 제공자가 반환한 동작을 모델 요청에 대응하는 로그에 남긴다.
- 스팬 이름은 고정하고 모델·서버·도구 이름과 `call_id`, `response_id`는 스팬 속성으로 남긴다. 컨트롤하는 HTTP MCP 서버에는 W3C `traceparent`를 전파할 수 있다. 로컬과 STDIO 도구는 하네스에서 호출 경계를 스팬으로 기록한다. [OpenTelemetry 컨텍스트 전파](https://opentelemetry.io/docs/concepts/context-propagation/)

## 전송과 조회

Go에서 배치 전송하고, Collector는 로그를 VictoriaLogs에, 스팬을 Jaeger에 보낸다. 전송 큐와 재시도는 잡의 결과와 별도로 처리한다. CLI 종료와 HTTP 서비스의 정상 종료 시에는 잡의 종료 기록을 만든 뒤 별도 마감 시간 안에서 전송을 마무리한다. 큐 적재 실패와 전송 실패는 Collector 자체 메트릭으로 감시한다. [Collector 큐와 재시도](https://opentelemetry.io/docs/collector/resiliency/) · [전송 실패 지표](observability.md#메트릭)

HTTP 응답의 `X-Job-ID`로 VictoriaLogs를 열고 시간 범위를 좁힌다. `seq` 기준으로 정렬해 준비, 모델, 도구의 순서를 확인하고, 로그의 `trace_id`를 Jaeger에서 열어 단계별 시간을 본다. 종료 기록이 빠졌거나 연번이 끊기면 같은 시간대 전송 지표를 함께 확인한다. [LogsQL 필터와 정렬](https://docs.victoriametrics.com/victorialogs/logsql/) · [Jaeger 조회 API](https://www.jaegertracing.io/docs/2.23/architecture/apis/#read-apis)

```text
_time:1h job_id:="job-example" | sort by (seq)
```

## 검증 기준

1. 고정 ID로 샘플링을 반복해 재현성을 확인한다. 샘플 여부가 다른 두 잡의 메트릭은 모두 집계한다. 로그·트레이스에는 선택된 잡 한 건만 남고, 그 잡의 로그와 루트 및 하위 스팬은 같은 ID로 연결된다.
2. MCP 준비와 모델 응답에서 각각 검증용 마감 시간을 넘긴다. HTTP 504의 `X-Job-ID`로 조회할 수 있고, 로그와 루트 스팬에는 각각 `mcp_prepare`와 `model`이 중단 단계로 표시된다.
3. 한 잡에서 MCP 추가·호출·제거를 수행한다. `call_id`로 도구 로그와 스팬을 연결할 수 있고, 로그에서 설정 저장과 다음 라운드 반영 결과를 확인한다.
4. 예시 비밀값이 든 인자와 결과, 중간에 끊긴 스트림, 전송 장애를 각각 시험한다. 비밀값은 마스킹되고 중단 기록은 조회되며, 전송 장애는 잡 결과와 별도로 나타난다.
