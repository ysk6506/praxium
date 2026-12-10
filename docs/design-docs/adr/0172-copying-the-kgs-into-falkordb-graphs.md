---
title: ADR-0172 KG를 FalkorDB 그래프로 복사한다 — 진실은 PostgreSQL 하나, 그래프는 사본
kind: decision
status: active
enforced_by:
  - backend/internal/falkorsink/client_test.go
  - backend/internal/falkorsink/export_test.go
  - backend/internal/falkorsink/shape_test.go
  - backend/internal/pgingest/exportcursor_test.go
  - backend/cmd/praxium/falkor_test.go
touches_protected:
  - harness/config/architecture.yaml
  - harness/config/test-lock.json
  - docs/product-specs/requirements-operations.md
updates_docs:
  - ARCHITECTURE.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-operations.md
decision_hash: 3e6ec0a3a6664878
amended_by:
  - adr: "0207"
    what: 그래프가 있는지와 인덱스가 있는지를 오류 글(`empty key`, `already indexed`)이 아니라 `GRAPH.LIST`와 `CALL db.indexes()`로 본다. 실수의 리터럴, 같은 묶음 안의 같은 id, 종류가 섞인 목록의 속성을 바꾼다. 시험용 가짜 서버가 서버 버전별 글과 응답 모양을 따른다
  - adr: "0212"
    what: 결정 4의 전체 적재가 중간에 실패해도 커서가 이전 값으로 남는 것
---
# ADR-0172 KG를 FalkorDB 그래프로 복사한다 — 진실은 PostgreSQL 하나, 그래프는 사본

## 맥락

사용자가 KG를 Cypher로 읽고 싶어 한다. KG의 진실은 PostgreSQL 하나이고(ADR-0006) 이 결정으로 바뀌지 않는다. 사용자가 고른 저장소(FalkorDB)로 제품 자신의 데이터를 내보내는 일이라서, 현실 시스템에 쓰지 않는다는 원칙(ADR-0141)과 어긋나지 않는다.

## 결정

1. **FalkorDB는 KG의 사본이다.** 수집 실행이 성공하면 그 KG의 현재 상태를 그래프로 적재한다. 적재가 실패해도 KG 적용은 실패하지 않고(실행은 성공, 종료 코드 0), 실패한 이유 코드를 남기며, 다음 실행이 이어서 맞춘다.
2. **그래프 하나가 KG 하나다.** 이름은 기본 `praxium_{kg}`이고 `{kg}`가 있는 틀로 바꾼다. 객체는 타입 이름을 레이블로 가진 노드, 링크는 링크 타입 이름의 관계(방향은 KG의 링크 방향)다. 둘 다 속성 `praxium_id`(ID)를 가지고, 노드는 `praxium_name`(표시 이름)과 `praxium_id`의 인덱스를 가진다. 속성은 KG의 현재 값이다(수량은 `<이름>`과 `<이름>_unit`, 시각은 ISO 8601 글, 없는 값은 속성 없음, 스칼라가 아닌 값은 JSON 글). 닫힌 객체의 노드는 `DETACH DELETE`로 지운다.
3. **민감도가 `open`보다 높은 속성은 복사하지 않는다.** 그래프에는 KG의 읽기 통제(ADR-0012)가 없기 때문이다.
4. **증분 적재.** 새 표 `kg_export_cursor`(마이그레이션 0016)에 KG와 도착지(서버와 그래프 이름)마다 마지막으로 적재한 세대와 변경 번호, 마지막 시도의 결과(성공 여부, 이유 코드, 쓴 노드·관계·지운 수)를 남긴다. 다음 적재는 `core.graph`의 변경 피드(`AppliedChanges`, `LightChanges`)로 그 뒤에 바뀐 객체와 링크를 알아내 지금 상태를 읽어 반영하고, 지워진 것은 이전 상태에서 레이블을 알아내 지운다. 기록이 없거나 세대가 바뀌었거나(복원) 변경 번호가 뒤로 갔거나 사람이 요청하면 그래프를 지우고 전부 넣는다. 쓰기는 모두 `MERGE`와 `SET n = props`라서 같은 변경을 다시 보내도 같다.
5. **새 유닛 `adapter.falkorsink`.** 새 모듈 없이 표준 라이브러리로 최소 RESP 클라이언트(연결, `AUTH`, TLS, `GRAPH.QUERY`, 시간 제한)를 가진다. 쿼리 글에는 모델의 이름(레이블, 관계 타입)만 검사해 백틱으로 감싸 넣고, KG의 값은 모두 `CYPHER 이름=리터럴` 파라미터로 이스케이프해 보낸다. 데이터베이스를 모르고, 변경 번호는 `core.graph`의 `ExportKeeper`로 받는다(`adapter.pgingest`가 구현). 이 연결은 소스를 읽는 것이 아니라 운영자가 고른 도착지로 가는 것이라서 ADR-0091의 `adapter.egress`를 거치지 않고 `net`과 `crypto/tls`를 직접 쓴다(`restricted_stdlib`에 이 유닛을 더한다). 인증서는 언제나 검사하고, 링크 로컬(클라우드의 메타데이터 주소)·멀티캐스트·지정되지 않은 주소로는 연결하지 않는다. 비밀번호는 어떤 오류와 로그와 출력에도 나오지 않는다. 시험용 가짜 서버(`Fake`)는 조립부의 테스트도 쓰도록 이 유닛의 제품 코드에 둔다.
6. **설정과 명령.** `api serve`(`-source-ingestion`일 때 실행이 끝날 때마다)와 `ingest run`은 같은 플래그 `-falkordb-addr`(없으면 끔), `-falkordb-password-file`, `-falkordb-user`, `-falkordb-tls`, `-falkordb-ca-file`, `-falkordb-graph`를 가진다. `praxium kg export falkordb`는 같은 플래그로 그래프를 지우고 전부 다시 넣는다. 실행 보고에는 적재 결과 한 줄(`-json`이면 `falkordb` 객체)이 붙는다. 수집 실행 서비스(`ingestsvc`)는 실행이 끝난 뒤 부르는 `Ended` 훅만 더한다.

## 결과

- KG를 Cypher로 읽는 길이 생기고, 진실의 위치와 읽기 통제는 그대로다.
- 모델이 바뀌어도(속성 이름이 바뀜) 증분 적재는 바뀐 객체만 새로 쓴다. 그래프 전체를 새 모델로 맞추려면 전부 다시 적재한다.
- 진짜 FalkorDB는 이 환경의 테스트에 없다. 안내서에 진짜 서버로 확인하는 절차를 적었다.
