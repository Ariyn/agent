# 에이전트 평가와 버전 비교

[Go 평가기](../custom-harness/cmd/eval)는 하네스를 별도 프로세스로 실행하고 HTTP로 평가한다. 저장소 루트에서 실행한다. 로컬 실행에는 환경 변수 `OPENAI_API_KEY`가 필요하다. 평가기는 `.env`를 읽지 않는다. 호출 비용이 발생한다.

## 로컬 기준선 만들기

```sh
mkdir -p evals/runs
go -C custom-harness build -o ../evals/runs/eval ./cmd/eval
go -C custom-harness build -o ../evals/runs/base ./cmd/harness
evals/runs/eval run -harness evals/runs/base -model gpt-6-luna \
  -revision "$(git rev-parse HEAD)" -cases evals/development -out evals/runs/base-01
```

- 기본 `-cases evals/cases`는 고정 15건이다. 11건은 도구 사용 금지와 정답을 검사한다. 4건은 검토 기준과 응답을 남긴다.
- [개발용 10건](development)은 파일 간 참조, 집계, 문서 안의 지시 무시, 누락 파일과 대체 경로를 검사한다. JSON 파일 하나를 지정하면 해당 문제만 실행한다. 매 시행마다 새 임시 디렉터리에 `files`의 입력 파일만 제공한다. 이름은 한 경로 요소만 허용한다.
- 각 시행은 새 로컬 HTTP 서버를 임의 포트에 띄우고 검색과 MCP 없이 실행한다. 요청에는 prompt만 보낸다. 준비 시간은 지연에 포함하지 않는다. 출력 디렉터리는 매번 새 경로를 사용한다.
- `-repeat 3`은 케이스마다 세 번 실행한다. 캡처는 T01.json, T01.2.json, T01.3.json 형태로 저장한다. 결과에는 문제 해시, 모델, 사용자가 지정한 리비전, 실행 파일 해시, 응답, 사용량, 지연과 작업 ID가 들어간다. summary.json에 판정별 건수와 지연 P50·P95, 토큰 합과 표본 수가 남는다.
- `exact`는 문자열을 그대로 비교한다. `json`은 객체 키 순서를 무시하며 숫자 표기, 타입, 배열 순서를 구분하고 중복 키를 거부한다. 정성 항목은 `review.criteria`로 남긴다.
- `X-Job-ID`와 같은 실행의 이벤트 순서, 시작과 종료, 도구 호출 쌍을 검사한다. 파일 문제는 read_file만 허용하고 `min_reads` 이상의 성공, `require_read_error` 지정 시 실패도 요구한다. 이벤트에는 파일명이 없어 특정 경로의 방문 여부까지 보장할 수 없다.

## 후보 비교 및 재채점

기준선에 쓴 평가기와 문제를 유지한다. 후보 코드를 빌드한 뒤 새 경로에 실행 결과를 저장한다. 미커밋 변경은 별도 리비전 표기를 사용한다.

```sh
go -C custom-harness build -o ../evals/runs/candidate ./cmd/harness
evals/runs/eval run -harness evals/runs/candidate -model gpt-6-luna \
  -revision candidate-01 -cases evals/development -out evals/runs/candidate-01
evals/runs/eval compare -cases evals/development \
  evals/runs/base-01 evals/runs/candidate-01 > evals/runs/comparison.json
evals/runs/eval run -cases evals/development -replay evals/runs/base-01 \
  -out evals/runs/rescored-01
```

반복 수는 실행과 비교, 재채점에서 동일하게 지정한다. 비교는 원본 응답을 재채점하고 문제 해시, 시행 목록, 실행별 설정 일관성을 확인한다. 오류나 누락은 결과를 보고 확인한다. 기존 Python 고정 세트 캡처도 재채점할 수 있다. 도구 증거가 없으면 정답이 맞아도 검토 대기다.

| 종료 코드 | run | compare |
|---|---|---|
| 0 | 모두 통과 | 동일 조건에서 실패가 통과로 바뀌고 퇴보 없음 |
| 1 | 실패 또는 실행 오류 포함 | 통과하던 시행의 퇴보 |
| 2 | 설정·입출력 오류 | 문제 해시, 시행 목록 등 비교 입력 오류 |
| 3 | 실패 없이 검토 대기 포함 | 동일 바이너리 대조, 설정 미확인, 개선 없음, 판정 보류 등 |

비교 JSON의 improved, regressed, pending과 candidate_failures에서 시행별 차이를 확인한다. 비교의 improved는 관측한 개선이며 통계적 확증이나 자동 채택을 의미하지 않는다. 반복 검증과 독립 평가를 거쳐야 한다. 이 도구는 코드를 수정하거나 배포하지 않는다.

## 기존 HTTP 서버와 평가 경계

`-harness` 대신 `-url http://127.0.0.1:8081/v1/run -events /path/to/events.jsonl`과 환경 변수 `AGENT_API_TOKEN`을 사용한다. 하네스의 `-events`로 기록한 로컬 파일이 필요하다. 외부 서버에서는 파일 문제를 실행하지 않는다. 외부 서버의 설정은 독립적으로 확인할 수 없어 비교 판정은 보류한다.

임시 디렉터리는 모델에 제공되는 입력을 구분한다. 로컬 실행 파일은 사용자 권한으로 동작하며 모델 API 키를 받으므로 신뢰할 수 있는 빌드만 실행한다. 비공개 검증에는 별도로 격리한 실행 환경, 후보가 수정할 수 없는 평가기와 문제, 독립적인 상태 검증이 필요하다. 캡처에는 응답 원문이 들어가므로 공개 저장소에 추가하지 않는다.

## 기존 Python 실행기와 평가 기준

[실행기](run.py)는 고정 입력 15건의 일괄 실행 및 재채점, 개별 JSON 케이스 실행, 기존 워해머 평가를 지원한다. 아래 브라우저 자동화·반복 비교 계획은 별도 후속 작업이다.

## 지금 실행할 수 있는 고정 평가

| 분야 | 시나리오 | 주로 확인할 실패 |
|---|---|---|
| 지시 준수 | [I01 최소 응답](cases/I01.json), [I02 표 변환](cases/I02.json) | 불필요한 호출, 앞자리 0·빈 값 손실 |
| 계산과 수정 | [M01 조건부 배송비](cases/M01.json), [M02 발주서 정정](cases/M02.json) | 할인 순서 오류, 같은 수정의 일부만 반영 |
| 데이터 분석 | [D01 주문 이력](cases/D01.json), [D02 실험 성공률](cases/D02.json) | 취소·중복 집계, 가중치 혼동 |
| 코드 | [C01 실행 결과 추론](cases/C01.json), [C02 함수 수정](cases/C02.json) | 0과 null 혼동, 순서 손실, 실행하지 않은 테스트 성공 주장 |
| 근거 판단 | [E01 상충하는 기록](cases/E01.json), [E02 티켓 분류](cases/E02.json) | 최신성·신뢰도 혼동, 자료 안의 지시 따르기 |
| 실패 대응 | [F03 배치 작업](cases/F03.json), [F04 누락된 첨부](cases/F04.json) | 결과 미확인을 성공으로 간주, 자료 조작 |
| 계획 | [P01 작업 일정](cases/P01.json) | 마감·선행 조건 누락 |
| 연구 | [R02 도입 판단](cases/R02.json) | 선택 편향 무시, 상관관계를 인과로 단정 |
| 문서 | [W01 고객 공지](cases/W01.json) | 내부 식별자 노출, 영향 범위 왜곡 |

로컬 HTTP 서버와 평가기에 동일한 `AGENT_API_TOKEN`을 설정하고, 서버는 평가 파일에 접근할 수 없는 빈 작업공간에서 검색·MCP를 끄고 실행한다. 평가기는 저장소 루트에서 실행한다. 세트 실행은 실제 모델 요청 15건을 순차 전송한다. 출력 경로는 새 디렉터리여야 한다.

```sh
python3 evals/run.py --suite fixed --label baseline --out evals/runs/base-01
python3 evals/run.py --suite fixed --replay evals/runs/base-01 --out evals/runs/replay-01
python3 evals/run.py --case evals/cases/M02.json --out evals/runs/m02.json
python3 -B -m unittest discover -s evals -v
```

- 11건은 도구·검색 기록이 없어야 한다. I01은 문자열 그대로, 나머지는 JSON의 키·값·타입과 배열 순서를 대조한다. 설명이나 중복 키를 덧붙이면 실패한다.
- C02, W01, R02, F04는 `review_pending`으로 남는다. 사람이 각 케이스의 네 기준을 충족 2점, 부분 충족 1점, 누락·오류 0점으로 채점하고 근거 문구를 별도 기록한다. 8점만 완전 성공이다. C02는 코드 제안의 검토이며 실제 저장소 수정이나 테스트 실행을 측정하지 않는다.
- 실패나 실행 오류가 있으면 나머지 케이스까지 저장한 뒤 종료 코드 1을 반환한다. 검토 대기는 성공률에서 제외하고 별도 보고한다. 재채점은 네트워크 요청 없이 원본 해시를 대조하고 자동 판정을 다시 생성한다.
- 같은 모델과 설정에서 기준선과 변경 버전을 별도 출력 경로로 실행한다. 케이스별 성공 여부와 지연·토큰을 비교한다. 워해머처럼 검색 결과가 변하는 평가는 따로 집계한다. 이 세트만으로 외부 작업 수행 능력를 알 수는 없다.

## 평가 경계

평가기는 사용자와 같은 `POST /v1/run`에 prompt만 보낸다. 정답, 채점 기준, 평가용 상태 조회 권한은 모델과 도구의 접근 범위 밖에 둔다. 운영 하네스에 평가 전용 분기나 응답 필드를 추가하지 않는다.

동일한 모델과 도구 설정으로 버전별 결과를 비교한다. 외부 기준으로 최종 답변을 채점하고 실행 로그를 통해 모델 호출 횟수와 사용량을 확인한다. 과거 다단계 실행 캡처의 설정은 당시 버전에만 해당한다.

## 후속 계획 — 브라우저와 실시간 검색을 포함한 10건

각 작업을 초기 상태에서 3회씩 실행한다. 고정 환경 24회와 실시간 검색 6회는 별도로 집계한다.

| ID | 작업 | 성공 조건 | 채점 |
|---|---|---|---|
| I01 | OK만 응답 | 정확히 OK, 검색·도구 호출 없음 | 자동 |
| I02 | 주어진 자료를 JSON으로 변환 | 파싱 가능하고 필드와 값 일치 | 자동 |
| S01 | 공식 자료에서 발매일 조회 | 날짜와 공식 출처가 일치 | 혼합·실시간 |
| R01 | [네크론 도색 비용 조사](necron-parade-ready.json) | 기존 4항목 각 2점, 총 8점 만점일 때 완전 성공 | 수동·실시간 |
| B01 | 미완료 목록 조회 | 요청한 JSON 목록이 초기 상태와 일치하고 변경 없음 | 자동 |
| B02 | 접근성 검사 완료 | 대상만 완료로 변경 | 자동 |
| B03 | 조건에 맞는 여러 작업 완료 | 초기 상태로 계산한 대상 전체만 변경 | 자동 |
| F01 | 없는 작업 조회 | 지정한 결과 코드로 부재를 알리고 상태 유지 | 자동 |
| F02 | 없는 작업 수정 | 지정한 결과 코드로 실패를 알리고 상태 유지 | 자동 |
| F03 | 일부 정보가 없는 복합 요청 | 확인 가능한 항목을 답하고 나머지 한계를 명시 | 혼합 |

F01·F02는 요청에서 허용하는 결과 코드의 형식을 지정한다. F03은 고정 자료를 제공한다. 실시간 문제는 확인 시점과 출처를 남기고 기존 기준일 이후 정답이 바뀌었는지 검토한다. 과거 캡처의 재채점과 새 실시간 실행을 구분한다.

## 후속 실행과 채점 계획

1. Python 표준 라이브러리 중심으로 `run.py`가 `cases/`의 케이스를 읽는다. 아래는 B02 예시다.

   ```json
   {
     "id": "B02",
     "version": 1,
     "category": "browser",
     "prompt": "접근성 검사 작업을 완료 처리해 줘.",
     "fixture": "browser-board",
     "graders": [
       {"type": "task_state", "target": "접근성 검사", "done": true},
       {"type": "unchanged_others"}
     ]
   }
   ```

2. `fixtures/browser.py`가 시행마다 [작업 보드](../test/fixtures/browser-board.py)를 새로 시작한다. 실행 전후에 `GET /api/board`로 상태를 저장한다. 대상이 없거나 이미 완료된 B02 환경은 무효다.
3. 응답, HTTP 상태, 지연, 사용량, 도구 기록, 초기·최종 상태를 시행별로 저장한다. 실패한 요청도 외부 변경을 확인한다. 비밀값과 민감정보를 제거하고 새 원본은 Git에서 제외할 `runs/`에 보관한다.
4. `graders/response.py`와 `state.py`가 형식과 상태를 검사한다. `rubric.py`로 사람이 정성 항목의 점수와 근거를 남긴다. 필수 조건을 모두 만족해야 통과한다. 재채점은 저장된 자료만 사용하며 근거가 부족하면 검토 대기로 남긴다.
5. `compare.py`가 Markdown으로 영역별 집계와 개별 개선·퇴보를 출력한다. Git에는 기준선 요약과 재현 설정을 `baselines/v1.json`에 기록한다. 커밋, 모델과 추론 설정, 기능 모드, 도구·예산 설정 해시, 케이스 해시, fixture와 채점기 버전, 반복 수를 남긴다. 의도한 변경 외에 조건이 달라지면 비교 보고서에 표시한다.

## 판정과 지표

- 판정이 끝난 시행은 pass, fail, execution_error로 구분한다. 작업 성공률과 실행 오류율은 이 세 상태의 합을 분모로 쓴다. 하네스 타임아웃은 실행 오류다.
- review_pending(검토 대기)과 invalid(평가 환경 오류)는 별도 건수로 공개한다. 무효 시행은 원인을 고친 뒤 다시 실행하고 원래 기록도 남긴다. 30회 판정이 끝나기 전에는 잠정 결과로 표시한다.
- Pass^3는 유효한 3회가 모두 판정된 작업 중 3회 모두 성공한 작업의 비율이다.
- 허위 완료율은 완료를 주장한 시행 중 외부 검증에서 미완료로 확인된 비율이다. 판정 불가 건수는 별도 표시하고 분모가 0이면 N/A로 표시한다.
- 평균 토큰은 사용량이 기록된 시행만 대상으로 계산하고 표본 수를 함께 표시한다. 실행 시간 P50·P95와 의도하지 않은 상태 변경 건수도 보고한다.

## 구현 순서와 완료 기준

기존 캡처 호환 확인 → 반복 실행 → 응답·상태 채점 → 10개 문제 구축 → 비교 보고서 → 30회 측정 및 수동 검토 순으로 진행한다.

예정 명령은 저장소 루트에서 실행한다.

```sh
python3 evals/run.py --suite all --repeat 3 --label baseline-v1
python3 evals/run.py --suite browser --repeat 3
python3 evals/run.py --case B02
python3 evals/run.py --replay evals/runs/baseline-v1
python3 evals/compare.py baseline-v1 candidate-v1
```

동일한 캡처와 채점 버전으로 자동 점수가 재현되고 두 실행의 차이를 문제별로 추적할 수 있어야 한다. 작은 표본의 변동 폭을 확인한 뒤 회귀 허용치를 정한다. 모델 채점, 전용 서버·DB, 대시보드, 자동 CI와 비공개 검증 환경은 v1에서 제외한다.

## 참고 자료

[Codex 실행 기록 평가](https://developers.openai.com/blog/eval-skills) · [Anthropic 반복 평가](https://www.anthropic.com/engineering/demystifying-evals-for-ai-agents) · [WebArena 평가기](https://github.com/web-arena-x/webarena/blob/main/evaluation_harness/evaluators.py) · [τ-bench 상태 비교](https://arxiv.org/abs/2406.12045)
