---
title: ADR-0249 main의 CI가 가끔 한도에 걸리는 원인을 잰 대로 적고, Go 시험의 CPU 비용을 줄인다 - 가비지 수집 간격, JIT 끄기, 릴리스 빌드 미리 컴파일
kind: decision
status: active
enforced_by:
  - harness/src/checks/ci-go-test-cost.test.ts
  - harness/src/checks/go-test-timeout.test.ts
touches_protected:
  - .github/workflows/ci.yml
  - harness/src/checks/ci-go-test-cost.test.ts
updates_docs:
  - docs/design-docs/harness-guide.md
decision_hash: 66e505c448f95e70
amended_by:
  - adr: "0258"
    what: GOGC와 릴리스 빌드 미리 컴파일이 `test` 잡이 아니라 Go 시험을 도는 조각 잡(`go-test`)으로 옮겨 가고, 한도는 조각마다 적용된다(결정 1, 3, 4)
---
# ADR-0249 main의 CI가 가끔 한도에 걸리는 원인을 잰 대로 적고, Go 시험의 CPU 비용을 줄인다

## 맥락

main에 푸시하면 CI의 `test` 잡이 전체 길(`run-all.ts --with-coverage`, `--base` 없음)을 돈다. Go 패키지 전부가 한 PostgreSQL 서버를 두고 커버리지와 함께 한꺼번에 돈다. 풀 리퀘스트는 `--base origin/main`으로 돌아 이 길과 다르다. 최근 main이 붉어진 실행은 모두 같은 모양이었다: `internal/pgingest`, `internal/pgstore`, `cmd/praxium`이 `panic: test timed out after 14m0s`(약 840초)로 끝나고, 같은 실행의 `kgsql`은 900초 하네스 제한에서 아직 돌고 있었다. 확인한 붉은 실행은 다섯이고(커밋 `2536a4db`, `e344dbf3`, `65441dc9` 포함) 모두 같은 원인으로 보인다. 초록인 실행은 전체 575~704초(`pgingest` 506~628초, `pgstore` 442~587초, `cmd/praxium` 410~521초)였다. **같은 코드가 러너에 따라 575초에서 900초 넘게까지 달라진다.** 한도가 모자란 것이 아니라 여유가 없다.

## 원인(잰 것)

CI와 같은 방식(`go test -count=1 -json -timeout=840s -coverprofile`, 서버는 `scripts/with-postgres.sh`)으로, CPU 2개짜리 기계에서 다른 작업과 나눠 쓰며 쟀다.

- 시험은 CPU가 병목이다. 전체를 `-p 2`로 돌린 한 번(전체 1266초)에서 CPU 시간의 58%는 PostgreSQL 백엔드, 37%는 Go 시험 프로세스, 나머지는 빌드였다. 디스크나 대기는 거의 없다.
- CI 러너(CPU 4개)가 하는 `-p 4`, 패키지 안 병렬 4와 비슷하게 `-p 4 -parallel 2`로 돌리자 붉은 CI를 재현했다. `pgingest`, `pgstore`, `cmd/praxium` 셋 다 840초 제한으로 끝났다(전체 1050초). 같은 기계에서 `-p 2`일 때 `httpapi`는 77초였지만 `-p 4`에서는 240초였다. 동시에 도는 패키지가 늘면 모두 느려진다.
- 패키지 합이 약 2400초이고 CPU가 4개이므로, 러너가 1.5배 느리면 어떻게 나눠도 900초를 넘는다. 여유를 만들려면 일의 양(CPU 시간)을 줄여야 한다.
- Go 쪽 CPU 표본(`pprof`): `pgingest`는 시스템 호출 30%, 스케줄러 19%, JSON 9%, 가비지 수집 8%, 할당 6%. `pgstore`는 가비지 수집 16%, 할당 17%이고 스키마 생성기(`pgschema.Build`)가 Go CPU의 43%를 쓴다.
- `cmd/praxium`의 릴리스 빌드 시험(`TestReleaseBuildSetsTheVersionAndIsReproducible`)은 릴리스와 같은 옵션(cgo 끔, `-trimpath`)으로 프로그램 전체를 컴파일한다. 잡의 준비 단계가 데워 둔 빌드 캐시와 키가 달라서 이 시험이 61~105초(CI의 초록 실행)를 컴파일에 쓴다. 이 기계에서 차가운 캐시로 한 번 컴파일하는 데 84초(벽시계)였고, 미리 컴파일해 두면 시험의 릴리스 빌드는 1초였다.

## 결정

1. **시험 잡의 Go 가비지 수집 간격을 4배로 한다(`GOGC=400`).** `test` 잡의 환경 변수다. 시험 프로그램은 할당이 많고(스키마 생성 한 번에 250MB 가까이, 실행 개수 JSON을 단위마다 읽는다) 살아 있는 힙은 작아서, 수집을 덜 해도 메모리가 크게 늘지 않는다. 러너의 메모리는 16GB이고 시험 프로그램은 넷이 동시에 돈다. 재 보니 `pgingest` 시험 다섯 건의 Go CPU가 `GOMAXPROCS=4`에서 9.5초에서 8.2초로, `GOMAXPROCS=2`에서 10.3초에서 9.0초로 줄었다(각 세 번의 평균, 13%). Go 쪽이 전체 CPU의 37%이므로 전체로는 약 5%이고, 가비지 수집과 할당의 몫이 큰 `pgstore`에서 더 크게 줄 것으로 본다(`pgstore`는 재지 않았다).
2. **일회용 PostgreSQL 서버는 JIT를 끈다(`scripts/with-postgres.sh`의 `-c jit=off`).** 시험 문장은 짧고 한 번씩 도는데 JIT는 큰 계획에서 컴파일 시간을 먼저 쓴다(`pgstore`의 쿼리 스키마 뷰는 `UNION ALL`이 아주 크다). 계획은 바뀌지 않는다. **이 기계의 PostgreSQL에는 LLVM이 없어 효과를 재지 못했다.** 해롭지 않다는 것만 확인했고, 효과는 CI의 값으로 본다.
3. **릴리스 빌드를 시험 실행 전에 한 번 컴파일해 둔다.** `test` 잡에 단계 하나를 더한다(`cd backend && CGO_ENABLED=0 go build -trimpath -buildvcs=false -o /dev/null ./cmd/praxium`, 옵션은 `scripts/release-build.sh`와 같다). 시험 시간 한도 안에서 드는 CPU가 컴파일만큼 줄고, 그 시간은 이 단계로 옮겨진다. **합계가 줄어드는 것이 아니라 시간이 한도가 걸린 길 밖으로 가는 것이다.** 이 단계는 잡의 제한(30분) 안에 있고, 준비 단계가 이미 같은 이유로 빌드 캐시를 데워 둔다.
4. **시험이 이 결정을 지킨다.** `harness/src/checks/ci-go-test-cost.test.ts`가 `GOGC`, 미리 컴파일 단계(시험 실행보다 앞이고 `release-build.sh`와 같은 옵션), `jit=off`, 그리고 한도가 그대로(전체 900초, 패키지 840초)임을 확인한다.

## 하지 않은 일

- 한도(900초, 840초)를 올리지 않았다. 시험을 없애거나 건너뛰거나 단언을 느슨하게 하지 않았다. 시험 크기를 줄이지 않았다. 커버리지에서 패키지를 빼지 않았다. 패키지를 쪼개지 않았다.
- 시험 데이터 폴더를 메모리(`/dev/shm`)에 두는 것: 데이터베이스 만들기와 지우기가 30~40% 싸지지만(견본 하나 기준 만들기 110~180ms에서 70~100ms) 전체 CPU의 2~3%이고, 시험 데이터가 메모리를 쓰게 되는 위험이 있어 하지 않았다.
- 서버 설정(`shared_buffers`, 통계 수집 끄기 등)과 데이터 폴더 위치는 5건짜리 작은 시험으로 쟀지만 차이가 잡음 안이었다.
- `GOMAXPROCS`를 2로 줄이는 것(스케줄러 시간을 줄이려는 시도): Go CPU가 9.5초에서 10.3초로 오히려 늘었다.
- 스키마 생성기의 선택 목록 계산을 한 번으로 줄이는 코드 개선: 12% 줄었지만 전체로는 1% 남짓이라 제품 코드를 건드릴 만하지 않았다. 되돌렸다.
- 계획이나 질의 스키마를 시험 사이에 캐시하는 것: 질의 스키마의 역할 이름에 설치 토큰이 들어가고 시험이 돌려받은 계획을 고치므로 안전하지 않다.
- 오래 걸리는 패키지(`kgsql`, `ingestsvc`, `httpapi`)를 `test_first`에 더하는 것: CPU 합이 문제라서 시작 순서로 얻는 몫이 작다고 보고 하지 않았다(재 보지는 않았다).

## 읽는 법과 한계

- 이 결정이 줄이는 것은 전체 CPU의 약 10%(가비지 수집 5%, 릴리스 빌드 5% 안팎)이다. **러너가 1.5배 넘게 느려지면 여전히 한도에 걸릴 수 있다.** 그 아래의 여유는 늘었다. 더 줄이려면 제품 코드의 일(스키마 생성, 실행 개수 JSON, 단위마다 오가는 문장 수)을 줄여야 하고, 그것은 이 결정의 범위를 넘는다.
- 측정한 기계는 CPU 2개이고 다른 작업과 나눠 써서 같은 코드의 시간이 10~30% 흔들린다. 위 수치는 방향을 보이는 값이다. **CI 시간 비교는 CI의 `GOTEST007` 줄로 한다.** 풀 리퀘스트의 실행은 `--base`가 있는 길이라 main의 전체 길과 같지 않다. main에 들어간 뒤의 `GOTEST007` 줄을 이 문서 아래에 더한다.
- 전체 시험에서 `TestDfiAUnitReadsTheRange…`가 한 번 실패했다("한 쪽 400행에서 5400행을 읽음"). 계획이 부하에 따라 바뀌는 시험이고 이 결정과 무관하다. 한도 문제와 따로 본다.

## 대안과 기각 사유

- 한도를 올린다: 느려지는 것을 가릴 뿐이다.
- `-p`를 줄인다: 재 보지 않았다. CPU가 병목이면 일의 양이 같아 전체 시간이 줄지 않는다고 본다.
- 시험 크기를 줄인다, 패키지를 쪼갠다: ADR-0151, ADR-0247이 이미 기각했다.
