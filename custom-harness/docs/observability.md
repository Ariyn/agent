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

## 메트릭

아래 이름은 Go의 OpenTelemetry 계측 이름이다. 소요 시간은 단조 시계로 초 단위 측정하고, 히스토그램에서 p50과 p95를 본다. 카운터는 일정 시간 동안의 증가량으로 처리량이나 실패율을 계산한다.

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
| `harness.job.tool_calls` | 히스토그램 · 호출 | `tool_kind` | 잡 종료 시 유형별로 시작한 호출 수. 내장 도구는 관측한 호출 항목을 센다 |
| `harness.web_search.actions` | 카운터 · 동작 | `action` | 내장 웹 검색의 `search`, `open_page`, `find_in_page` 등을 호출 ID 단위로 집계 |
| `harness.web_search.queries` | 카운터 · 검색어 | — | 한 검색 동작에 포함된 검색어 개수의 합 |
| `harness.mcp.operations` | 카운터 · 작업 | `operation`, `outcome` | MCP 서버 준비와 도구 목록 갱신의 성공·실패. 잡이 계속 진행되는 갱신 실패도 집계 |

`stage`는 `prepare`, `mcp_prepare`, `model`, `tool`, `refresh`, `cleanup`으로 고정한다. `outcome`은 `completed`, `failed`, `timeout`, `cancelled`로 통일한다. `reason`에는 `deadline_exceeded`, `cancelled`, `model_round_limit`, `model_error`, `tool_setup_error`, `other`, `busy`처럼 정해진 값만 사용한다. `tool_kind`는 `local`, `mcp`, `hosted`, `internal`을, `operation`은 `prepare`와 `refresh`를 쓴다. `action`의 새 값은 `other`로 묶는다.

`job_id`, `trace_id`, URL, MCP 서버나 도구의 동적 이름, 오류 본문은 잡 상세를 조회할 때 쓰는 로그 필드 또는 스팬 속성이다. 메트릭 레이블은 제한된 값으로 유지하고, `model`은 비교할 모델 집합이 정해진 경우에만 쓴다. VictoriaMetrics는 기본적으로 OTLP 리소스 속성을 메트릭 레이블로 올리므로 공통 리소스 속성도 `service.name`, `deployment.environment.name` 등 운영에 필요한 항목으로 제한한다. [카디널리티](https://docs.victoriametrics.com/victoriametrics/keyconcepts/) · [OTLP 리소스 속성](https://docs.victoriametrics.com/victoriametrics/integrations/opentelemetry/#resource-attributes)

Collector 자체 메트릭에서는 로그 레코드·스팬·메트릭 포인트별 수신 거부, 전송 큐 적재 실패, 전송 실패를 확인한다. `otelcol_exporter_enqueue_failed_*`와 `otelcol_exporter_send_failed_*`는 각각 큐 적재와 전송 단계의 실패를 나타낸다. 재시도로 전달될 수 있으므로 전송 실패 수와 실제 유실은 구분해 해석한다. [Collector 자체 메트릭](https://opentelemetry.io/docs/collector/internal-telemetry/)

계획과 평가를 실행 흐름에 통합하면 `met`, `unmet`, `unverifiable`을 기준별로 집계한다. 잡의 실행 결과인 `completed`와 완료 기준의 충족률은 별도의 지표로 본다. [계획과 완료 기준 실험](plan-and-acceptance-experiment.md)

## 잡 단위 샘플링과 조회

1. 도구를 준비하기 전에 `job_id`를 발급한다. 설정한 샘플링 비율과 ID의 결정적 해시로 로그·트레이스 수집 여부를 한 번 결정한다.
2. 선택된 잡은 `job_id` 속성이 붙은 루트 스팬과 준비, 모델 요청, MCP 연결 및 호출, 목록 갱신, 정리의 하위 스팬을 보낸다. 모든 하위 스팬은 루트의 샘플링 결정을 따른다.
3. 같은 잡의 구조화 로그에는 `job_id`, `trace_id`, `span_id`, `seq`, 라운드 번호, `call_id`, 단계, 소요 시간, 결과를 기록한다. 모델 요청·응답과 도구 입출력에는 비밀값을 마스킹한다. 스트리밍에서는 첫 텍스트 시점과 최종 출력을 남긴다.
4. VictoriaLogs의 스트림 필드는 서비스와 환경처럼 값의 종류가 적은 필드로 두고, `job_id`와 `trace_id`는 일반 필드로 보관한다. VictoriaMetrics에서 지연이 증가한 시간대를 찾고, 같은 시간대 로그에서 잡을 골라 `trace_id`로 Jaeger에서 조회한다.

샘플링 결정은 잡 시작 시 고정된다. 전체 실패율과 중단 원인은 전수 메트릭으로 확인하고, 선택된 잡은 로그와 트레이스로 내부 흐름을 확인한다. [OpenTelemetry 샘플링](https://opentelemetry.io/docs/concepts/sampling/) · [VictoriaLogs 스트림과 필드](https://docs.victoriametrics.com/victorialogs/keyconcepts/)

## eBPF 검토

잡 ID, 모델 라운드, 도구 변경의 적용 시점은 Go 코드에서 계측한다. Linux 배포에서 네트워크 원인을 확인할 필요가 생기면 OpenTelemetry eBPF Instrumentation으로 HTTP 지연, TCP 왕복 시간과 재전송을 추가 관찰한다. 평가할 때는 배포 환경의 커널과 BTF, 사용 기능에 필요한 권한을 확인하고 Go에서 기록한 모델·MCP 단계 시간과 비교한다. [OpenTelemetry eBPF 지원 범위](https://opentelemetry.io/docs/zero-code/obi/)

## 첫 구현 확인 기준

1. 샘플링 여부가 다른 두 잡을 실행한다. 두 잡의 속도·처리량·토큰 메트릭이 모두 집계되고, 선택된 잡의 로그와 트레이스는 같은 `job_id`로 조회할 수 있어야 한다.
2. 검증용 HTTP 마감 시간을 모델과 MCP의 개별 단계 제한보다 짧게 설정하고, 모델 응답과 MCP 연결을 각각 지연시킨다. 두 요청이 모두 HTTP 504여도 지연 및 중단 단계가 `model`과 `mcp_prepare`로 구분돼야 한다.
3. 한 잡에서 MCP 도구 등록·호출·제거를 실행한다. 모델 라운드 수와 도구 호출 수가 실행 기록과 일치하고, 샘플링된 잡의 로그와 스팬에는 각 목록 갱신이 보인다.
