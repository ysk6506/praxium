---
title: ADR-0241 REST API를 하나의 설계로 다시 정한다. 큰 목록의 총 개수, 정의를 쓰는 하나의 흐름, 트라이얼 수집, 멱등성 키 필수, oneOf
kind: decision
status: active
enforced_by:
  - backend/internal/query/total_cap_test.go
  - backend/internal/kgsql/total_cap_test.go
  - backend/internal/contract/validate_test.go
  - backend/internal/httpapi/idem_required_test.go
  - harness/src/checks/api-lint.test.ts
  - harness/src/checks/api-server.test.ts
  - harness/src/checks/api-breaking.test.ts
breaks_contract:
  - POST /v1/alert-rules param header:Idempotency-Key
  - POST /v1/alerts/{alert_id}:acknowledge param header:Idempotency-Key
  - POST /v1/alerts/{alert_id}:silence param header:Idempotency-Key
  - POST /v1/alerts/{alert_id}:unsilence param header:Idempotency-Key
  - POST /v1/branches param header:Idempotency-Key
  - POST /v1/branches/{branch_id}/items:batch param header:Idempotency-Key
  - POST /v1/definition-items:apply param header:Idempotency-Key
  - POST /v1/definition-sets/{set_no}/restores param header:Idempotency-Key
  - POST /v1/definitions:reload param header:Idempotency-Key
  - POST /v1/edge-definitions param header:Idempotency-Key
  - POST /v1/grants param header:Idempotency-Key
  - POST /v1/grants/{grant_id}:revoke param header:Idempotency-Key
  - POST /v1/graph-stores param header:Idempotency-Key
  - POST /v1/graph-stores/{store_id}:test param header:Idempotency-Key
  - POST /v1/ingest/envelopes param header:Idempotency-Key
  - POST /v1/kgs/{kg}/definitions:accept param header:Idempotency-Key
  - POST /v1/kgs/{kg}/graph-store:rebuild param header:Idempotency-Key
  - GET /v1/kgs/{kg}/objects#200 /data/counts_by_type
  - POST /v1/kgs/{kg}/queries:find#200 /data/counts_by_type
  - POST /v1/kgs/{kg}/raw-record-masks param header:Idempotency-Key
  - POST /v1/kgs/{kg}/refreshes param header:Idempotency-Key
  - POST /v1/objectives param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:approve param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:close param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:dry-run param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:merge param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:record-rationale param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:reject param header:Idempotency-Key
  - POST /v1/proposals/{proposal_id}:request-review param header:Idempotency-Key
  - POST /v1/query-switches param header:Idempotency-Key
  - POST /v1/query-switches/{switch_id}:restore param header:Idempotency-Key
  - POST /v1/saved-queries param header:Idempotency-Key
  - POST /v1/saved-queries:recheck param header:Idempotency-Key
  - POST /v1/secrets param header:Idempotency-Key
  - POST /v1/secrets/{secret_id}/versions param header:Idempotency-Key
  - POST /v1/secrets/{secret_id}/versions/{version}:retire param header:Idempotency-Key
  - POST /v1/secrets/{secret_id}:hold-sources param header:Idempotency-Key
  - POST /v1/secrets/{secret_id}:release-sources param header:Idempotency-Key
  - POST /v1/sources/{source_id}/datasets/{dataset_id}/change-events param header:Idempotency-Key
  - POST /v1/sync-runs param header:Idempotency-Key
  - POST /v1/sync-runs/{run_id}:cancel param header:Idempotency-Key
  - POST /v1/sync-runs/{run_id}:confirm param header:Idempotency-Key
  - POST /v1/sync-runs/{run_id}:discard param header:Idempotency-Key
  - POST /v1/system-accounts param header:Idempotency-Key
  - POST /v1/system-accounts/{account_id}:disable param header:Idempotency-Key
  - POST /v1/tokens param header:Idempotency-Key
  - POST /v1/tokens/{token_id}:revoke param header:Idempotency-Key
  - POST /v1/type-overlays param header:Idempotency-Key
  - POST /v1/users param header:Idempotency-Key
  - POST /v1/users/{user_id}:disable param header:Idempotency-Key
contract_break_reason: 안전하지 않은 모든 POST의 Idempotency-Key 매개변수를 선택에서 필수로 바꿨다(서버는 일부 길에서 키 없이도 받았으나 이제 모두 400으로 거절한다. 봉투와 변경 이벤트 받기는 본문의 id로 중복을 거르므로 키 매개변수의 선언을 없앴다. 이것도 선언이 사라지는 깨는 변경으로 센다). find와 객체 목록의 data.counts_by_type은 필수에서 선택으로 바뀌어 shape=summary이거나 counts_by_type=true일 때만 온다. 알파 단계라 지금이 가장 싸다.
touches_protected:
  - harness/config/api-contract.yaml
  - harness/src/checks/api-lint-operations.ts
  - harness/src/checks/api-lint.test.ts
  - harness/src/checks/api-surface.ts
  - harness/src/checks/api-routes.ts
  - harness/src/checks/api-config.ts
  - harness/src/checks/api-lint-writes.ts
  - harness/src/checks/api-server.ts
  - harness/src/checks/api-server.test.ts
  - harness/src/checks/api-breaking.test.ts
  - harness/src/common.ts
  - docs/design-docs/adr/0024-rest-contract-becomes-a-document-the-machine-keeps.md
  - docs/design-docs/adr/0174-definition-items-rest-save-preview-and-adapters.md
  - docs/design-docs/adr/0222-definition-bodies-in-the-contract-catalogs-validate-writes-etag-and-history-of-every-definition-kind.md
  - docs/design-docs/adr/0223-every-list-answers-the-same-way-sort-fields-total-tag-and-batch-get.md
  - harness/src/checks/api-contract.test.ts
  - harness/src/checks/api-real-go.test.ts
  - harness/src/test-support/api-fixture.ts
updates_docs:
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/source-editing.md
  - docs/design-docs/glossary.md
  - docs/design-docs/harness-guide.md
  - docs/design-docs/ingestion-service.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0024"
    what: 스키마 부분집합에 oneOf를 더한다(결정 5)
  - adr: "0174"
    what: definition-items의 apply와 validate를 없애고 제안 경로로 모은다(결정 2)
  - adr: "0222"
    what: 정의 종류 일곱 개가 같은 경로 모양을 쓴다(결정 2)
  - adr: "0223"
    what: 총 개수에 상한과 total_relation을 두고 API019를 바꾼다(결정 1)
decision_hash: a2a20149f702cd79
amended_by:
  - adr: "0245"
    what: 뒤로 남긴 쓰기 길 통합, 트라이얼 수집(결정 3), 머리글과 호환 규칙의 구현 범위를 정한다
---
# ADR-0241 REST API를 하나의 설계로 다시 정한다. 큰 목록의 총 개수, 정의를 쓰는 하나의 흐름, 트라이얼 수집, 멱등성 키 필수, oneOf

> 승인된 설계다. 이 변경은 설계 전체 가운데 일부를 구현한다. 무엇을 했고 무엇이 남았는지는 "이 변경에서 한 것과 뒤로 남긴 것"에 있다.
> 계약 버전은 지금 `1.0.0-alpha.1`이라 깨는 변경은 지금이 가장 싸다. 깨는 변경은 아래 "깨는 변경 표" 한 곳에 모은다.

## 맥락

REST API 점검과 실제 API 수집에서 찾은 결함을 맞춰 보니, 고칠 것이 서로 다른 곳에 흩어진 모양이 아니라 같은 몇 가지 뿌리에서 나왔다.

1. **같은 일을 하는 길이 여러 개다.** 정의를 쓰는 길이 종류마다 다르다. 일곱 종류 가운데 다섯(저장된 질의, 엣지 정의, 목표, 경보 규칙, 타입 덧씌움)은 한 번 호출로 브랜치, 제안, 검토 요청을 만들고, 소스와 매핑은 `POST /v1/definition-items:apply`로 곧바로 쓰거나 브랜치 호출 3~5번을 직접 이어야 한다. `:apply`는 서버의 `solo_approval` 설정과 상관없이 늘 스스로 승인하고 병합한다. 계약 문구는 "직접 적용을 허용한 배포에서만"이라고 쓰지만 서버는 이를 정책으로 확인하지 않는다.
2. **약속과 실제가 다르다.** `Idempotency-Key`는 설명에 "필수"라 쓰고 `required: false`다. 서버는 키가 없으면 400으로 거절한다. `x-safe`는 연산이 스스로 "읽기만 한다"고 선언하는 값이라 아무도 확인하지 않는다(TD-0018). `apply_mode`는 자유 문자열인데 안쪽 값(`automatic`, `after_confirmation`)과 요청 값(`auto`, `after_review`)이 다르다.
3. **큰 목록에서 정확한 총 개수를 약속한다.** `result_complete.total`은 필수 정수이고, `queries:find`는 일치하는 전부를 세어 타입별 개수(`counts_by_type`)까지 필수로 돌려준다. 일치하는 것이 수십만 개면 첫 쪽도 그만큼 느려진다.
4. **저장하기 전에 결과를 볼 수 없다.** 소스 정의를 저장하고 실제 실행을 한 뒤에야 식별 실패, 안전장치 판정, 계산 환경의 문제가 드러났다. 실제 API 수집에서 찾은 결함 가운데 1(운반한 레코드에서 식별 실패), 3(안전장치 판정), 9(조인 보정 임시 공간 실패), 10(같은 입력에서 검토 요약이 달라짐)이 이 구멍에서 늦게 발견되었다.
5. **계약 언어가 모자라 "둘 중 하나" 규칙을 못 쓴다.** ADR-0024는 `oneOf/allOf/anyOf`를 뺐다. HTTP 소스 정의(ADR-0239)의 `path` 또는 `follow` 같은 규칙은 지금 계약에 그대로 쓸 수 없다.
6. **계획 목록이 실제와 어긋난다.** `backend/internal/contract/planned/routes.json`에는 이미 다른 모양으로 구현된 길이 남아 있고, 이미 지나간 단계 이름(`alpha-1`, `alpha-2`)이 붙어 있다.

이 ADR은 위를 덧대지 않고 하나의 설계로 다시 쓴다. 다른 결정이 맡은 것은 다루지 않는다(맞물리는 점 참고).

- 실패 원인과 안전장치 이유: ADR-0238
- 실행 시작 막힘과 선언 지문: ADR-0237
- HTTP 소스 정의 형식과 원격 시스템 보호 한도: ADR-0239
- 보존과 `history_floor`: ADR-0240

## 결정

### 결정 1. 큰 목록의 총 개수는 상한까지만 정확히 세고, 그 위는 "이상"으로 답한다

**약속을 바꾼다.** 이전: "`total`은 언제나 정확한 정수". 이후: "`total`은 정수로 늘 있고, `total_relation`이 `eq`이면 정확한 값이고 `gte`이면 그 값 이상이다." ADR-0223 결정 1("`total`은 필수 정수")은 정수라는 부분은 유지하고 정확하다는 약속만 상한 아래로 좁힌다. 검사를 통과시키려는 변경이 아니라 약속 자체를 바꾸는 설계 변경이다. 그래서 API019를 고치는 것과 그 규칙의 테스트를 고치는 것을 같은 변경에서 한다.

- `ResultComplete`와 `PageComplete`에 `total_relation`을 더한다. 값은 `"eq" | "gte"`. `total`이 `null`인 `PageComplete`는 `total_relation`도 `null`이다.
- 서버 설정 `total_cap`(기본 10,000)을 둔다. 개수를 세는 질의는 `cap + 1`개까지만 센다. 일치가 `cap` 이하면 `eq`, 더 있으면 `total = cap`, `gte`다. 검색 엔진이 쓰는 방식과 같다. `GET /v1/capabilities`의 `limits.total_cap`으로 알린다.
- 데이터베이스로 세는 모든 목록에 같이 적용한다. 세는 대상은 호출자의 권한 범위에서 숨겨진 것을 뺀 것이다(지금과 같다).
- `counts_by_type`은 요청할 때만 준다. `FindData.counts_by_type`은 필수에서 선택으로 바꾼다. `shape=summary`(기본)이거나 새 플래그 `counts_by_type=true`일 때만 채운다. 타입별 개수도 각각 `total_cap`까지만 세고, `TypeCount`에 `count_relation`(`eq|gte`)을 더한다. 합계가 `total`과 다를 수 있다는 점을 문서에 적는다. MCP `kg_find`도 같은 모양을 따른다(MCP 메타에는 `total`이 없으므로 `counts_by_type`의 선택화와 `count_relation`만 따른다).
- 화면(`apps/web`의 카탈로그)은 `gte`이면 "10,000+"로 보인다.
- **API019**는 "`total`을 선언해야 한다"에서 "`total`과 `total_relation`을 쌍으로 선언해야 한다"로 바꾼다. `x-list-exempt`는 둘 다 면제한다. 근거는 위의 약속 변경이다. 하네스 규칙과 `api-lint.test.ts`의 시험·고정 자료를 같은 변경에서 맞춘다.

기각한 것:

| 안 | 기각 이유 |
|---|---|
| `total`을 요청할 때만 주고 기본은 `null` | 표시와 소비자가 늘 `total`을 기대한다. 더 큰 계약 변경이고, 요청하면 여전히 끝이 없다. |
| 통계(추정치)로 총 개수를 답한다 | 필터를 반영하지 못한다. 틀린 값을 정확한 것처럼 돌려주게 된다. |
| 트리거로 유지하는 카운터 | 필터가 없는 타입별 개수만 풀린다. 쓰기 경로 비용과 어긋남 위험이 크다. 이번에 하지 않음. |
| 요청하면 정확히 세는 `total=true` | 상한이 없으면 같은 문제가 다시 생긴다. |

알려진 한계: 상한 위의 타입별 개수는 "이상"으로만 보인다. 정확한 값이 필요한 소비자는 필터를 좁혀야 한다.

### 결정 2. 정의를 쓰는 길을 하나로 한다

**하나의 흐름.** 정의 일곱 종류(소스, 매핑, 타입 덧씌움, 저장된 질의, 엣지 정의, 목표, 경보 규칙) 모두 같은 단계를 거친다.

| 단계 | 하는 일 | 짧은 길(검토가 필요 없는 배포) |
|---|---|---|
| 1 초안 | 브랜치에 정의를 쓴다 | 같다 |
| 2 검사 | `:validate`로 저장 없이 확인한다 | 같다 |
| 3 제안 | 브랜치로 제안을 만들고 검토를 요청한다 | 같다 |
| 4 승인 | 검토자가 승인한다 | 서버 설정 `solo_approval`이 켜져 있고 호출자가 사람이며 승인 능력이 있으면 본인이 승인한다 |
| 5 병합 | 제안을 병합한다 | `auto_merge`가 켜져 있으면 승인과 함께 병합한다 |
| 6 적용 | 병합된 정의가 다음 실행부터 쓰인다 | 같다 |

짧은 길은 **서버 정책**이다. 호출자가 고르는 별도 경로가 아니다. 시스템 계정(에이전트)은 짧은 길을 쓸 수 없다(지금도 그렇다).

**하나의 경로 모양.** 일곱 종류가 같다.

- `POST /v1/<모음>`, `PUT|DELETE /v1/<모음>/{이름}`, `POST /v1/<모음>:validate`, `GET /v1/<모음>[/{이름}]`
- 소스와 매핑의 모음은 새로 `source-definitions`, `mapping-definitions`다. 운영 보기(`GET /v1/sources`: 연결 정보를 절대 보이지 않는다)와 문서를 구분하려는 것이다. 이미 `edge-definitions`가 같은 이름 규칙을 쓴다. `Kind.Collection`이 비어 있던 두 종류를 채운다.
- `POST /v1/saved-queries:check`는 `:validate`로 이름을 바꾼다.
- 응답은 모두 같은 `ProposedChange` 본문이다. 상태 규칙도 같다: 병합까지 끝나면 200/201, 기다리면 `202` + `Location: /v1/proposals/{id}`.
- 여러 정의를 한꺼번에 바꿀 때: `POST /v1/proposals`, `POST /v1/proposals:validate`. 본문은 `{title?, items[{item_id, if_match, kind, name, body, remove}], agent_run_id?, on_behalf_of?}`. 시스템 계정이 쓰는 `agent_run_id`와 `on_behalf_of`는 이 경로에서만 받는다.
- **없앤다**: `POST /v1/definition-items:apply`, `POST /v1/definition-items:validate`. 이 둘은 검토를 건너뛰는 길이었다. `definition-items:preview`와 `GET /v1/definition-items/{item_id}`(문서를 읽는 길)는 그대로다.

**쓰기 검사는 한 곳에서 한다.** 어느 길로 오든 같은 검사를 거친다: 종류별 모양, 정의 집합 전체 컴파일, 비밀로 보이는 값 거절, 연결 변경이면 `run_sources` 능력. 브랜치 `items:batch`도 같다(지금은 제안 검사에서야 확인하고, 연결 변경 능력은 위험 등급에만 기대고 있었다). 오류는 `invalid_input.field`에 `pointer`와 `item`을 담는다. 브랜치의 항목 읽기에 `include=before`를 더해 바뀌기 전 값을 볼 수 있게 한다.

**동시 수정 보호는 네 가지를 그대로 둔다.** 대상이 다르기 때문이다. 대신 `rest-api.md` 3-6에 표 하나로 설명한다.

| 방식 | 쓰는 곳 |
|---|---|
| `If-Match` (항목 리비전 ETag `"r<rev>"`) | 정의 항목 수정·삭제 |
| 본문의 `if_match` | 여러 항목을 한 제안으로 쓸 때 항목마다 |
| `expect_version` | 브랜치 쓰기 |
| `content_hash` | 승인과 거절 |

단건 읽기 중 `branches/{id}`, `proposals/{id}`, `sources/{id}`, `sync-runs/{id}` 네 곳에 ETag를 더한다.

**열거형을 정한다.** `SyncRun.apply_mode ∈ {auto, after_review}`, `kind ∈ {full, incremental, stream}`, `trigger ∈ {manual, schedule, push, refresh}`. 저장된 값은 바꾸지 않고(마이그레이션 없음) API 경계에서 옮긴다. 열린 열거형으로 문서화한다: 클라이언트는 모르는 새 값을 견뎌야 한다. `sync-runs/{id}:cancel|confirm|discard`의 202에 `Location`을 더한다.

`:apply`를 없애도 `praxium local`(읽기 전용)에는 영향이 없다. 서버의 `-source-ingestion`도 다른 용도로 남는다.

### 결정 3. 저장하지 않고 해 보는 트라이얼 수집 (`trial-ingests`)

**무엇.** 소스·매핑 정의 초안(또는 브랜치의 내용)을 저장하지 않고, 실제 원본에서 끝까지 읽어 받기, 파싱, 식별, 연결, 안전장치 판정까지 해 본다. KG에는 아무것도 쓰지 않는다. 결과는 실행 보고와 같은 모양이다. 원인과 표본은 ADR-0238 방식으로 보인다. 용어집의 "트라이얼 수집"을 이름으로 쓰고 경로는 계획해 둔 `trial-ingests`다.

**경로.**

| 경로 | 설명 |
|---|---|
| `POST /v1/trial-ingests` | 시작. `202` + `Location`, 멱등성 키 필수, `x-long-running` |
| `GET /v1/trial-ingests` | 내 것 목록(관리자는 전체). 필터 `source_id`, `stage` |
| `GET /v1/trial-ingests/{id}` | 상태와 결과. ETag |
| `POST /v1/trial-ingests/{id}:cancel` | 중단 |

**요청.** `{kg, source_id, candidate, read: incremental|full, limits?{max_requests, max_records, max_seconds}}`. `candidate`는 `oneOf`(결정 5): `items`(정의 항목 목록) 또는 `branch_id`. 브랜치는 "지금 병합하면 되는 모습"(머리 + 브랜치 변경)으로 읽고, 충돌하는 브랜치는 `blocked.proposal`처럼 거절한다. "저장된 정의 그대로"는 후보로 따로 두지 않는다. 필요하면 항목으로 넘긴다.

**하는 일.** 받기, 파싱, 식별, 연결, 안전장치 판정. 검토 요약(ADR-0237의 `ReviewDigest`)은 **두 번** 계산해 같은지 본다. 결함 10(같은 입력에서 요약이 달라짐)을 저장 전에 드러낸다.

**결과.** 단계는 기존 `receiving`, `computing`, `succeeded`, `failed`, `canceled`를 쓴다. 보고는 `SyncRunReport`, `SyncRunGuardReason[]`, `SyncRunEnd`(ADR-0238의 `end.cause`와 `datasets[].samples` 포함), `times`를 그대로 쓴다. 트라이얼에만 있는 것은 따로 둔다(공유 보고 스키마의 필드는 ADR-0237/0238이 맡는다):

- `candidate{content_hash, change_class, items}`
- `possible_overlaps[]`: "다른 소스가 이미 만든 대상과 겹칠 수 있는 후보"를 담을 자리다. 계약에는 넣고 이번에는 늘 빈 목록으로 둔다. 다음 작업인 중복 관리(ADR-0242)가 채운다. 항목의 모양도 ADR-0242가 정하며, 이 ADR은 이름과 "목록이고 선택 값이 아니다"만 약속한다.
- `used{requests, records, seconds, limit_reached}`
- `reads[{dataset, mode, because}]`: `because ∈ first_read | declaration_changed | full_requested | cursor`

안전장치 이유는 "`accept` 없이 `after_review`로 실제 실행을 했다면 찾았을 것"이다. 한도에 걸려 잘린 데이터셋은 `seen_only`로 두고 사라짐 판정을 하지 않는다.

**쓰지 않는 것.** KG의 객체·링크·버전, `raw_record`, 소스 상태(커서, `decl_rev`와 선언 지문, 마지막 전체 읽기). 선언 지문은 읽기만 한다("선언이 바뀌었으면 전체를 읽는다").

**실제 실행의 표를 쓰지 않는다.** 트라이얼은 실제 실행의 `stage_*`, `calc_*` 표를 나눠 쓰지 않는다. 시험마다 따로 만든 임시 스키마(`trial_<id>`, KG 스키마 밖의 전용 작업 공간)에서 돌리고 끝나면(성공, 실패, 중단, 만료 모두) 스키마째 지운다. 같은 표를 나눠 쓰면서 양보 규칙으로 푸는 안은 실제 실행의 상태를 망칠 길이 남아서 기각한다. 그래서 KG마다 하나뿐인 계산 공간이나 소스별 단계 표 때문에 실제 실행과 부딪치는 일이 없다(상대 시스템을 지키려고 같이 돌리지 않는 규칙은 아래에 따로 있다). 서버가 시작할 때와 주기적으로 만료된 임시 스키마를 찾아 지운다. 임시 스키마를 만들 권한이 없으면 트라이얼은 `unavailable.trial_workspace`로 거절한다(실제 실행에는 영향이 없다).

**한도.** 모두 서버 설정으로 바꿀 수 있다. 아래 숫자는 기본값이며 쓰면서 재서 조정한다. 서버의 설정값은 `capabilities.features`의 한도로 알린다.

| 항목 | 기본 | 상한 | 설정 |
|---|---|---|---|
| 요청 수 | 300 | 2,000 | `trial_max_requests`, `trial_max_requests_cap` |
| 레코드 수 | 데이터셋마다 1,000 | 전체 20,000 | `trial_max_records`, `trial_max_records_cap` |
| 시간 | 120초 | 600초 | `trial_max_seconds`, `trial_max_seconds_cap` |
| 소스당 동시 트라이얼 | 1 | 1 | |
| 서버 전체 동시 트라이얼 | 2 | | `trial_max_concurrent` |

실제 한도는 요청, 서버 상한, 소스 자신의 한도(ADR-0239의 `max_requests`, `max_seconds`) 가운데 가장 작은 값이다. 서버 전체 동시 한도를 넘으면 `rate_limited.concurrency`.

**원격 시스템 보호.** 후보의 `requests_per_second`와 `max_concurrent_requests`를 그대로 따른다. 저장된 값보다 높이는 것은 연결 변경이므로 `run_sources`가 필요하다. 429/503 처리와 느려지기는 ADR-0239를 따른다. 인증 재시도는 토큰 갱신 한 번뿐이고 401/403이면 멈춘다. 나가는 연결 규칙(주소 허용 범위, 프록시, TLS 확인)도 실제 실행과 똑같이 적용한다. 같은 어댑터와 같은 연결 처리를 거치며 트라이얼만의 예외 길을 두지 않는다. 소스 하나가 쓰는 요청 예산은 실제 실행과 같이 쓴다. 상대 시스템 쪽 부담이 합쳐져서 늘지 않게, 소스에 열린 실제 실행이 있으면 트라이얼은 `conflict.ingest_run_open`으로 거절하고 트라이얼 중에 실제 실행이 시작되면 트라이얼을 `canceled`(끝 코드 `ingest_trial_preempted`)로 끝낸다. 이것은 상대 시스템을 지키려는 규칙이지 내부 표를 나누려는 것이 아니다. 한도에 걸려 끝나면 `ingest_trial_limit`.

**권한.** 외부 원본을 건드리므로 정의를 쓰는 것보다 세게 본다.

- 항상: `edit_definitions`
- 연결을 바꾸지 않았으면 추가로 `inspect_sources`, 바꾸었으면 `run_sources`(`ingest.ClassifyChange`가 가르고 저장하지 않은 정의의 `sources:check`와 같은 기준이다. ADR-0014 결정 7의 트라이얼 수집 권한을 그대로 따른다)
- 소스가 호출자의 권한 범위 안에 있어야 한다
- 원인과 표본은 만든 사람이 본다(만들려면 이미 점검 능력이 있어야 한다). 다른 사람은 404.

**남기는 것.** 마이그레이션 0032가 `trial_ingest` 표(상태와 결과 보관)를 더한다(서버가 여러 대일 때 한 대가 만든 것을 다른 대가 읽으려면 DB가 필요하다). 임시 스키마는 이 표와 별개로 시험 중에만 있다. 행은 24시간 뒤 만료한다. 이 만료는 자체 `expires_at`이며 ADR-0240의 보존과 별개다. 사건 `trial_ingest_ended`, 감사 줄 `trial_ingest_started`(누가, 어느 소스, 후보 해시, 변경 종류. 값은 남기지 않는다). `capabilities.features`에 한도와 함께 올린다. 원인과 표본의 값은 기존 가림 처리를 거친다.

**결함과의 대응.** 1(식별 실패와 원인), 3(안전장치 판정), 9(조인 보정 임시 공간 실패, 환경 실패로 원인과 함께), 10(요약 두 번 계산).

**하지 않는 것(이번에):** 저장된 레코드로만 해 보는 트라이얼(원격 부하 0, ADR-0237 REQ-446 설계). 열린 질문은 아래.

### 결정 4. 쓰기 요청은 `Idempotency-Key`가 필수이고 `x-safe`는 스스로 선언하지 않는다

- `components.parameters.IdempotencyKey`는 `required: true`로 한다. 대상은 안전하지 않은 모든 POST다. PUT/PATCH/DELETE는 `If-Match`로 충분해서 키를 받지 않는다.
- 강제는 한 곳에서 한다. `routeSpec`에 `safe` 표시를 더하고, 감싸는 처리가 인증과 능력 확인 뒤 본문을 읽기 전에 키 길이(8~128)를 확인한다(`400 invalid_input.idempotency_key_required`). 지금 34곳의 `readIdempotent`는 자리 선점만 한다.
- **`x-safe`는 계산한다.** GET/HEAD는 안전, PUT/PATCH/DELETE는 안전하지 않다. POST는 보호 설정 `api-contract.yaml`의 `safe_posts` 허용 목록에 있을 때만 안전하다. 항목마다 이유 종류(질문 / 검사 / 소스 읽기 / 미리보기)를 적는다. 지금 안전한 POST는 28개다(`*:validate`, `definition-items:preview`, `queries:*`, `objects:batch-get`, 저장된 질의 실행·설명, `value-checks`, `sources:check|introspect`, `metrics:query`, `graph-store:query`, `definitions-lineage/what-depends`). API017은 허용 목록과 `x-safe`를, API013은 `required: true`를 확인하고, 새 규칙 API053은 서버의 `api routes --json`이 알려 주는 안전 표시와 계약의 `x-safe`가 같은지 본다.
- 응답 머리글 `Idempotent-Replayed`, `Retry-After`, `RateLimit`(429/503)를 계약에 선언한다. `blockers`, `conflicts`, `problems`는 `Problem.params`의 키로 선언한다.
- **TD-0018**: x-safe 자기 선언 부분만 갚는다. 나머지 둘(`breaks_contract` 이유 40자 제한, Go 부채 첫 줄 `debt-ok` 면제)은 그대로 TD-0018에 남기고 항목의 설명을 줄인다. 새 부채는 만들지 않는다.
- 알려진 한계: 키 저장소는 프로세스 메모리(10분, 10,000개, ADR-0044)라 서버 여러 대에서는 재생이 공유되지 않는다. DB로 옮기는 것은 이번에 하지 않는다.
- CLI는 이미 쓰기 요청마다 새 키를 보낸다. 명령줄 클라이언트는 다시 보내지 않으므로(한 번 시도) 같은 키를 다시 쓸 일이 없다.
- **수집 입구는 키 대신 본문의 id를 쓴다.** 외부 시스템이 밀어 넣는 `POST /v1/ingest/envelopes`는 `capture_id`(필수)로, `POST /v1/sources/{source_id}/datasets/{dataset_id}/change-events`는 변경마다 `event_id`(필수)로 서버가 이미 중복을 거른다(같은 `capture_id`는 한 번만 받고 `duplicate: true`와 만든 실행을 다시 알려 주고, 같은 `event_id`는 한 번만 보관한다). 그래서 이 두 길은 `Idempotency-Key`를 요구하지도 선언하지도 않는다. 이유와 함께 보호 설정의 `own_id_posts`에 적고, 서버의 `ownIDPosts`와 같은지는 API053이, 키 매개변수를 선언하지 않았는지는 API013이 확인하고, 계약 설명이 id가 필수임을 말한다. 밀어 넣는 쪽은 키를 보낼 필요가 없고 id를 정해 두었다가 다시 보낼 때 그대로 쓰면 된다. 웹훅 입구(`hookin`)는 `/v1` 계약 밖에 있고 `Webhook-Id`로 따로 중복을 거른다.

### 결정 5. 계약 언어에 `oneOf`를 더하고, 정의 본문의 호환 규칙을 정한다

ADR-0024 결정 3은 "알파에는 부분집합으로 충분"하다며 `oneOf/allOf/anyOf`를 뺐다. 이제 필요가 생겼다: ADR-0239의 `path` 또는 `follow`, 결정 3의 `items` 또는 `branch_id`. `oneOf` **하나만** 더한다(`allOf`, `anyOf`는 계속 밖이다). 뜻은 "정확히 한 가지에 맞는다".

바꾸는 곳:

- Go 검사기(`contract.SchemaKeywords()`와 검증): 정확히 한 가지 가지에 맞아야 통과
- `harness/config/api-contract.yaml`의 `schema_keywords`(API091과 Go 목록이 같아야 한다)
- `api-surface.ts`: 가지마다 필드를 훑고, 가지에만 있는 필드는 선택으로 본다
- 시험: `validate_test.go`(금지 목록에서 `oneOf`를 빼고 "못 검사하는 것" 사례는 `not`/`anyOf`로 바꾼다), `api-lint.test.ts`(밖 키워드의 예시를 `anyOf`로 바꾼다)
- 웹 생성기(`apps/web/src/api/generator`): 이미 `oneOf`를 합집합 타입으로 읽는다(바꾸지 않는다)
- 정의 종류 스키마 생성기의 "정확히 하나만 있어야 하는 규칙"(ExactlyOne)은 `oneOf`를 처음 쓰는 정의 종류(ADR-0239의 `path`/`follow`)가 들어올 때 더한다

**정의 본문의 호환 규칙.**

| 변경 | 같은 `version`에서 | 방법 |
|---|---|---|
| 선택 필드를 더한다 (기본값이 예전 동작) | 허용 | |
| 필수 필드를 더한다 | 허용하지 않음 | `version`을 올린다 |
| 필드를 없애거나 이름을 바꾼다 | 허용하지 않음 | 먼저 `deprecated: true`로 두고 `:validate` 답에 막지 않는 `notices`(문제와 같은 모양)로 알린 뒤 `version`을 올린다 |
| 필드의 뜻을 바꾼다 | 허용하지 않음 | 새 필드 또는 새 `version`. ADR-0239의 `[?a.b=c]` 해석은 한 번의 예외이며 알림으로 다룬다 |
| 열거 값을 더한다 | 허용(호환) | 예전 서버는 거절한다. 내려받기 한계로 `version --compat`에 쓴다 |
| 모르는 필드 | 계속 거절 | `additionalProperties: false` |

저장된 리비전은 자기 `schema_version`을 그대로 갖는다. 서버는 같은 주 버전 안의 예전 `version`을 읽을 때 해석해서 쓰고, 저장된 문서는 바꾸지 않는다. 카탈로그 `definition-kinds`에 `schema_version`(가장 새 쓰기 버전)과 `readable_versions`를 더한다. 본문 스키마는 요청 본문으로 계약에 들어가므로 필드 제거는 API030이 잡는다.

### 결정 6. 계획 목록(`planned/routes.json`)을 정리한다

- 다른 모양으로 이미 구현된 항목을 뺀다.

| 뺄 계획 | 실제 |
|---|---|
| `GET|POST /v1/branches/{id}/items`, `PATCH|DELETE .../items/{item_id}` | `items:batch` |
| `POST /v1/proposals:from-items` | `POST /v1/proposals`(결정 2) |
| `POST /v1/definition-items:suggest` | `GET .../datasets/{ds}/suggestions` + `:preview` |
| `POST /v1/guard-confirmations` | `sync-runs/{id}:confirm|:discard` |
| `GET /v1/kgs/{kg}/refreshes/{refresh_id}` | `GET /v1/sync-runs/{run_id}` |
| `POST /v1/proposals/{id}/candidate-runs`, `GET /v1/candidate-runs/{run_id}` | `POST /v1/proposals/{id}:dry-run` |
| `/v1/jobs*` 네 개 | 규칙으로 대신한다: 오래 걸리는 일은 자기 자원 + `202` + `Location` + `x-long-running`. `rest-api.md` 3-7을 다시 쓴다 |
| `POST /v1/ops/actions/pause_sources_by_secret/runs` | `secrets/{id}:hold-sources|release-sources` |
| `POST /v1/trial-ingests` | 이 ADR이 실현한다. 구현할 때 계획에서 뺀다 |

- 잘못된 이름을 고친다: `:release:discard`는 `:discard`, `:approve:reject`는 `:reject`, `:rewrap:retire`는 `:retire`.
- 남은 `alpha-1`/`alpha-2` 항목은 `open-beta`로 옮기고 `phases` 설정에서 두 이름을 뺀다(폐쇄 베타는 이미 그것 없이 나갔다). `rest-api-feature-routes.md`를 같이 맞춘다(API040~045).
- 용어집: "트라이얼 수집"의 뜻을 넓히고, "드라이 런"의 API 이름을 실제(`:dry-run`)로 고친다.

## 이 변경에서 한 것과 뒤로 남긴 것

| 결정 | 이 변경 | 뒤로 남은 것 |
|---|---|---|
| 1 총 개수 | 모두 했다: `total_relation`, `total_cap`(`-total-cap`, `limits.total_cap`), 상한에서 멈추는 세기(`find`, 문제 레코드 목록), `counts_by_type`의 선택화와 `count_relation`, API019 쌍 규칙, MCP, 화면의 "10,000+" 표시 | 다른 DB 세기 목록은 메모리 목록이라 상한만 씌웠다(세는 비용은 그대로) |
| 2 쓰기 길 | `apply_mode`, `kind`, `trigger`를 열거형으로 했다 | 일곱 종류의 같은 경로 모양(`source-definitions`, `mapping-definitions`, `saved-queries:validate`), `POST /v1/proposals(:validate)`, `:apply`와 `:validate` 제거와 짧은 길 정책, 한 곳의 쓰기 검사, `include=before`, 단건 ETag, 202의 `Location` |
| 3 트라이얼 수집 | 설계를 확정하고 요구사항(REQ-1513~1520)과 용어집에 적었다 | 구현 전부(`trial-ingests` 경로, 임시 스키마에서 도는 수집 단계, 마이그레이션 0032). 수집 단계가 KG 스키마 이름에 묶여 있어서(읽기는 KG 스키마, 쓰기는 `stage_*`, `calc_*`) 임시 스키마로 돌리려면 읽기와 쓰기의 스키마를 가르는 일이 먼저다 |
| 4 멱등성 키와 `x-safe` | 키 필수(계약과 서버, 한 곳의 확인), `safe_posts` 허용 목록, 수집 입구 두 길은 본문의 id로 거르므로 키에서 뺌(`own_id_posts`), `API017`, `API053`, TD-0018의 `x-safe` 부분을 갚음 | 머리글 선언(`Idempotent-Replayed`, `Retry-After`, `RateLimit`), `Problem.params` 키 선언 |
| 5 `oneOf`와 호환 규칙 | `oneOf`(검사기, 하네스, 표면, 시험) | 정의 본문 호환 규칙의 구현(`notices`, `schema_version`, `readable_versions`) |
| 6 계획 목록 | 모두 했다(`trial-ingests`와 `POST /v1/proposals`는 구현할 때까지 계획에 남겼다) | |

뒤로 남은 변경이 계약을 더 깰 때(`:apply`와 `:validate` 제거, `saved-queries:check` 이름 변경)는 그 변경에서 새 ADR이 `breaks_contract`를 선언한다. 이 ADR의 선언은 이 변경이 실제로 깨는 것만 담는다(`API032`).

**하네스에서 찾은 결함.** 깨는 변경 검사(`API030`~`API032`)는 기준 쪽 계약을 `git show`로 읽는데, 계약이 1 MiB를 넘으면(지금 1.7 MiB) 읽기가 버퍼 한도에서 실패하고 "기준 없음"으로 처리되어 검사가 말없이 돌지 않았다. `harness/src/common.ts`의 `git()`에 버퍼 한도를 올려 고쳤다. 이 수정으로 검사가 실제로 일하게 되어, 아래 표의 깨는 변경이 처음으로 잡혔다.

## 깨는 변경 표

계약 버전은 `1.0.0-alpha.1`이다. 하네스(API030~032)가 잡는 것과 잡지 못하는 것을 나눠 한 표에 모았다. "이 변경" 열이 "예"이고 "하네스가 잡나"가 "예"인 것만 `breaks_contract`에 넣었다(50개: `counts_by_type` 둘과 `Idempotency-Key` 48개).

| 변경 | 하네스가 잡나 | 이 변경 | 바뀌는 쪽 |
|---|---|---|---|
| `POST /v1/definition-items:apply` 제거 | 예 (연산 제거) | 아니오(뒤로) | `POST /v1/proposals` 또는 종류별 모음 |
| `POST /v1/definition-items:validate` 제거 | 예 | 아니오(뒤로) | `POST /v1/proposals:validate` |
| `POST /v1/saved-queries:check` 제거(이름 변경) | 예 | 아니오(뒤로) | `POST /v1/saved-queries:validate` |
| `data.counts_by_type` 필수에서 선택으로 (`queries:find` 200, `objects` 목록 200) | 예 | 예 | 요청할 때만 오므로 소비자가 없을 때를 처리한다 |
| `Idempotency-Key` 선택에서 필수로(안전하지 않은 POST) | 예 | 예 | 일부 길(시크릿 등)은 서버가 키 없이도 받았다. 이제 모두 거절한다. 봉투와 변경 이벤트 받기는 본문의 id(`capture_id`, `event_id`)로 거르므로 키를 요구하는 대신 매개변수 선언을 없앴다(이전에도 읽지 않았고 보내도 무시한다). 하네스는 선언이 사라진 것을 깨는 변경으로 센다 |
| `total`의 뜻: 정확한 값에서 상한 위는 "이상" | 아니오 | 예 | `total_relation`을 본다 |
| `apply_mode` 값 이름이 `auto`/`after_review`로 정리 | 아니오 | 예 | 안쪽 이름(`automatic`, `after_confirmation`)을 쓰던 소비자(화면은 고쳤다) |
| `:apply`의 검토 건너뛰기가 사라짐 | 아니오 (동작) | 아니오(뒤로) | 짧은 길은 서버 정책으로만. 업그레이드 안내는 아래 |
| 브랜치 `items:batch`가 쓸 때 본문을 검사하고 연결 변경에 `run_sources`를 요구 | 아니오 (동작) | 아니오(뒤로) | 예전에는 제안 검사에서 알았다 |
| `x-safe`를 허용 목록으로 계산 | 아니오 | 예 | 계약 작성자 |

`contract_break_reason` 초안(봉인할 때 옮긴다): "정의를 쓰는 길을 제안 경로 하나로 모으면서 검토를 건너뛰던 definition-items:apply와 validate를 없앴고, saved-queries:check를 validate로 바꿨다. 큰 목록의 총 개수는 상한 위에서 이상 값이 되므로 counts_by_type이 요청할 때만 온다. 서버가 이미 요구하던 멱등성 키를 계약도 필수로 한다. 알파 단계라 지금이 가장 싸다."

### 업그레이드 안내와 릴리스 노트 초안

릴리스 노트에 그대로 옮길 수 있는 문구다. 첫 두 줄(`:apply`와 `:validate` 제거, 새 경로)은 쓰기 길을 합치는 뒤 변경에 속하고, 나머지는 이 변경부터 적용된다.

> **깨지는 변경: `POST /v1/definition-items:apply`와 `:validate`가 없어졌습니다.**
> 소스와 매핑을 포함한 모든 정의는 이제 같은 흐름(초안, 검사, 제안, 승인, 병합)으로 씁니다. `:apply`는 서버 설정과 상관없이 스스로 승인하고 병합했는데, 이 검토 건너뛰기가 사라졌습니다.
> - 하나를 바꿀 때: `POST|PUT|DELETE /v1/source-definitions`, `/v1/mapping-definitions`(다른 종류도 각자의 모음). 검사는 같은 경로 끝에 `:validate`.
> - 여러 개를 한 번에 바꿀 때: `POST /v1/proposals`, 검사는 `POST /v1/proposals:validate`.
> - `POST /v1/saved-queries:check`는 `POST /v1/saved-queries:validate`로 바뀌었습니다.
> - 모든 쓰기 POST에 `Idempotency-Key` 머리글(8~128자)이 필수입니다. 서버는 전부터 요구했고 계약만 맞춘 것입니다.
> - `GET /v1/kgs/{kg}/objects`와 `queries:find`의 `counts_by_type`은 요청할 때만 옵니다(`shape=summary`이거나 `counts_by_type=true`). 총 개수 `total`은 10,000을 넘으면 `total_relation`이 `gte`가 됩니다.
> - 실행의 `apply_mode`는 `auto`, `after_review` 두 값입니다.
>
> **혼자 운영하는 배포**는 승인할 다른 사람이 없어 제안이 검토에서 멈춥니다(202). 서버를 `-solo-approval`로 시작하면(관리자가 서버 설정 `solo_approval`을 켜는 것과 같습니다) 승인 능력이 있는 사람 계정이 쓴 변경은 그 자리에서 승인되고 병합됩니다. `-auto-merge`를 같이 켜면 승인 즉시 병합합니다. 켜져 있는 동안 승인 감사 기록에 `solo_approval`이 표시되고 헬스에 경고가 보입니다. 서비스 계정은 어느 설정에서도 스스로 승인하지 못합니다. 자동화(스크립트, 에이전트)는 제안을 만들고 사람이 승인하는 흐름으로 바꿔야 합니다.

## 맞물리는 점

| 결정 | 이 ADR이 맡는 것 | 그쪽이 맡는 것 |
|---|---|---|
| ADR-0237 (선언 지문, `decl_rev`, `ReviewDigest`, 실행 막힘) | 트라이얼은 지문을 읽기만 한다. `because: declaration_changed`로 보인다 | 지문 계산, 실행을 막는 이유 |
| ADR-0238 (실패 원인) | 트라이얼 결과가 `end.cause`, `samples`를 그대로 쓴다. 공유 보고 스키마에는 필드를 더하지 않는다 | 원인 글, 표본, 안전장치 이유 |
| ADR-0239 (HTTP 소스) | 트라이얼 한도는 소스 한도의 상한을 넘지 않고, 요청 예산을 같이 쓴다. `path`/`follow`는 `oneOf`로 쓴다 | 소스 정의 형식, 속도 한도, 재시도 규칙 |
| ADR-0240 (보존) | 트라이얼 행의 24시간 만료는 자체 `expires_at`이다 | 보존 기간과 `history_floor`, 410 |
| ADR-0014 결정 7 | 트라이얼 수집의 권한 기준을 그대로 쓴다 | |
| ADR-0242 (중복 관리, 다음 작업) | 결과의 `possible_overlaps[]` 자리를 비워 둔다 | 항목의 모양과 채우는 방법 |

## 이번에 하지 않음

새 부채로 쌓지 않는다. 항목마다 누가 맡거나 왜 미루는지 적는다.

| 항목 | 이유 |
|---|---|
| `accept` 범위, 문제 레코드의 `reason_code`, `reread_because` (B1, B5, B8, B12) | ADR-0237/0238의 몫이다 |
| 기록 보존과 410 (B6) | ADR-0240의 몫이다 |
| `reach`/`neighbors` 요약과 "잘림 대 오류" 모순 (B7) | 질의 실행기의 예산 설계와 함께 한다. 나중에 더해도 호환된다 |
| `definition-sets` 목록·차이·개요 (B11) | 읽기만 더하는 일이라 급하지 않다. `before` 포함만 이번에 한다 |
| 경보 `allowed_actions`, 토큰·문제·헬스의 ETag (B13 나머지) | 위험이 낮다. 단건 ETag는 네 곳만 먼저 한다 |
| `links/{id}`, 비밀 사용처, 유효 권한, `ops/diagnose`, 지표 집계 (B16) | 각각 요구사항을 먼저 정해야 한다 |
| 실행 목록 필터 (B17) | 쓰는 곳이 아직 없다 |
| `change-events`의 202에 `Location` | 받아 둔 사건은 따로 읽을 자원이 없다 |
| 멱등성 키 저장소를 DB로 | 독립된 일이다. 하게 되면 새 마이그레이션을 쓴다 |
| 저장된 레코드로만 하는 트라이얼 | 원격 부하 0이라 좋지만 범위가 다르다 |
| 트라이얼 결과의 `possible_overlaps[]`를 채우는 일 | ADR-0242(중복 관리)의 몫이다. 이번에는 빈 목록 |
| 타입별 정확한 카운터 | 위 기각 표 참고 |
| 단건 경로의 에이전트 필드 | 여러 정의 경로(`POST /v1/proposals`)에서만 받는다 |
| 여러 소스가 같은 원격 호스트를 쓸 때 속도 한도 합치기 | ADR-0239의 몫이다 |

## 이유와 대안

- **정의를 쓰는 길**: 종류마다 길이 달라서 소비자(화면, CLI, 에이전트)가 같은 일을 여러 번 만들었고, 한 길(`:apply`)은 정책 검사 없이 검토를 건너뛰었다. 길은 하나, 짧은 길은 서버 정책으로 두면 계약, 감사, 위험 등급이 한 곳에서 일관된다. 대안으로 `:apply`를 남기고 정책 검사를 붙이는 안은 길이 둘로 남는 문제가 그대로여서 기각했다.
- **트라이얼의 자원 이름**: `trial-runs`가 아니라 `trial-ingests`다. 용어집이 "시험 수집"을 쓰지 말라고 하고, 계획에 같은 이름이 있다.
- **트라이얼을 후보 정의 없이 `source_id`만으로 받는 안**: 저장하기 전 초안을 보려는 목적과 맞지 않아 기각.
- **`oneOf` 대신 필드 두 개와 "둘 중 하나만" 서버 검사**: 계약 문서가 규칙을 말하지 못하고 생성기가 합집합을 알 수 없다. 그래서 언어를 넓힌다(하나만).
- **짧은 길을 호출자가 고르게 하는 안**: 같은 요청이 배포마다 다른 일을 하게 되어 정책 우회가 된다. 기각.

## 결과

### 요구사항 배정 (REQ-1500~1529)

| 번호 | 내용 |
|---|---|
| 1500~1504 | 총 개수: `total_relation`, `total_cap`, 요청할 때만 오는 `counts_by_type`, API019 쌍 규칙, MCP `kg_find` |
| 1505~1512 | 정의 쓰기: 일곱 종류가 같은 경로 모양, 여러 정의 제안, 한 곳의 쓰기 검사, `:apply` 제거와 짧은 길 정책, 브랜치 쓰기 검사와 `before`, 연결 변경 능력 통일, 동시 수정 보호 설명과 ETag, 열거형 |
| 1513~1520 | 트라이얼 수집: 자원과 후보, KG에 쓰지 않음, 한도, 권한, 원격 보호, 임시 스키마와 실제 실행과의 배타, 보고 모양과 요약 두 번 계산, 보관·사건·감사 |
| 1521~1524 | 멱등성과 안전: 키 필수, 라우터 표시와 감싸는 처리, 허용 목록과 API017/API053, 머리글 선언과 202 `Location` |
| 1525~1527 | `oneOf`의 세 소비처, 본문 호환 규칙, 카탈로그 `schema_version` |
| 1528~1529 | 계획 목록 정리, 기능 표 맞춤 |

마이그레이션은 0032 하나(`trial_ingest` 표)다.

### 구현 순서(제안)

1. 계약 언어: `oneOf`(검사기, 하네스, 웹 생성기, 시험)
2. 총 개수와 `counts_by_type`
3. 쓰기 길 통합: 종류별 모음, 제안 경로, 한 곳의 쓰기 검사, `:apply` 제거, 열거형, ETag
4. 멱등성 키 필수와 `safe_posts`, API053, TD-0018 줄이기
5. 트라이얼 수집(ADR-0237/0238/0239의 구현 위에서)
6. 계획 목록과 문서 정리

### 알려진 한계와 열린 질문

- 트라이얼 한도 숫자는 가정이다. 구현 전에 대표 소스로 재서 정한다.
- 임시 스키마를 만들고 지우는 비용과 권한이 필요하다(데이터베이스 사용자에게 스키마를 만들 권한). 권한이 없는 배포에서는 트라이얼이 거절된다.
- `:apply`를 없애면 검토 없이 쓰던 호출자가 `solo_approval` 설정에 기대게 된다. 그 설정이 없는 배포는 승인이 필요해진다(의도한 동작).
- 키 저장소가 프로세스마다 따로라 서버 여러 대에서는 재생이 공유되지 않는다.
- 상한 위의 타입별 개수는 "이상"만 알 수 있다.
- 계획 목록의 단계를 `open-beta`로 옮기는 것은 일정 약속이 아니라 "아직 단계가 정해지지 않았다"는 표시다.
