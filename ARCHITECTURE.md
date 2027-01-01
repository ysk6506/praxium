---
title: 아키텍처 — 단위와 의존 방향
kind: reference
status: active
covers:
  - harness/config/architecture.yaml
  - packages/core/src/kernel/index.ts
  - backend/go.mod
---
# 아키텍처

코드는 **단위**로 나뉜다. 단위는 폴더 하나이고, 무엇을 import해도 되는지는 `harness/config/architecture.yaml`이 정한다. 구조 검사가 이것을 강제한다(TypeScript는 `ARCH*`, Go는 `GOARCH*`, REQ-021, ADR-0019).

## 지금 있는 단위

| 단위 | 언어 | 경로 | 하는 일 | import해도 되는 것 |
|---|---|---|---|---|
| `core.kernel` | TypeScript | `packages/core/src/kernel` | ID, 오류, 시계·난수·ID 발급의 포트, 외부(벽시계, 난수)를 읽는 유일한 진입점, 프로세스 안의 씨앗용 해시, 정규 인코딩과 SHA-256(`contentHash`, 백엔드 커널과 같은 값을 낸다), 숫자 유틸리티(clamp, 반올림, approach) | 없음 |
| `harness` | TypeScript | `harness/src` | 구조 검사. Go 코드도 읽는다(ADR-0019) | 없음 |
| `core.kernel` | Go | `backend/internal/kernel` | 타입이 있는 ID, 안정된 코드를 가진 오류, 시계·난수(난수 바이트 포트 `ByteSource` 포함)·ID 발급의 포트와 구현, 정규 인코딩 기반 SHA-256. 시계와 난수를 읽는 곳은 `entropy.go` 한 파일뿐이다 | 없음 |
| `core.model` | Go | `backend/internal/model` | 타입 등록부(객체·링크·액션 타입, 속성, 특성, 값 타입)의 도메인 타입과 검증, 표준 모델의 JSON 데이터 파일(`go:embed`), 번호를 부여하고 내용 해시를 산출하는 불변 등록부. 오류 코드는 `model_`로 시작하는 자기 목록을 가진다 | `core.kernel` |
| `core.access` | Go | `backend/internal/access` | 역할, 능력(ability), 주체(`Subject`), 인증기(`Authenticator`)와 권한 판정기(`Authorizer`)의 포트, 역할 표. 역할별로 무엇을 할 수 있는지를 정의하는 단일 위치 | `core.kernel` |
| `core.graph` | Go | `backend/internal/graph` | KG의 중심. 객체와 링크의 행(번호로 참조하고 해시에는 영향을 주지 않는 ID), 변경 배치, 등록부 기준 검증, 변경 번호를 부여하며 청크로 나눠 적용하는 적용기, 증분 갱신하는 그래프 해시, 확정 버전, 식별 이력, 리스와 세대. 스토리지 포트(`Catalog`, `Writer`, `Reader`, `Feed`)와 합성 세계의 도구(`Fixture`), 최신 상태만 보유한 구현 `ScratchStore`(테스트 더블)를 함께 가진다. 차수(`1:1`, `N:1`)는 링크가 놓인 바인딩마다 계산한다(ADR-0027) | `core.kernel`, `core.model` |
| `core.query` | Go | `backend/internal/query` | 사전 정의 질의 3종(`find`, `get`, `neighbors`)의 기준 구현. 스토리지 포트의 스냅샷 하나를 읽어 모든 응답에 엔벨로프(`as_of`, `volatile_as_of`, 신선도, 근거, `result_complete`, `hidden`)를 붙이고, 읽기 권한 포트(`ReadFilter`)로 필터링한다. 어댑터를 import하지 않는다. 테스트는 `graph.ScratchStore`에 세계를 구축한다(ADR-0027) | `core.kernel`, `core.model`, `core.graph` |
| `core.duplicates` | Go | `backend/internal/duplicates` | 중복 관리(ADR-0242). 표준 모델의 같은 대상 표(`model.IdentityJudge`)로 두 객체가 같은 대상일 후보를 찾고(변경 번호를 따라 바뀐 객체만, 값을 찾는 색인 포트로 같은 값을 가진 객체만 읽는다), 후보와 사람의 결정을 자기 저장 포트에 둔다. 시험 실행이 만들 객체가 이미 있는 객체와 겹치는지도 같은 판정과 색인 포트로 본다(`Overlaps`, ADR-0242 결정 6). 두 객체의 레코드가 함께 주장하지만 아무도 갖지 않는 키 값(다툼 키, ADR-0266 결정 2-4)도 저장 포트 밖의 읽기 포트(`DisputeSource`)로 받아 후보로 낸다(`Disputed`). 후보는 추정이라 KG에 링크로 쓰지 않는다. 포트로만 KG를 읽고 어댑터를 import하지 않는다 | `core.kernel`, `core.model`, `core.graph`. 테스트 파일만 `adapter.memstore` (`test_may_import`) |
| `core.events` | Go | `backend/internal/events` | 서버의 이벤트(ADR-0184). 이벤트 종류의 닫힌 목록(종류마다 실을 수 있는 필드와 그 형식: 숫자, 사람이 정한 id, 코드, 정해진 값 목록, 타입별 건수), 이벤트를 커밋된 순서대로 보존 기한과 개수 상한까지 두는 로그, 로그 안의 위치를 뜻하는 불투명한 `event_id`(서버 키로 암호화한 번호라서 걸러 받는 계정이 숨겨진 이벤트의 수를 셀 수 없다). 목록에 없는 필드나 형식에 맞지 않는 값은 이벤트에 들어가지 못한다. 네트워크도 계정도 데이터베이스도 모른다 | `core.kernel` |
| `core.kgread` | Go | `backend/internal/kgread` | KG 읽기의 유스케이스(ADR-0062). 어댑터가 넘긴 자격 증명에서 주체를 구하고(`Gate`: 토큰 확인, 실패 제한, 감사 줄, 역할 판정), 읽기 필터를 만들고, 질의 오류를 오류 코드의 대응(`Problem`)으로 바꾸고, 질의 응답의 엔벨로프를 응답의 `meta` 모양으로 바꾸고, 질문의 원본 JSON(`find`, `get`, `neighbors`)을 해석해 질의를 부르고(`Service`), 모델 목록의 내용(타입 요약, 속성·링크 타입의 뷰)을 만든다. HTTP도 `net`도 모른다. 호출자의 주소 구하기, 헤더, 쿼리 문자열, 상태 코드는 어댑터의 일이다. 어댑터를 import하지 않는다 | `core.kernel`, `core.model`, `core.graph`, `core.query`, `core.access`, `core.observe`, `core.alert`, `core.duplicates` |
| `adapter.memstore` | Go | `backend/internal/memstore` | 스토리지 포트의 인메모리 구현. 적합성 테스트(`adapter.graphcheck`)를 모두 통과하는 기준 구현이고 테스트와 개발 모드의 스토리지다. 저널 포트(`Journal`)를 붙여 `Open`하면 `adapter.filejournal`이 받치는 내장 파일 스토어가 된다(처음 써 보기와 소규모용, ADR-0034). 저널이 없으면 프로세스가 끝날 때 사라지는 운영용이 아닌 스토리지다. PostgreSQL 어댑터(`adapter.pgstore`)가 이것을 참고 구현으로 삼았다(ADR-0025) | `core.kernel`, `core.graph` |
| `adapter.filejournal` | Go | `backend/internal/filejournal` | 내장 파일 스토어의 저널(ADR-0034). 데이터 폴더 하나에 추가 전용 로그 세그먼트와 스냅샷(두 세대)을 쓰고, 레코드마다 CRC-32C와 번호를 달아 응답 전에 동기화한다. 시작할 때 최신의 온전한 스냅샷을 읽고 그 뒤의 로그를 재생하며, 끝의 깨진 레코드는 잘라 내고 중간의 손상은 오류로 멈춘다. 디스크는 `Disk` 인터페이스로만 만나고(실제 구현은 `cmd.praxium`이 넘긴다) `adapter.memstore`를 import하지 않는다. 레코드는 바이트이고 그래프를 모른다 | `core.kernel`. 테스트 파일만 `core.graph`, `adapter.graphcheck`, `adapter.memstore` (`test_may_import`) |
| `adapter.pgconn` | Go | `backend/internal/pgconn` | PostgreSQL 어댑터들의 연결 기반(ADR-0083). 연결과 풀(`Open`, `Pool`), 설정(`Config`, 역할마다의 시간 한도), 역할의 시간 한도를 거는 트랜잭션 도우미(`Pool.Tx`), 드라이버 오류에 이 백엔드의 코드를 붙이는 `DBErr`, 마이그레이션의 실행기(직접 만든 것, 트랜잭션 범위의 잠금과 체크섬)와 마이그레이션 파일 전부(번호 하나로 이어지는 공용 스키마. 0003은 스키마 실행기의 공용 테이블, ADR-0087. 0005는 옛 KG 테이블을 지우고 저장 형식 번호를 2로 올린다, ADR-0094), 저장 형식 번호 검사(`CheckStorageFormat`, 옛 형식으로 KG가 저장된 DB를 거절하는 `CodeStorageFormatOld`), 트랜잭션에 넣을 수 없는 문장 하나를 도는 `Pool.ExecOutsideTx`, 연결 문자열의 TLS 확인(`InspectTLS`), 테스트용 데이터베이스 도우미(`NewTestDatabase`, `NewTestPool`). 포트를 구현하지 않고 그래프와 모델을 모른다. 드라이버 `lib/pq`를 import할 수 있는 유닛 둘 가운데 하나다 | `core.kernel` |
| `adapter.pgschema` | Go | `backend/internal/pgschema` | KG 하나의 PostgreSQL 저장 스키마를 모델에서 계획하는 순수한 유닛(ADR-0085). 모델 등록부와 옵션(KG 번호, 검색 집합, 통계 객체를 넣을지)에서 문장의 순서 있는 목록(`Plan`)과 매니페스트(생성기 버전, 모델·번호·검색 집합의 해시, 타입마다의 요약)를 내고(`Build`), 두 매니페스트의 차이에서 추가만 하는 변경의 단계를 낸다(`Diff`. 추가만 하는 변경이 아니면 거절). 릴리스한 버전의 기록(버전마다 형식 번호와 표준 모델의 매니페스트, `testdata/released`, `go:embed`)을 담아 버전의 순서와 "기록이 있는 버전에서 지금까지 추가만 하는 변경인지"를 준다(`Releases`, `AdditiveSince`, ADR-0164). 값 타입마다 문서에서 꺼내는 식을 한 곳(`Expr`)에서 만들어 인덱스·통계·뒤의 뷰가 같은 글자를 쓴다. 포트를 구현하지 않고 DB도 드라이버도 모른다. 실행은 `adapter.pgstore`의 스키마 실행기가 한다(ADR-0087) | `core.kernel`, `core.model` |
| `adapter.pgstore` | Go | `backend/internal/pgstore` | 스토리지 포트의 PostgreSQL 구현(드라이버 `lib/pq`, ADR-0032)과 내장 인증의 기록(`Records`). 연결은 `adapter.pgconn`이 준다(ADR-0083). 적합성 테스트 사례를 모두 통과한다. KG마다 자기 저장 스키마(`s_<번호>`)에 제어 행과 행을 두고(ADR-0089), 쓰기는 그 스키마의 `head` 행을 잠그고 세대, 리스(lease), 엔진 의미 버전, 기대한 `applied_seq`를 차례로 검증한 뒤 행과 `head`를 한 트랜잭션에서 쓴다. 변경 번호는 `head` 행의 카운터다. 버리기와 복원은 변경 번호 하나씩 트랜잭션으로 나누고 진행을 `head`에 적으며, 끊기면 `ResumeWork`가 이어서 끝낸다(서버 시작 때 `ResumeAllWork`, 리스를 줄 때 `AcquireLease`. ADR-0094). `Open`과 `NewTestStore`, `Config`, `InspectTLS`는 `adapter.pgconn`의 것을 이 유닛의 이름으로 넘긴다(조립부와 다른 유닛의 테스트가 이 이름을 부른다). 스키마 실행기(`CreateStorageSchema`, `AdjustStorageSchema`, `FinishStorageStats`, `DropStorageSchema`, `CheckSchemaMatch`)는 `adapter.pgschema`의 계획을 DB에 실행하고 모델은 호출자가 준다. `Open`이 여는 저장이 이 실행기를 쓴다(ADR-0089, ADR-0094). 옛 테이블과 옛 저장 코드는 없다. 옛 이름 `StoreV2`, `OpenV2`, `NewTestStoreV2`와 그 별칭 파일은 지웠다(ADR-0096). 저장을 여는 길은 `Open` 하나다. 선택 능력 `graph.StagedApplier`도 구현한다(ADR-0099): 저장된 차이(`ingest_diff`)의 청크 하나씩을 변경 번호 하나와 트랜잭션 하나로 준비 테이블에서 타입 테이블로 옮기고(객체, 키, 링크, 식별자의 순서. 폐기되는 객체의 링크를 함께 닫고, 해시 증감은 Go가 한다), 이어 가기와 빈 적용과 "커밋됐는지 모름"의 판정은 `head` 행이 하며, 변동 값은 워터마크가 오른 뒤 구간마다 작은 적용 하나로 제자리에 쓴다. KG가 쓰는 정의의 기록 줄마다 쓴 빌드의 표준 모델을 적고 같은 세트 번호에서 어느 쪽이 먼저인지를 그것과 릴리스한 버전의 기록으로 판별한다. 이전 버전의 서버가 KG를 자기 정의로 다운그레이드하는 일(`PreviewAccept`, `AcceptDefinitions`)을 한다(ADR-0164) | `core.kernel`, `core.model`, `core.graph`, `adapter.pgconn`, `adapter.pgschema`. 테스트 파일만 `adapter.graphcheck`, `core.query`, `adapter.devload`, `core.worldgen` (`test_may_import`) |
| `adapter.pgingest` | Go | `backend/internal/pgingest` | 새 수집 흐름의 수신 단계(ADR-0098). `core.ingest`의 `Intake`가 만드는 `StagePage`를 페이지마다 한 트랜잭션으로 소스의 수신 파티션에 넣고(`COPY`는 `database/sql`로 하므로 드라이버를 import하지 않는다), 그 페이지의 번호와 이어 읽기 토큰을 실행 기록(`sync_run`)에 같은 트랜잭션으로 적는다(`Sink`). 실행 기록의 포트(`ingest.RunLedger`)를 구현한다: 실행 열기, 시도 번호가 있는 임대, 단계 바꾸기, 끝내기. 수신을 돌리는 `Receive`는 수신 파티션을 `TRUNCATE`하고 처음부터 받은 뒤 단계를 `computing`으로 넘긴다. 소스를 KG에 붙이고 떼는 `AttachSource`, `DetachSource`는 소스마다 수신 파티션을 만들고 지운다. 원본의 차이(2단계)는 `RawDiffer`를 구현해 키 범위의 버킷마다 한 트랜잭션의 SQL로 받은 행과 원본 레코드와 기다림을 비교해 `calc_record`, `calc_problem`, `calc_wait`에 적고 실행 기록에 남은 위치에서 이어 간다(ADR-0102). 식별과 상태 기계는 뒤의 묶음이다. 수집 실행 서비스(`core.ingestsvc`)에 실행 하나와 목록의 읽기(소유자와 임대는 내지 않는다), 이어받을 실행 찾기, 사람이 실행에 한 요청(승인한 안전장치, 취소 요청. 실행 기록 옆 테이블 `sync_run_request`, 마이그레이션 0011)을 준다(ADR-0134). 실행이 잡은 정의 세트의 번호와 실효 해시는 옆 테이블 `sync_run_definitions`(마이그레이션 0014)에 실행을 여는 트랜잭션에서 쓴다(ADR-0156). 계산으로 넘길 때 세트를 남긴 실행은 그 KG의 끝나지 않은 실행 가운데 더 낮은 번호의 세트(또는 세트 없음)로 열린 것이 있으면 KG 쓰기 게이트를 양보한다(`ingest_kg_gate_taken`, ADR-0156). FalkorDB 복사의 상태(`kg_export_cursor`, 마이그레이션 0016)와 사람이 등록한 그래프 저장소, KG마다 고른 저장소(`graph_store`, `kg_graph_store`, 마이그레이션 0017)를 `core.graph`의 `ExportKeeper`와 `GraphStoreKeeper`로 구현한다(ADR-0172, ADR-0173) | `core.kernel`, `core.model`, `core.graph`, `core.ingest`, `adapter.pgconn`, `adapter.pgschema`. 테스트 파일만 `adapter.pgstore`, `core.duplicates` (`test_may_import`) |
| `adapter.pgduplicates` | Go | `backend/internal/pgduplicates` | `core.duplicates` 포트의 PostgreSQL 구현(ADR-0242, 마이그레이션 0033). 후보와 훑기 상태, 결정의 계산 결과를 자기 표(`dup_candidate`, `dup_scan_state`, `dup_result`)에 두고(값은 해시만), 옛 ID가 가리키는 객체를 KG의 식별 이력에서 읽고(`SurvivorsOf`), KG의 타입 표와 식별자 표를 읽어 같은 값을 가진 객체를 타입 표의 검색 색인으로 찾는다(`Index`). 다툼 키는 레코드의 문제(`record_problem`), 키 사본(`record_key`), 식별 색인(`object_key`)을 읽어 낸다(`Index.Disputes`). 시험 실행의 시험 스키마에서 새로 만들 객체를 읽는다(`StagedNew`). KG의 표에는 쓰지 않는다. 배열은 JSON 문장으로 넘겨 드라이버를 import하지 않는다. 테스트는 진짜 PostgreSQL에서 메모리 구현과 같은 결과를 내는지 본다 | `core.kernel`, `core.model`, `core.graph`, `core.duplicates`, `adapter.pgconn`, `adapter.pgschema`. 테스트 파일만 `adapter.pgstore` (`test_may_import`) |
| `adapter.queryexec` | Go | `backend/internal/queryexec` | 사람이 쓴 질의의 실행기(ADR-0181, query-execution.md 2). 임의 질의, 저장한 질의, 내장 읽기의 SQL을 KG의 질의 스키마에 돌리는 한 곳이다. 순서는 호출자와 경로 확인, 끄기 목록(`Switches`), 문장 거절 목록(`Screen`: 문장을 서버처럼 읽어 둘 이상의 문장, 시작하거나 바꾸는 단어, 위험한 함수, 지금 세트가 아닌 스키마를 거절), 풀 자리 얻기(기다리지 않고 "바쁨"으로 답하고 계정마다 몫이 있다), 읽기 전용 반복 읽기 트랜잭션, 첫 문장으로 KG의 `head` 읽기(어느 세트의 질의 스키마를 쓸지 정한다), 등급 역할로 바꾸기(`SET LOCAL ROLE`)와 검색 경로, `SELECT * FROM (…) q LIMIT n`으로 감싸 돌리기(`Wrap`), 행과 바이트 상한 지키기, 되돌리기, 임의 질의의 연결 닫기, 감사(`Auditor`)다. 시한은 서버의 취소와 DB의 `statement_timeout`·`transaction_timeout` 두 겹이고 임시 파일은 2GB다. `Harden`은 위험한 함수의 실행 권한을 `PUBLIC`에서 회수하고 `CheckHardened`는 `New`가 확인한다(회수가 안 된 DB에서는 만들어지지 않는다). 드라이버를 import하지 않고 서버 오류는 `adapter.pgconn`을 거친다. 테스트는 진짜 PostgreSQL에서 KG를 `adapter.pgstore`로 만들어 적대적 문장과 자원 공격으로 돈다 | `core.kernel`, `core.model`, `adapter.pgconn`, `adapter.pgschema`. 테스트 파일만 `core.graph`, `adapter.pgstore` (`test_may_import`) |
| `adapter.savedquery` | Go | `backend/internal/savedquery` | 저장한 질의(ADR-0186, saved-queries.md). 사람이 쓴 SQL을 `:이름` 값과 함께 정의로 저장하고, 저장할 때 데이터베이스에 준비해 보아 결과 열과 호출할 수 있는 가장 낮은 민감 등급을 받아 적고, 서버를 올릴 때와 모델이 바뀔 때 다시 검사해 깨진 것을 표시하고, 부르는 사람의 등급 역할로 실행한다. 준비, 실행 계획, 실행은 모두 `adapter.queryexec`를 지나고 데이터에는 질의하지 않는다. 자기 표(마이그레이션 0018)와 KG 목록만 읽는다. | `core.kernel`, `core.model`, `core.definitions`, `adapter.pgconn`, `adapter.pgschema`, `adapter.queryexec`. 테스트 파일만 `core.graph`, `adapter.pgstore` (`test_may_import`) |
| `adapter.defkinds` | Go | `backend/internal/defkinds` | 정의 항목의 종류(REQ-1270). 종류마다 문서를 읽는 Go 타입, 그 타입에서 만든 계약의 본문 스키마, 데이터베이스 없이 하는 문서 검사와 문제의 코드를 한곳에 둔다. 전송 계층은 가져오지 않고, 경로는 구성 루트가 채운 인터페이스로 쓴다. | `core.kernel`, `core.model`, `core.ingest`, `core.definitions`, `core.observe`, `core.alert`, `core.duplicates`, `adapter.savedquery`. 테스트 파일만 `core.contract` (`test_may_import`) |
| `adapter.kgsql` | Go | `backend/internal/kgsql` | 내장 읽기(`find`, `get`, `neighbors`, 닿는 집합)를 질의 실행기 위에서 하는 어댑터(ADR-0198, REQ-589·590). 읽기마다 KG의 질의 스키마를 읽는 SQL 한 문장을 만들어 `adapter.queryexec`로 보내고(한 문장이므로 한 스냅숏이다), 호출자의 등급 역할과 REST 또는 MCP 채널 한도가 그대로 적용된다. 변경 번호나 확정 버전을 지정한 읽기(REQ-129)는 실행기의 읽기 시점(`praxium.read_at`)으로 돌고, KG 세대가 다르면 `conflict.generation_changed`다. `core.kgread`의 `Reader` 포트를 구현한다. 테스트는 만들어 낸 세계를 `adapter.pgstore`로 KG에 올리고 스냅숏 엔진의 답과 견준다 | `core.kernel`, `core.model`, `core.graph`, `core.query`, `core.kgread`, `adapter.pgconn`, `adapter.queryexec`, `adapter.pgschema`. 테스트 파일만 `adapter.pgstore`, `adapter.devload`, `core.worldgen`, `core.access` (`test_may_import`) |
| `adapter.graphcheck` | Go | `backend/internal/graphcheck` | 스토리지 포트의 적합성 테스트(`Cases()`, 31개 사례. 사례 이름과 순서는 테스트가 고정하고, 사례의 내용은 테스트 잠금이 지문에 포함한다, ADR-0028). 어댑터가 통과해야 하는 요건을 `TB` 인터페이스 기반으로 작성하고, 어댑터의 테스트가 `t.Run`으로 실행한다(ADR-0025) | `core.kernel`, `core.model`, `core.graph`. 테스트 파일만 `adapter.memstore` (`test_may_import`) |
| `core.contract` | Go | `backend/internal/contract` | 외부에 공개하는 계약. OpenAPI 3.1 계약을 조각(`openapi/parts`)으로 두고 도구가 병합해(`openapi.json`) `go:embed`로 내장한다. 아직 구현되지 않은 경로의 등록부(`planned/routes.json`), JSON Schema 부분집합 검증기, 문제 코드 목록을 함께 가진다. MCP 툴의 계약 파일(`mcp/tools.json`: 이름, 설명, 입력과 출력 스키마, 읽기 전용 주석)을 함께 가지고, 코드의 등록부와의 대조는 `adapter.mcp`의 테스트가 한다. 파일 형식은 이후에 추가한다 | `core.kernel` |
| `core.identity` | Go | `backend/internal/identity` | 내장 인증(ADR-0044). 접근 토큰의 형식(`pxm_` + ID + 비밀)과 해시(SHA-256, 상수 시간 비교), 사용자와 서비스 계정, 토큰의 발급·사용·만료·폐기, 부트스트랩, 감사 로그, 연속 실패 속도 제한기. 저장은 원시 타입만 쓰는 `Store` 포트(읽기, 버전 비교 쓰기, 훑기)로 받고 인메모리 구현을 함께 둔다. 어댑터를 import하지 않는다 | `core.kernel`, `core.access` |
| `adapter.identityfile` | Go | `backend/internal/identityfile` | 인증 데이터의 파일 스토어(ADR-0044). 데이터 폴더의 파일 하나에 버전이 있는 JSON 형식으로 쓰고, 임시 파일, 동기화, 이름 바꾸기로 원자적으로 바꾼다. 디스크는 `Disk` 인터페이스로만 만나고(실제 구현은 `cmd.praxium`이 넘긴다, 파일 권한 0600) `core.identity`를 import하지 않는다 | `core.kernel` |
| `adapter.identitycheck` | Go | `backend/internal/identitycheck` | 인증 `Store` 포트의 적합성 테스트(`Cases()`, ADR-0044). 인메모리, 파일, PostgreSQL 세 구현이 같은 사례를 통과해야 한다. 사례의 내용은 테스트 잠금이 지문에 포함한다 | `core.kernel`. 테스트 파일만 `core.identity`, `adapter.identityfile`, `adapter.pgstore` (`test_may_import`) |
| `adapter.devauth` | Go | `backend/internal/devauth` | 개발용 인증기(개발 모드 전용). 고정 토큰 하나와 역할 목록. 운영 모드는 이것을 거부하고 내장 인증을 쓴다(ADR-0044) | `core.kernel`, `core.access` |
| `adapter.oidc` | Go | `backend/internal/oidc` | OpenID Connect 접근 토큰 검증(ADR-0221). 제품은 리소스 서버로만 동작한다. 표준 라이브러리로 JWT의 서명(RS256·ES256, 고정 허용 목록), 발급자, 대상, 만료·nbf를 검사하고, 발급자의 discovery 문서와 키 목록을 바깥 연결 규칙(`adapter.egress`) 위에서 읽어 캐시하며 모르는 키가 오면 시간당 한 번만 다시 읽는다. 그룹 클레임을 운영자의 규칙으로 역할·권한 부여로 바꾸고 사람 기록은 `core.access.ExternalDirectory`(구현은 `core.identity`)에 맡긴다. 세션과 쿠키가 없다 | `core.kernel`, `core.access`, `adapter.egress`. 테스트 파일만 `core.identity` (`test_may_import`) |
| `adapter.http` | Go | `backend/internal/httpapi` | `net/http` 서버 골격. 계약의 경로 52개(연산 60개)를 서버로 제공한다(헬스 체크, 목록, 타입 등록부, KG와 객체와 링크의 읽기, 질의 3종의 POST, 사용자와 서비스 계정과 접근 토큰의 관리, 소스 읽기와 수집 실행의 시작·읽기·취소, 소스의 레코드 문제 읽기, KG가 쓰는 정의를 서버의 것으로 다운그레이드하기, 서버가 쓰고 있는 정의의 상태와 반영 요청). 서버가 쓰고 있는 정의는 포트(`DefinitionsService`) 하나로만 받는다(`Config.Definitions`, ADR-0162). KG를 서버의 정의로 다운그레이드하는 일은 포트(`KGAcceptance`, `Config.Accept`) 하나로 받고 없으면 `conflict.state_not_allowed`다(ADR-0164). 수집 실행 서비스는 포트(`IngestService`) 하나로만 받고(`Config.Ingest`, 없으면 `server.feature_disabled`) 응답에 실행을 쥔 서버와 임대, 소스에 닿는 방법을 싣지 않는다(ADR-0135). 레코드 문제는 같은 서비스가 따로 된 포트(`IngestProblems`)도 구현할 때 KG를 읽는 역할에게 준다(ADR-0154). 토큰 확인, 역할 판정, 읽기 권한 필터링, 질문 JSON의 해석, 질의 오류에서 오류 코드로의 대응은 `core.kgread`가 하고 이 어댑터는 요청과 응답, 헤더, 쿼리 문자열, 호출자 주소, ETag를 맡는다. 운영 코드에서 `adapter.memstore`를 import하지 않는다(ADR-0027). 엔벨로프, 문제 상세 본문, 커서, ETag, 트레이스 ID, `allowed_actions`를 지원한다. 이벤트는 `core.events`의 로그(`Config.Events`)로 읽고 `GET /v1/events`는 번호로, `GET /v1/events/stream`은 서버가 보내는 이벤트 스트림(SSE)으로 내며 계정마다 연결 수 한도가 있고 열려 있는 동안 계정과 토큰을 다시 확인한다(ADR-0184). 그래프 저장소(FalkorDB)의 등록과 시험, KG마다의 적재 대상 고르기, 다시 적재 요청은 포트(`GraphStoreService`)로 받는다. 응답에는 비밀번호가 없고 시크릿 저장소의 비밀 이름만 있다(ADR-0173). 인증기는 포트로 주입받는다 | `core.kernel`, `core.model`, `core.contract`, `core.access`, `core.events`, `core.graph`, `core.query`, `core.kgread`, `core.ingestsvc`, `core.definitions`, `core.lineage`, `core.consumers`, `core.observe`, `core.alert`, `core.proposalcheck`. 테스트 파일만 `core.duplicates` (`test_may_import`) |
| `adapter.mcp` | Go | `backend/internal/mcpapi` | KG의 읽기 전용 MCP 인터페이스(`POST /mcp`, ADR-0062, ADR-0068)의 전송. 표준 라이브러리로 직접 구현한 JSON-RPC 한 겹과 본문 파서(키를 글자 그대로 대조하고 같은 키의 중복과 널 문자를 거절한다), 세 프로토콜 버전(2026-07-28, 2025-11-25, 2025-06-18)의 버전 처리, `Origin`과 `Host`와 `Content-Type`과 `Accept`의 검사, 받는 토큰의 규칙, 툴 등록부(전송을 모르는 모양)와 툴 여섯(`kg_whoami`, `kg_schema`, `kg_find`, `kg_get`, `kg_neighbors`, `kg_reachable`), 저장한 질의의 툴(ADR-0190), 계정별 한도, 툴 호출마다의 읽기 기록, 버전별 요청 수. 토큰 확인과 역할 판정은 `core.kgread`가 한다. `adapter.http`를 import하지 않고 조립 지점이 `httpapi.Config.Mounts`로 핸들러를 서버에 끼운다. 세션을 만들지 않고 SSE도 없다 | `core.kernel`, `core.contract`, `core.access`, `core.kgread`. 테스트 파일만 `core.graph`, `core.query`, `core.model`, `core.observe`, `core.duplicates` (`test_may_import`) |
| `adapter.hookin` | Go | `backend/internal/hookin` | 받는 웹훅의 엔드포인트(ADR-0107): `POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive`의 처리기. 처리 순서는 출발지 주소 허용 목록, 엔드포인트의 처리 슬롯(전체 동시 처리와 본문 메모리 합, 웹훅마다의 동시 처리), 헤더·질의로 끝나는 인증(고정 헤더 토큰, Basic, 주소 토큰)을 본문 전에, 한도까지만 읽는 본문(읽기 기한 포함), 서명 확인(`standard_webhooks`, `body_only`), JSON 스트리밍 읽기 검사(깊이·토큰 수 상한), 소스 상태와 웹훅 빈도 한도, 신호 표시, 202다. 인증이 끝나기 전에는 데이터베이스에 닿지 않는다(웹훅 표는 메모리, 상태와 표시는 인증 뒤에 주어진 `Directory`와 `SignalSink`로 한다). 모르는 웹훅과 틀린 비밀은 같은 401과 같은 본문이고, 실패는 (웹훅, 주소) 토큰 버킷으로 세되 잠그지 않아 맞는 인증은 막히지 않는다. 비밀, 질의 문자열, 본문을 어디에도 적지 않는다. 비밀은 `core.secrets`의 `Verifier`로만 확인한다. `adapter.http`를 import하지 않고 조립 지점이 `httpapi.Config.Mounts`로 끼운다. 받은 함과 요청 층 필터링, 서버 배선은 이후 변경이다 | `core.kernel`, `core.contract`, `core.secrets`, `core.ingest`. 테스트 파일만 `adapter.http`, `core.model` (`test_may_import`) |
| `adapter.cli` | Go | `backend/internal/cli` | 같은 바이너리에 포함된 CLI. 공개된 `/v1`만 호출하고 종료 코드는 문제 분류를 따른다. KG를 읽는 명령(`kg`, `object`, `query`)을 가진다 | `core.kernel` |
| `adapter.devload` | Go | `backend/internal/devload` | 개발용 적재기. 생성기의 정답을 적용기로 크기 한도가 있는 변경 배치에 나눠 KG에 적재하고 건수를 보고한다. 개발과 테스트의 편의이지 수집 파이프라인이 아니다(ADR-0027) | `core.kernel`, `core.model`, `core.graph`, `core.worldgen`. 테스트 파일만 `core.query` (`test_may_import`) |
| `adapter.readcheck` | Go | `backend/internal/readcheck` | 테스트 전용. 어댑터를 import해야 하는 읽기 테스트(이전 변경 번호와 버전으로 읽기, 적재 후의 속성)와 측정용 벤치마크 | 없음. 테스트 파일만 `core.kernel`, `core.model`, `core.graph`, `core.query`, `core.worldgen`, `adapter.memstore`, `adapter.devload` (`test_may_import`) |
| `core.ingest` | Go | `backend/internal/ingest` | 수집 파이프라인의 최소 구현(ADR-0033). 소스 정의와 매핑 정의(JSON 데이터)를 타입 레지스트리로 검증해 계획으로 만들고, 수집, 파싱(CSV, JSON Lines, 엑셀 워크북의 시트와 그 옵션), 원본 레코드의 변경, 정제(`filter`, `fill_empty`, `replace`), 피드, 식별(표준 모델의 식별 키), 링크, 적용기에 전달하는 변경 배치를 거쳐 KG에 넣는다. 행 수 대조와 문제 보고를 내고, 상태(원본 레코드의 구간과 미관측 횟수)는 포트(`StateStore`)로 둔다. 새 흐름의 2단계 포트(`RawDiffer`, `RunRawDiff`)와 완전성의 세 갈래(`Coverage`)도 가진다(ADR-0102). 워크북 모델과 읽기 포트(`WorkbookReader`), 파일의 프로파일(`Inspect`)을 가진다(ADR-0040). 소스 어댑터가 함께 쓰는 시크릿 마스킹(패턴, 길이 기준, 행용과 글용의 두 집합, `SecretMask`)를 가진다(ADR-0157). 파일도 시계도 직접 읽지 않는다 | `core.kernel`, `core.model`, `core.graph` |
| `core.ingestsvc` | Go | `backend/internal/ingestsvc` | 소스 수집 실행의 서비스(ADR-0134). 실행을 시작하고(`Start`: KG가 `main`이고 없으면 실행이 잡은 정의 세트로 만들고, KG에 그 세트를 적용하고, 소스를 KG에 붙이고, 같은 소스에 끝나지 않은 실행이 있으면 그 실행과 함께 `ingest_run_open`), 읽고(`Get`, `List`), 취소를 요청하고(`Cancel`: 실행 기록 옆 테이블에 남겨 실행을 쥔 서버가 읽는다), 정의의 소스를 마지막 실행과 함께 읽고(`Sources`, `Source`: 소스에 닿는 방법은 내지 않는다. ADR-0135), 서버가 뜰 때 이어받는다(`Resume`, `TakeOver`: 같은 이름의 서버는 곧바로, 다른 서버는 임대가 끝난 뒤). 실행 하나를 고루틴 하나로 `core.ingest`의 실행기(`Flow.Run`)에 넘기고 서버 전체에서 4개까지 돌리며(넘치면 기다린다), 서버가 내려가면 실행을 끝내지 않고 남긴다. 실행 기록, KG 저장소, 실행 하나가 읽는 것(계획, 모델, 소스 읽기기)은 포트로 받는다. 서버의 소스(선택 포트 `HeldSources`)는 실행마다 정의 세트 `D-n` 하나를 주고 KG에 그 세트를 적용한다. 실행은 그 세트를 실행 기록에 남기고 KG의 리스를 그 실효 해시로 요청한다. 거절되면 KG에 세트를 한 번 적용한 뒤 다시 요청한다. 열 때는 다른 세트의 실행이 끝나지 않은 KG에 세트를 적용하지 않는다(ADR-0156). 응답의 보고는 `core.ingest`의 실행 보고 그대로다. 테스트는 진짜 PostgreSQL에서 어댑터로 돈다 | `core.kernel`, `core.model`, `core.graph`, `core.ingest`. 테스트 파일만 `adapter.pgconn`, `adapter.pgstore`, `adapter.pgingest` (`test_may_import`) |
| `core.definitions` | Go | `backend/internal/definitions` | 정의 저장소(ADR-0049). 항목(`kind`와 정규화한 JSON 본문만 알고 뜻은 모른다)과 불변 리비전, 정의 세트 `D-n`과 해시, 최신 정의 세트(head, compare-and-swap), 번호 원장, 브랜치와 제안(승인, 병합, 겹치면 `stale` 거절), 직접 적용, 정의 세트로 복원. 저장 포트(`Store`)는 "원자적 쓰기 한 번"을 표현하고 기준 구현인 메모리 어댑터를 같이 둔다. 선택 포트 `HeadMarker`는 최신 정의 세트의 변경 표시를 싸게 준다(ADR-0162). 시계와 ID는 주입받는다 | `core.kernel` |
| `adapter.definitionsfile` | Go | `backend/internal/definitionsfile` | 정의의 파일 어댑터. 데이터 폴더의 `definitions.json` 하나(형식 이름과 버전이 있다)를 임시 파일에 쓰고 동기화한 뒤 이름을 바꿔 통째로 바꾼다. 운영체제는 시작점이 구현하는 `Disk` 인터페이스로 만난다. 최신 정의 세트의 변경 표시(`HeadMark`)는 파일을 열지 않고 `Disk.Mark`(크기, 수정 시각, 식별 번호)로 읽는다(ADR-0162). 알 수 없는 버전이나 깨진 파일은 이유를 밝혀 거절한다 | `core.kernel`, `core.definitions` |
| `adapter.definitionscheck` | Go | `backend/internal/definitionscheck` | 정의 저장소의 적합성 사례. 최신 정의 세트(head)의 충돌, 같은 내용의 두 번 쓰기, 원장, 세트 해시의 결정성, 중간 실패 때 부분 쓰기가 없는지, `stale` 거절과 병합, 승인 규칙, 상태 전이, 복원, 재시작 뒤의 상태를 두 어댑터가 모두 통과해야 한다 | `core.kernel`, `core.definitions`. 테스트 파일만 `adapter.definitionsfile` (`test_may_import`) |
| `core.secrets` | Go | `backend/internal/secrets` | 시크릿 저장소(ADR-0071). 소스의 접속 비밀번호와 토큰을 엔벨로프 암호화(버전마다 새 데이터 키, AES-256-GCM, 데이터 키는 마스터 키로 감싼다)로 보관한다. 쓰기, 복호화(열기), 메타의 포트 셋, 열기가 돌려주는 값을 감싼 타입(어떤 출력으로도 값을 내지 않는다), 시크릿이 소스의 범위와 허용 주소에 묶이는 규칙, 마스터 키 파일의 형식을 가진다. 파일도 운영체제도 읽지 않고 난수는 `ByteSource`로 받는다. 표준 라이브러리 밖의 모듈을 쓰지 않는다 | `core.kernel` |
| `adapter.secretsfile` | Go | `backend/internal/secretsfile` | 시크릿의 파일 어댑터. 데이터 폴더의 `secrets.json` 하나(형식 이름과 버전 번호가 있다)를 임시 파일에 쓰고 동기화한 뒤 이름을 바꿔 통째로 바꾼다. 파일에는 암호문과 감싼 키만 있다. 운영체제는 시작점이 구현하는 `Disk` 인터페이스로 만난다. 알 수 없는 버전이나 깨진 파일은 이유를 밝혀 거절한다 | `core.kernel`, `core.secrets` |
| `adapter.filesource` | Go | `backend/internal/filesource` | 파일 소스 어댑터. 시작점이 전달한 open 함수로 데이터셋마다 파일 하나를 읽어 수집 결과(`Capture`)를 만든다. 쓰기 경로가 없고, 크기 한도를 넘거나 끝까지 읽지 못한 것은 불완전한 수집으로 표시한다 | `core.kernel`, `core.ingest` |
| `adapter.egress` | Go | `backend/internal/egress` | 소스에 붙는 모든 연결이 지나는 한 곳(ADR-0091). 다이얼러(`Dialer`)는 이름을 스스로 한 번 풀고 풀린 **모든** 주소를 정책과 비교한 뒤(하나라도 막히면 전체 거절) **검사한 IP 글자로** 연결한다(DNS 다시 묶기 방어). 항상 막는 범위(지정되지 않은 주소, 멀티캐스트, 예약, 링크 로컬, 메타데이터 주소, 터널 주소, IPv4가 들어 있는 IPv6의 속 주소), 운영자가 더하는 거절 범위, 서버 자신의 주소, 호스트와 포트의 허용 목록, 사설·루프백을 막는 엄격 옵션과 그 예외를 가진다. HTTP 클라이언트(`Client.Do(ctx, Request)`: `net/http` 타입을 밖으로 내지 않고 자기 `Request`와 `Response`를 씀, 프록시 없음, 항상 인증서 검증, 리디렉션은 같은 출처만, 오류에 주소와 질의 없음), TLS 설정(`TLSConfig`: 1.2 이상, `ca_pem`이면 그것만 신뢰, 검증을 끄는 길 없음), 같은 출처 도우미(`ResolveSameOrigin`), 오류 분류(`Error`, `Sanitize`. 응답 본문을 읽다 끊긴 오류도 같다)를 함께 가진다. `crypto/tls`와 `net/textproto`, `net/smtp` 같은 낮은 층의 연결 패키지는 이 유닛과 `cmd.praxium`만 쓴다. PostgreSQL 드라이버의 `Dialer` 인터페이스를 구조로 만족한다. 선택 변종인 연결 추적 다이얼러(`Dialer.Tracker`)는 한 읽기의 모든 연결을 한꺼번에 닫고, 창마다 읽는 바이트에 한도를 두고, `sslmode=disable`이면 취소 요청을 포함한 모든 연결을 TLS 없는 연결로 검사한다. 로그를 찍지 않고 `syscall`을 쓰지 않는다. HTTP 소스 어댑터는 `adapter.httpsource`이고 PostgreSQL 소스 어댑터는 `adapter.pgsource`이며, 이 유닛의 다이얼러(와 PostgreSQL은 `TLSConfig`)로만 연결한다. | `core.kernel` |
| `adapter.httpsource` | Go | `backend/internal/httpsource` | HTTP API 소스를 읽는 어댑터(ADR-0092). `core.ingest`의 `PageReader`(`ReadPages`, `Check`)와 선택 인터페이스 `Observer`, `Previewer`를 구현한다. 인증 다섯(`none`, `bearer`, `basic`, `header`, `token_request`), 페이지 넘김 여섯(`none`, `page`, `offset`, `cursor`, `next_url`, `link_header`), `post_reads`, 이어 읽기 토큰(위치만 담고 시크릿과 주소는 없다), 응답 크기·요청 시간·요청 속도의 한도와 429·5xx의 세 번 재시도(`Retry-After`는 `max_retry_wait_seconds`까지)를 가진다. 연결은 읽기 한 번마다 `egress.Client`를 새로 만들어 쓰고 끝에 닫으며 `net`, `net/http`, `crypto/tls`를 import하지 않는다(좁은 `Doer` 인터페이스로 받아 테스트는 가짜를 넣는다). 시크릿은 여는 포트(`secrets.Opener`)만 받고 값은 인증을 붙이는 한 곳에서만 꺼내며 오류, 로그, 사건, 미리 보기에 나오지 않는다. 시계와 잠을 주입받는다. 아직 조립부에 이어져 있지 않다 | `core.kernel`, `core.ingest`, `core.secrets`, `adapter.egress` |
| `adapter.pgsource` | Go | `backend/internal/pgsource` | 소스로 붙인 PostgreSQL(남이 운영하는 DB. 읽기만 한다)의 어댑터(ADR-0093). `core.ingest`의 `PageReader`와 선택 포트 `Previewer`를 구현한다(`New`, `Reader.ReadPages`, `Check`, `Preview`). 데이터셋(`table` 또는 `sql`)을 자연 키의 순서로 페이지마다 짧은 읽기 전용 트랜잭션(반복 가능한 읽기) 하나에 읽고, 시간 한도(`statement_timeout`, `lock_timeout`, 트랜잭션 안의 대기)는 세션이 아니라 그 트랜잭션에만 건다. 이어 읽기 토큰은 마지막 키의 글과 데이터셋의 지문이다. 한 키의 행은 한 페이지에 통째로 싣고, 키가 NULL인 행은 키가 없는 행으로 따로 센다. 연결은 `adapter.egress`의 다이얼러와 `TLSConfig`뿐이고(`sslmode`는 `disable`과 등록한 TLS 설정 두 가지만 드라이버에 넘긴다), 드라이버에는 연결 문자열이 아니라 손으로 채운 설정을 줘서 환경 변수, `.pgpass`, 서비스 파일, 홈 폴더의 인증서를 읽지 않는다. 비밀번호는 여는 포트(`core.secrets`의 `Opener`)에서만 받아 연결할 때만 쓰고, 드라이버와 서버의 오류 글은 내보내지 않고 `ingest.SourceError`의 종류로 옮긴다. 읽은 행과 이어 읽기 토큰과 서버의 문장에서는 HTTP 어댑터와 같은 규칙과 같은 함수(`core.ingest`)로 시크릿의 값을 마스킹한다(ADR-0157). 드라이버의 패닉은 그 읽기 하나만 끝내고, 읽기마다 트랜잭션의 시간과 바이트에 한도가 있다. 제품 자신의 DB 풀(`adapter.pgconn`)을 쓰지 않는다. `lib/pq`를 import할 수 있는 유닛 셋째 | `core.kernel`, `core.ingest`, `core.secrets`, `adapter.egress` |
| `adapter.kafkasource` | Go | `backend/internal/kafkasource` | 소스로 붙인 메시지 브로커(Kafka)의 어댑터(ADR-0231). 실행(run)이 없는 소스다: 서버가 정의의 `adapter: kafka` 소스마다 소비자 하나를 두고(`Manager`), 컨슈머 그룹으로 토픽을 계속 읽어 메시지(JSON 객체) 하나를 레코드 하나의 변경 이벤트로 바꿔 `Sink`로 스트림 버퍼에 넘긴다(HTTP 입구와 같은 길, ADR-0227). 이벤트 ID는 토픽·파티션·오프셋이고, 그룹의 위치는 버퍼에 저장된 뒤에만 커밋한다. 버퍼가 차면(`FullError`) 읽기를 멈췄다 다시 한다. 연결은 `adapter.egress`의 `BrokerDial`뿐이고(정책 판정, 늘 검증하는 TLS, 정의에 나열한 브로커만), 시크릿은 여는 포트에서만 받아 클라이언트를 만들 때만 쓰며, 오류와 상태에는 코드만 나가고 주소나 브로커의 말이나 시크릿 값은 없다. `net`과 `crypto/tls`를 import하지 않고, 클라이언트 라이브러리 franz-go를 import할 수 있는 유일한 유닛이다 | `core.kernel`, `core.ingest`, `core.secrets`, `adapter.egress` |
| `adapter.xlsx` | Go | `backend/internal/xlsx` | 엑셀(.xlsx) 읽기 어댑터(ADR-0040). 표준 라이브러리의 ZIP과 XML로 워크북 바이트를 시트와 셀과 병합 범위와 숨김 상태의 모델로 읽는다. 압축 해제 크기와 행, 열, 셀 길이, 공유 문자열 수의 안전 한도를 지키고, 옛 .xls와 암호가 걸린 파일과 깨진 파일은 이유를 밝혀 거절한다. 매크로와 외부 링크는 열지 않는다. 테스트가 쓰는 작은 워크북 작성기도 이 유닛에 있다 | `core.kernel`, `core.ingest` |
| `adapter.ingestcheck` | Go | `backend/internal/ingestcheck` | 테스트 전용. 수집 슬라이스의 인수 검사: 생성기의 세계에서 형태가 다른 소스 파일을 만들어 파이프라인으로 인메모리 스토리지에 적재하고 개발용 적재기의 KG와 비교한다. 재수집, 한 행 변경, 사라진 행, 불량 행을 확인한다 | 없음. 테스트 파일만 `core.kernel`, `core.model`, `core.graph`, `core.worldgen`, `core.ingest`, `adapter.memstore`, `adapter.devload`, `adapter.filesource`, `adapter.xlsx` (`test_may_import`) |
| `adapter.pgcheck` | Go | `backend/internal/pgcheck` | 테스트 전용. 새 PostgreSQL 저장의 인수 검사: 지금의 수집과 지금의 질의 엔진을 새 저장과 메모리 저장에서 돌려 같은 그래프 해시와 같은 답(Find의 행, 이웃, 과거 변경 번호의 읽기 포함)을 확인한다 | 없음. 테스트 파일만 `core.kernel`, `core.model`, `core.graph`, `core.worldgen`, `core.ingest`, `core.query`, `adapter.memstore`, `adapter.devload`, `adapter.filesource`, `adapter.pgstore` (`test_may_import`) |
| `adapter.ingestpgcheck` | Go | `backend/internal/ingestpgcheck` | 테스트 전용. 새 수집 흐름의 E2E 테스트(ADR-0086 결정 34, ADR-0131): 합성 세계에서 만든 파일을 새 흐름의 파일 어댑터와 실행기로 PostgreSQL의 KG에 수집해 개발 적재의 KG(문맥 키를 가진 타입까지), 옛 흐름이 준 그래프 해시(고정한 값), 옛 수용 검사의 시나리오와 비교한다 | 없음. 테스트 파일만 `core.kernel`, `core.model`, `core.graph`, `core.worldgen`, `core.ingest`, `core.query`, `adapter.devload`, `adapter.filesource`, `adapter.pgconn`, `adapter.pgstore`, `adapter.pgingest` (`test_may_import`) |
| `adapter.falkorsink` | Go | `backend/internal/falkorsink` | KG의 현재 상태를 FalkorDB 그래프로 복사하는 어댑터(ADR-0172). 진실은 PostgreSQL 하나이고(ADR-0006) 그래프는 사본이라, 복사가 실패해도 KG 적용은 실패하지 않고 다음 실행이 이어서 맞춘다. 최소 RESP 클라이언트(연결, `AUTH`, TLS는 인증서를 언제나 검사, `GRAPH.QUERY`의 파라미터를 Cypher 리터럴로, 시간 제한, 어떤 오류와 로그에도 비밀번호 없음), 객체와 링크를 모델로 노드와 관계로 바꾸는 부분(수량은 `<이름>`과 `<이름>_unit`, 시각은 ISO 8601 글, `open`보다 민감한 속성은 복사하지 않음), `Exporter`(그래프가 없거나 KG가 복원되면 전부, 아니면 마지막으로 적재한 변경 번호 뒤의 변경만 읽어 반영)를 가진다. 쿼리의 이름은 모델의 이름 규칙으로 검사해 백틱으로 감싸고 값은 모두 파라미터다. 소스가 아니라 운영자가 고른 도착지라서 `adapter.egress`를 거치지 않고 자기 연결을 만들되, 링크 로컬·멀티캐스트·지정되지 않은 주소는 거절한다. 데이터베이스를 모른다: 변경 번호는 `core.graph`의 `ExportKeeper`로 받는다. 테스트용 가짜 서버(`Fake`)는 조립부의 테스트도 쓰도록 이 유닛의 제품 코드에 있다 | `core.kernel`, `core.model`, `core.graph`. 테스트 파일만 `adapter.memstore` (`test_may_import`) |
| `adapter.sourcecheck` | Go | `backend/internal/sourcecheck` | 테스트 전용(제품 코드는 패키지 절뿐). 믿을 수 없는 소스와 TLS의 정상 경로의 인수 검사(ADR-0093): 테스트가 고른 바이트를 보내는 루프백의 가짜 PostgreSQL(음수 길이, 짧은 메시지, 모자란 열, 범위 밖의 키 열 번호, 조용한 서버, 큰 행)에서 읽기가 `response_format`이나 시간 초과로 끝나고 고루틴이 남지 않는지, 진짜 테스트 서버 앞의 TLS 종단 프록시로 맞는 CA는 행을 읽고 틀린 CA와 이름 불일치는 `tls_rejected`인지 확인하고, HTTP 어댑터를 공개 API로만 써서 TLS를 쓰는 진짜 서버 둘(API와 토큰 서버, 각자의 인증 기관)에 읽어 호스트마다 인증 기관이 따로이고 토큰 서버의 리디렉션을 따르지 않고 평문 토큰 서버에 정책이 걸리는지 확인한다(`httptls_test.go`, ADR-0105). 소켓을 여는 테스트 파일은 `restricted_stdlib`에 파일 이름으로 적혀 있다 | 없음. 테스트 파일만 `core.kernel`, `core.ingest`, `core.secrets`, `adapter.egress`, `adapter.pgsource`, `adapter.httpsource`, `adapter.kafkasource` (`test_may_import`) |
| `core.worldgen` | Go | `backend/internal/worldgen` | 합성 세계 생성기. 시드와 인자로 표준 모델만 사용한 데이터센터의 정답(JSON Lines), 소스 뷰(CSV, JSON 페이지, 장치 설정, 고정 폭 테이블), 변경 스트림, 분포 프로파일을 스트리밍으로 생성하고, 정답을 등록부로 검증한다. 파일은 `Store`로 받는다(운영체제에 접근하지 않는다) | `core.kernel`, `core.model` |
| `cmd.praxium` | Go | `backend/cmd/praxium` | 시작점. 역할 이름만 주면 커널을 조립하고 한 줄짜리 구조화 로그를 남긴 뒤 종료한다. `local`은 `ingest run`이 PostgreSQL(`-store-dsn-file`)에 만든 KG `main`을 웹 UI와 함께 읽기만 하며 띄운다(ADR-0041, ADR-0139). `api serve`는 서버를 기동하고, `api routes`, `contract`, 클라이언트 명령(`health`, `types`, `catalog`, `kg`, `object`, `query`)과 개발용 `dev load-truth`, 파일 소스 한 번의 수집 `ingest run`(새 흐름: 수집 실행 서비스와 실행기를 PostgreSQL 위에 조립한다. ADR-0139)과 파일을 살펴보는 `ingest inspect`를 가진다. `api serve -mode development`는 기본으로 인메모리 스토리지를 만들고 `-dev-truth`로 세계를 적재한다. `-store postgres -store-dsn-file <파일>`을 주면 PostgreSQL 스토리지를 쓴다(연결 문자열은 파일에서만 읽는다). 운영 모드는 실제 인증기가 없어 거부한다. `-source-ingestion`이면 수집 실행 서비스(`core.ingestsvc`)를 조립해 서버가 듣기 시작한 뒤 남은 실행을 뒤에서 이어받고, 종료할 때 서비스, 실행 기록의 풀, 저장소 순으로 닫는다(ADR-0134). 같은 서비스를 서버의 REST 경로(`httpapi.Config.Ingest`)에도 넘긴다(ADR-0135). 환경 변수와 파일, 리스닝, 종료 신호는 `wiring`으로 묶어 테스트에서 대체한다 | `core.*`, `adapter.*` |
| `web.api` | TypeScript | `apps/web/src/api` | 웹 화면의 API 호출 계층(ADR-0035). 계약(OpenAPI)에서 생성한 타입과 호출 함수(`generated/`, 손으로 고치지 않는다), 요청을 만들고 오류(`problem+json`)를 `ApiError`로 바꾸는 클라이언트, 의존성 없는 생성기(`generator/`) | 없음 |
| `web.data` | TypeScript | `apps/web/src/data` | 조회와 로딩·오류 상태, 커서 페이지네이션, 주소(해시 라우터), 접속 토큰, 오류를 한국어로 바꾸는 말, 표의 열 고르기 | `web.api`, `web.testsupport` |
| `web.ui` | TypeScript | `apps/web/src/ui` | 프락시움 이름의 컴포넌트와 토큰 파일(`tokens.css`, 색은 여기에만 쓴다). Base UI는 여기에서만 import한다. | `web.testsupport` |
| `web.screens` | TypeScript | `apps/web/src/screens` | 웹 화면(접속 설정, KG 선택, 객체 타입, 객체 표, 객체 상세와 이웃). `ui`와 `data`만 쓴다. 테스트 잠금과 요구사항 추적에서 빠진다 | `web.data`, `web.ui` |
| `web.app` | TypeScript | `apps/web/src` | 진입점(`main.tsx`)과 틀(`App.tsx`) | `web.data`, `web.ui`, `web.screens` |
| `web.build` | TypeScript | `apps/web/config` | Vite 설정. 번들을 만든다 | 없음 |
| `web.testsupport` | TypeScript | `apps/web/src/test-support` | 웹 UI 테스트의 렌더와 가짜 API | 없음 |
| `adapter.webui` | Go | `backend/internal/webui` | 빌드한 웹 UI를 `go:embed`로 담는다. 커밋하는 것은 플레이스홀더 페이지뿐이고 실제 빌드 결과는 `scripts/build-with-web.sh`가 복사한다(ADR-0035). 서버(`adapter.http`)는 파일 시스템 값 하나(`Config.UI`)만 받고 이 패키지를 import하지 않는다 | 없음 |
| `core.proposalcheck` | Go | `backend/internal/proposalcheck` | 정의 제안의 판정(ADR-0187). 변경에서 위험 등급 R0~R3을 정하고, 등급이 요구하는 승인과 선언한 의도에 맞대어 보는 시험 실행, 그 캐시와 예산을 다룬다. 소스, 매핑, 조직 속성의 본문을 읽고 아무것도 저장하지 않는다 | `core.kernel`, `core.model`, `core.ingest`, `core.definitions`, `core.lineage`, `core.alert`, `core.duplicates` |
| `core.lineage` | Go | `backend/internal/lineage` | 정의의 계보(ADR-0177). 소스의 컬럼에서 속성과 링크 타입까지 이어지는 그래프, 변경이 닿는 곳, 값이 나온 규칙을 소스와 매핑 문서에서 계산한다. 아무것도 저장하지 않는다 | `core.ingest` |
| `core.consumers` | Go | `backend/internal/consumers` | 누가 무엇을 읽는지의 이력(ADR-0201). 타입, 속성, 저장한 질의를 호출자마다 얼마나 쓰는지를 감사 기록의 읽기 줄에서 모으고, 변경이 닿는 곳과 아무도 읽지 않는 것을 알려 준다. 기록은 `core.access`의 포트로 읽고 아무것도 저장하지 않는다 | `core.kernel`, `core.model`, `core.access`. 테스트 파일만 `adapter.pgschema` (`test_may_import`) |
| `core.observe` | Go | `backend/internal/observe` | 데이터 관측성(ADR-0203). 실행이 주는 신호, 소스·데이터셋·피드·타입의 헬스, 점마다 스냅샷에서 잰 KG의 품질, 정의 항목인 목표와 그 판정, 호출자가 보는 범위를 다룬다. 행은 자기 `Store` 포트로 둔다(메모리 구현이 여기에 있다). 소스의 값은 갖지 않는다 | `core.kernel`, `core.model`, `core.graph`, `core.ingest`, `core.lineage`. 테스트 파일만 `adapter.memstore`, `adapter.devload`, `core.worldgen` (`test_may_import`) |
| `adapter.pgobserve` | Go | `backend/internal/pgobserve` | `core.observe`의 `Store`를 PostgreSQL로 구현한다(ADR-0203). 지표 점, 자원의 헬스와 그 변화, 목표의 판정을 둔다. 포트를 구현할 뿐이며 시험은 메모리 구현과 같은 검사를 실제 서버에서 돌린다 | `core.kernel`, `core.observe`, `adapter.pgconn` |
| `core.alert` | Go | `backend/internal/alert` | 데이터 관측성의 알림(ADR-0216). 닫힌 종류의 규칙, 무엇이 잘못됐는지를 뿌리 원인으로 묶은 이슈와 되풀이 번호, 이슈의 상태(열림, 해결, 확인, 침묵), 경로 주인에게 넘기는 `Sender` 포트, 하트비트를 다룬다. 네트워크, 계정, 데이터베이스를 모르고 소스의 값을 갖지 않는다 | `core.kernel`, `core.observe` |
| `adapter.pgalert` | Go | `backend/internal/pgalert` | `core.alert`의 `Store`를 PostgreSQL로 구현한다(ADR-0216). 커서, 이슈와 발생과 구성원, 침묵, 넘기기, 하트비트를 둔다. 포트를 구현할 뿐이며 시험은 메모리 구현과 같은 검사를 실제 서버에서 돌린다 | `core.kernel`, `core.alert`, `adapter.pgconn`. 테스트 파일만 `core.observe` (`test_may_import`) |

TypeScript의 `core.kernel`과 Go의 `core.kernel`은 이름만 같고 다른 단위다. 구조 계약에서 Go 단위는 `go:` 절에 따로 적는다.

TypeScript `core.kernel`은 화면 쪽의 공통 기반 코드다. 한국어 조사와 시간 표기는 화면(`apps/web/src/data/korean.ts`)으로 옮겼다(ADR-0069). 새 코드는 이것에 의존하지 않는다. 백엔드는 자기 공통 기반 코드를 Go로 따로 가진다(ADR-0006).

## 규칙

아래 첫 목록은 TypeScript 코드(`core.kernel`과 하네스)에 대한 사실이다. 백엔드는 Go로 만들며, 그 규칙은 이 절의 "Go 백엔드의 규칙"과 아래 "정해진 구조"에 적는다(ADR-0006, ADR-0019).

- 다른 단위는 그 단위의 `index.ts`로만 접근한다. 코어의 단위는 `@praxium/core/<단위>` 별칭으로 부른다.
- 코어는 Node를 모른다. 파일, 네트워크, 프로세스는 코어 밖(서버의 어댑터)에 두고, 코어는 포트(인터페이스)만 안다.
- 시계와 난수는 `kernel`의 `Clock`과 `Rng`를 주입받는다. 제품 코드에서 직접 읽을 수 있는 곳은 `kernel`의 한 파일(`packages/core/src/kernel/entropy.ts`)뿐이다(REQ-001, `ARCH052`). 화면(`apps/web`)에서는 멱등 키를 만드는 `apps/web/src/data/idempotency.ts` 한 파일이 브라우저의 난수를 읽는다(ADR-0072). 나머지는 키를 만드는 함수를 받는다. 하네스는 제품 코드가 아니라서 이 규칙에서 빠진다.
- 외부 패키지는 구조 계약의 `third_party`에 적힌 단위에서만 사용한다. 새 패키지는 결정 기록이 있어야 들어온다.
- 파일 500줄, 함수 80줄, 복잡도 12, 매개변수 6개가 한도다(`DEBT*`).

## Go 백엔드의 규칙 (ADR-0019)

Go 코드는 `backend/` 한 모듈에 있다. 단위는 `internal/<단위>` 패키지 하나이고, 시작점은 `cmd/praxium` 하나다. 구조 검사가 읽는 계약은 `harness/config/architecture.yaml`의 `go:` 절이다.

- 단위는 폴더 하나의 패키지이고, 다른 단위는 그 패키지의 루트로만 접근한다. 단위 안으로 들어가는 import는 `GOARCH011`, 허용되지 않은 방향의 import는 `GOARCH010`이다. 단위 사이의 순환은 `GOARCH030`이다.
- 단위마다 패키지 설명(`// Package <이름> ...`)이 있어야 한다(`GOARCH041`). 어느 단위에도 속하지 않은 Go 파일은 `GOARCH001`이다.
- 시계, 난수, 환경 변수는 지정된 파일(`backend/internal/kernel/entropy.go`)에서만 읽는다(`time.Now`, `time.Since`, `time.Until`, `os.Getenv`, `os.LookupEnv`, `os.Environ`, `math/rand`, `crypto/rand`). 나머지는 `kernel.Clock`과 `kernel.Rng`를 주입받는다(`GOARCH052`, REQ-001). 테스트 파일도 같다.
- 코어는 운영체제와 네트워크를 모른다. `os`, `net/http` 같은 패키지는 구조 계약의 `restricted_stdlib`에 적힌 단위만 import한다(`GOARCH021`). 항목이 `.go`로 끝나면 단위가 아니라 그 파일 하나다: `core.kernel`에서 `os`를 import할 수 있는 곳은 환경 변수를 읽는 `entropy.go` 한 파일이다(ADR-0024가 진입점을 그 파일로 정했고, ADR-0028이 단위 전체에서 파일 하나로 좁혔다). 프로세스를 종료하는 `os.Exit`와 `log.Fatal*`은 시작점에서만 쓴다(`GOARCH050`). `func init`, 점 import, 시작점 밖의 빈 import는 쓰지 않는다(`GOARCH053`, `GOARCH051`).
- 단위가 import할 수 있는 단위는 두 목록으로 적는다. `may_import`는 제품 코드와 테스트 파일이 함께 쓰고, `test_may_import`는 `_test.go` 파일만 추가로 쓴다. 제품 코드가 테스트 전용 목록의 단위를 import하면 `GOARCH010`이고, 두 목록에 같은 이름이 있으면 `GOARCH005`다. 적합성 테스트 단위(`adapter.graphcheck`)가 기준 구현(`adapter.memstore`)을 import하는 것은 테스트 파일에서만 허용된다(ADR-0028).
- import 경로는 보이는 그대로 적는다. `"o\x73"` 같은 이스케이프나 경로에 쓰지 않는 문자는 `GOARCH054`다. 테스트 파일에는 빌드 제약(`//go:build`, `// +build`, `_linux_test.go` 같은 OS·아키텍처 접미사)을 달 수 없다: 일부 환경에서만 실행되는 테스트는 잠금과 추적의 대상이지만 실제로는 실행되지 않기 때문이다(`GOARCH055`). 컴파일된 실행 파일과 테스트 바이너리는 커밋하지 않으며 `.gitignore`가 차단한다(`GOARCH056`).
- 테스트가 의존하는 비테스트 코드(적합성 테스트의 사례 목록, `graph`의 테스트용 `Fixture`와 `ScratchStore`)는 구조 계약의 `go.locked_support`에 적는다. 그 코드는 그것을 호출하는 테스트의 지문에 포함되므로, 사례를 삭제하거나 단언을 약화하면 그 테스트의 잠금이 깨진다(`TLOCK001`).
- 외부 모듈은 구조 계약의 `go.third_party`에 적힌 단위에서만 사용한다(`GOARCH020`). 모듈을 추가하는 변경은 결정 기록과 아래 표를 함께 수정한다(`GODEP*`).
- 파일 500줄, 함수 80줄, 복잡도 12, 매개변수 6개가 한도다. 복잡도는 `if`, `for`, `case`, `&&`, `||`의 개수를 센 값이다(`GODEBT020`~`GODEBT023`).
- `//nolint`, `//lint:ignore`, `//go:build ignore`, 건너뛴 테스트(`t.Skip`)는 이유와 `TD-NNNN` 또는 `ADR-NNNN`이 있어야 한다(`GOIGN*`).
- 단위의 코드가 있으면 테스트가 있어야 하고(`GOTEST002`), `gofmt`와 `go vet`이 깨끗해야 하고(`GOTOOL001`, `GOTOOL002`), 테스트는 단위마다 문장 커버리지 하한을 지킨다(`GOCOV001`, `GOCOV002`). 하한은 `harness/config/coverage-floor.json`의 `go:<단위>` 항목이다.
- Go가 설치돼 있어야 한다. 없으면 `GOTOOL000`이다.

## 정해진 구조 (ADR-0006). 코드가 생길 때 구조 계약에 등록한다

원칙은 "하나만 쓴다"가 아니라 "용도에 맞는 것을 쓴다"이고, 지킬 것은 **단일 진실 공급원은 하나**와 **의미의 구현은 하나**다. 백엔드의 중심(정의, 실행기, API)은 Go, 구조 검사는 TypeScript다. 백엔드는 Go이고 화면(`apps/web`)은 같은 리포지토리에서 TypeScript로 만든다(ADR-0016, ADR-0069). 질의 엔진도 Go로 직접 만든다(기존 그래프 엔진은 쓰지 않는다. ADR-0006, ADR-0010). 수집 엔벨로프의 클라이언트 라이브러리는 여러 언어(우선 Go, Python, TypeScript)로 제공한다. 이 절은 정해진 방향이다. 지금 코드가 있는 것은 `core.kernel`, `core.model`, `core.worldgen`(합성 세계 생성기, ADR-0021), `core.graph`, `adapter.memstore`, `adapter.graphcheck`(ADR-0025), `core.query`(ADR-0026), `core.contract`, 시작점이다. 나머지 단위는 코드가 생기는 변경에서 `harness/config/architecture.yaml`에 등록하고, 폴더 위치도 구현하는 변경에서 정한다. Go용 구조 검사는 ADR-0019가 만들었다.

### 백엔드(Go)의 단위 방향

```
core.kernel
  └─ core.model        타입 등록부, 링크 의미, 근거 등급, 식별 키(속성, 문맥, 집합), 표준 모델
       ├─ core.worldgen     합성 세계 생성기: 정답, 소스 뷰, 변경 스트림, 분포 프로파일 (kernel과 model만 import한다)
       ├─ core.definitions  정의의 저장, 브랜치, 제안, 병합
       ├─ core.ingest       소스 설정, 프리셋, 원본 레코드, 정제, 매핑, 식별, 링크 정의 (어댑터 포트)
       ├─ core.graph        KG 버전, 후보와 차이, 적용과 안전장치 (스토리지 포트)
       │    └─ core.query       사전 정의 질의와 기준 구현 (엔진 포트, 프로젝션 형식)
       ├─ core.observe      품질, 헬스 상태, 목표, 알림
       ├─ core.competency   역량 질문과 충족률
       └─ core.schedule     동기화 실행과 일정
core.access     SSO와 권한 부여, 감사 (kernel과 model만 import한다. 다른 단위가 이것을 import한다)
core.contract   외부에 공개하는 계약: HTTP 경로와 스키마, MCP 툴의 스키마, 파일 형식(프로젝션, 수집 엔벨로프, 정의 내보내기)
바깥 층
  ├─ 어댑터들   프로토콜 어댑터, PostgreSQL 스토리지, 시크릿 제공자, 로그인, 질의 엔진, 알림
  ├─ HTTP, MCP  계약을 서버로 제공하는 층
  └─ 시작점     조립. 역할 4종(API, 워커, 질의 엔진, 수집기) 가운데 하나를 골라 기동한다
```

- 화살표는 "import할 수 있다"가 아니라 "위 단위가 아래 단위를 import한다"는 뜻이다. 아래 단위는 위 단위에 의존하지 않는다.

### 화면은 이 리포지토리에서 만들고 교체하기 쉽게 지킨다 (ADR-0016, ADR-0069)

- 화면은 `apps/web`의 `web.*` 단위들이고 계약(OpenAPI)으로만 백엔드와 통신한다. 계약에서 클라이언트를 생성해 쓰고 백엔드의 코드를 import하지 않는다.
- 계약은 이 리포지토리가 소유하고 개방형 형식(OpenAPI, JSON Schema)으로 공개한다. 서버가 계약에 맞는지, 호환성을 깨는 변경이 없는지를 이 리포지토리의 검사가 확인한다.
- 이 리포지토리가 제공하는 것: 실행 파일(역할 4종), REST API의 계약, MCP 서버, 수집 엔벨로프의 클라이언트 라이브러리, CLI. CLI는 API를 그대로 호출해서 화면 없이도 모든 기능을 테스트하고 운영할 수 있게 한다.
- 화면의 코드는 `apps/web`에 둔다(React와 Vite의 정적 단일 페이지 앱. ADR-0035가 ADR-0016의 9번을 고쳤고 ADR-0069가 임시라는 성격을 없앴다). 화면만 다시 만들기 쉽게 지킨다: 공개된 `/v1`만 호출하고 화면 전용 경로는 없다. 빌드 결과는 `adapter.webui`로 실행 파일에 담겨 `praxium api serve`가 `/v1` 밖에서 낸다(`-web=false`면 API만 낸다). 백엔드는 `apps/web` 없이 빌드되고 테스트된다(플레이스홀더만 커밋. `WEB030`~`WEB032`). 화면 계층은 위로만 의존하고 Base UI는 `web.ui`에서만 import한다(`ARCH020`). 색 리터럴은 토큰 파일 밖에서 실패하고(`WEB020`, `WEB021`), 생성한 API 코드가 계약과 다르면 실패한다(`WEB010`~`WEB013`). 지금의 화면은 기능을 확인하는 수준이고 UX·UI 설계는 클로즈드 베타에서 한다.

### 클린 아키텍처의 원칙 (Go의 관례로)

- 단위는 패키지 하나다. 다른 단위는 그 패키지의 공개 인터페이스로만 접근한다.
- 무엇을 import해도 되는지와 어떤 외부 모듈을 사용하는지는 단위마다 구조 계약에 적고, 검사가 강제한다.
- 포트(인터페이스)는 사용하는 쪽 코어 단위에 둔다. 어댑터는 바깥 층에 둔다. 소스에 접속하는 어댑터의 포트에는 쓰기 메서드가 없다(ADR-0008).
- 조립은 시작점 한 곳에서만 한다. 어댑터의 구체 객체를 생성하는 곳도 거기뿐이다.
- 코어는 운영체제와 네트워크를 모른다. 시계와 난수는 주입받고, 직접 읽는 곳은 공통 기반 코드의 한 곳뿐이다(REQ-001).
- 순환 의존을 두지 않고, 같은 층의 형제 단위끼리 직접 import하지 않는다. 어댑터는 서로 다른 기술의 어댑터를 import하지 않는다. 다만 PostgreSQL 어댑터들은 포트를 구현하지 않는 공용 부품(`adapter.pgconn`, `adapter.pgschema`)만 import할 수 있고, 구조 계약의 `may_import`에 적힌 것만이다(ADR-0083).
- 새 외부 모듈은 결정 기록이 있어야 들어온다.
- 프락시움은 현실 시스템에 읽기만 하고 실제 툴을 호출하는 코드는 어느 층에도 없다. 앞으로도 두지 않는다. 업무를 프로세스로 정의해 위임하는 일(E2E 프로세스 관리)과 MCP 게이트웨이는 다른 제품의 일이다(ADR-0141).

### 역할 4종

실행 파일 하나가 역할을 선택해 기동한다. 개발과 알파에서는 한 프로세스에 함께 기동할 수 있다.

| 역할 | 하는 일 | 복수 인스턴스 |
|---|---|---|
| API | 계약의 경로와 MCP. 상태를 보유하지 않는다 | 가능 |
| 워커 | 수집부터 적용까지와 일정. 소스별 동시 실행 상한을 지킨다 | 가능 |
| 질의 엔진 | 프로젝션을 메모리에 올려 경로를 응답한다. 프로젝션 파일과 변경 시퀀스만 읽는다 | 가능 |
| 수집기 | 워커의 수집 역할을 소스가 있는 망에 별도로 기동한 것 | 망마다 |

"복수 인스턴스"는 설계의 방향이고 지금의 약속이 아니다. 클로즈드 베타는 서버 한 대만 지원하고 PostgreSQL 저장소의 두 번째 서버는 시작하지 못한다. 서버 메모리에만 있는 상태가 아직 있어서다(ADR-0212).

질의 엔진은 Go로 직접 만들고, 프로젝션 파일과 변경 시퀀스가 엔진의 경계다.

### 스토리지 구성

- 정본은 PostgreSQL에 둔다. 나머지는 거기서 파생한 것이고 다시 만들 수 있다.
- 내부 변경 로그는 포트 뒤에 어댑터 둘(PostgreSQL, 메시지 로그 스토리지)을 모두 정식으로 둔다.
- 오래된 데이터는 개방형 형식의 파일로 오브젝트 스토리지에 아카이브할 수 있다. 분석용 스토리지는 파생한 것이다.
- 스트림 처리 엔진으로 실행기를 대체하지 않는다. 의미의 구현이 둘이 되어 결정성을 잃기 때문이다.
- 어느 제품을 쓸지는 구현하는 변경의 결정 기록에서 정한다.
- **예정(ADR-0080)**: 저장은 PostgreSQL 하나이고(타입마다 테이블, 질의 스키마, 질의 실행기) 메모리와 파일 저장소, 스냅샷을 훑는 질의 엔진을 걷어낸다. 구현이 따라올 때까지 위의 단위는 그대로 있다. **예정(ADR-0081)**: 장애 조치는 검증된 도구가 하고 제품은 연결의 규칙과 본보기 구성과 점검 명령을 준다.

### KG는 여럿이고 정의의 메인 브랜치는 하나다 (ADR-0009)
KG는 계약의 자원이다(`/v1/kgs/{kg}/...`). 운영 KG(`main`), 후보 KG, 테스트 KG, 시스템 KG가 있고, 정의의 메인 브랜치는 배포에 하나다. KG는 그 메인 브랜치의 어느 정의 세트를 사용하는지 가리킨다(`applied_set_no`). 질의는 KG 하나 안에서만 실행된다. KG 분할은 쓰기 한계를 해소하는 수단이 아니며, 서로 의존하지 않는 자산 그룹만 다른 KG가 된다. 한 KG에 수천만 개를 담고 설계 여유는 수억 개까지다.

## 의존성 표 (ADR-0006, REQ-239)
라이브러리를 추가하는 변경은 이 표를 함께 수정한다. 허용 라이선스만 도입한다.

| 구분 | 무엇 | 없을 때 |
|---|---|---|
| 배포의 필수 | PostgreSQL | 없으면 기동하지 않는다 |
| 배포의 필수 | OIDC 제공자(사내 SSO) | 로그인이 없다. 서비스 계정만 쓴다 |
| 배포의 필수 | 마스터 키 보관소(키 관리 서비스, 하드웨어 보안 모듈, 또는 배포가 주는 키 파일) | 제품에 내장된 시크릿 스토리지를 쓰지 못한다 |
| 선택 | 메시지 로그 스토리지(Kafka 규약. 조직이 이미 운영하는 것) | PostgreSQL 어댑터를 쓴다 |
| 선택 | 외부 시크릿 스토리지 | 제품에 내장된 엔벨로프 암호화 스토리지를 쓴다 |
| 선택 | 파일 보관(S3 규약) | 보존 기한 안에서 PostgreSQL에 둔다 |
| 선택 | 개방형 형식으로 관측 데이터를 수신하는 곳 | 제품 안의 신호와 `diagnose`만 쓴다 |
| 도입하는 라이브러리 | 질의 엔진의 핵심과 파서는 표준 라이브러리로 직접 구현한다. 도입한 Go 모듈은 아래 표에 있다(PostgreSQL 드라이버 하나) | |
| 도입하는 라이브러리 | YAML 파싱(구현하는 변경이 정한다. 사용하는 부분집합을 직접 파싱하거나 허용 라이선스의 라이브러리 하나) | 부분집합을 직접 파싱한다 |

기존 그래프 엔진은 도입하지 않는다(허용 라이선스, 메모리 상주, 증분 갱신, 과거 버전, 제품의 의미 체계를 함께 충족하는 것이 없다. ADR-0006).

### 도입한 웹 UI 패키지 (REQ-277, ADR-0035)

`apps/web/package.json`의 의존성은 허용 목록(`harness/config/web.yaml`)에 있어야 하고(`WEB001`), 실행 파일에 들어가는 것은 라이선스 허용 목록(`harness/config/licenses.yaml`)에 있어야 한다. 전이 의존은 `pnpm-lock.yaml`에서 끝까지 센 수다.

| 패키지 | 버전 | 라이선스 | 전이 의존 | 이유 | 쓰는 단위 |
|---|---|---|---|---|---|
| `react` | 19.3.1 | MIT | 0 | 화면을 선언적으로 그린다. 직접 만들면 갱신과 포커스 관리를 다시 짜야 한다 | `web.ui`, `web.data`, `web.screens`, `web.app` |
| `react-dom` | 19.3.1 | MIT | 2 | React를 브라우저에 그린다 | `web.app` |
| `@base-ui/react` | 1.9.0 | MIT | 13 | 대화상자, 탭, 선택 상자의 키보드 조작과 접근성 동작. 스타일이 없는 부품이라 토큰만으로 꾸민다 | `web.ui` |
| `tailwindcss`, `@tailwindcss/vite` | 4.3.5 | MIT | 0, 108 | 토큰 하나를 스타일의 전부로 만들고 쓰지 않는 스타일을 뺀다(개발용) | `web.build` |
| `vite` | 7.3.8 | MIT | 83 | 정적 번들을 만든다. 테스트 도구(`vitest`)가 이미 쓰는 같은 버전이다(개발용) | `web.build` |
| `happy-dom` | 21.0.4 | MIT | 8 | 훅과 컴포넌트 테스트용 DOM(개발용) | 테스트 파일 |
| `@types/react`, `@types/react-dom` | 19.3.0 | MIT | 1, 2 | 타입 검사(개발용) | 없음 |

### 도입한 Go 모듈 (REQ-239, ADR-0019)

`backend/go.mod`의 `require`는 간접 의존까지 모두 아래 표에 항목마다 한 행씩 있어야 한다. 라이선스는 허용 목록(`harness/config/licenses.yaml`)에 있어야 하고, 직접 구현하지 않는 이유가 적혀 있어야 한다. 이 표와 `go.mod`가 다르면 `GODEP010`, `GODEP011`, `GODEP012`가 실패한다. `replace`와 `exclude`는 쓰지 않는다(`GODEP020`).

| 모듈 | 라이선스 | 이유 | 쓰는 단위 |
|---|---|---|---|
| `github.com/lib/pq` | MIT | PostgreSQL의 와이어 프로토콜과 인증(SCRAM-SHA-256 등)을 직접 구현하면 오래 안전하게 유지하기 어렵다. 순수 Go이고 다른 모듈에 의존하지 않는다(전이 의존 없음, ADR-0032) | `adapter.pgconn`, `adapter.pgstore`, `adapter.pgsource` |
| `github.com/twmb/franz-go` | BSD-3-Clause | Kafka의 와이어 프로토콜, 컨슈머 그룹의 재분배, SASL(PLAIN, SCRAM)을 직접 구현하면 오래 안전하게 유지하기 어렵다. 순수 Go이고 cgo가 없으며 의존이 적다. 테스트용 브로커(`pkg/kfake`)가 있어 실제 Kafka 없이 시험한다(ADR-0231) | `adapter.kafkasource`, `adapter.sourcecheck` |
| `github.com/twmb/franz-go/pkg/kmsg` | BSD-3-Clause | franz-go가 쓰는 Kafka 메시지 타입. 소비자가 파티션의 끝 오프셋을 물을 때 요청을 직접 만든다(ADR-0231) | `adapter.kafkasource` |
| `github.com/twmb/franz-go/pkg/kfake` | BSD-3-Clause | 테스트에서만 쓰는 가짜 Kafka 브로커(TLS, SASL, 컨슈머 그룹을 말한다). `_test` 파일에서만 import하므로 제품 바이너리에 들어가지 않는다(ADR-0231) | `adapter.sourcecheck`(테스트) |
| `github.com/klauspost/compress` | Apache-2.0 AND BSD-3-Clause AND MIT | franz-go의 하위 의존성. 메시지의 압축(gzip, snappy, zstd)을 푼다 | `adapter.kafkasource` |
| `github.com/pierrec/lz4/v4` | BSD-3-Clause | franz-go의 하위 의존성. lz4로 압축한 메시지를 푼다 | `adapter.kafkasource` |
