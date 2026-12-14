# Go 하네스 관측성 설계

시작점은 실행을 수락하고 도구를 준비하기 직전이다. 이때 잡 ID를 발급하고, 모델 요청과 도구 호출을 거쳐 세션 정리를 마칠 때까지 같은 ID를 사용한다. 기존 JSONL의 `run_id`와 관측성의 `job_id`는 같은 값이다. 현재 `-events`가 기록하는 모델·도구 라운드와 MCP 갱신 상태를 계측 지점으로 재사용한다. [실행 진입점](../cmd/harness/run.go) · [실행 이벤트](../internal/harness/loop.go)

## MELT 구성

| 신호 | 수집 범위 | 저장소 |
| --- | --- | --- |
| Metrics | 모든 잡의 속도, 처리량, 토큰, 실패와 호출량 | VictoriaMetrics |
| Events | 기존 실행 이벤트를 구조화 로그와 스팬의 계측 지점으로 사용 | — |
| Logs | 선택된 잡의 준비부터 종료까지 전체 단계 | VictoriaLogs |
| Traces | 로그와 동일하게 선택된 잡의 루트 스팬과 하위 스팬 | Jaeger |

Go 하네스는 OpenTelemetry로 계측하고 OTLP로 Collector에 보낸다. Collector에서 신호별로 라우팅한다. VictoriaMetrics의 메트릭 경로는 `/opentelemetry/v1/metrics`, VictoriaLogs의 로그 경로는 `/insert/opentelemetry/v1/logs`다. Jaeger는 OTLP/gRPC 또는 OTLP/HTTP의 `/v1/traces`를 받는다. [VictoriaMetrics OTLP](https://docs.victoriametrics.com/victoriametrics/integrations/opentelemetry/) · [VictoriaLogs OTLP](https://docs.victoriametrics.com/victorialogs/data-ingestion/opentelemetry/) · [Jaeger OTLP](https://www.jaegertracing.io/docs/2.23/architecture/apis/)

## 로컬 연결

세 백엔드가 실행 중인 환경에서 [Collector 설정](../observability/collector.yaml)을 사용한다. 아래 예시는 VictoriaMetrics와 VictoriaLogs의 단일 노드, Jaeger와 Collector가 같은 호스트에 있는 경우다.

```sh
export VICTORIAMETRICS_OTLP_ENDPOINT=http://127.0.0.1:8428/opentelemetry/v1/metrics
export VICTORIALOGS_OTLP_ENDPOINT=http://127.0.0.1:9428/insert/opentelemetry/v1/logs
export JAEGER_OTLP_ENDPOINT=http://127.0.0.1:14318/v1/traces
otelcol --config custom-harness/observability/collector.yaml
```

이 예시에서는 Jaeger의 `4318` 포트를 호스트 `14318`에 연결하고, Collector가 호스트 `4318`에서 하네스를 받는다. Collector와 백엔드를 다른 환경에서 실행할 때는 해당 네트워크 주소에 맞게 설정한다. [Collector 구성](https://opentelemetry.io/docs/collector/configuration/)

```sh
go -C custom-harness run ./cmd/harness -model gpt-6-luna \
  -prompt 'Reply with only OK.' -web-search disabled \
  -otlp-endpoint http://127.0.0.1:4318 -telemetry-sample-percent 100
```

`OTEL_EXPORTER_OTLP_ENDPOINT`, `HARNESS_TELEMETRY_SAMPLE_PERCENT`, `HARNESS_TELEMETRY_ENVIRONMENT`는 실행 환경과 `.env`에서 읽는다. 기본 샘플링 비율은 10%, 환경 이름은 `local`이다. 설정한 Collector 주소로 메트릭은 전수 전송하고 로그와 트레이스는 잡별로 선택한다. CLI의 잡 ID는 표준 오류, 서비스의 잡 ID는 `X-Job-ID` 응답 헤더에서 확인한다.

## 메트릭

아래 이름은 Go의 OpenTelemetry 계측 이름이다. 소요 시간은 단조 시계로 초 단위 측정하고, 히스토그램에서 p50과 p95를 본다. 준비나 갱신에 포함된 MCP 소요 시간은 중첩되므로 단계별 시간을 합산할 때 유의한다. 카운터는 일정 시간 동안의 증가량으로 처리량이나 실패율을 계산한다.

| 지표 | 유형 | 레이블 | 측정 시점과 의미 |
| --- | --- | --- | --- |
| `harness.job.duration` | 히스토그램 · `s` | `outcome` | 수락한 잡의 준비 직전부터 정리 완료까지의 전체 시간 |
| `harness.stage.duration` | 히스토그램 · `s` | `stage`, `outcome` | 일반 준비, MCP 연결과 도구 목록 조회, 모델 왕복, 도구 호출, 목록 갱신, 세션 정리의 각 소요 시간 |
| `harness.job.first_text_latency` | 히스토그램 · `s` | — | 잡 시작부터 첫 스트리밍 텍스트 델타 수신까지. 텍스트 델타를 수신한 실행에 기록 |
| `harness.job.finished` | 카운터 · 잡 | `outcome` | 수락한 잡이 종료될 때 한 번 증가. 전체 종료 처리량과 성공 처리량을 조회 |
| `harness.job.active` | UpDownCounter · 잡 | — | 잡을 수락하면 증가하고 정리가 끝나면 감소. 현재 동시 실행 수 |
| `harness.job.rejected` | 카운터 · 요청 | `reason` | `busy`로 수락하지 못한 요청. 종료된 잡 수와 별도로 집계 |
| `harness.model.tokens` | 카운터 · 토큰 | `direction`, 선택적 `model` | 사용량이 반환된 모델 요청마다 `input`과 `output`을 누적 |
| `harness.model.cached_input_tokens` | 카운터 · 토큰 | 선택적 `model` | 모델 응답의 캐시 입력 토큰을 누적. 전체 입력의 부분집합이며 캐시 비율은 같은 기간의 두 합계로 계산 |
| `harness.job.stopped` | 카운터 · 잡 | `stage`, `reason` | 타임아웃, 취소, 모델 라운드 제한, 오류로 중단된 잡을 한 번 집계 |
| `harness.job.model_rounds` | 히스토그램 · 요청 | — | 잡 종료 시 실제로 시작한 모델 API 왕복 횟수 |
| `harness.job.tool_calls` | 히스토그램 · 호출 | `tool_kind` | 잡 종료 시 유형별로 시작한 호출 수. 실제 재시도도 한 건으로 집계하며, 내장 도구는 관측한 호출 항목을 센다 |
| `harness.web_search.actions` | 카운터 · 동작 | `action` | 내장 웹 검색의 `search`, `open_page`, `find_in_page` 등을 호출 ID 단위로 집계 |
| `harness.web_search.queries` | 카운터 · 검색어 | — | 한 검색 동작에 포함된 검색어 개수의 합 |
| `harness.mcp.operations` | 카운터 · 작업 | `operation`, `outcome` | MCP 서버 준비와 도구 목록 갱신의 성공·실패. 잡이 계속 진행되는 갱신 실패도 집계 |

`stage`는 `prepare`, `mcp_prepare`, `model`, `tool`, `refresh`, `cleanup`으로 고정한다. `outcome`은 `completed`, `failed`, `timeout`, `cancelled`로 통일한다. `reason`에는 `deadline_exceeded`, `cancelled`, `model_round_limit`, `model_error`, `tool_setup_error`, `other`, `busy`처럼 정해진 값만 사용한다. `tool_kind`는 `local`, `mcp`, `hosted`, `internal`을, `operation`은 `prepare`와 `refresh`를 쓴다. `action`의 새 값은 `other`로 묶는다.

`job_id`, `trace_id`, URL, MCP 서버나 도구의 동적 이름, 오류 본문은 잡 상세를 조회할 때 쓰는 로그 필드 또는 스팬 속성이다. 메트릭 레이블은 제한된 값으로 유지하고, `model`은 비교할 모델 집합이 정해진 경우에만 쓴다. VictoriaMetrics는 기본적으로 OTLP 리소스 속성을 메트릭 레이블로 올리므로 공통 리소스 속성도 `service.name`, `deployment.environment.name` 등 운영에 필요한 항목으로 제한한다. [카디널리티](https://docs.victoriametrics.com/victoriametrics/keyconcepts/) · [OTLP 리소스 속성](https://docs.victoriametrics.com/victoriametrics/integrations/opentelemetry/#resource-attributes)

Collector 자체 메트릭에서는 로그 레코드·스팬·메트릭 포인트별 수신 거부, 전송 큐 적재 실패, 전송 실패를 확인한다. `otelcol_exporter_enqueue_failed_*`와 `otelcol_exporter_send_failed_*`는 각각 큐 적재와 전송 단계의 실패를 나타낸다. 재시도로 전달될 수 있으므로 전송 실패 수와 실제 유실은 구분해 해석한다. [Collector 자체 메트릭](https://opentelemetry.io/docs/collector/internal-telemetry/)

계획과 평가를 실행 흐름에 통합하면 `met`, `unmet`, `unverifiable`을 기준별로 집계한다. 잡의 실행 결과인 `completed`와 완료 기준의 충족률은 별도의 지표로 본다. [계획과 완료 기준 실험](plan-and-acceptance-experiment.md)

## 잡 단위 샘플링과 조회

도구 준비 전에 발급한 `job_id`로 로그와 트레이스의 샘플링을 한 번 결정한다. VictoriaMetrics에서 지연이 증가한 시간대를 찾고, VictoriaLogs에서 잡을 골라 `trace_id`로 Jaeger에서 조회한다. 샘플링 방식, 구조화 로그 필드, 스팬 구조와 실패 검증은 [잡 단위 로그와 트레이스 설계](job-logs-and-traces.md)에 정리했다.

## eBPF 검토

잡 ID, 모델 라운드, 도구 변경의 적용 시점은 Go 코드에서 계측한다. Linux 배포에서 네트워크 원인을 확인할 필요가 생기면 OpenTelemetry eBPF Instrumentation으로 HTTP 지연, TCP 왕복 시간과 재전송을 추가 관찰한다. 평가할 때는 배포 환경의 커널과 BTF, 사용 기능에 필요한 권한을 확인하고 Go에서 기록한 모델·MCP 단계 시간과 비교한다. [OpenTelemetry eBPF 지원 범위](https://opentelemetry.io/docs/zero-code/obi/)

## 첫 구현 확인 기준

1. 샘플링 여부가 다른 두 잡을 실행한다. 두 잡의 속도·처리량·토큰 메트릭이 모두 집계되고, 선택된 잡의 로그와 트레이스는 같은 `job_id`로 조회할 수 있어야 한다.
2. 검증용 HTTP 마감 시간을 모델과 MCP의 개별 단계 제한보다 짧게 설정하고, 모델 응답과 MCP 연결을 각각 지연시킨다. 두 요청이 모두 HTTP 504여도 지연 및 중단 단계가 `model`과 `mcp_prepare`로 구분돼야 한다.
3. 한 잡에서 MCP 도구 등록·호출·제거를 실행한다. 모델 라운드 수와 도구 호출 수가 실행 기록과 일치하고, 샘플링된 잡의 로그와 스팬에는 각 목록 갱신이 보인다.
