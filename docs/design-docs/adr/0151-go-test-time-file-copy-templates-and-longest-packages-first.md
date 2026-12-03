---
title: ADR-0151 Go 테스트 시간을 줄인다 - 템플릿을 파일 복사로 복제하고 오래 걸리는 패키지를 먼저 시작한다
kind: decision
status: active
enforced_by:
  - GOARCH006
  - harness/src/checks/go-test-order.test.ts
  - backend/internal/pgconn/tpl_test.go
touches_protected:
  - harness/src/checks/go-cover.ts
  - harness/src/checks/go-config.ts
  - harness/src/checks/go-arch-rules.ts
  - harness/src/checks/go-test-order.test.ts
  - harness/config/architecture.yaml
  - harness/config/test-lock.json
  - docs/design-docs/adr/0120-test-databases-copied-from-templates.md
updates_docs:
  - docs/design-docs/harness-guide.md
amends:
  - adr: "0120"
    what: 결정 1의 복제 방식(WAL_LOG에서 FILE_COPY로)
decision_hash: 43fc96af81a7532f
---
# ADR-0151 Go 테스트 시간을 줄인다 - 템플릿을 파일 복사로 복제하고 오래 걸리는 패키지를 먼저 시작한다

## 맥락

병합 관문 `gate`의 구조 검사는 하네스가 `go test -count=1 -coverprofile=… ./...`를 한 번 돌리고, 하네스는 이 명령에 10분의 시간 제한을 둔다(`go-run.ts`). 2026-12-02에 #146과 #147의 관문이 이 제한에 걸려 `GOTEST001`로 끝났다. 출력은 `adapter.pgconn`까지의 `ok` 줄뿐이었고 실패한 테스트는 없었다. 시간 제한과 테스트의 단언, 검사 대상은 바꾸지 않는다. 같은 테스트를 더 빨리 끝내는 방법만 찾는다.

재 본 것(이 기계는 CPU 2개, 메모리 7.8GB. CI 러너 `ubuntu-latest`는 공개 리포지토리에서 vCPU 4개다. 하네스와 같은 명령에 `-json`과 측정용 `-timeout 40m`을 더해 PostgreSQL 18 아래에서 한 번에 하나씩 돌렸다):

| 무엇 | 값 |
|---|---|
| main(3edc1e9)의 전체 벽시계 시간 | 941초 |
| 그중 `adapter.pgingest` | 182초에 시작해 755초(직렬 단계 289초, 그중 `TestIdnEvery…`와 `TestIdnWhenEvery…`가 121초와 66초) |
| `adapter.pgstore` | 202초에 시작해 542초 |
| `cmd.praxium` | 0초에 시작해 157초 |
| 나머지 패키지의 합 | 약 280초 |
| CPU 유휴 | 평균 3% 아래(CPU에 묶여 있다) |
| `adapter.pgstore` 혼자 돌 때의 CPU | 서버 백엔드 346초, 테스트 프로세스 102초 |
| 같은 실행의 서버 | WAL 4.2GB, 체크포인트 286번, 체크포인트가 쓴 버퍼 33만 개 |

시간이 가는 곳은 셋이다.

1. **`go test`가 패키지를 시작하는 순서.** `go test`는 받은 패키지를 그 순서대로 시작한다(`cmd/go`가 실행 동작 사이에 차례를 거는 장벽을 둔다). `./...`는 import 경로의 순서라서 가장 오래 걸리는 `adapter.pgingest`와 `adapter.pgstore`가 뒤쪽 알파벳이라 늦게 시작하고, 끝 무렵에는 이 둘만 돈다.
2. **서버의 일.** 테스트 하나는 템플릿 데이터베이스의 복제본에서 시작하고(ADR-0120) 끝나면 그것을 지운다. 복제 방식 `WAL_LOG`는 템플릿의 페이지를 공유 버퍼로 읽어 새 데이터베이스에 쓰고 페이지마다 WAL을 쓴다. `DROP DATABASE`는 PostgreSQL이 매번 즉시 체크포인트를 요청하므로(`dbcommands.c`), 복제가 더럽힌 버퍼가 곧바로 디스크로 쓰인다. 서버에서 도는 프로세스를 0.2초마다 표본으로 보면 DDL(`CREATE TABLE`, `CREATE INDEX`, `CREATE VIEW`, `GRANT`: 테스트가 KG를 만드는 일)이 가장 많고 `CREATE DATABASE`가 그다음(약 10%)이었다.
3. **테스트 자체의 계산.** `adapter.pgingest`의 계획 측정 테스트 둘은 혼자 돌며(`pgiSerial`) 그 시간의 대부분은 측정 전의 준비(첫 번째 실행의 식별, 7,000·21,000·3,000·9,000건)다. 측정하는 두 번째 실행과 `EXPLAIN ANALYZE`는 그 4분의 1쯤이다.

## 결정

1. **템플릿의 복제는 파일 복사다.** `pgconn`의 테스트 도우미는 복제본을 `CREATE DATABASE … TEMPLATE … STRATEGY FILE_COPY`로 만든다. 복제본의 내용은 같고(같은 파일), WAL과 공유 버퍼를 거치지 않는다. ADR-0120의 결정 1(기본 `WAL_LOG`)을 바꾼다. ADR-0120은 혼자 하나를 복제할 때의 지연(98~668밀리초, 체크포인트 때문)을 보고 `WAL_LOG`를 골랐지만, 테스트는 수백 개가 나란히 복제하고 지우므로 지연보다 서버의 총 작업이 전체 시간을 정한다. `DROP DATABASE`가 어차피 체크포인트를 요청하므로 `FILE_COPY`의 체크포인트는 더럽혀진 버퍼가 적어 가볍다.
2. **오래 걸리는 패키지를 먼저 시작한다.** 구조 계약의 `go:` 절에 `test_first`(단위 이름의 목록)를 두고, 하네스는 `go test`에 그 단위의 폴더를 그 순서로 먼저 주고 그 뒤에 `./...`를 준다(`go-cover.ts`의 `goTestPackages`). 지금 목록은 `adapter.pgingest`, `adapter.pgstore`, `cmd.praxium`이다(재 본 시간의 1~3위이고 4위의 4배가 넘는다). `go test`는 두 번 받은 패키지를 한 번만 돌리므로 돌리는 테스트와 커버리지 프로파일의 내용은 `./...`와 같고, 시작 순서만 바뀐다. 목록의 이름이 단위가 아니면 `GOARCH006`이다. `-p`(동시에 도는 패키지 수)와 시간 제한은 그대로다.
3. **테스트 서버의 설정은 그대로다.** `scripts/with-postgres.sh`는 이미 `fsync=off`, `synchronous_commit=off`, `full_page_writes=off`이고 CI와 로컬이 같은 스크립트를 쓴다. `max_connections`는 잠금 테이블의 크기를 정하므로 바꾸지 않는다(`TestIngestMakingAndDroppingAKGOfTheStandardModelFitsInTheDefaultLockTable`이 기본 잠금 테이블을 기준으로 잰다).

## 전과 후

같은 기계에서 같은 명령(`-json`, `-timeout 40m`), 한 번에 하나씩. 전은 main(3edc1e9), 후는 이 변경을 main에 합친 것이다.

| 무엇 | 전 | 후 |
|---|---|---|
| 전체 벽시계 시간 | 941초 | 781초 |
| `adapter.pgingest` | 182초에 시작, 755초 | 0초에 시작, 660초 |
| `adapter.pgstore` | 202초에 시작, 542초 | 1초에 시작, 473초 |
| `cmd.praxium` | 0초에 시작, 157초 | 474초에 시작, 163초 |
| 패키지 시간의 합 | 1,730초 | 1,541초 |

전의 `cmd.praxium`에서 테스트 하나(`TestReleasePlanRefusesAReleaseWhenAReleaseRelationIsStale`)가 측정용 작업 폴더에 `node_modules`가 없어 0.05초 만에 실패했다(보통 10초 남짓). 전체 시간에는 거의 영향이 없다(`cmd.praxium`은 맨 먼저 157초에 끝났다).

`adapter.pgstore`만 혼자 돌린 비교(파일 복사만 다름): 벽시계 307초 → 297초, 서버 백엔드의 CPU 346초 → 271초, 테스트 프로세스의 CPU 102초 → 81초, WAL 4.2GB → 3.1GB, 체크포인트가 쓴 버퍼 33만 개 → 20만 개. 이 비교는 한 번씩 잰 것이고 벽시계 시간은 같은 기계에서 도는 다른 작업의 영향을 받으므로, 벽시계보다 CPU 시간을 근거로 삼는다.

이 기계(CPU 2개, `-p 2`)에서 후의 781초는 패키지 시간의 합을 2로 나눈 값(770초)에 붙어 있다. 순서로는 더 줄지 않고, 테스트가 쓰는 CPU를 줄여야 더 준다. CI 러너(CPU 4개, `-p 4`)에서는 `adapter.pgingest`가 처음부터 돌고 나머지가 다른 세 자리에서 돌므로, 전체 시간은 대략 컴파일과 `adapter.pgingest`의 시간이다.

## 해 보았지만 하지 않은 것

- **`wal_level=minimal`**: `adapter.pgstore` 혼자 343초(전 307초)였고 WAL이 7.3GB로 늘었다. 트랜잭션 안에서 만든 작은 릴레이션을 커밋 때 통째로 WAL에 쓰기 때문이다.
- **계획 측정 테스트의 준비 실행을 기본 단위 크기로 돌리기**: 두 테스트가 198초에서 101초가 되었지만, 객체 번호(`obj_no`)를 매기는 순서가 달라져 두 번째 실행이 읽는 행 수가 달라졌다(같은 단언이 다른 상태를 잰다). 같은 테스트가 아니므로 하지 않았다.
- **테스트 데이터베이스를 지우지 않고 남기기**: 체크포인트는 줄지만 전체 실행에 수백 개(개당 20MB 넘게)가 쌓여 디스크가 모자란다.
- **시간 제한을 늘리기, 테스트를 빼거나 입력을 줄이기**: 규칙을 느슨하게 하는 것이라 하지 않는다.

## 왜 규칙이 약해지지 않는가

- 돌리는 테스트, 단언, 입력, 커버리지의 대상은 그대로다. `go-test-order.test.ts`가 순서를 바꿔도 단위의 커버리지가 같고 실패한 테스트가 여전히 `GOTEST001`임을 본다.
- 복제본은 템플릿과 같은 파일이다. 복제본을 느린 길로 만든 데이터베이스와 행·시퀀스·`relpages`·통계 수까지 비교하는 ADR-0120의 테스트(`backend/internal/pgconn/tpl_test.go`, `pgstore`·`pgingest`의 `tpl_test.go`)가 새 방식으로 그대로 돈다.
- 잠긴 테스트의 본문은 바뀌지 않는다(`amends_tests` 없음). 바뀐 것은 테스트 파일이 아닌 도우미(`pgconn/testdb.go`)와 하네스다.

## 결과

- 이 기계에서 941초 → 781초(17% 줄음). 지시의 목표(절반 아래)에는 못 미친다. 남은 시간은 테스트의 계산(KG를 만드는 DDL, 식별 계산, 계획 측정)이고, 기다림이나 준비가 아니다.
- 남은 큰 덩어리는 `adapter.pgingest`의 혼자 도는 계획 측정 테스트 둘(이 기계에서 합쳐 약 190초)과, 테스트가 실행 중에 KG를 만드는 일(`graph.NewTestKG`를 거치는 적합성 스위트 등, `adapter.pgstore`에서 200번 넘게, 한 번에 1~2초)이다. 이것을 줄이려면 잠긴 테스트의 본문이나 잠긴 지원 코드(`graph/fixture.go`)를 바꿔야 하므로 따로 결정한다.
- `test_first`의 목록은 재 본 값이 바뀌면 고친다. 목록에 없는 패키지는 전처럼 `./...`의 순서로 시작한다.
