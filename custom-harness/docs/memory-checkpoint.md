# 메모리 체크포인트

`harness.NewMemoryJob(request, respond, functions, emit, hooks...)`으로 잡을 한 번 생성한다. 최초 실행에 사용할 컨텍스트에는 기존 준비 비용까지 반영한 예산 원장을 넣는다.

- `job.Run(ctx, 2)`는 최대 두 Step을 실행한다. 모델이 파일 읽기 한 건을 요청하면 호출 결과가 다음 모델 입력에 반영된 뒤 멈춘다.
- 반환값은 `(result, done, err)`다. 오류 없이 `done == false`이면 일시 정지 상태이고 결과는 비어 있다. `job.Budget()`으로 마지막 저장 시점의 잔액을 확인한다.
- 같은 객체에서 `job.Run(ctx, 0)`을 호출하면 남은 도구부터 실행해 완료까지 진행한다. 완료 후 다시 호출하면 기존 결과를 반환한다. 실행 도중 오류나 취소로 종료한 잡은 재시도하지 않는다.

재개 시 최초 마감 시각과 저장한 원장을 적용한다. 새 컨텍스트의 예산으로 잔액을 초기화하지 않는다. 관측성 잡을 사용하는 경우 같은 잡 컨텍스트를 유지한다. 모델 요청 횟수는 누적 결과의 FinalRound에 남고, Step과 이벤트 순번도 이어진다.

도구 구성은 고정되며 워크스페이스 등 도구 자원은 완료까지 열어 둔다. 저장소를 연결하거나 명시적으로 저장하지 않으면 체크포인트는 같은 프로세스의 잡 객체에만 남는다. CLI와 HTTP의 기존 실행 방식은 그대로다.

검증은 custom-harness에서 `go test ./internal/harness -run TestMemoryJob -v`로 수행한다. 모델 응답은 테스트 함수가 제공하고 파일은 실제로 읽는다.

## Step 완료 시 자동 저장

`checkpointsqlite.Open(ctx, path)`로 연 저장소를 `harness.NewJob(store, request, respond, functions, emit, hooks...)`의 첫 인자로 전달한다. 기존 `NewMemoryJob`과 `NewJob(nil, ...)`은 메모리에서만 실행한다.

`job.Run(ctx, 0)`으로 연속 실행해도 모델 응답과 도구 결과를 각각 다음 입력과 예산에 반영할 때마다 저장한다. 재시도는 같은 도구 Step에 포함된다. 저장이 성공해야 다음 호출을 시작하거나 완료를 반환한다. 저장 오류가 발생하면 잡을 실패로 종료한다. 마지막 저장 이후의 외부 동작은 이미 실행됐을 수 있다.

## SQLite에 명시적으로 저장하기

`harness.CheckpointStore`는 잡 ID별 최신 체크포인트 한 건을 관리한다. 실행이 일시 정지되거나 완료된 뒤 호출자가 저장한다. 아직 실행하지 않은 잡과 실행 중이거나 실패한 잡은 체크포인트를 꺼낼 수 없다.

```go
func save(ctx context.Context, store harness.CheckpointStore, job *harness.MemoryJob) (string, error) {
    snapshot, err := job.Checkpoint()
    if err != nil {
        return "", err
    }
    if err := store.Save(ctx, snapshot); err != nil {
        return "", err
    }
    return snapshot.JobID(), nil
}
```

`checkpointsqlite.Open(ctx, path)`로 파일을 열고 사용 후 `Close()`를 호출한다. 다시 열어 `store.Load(ctx, id)`를 호출하면 상태와 예산을 담은 `harness.Checkpoint`를 얻는다. 저장된 데이터에는 원본 입력과 도구 출력이 들어 있으므로 도구가 읽을 수 없는 전용 디렉터리에 둔다. 새 파일은 0600으로 생성하며 암호화하지 않는다.

- 단일 SQL 문으로 최신 Step을 저장한다. 같은 Step의 동일한 내용은 다시 저장할 수 있다. 이전 Step 또는 같은 Step의 다른 내용은 `harness.ErrCheckpointConflict`로 거부한다.
- 없는 잡은 `harness.ErrCheckpointNotFound`를 반환한다. 지원하지 않는 버전과 잘못된 식별자는 오류로 처리한다.
- 실행 함수, 인증 정보 설정, 연결은 체크포인트에 포함하지 않는다. 로드한 상태에 실행 환경을 연결하여 다른 프로세스에서 재개하는 기능은 아직 없다.
