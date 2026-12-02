---
title: ADR-0133 PostgreSQL 서버의 정의와 시크릿 읽기 — 잠금 없는 데이터 폴더, 실행마다의 시크릿, 계획 묶음, 소스 읽기기와 연결 정책의 조립
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/srkflags_test.go
  - backend/cmd/praxium/srkrun_test.go
  - backend/cmd/praxium/srkegress_test.go
  - backend/cmd/praxium/srkmore_test.go
  - backend/cmd/praxium/srkpg_test.go
  - backend/internal/pgconn/endpoints_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0034-built-in-file-store-for-the-first-run.md
  - docs/design-docs/adr/0053-org-properties-command-line-and-start-wiring.md
  - docs/design-docs/adr/0076-secret-store-assembly-key-file-and-command-line.md
  - docs/design-docs/adr/0091-egress-defence-in-one-unit-adapter-egress.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/source-editing.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
amends_tests:
  - go:backend/cmd/praxium::TestTheFileStoreFlagsAreChecked
  - go:backend/cmd/praxium::TestOnlyTheFileStoreReadsDefinitions
test_change_reason: 설계 책임자 결정 D2로 -store-data-dir이 -store postgres에서도 정의와 시크릿의 폴더로 허용되고 PostgreSQL 서버도 그 폴더의 조직 속성을 읽게 되어, 그 폴더를 거절하던 사례와 PostgreSQL 서버는 정의를 읽지 않는다는 단언이 요구사항과 반대가 되었다. 사례는 그대로 실패를 단언하되 다음 검사(연결 문자열 파일이 없음)의 문장을 보고, 정의를 읽는 폴더의 단언은 PostgreSQL을 폴더로 바꾸고 폴더 없는 PostgreSQL 서버는 읽지 않는다는 단언을 더했다(이름도 맞게 바꿨다).
amends:
  - adr: "0034"
    what: 결정 11의 -store-data-dir은 -store file에만 쓸 수 있다는 부분 — -store postgres에서도 정의와 시크릿의 폴더로 받는다
  - adr: "0053"
    what: 결정 3과 결과의 PostgreSQL 스토어의 서버는 표준 모델만 쓴다는 부분 — 데이터 폴더를 주면 그 조직 속성을 읽는다
  - adr: "0076"
    what: 결정 1의 열기 방식 넷과 결정 9의 api serve가 뜰 때 저장소를 여는 일 — 다섯째 방식(실행용, 잠금 없음, 키 필요, 읽기 전용)으로 실행마다 연다
  - adr: "0091"
    what: 남는 위험 2·12·13과 뒤로 미룬 일의 조립부 — Self를 듣는 주소와 서버 자신의 PostgreSQL로 채우고 플래그 둘을 조립한다
decision_hash: 08bb65a91dbeaae6
amended_by:
  - adr: "0134"
    what: 결정 6의 조립한 것이 테스트 자리로만 나간다는 부분 — 수집 실행 서비스가 받는다
  - adr: "0142"
    what: 결정 1의 바꾼 조직 속성은 다시 시작해야 보인다는 것과 결정 3의 실행이 머리를 따로 읽는다는 것(서버가 든 정의 세트를 쓴다)
---
# ADR-0133 PostgreSQL 서버의 정의와 시크릿 읽기

## 맥락

[ADR-0132](0132-import-of-definitions-key-generation-and-a-named-key-link.md)로 소스·매핑 정의를 정의 저장소에 넣는 명령(`ingest import`)과 마스터 키만 만드는 명령(`secret keygen`)이 생겼다. 그 정의와 시크릿을 서버가 읽는 처리 경로는 없었다.

- `-store-data-dir`은 `-store file`에만 쓸 수 있었고([ADR-0034](0034-built-in-file-store-for-the-first-run.md) 결정 11), PostgreSQL 서버는 조직 속성도 읽지 않았다([ADR-0053](0053-org-properties-command-line-and-start-wiring.md) 결정 3).
- 시크릿 저장소의 열기 방식은 읽기, 삭제, 바꾸기, 넣기 넷이고 바꾸는 셋은 폴더의 잠금을 잡는다([ADR-0076](0076-secret-store-assembly-key-file-and-command-line.md) 결정 1). 서버가 잠금을 잡으면 서버가 도는 동안 `secret put`을 할 수 없다.
- HTTP와 PostgreSQL 어댑터를 부르는 제품 코드가 없고, 연결 정책(`egress.Policy`)을 채우는 조립부와 플래그도 없다([ADR-0091](0091-egress-defence-in-one-unit-adapter-egress.md) 남는 위험 12·13).
- 새 흐름의 실행 기록(`adapter.pgingest`)을 여는 제품 코드가 없다. KG 저장소(`pgstore`)는 풀을 내주지 않는다.

설계 책임자의 결정: 정의와 시크릿의 쓰기는 명령줄만, 서버는 읽기만 한다(D1). `-store-data-dir`을 PostgreSQL에서도 받고 뜻을 넓힌다(D2). 계산의 계획 묶음은 KG의 모든 소스·매핑이다(D3). 서버에서 파일 소스는 분명한 오류(D12). PostgreSQL 접속 도우미는 먼저 병합되는 쪽이 만든다(D13). 서버 자신의 PostgreSQL은 기본으로 거절한다(D14). 나눔에서 이 변경은 I-8b이고 실행의 서비스(I-8c)와 REST(I-8d)는 뒤다. 계약과 스키마는 바뀌지 않는다.

## 결정

1. **PostgreSQL 서버의 데이터 폴더(D2).** `-store postgres`에서 `-store-data-dir`은 "정의와 시크릿의 데이터 폴더"다. 서버는 이 폴더를 잠그지도 만들지도 바꾸지도 않는다. 폴더가 없으면 시작을 거절하고(폴더는 `ingest import`, `secret put`, `model apply`가 만든다) 메모리 스토어에 준 폴더는 거절한다. `modelFolder`는 PostgreSQL 서버에도 그 폴더를 주어 시작할 때 조직 속성을 잠금 없이 읽는다(바꾼 것은 다시 시작해야 보인다는 REQ-373은 그대로). `-store file`의 동작(폴더가 KG를 담고, 잠그고, 없으면 만든다)은 그대로다.
2. **시크릿의 다섯째 열기 방식 `secretServe`.** 잠금 없음, 쓰지 않는 디스크(중단된 쓰기의 임시 파일도 지우지 않음), 키는 있어야 하고 만들지 않음. 키는 `-secrets-key-file`로 명시한 파일이고 ADR-0132의 링크 하나 규칙과 데이터 폴더 밖, `mode & 0077` 기준이 그대로다. `secrets.json`은 열 때 읽으므로 **실행마다 새로 연다**: 서버를 다시 시작하지 않아도 다음 실행이 새로 넣거나 바꾼 시크릿을 쓰고, 이미 시작한 실행은 시작할 때의 것을 쓴다. 시크릿의 열기 포트(`Opener`)를 받는 곳과 이 방식을 이름으로 쓰는 곳은 조립 파일 하나(`sourcerun.go`)뿐이고 구조 테스트가 소스를 읽어 지킨다.
3. **실행의 계획 묶음(D3).** 실행이 시작할 때 정의 저장소의 머리를 잠금 없이 읽고 그 모든 소스와 매핑을 `CompileSet`으로 함께 컴파일한다(정의 저장소가 아직 KG별로 나뉘지 않으므로 저장소 전체가 그 KG의 묶음이다). 결과는 계획들, 소스들, 컴파일에 쓴 레지스트리(조직 속성 포함), 정의 세트의 번호와 해시(`kernel.Hash`, D11의 비교용)다. I-7b의 실행기가 아직 main에 없으므로 `CompileSet`의 결과를 그대로 두고 I-8c가 잇는다.
4. **소스 읽기기 공장.** 어댑터 `http`는 `httpsource.New`(연결은 `ViaDialer`), `postgres`는 `pgsource.New`, `file`은 코드 `ingest_source_not_on_server`와 "`praxium ingest run`으로 읽으라"는 문장으로 거절한다(D12). 읽기기는 **실행 하나에 소스마다 하나**다: 같은 실행에서 다시 달라면 같은 것을 주고 다음 실행은 새로 만든다. HTTP 읽기기가 실행 전체의 한도(요청 수, 시간)를 쥐기 때문이다([ADR-0111](0111-http-source-child-datasets-values-of-a-parent-in-the-request.md)). 시크릿으로 접속하는 소스는 읽기기를 만들 때 마스터 키를 먼저 읽어 본다: 없거나 시크릿을 암호화한 키가 아니면 그 실행이 설정 실패이고 문장에는 키 파일 경로나 두 키 id뿐이다. 시크릿의 범위와 허용 주소는 열 때 코어의 `authorize` 한 곳이 본다(값은 오류에도 소스에도 가지 않는다).
5. **연결 정책의 조립(ADR-0091 결정 13).** 실행마다 다이얼러를 새로 만든다.
   - `Self`: 서버가 **실제로 듣는** 주소와 포트(`ln.Addr()`, 남는 위험 12), 그리고 서버 자신의 PostgreSQL(D14). 쓰기와 읽기 연결 문자열이 가리키는 모든 서버를 드라이버의 파서로 읽고(`pgconn.Endpoints`), 소켓·`localhost`·루프백 주소는 이 기계의 모든 주소를 뜻하는 지정되지 않은 주소에 그 포트로, IP 주소는 그 주소와 포트로, 이름은 실행마다 풀어 나온 주소와 포트로 넣는다. 이름이 풀리지 않으면 데이터베이스를 열어 둔 채 실행하지 않도록 그 실행을 일시 실패(`transient`, 코드 `ingest_own_database_unresolved`)로 시작하지 않는다.
   - **`Deny`가 아니라 `Self`인 이유.** 처음 계획은 "`Deny`에 서버 자신의 PostgreSQL 호스트와 포트"였지만 `Deny`는 포트가 없는 IP 범위다. 호스트 전체를 막으면 데이터베이스가 소켓이나 루프백에 있을 때 루프백의 모든 소스가 막히고, 소켓 연결 문자열에서는 TCP로 같은 서버에 닿는 경로를 막지 못한다. `Self`는 주소와 포트를 함께 보고 다른 모든 목록보다 앞서므로(어느 허용 목록도 열지 못한다) 결정 D14를 포트까지 정확히 지킨다. 같은 주소의 다른 포트는 막지 않는다. 거절의 자세한 이유(`Detail`, 운영자의 로그에만 쓴다)는 "this server's own API"로 나온다.
   - `Deny`: 운영자의 `-source-deny-ranges`. `PlaintextRanges`: `-source-plaintext-ranges`. 둘 다 `egress.ParseRanges`로 읽는다(이름은 받지 않고, 호스트 비트가 있는 범위는 거절). 이름은 [정의의 쓰기](../source-editing.md) 5.3의 예정 이름 그대로다. 평문의 기본은 루프백뿐이고 늘 막는 범위는 어느 목록으로도 열리지 않는다(ADR-0091의 규칙 그대로).
6. **켜는 플래그 `-source-ingestion`.** 모든 모드에서 기본 꺼짐이다(운영 모드 꺼짐은 결정대로. 개발 모드와 `local`의 켜짐은 PostgreSQL 저장소가 필요해 그 서버들이 PostgreSQL로 뜰 때 정한다, REQ-444는 일부 구현). 꺼져 있으면 1~5의 어느 것도 조립하지 않는다(시크릿 파일도 연결 문자열도 소스를 위해 읽지 않는다). 그 플래그들(`-secrets-key-file`, `-source-plaintext-ranges`, `-source-deny-ranges`)만 주면 거절한다. 켜면 `-store postgres`(실행 기록이 PostgreSQL에 있다), `-store-data-dir`, `-secrets-key-file`이 있어야 하고 범위가 읽혀야 시작한다. 조립은 주소를 잡은 뒤 한 번 하고(`startSources`), 조립한 것(`sourceKit`)은 지금은 테스트가 받는 자리(`wiring.sourcesReady`)로만 나간다. I-8c의 서비스가 이것을 받는다.
7. **PostgreSQL 접속 도우미(D13).** `pgLink`(연결 문자열 파일 둘, 풀 크기, 운영 모드의 TLS 규칙)를 KG 저장소의 열기와 수집 실행 기록의 열기(`openIngestStore` → `pgingest.Store`)가 함께 쓴다. 실행 기록은 자기 풀을 열되 같은 연결 문자열, 같은 풀 규칙(크기, 새 연결 한도, 버전 관문, 마이그레이션, 드라이버 환경 변수 거절), 운영 모드의 같은 TLS 거절(ADR-0064, `-allow-unverified-db-tls`)을 따른다. I-7d(`ingest run`)와 I-8c가 쓴다.
8. **실행을 시작하지 못하는 이유의 분류.** 조립의 실패는 실행 기록의 종료 분류(`ingest.EndClass`)를 갖는다: 정의, 조직 속성, 저장소 파일, 시크릿 파일, 키, 없는 소스, 파일 소스는 설정(`config`), 데이터베이스 이름이 풀리지 않음은 일시(`transient`). 분류가 없는 오류는 제품의 것이다. 서버는 어느 경우에도 그대로 돈다.

## 이유

- 서버가 폴더를 잠그지 않으면 정의와 시크릿의 쓰기를 명령줄 한 길로 둔 결정(D1)과 서버의 무중단이 함께 선다. 저장소 파일은 임시 파일과 이름 바꾸기로 통째로 바뀌므로 잠금 없는 읽기가 반쯤 쓴 파일을 보지 않는다.
- 실행마다 새로 열면 "다시 시작해야 보인다"가 시크릿과 소스 정의에서는 없어진다. 실행 하나는 시작할 때의 내용으로 끝까지 가므로 실행 도중에 정의가 바뀌어도 한 실행이 두 세트를 섞지 않는다.
- 읽기기를 실행마다 하나로 두면 실행 전체의 한도가 데이터셋 사이에서 나뉘고 실행 사이로 새지 않는다.
- 듣는 주소를 설정이 아니라 잡은 리스너에서 얻어야 `:0`이나 지정되지 않은 주소에서도 서버 자신을 안다.

## 대안과 기각 사유

- **서버가 잠금을 잡고 명령이 서버를 거치게 한다**: 정의·시크릿 쓰기 REST가 오픈 베타라 지금은 쓰기 길이 없어진다. 기각(D1).
- **시크릿 저장소를 서버 시작 때 한 번 연다**: 넣은 시크릿이 다시 시작해야 보인다. 기각.
- **서버 자신의 PostgreSQL을 `Deny`(호스트 전체)로 막는다**: 위 결정 5의 이유로 루프백 소스를 모두 막거나 소켓 구성에서 구멍이 남는다. 기각.
- **`egress.Policy`에 포트별 거절 목록을 새로 둔다**: 같은 일을 `Self`가 이미 하고 유닛의 계약을 넓힌다. 기각.
- **`-source-ingestion`을 파일 스토어에서도 켠다**: 새 흐름의 실행 기록이 PostgreSQL에만 있다(ADR-0086). 기각.
- **개발 모드의 기본을 켜짐으로**: 개발 모드의 기본 스토어는 메모리라 켜면 개발 모드가 뜨지 않는다. PostgreSQL로 뜨는 개발 구성이 생길 때 정한다.

## 결과

- 고친 문서: [수집 서비스와 실행](../ingestion-service.md) 9·12절, [정의의 쓰기](../source-editing.md) 5.3, [서버 운영하기](../../guides/operate-the-server.md) 7절, `api serve --help`. 요구사항: 새 REQ-708~711, REQ-444(일부 구현), REQ-369(PostgreSQL 서버의 폴더), REQ-474(`api serve`의 키 파일).
- 잠긴 테스트 둘을 D2에 맞춰 고쳤다(머리말의 이유). `TestOnlyTheFileStoreReadsDefinitions`는 `TestTheFileAndPostgresStoresReadDefinitions`로 이름을 바꿨다.
- 한계: 실행을 시작·이어받는 서비스와 REST는 없다(I-8c, I-8d). 조립한 것을 받는 제품 코드가 아직 없다. 실행 기록은 KG 저장소와 별도의 풀을 연다. 정의 저장소가 KG별로 나뉘지 않아 저장소 전체가 한 KG의 묶음이다. 서버 자신의 PostgreSQL과 같은 서버의 다른 데이터베이스는 소스로 쓸 수 없다(D14의 베타 한계). 소스마다 `Hosts`와 `Ports`로 다이얼러를 묶는 일(ADR-0091 뒤로 미룬 일)은 하지 않았다(HTTP의 토큰 주소가 다른 호스트일 수 있어 어댑터와 함께 정한다). 데이터베이스 이름은 실행을 시작할 때 한 번 풀므로 실행 도중에 그 이름의 주소가 바뀌면 새 주소는 막지 못한다. 거절의 자세한 이유가 데이터베이스에도 "this server's own API"로 나온다.
