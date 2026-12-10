---
title: ADR-0213 호출자가 무엇을 보는지의 판정은 하나다 - KG, 출처, 타입, 객체를 모든 읽기 입구가 같은 함수로 판정한다
kind: decision
status: active
enforced_by:
  - backend/internal/access/one_judgement_test.go
  - backend/internal/kgread/one_judgement_test.go
  - backend/internal/kgread/cypher_test.go
  - backend/internal/kgsql/parity_grade_test.go
  - backend/internal/httpapi/kg_scope_rest_test.go
  - backend/internal/httpapi/events_scope_test.go
  - backend/internal/httpapi/source_scope_rest_test.go
  - backend/internal/httpapi/definition_scope_rest_test.go
  - backend/internal/httpapi/read_budget_rest_test.go
  - backend/internal/ingest/declared_mask_test.go
  - backend/internal/query/diff_attr_test.go
touches_protected:
  - docs/design-docs/adr/0204-row-scope-object-conditions-read-by-security-views-and-one-judgement.md
  - docs/design-docs/adr/0207-falkordb-on-both-lines-without-reading-error-words.md
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/kg-mcp.md
  - docs/guides/operate-the-server.md
amends:
  - adr: "0204"
    what: 객체 조건이 있는 호출자에게 KG 변경 이벤트를 어떻게 줄지 정하고, 등급이 한 값이 아닌 호출자의 읽기 길을 정한다
  - adr: "0207"
    what: 결정 14(c)의 "MCP와는 따로 센다"를 고쳐 REST와 MCP가 시간당 읽은 객체 수를 함께 센다
amends_tests: []
decision_hash: 595aaf7a033311af
---
# ADR-0213 호출자가 무엇을 보는지의 판정은 하나다 - KG, 출처, 타입, 객체를 모든 읽기 입구가 같은 함수로 판정한다

## 맥락

내장 읽기(찾기, 가져오기, 이웃)는 호출자의 부여로 타입과 등급과 객체 조건을 판정하지만, 같은 부여를 어떤 입구는 보지 않았다. 범위 밖 KG는 목록과 상세에 보였고 객체 읽기는 "빈 결과와 메타데이터"로 답했으며, 이벤트와 실행 기록, 소스 정의, 소스 표본, 흔들림, `kg_schema`, 버전 차이가 각자 다르게 판정하거나 판정하지 않았다. 시간당 읽은 객체 수 한도는 MCP에만 있었고, 같은 토큰으로 REST를 쓰면 피할 수 있었다.
새 판정 장치를 만들지 않는다. 있는 `access.ReadAccess`, `model.RowScope`, `kgread.ObserveScope`, `query.ReadFilter`를 넓혀 입구마다 그것을 부른다.

## 결정

1. **KG 범위는 한 질문이다.** 호출자의 부여가 닿지 않는 KG는 없는 KG와 같다(`ReadAccess.Any()`가 거짓). `kgread.Service`의 `seen`(읽기 권한과 "그 KG 안에 있는가")이 모든 읽기의 첫 질문이고, 목록은 `SeesKG`, 상세는 `CheckKG`가 같은 판정을 쓴다. 범위 밖 KG는 목록에서 빠지고 상세, 버전 목록, 객체 읽기, 스키마, 버전 차이, 흔들림, 관측, 도달은 모두 `not_found.resource`(404)다. 존재하지 않는 KG와 같은 답이라 존재도 드러나지 않는다. 부여가 없는 설치와 호출자는 전과 같다. KG의 이름은 id, 이름, 별칭(`main`) 모두 같은 KG로 본다.
2. **이벤트는 KG와 출처와 타입을 먼저 판정한다**(REQ-1231). 이벤트의 `kg`는 `GrantedIn`(그 KG에 효력이 있는 부여가 있는가. 출처만 가진 부여도 센다. 출처의 실행은 그 KG의 것이기 때문이다)으로, `source_id`는 소스 범위(결정 3)로 판정하고 밖이면 보내지 않는다. 스트림, 목록, `since`가 같은 `see()`를 쓴다. 개수 없는 `kg_changed`(휘발성 값과 변경 번호만 있는 변경)는 "무언가 바뀌었다"는 말 자체가 숨겨진 객체의 변경을 알리므로 **KG를 통째로 읽는 호출자(`ReadFilter.Exact()`)에게만** 준다. 타입으로 잘린 호출자와 객체 조건이 있는 호출자는 받지 않고, 개수 있는 변경은 지금처럼 읽을 수 있는 타입의 개수만 남기며 조건이 있는 호출자는 실패 쪽(fail closed)으로 판정한다(ADR-0204 결정 7).
3. **소스 범위는 소스 정의와 실행 기록의 읽기를 덮는다**(REQ-1232, access-control.md 5-1). 소스 목록과 상세, 실행 목록과 상세, 정의 항목(소스 종류), 계보의 소스 노드와 간선, 계보의 `what-depends`와 `trace`, 소스 후보와 매핑 제안, 타임라인은 `GrantAuthorizer`의 소스 판정(`AbilityReadDefinitions`)을 쓴다. 밖이면 404다. 실행은 그 소스를 덮고 그 KG에 효력이 있는 부여가 있어야 보인다. 실행 보고서의 타입별 개수(`diff.tally`)와 안전 장치의 `mass_loss`는 이벤트의 개수와 같은 규칙(`tallyShown`)으로 남긴다. 객체 개수는 읽을 수 있는 타입만, 링크 개수는 KG를 통째로 읽는 호출자만 본다. 정의 상태(`definitions-status`)의 KG 목록은 결정 1로 거른다. 변경 시험(dry-run)의 객체 개수와 링크 개수도 같은 규칙으로 거르고 합계를 다시 낸다. 레코드 문제(`record-problems`)는 객체 값을 담으므로 소스 범위에 더해 KG를 통째로 읽어야 한다. 아니면 `permission.not_in_scope`(`no_whole_read`)이다. KG 범위는 소스, 정의, 부여 같은 배포 전체의 것에는 적용하지 않는다.
4. **소스 `:introspect`의 표본은 열의 민감도로 가린다**(REQ-1233). 소스 정의가 선언한 열의 민감도(`Column.Sensitivity`)가 `open`인 열만 값을 보여 주고 `restricted`와 `confidential`은 가린다. 이름이 비밀(`secret`, `token` 등)인 열은 어떤 선언이어도 가린다. **선언이 없는 열의 기본값**: 그 데이터셋의 어느 열도 민감도를 선언하지 않았으면(초안) 보여 준다(사람이 읽고 분류하려면 값을 봐야 한다). 하나라도 선언했으면 선언 없는 열은 아무도 판정하지 않은 열이므로 가린다. 통계도 보이는 열만 센다.
5. **흔들림은 타입으로 거른다**(REQ-1234). `query.Engine.Flapping`이 `ReadFilter`를 받아 읽을 수 없는 객체와 호출자의 한도를 넘는 속성의 쌍을 세지 않는다. 읽기 권한이 전체가 아니면 `flapping` 수는 호출자가 보는 쌍의 수이고, 판정하지 못한 쌍이 남으면 `truncated`다.
6. **등급 판정은 한 곳이고 경로가 달라도 같다**(REQ-1235). `ReadAccess.Uniform()`이 참이면(한 등급이 모든 객체의 등급이다) 내장 읽기는 SQL 길(`kgsql`)을 쓰고, 아니면(타입이나 조건 부여의 한도가 전체 부여보다 높다) 객체마다 그 객체를 덮는 부여 가운데 가장 높은 한도로 읽는 스냅샷 엔진을 쓴다. 이로써 찾기, 가져오기, 이웃과 버전 차이가 같은 객체에 같은 등급을 준다. 질의 스키마를 쓰는 길(자유 SQL, 저장한 질의, 도달, Cypher)은 한 질의가 한 등급이므로 전과 같이 부여의 가장 낮은 한도(조건이 있을 때)나 전체 읽기 부여의 한도로 돈다. `kg_schema`(MCP)와 `GET /v1/kgs/{kg}/schema`는 호출자의 `observe.Scope`를 받아 호출자가 볼 수 있는 속성만 보여 준다(`SeesAttribute`).
7. **버전 차이에서 가려진 속성은 등급도 감춘다**(REQ-1236). 호출자의 한도 위의 속성은 `changed`, `added`, `removed`와 `masked: true`만 말하고 전후 값, 등급, 근거, `grade_changed`를 모두 비운다. 등급만 바뀐 변경을 `grade_changed`로 알리면 값이 그대로라는 것이 드러나기 때문이다.
8. **읽은 객체 수의 시간당 한도는 REST와 MCP가 함께 센다**(REQ-1237, ADR-0207 14(c)를 고친다). 서버 하나가 `kgread.AccountLimits` 하나를 만들어 MCP, REST 내장 읽기, 값 확인, 버전 차이, 저장한 질의와 자유 질의의 실행, REST Cypher가 같은 것을 쓴다. 같은 토큰으로 입구를 바꿔도 한도를 피하지 못한다. 기본값은 MCP와 같고(`-mcp-*` 플래그) 한도를 넘으면 `rate_limited.compute_budget`(429)에 `Retry-After`를 준다. REST는 시간당 객체 수만 이 한도로 세고(`AccountLimits.Budget`), 동시 호출과 분당 호출은 지금처럼 입구마다 따로 센다(REST는 자기 한도가 있다).
9. **FalkorDB Cypher는 객체 조건만 가진 호출자를 거절한다**(ADR-0207 14(a), REQ-1182). 그래프에는 행 범위가 없으므로 `CypherGrade`가 `permission.not_in_scope`(`no_whole_read`)로 거절한다는 시험을 더한다(`kgread/cypher_test.go`).
10. **두 읽기 엔진의 동치를 시험이 지킨다**(REQ-1238, `kgsql/parity_grade_test.go`). (등급 열림, 제한, 비밀) x (모든 타입, 일부 타입) x (여러 쪽)에서 SQL 길과 스냅샷 엔진의 찾기, 가져오기, 이웃이 같은 객체와 같은 값을 준다. 아래의 의도한 차이만 정규화하고 그 밖의 차이는 실패다.

### 의도한 두 엔진의 차이

| 차이 | SQL 길(`kgsql`) | 스냅샷 엔진 |
|---|---|---|
| 한도 위의 속성 | 열이 없다(REQ-253) | `masked: true` |
| 숨겨진 객체의 흔적 | 메타에 `hidden`이 없다(REQ-590) | 메타에 `hidden`, `via_hidden` |
| 다단계 걸음이 숨겨진 객체를 만나면 | 조건이 있는 호출자의 걸음은 거기서 멈춘다(ADR-0204 결정 4) | 건너가고 `via_hidden`으로 표시한다 |
| 가져오기의 `valid.to_change_seq` | 주지 않는다 | 준다 |
| 한 호출의 등급 | 질의 스키마 하나(부여의 한 한도) | 객체마다 덮는 부여의 가장 높은 한도 |
| 한도보다 긴 이웃 목록 | 자르는 순서가 다르다 | 자르는 순서가 달라 남는 링크가 다를 수 있다(전체 목록은 같다. 시험은 전체 목록으로 맞춘다) |
| 기다림, 한도, 감사 기록 | 길마다 따로 구현했고 같은 시험으로 맞춘다 | 같다 |

## 이유

- 입구마다 판정을 다시 쓰면 입구 하나를 더할 때마다 빠진다. 감사에서 나온 빈틈(B1, B2, B3, B4, B5, B12, B13, C1, R2-09)은 모두 "그 입구가 판정을 부르지 않았다"는 같은 원인이다.
- 범위 밖 KG를 404로 답하면 없는 KG와 구별되지 않아 존재를 알리지 않는다.
- 개수 없는 변경 이벤트를 전체 읽기 호출자에게만 주면 숨겨진 객체의 변경 여부가 새지 않는다. 일부만 읽는 호출자는 읽을 수 있는 타입의 개수가 있는 이벤트로 변화를 안다.

## 한계(알려 둔 것)

- 실행 보고서의 집계(`identify`, `recompute`, `links`, `diff.rows`)는 타입으로 나뉘어 있지 않아 거르지 않는다. 타입별 `tally`와 `mass_loss`만 거른다.
- 소스 종류가 아닌 정의 항목(매핑, 오버레이, 저장한 질의 등)과 소스가 없는 계보 노드는 지금처럼 역할만으로 판정한다. `what-depends`의 `readers`(감사 기록에서 옴)도 거르지 않는다.
- 소스 부여만 가진 호출자는 KG 목록과 `kg_changed` 이벤트를 보지 못하고(읽을 객체가 없다) 실행과 소스는 본다.
- 레코드 문제는 KG를 통째로 읽는 호출자만 본다.
- 등급이 한 값이 아닌 호출자는 객체마다 읽는 엔진을 써서 SQL 길보다 느리다. 이 호출자는 드물다.

## 대안과 기각 사유

- 읽기 입구마다 판정을 복사한다: 지금의 빈틈이 생긴 방식이다. 기각.
- 개수 없는 변경 이벤트에 "무언가 바뀜"만 주고 객체 조건 호출자에게도 보낸다: 숨겨진 객체의 변경 여부가 새므로 기각.
- 시간당 한도를 REST에 따로 둔다: 같은 토큰으로 입구를 바꾸면 두 배를 읽는다. 기각.
- 선언 없는 열을 항상 가린다: 초안 소스의 표본이 전부 가려져 사람이 열을 분류하지 못한다. 기각.

## 결과

마이그레이션은 없다. 계약(OpenAPI)에는 새 경로가 없고 읽기 경로의 404와 429 응답과 차이 속성의 설명이 바뀐다.
