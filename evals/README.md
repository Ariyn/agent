# Evaluation Harness v1 — 하네스 평가 기준선 설계

**설계 단계.** 현재 [실행기](run.py)는 단일 케이스를 실행하거나 저장된 캡처를 재채점한다. 아래 반복 실행, 자동 채점, 비교 명령은 구현 예정이다. 기존 `--case <경로>`, `--out`, `--replay <파일>`과 케이스 해시 검사는 유지한다.

## 평가 경계

평가기는 사용자와 같은 `POST /v1/run`에 prompt만 보낸다. 정답, 채점 기준, 평가용 상태 조회 권한은 모델과 도구의 접근 범위 밖에 둔다. 운영 하네스에 평가 전용 분기나 응답 필드를 추가하지 않는다.

기준선은 Planner와 Verifier를 모두 끈 설정이다. 같은 커밋에서 Planner만 required로 켠 경우, 여기에 [Verifier](../custom-harness/docs/verifier.md)를 observe로 켠 경우를 차례로 비교한다. 내부에서 생성한 기준과 판정은 외부 채점에 사용하지 않는다. 관찰 모드는 답변을 바꾸지 않으므로 잡 ID로 연결 가능한 시행에서 외부 판정과의 불일치, 추가 비용과 지연을 확인한다.

## 첫 평가 세트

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

## 실행과 채점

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
python3 evals/compare.py baseline-v1 planner-v1
```

동일한 캡처와 채점 버전으로 자동 점수가 재현되고 두 실행의 차이를 문제별로 추적할 수 있어야 한다. 작은 표본의 변동 폭을 확인한 뒤 회귀 허용치를 정한다. 모델 채점, 전용 서버·DB, 대시보드, 자동 CI와 비공개 검증 환경은 v1에서 제외한다.

## 참고 자료

[Codex 실행 기록 평가](https://developers.openai.com/blog/eval-skills) · [Anthropic 반복 평가](https://www.anthropic.com/engineering/demystifying-evals-for-ai-agents) · [WebArena 평가기](https://github.com/web-arena-x/webarena/blob/main/evaluation_harness/evaluators.py) · [τ-bench 상태 비교](https://arxiv.org/abs/2406.12045)
