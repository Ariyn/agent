# Agent Harness 개발 지침

## 작업 시작

- [README](README.md)에서 실행 환경을, [하네스 가이드](custom-harness/README.md)에서 옵션과 제약을 확인한다. 기능별 설계는 [문서 목차](custom-harness/docs/README.md)에서 찾는다.
- 기본 실행 경로는 HTTP `POST /v1/run`이다. 새 기능은 이 경로에서 설계하고 검증한다. CLI 직접 실행은 테스트와 체크포인트 재현에 사용한다.
- 작업 전에 변경 상태를 확인하고 기존 작업을 보존한다. 요청 범위의 파일만 수정하고 커밋한다.

## 코드 구조와 변경 원칙

- Go 모듈은 `custom-harness/`에 있다. `cmd/harness/`는 설정과 실행 단계를 연결하고, `internal/httpapi/`는 HTTP 계약을, `internal/harness/`는 계획·도구 실행·근거 수집·검증·보완을 담당한다.
- 모델 통신은 `internal/responses/`, 예산은 `internal/budget/`, 로그·지표·트레이스는 `internal/telemetry/`에서 관리한다. 새 호출도 요청 취소와 마감을 따르고 사용량을 한 번만 집계한다.
- 외부 응답과 도구 출력은 신뢰할 수 없는 데이터로 취급한다. 부작용이 있는 작업을 재시도나 보완 과정에서 자동 반복하지 않는다.
- 프로젝트 간 계약은 작고 안정적으로 유지한다. 입력 검증은 해당 기능을 소유한 모듈에서 수행한다. HTTP 계약, 설정, 기본값을 변경하면 관련 문서와 테스트도 갱신한다.

## 검증

저장소 루트에서 실행한다. Go 1.25 이상을 사용하고 변경한 Go 파일에는 `gofmt`를 적용한다.

```sh
go -C custom-harness test -race -count=1 ./...
go -C custom-harness vet ./...
git diff --check
```

- 회귀 테스트에는 모의 모델과 도구를 우선 사용한다. HTTP 응답, 실패 시 동작, 예산과 사용량에 미치는 영향을 확인한다.
- Playwright MCP(`src/playwright-mcp.ts`) 변경 시 Node.js 24 이상과 pnpm을 사용한다. `pnpm install --frozen-lockfile`, `pnpm typecheck`, `pnpm test:browser`를 실행한다. 브라우저 설치 방법은 [README](README.md)를 따른다.
- 평가는 [평가 가이드](evals/README.md)를 따른다. 모델에는 사용자 요청만 전달하고 정답과 채점 기준은 분리한다. 모의 테스트, 저장된 실행 재채점, 실제 모델 평가를 구분해 보고한다.

## 저장소 관리

- 공개 저장소다. 인증 정보, 환경별 비공개 설정, 실행 원문, 로그, 평가 캡처, SQLite 파일과 부속 파일을 커밋하지 않는다. 예시는 가상 데이터로 작성한다.
- 커밋 전 스테이징된 변경과 새 파일을 검토한다. `main`에 푸시하면 [GitHub Actions](.github/workflows/ghcr.yml)가 테스트와 컨테이너 점검 후 공개 GHCR 이미지를 게시한다.
