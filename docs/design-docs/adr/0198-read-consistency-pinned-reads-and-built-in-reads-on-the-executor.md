---
title: ADR-0198 읽기 일관성, 시점에 고정한 읽기와 질의 실행기 위의 내장 읽기
kind: decision
status: active
enforced_by:
  - backend/internal/kgsql/parity_test.go
  - backend/internal/kgsql/pin_test.go
  - backend/internal/queryexec/exec_test.go
  - backend/internal/pgschema/pin_generation_test.go
  - backend/internal/kgread/service_test.go
  - backend/internal/mcpapi/tools_read_test.go
  - backend/internal/httpapi/reads_reader_test.go
  - backend/internal/httpapi/queries_rest_test.go
  - backend/internal/pgstore/dgr_accept_test.go
touches_protected:
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-definitions.md
  - harness/config/architecture.yaml
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/query-execution.md
  - docs/design-docs/kg-queries.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/kg-mcp.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-definitions.md
  - ARCHITECTURE.md
breaks_contract:
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /meta/hidden
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /meta/hidden
  - GET /v1/kgs/{kg}/objects/{object_id}#200 /meta/hidden
  - GET /v1/kgs/{kg}/objects#200 /meta/hidden
  - POST /v1/kgs/{kg}/queries:find#200 /meta/hidden
  - POST /v1/kgs/{kg}/queries:get#200 /meta/hidden
  - POST /v1/kgs/{kg}/queries:neighbors#200 /meta/hidden
contract_break_reason: 내장 읽기를 질의 실행기로 옮기면서 숨겨진 것의 수(hidden)를 더는 주지 않기로 했다(REQ-590, ADR-0080). 숨겨진 컬럼은 그 등급의 질의 스키마에 없어서 셀 수도 없다. 필드는 응답에서 선택이 되고 스냅샷 엔진이 답하는 개발 모드에서만 남는다.
amends_tests: []
decision_hash: fe3a40f282922d56
---
# ADR-0198 읽기 일관성, 시점에 고정한 읽기와 질의 실행기 위의 내장 읽기

## 맥락

내장 읽기(찾기, 객체 읽기, 이웃)는 아직 Go의 스냅샷 엔진이 맡았고(ADR-0026), 도달 집합은 MCP에서만 질의 실행기로 돌았고(ADR-0190), 저장한 질의와 임의 질의는 언제나 지금의 KG를 읽었다(ADR-0186). 같은 KG를 세 길이 따로 읽으니 응답의 세대와 변경 번호가 길마다 다르게 붙고, 지난 버전으로 읽는 일(REQ-129)은 스냅샷 엔진만 할 수 있었다. 세대가 바뀐 KG를 읽고 있던 호출자가 그것을 알 길도 없었다(REQ-237). ADR-0080은 세 길을 질의 실행기 하나로 모으기로 했다(구현 단계 3).

## 결정

1. **한 길.** 찾기, 객체 읽기, 이웃, 도달 집합은 `adapter.kgsql`이 읽기마다 질의 스키마를 읽는 SQL 한 문장으로 만들어 `adapter.queryexec`로 돌린다. 한 문장이라 한 스냅숏이고, 호출자의 등급 역할과 REST 또는 MCP 채널 한도(MCP는 200행, 10초)가 저장한 질의와 같게 적용된다. 어댑터는 `core.kgread`의 `Reader` 포트를 구현하고, REST와 MCP는 같은 `kgread.Service`를 거쳐 그 포트를 쓴다(REQ-512). 호출자의 등급이 들어오는 자리는 `Who.Grade`(읽기 권한 포트 `ReadFilter(subject).Floor()`)로 그대로 두었다. 권한 판단 코드는 건드리지 않았다.
2. **시점에 고정한 읽기(REQ-129).** 요청은 `kg_version_id`(확정 버전, 변경 번호로 바뀐다)나 `change_seq`를 줄 수 있다(둘 다는 안 된다). 실행기는 문장을 돌리기 전에 설정 `praxium.read_at`을 트랜잭션 안에서만(`set_config(..., true)`, 등급 역할로 바꾸기 전) 세운다. 질의 스키마의 `_w` 뷰는 읽기 시점을 `COALESCE(NULLIF(current_setting('praxium.read_at', true), '')::bigint, readable_through)`로 정하므로, 같은 뷰가 지금과 지난 시점을 모두 읽는다. 지난 시점에는 되돌릴 수 없는 `volatile` 값의 표를 읽지 않는다. 확정 버전마다 따로 스냅숏을 두지 않는다. 질의 스키마 생성기가 16이 되었고 저장 단계는 없다(KG마다 첫 시작에 뷰를 다시 만든다). 생성기의 번호가 올랐으므로 이 빌드는 그 전의 릴리스로 돌아가려면 업그레이드 전의 백업이 필요하다(ADR-0164, `version --compat`; 테스트의 기대를 그에 맞췄다).
3. **비용 상한.** 고정한 읽기는 지금 읽기보다 비싸다(행의 지난 모습을 건너뛴다). 그래서 실행기가 동시에 도는 고정한 읽기를 둘로 제한하고(`DefaultPinnedReads`), 시한을 절반으로 줄이며, 자리가 없으면 기다리지 않고 "바쁨"으로 답한다. 시점은 `역사가 남은 가장 이른 변경 번호 ≤ 시점 ≤ readable_through`여야 한다. 넘으면 `stale.min_seq_not_reached`, 아래면 `stale.since_too_old`다.
4. **세대(REQ-237).** 읽기 요청이 `generation`을 주면 KG의 세대와 같을 때만 돈다. 다르면 `conflict.generation_changed`다. 커서는 세대를 싣고, 다른 세대의 커서는 같은 코드로 거절한다. 응답의 `as_of`에는 KG의 ID, 세대, 변경 번호, 확정 버전, 고정했는지(`pinned`)가 있다.
5. **커서와 순서.** 커서는 변경 번호를 싣지 않고 세대, 질의의 지문, 단계, 마지막 키를 싣는다. 페이지 사이에 KG가 바뀌어도 한 시점으로 읽으려면 읽기를 `change_seq`나 `kg_version_id`로 고정한다. 이웃의 항목은 (단계, 링크 타입 뷰, 시작 객체, 끝 객체) 순서이고, 이미 닿은 두 객체 사이의 링크는 번호가 작은 객체 쪽에서 한 번만 말한다(스냅샷 엔진은 링크 ID 순서였다). 찾기의 항목은 근거를 싣지 않고, `hidden`은 내장 읽기의 응답에서 빠진다(REQ-590). `provenance_refs`는 속성 값의 출처(`r`)를 겹치지 않게 모은 것이다.
6. **경로(REQ-231, REQ-589).** 새 경로는 `POST /v1/kgs/{kg}/queries:reach`, `GET /v1/kgs/{kg}/schema`, `POST /v1/kgs/{kg}/saved-queries/{query_id}:run`과 `:explain`이다. 저장한 질의와 임의 질의의 본문에도 `kg_version_id`, `change_seq`, `generation`이 있다. 목록과 단건의 GET에는 `generation` 인자가 있다. MCP의 `kg_find`, `kg_get`, `kg_neighbors`, `kg_reachable`은 같은 시점 인자(`kg_version_id`, `change_seq`)를 받는다. `QueryMeta`의 `hidden`은 필수에서 빠졌다.
7. **스냅샷 엔진을 남긴다.** 대조 테스트(`kgsql`)는 만들어 낸 세계를 PostgreSQL 저장소에 올려 지금과 지난 변경 번호 57곳 넘게서 스냅샷 엔진과 같은 답을 확인한다(위 5의 차이는 알려진 것만). 그러나 엔진을 지우지는 않는다. 메모리와 파일 저장소의 개발 모드에는 질의 스키마가 없어 찾기, 객체 읽기, 이웃을 맡을 길이 이 엔진뿐이고, 같은 엔진이 차이와 버전 목록(`Diff`, `Versions`), `pgcheck`의 두 저장소 비교(REQ-258)와 열 개가 넘는 테스트 묶음의 기준이다. `kgread.Service`는 `Reads`가 없으면 엔진으로 읽는다. 권한 부여(ADR-0194)가 일부 타입만 덮는 호출자도 엔진이 읽는다. 질의 스키마에는 타입으로 자를 길이 없어서 그런 호출자는 질의를 못 돌리는 것과 같기 때문이다(`Service.who`). 전체를 읽는 호출자는 부여가 주는 가장 높은 등급(`QueryGrade`)의 역할로 실행기를 지난다. 일부 타입만 읽는 호출자의 도달 집합은 `permission.not_in_scope`로 거절한다. 지우는 일은 개발 모드의 저장소를 정리하는 ADR-0080의 5단계로 미룬다.
8. **같은 입력, 같은 버전(REQ-131).** 같은 세계를 두 데이터베이스에 같은 순서로 올려 확정하면 버전 ID, 그래프 해시, 입력 요약, 정의 해시가 같고, 그 버전에 고정한 읽기의 답이 같다는 것을 `kgsql`의 테스트가 확인한다. 변경 시퀀스 기준의 몫(REQ-246)은 저장소 적합성 테스트가 맡는 그대로다.
9. **드라이 런(REQ-244).** 정의 수락과 복원과 제안의 드라이 런은 있었다. 이 결정은 미리보기가 KG와 정의 기록에 쓰지 않음을 저장소 테스트(`dgr_accept_test.go`)로 고정하고, 시각화에 맞는 형태는 `neighbors`의 `shape=items`로 정하고(간선마다 ID, 방향, 타입, 반대쪽 객체), SSE는 ADR-0184의 `/v1/events/stream`이다.
10. **경로의 이름.** `schema`는 한 KG의 모델을 하나로 말하는 이름이라 복수로 쓰지 않고 `harness/config/api-contract.yaml`의 `singular_segments`에 올렸다.
11. **구조 계약.** `adapter.kgsql` 단위를 더했다(`harness/config/architecture.yaml`, `ARCHITECTURE.md`). 테스트는 `adapter.pgstore`, `adapter.devload`, `core.worldgen`으로 세계를 만든다.
12. **남긴 것.** 별칭이 끝나는 버전을 모델에 적고 끝난 별칭을 거절하는 일(REQ-262)은 모델 정의의 모양을 건드려 다른 작업과 겹치므로 남겼다. `/v1/ingest/envelopes`와 `/v1/sync-runs`는 KG를 본문의 `kg`로 가리키고 경로로 옮기지 않았다. 서버가 읽기를 한 확정 버전에 묶는 운영자 고정(`serving_pin`)은 권한 부여가 필요해 남겼다. 질의 실행기의 계정별 동시 읽기 몫은 그대로라서, 한 계정이 화면에서 여러 읽기를 한꺼번에 하면 "바쁨"을 받을 수 있다(측정 뒤에 정한다).
13. **신선도(ADR-0199).** 내장 읽기도 스냅샷 엔진과 같은 규칙으로 값의 신선도를 낸다. 속성의 `fresh_within`(없으면 느린 값 7일, 동적 값 1시간)과 `observed_at = max(seen_at, 그 소스를 마지막으로 전부 읽은 실행의 시작 시각)`을 쓰고, `max_staleness`를 받으며, 지난 시점 읽기에는 적용하지 않는다. 마지막 전체 읽기 시각은 `kgsql.Reader`의 `Observer`가 주고 서버는 ADR-0199의 것을 그대로 꽂는다. 대조 테스트의 기대는 그대로이고 신선도 테스트(`fresh_test.go`)가 값과 응답의 신선도를 두 엔진에서 견준다. 동적 값의 소수는 스냅샷 엔진처럼 글자로 말한다.
14. **읽은 것의 기록과 깜빡임(ADR-0201).** 읽은 타입과 속성(`reads`)은 읽기 길이 아니라 답에서 만들므로 실행기 길과 스냅샷 길이 같은 내용을 낸다(`kgsql`의 테스트가 두 길을 견준다). 깜빡임은 가벼운 변경 줄과 버전 기록을 스냅샷 엔진으로 읽으므로 `Diff`, `Versions`처럼 엔진이 있어야 하고(`ReadyHistory`), 없으면 `server.unavailable`이다. 이것도 ADR-0080의 5단계에서 정리한다.

## 이유와 대안

- 시점을 설정 하나로 세우고 뷰가 읽게 했다. 확정 버전마다 스냅숏을 만드는 길은 저장소가 버전 수에 비례해 커지고, 지난 읽기를 하지 않는 서버도 값을 치른다. 설정은 실행기만 세우고(질의의 SQL은 `set_config`를 부를 수 없다) 등급 역할로 바꾸기 전에 세운다.
- 읽기를 한 문장으로 만들었다. 문장이 둘이면 두 문장 사이에 KG가 바뀔 수 있어, 이웃의 두 번째 단계처럼 여러 번 읽는 읽기가 한 시점을 보지 못한다. 이웃은 재귀 CTE 한 문장이다.
- 스냅샷 엔진을 지우고 시험 묶음을 PostgreSQL로 옮기는 길은 이번 변경에서 기각했다. 개발 모드가 찾기를 잃고, 열 개가 넘는 묶음의 기준이 한꺼번에 바뀌어 대조 테스트가 약해진다.
- 요구사항: REQ-129, 131, 140, 230, 231, 237, 244, 248, 250, 251, 252, 253, 254, 255, 256, 589, 590. 관련 결정: ADR-0080, 0113, 0181, 0182, 0184, 0186, 0190, 0199.
