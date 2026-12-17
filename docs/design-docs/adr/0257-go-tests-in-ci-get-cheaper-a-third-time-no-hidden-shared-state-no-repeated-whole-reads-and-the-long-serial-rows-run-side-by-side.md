---
title: ADR-0257 CI의 Go 시험이 다시 한도에 걸린 원인을 잰 대로 적고, 시험의 일을 줄이고 나눠 돌린다 - 숨은 환경 공유 없애기, 같은 읽기를 되풀이하지 않기, 긴 직렬 구간을 나란히
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/testmain_test.go
  - backend/cmd/praxium/secrethelper_test.go
  - backend/cmd/praxium/secretmore_test.go
  - backend/cmd/praxium/e2e_versions_pg_test.go
  - backend/internal/pgingest/trial_space_test.go
touches_protected: []
updates_docs:
  - docs/product-specs/requirements-operations.md
decision_hash: b2bd68820624b9ab
amended_by:
  - adr: "0258"
    what: 모든 패키지가 한 러너에서 함께 돈다는 CI 추정의 전제가 없어지고, 시간은 가장 긴 조각이 정한다(CI에서 어떻게 될 것으로 보는가)
---
# ADR-0257 CI의 Go 시험이 다시 한도에 걸린 원인을 잰 대로 적고, 시험의 일을 줄이고 나눠 돌린다

## 맥락

main과 모든 풀 리퀘스트의 `test` 잡이 Go 시험의 시간 한도에 걸려 붉어졌다. Go 시험은 CI에서 `go test -count=1 -json -timeout=840s -coverprofile ./...` 한 번으로 모든 패키지를 한꺼번에 돌린다(CPU 4개짜리 러너 하나, 패키지마다 840초, 전체 900초). 최근 main의 실행은 650초(통과), 809초(통과), 900초(`cmd/praxium`이 840초에 끊겨 실패)였고, 풀 리퀘스트 #248도 같은 모양으로 끊겼다. 같은 코드가 러너에 따라 650초에서 900초 넘게까지 달라지므로, 한도가 모자란 것이 아니라 여유가 없다. ADR-0120, 0151, 0159, 0247, 0249가 이미 견본 복사, 일부 병렬, 가비지 수집 간격, 릴리스 빌드 미리 컴파일을 했고, 이 결정은 그 위에 남은 원인을 잰 것이다.

## 원인(잰 것)

CI와 같은 방식(`go test -json`, 서버는 `scripts/with-postgres.sh`, `GOGC=400`)으로 CPU 2개짜리 기계에서 네 패키지(`cmd/praxium`, `internal/pgingest`, `internal/pgstore`, `internal/kgsql`)를 각각 혼자 돌려 쟀다. 시험 한 건씩은 `-run`으로 혼자 돌려 쟀다(병렬 하위 시험이 있는 시험은 묶어서 재면 시간이 부풀어 순위를 믿을 수 없다).

1. **CPU가 병목이고, 시험별 비용은 고르게 퍼져 있다.** 오래 걸리는 시험 몇 건이 아니라 수백 건이 각 5~10초(CPU)를 쓴다. PostgreSQL 백엔드가 CPU의 약 58%, Go 시험 프로그램이 나머지다. 시험마다 데이터베이스를 만들고 지우는 일이 한 건에 CPU 약 0.17초(약 3000개 파일, 전체의 약 10%)이고, 질의 스키마의 `CREATE VIEW`가 `cmd/praxium`과 `pgstore`에서 기록된 PostgreSQL 시간의 절반쯤이다. 질의 스키마의 역할 이름에 설치 토큰이 들어가고 역할은 서버 전체에 하나라서 견본으로 미리 만들 수 없다. 이 둘은 줄이지 않았다(아래).
2. **`cmd/praxium`은 시험 559건 가운데 거의 모두가 직렬이었다.** 직렬 시험이 먼저 돌고, 병렬 시험은 그 뒤에 남은 자리를 채운다. 그래서 CI에서 다른 패키지가 끝난 뒤에도 이 패키지는 CPU 하나만 쓰며 오래 돌았다. 전체 시간이 이 패키지의 직렬 구간(로컬에서 직렬 496건이 272초)으로 정해졌다. 직렬로 남은 까닭 대부분은 시험이 아니라 숨은 공유 상태였다: 비밀(secret) 시험의 도우미 `newSecEnv`가 시험마다 `t.Setenv`로 `HOME`, `XDG_CONFIG_HOME`, `AppData`, `USERPROFILE`을 바꿨고, `t.Setenv`는 병렬 시험에서 쓸 수 없어 이 도우미를 쓰는 시험과 그것을 거치는 서버 도우미(`srkNewAPI`, `trlUpWith`, `irwServeWith`, `wroAPI` 따위)가 모두 병렬이 될 수 없었다. 또 서버를 띄우는 도우미 열두 개는 `pgconn.TestInParallel`을 부르지 않았다.
3. **`pgingest`의 `Trs` 시험 둘은 같은 계산을 표마다 되풀이했다.** `TestTrsATrialOfASourceTheKGDoesNotHaveYet…`와 `TestTrsATrialOfAComputationOfEverything…`는 시험 전의 KG 지문(모든 표의 `md5`)을 표마다 한 번씩 모아 두고, 시험 뒤에 표 하나를 비교할 때마다 **KG 전체의 지문을 다시 계산했다**(`for k, b := range before { trsFingerprint(t, s)[k] … }`). 표가 N개면 N번의 전체 읽기다(N x N). 혼자 돌려 한 건에 34초(CPU)였고 CI에서 2분 36초씩 걸린 시험이 이것이다.
4. **`E2eVersions`는 같은 두 실행을 차례로 했다.** 서로 다른 데이터베이스에서 같은 순서를 두 번 도는 시험이 한 줄로 돌았다.
5. **재 보고 쓰지 않은 것(원인이 아니었던 것)**: 연결을 여는 비용(연결 한 번에 CPU 1.6밀리초), `testKGKey`(호출당 12밀리초), `go vet`(캐시됨), 서버의 쉬는 프로세스(체크포인터, 백그라운드 라이터, 자동 정리의 CPU 합이 1초 남짓).

## 결정

1. **시험이 환경 변수를 시험마다 바꾸지 않는다.** `cmd/praxium/testmain_test.go`의 `TestMain`이 한 번만 설정 폴더를 임시 폴더로 정한다(`XDG_CONFIG_HOME`, `AppData`). 시험이 사람의 실제 설정 폴더를 건드리지 않는다는 보장은 그대로다. `HOME`은 일부러 건드리지 않는다: `go build`와 `git`이 `HOME` 아래에 캐시를 두므로, 바꾸면 릴리스 빌드 시험이 빈 캐시에서 프로그램 전체를 다시 컴파일한다. `newSecEnv`는 `t.Setenv`를 하지 않고 `pgconn.TestInParallel(t)`로 병렬이 된다. 이 폴더가 임시 폴더 아래라는 것을 확인하던 시험(`secretmore_test.go`)은 같은 단언을 임시 폴더(`testHome`)로 한다(macOS는 설정 폴더를 `HOME`에서 얻으므로 이 단언에서 뺀다).
2. **서버와 저장소를 띄우는 도우미가 병렬을 켠다.** 도우미 열두 개(`writeWorld`, `isvNewSource`, `hcpNewAPI`, `hldMainKG`, `rsmLeftHalfDone`, `gsdServeWith`, `gqdLoadedWith`, `cfvAPI`, `psmTCP`, `irwServeWith`, `wroAPI`, `trlUpWith`, `srkNewAPI`, `newPlanRepo`)와 시험 일곱 건(서버 잠금, 연결 소켓, 풀 설정, 낡은 FalkorDB, 품질 관측)이 첫 줄에서 `pgconn.TestInParallel(t)`를 부른다. 이 시험들은 이미 자기 데이터베이스와 자기 포트와 자기 임시 폴더를 쓴다.
3. **`E2eVersions`의 두 실행을 나란히 돌린다.** 데이터베이스가 서로 다른 두 실행을 병렬 하위 시험 둘로 하고, 단언은 그대로 두 결과를 비교한다.
4. **전체 KG 지문은 한 번만 읽는다.** 두 `Trs` 시험은 시험 뒤의 지문을 한 번 모아 표마다 비교한다. 단언(KG가 시험 전과 같다는 것)은 같고 표 N개 비교 각각이 읽던 KG 전체 읽기가 한 번으로 준다.
5. **직렬로 남기는 시험은 이유가 있는 것만이다.** 제품 전역 변수를 바꾸는 시험(`servingguard`, `servingwatch`가 `markWaitRounds`, `markWatchEvery`를 바꾼다), `t.Chdir`을 쓰는 시험, 서버 전체의 역할을 만드는 `queryharden` 계열(역할이 서버 전체에 하나다), 릴리스 빌드 시험, 잠금 표 크기와 계획을 재는 시험은 그대로 직렬이다.
6. **앞으로의 규칙.** 새 PostgreSQL 시험은 자기 데이터베이스(`NewTestDatabase` 계열)를 쓰고 `pgconn.TestInParallel(t)`(또는 패키지의 같은 뜻의 도우미)로 병렬이 된다. 시험 안에서 `t.Setenv`, `t.Chdir`, 제품 전역 변수의 변경을 하지 않는다(필요하면 `TestMain`에서 한 번 하거나 제품 코드가 값을 받게 한다). 같은 계산을 반복문 안에서 되풀이하지 않는다(KG 전체를 읽는 도우미는 반복문 밖에서 한 번 부른다). 직렬로 두려면 이유(전역 상태, 서버 전체의 자원, 계획이나 잠금 표를 재는 시험)를 시험 위 주석에 적는다. 이 규칙을 검사로 만드는 제안은 아래에 적었다.

## 잰 결과(로컬 CPU 2개, 패키지를 각각 혼자 돌림, `-json`, `GOGC=400`)

| 패키지 | 바꾸기 전 벽시계 | 바꾼 뒤 벽시계 | 바꾸기 전 CPU(PostgreSQL + Go) | 바꾼 뒤 CPU |
| --- | --- | --- | --- | --- |
| `cmd/praxium` | 414초 | 233~346초(네 번: 346, 265, 233, 272) | 275 + 159 = 434초 | 354~368초(서버를 새로 띄운 두 번) |
| `internal/pgingest` | 506초 | 467초, 505초 | 531 + 177 = 708초 | 565~599초 |
| `internal/pgstore` | 405초 | 손대지 않음 | 457 + 110 = 567초 | 같음 |
| `internal/kgsql` | 151초 | 손대지 않음 | 151 + 60 = 211초 | 같음 |
| 네 패키지 합 | | | 1920초 | 1686~1745초(8~12% 적음) |

- 시험 한 건: 두 `Trs` 시험은 혼자 돌려 30.5초, 31.9초(벽시계)에서 3.9초 안팎으로 줄었다(CPU로 약 34초에서 4초).
- `cmd/praxium`의 직렬 시험은 496건에서 줄었고 벽시계가 기계의 다른 작업에 따라 233~346초로 흔들렸다. 바꾸기 전 414초도 같은 기계의 한 번이다. 비교는 CPU 합으로 한다.
- 바꾸기 전 `cmd/praxium` 실행은 `TestRldThePeriodMovesAKGOnceItsLeaseIsFree`가 한 번 실패했다("data folder … held by another praxium process"). 바꾼 뒤 네 번에서는 이 시험이 실패하지 않았다. 원인을 찾지 못했고 이 결정이 고친 것은 아니다.
- 서버 한 대에서 같은 패키지를 연달아 두 번 돌리면 `queryharden`, `smp` 시험이 "role already exists"로 실패한다(역할이 서버 전체에 하나이고 시험이 남긴다). CI는 서버를 새로 띄우므로 해당 없고, 반복 측정은 서버를 새로 띄워 한다.

## CI에서 어떻게 될 것으로 보는가(추정, 재지 않았다)

- 전제: CI 러너는 CPU 4개이고 모든 패키지가 한꺼번에 돌아 CPU가 병목이다. 전체 시간은 대략 전체 CPU 합을 4로 나눈 값에 맨 끝에서 CPU를 다 못 쓰는 꼬리를 더한 값이다.
- 네 패키지의 CPU 합이 8~12% 줄었다(ADR-0247의 패키지 전체 합 약 2400초에 비추면 약 7~9%). 이만큼 러너 시간이 줄고, 더 중요하게는 `cmd/praxium`이 끝에서 CPU 하나만 쓰던 꼬리가 줄었다(직렬 구간이 짧아졌다).
- **한도 대비 30% 여유(630초 이하)를 보장하지 못한다.** 정상 속도의 러너(최근 통과 실행 650초)에서는 이 정도거나 약간 아래로 보고, 가장 느린 러너(900초 이상)에서는 800초 안팎으로 보아 통과하지만 여유가 얇다. 더 줄이려면 아래 "하지 않은 일"의 항목(질의 스키마 비용, 시험마다 데이터베이스 만들기와 지우기)을 제품 설계와 함께 다뤄야 한다.
- CI의 실제 값은 이 변경이 main에 들어간 뒤 `GOTEST007` 줄로 본다. 그 값을 이 문서 아래에 더한다.

## 확인한 것

- `cmd/praxium`: 바꾼 뒤 네 번 돌렸다. 세 번(새 서버 셋)은 모두 통과했고, 한 번(앞 실행과 같은 서버)은 앞 실행이 남긴 서버 역할 때문에 시험 둘(`Harden…`, `Smp…`)이 "role already exists"로 실패했다(위 설명. 이 시험들은 이 결정이 건드리지 않았다). `pgingest`는 서버를 새로 띄워 두 번 통과했다. 경주 검출기(`-race`)로 `cmd/praxium`(664초)과 `pgingest`(597초) 전체를 한 번씩 돌렸고 모두 통과했으며 `DATA RACE`는 없었다.
- 파일 크기(500줄)와 함수 복잡도(12) 부채 검사, `gofmt`, `go vet`는 통과했다.

## 하지 않은 일

- 한도(900초, 840초)를 올리지 않았다. 시험을 없애거나 건너뛰거나 단언을 느슨하게 하지 않았다. 규모 시험(`TestIdnEveryStatementOfAUnit…` 따위)의 크기를 줄이지 않았다. 패키지를 쪼개지 않았다.
- `CREATE DATABASE` 방식을 `WAL_LOG`로 바꾸는 것: `FILE_COPY`(ADR-0151)가 더 싸다(데이터베이스 120개를 만들고 지우는 데 CPU 2.7초 대 4.6초, 벽시계 2.0초 대 3.7초).
- 서버 설정으로 줄이는 것: `fsync`, `synchronous_commit`, `full_page_writes`, `jit`는 이미 꺼져 있다. 서버의 쉬는 프로세스가 쓰는 CPU는 1초 남짓이라 `wal_level`, 체크포인트 설정에서 얻을 것이 없다고 보았다.
- 질의 스키마를 견본으로 미리 만드는 것(역할이 서버 전체에 하나이고 이름에 설치 토큰이 있다), 시험을 질의 스키마가 없는 모델로 바꾸는 것(시험마다 판단이 필요하고 얻는 것이 전체의 2% 안팎), 데이터베이스 지우기를 시험이 끝난 뒤로 미루는 것(끝날 때 남는 데이터베이스가 생긴다), 시험 데이터 폴더를 메모리에 두는 것(ADR-0249가 기각), `HOME`을 시험 전체에서 바꾸는 것(위 결정 1)은 하지 않았다.
- `pgstore`와 `kgsql`은 손대지 않았다. 같은 모양의 되풀이 계산을 찾았으나(KG 전체를 읽는 도우미를 반복문 안에서 부르는 곳) 이 두 패키지에서는 `Trs`와 같은 크기의 것을 찾지 못했다. 시험별 CPU는 5~10초로 고르게 퍼져 있다.

## 남은 위험

- 이제 더 많은 시험이 동시에 돈다. 시간으로 기다리는 시험(제한 시간, 폴링)은 부하가 높을 때 더 흔들릴 수 있다. 서버의 `max_connections=200` 안에서 도는지는 `cmd/praxium`의 네 번 실행과 경주 검출기 실행에서 문제가 없었으나 CI의 4 CPU에서 같은 병렬 수로 도는 것은 아니다.
- `wroClosedPort`는 닫힌 시험 서버의 포트가 "닫혀 있다"는 것을 쓴다. 병렬 시험이 같은 임시 포트를 다시 받을 확률이 아주 작게 있다. 고치지 않았다.
- macOS에서는 설정 폴더가 임시 폴더 아래라는 단언을 하지 않는다(그 보장은 Linux와 Windows의 `TestMain` 설정으로 지킨다).
- 이 결정은 CI의 한도에서 여유를 일부 만들 뿐이다. 러너가 1.4배 넘게 느리면 여전히 걸릴 수 있다.

## 앞으로의 규칙을 지키게 하는 검사 제안(이 결정은 더하지 않는다)

검사 규칙은 이 결정에서 더하거나 바꾸지 않았다. 더한다면 다음 모양이 싸다. (가) `cmd/praxium`과 패키지의 `_test.go`를 훑어, `NewTestDatabase` 계열을 부르는 시험이 `TestInParallel`(또는 `t.Parallel`)을 부르지 않고 직렬 이유 주석도 없으면 알린다. (나) 병렬로 도는 시험 파일에서 `t.Setenv`, `t.Chdir`이 있으면 알린다(Go가 실행 중에 패닉으로 막지만, 막힌 시험이 직렬로 남는 쪽으로 고쳐지기 쉽다). 시험으로 두면 `harness/src/checks/` 아래에 보호 경로 변경이 되므로 별도 결정으로 한다.

## 대안과 기각 사유

- 한도를 올린다: 느려지는 것을 가릴 뿐이다.
- `-p`와 `-parallel`을 바꾼다: CPU가 병목이어서 일의 양이 같으면 전체 시간이 줄지 않는다.
- 시험 크기를 줄인다, 패키지를 쪼갠다: ADR-0151, ADR-0247이 이미 기각했다.
