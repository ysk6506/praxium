---
title: ADR-0080 저장과 질의를 PostgreSQL 하나 위에서 다시 설계한다 — 타입마다 테이블, 질의 스키마, 질의 실행기, 저장한 질의
kind: decision
status: active
enforced_by:
  - none
no_enforcement_reason: 예정인 설계의 결정이다. 구현은 단계마다 자기 결정 기록을 가진 변경이 하고, 그때 요구사항(REQ-551, REQ-552, REQ-560부터 REQ-601까지, REQ-618, REQ-619, REQ-622부터 REQ-627까지, REQ-630부터 REQ-632까지)마다 테스트와 강제 장치를 붙인다. 지금은 이 결정이 가리키는 문서의 연결(DOC 검사)과 예정 요구사항의 형식(TRACE 검사)만 기계가 본다.
touches_protected:
  - docs/design-docs/adr/0006-go-backend-clean-architecture-backend-first.md
  - docs/design-docs/adr/0009-kg-storage-and-versions.md
  - docs/design-docs/adr/0010-kg-queries-and-impact.md
  - docs/design-docs/adr/0012-access-control.md
  - docs/design-docs/adr/0025-kg-stands-on-a-sequence-of-changes-storage-port-and-reference-implementation.md
  - docs/design-docs/adr/0026-closed-queries-first-three-stand-as-the-reference.md
  - docs/design-docs/adr/0027-reading-the-kg-through-the-api-and-the-command-line.md
  - docs/design-docs/adr/0032-postgresql-adapter-closes-the-storage-port-and-td-0011.md
  - docs/design-docs/adr/0034-built-in-file-store-for-the-first-run.md
  - docs/design-docs/adr/0044-built-in-authentication-with-access-tokens.md
  - docs/design-docs/adr/0041-cli-usability-local-mode-and-keeping-ingestion-results.md
  - docs/design-docs/adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md
  - docs/design-docs/adr/0062-kg-read-only-mcp-surface.md
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-gateway.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-ingestion-usability.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-web-cli-release.md
updates_docs:
  - ARCHITECTURE.md
  - docs/design-docs/storage-shape.md
  - docs/design-docs/query-schema.md
  - docs/design-docs/query-execution.md
  - docs/design-docs/saved-queries.md
  - docs/design-docs/kg-model.md
  - docs/design-docs/kg-storage.md
  - docs/design-docs/kg-storage-apply.md
  - docs/design-docs/kg-queries.md
  - docs/design-docs/query-engine-shape.md
  - docs/design-docs/kg-mcp.md
  - docs/design-docs/rest-api.md
  - docs/design-docs/access-control.md
  - docs/design-docs/definitions.md
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/agent-integration.md
  - docs/design-docs/temporary-console.md
  - docs/design-docs/postgres-operations.md
  - docs/design-docs/defaults.md
  - docs/design-docs/product-design.md
  - docs/design-docs/glossary.md
  - docs/design-docs/glossary-general.md
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-ingestion-usability.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-web-cli-release.md
amends:
  - adr: "0006"
    what: 결정 2의 "질의 엔진도 Go로 직접 구현한다"와 결정 6의 역할 목록에 있는 질의 엔진(질의는 PostgreSQL의 질의 스키마와 질의 실행기가 맡는다)
  - adr: "0009"
    what: 결정 3의 큰 적용의 읽기 방식(읽기 워터마크 조건의 뷰 두 벌, 전체 다시 만들기는 그림자 스키마)과 결정 4의 짧은 트랜잭션 규칙(작은 적용은 한 트랜잭션, 큰 적용은 청크)과 결정 7의 "변동 속성은 보조 인덱스가 없다"와 "타입마다 테이블을 만들지 않는다"와 결정 8의 `kg_id`가 앞서는 키(타입마다 테이블, 진실은 속성 번호가 키인 `doc jsonb`, 변동 속성은 별도 테이블, 키는 정수)
  - adr: "0010"
    what: 결정 1의 고정 질의 목록과 결정 2의 응답 엔벨로프와 `serving_pin`과 엔진의 버전 적재와 결정 7의 "저장소가 멈춰도 질의가 답한다"는 약속(질의 스키마, 그래프 함수, 질의 실행기, 내장 읽기가 대신한다. 새 약속은 HA 구성에서 주 서버가 죽어도 읽기가 복제본에서 산다는 것이고 PostgreSQL 전체가 죽으면 읽기도 멈춘다)
  - adr: "0012"
    what: 결정 5의 프로젝션 걸러내기(등급 걸러내기는 질의 스키마의 (KG, 등급) 역할과 뷰의 집합이 대신한다)와 결정 11의 클로즈드 베타에서 구현한다던 객체 조건의 판단(행 단위의 범위 제한은 클로즈드 베타에 없고 방법은 정하지 않았다)
  - adr: "0025"
    what: 결정 10의 포트의 읽기 쪽 `Reader`와 그 `Snapshot`(저장 포트의 쓰기 쪽 계약과 적용이 쓰는 읽기는 남고, `Reader`는 2단계에서도 남으며 질의 엔진이 쓰던 스냅샷 훑기와 함께 5단계에서 걷어내고 질의 스키마가 대신한다)과 결정 11의 메모리 어댑터가 기준이라는 것(PostgreSQL이 기준이 된다). 포기는 롤백(결정 5)과 읽기 워터마크, 행 번호와 해시 id의 분리(결정 3)는 남는다
  - adr: "0026"
    what: 2부 질의 단위 전체(스냅샷을 훑는 `find`, `get`, `neighbors`, 응답의 숨김 건수, 스냅샷에 고정된 커서)를 내장 읽기가 대신한다. 전체를 뒤집는 것이므로 구현하는 변경이 이 결정 기록을 superseded로 바꾼다
  - adr: "0027"
    what: 결정 6의 메모리 저장소 위의 개발 모드(PostgreSQL이 대신한다)와 결정 3의 질의용 POST 경로가 부르는 사전 정의 질의(경로는 남고 내부를 내장 읽기가 대신한다. 저장한 질의와 임의 질의는 새 경로다)
  - adr: "0032"
    what: 결정 8의 저장하는 모양(행의 속성과 출처를 JSONB 하나로 두는 것과 `text COLLATE "C"`인 ID. 타입마다 테이블과 정수 키로 바뀐다)과 결정 4의 "한 파일은 한 트랜잭션"(인덱스는 트랜잭션 밖의 온라인 단계가 더해진다)과 결정 5의 `*_live` 테이블 이름과 결정 6의 라우팅 계층이 가리키는 저장 모양과 결정 9의 `-store memory` 기본값(저장 종류는 PostgreSQL뿐이다)
  - adr: "0034"
    what: 내장 파일 스토어 전체(PostgreSQL 없이 KG를 저장하는 것)를 걷어낸다. 전체를 뒤집는 것이므로 구현하는 변경이 이 결정 기록을 superseded로 바꾼다
  - adr: "0041"
    what: 결정 3의 수집 결과와 수집 상태를 데이터 폴더의 파일에 남기는 것(수집 상태는 PostgreSQL의 테이블에 둔다)과 결정 6의 로컬 모드가 폴더의 KG를 내장 파일 스토어로 여는 것
  - adr: "0044"
    what: 결정 6의 메모리와 파일 구현과 결정 7의 시작 조건(`-store memory`가 기본이고 `-store file` 또는 `postgres`를 고른다. 저장 종류는 PostgreSQL만 남는다)
  - adr: "0058"
    what: 결정 1의 수집 상태 파일 버전 2와 결정 5의 "예정 상태" 규칙과 파일 저장소로 뜬 서버에서만 적용한다는 것과 실행 기록의 파일 보관(수집 상태는 PostgreSQL의 테이블이 된다. 새 수집 경로는 1단계부터 PostgreSQL만 쓰고 파일 경로는 5단계까지 새 기능 없이 그대로 돈다. 상태를 적용과 같은 트랜잭션에 쓰는 방법은 구현할 때 정한다)
  - adr: "0062"
    what: 결정 2의 툴 목록(`kg_catalog`가 `kg_schema`로 바뀌고, `kg_reachable`이 더해지며, 저장한 질의마다 툴이 하나 더해진다)과 결정 2의 "설명문은 영어의 고정된 글"(내장 읽기 툴의 설명문만 그대로이고 저장한 질의의 툴 설명문은 사용자가 쓴 글 그대로다)과 결정 12의 툴 정의 계약 파일이 저장한 질의의 툴을 담는 방식
amends_tests: []
decision_hash: b28e6fc467b8467f
amended_by:
  - adr: "0085"
    what: 결정 2의 저장 모양에 더해지는 컬럼(링크의 discriminator와 source_refs, 변동 값의 prov, 행 합, 등록부의 first_key)과 결정 3의 스키마 관리기(계획은 순수한 유닛, 실행은 pgstore. 매니페스트와 상태)와 결정 7의 한 트랜잭션 한도(옵션 둘, 0은 끔)
  - adr: "0086"
    what: 결정 2의 KG 저장 스키마에 두는 테이블(수집 상태 가운데 행 수에 비례하는 원본 레코드, 사라짐의 기다림, 레코드 참조, 레코드의 문제가 더해진다)과 결정 7의 큰 적용의 준비 데이터를 적용이 끝나면 지운다는 것(수신용은 소스마다의 파티션, 계산용은 KG마다 한 벌이고 변동 값과 정리가 끝난 뒤에 비운다)과 결과의 "지금 코드의 메모리와 파일 저장소와 스냅샷 엔진은 걷어내는 단계까지 남는다" 가운데 파일 상태 저장소 위의 수집 코드(`ingest run -data-dir`, `local`의 수집, 메모리에서의 계산)와 그 테스트(5단계까지 남지 않고 새 흐름이 같은 일을 하게 되는 변경에서 함께 지운다)와 결정 8의 걷어내는 대상 가운데 그 수집 코드
  - adr: "0089"
    what: 결정 2의 저장 모양에서 머리, 임대, 세대 사건, 확정 버전과 부분합이 공용이 아니라 KG의 스키마에 있다는 것
  - adr: "0204"
    what: 미정이던 행 단위 읽기 범위의 방법을 정한다
  - adr: "0202"
    what: 화면의 내장 읽기(REQ-591)와 질의 화면(REQ-601)을 요구사항에서 뺀다
---
# ADR-0080 저장과 질의를 PostgreSQL 하나 위에서 다시 설계한다

## 맥락

제품 책임자가 정했다. 제품은 영향 범위나 이중화 같은 도메인의 뜻을 계산하지 않고 사용자가 질의를 써서 직접 한다(ADR-0077, ADR-0078). 질의는 쉬워야 한다. 사람들이 질의로 자기 조직에 맞는 MCP 툴을 만든다. 여러 단계를 따라가는 질의와 폭발적으로 느는 범위를 감당해야 한다. 규모의 목표는 낮추지 않는다. 한 KG에 객체와 링크 수천만, 설계 여유 수억이고 합성 3천만 객체로 측정해 확인한다(REQ-134). 데모 모드와 영향 범위 계산은 없앤다. 에이전트용 임의 SQL은 필요 없다. 민감 등급은 값만 가린다. 로컬에서도 DB 하나를 함께 띄워도 된다. 외부 그래프 DB 연동은 오픈 베타 이후다.

지금 저장은 속성을 JSONB 하나에 둔 행과 스냅샷을 훑는 질의 엔진이고, 질의는 고정된 사전 정의 질의 목록이다. 이 구조는 위 요구와 맞지 않는다. 사용자가 쓰는 SQL이 읽을 모양(타입 이름의 뷰)이 없고, 큰 단계 수의 질의를 받쳐 줄 함수가 없다. 그래서 원형을 만들어 같은 데이터로 측정해서 정했다.

측정의 조건(설정 비교와 그래프 함수의 숫자. AGE와 일반 뷰의 숫자는 아래에 따로 적는다): PostgreSQL 19.0, CPU 2개, 메모리 8GB, `shared_buffers` 1GB, `work_mem` 4MB, JIT 끔, `fsync`와 `synchronous_commit`과 `full_page_writes` 끔, `wal_level=minimal`. 합성 세계(`worldgen -seed 7 -scale 3300000`)의 객체 1,166,114개와 링크 2,080,287개이고 가장 큰 타입(VM)은 127,514행이다. 가장 큰 규모는 객체 약 195만(구성 A만)이다. **3천만 객체는 측정이 아니라 추정이고 한 자릿수의 오차를 각오해야 한다.** AGE의 측정은 `shared_buffers` 512MB, `work_mem` 64MB, `fsync` 켬, 적재 1~7, 태그 `v1.8.0-rc0`이고 객체 71,475개와 353,143개에서 했다("20만, 100만"은 생성기의 규모 인자이고 객체 수가 아니다). 일반 뷰의 숫자(308ms 대 1.4ms, 2.9초 대 86ms)는 객체 71,475개에서 쟀다. PostgreSQL 18, 실제 복제본, 캐시가 빈 상태, `fsync`를 켠 쓰기는 테스트하지 않았다.

## 결정

1. **저장소는 PostgreSQL 하나다.** 기준 버전은 18이고 19에만 있는 기능에 기대지 않는다. 메모리 저장소와 파일 저장소를 걷어낸다. 정의, 수집 상태, 동기화 실행 기록, 식별 기록도 PostgreSQL에 둔다. Apache AGE는 기본이 아니다. AGE와 외부 그래프 DB는 뒤의 선택 사항이고, 저장한 질의의 `engine` 칸이 그 자리를 남긴다.
2. **저장 모양은 타입마다 테이블이다.** 진실은 속성 번호가 키인 `doc jsonb`이고(값, 근거 등급, 근거 종류, 관측 시각, 출처), 링크는 테이블 하나(`type_no smallint`, 진짜 컬럼 `grade`와 `basis`)이며 키는 정수다. 타입 있는 컬럼은 뷰가 `doc`에서 꺼낸다. 통계는 표준 속성 전부에 걸고, 인덱스는 "검색에 쓴다"로 표시한 속성과 `oper_state`, `lifecycle_state`에만 둔다. 변동 속성이 있는 타입(지금 35개)은 별도 테이블을 두고, 값이 같은 갱신은 쓰지 않는다. 객체 번호(`obj_no`)는 DB 전체에서 이어지고 다시 쓰지 않으며 내용 해시에 들어가지 않는다. 저장 스키마의 번호 `kg_no`도 시퀀스에서 받아 다시 쓰지 않는다. 시각은 UTC에 끝이 `Z`인 한 형식이다. 행 수에 비례해 자라는 테이블(변경 배치와 항목, 가벼운 변경, 식별자, 식별 이벤트, 수집의 순서 사건)은 공용 스키마가 아니라 KG의 저장 스키마에 두고 객체를 `obj_no`로 가리킨다. 공용 스키마에는 KG마다 몇 줄인 것만 남는다. 이유는 KG를 지우는 일이 스키마를 지우는 일이 되고, 한 KG의 청소가 다른 KG와 같은 테이블에 있지 않고, 키가 작아지기 때문이다. 이 테이블들을 넣은 크기와 쓰기의 값은 2단계의 관문에서 잰다. 등록부의 행은 KG를 지울 때 말고는 지우지 않는다. 상세는 [새 저장의 모양](../storage-shape.md)이다.
3. **KG마다 저장 스키마 `s_<kg_no>`가 따로 있고, 사용자가 보는 것은 질의 스키마다.** 질의 스키마는 KG와 민감 등급마다 `q_<kg_no>_<grade>`로 있고, 타입 이름의 뷰, 링크 뷰, `object`와 `object_detail`과 `attribute` 뷰, 타입마다 `_at(시점)` 함수, 모델 설명(`COMMENT`와 `model_*` 뷰)으로 이뤄진다. 저장 스키마마다 적용한 모델의 해시를 적고, 서버의 모델의 해시와 다르면 그 KG의 적용과 질의를 모두 "스키마 어긋남"으로 거절한다. 높은 등급의 스키마에는 낮은 등급과 다른 뷰만 두고 `search_path`로 겹친다. 가리는 것은 값뿐이고 이름은 카탈로그로 보일 수 있다. 스키마 관리기가 모델에서 DDL(테이블, 뷰, 주석, 인덱스)을 만든다. 상세는 [질의 스키마](../query-schema.md)다.
4. **그래프 함수는 `reachable`과 `shortest_path` 둘이다.** 간선은 링크 타입 이름의 목록이나 간선 정의의 뷰 이름으로 주고 질의 글을 받지 않는다. 방문 수가 예산(기본 깊이 12, 방문 20만, 넘을 수 없는 한도 100만)을 넘으면 오류다. 쓰기, 임시 테이블, 시퀀스를 쓰지 않고 호출자의 권한으로 돌며 복제본에서 돈다.
5. **모든 사용자 질의는 질의 실행기를 지난다.** 조회문으로 감싸기, (KG, 등급)마다의 역할, 읽기 전용 트랜잭션, 위험한 함수의 권한 회수, 시한과 임시 파일 한도, 풀의 나눔(쓰기 풀 8, 읽기 풀 8은 내장 읽기와 저장한 질의, 임의 질의 풀 4는 사람의 임의 질의), 결과 상한(MCP 200행, REST 1만 행), 감사, 끄기다. 방어마다 적대적 테스트가 있다. 상세는 [질의 실행기와 읽기의 세 경로](../query-execution.md)다.
6. **읽기 경로는 셋이다.** 내장 읽기(찾기, 객체 읽기, 이웃, 도달 집합, 스키마 설명. 서버 코드가 SQL을 만든다), 저장한 질의(파라미터 SQL이 REST와 MCP 툴이 된다), 사람의 임의 질의(질의를 만들고 테스트하는 경로. 사람 주체이면서 그 능력이 있는 역할만. 서비스 계정은 거절된다)다. 에이전트(MCP)에는 임의 SQL이 없다. 저장한 질의와 간선 정의는 정의의 종류이고 같은 id 문법과 변경 절차를 따른다. 상세는 [저장한 질의와 간선 정의](../saved-queries.md)다. 이로써 REQ-250~256의 약속 가운데 응답마다의 "가려진 것의 수"와 "스냅샷에 고정된 커서"는 주지 않는다. 내장 읽기는 근거 등급과 출처를 행에서 그대로 준다.
7. **적용은 세 경로다.** 바뀌는 행이 20만 이하면 한 트랜잭션, 넘으면 2천에서 1만 행의 청크다. 큰 적용 중에도 읽기는 읽기 워터마크까지의 모습을 본다. 질의 스키마를 두 벌 두고 실행기가 KG의 머리 행을 보고 고른다. 전체 다시 만들기(모델의 큰 변경)는 그림자 저장 스키마에 만들고 한 트랜잭션에 바꿔 단다. 포기와 KG의 복원은 그림자 스키마를 쓰지 않고, 변경 번호 하나씩 거꾸로 번호마다 트랜잭션 하나로 제자리에서 되돌린다(머리 행의 진행 표시로 어느 서버든 이어서 끝내고, 복원하는 동안 그 KG의 읽기와 쓰기는 "복원하는 중"으로 거절한다). 적용 트랜잭션(작은 적용과 큰 적용의 조각)의 시한은 60초이고 유휴 트랜잭션 시한을 모든 역할에 건다. 온라인 인덱스 만들기, 대량 적재, 그림자 스키마 채우기는 자기 역할의 한도를 가진다. 큰 적용의 계획과 준비 데이터는 KG마다 그 저장 스키마 안의 로그 있는 테이블에 두고 적용이 끝나면 지운다.
8. **걷어낸다.** 메모리와 파일 저장소, 스냅샷을 훑는 질의 엔진, 사전 정의 질의 13개의 설계, 모델의 "계산을 위한 뜻"(전파, 채널, 인자), 데모 모드(ADR-0079가 이미 삭제했다)다. 순서는 아래 결과에 있다.

HA와 연결은 [ADR-0081](0081-postgresql-ha-tools-failover-product-rules-and-easy-setup.md)이 정한다.

## 이유

- **구성 C(문서가 진실 + 뷰의 식 + 식 인덱스와 통계)를 고른 이유**(117만 객체, 한 타입 12.7만 행): 인덱스 있는 검색이 0.1~0.3ms, 7단계 패턴이 0.5~0.7초다. 뷰와 테이블 직접은 큰 질의에서 같고(7단계 패턴 620 대 634ms) 작은 질의에서 0.2~1.2ms 차이다(이름 검색 0.3 대 0.1ms, 4단계 3.3 대 2.1ms). 모델이 바뀌면 뷰를 다시 만들고(49ms) 인덱스는 온라인으로 만든다. 지금의 적용, 해시, 확정, 복원, 미리 보기의 코드를 그대로 쓴다.
- 질의 스키마를 타입 이름의 뷰로 하면 사용자가 `SELECT name FROM physical_server WHERE …`처럼 쓰고 LLM도 쉽게 쓴다. 테이블 이름은 변하지 않는 번호로 짓고 이름은 뷰에만 써서 타입과 속성의 이름을 바꿔도 행은 그대로다.
- 그래프 함수의 구현 조건은 원형에서 나왔다. 원형의 함수(배열로 하는 너비 우선 탐색)는 작은 도달이 1.4ms이고 사이트 아래 전체가 1.3초이며 예산 오류가 0.44~5초에 끝났지만, 예산이 메모리를 막지 못했다(예산 1만에도 255MB. 한 단계의 후보를 다 만든 뒤에 잘랐다). 그래서 구현은 단계 안에서 먼저 자르고 링크의 인덱스로 넓힌다. 최단 경로를 한쪽에서만 넓히면 3.8~6.6초였다(양쪽에서 넓히는 효과는 추측이다).
- 질의 실행기의 방어는 원형의 적대적 테스트 74건에서 데이터 접근과 설정 변경의 시도가 모두 막혔다. 터지는 재귀 SQL 8개를 30초 동안 함께 돌렸을 때 메모리 1.86GB로 서버가 살아 있었다.
- 사람이 쓰는 SQL을 같은 DB에서 돌리므로 쓰기가 필요한 일(수집, 적용)과 읽기가 같은 DB를 쓰고, 정의와 수집 상태가 같은 DB에 있으면 적용과 상태를 한 트랜잭션에 쓸 수 있다.

## 대안과 기각 사유

- **Apache AGE를 기본으로.** 같은 PostgreSQL 19.0에서 AGE 1.8.0으로 쟀다(객체 71,475개와 353,143개). 방향 있는 한 홉 이웃이 SQL 0.2ms에 AGE 3~11ms이고, 방향 없는 한 홉은 규모 20만(객체 71,475개)에서 60초 시한을 넘었으며, 링크 타입 없는 도달은 30~50배, 경로 나열은 15~25배 느렸다. 집계와 조인은 같거나 빨랐고, 방향 없는 최단 경로(AGE 1.8.0의 `age_shortest_path`)는 규모 100만(객체 353,143개)에서 0.4초 대 SQL 2.1~31초로 AGE가 빨랐다. 프로젝트의 상태는 "낮은 활동"이고 열린 오래된 버그가 있다고 추정하며(지금 열려 있는지는 확인하지 못했다) 실측에서 필요한 구간이 모자랐으므로 기본이 아니다.
- **외부 그래프 DB(FalkorDB, Memgraph, Neo4j)를 주된 길로.** 정본이 둘이 되어 같은 사실이 두 곳에서 따로 바뀐다. 권한, 등급, 이력, 확정이 모두 두 번 필요하다. 오픈 베타 이후의 선택 사항으로 둔다.
- **자체 엔진을 계속.** 메모리에 올린 스냅샷 위의 엔진은 규모(수천만)와 사용자가 쓰는 임의의 조인을 감당하지 못한다. 질의 언어를 새로 만들어 가르쳐야 한다.
- **저장 구성 A(값을 진짜 컬럼에, 출처는 따로).** 가장 작고 빠르다(크기 −4~11%, 적재 +17~27%). 그러나 적용, 해시, 확정, 복원, 미리 보기의 코드를 새로 써야 하고, 이름 변경에 이력이 깨지며, "모른다"와 "값 없음"의 구분을 따로 증명해야 한다.
- **저장 구성 B(문서 + 저장 생성 컬럼).** 읽기는 A와 같다. 컬럼을 더하는 모델 변경이 테이블을 잠그고 다시 쓴다(12.7만 행에 1초, 읽기가 최대 0.9초 막혔다. 3천만 객체의 큰 타입은 약 26초로 추정). "테이블을 다시 쓰는 스키마 변경 금지"에 걸린다.
- **범용 뷰**(속성을 이름 키 jsonb로). 속성 검색이 308ms(단순 테이블 1.4ms)이고 7단계 패턴이 2.9초(86ms)이며 크기가 2.5배다. 속성 인덱스를 못 탄다.
- **속성 원장(EAV).** 이력과 출처에는 자연스럽지만 읽기가 피벗이고 100만 객체에 수천만 행이 될 것으로 추측한다.
- **한 번의 긴 트랜잭션으로 모든 적용.** 청소를 막아 상태 테이블이 부풀고(25초 열린 읽기에 +60MB) WAL이 한 번에 쏟아진다.
- **큰 적용 중에는 읽기를 막기.** 에이전트가 길게 멈춘다. 읽기 워터마크 뷰로 막지 않는다.
- **에이전트에게 임의 SQL 툴.** 필요 없다고 제품 책임자가 정했고, 주입과 폭주의 길이다. 저장한 질의가 대신한다.
- **행 단위 제한을 장벽 뷰(`security_barrier`, 누출을 막는 표시를 단 뷰)로.** 7단계 패턴이 0.54초(기본 조인 한도)에서 53초(조인 순서 한도를 24로 올린 조건)가 됐고, 같은 한도의 보통 뷰는 0.82초라 약 65배(수십 배에서 100배) 느려졌다. 방법은 미결이다.
- **내장 PostgreSQL을 제품에 묶기.** 새 의존이 필요하다. 제품과 PostgreSQL을 함께 띄우는 구성 파일(컴포즈)과 진단 명령으로 로컬의 첫 경험을 줄인다.
- **데모의 샘플 데이터를 저장에 맞춰 유지.** 데모 모드는 ADR-0079가 삭제했다.

## 결과

- **한도와 미결.** 3천만의 실제 측정(더 큰 기계가 필요하다), PostgreSQL 18에서의 확인, `fsync`를 켠 쓰기, 실제 복제본, 읽기 워터마크 뷰 두 벌의 이력 인덱스 비용, 시각 식 인덱스로 하는 범위 검색(글자 그대로 두면 26~500배 느렸다), 행 단위의 범위 제한, 버전을 올리는 동안 옛 서버가 읽기를 계속 받게 하는 길(더하기만 한 변경에서 직전 모델을 함께 받아들이기), 테스트 기반의 교체와 잠긴 테스트의 크기, 드라이버의 장애 조치 동작, 커스텀 속성의 이름 규칙, `object` 뷰의 타입 이름 붙이기의 비용, `object_detail`의 함수 권한을 아직 정하지 않았다. 로컬의 첫 경험은 PostgreSQL을 함께 띄우므로 무거워진다.
- **뒤집는 것**: ADR-0010(사전 정의 질의 13개, 프로젝션과 메모리 엔진), 스냅샷을 훑는 질의 엔진, ADR-0032의 저장 모양, ADR-0034와 메모리 저장소, ADR-0041의 데이터 폴더로 KG를 내주는 부분, ADR-0062의 툴 목록, REQ-250~256의 일부 약속, 문서의 "파티션 + UNLOGGED" 준비 테이블 행, CI의 PostgreSQL 16(18로).
- **철회하는 약속**: REQ-145와 ADR-0010 결정 7의 "저장소가 멈춰도 질의가 답한다"를 철회한다. 새 약속은 HA 구성에서 주 서버가 죽어도 읽기가 복제본에서 산다는 것이다. PostgreSQL 전체가 죽으면 읽기도 멈춘다. 제품 책임자에게 알린다.
- **걷어내는 변경이 고칠 요구**: REQ-273, 274, 366, 367, 369, 373, 476, 223, 200, 187은 5단계의 변경이 고친다.
- **뒤의 결정 기록이 amends할 것**: 5단계의 결정 기록이 ADR-0007, ADR-0059, ADR-0066을 amends한다. 1단계의 결정 기록이 ADR-0049, ADR-0053, ADR-0071, ADR-0076(시크릿 암호문과 정의를 테이블에 두는 방법, 키 파일의 기본 위치, 정의의 파일 어댑터)을 정한다.
- **옛 테이블과 알파 사용자**: 지금의 PostgreSQL 저장의 테이블(알파 릴리스에 들어 있다)의 데이터는 새 저장으로 옮기지 않는다. 새 저장으로 바꾸는 변경이 옛 테이블과 그 KG들의 공용 행을 지운다(인증 기록은 남는다). 알파에서 PostgreSQL에 둔 KG는 다시 수집한다(릴리스 노트에 안내한다). 이것은 "좁히는 단계는 한 판 뒤"라는 마이그레이션 규칙의 한 번뿐인 예외이고, 구현 단계의 결정 기록이 적는다.
- **1단계의 변경이 고칠 곳**: `README.md`와 `harness-guide.md`의 "PostgreSQL 16".
- **2단계의 변경이 고칠 지금 코드의 결함**: 수집의 적용이 기밀 값의 해시 키를 테스트용 제공자(`NewTestKeyProvider`)로 만든다. 키 제공자를 시크릿 저장소의 것으로 바꾼다. 이 설계와 따로인 결함이라 여기 적어 둔다.
- **고치는 것**: REQ-132와 REQ-249(큰 적용의 청크는 남고 읽기 방식이 뷰 두 벌로), ADR-0025의 해당 부분, 수집 설계의 "예정 상태"와 상태 파일(테이블로).
- **남는 것**: 표준 모델의 소유와 구조, 조직 속성, 변경 번호와 확정과 해시와 세대, 식별과 병합, 수집의 설계(ADR-0058), 정의의 오류와 id 문법, 시크릿 저장소의 코어, MCP 전송, 화면의 쓰기 기반, 변경 미리 보기, 상시 가동 에이전트(ADR-0074), 접근 토큰과 역할, REQ-134.
- **구현 순서**: 1단계 운영 데이터의 PostgreSQL 저장과 연결 규칙(CI를 18로)과 로컬 한 대의 구성 파일(제품과 PostgreSQL을 한 번에 띄운다) / 2단계 스키마 관리기와 새 KG 저장과 적합성 테스트 / 3단계 질의 실행기, 질의 스키마, 그래프 함수, 내장 읽기, 적대적 테스트 / 4단계 저장한 질의, 간선 정의, MCP 툴, 질의 화면 / 5단계 메모리와 파일 저장소, 스냅샷 엔진, 모델의 계산용 뜻을 걷어내기 / 6단계 HA 본보기와 점검 명령, 규모 검증 도구, 복제본으로 읽기 보내기.
- **규모 검증 도구**를 저장소에 넣어 합성 세계의 생성, 적재, 관문 질의, 보고서를 한 도구로 한다. 3천만의 수치는 이 도구가 재기 전까지 추정이다.
- 이 결정은 설계의 결정이고 코드와 하네스 설정은 바꾸지 않는다. 지금 코드의 메모리와 파일 저장소와 스냅샷 엔진은 걷어내는 단계까지 남는다. 요구사항 REQ-551, REQ-552, REQ-560~601, REQ-618, REQ-619, REQ-622~627, REQ-630~632는 예정이다.
