---
title: ADR-0247 정의의 수정과 내보내기를 정의 저장소의 한 곳에서 감사에 남기고, 끊긴 DB 연결을 빨리 알아채고, CI의 Go 시험 비용을 줄인다
kind: decision
status: active
enforced_by:
  - backend/internal/definitions/audit_test.go
  - backend/internal/httpapi/audit_definitions_test.go
  - backend/cmd/praxium/dbsock_test.go
  - backend/cmd/praxium/dbtimeouts_test.go
  - backend/cmd/praxium/defaudit_test.go
touches_protected: []
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/source-editing.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/postgres-ha.md
  - docs/guides/operate-the-server.md
decision_hash: b57ca2c5c911b05e
---
# ADR-0247 정의의 수정과 내보내기를 정의 저장소의 한 곳에서 감사에 남기고, 끊긴 DB 연결을 빨리 알아채고, CI의 Go 시험 비용을 줄인다

## 맥락

작은 일 셋을 한 결정으로 묶는다. 셋 다 새 구조를 만들지 않고 이미 있는 장치를 한 곳에 모아 쓰는 일이다.

1. 감사 기록(`audit_record`)에는 권한 부여, 승인, 시크릿 사용, 읽기, 운영 액션이 남지만 정의 자체의 수정과 내보내기는 없었다(REQ-164의 남은 몫). 정의를 쓰는 길은 여럿이다: 제안의 병합(병합 대기열 포함), 정의 항목의 직접 저장, 되돌리기(복원 제안의 병합), 명령줄의 `model apply`, `ingest import`, `definitions revert`. 라우트마다 줄을 남기면 길이 하나 늘 때마다 빠질 수 있고, 다른 변경(API 재설계)이 쓰기 길을 고치고 있어 더 그렇다. 예전부터 있는 `definition_items_applied` 줄은 한 라우트가 자기 요청을 말하는 줄이어서 다른 길은 보지 못한다.
2. 서버의 PostgreSQL 연결은 상대가 사라져도(방화벽이 조용히 끊는 경우 따위) 운영체제가 알려 줄 때까지 기다린다. REQ-556은 이를 TCP keepalive와 `TCP_USER_TIMEOUT`으로 알아채라고 하고, 모든 DB 호출에 시한이 걸려 있음을 검사가 확인하라고 한다.
3. CI의 Go 시험 전체 한도는 900초, 패키지 한도는 840초다. 한도에 걸려 풀 리퀘스트를 다시 돌리는 일이 잦다. `pgingest` 하나가 830초 가까이 쓴다.

## 결정

### 정의의 감사

1. **감사를 남기는 자리는 정의 서비스가 세트를 쓰는 한 곳(`applyOn`)이다.** 정의가 바뀌는 길은 모두 `Service.applyOn`에서 새 정의 세트를 쓰고 끝난다(직접 적용, 병합, 되돌리기와 복원은 병합이다). 쓰기가 성공한 바로 뒤, 같은 함수가 `Auditor.Changed`로 세트가 무엇을 했는지 알린다. 길이 새로 생기거나 바뀌어도 세트를 쓰는 한 이 줄은 빠지지 않는다. 바꿀 것이 없어 세트가 만들어지지 않은 요청은 알리지 않는다.
2. **`definitions.Auditor`는 포트이고 핵심 단위는 `kernel`만 가져온다.** 포트는 `ChangeRecord`(행위자, 시각, 세트 번호와 직전 번호, `origin`, 제안 번호, 항목별 `ItemChange`)와 `ExportRecord`를 받는다. 서비스는 `Config.Auditor` 또는 `SetAuditor`로 받는다. 서버와 명령이 서비스를 열 때 꽂는다(`cmd/praxium`의 `deps.audit`).
3. **바뀐 필드는 이름만 적는다.** 새 항목은 `added`, 있던 항목은 `changed`(앞 개정과 문서를 비교해 다른 필드를 `connection.port`처럼 세 단계까지의 경로로), 뺀 항목은 `removed`다. 값은 앞뒤 어느 쪽도 적지 않는다. 한 줄에 200개까지 적고 나머지는 `omitted_items`로 센다. JSON 객체가 아닌 문서는 `(document)`로 적는다.
4. **어댑터가 감사 기록의 한 줄로 바꾼다.** `httpapi.DefinitionsAuditor`는 `access.AuditLog`에 `definition_changed`(대상 `definition_set`, id는 세트 번호)와 `definition_exported`를 쓴다. 행위자 종류는 사람이면 `person`, 에이전트면 `system_account`이고 대리한 사람과 에이전트 실행이 상세에 있다. 상세는 기존 `CleanDetail`(비밀 키 이름과 토큰 모양을 거름)을 한 번 더 거친다. 줄을 쓰지 못하면 오류를 로그에 남기고, 이미 저장된 변경은 되돌리지 않는다(되돌리면 호출한 쪽이 실패로 알고 다시 시도해 헤드가 움직였다는 충돌을 만난다).
5. **내보내기는 읽는 길에서 알린다.** 읽기는 저장소에 쓰지 않으므로 `Service.RecordExport`를 읽어 내보내는 쪽이 부른다: `GET /v1/definition-items/{item_id}`(정의 문서와 개정을 내려주는 길)와 `praxium model export`. 줄에는 판 번호와 항목의 종류, id, 이름, 개정 번호만 있고 문서는 없다.
6. **감사 기록이 없는 명령줄.** 데이터 폴더만 여는 명령(`model apply`, `ingest import`, `definitions revert`, `model export`)에는 감사 표가 없다. 그래서 `httpapi.LogDefinitionsAuditor`가 같은 사실의 요약(행위자, 세트 번호, `origin`, 항목 수와 종류별 개수)을 `audit: true` 로그 한 줄로 남긴다. 세트 자체의 기록(누가, 언제, 메시지)은 정의 이력이 추가 전용으로 보관한다.
7. **기존 줄과의 관계.** `definition_items_applied`(한 라우트가 자기 요청과 접속 변경 사유를 말하는 줄)와 `definition_approved` 따위는 그대로 둔다. 새 줄은 요청이 아니라 저장된 세트를 말하므로 같은 변경에 줄이 둘 남는 것은 의도다.

### 끊긴 DB 연결

8. **소켓에 keepalive와 `TCP_USER_TIMEOUT`을 건다.** 서버가 PostgreSQL에 여는 모든 연결(쓰기, 읽기, 질의, 감사 풀, 서버 잠금 연결)은 합성 루트(`cmd/praxium`)가 만든 dialer로 연다. `pgconn.Config.Dialer`(`pq.Dialer`)가 그 자리이고, `pgconn`은 `net`도 `syscall`도 가져오지 않는다(ADR-0091). 기본값은 keepalive 유휴 10초, 간격 5초, 3회와 `TCP_USER_TIMEOUT` 30초다. 쉬는 연결은 10 + 3 x 5 = 25초에, 보낸 데이터가 확인되지 않는 연결은 30초에 닫힌다. 25초는 30초보다 작아서 두 설정이 서로를 가리지 않는다. 오래 도는 문장은 건드리지 않는다: 서버가 데이터를 받았다고 계속 답하므로 연결은 살아 있고, 문장의 시간은 역할의 한도(`statement_timeout` 따위)가 가른다. 연결 시한(`connect_timeout`)은 이미 기본 5초다.
9. **값은 설정이다.** `-store-tcp-keepalive-idle`, `-store-tcp-keepalive-interval`, `-store-tcp-keepalive-count`, `-store-tcp-user-timeout`. 0은 기본값이고 음수는 그 설정을 끈다. 연결 문자열에는 적지 않는다(그런 키는 시작 파라미터로 나가므로 이미 거절한다). `TCP_USER_TIMEOUT`은 Linux에만 있어서 `dbsock_linux.go`가 걸고 다른 운영체제는 keepalive만 쓴다(`dbsock_other.go`). 서버와 같은 규칙을 쓰는 명령(`ingest run` 따위)도 같은 기본값을 가진다.
10. **시한 없는 DB 호출이 없음을 시험이 확인한다.** `cmd/praxium/dbtimeouts_test.go`가 제품 코드를 훑는다. (가) `sql.Open`과 `sql.OpenDB`는 연결 계층(`pgconn`)과 원본 DB를 읽는 `pgsource`에서만 부른다. (나) 문맥을 받지 않는 호출(`Query`, `QueryRow`, `Exec`, `Prepare`, `Begin`, `Ping`)이 없다. (다) `BeginTx`는 역할의 한도를 거는 `pgconn`과, 한도를 스스로 거는 `queryexec`와 `pgsource`에서만 부른다. 나머지 모든 코드는 `Pool.Tx`를 거치고, 이것이 문장, 잠금 대기, 트랜잭션 시간의 한도를 건다(REQ-571). 목록 밖의 파일이 새로 호출하면 시험이 실패한다.

### CI의 Go 시험 시간

11. **먼저 잰다.** 이 저장소의 CI와 같은 방식(`go test -count=1 -json -timeout=840s -coverprofile`, PostgreSQL은 `scripts/with-postgres.sh`)으로 전체를 돌려 패키지별, 시험별 시간을 모았다. 측정한 기계는 CPU 2개를 다른 작업과 나눠 썼고 CI보다 가볍다(예전에는 CI의 `pgingest`가 830초 가까이 걸렸다고 알려졌으나 최근 main의 CI는 628초다). 그래서 이 기계의 값은 시험별 순위와 구성을 보는 데만 쓰고, 전후의 판단은 CI의 값으로 한다.
12. **시간이 어디에 드는지.** 시험 한 건이 쓰는 시간의 대부분은 Go 코드가 아니라 PostgreSQL이 문장을 실행하는 시간이다(CPU 표본에서 Go 쪽은 3분의 1 남짓). 시험마다 드는 준비(데이터베이스 견본 복사)는 이미 견본 복제(`NewTestDatabaseFrom`, `NewTestDatabaseWithKG`)로 줄어 있다. CI에서 잰 값(main의 최근 성공한 실행, 전체 704초)은 패키지별로 `pgingest` 628초, `pgstore` 536초, `cmd/praxium` 505초, `kgsql` 217초, `ingestsvc` 179초이고, 오래 걸린 시험은 `pgstore`의 `Pxt`(확장이 어느 단계에서 멈춰도 같은 모양) 204초, `ingestsvc`의 `Wdv`(스트림의 부피) 145초, `pgingest`의 계획 측정 127초, `cmd`의 `E2eVersions` 73초와 배포 만들기 72초다. 이 기계에서 잰 순위와 같은 시험들이 위에 있다.
    - `pgingest` 계획 측정 시험은 시간을 쪼개 보았다(원본 21,000건짜리 하나를 혼자 돌려서 92초): 데이터 만들기에 해당하는 첫 실행의 식별이 70초, 재는 두 번째 실행이 14초(그중 문장 계획을 묻는 시간 6초), 나머지 적용과 청소가 몇 초다. 즉 재는 일이 아니라 준비 단계가 4분의 3이었다. 이 시험이 지키는 것(REQ-883: 한 단위가 읽는 행 수가 원본 크기에 따라 늘지 않음)은 두 번째 실행의 단위 크기로 정해지고 첫 실행은 두 번째가 바꿀 KG를 만들 뿐이다. 그래서 크기(7,000건과 21,000건)는 그대로 두고, 첫 실행만 단위를 10배(1,000건)로 키워 문장 수를 줄였다. 식별 결과는 단위 크기와 무관하며, 단언은 하나도 바꾸지 않았다.
    - 크기를 줄이는 방법은 쓰지 않았다. 반으로 줄이면 한 단위(100건)와 쪽(1,000건)의 경계 때문에 읽는 행 수의 비율이 달라져 이 시험이 실패한다(실제로 해 보았다).
13. **한 일: 서로 독립인 시험을 함께 돌린다.** 시험의 내용과 결과는 그대로다. (가) `kgsql`의 읽기 시험 열 건 남짓이 `pgconn.TestInParallel`로 자기 데이터베이스에서 병렬로 돌고(시간을 재는 대기 시험은 그대로 혼자 돈다), 걸음 수만큼 되풀이하는 `walk_prop`의 씨앗 시험도 병렬이다. (나) `pgingest`의 중간에 끊는 위치별 시험(`idn_resume`)은 위치마다 병렬 하위 시험이다. (다) `ingestsvc`의 부피 시험 두 모드도 병렬이다. (라) `pgstore`의 `Pxt`는 멈추는 단계마다 자기 KG와 자기 저장소 연결을 가지므로(멈춤 훅이 저장소에 걸린다) 단계별 하위 시험으로 나눠 병렬로 돈다. (마) `pgingest`의 계획 측정 시험은 위의 첫 실행 단위를 키운다.
14. **하지 않은 일.** 한도(900초, 840초)를 올리지 않았다. 패키지를 쪼개지 않았다(`pgingest`의 커버리지가 90%에서 24%로 떨어진 적이 있다). 시험을 없애거나 건너뛰게 하거나 단언을 느슨하게 하지 않았다. 시험 크기는 줄이지 않았다.

### 측정 결과(CI와 같은 방식, CPU 2개, 다른 작업과 나눠 씀)

| 패키지 | 바꾸기 전(전체 실행) | 바꾼 뒤(8개 패키지 함께) | 바꾼 뒤(3개 패키지 함께) |
| --- | --- | --- | --- |
| `pgingest` | 602초 | 609초 | 636초 |
| `pgstore` | 494초 | 358초 | |
| `cmd/praxium` | 302초 | 365초 | |
| `kgsql` | 199초 | 173초 | 211초 |
| `ingestsvc` | 129초 | 116초 | 129초 |
| `httpapi` | 57초 | 104초 | |
| 전체 벽시계 | 1125초 | 993초(8개 패키지만) | 639초(3개 패키지만) |

가장 오래 걸린 시험(바꾸기 전, 초): `pgingest` 계획 측정 134, `pgstore` 확장이 어느 단계에서 멈춰도 같은 모양(`Pxt`) 103, `ingestsvc` 부피(`Wdv`) 63, `pgstore` KG 만들기와 지우기 51, `kgsql` 번호로 걷기 44, 원본 점검(Kafka TLS) 30, `cmd` 버전(`E2eVersions`) 28, `pgstore` 서버 둘(`PxtTwoServers`) 24, `cmd` 정의(`E2eDefinitions`) 24, `kgsql` 신선도 20, 배포 만들기 20, `kgsql` 범위 19, `pgstore` 19, 18, 18, `ipc` 18, `httpsource` 18, `pgstore` 손상된 스키마 18, `pgingest` 멈추는 실행 17, 점검 17.

읽는 법과 한계:

- 같은 기계에서 다른 작업이 함께 돌아 같은 코드의 시간이 10~30% 흔들린다(위 표의 `cmd`와 `httpapi`는 바꾼 것이 없는데도 두 배 가까이 달라졌다). 그래서 이 표(시험 하나를 고친 것은 반영되지 않은 값)로는 줄었다고도 안 줄었다고도 말하지 못한다.
- 병렬로 돌린 시험은 CPU가 더 많은 기계(CI의 실행기)에서 효과가 크다. 이 기계는 CPU 2개를 PostgreSQL이 이미 다 써서 병렬 이득이 거의 없다.
- 같은 기계에서 시험 하나씩 잰 값(바꾸기 전 → 바꾼 뒤): `pgingest` 계획 측정 134초(네 하위 시험 함께) → 74초, `pgstore` `Pxt` 103초 → 58초. 이 기계는 CPU가 2개라 병렬의 이득이 작으므로 CI에서는 더 줄 것이다.
- `kgsql`의 `TestLcvTheSortAndTheFields…`는 바꾸기 전에도 자주 실패했다. 원인은 시험에 있었다: 「한 타입에만 있는 속성」을 첫 객체들이 가진 속성 이름을 맵의 순서대로 훑어 골랐는데, 첫 객체가 값을 안 가졌을 뿐 모든 타입이 선언한 속성이 골라지면 정렬이 거절되지 않았다. 이제 모델에서 이름순으로 첫 번째로, 한 타입은 선언하고 다른 타입은 선언하지 않은 속성을 고른다. 단언은 그대로이고 20번 되풀이해도 흔들리지 않는다.
- **CI 시간 비교는 이 기계가 아니라 CI의 값으로 한다.** 이 가지는 푸시해도 CI가 돌지 않는다. 풀 리퀘스트를 만든 뒤 CI의 `GOTEST007` 줄(위 기준값과 같은 항목)로 전후를 비교하고, 그 값을 이 표 아래에 더한다. 목표는 `pgingest` 600초 이하, 전체가 한도(900초)에 여유 있게 드는 것이다.

## 이유

- 길마다 줄을 남기는 방식은 길이 늘 때마다 누락의 위험이 있다. 저장소 쓰기가 모이는 한 곳은 하나뿐이다.
- 핵심 단위가 감사 기록을 가져오면 의존 방향이 어긋난다. 포트를 핵심에 두고 어댑터가 꽂는 방식은 기존 `Observe`(사건 알림)와 같다.
- 시험 시간은 시험의 크기를 줄여 얻으면 확인하는 내용이 달라진다. 독립인 시험을 함께 돌리는 것은 내용을 바꾸지 않고 비용만 옮긴다. 한도를 올리거나 패키지를 쪼개는 것은 문제를 가린다.
- 값을 적지 않아도 어느 필드가 바뀌었는지는 조사에 충분하다. 값이 필요하면 세트의 개정을 읽는다.

## 대안과 기각 사유

- 라우트마다 `c.audit(...)`를 더한다: 길이 바뀌면 빠진다. 명령줄은 라우트가 아니라서 아예 못 잡는다.
- `Store.Commit`(저장소 포트의 구현)에서 알린다: 구현이 둘(메모리, 파일)이라 둘 다 고쳐야 하고, 저장소는 앞 개정의 문서를 읽는 일을 하지 않는다.
- 줄에 앞뒤 값을 넣는다: 비밀이 섞일 수 있다.
- 계획 측정 시험의 크기를 반으로 줄인다: 확인하는 내용(원본이 커져도 읽는 행 수가 늘지 않음)이 달라지고 실제로 실패했다.
- `pgingest`를 패키지 둘로 쪼갠다: 커버리지가 떨어진다.
- 한도를 올린다: 느려지는 것을 가릴 뿐이다.
