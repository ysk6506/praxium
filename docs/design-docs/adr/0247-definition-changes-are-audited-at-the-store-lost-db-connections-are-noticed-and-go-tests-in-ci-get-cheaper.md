---
title: ADR-0247 정의의 수정과 내보내기를 정의 저장소의 한 곳에서 감사에 남기고, 끊긴 DB 연결을 빨리 알아채고, CI의 Go 시험 비용을 줄인다
kind: decision
status: active
enforced_by:
  - backend/internal/definitions/audit_test.go
  - backend/internal/httpapi/audit_definitions_test.go
  - backend/cmd/praxium/defaudit_test.go
touches_protected: []
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/source-editing.md
  - docs/product-specs/requirements-access.md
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

## 이유

- 길마다 줄을 남기는 방식은 길이 늘 때마다 누락의 위험이 있다. 저장소 쓰기가 모이는 한 곳은 하나뿐이다.
- 핵심 단위가 감사 기록을 가져오면 의존 방향이 어긋난다. 포트를 핵심에 두고 어댑터가 꽂는 방식은 기존 `Observe`(사건 알림)와 같다.
- 값을 적지 않아도 어느 필드가 바뀌었는지는 조사에 충분하다. 값이 필요하면 세트의 개정을 읽는다.

## 대안과 기각 사유

- 라우트마다 `c.audit(...)`를 더한다: 길이 바뀌면 빠진다. 명령줄은 라우트가 아니라서 아예 못 잡는다.
- `Store.Commit`(저장소 포트의 구현)에서 알린다: 구현이 둘(메모리, 파일)이라 둘 다 고쳐야 하고, 저장소는 앞 개정의 문서를 읽는 일을 하지 않는다.
- 줄에 앞뒤 값을 넣는다: 비밀이 섞일 수 있다.
