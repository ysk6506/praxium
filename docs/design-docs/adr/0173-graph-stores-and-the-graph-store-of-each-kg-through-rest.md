---
title: ADR-0173 그래프 저장소와 KG마다의 적재 대상을 REST로 고른다 — 비밀번호는 시크릿 저장소의 비밀을 가리킨다
kind: decision
status: active
enforced_by:
  - backend/internal/pgingest/graphstore_test.go
  - backend/internal/httpapi/graphstore_test.go
  - backend/cmd/praxium/graphdesk_test.go
touches_protected:
  - harness/config/test-lock.json
  - harness/config/api-contract.yaml
  - docs/product-specs/requirements-operations.md
updates_docs:
  - ARCHITECTURE.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-operations.md
amends_tests:
  - go:backend/internal/httpapi::TestEveryAnswerFitsTheContract
  - go:backend/internal/httpapi::TestEveryOperationAsksForTheRoleItDeclares
  - go:backend/internal/httpapi::TestProblemsKeepTheirShapeAndCatalogue
  - go:backend/internal/httpapi::TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer
test_change_reason: 계약에 경로 여덟 개가 더해져 경로마다 쓰는 표본 표(`pathSamples`, `requestSamples`)에 새 경로의 값을 더해야 했다. 표에 값을 더했을 뿐 어느 단언도 약해지지 않았고, 새 경로의 답과 역할은 같은 테스트들이 그대로 확인한다. 성공 응답은 새 테스트 `graphstore_test.go`가 서비스와 함께 확인한다.
decision_hash: 31bf48056f5cbfd4
amended_by:
  - adr: "0207"
    what: 그래프 저장소가 `max_sensitivity`(기본 `open`)를 가진다. 연결을 만들거나 고칠 때 주고, 바꾸면 `PATCH`의 응답이 `reload_required`를 준다. 테이블 `graph_store`에 열이 하나 더해진다(마이그레이션)
---
# ADR-0173 그래프 저장소와 KG마다의 적재 대상을 REST로 고른다 — 비밀번호는 시크릿 저장소의 비밀을 가리킨다

## 맥락

ADR-0172는 KG를 FalkorDB 그래프로 복사하게 했지만 어디로 복사할지를 서버를 띄울 때의 플래그(`-falkordb-*`)로만 정했다. 웹 화면에서 FalkorDB 연결을 등록하고 KG마다 적재 대상을 고르려면 REST가 필요하다. 이 결정은 그 REST와 저장 위치를 정한다. 화면은 이 결정에 들어 있지 않다.

## 결정

1. **그래프 저장소는 서버에 등록하는 자원이다.** `POST/GET /v1/graph-stores`, `GET/PATCH/DELETE /v1/graph-stores/{store_id}`, 연결 시험 `POST /v1/graph-stores/{store_id}:test`. 주소(`host:port`), 사용자, TLS, 인증 기관 PEM을 가진다. 새 표 `graph_store`와 `kg_graph_store`(마이그레이션 0017)에 PostgreSQL이 쥔다. 역할은 `admin` 또는 `operator`다. 만들기와 시험은 `Idempotency-Key`가 필요하다. 어떤 KG가 쓰는 저장소는 지울 수 없다(`conflict.state_not_allowed`). 저장소가 PostgreSQL이 아닌 서버(메모리, 파일)는 이 길이 `conflict.state_not_allowed`로 답한다(KG 정의 되돌리기 ADR-0164와 같다).
2. **비밀번호는 요청 본문으로 받지 않는다.** 비밀번호는 기존 시크릿 저장소(ADR-0076)의 `password` 종류 비밀 하나를 `password_secret`으로 가리킨다. 비밀의 범위(`-scope`)에 저장소 id를, 허용 주소(`-host`)에 저장소의 주소를 넣는다. 서버는 소스의 실행이 비밀을 여는 것과 같은 길(`secretServe`, 마스터 키 필요, 범위와 주소 검사)로 연결 하나를 위해 그때만 연다. 여는 코드는 소스를 읽는 코드와 같은 파일(`sourcerun.go`)에 둔다. 비밀의 복호화에 닿는 곳을 그 파일 하나로 제한한 테스트(REQ-710)를 그대로 지키기 위해서다. 서버는 시크릿 저장소를 쓰는 길(잠금과 키 생성)이 없고 쓰지 않는다: 비밀번호를 웹 요청으로 받으면 비밀번호가 요청 본문, 멱등 키의 응답 보관, 접근 기록 어디에도 남지 않게 막는 일이 따로 필요하고, 서버가 도는 동안 `praxium secret`이 쓰는 잠금과 어긋나기 때문이다. 응답에는 비밀의 이름(`password_secret`)과 `has_password`만 나오고, 로그와 오류와 응답 어디에도 비밀번호가 없다. 사용자가 저장소에 없으면 비밀의 `username`을 쓴다.
3. **KG마다 대상을 고른다.** `PATCH /v1/kgs/{kg}`의 `graph_store: {id, graph}`는 KG를 그 저장소의 그 그래프에 묶고(`graph`가 비면 `praxium_{kg}`, 이름의 `{kg}`는 KG 이름, `{kg}`가 없는 이름은 고정 이름이라 저장소 안에서 KG 하나만 쓴다), `null`은 묶음을 푼다. 없는 KG는 `main`에 한해 만든다(수집 실행이 만드는 것과 같은 정의 묶음으로). 서버의 수집 실행은 끝날 때마다 KG의 묶음을 읽어 그 대상으로 적재한다. 묶음이 없으면 서버의 `-falkordb-*` 플래그(기본값)를 따르고, 둘 다 없으면 적재하지 않는다. 명령줄 `ingest run`과 `kg export falkordb`는 플래그만 쓴다.
4. **다시 적재는 비동기다.** `POST /v1/kgs/{kg}/graph-store:rebuild`는 `202`로 답하고 서버가 그래프를 지우고 전부 다시 넣는다. 한 KG의 적재는 한 번에 하나라서(실행 뒤 적재와 번갈아 한다) 이미 도는 중이면 새로 시작하지 않고 같은 답을 한다. 적재 대상이 없는 KG는 `conflict.state_not_allowed`다.
5. **상태는 KG에 붙는다.** `GET /v1/kgs/{kg}`(과 `PATCH`, `rebuild`의 응답)에 `graph_store`(묶음, 없으면 `null`)와 `graph_export`(`via`, 그래프 이름, 적재됨, 마지막 시도의 성공 여부와 이유 코드, 전부/변경, 노드·관계·지운 수, 변경 번호와 세대, 시각, 이 서버에서 도는 중인지)를 더한다. 값은 ADR-0172의 `kg_export_cursor`에서 읽는다. 목록(`GET /v1/kgs`)에는 더하지 않는다.
6. **새 문제 코드는 없다.** 거절은 `invalid_input.field`, `conflict.state_not_allowed`, `not_found.resource`로 말한다. 연결이 안 되는 것은 호출의 실패가 아니라 시험의 결과다(`ok: false`와 `falkordb_*` 코드).

7. **고치고 지우는 길은 `If-Match`가 필요하다**(rest-api.md 3-6). `GET /v1/graph-stores/{store_id}`와 만들기·고치기의 응답은 `ETag`(저장소의 응답을 해시한 값)를 준다. `PATCH`와 `DELETE`가 `If-Match` 없이 오면 428(`invalid_input.precondition_required`), 지금 값과 다르면 412(`conflict.version_mismatch`, 지금의 `ETag`를 함께 준다)다. `PATCH /v1/kgs/{kg}`의 `If-Match`는 `GET /v1/kgs/{kg}`가 준 `ETag`와 견준다. 아직 만들어지지 않은 `main`은 견줄 값이 없어 `*`만 맞는다. 견주는 일과 바꾸는 일 사이는 한 트랜잭션이 아니다: 이 설정은 사람이 가끔 고치는 값이라 그 틈을 받아들인다.
8. **`graph-store`는 단수 경로 조각이다.** KG마다 그래프 저장소 묶음이 하나뿐이라 `/v1/kgs/{kg}/graph-store:rebuild`처럼 단수로 쓴다. 검사 설정 `harness/config/api-contract.yaml`의 `singular_segments`에 이 이름을 더한다(rest-api.md 3-1).

## 결과

- 웹 화면은 저장소를 등록하고 시험하고 KG에 묶고 다시 적재하는 일을 이 REST만으로 한다. 비밀은 운영자가 `praxium secret put`으로 미리 만든다.
- 비밀의 범위에 저장소 id가 들어가야 해서, 같은 비밀을 다른 저장소가 가져다 쓸 수 없다.
- 주소는 형식만 등록 때 검사하고, 링크 로컬·멀티캐스트·지정되지 않은 주소는 연결할 때 거절한다(ADR-0172).
