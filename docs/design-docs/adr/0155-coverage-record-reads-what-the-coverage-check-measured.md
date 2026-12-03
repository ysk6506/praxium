---
title: ADR-0155 커버리지 기록은 Go 테스트를 다시 돌리지 않고 커버리지 검사가 남긴 요약을 읽는다
kind: decision
status: active
enforced_by:
  - harness/src/checks/go-coverage-summary.test.ts
touches_protected:
  - harness/src/checks/coverage.ts
  - harness/src/checks/quality.ts
  - harness/src/checks/quality-go.ts
  - harness/src/checks/go-coverage-summary.test.ts
  - harness/src/checks/quality-go.test.ts
  - harness/src/checks/go-run.test.ts
  - harness/config/test-lock.json
  - AGENTS.md
  - docs/design-docs/adr/0147-go-test-failure-message-names-the-failed-tests.md
amends_tests:
  - "harness/src/checks/quality-go.test.ts::recording Go coverage [REQ-024] > the record carries the statement coverage of each Go unit under its go: label"
  - harness/src/checks/quality-go.test.ts::recording Go coverage [REQ-024] > a failing Go run is an error, never a guessed number
  - "harness/src/checks/go-run.test.ts::go test failures in the message: the checks that report them [REQ-023] > the coverage record fails with the same message"
test_change_reason: 결정 2로 커버리지 기록은 Go 테스트를 다시 돌리지 않고 커버리지 검사가 남긴 요약만 읽는다. 그래서 기록이 Go 커버리지를 싣는 것은 검사를 돌린 다음 기록하는 실제 흐름으로 확인하고, Go 테스트가 실패했을 때는 검사의 GOTEST001이 같은 실패 메시지를 내고 기록이 요약이 없다며 거절하는 것으로 확인한다. 단언은 없애지 않았다.
updates_docs:
  - docs/design-docs/harness-guide.md
  - AGENTS.md
amends:
  - adr: "0147"
    what: 결정 5의 커버리지 기록이 같은 메시지를 내는 부분
decision_hash: 05e177daa3950ecf
---
# ADR-0155 커버리지 기록은 Go 테스트를 다시 돌리지 않고 커버리지 검사가 남긴 요약을 읽는다

## 맥락

CI의 `test` 잡은 차례로 `pnpm test`(vitest, TypeScript 커버리지 요약 `coverage/coverage-summary.json`), `run-all --with-coverage`(구조 검사와 커버리지 검사), 웹 빌드, `quality.ts record`(품질 등급표의 커버리지 열을 위한 기록)를 돈다. 커버리지 검사는 `go-cover.ts`의 `runTests`로 Go 테스트 전체를 한 번 돌려(`go test -count=1 -coverprofile=…`) 단위별 하한을 본다. 그런데 기록 단계도 `quality-go.ts`의 `coverageRecord`에서 같은 `runTests`를 다시 불러 **같은 Go 테스트를 한 번 더** 돌았다. 같은 커밋, 같은 명령, 같은 테스트라서 두 번째 실행의 측정값은 첫 실행과 같다.

측정한 것(공개된 CI 기록, main에 병합된 #147, #148, #149의 `test` 잡): `run-all --with-coverage` 단계는 6분 57초~8분 21초, 기록 단계는 6분 58초~7분 48초였다. 기록 단계가 구조 검사 전체와 거의 같은 시간을 쓴다. 또 흔들리는 테스트를 한 잡에서 두 번 맞는다. #141의 실행은 `run-all --with-coverage` 단계가 통과하고, 바로 다음 기록 단계의 Go 테스트에서 실패했다.

## 결정

1. **커버리지 검사가 측정한 Go 커버리지를 파일로 남긴다.** `coverage.ts`의 `checkGoCoverage`(`run-all --with-coverage`의 커버리지 검사)는 Go 테스트를 `quality-go.ts`의 `runTestsAndKeep`으로 돌린다. 이 함수는 `runTests`를 그대로 부르고, 테스트가 통과하면 `coverage/go-coverage-summary.json`(`GO_SUMMARY_FILE`)을 쓴다. 자리는 vitest가 TypeScript 요약을 남기는 `coverage/`이고, 이 폴더는 이미 `.gitignore`에 있어 커밋되지 않는다. 내용은 `{"commit": "<sha>", "units": {"go:<단위>": <퍼센트>}}`이다. 단위 이름과 퍼센트는 지금까지 기록이 쓰던 것과 같다(`go:<단위>`, 소수 둘째 자리에서 반올림). 커밋은 테스트를 시작할 때의 `git rev-parse HEAD`다.
2. **낡은 요약은 남지 않는다.** 테스트를 시작하기 전에 있던 요약을 지운다. 테스트나 빌드가 실패하면(`GOTEST001`), Go가 없으면(`GOTOOL000`), 실행이 중간에 멈추면, 커밋을 읽을 수 없으면(git 체크아웃이 아니거나 커밋이 없으면) 요약을 쓰지 않는다. 하한 아래(`GOCOV001`)나 하한이 뒤처짐(`GOCOV003`) 같은 하한 판정은 실행의 실패가 아니고 측정값은 맞으므로 요약을 쓴다.
3. **`quality.ts record`는 Go 테스트를 돌리지 않고 요약을 읽는다**(`quality-go.ts`의 `coverageRecord`). 요약이 없거나, 적힌 커밋이 지금 `HEAD`와 다르거나, 모양이 틀리면 TypeScript 요약이 없을 때와 같이 예외로 실패한다. 메시지는 먼저 이 커밋에서 `pnpm tsx harness/src/run-all.ts --with-coverage`를 돌리라고 알린다. 다시 재거나 옛 값을 쓰지 않는다. Go가 없는 리포지토리(`architecture.yaml`에 `go:` 절이 없음)는 전과 같이 Go 값 없이 기록한다.
4. **검사의 판정은 바뀌지 않는다.** `GOTEST001`, `GOCOV001`~`GOCOV003`, `COV003`, 시간 제한(10분), 대상(`test_first`의 단위와 `./...`), `runTests`가 돌리는 명령은 그대로다. 기록되는 값도 같은 실행의 같은 계산이다.
5. **CI 워크플로(`.github/`)는 바꾸지 않는다.** 지금 순서(`pnpm test`, `run-all --with-coverage`, 웹 빌드, 기록)가 그대로 맞는다. 웹 빌드는 커밋을 바꾸지 않는다. 기록 단계의 `scripts/with-postgres.sh` 감싸기는 이제 필요 없지만, 워크플로는 보호 경로이고 제품 책임자의 허락이 필요하므로 그대로 둔다(다음 워크플로 변경에서 뺄 수 있다).

## 이유

- 두 번째 실행에는 새 정보가 없다. 같은 테스트를 같은 커밋에서 다시 돌릴 뿐이다.
- 관문 시간: `test` 잡에서 기록 단계의 7분 안팎이 빠진다.
- 흔들림: 잡마다 Go 테스트가 두 번에서 한 번 돈다. 흔들리는 테스트가 관문을 떨어뜨릴 기회가 반으로 준다. 흔들림을 숨기는 것은 아니다: 그 한 번이 실패하면 전과 같이 `GOTEST001`이고, 메시지의 규칙(ADR-0147)도 같다.
- 커밋을 적는 이유는 다른 커밋에서 측정한 값이 기록되지 않게 하려는 것이다. 시작하기 전에 지우는 이유는 실패나 중단 뒤에 지난 실행의 파일이 남아 읽히지 않게 하려는 것이다.
- 규칙이 약해지지 않는다. 판정은 이 변경 전과 같은 한 번의 실행으로 정해진다. 기록은 판정이 아니라 등급표의 입력이고, 요약이 없으면 실패하므로 "알 수 없음"이나 옛 값으로 조용히 바뀌지 않는다.

## 대안과 기각 사유

- **기록을 `run-all` 안에서 한다.** `run-all`은 검사 명령이고 기록은 생성물을 쓰는 일이다. 두 일이 섞이고, CI 워크플로도 바꿔야 한다.
- **커버리지 프로필(`cover.out`)을 남기고 기록이 다시 계산한다.** 단위별 계산이 두 곳에 생긴다. 요약에는 기록이 쓰는 값이 그대로 들어 있다.
- **요약이 없으면 기록이 Go 테스트를 돌린다.** 두 번 도는 경로가 남고, 커버리지 검사의 실패가 기록에서 조용히 다른 결과가 될 수 있다. 결정 3과 맞지 않는다.
- **커밋 대신 작업 트리 전체의 해시를 적는다.** 파일을 모두 읽어야 한다. 기록은 CI와 정비 작업이 깨끗한 체크아웃에서 만든다. 커밋하지 않은 변경은 구별하지 못하는 것을 한계로 적는다.

## 결과

- CI의 `test` 잡이 Go 테스트를 한 번만 돈다. 기록 단계는 파일을 읽고 쓰기만 한다.
- 로컬에서는 `pnpm check` 다음에 `quality.ts record`를 돌린다. `pnpm test`는 시작할 때 `coverage/`를 비우므로(vitest의 기본 동작) 그 뒤에 바로 기록하면 Go 요약이 없다고 실패한다. [AGENTS.md](../../../AGENTS.md)의 정비 작업과 [하네스 안내서](../harness-guide.md)에 흐름을 적었다.
- ADR-0147의 결정 5 가운데 "커버리지 기록은 그 메시지를 그대로 쓴다"는 부분이 바뀐다. 기록은 Go 테스트를 돌리지 않으므로 실패 메시지를 내지 않고, 실패한 테스트의 이름은 커버리지 검사의 `GOTEST001`에 그대로 나온다.
- `harness/src/checks/go-coverage-summary.test.ts`가 요약을 쓰고 읽는 왕복(반올림 포함), 실패한 실행이 요약을 남기지 않고 있던 요약을 지우는 것, 다른 커밋의 요약을 거부하는 것, 요약이 없을 때와 커밋이 없을 때와 모양이 틀릴 때 실패하는 것, 기록이 `go`를 한 번도 시작하지 않는 것(경로의 맨 앞에 둔 가짜 `go`로 확인)을 확인한다.
- **잠긴 테스트.** 아래 세 테스트를 `amends_tests`로 바꿨다. 앞의 두 테스트는 옛 동작(기록이 Go 테스트를 직접 돌린다)을 단언해 이 결정과 맞지 않았다. 세 번째는 바꾸지 않아도 통과하지만, 실패한 실행을 거치지 않고 요약이 없어서 통과하게 되므로 함께 바꿨다. 단언은 없애지 않고, 같은 것을 실제 흐름(커버리지 검사 다음에 기록)에서 확인한다.

| 테스트 | 전의 단언 | 바꾼 내용 |
|---|---|---|
| `quality-go.test.ts` "the record carries the statement coverage of each Go unit under its go: label" | 요약 없이 기록을 불러 `go:core.model`이 100이다 | 리포지토리를 커밋하고 커버리지 검사를 먼저 돌린 뒤(`GOTEST001`이 없음을 확인) 같은 단언 세 개를 둔다 |
| `go-run.test.ts` "the coverage record fails with the same message" (새 이름 "the coverage check that measures for the record fails with the same message, and the record then refuses") | 기록이 `go test failed:`와 실패한 테스트 이름으로 실패한다 | 커버리지 검사가 같은 메시지의 `GOTEST001` 하나로 실패하고, 그 뒤 기록이 요약이 없다며 실패한다 |
| `quality-go.test.ts` "a failing Go run is an error, never a guessed number" | 실패하는 테스트가 있으면 기록이 실패한다 | 커버리지 검사를 먼저 돌려 `GOTEST001`을 확인한 뒤, 기록이 같은 문구로 실패한다 |
