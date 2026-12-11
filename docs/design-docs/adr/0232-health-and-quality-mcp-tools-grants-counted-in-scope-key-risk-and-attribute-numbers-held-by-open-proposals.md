---
title: ADR-0232 헬스·품질 MCP 툴, scope key 변경의 위험 판정에 쓰는 부여 수, 열린 제안이 잡은 속성 번호 예약
kind: decision
status: active
enforced_by:
  - backend/internal/mcpapi/tool_observe_test.go
  - backend/internal/contract/mcp_test.go
  - backend/internal/mcpapi/tools_test.go
  - backend/internal/proposalcheck/proposalcheck_test.go
  - backend/internal/access/grants_conditions_test.go
  - backend/cmd/praxium/attr_reserve_test.go
touches_protected:
  - harness/config/architecture.yaml
  - docs/design-docs/adr/0190-mcp-tools-for-reading-the-kg-and-the-saved-queries.md
  - docs/design-docs/adr/0203-data-observability-base-signals-health-quality-objectives-and-one-scope.md
  - docs/design-docs/adr/0217-stale-graph-refused-and-made-again-at-once-whole-kg-fields-for-whole-readers-risk-grades-of-scope-key-and-source-switch.md
  - docs/design-docs/adr/0222-definition-bodies-in-the-contract-catalogs-validate-writes-etag-and-history-of-every-definition-kind.md
updates_docs:
  - docs/design-docs/kg-mcp.md
  - docs/guides/connect-agents.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-definitions.md
amends:
  - adr: "0190"
    what: MCP의 기본 툴이 일곱에서 아홉이 된다. `kg_health`, `kg_quality`가 더해진다
  - adr: "0203"
    what: 결정 10이 미룬 MCP 툴 `kg_health`, `kg_quality`를 만든다
  - adr: "0217"
    what: 결정 4가 미룬 일, 곧 scope_key를 쓰는 부여의 수를 위험 이유에 적는다
  - adr: "0222"
    what: 타입 오버레이의 새 속성 번호를 열린 제안이 잡은 번호 위에서 준다
amends_tests: []
decision_hash: 90a1bb11921bbec0
---
# ADR-0232 헬스·품질 MCP 툴, scope key 변경의 위험 판정에 쓰는 부여 수, 열린 제안이 잡은 속성 번호 예약

## 맥락

앞선 결정 셋이 "다음에"로 남긴 일 셋이다. (1) ADR-0203은 `queries:health`, `queries:quality`를 만들고 MCP 툴은 기본 툴 목록(ADR-0190)을 바꾸는 결정이라 미뤘다. (2) ADR-0217은 scope key를 쓰는 부여의 수를 위험 계산이 세지 않았다. (3) ADR-0222의 타입 오버레이 쓰기는 열린 제안 둘이 같은 속성 번호를 잡을 수 있었고 병합 검사만 막았다.

## 결정

1. **기본 툴이 아홉이 된다.** `kg_health`와 `kg_quality`를 더한다(ADR-0190 결정 1의 기본 툴 일곱에 둘). 이름, 설명, 입력과 출력 스키마는 계약 파일 `contract/mcp/tools.json`에 두고 등록부와 대조한다. 두 툴도 읽기 전용이고 `kg`(기본 `main`)와 `detail`을 받는다. 에이전트가 데이터가 믿을 만한지(어느 소스가 실패했는지, 채움 비율이 떨어졌는지)를 읽기 툴의 `meta.health_hint`가 가리킨 뒤에 바로 물을 수 있게 하려는 것이고, 이것이 기본 툴 목록을 바꾸는 이유다. 저장한 질의의 툴과 달리 이 둘은 기본 목록에 언제나 있고, 관측성을 갖추지 않은 서버는 `server.unavailable`(이유 `observability_not_served`)로 답한다.
2. **같은 유스케이스를 부른다.** `kg_health`는 `kgread.Service.AskHealth`, `kg_quality`는 `AskQuality`를 부른다(REST의 `queries:health`, `queries:quality`와 같다). 인자는 그 본문의 필드와 이름이 같다. `kg_health`는 `resource_kind`와 `resource_id`(함께), `resource_kinds`, `states`, `include`, `limit`(1~500, 기본 100)이고 `detail: full`은 자원 하나를 지목했을 때 `include: [downstream]`과 같다. `kg_quality`는 `metrics`, `resource_kind`와 `resource_id`(함께), `since`, `until`, `limit`(자원마다 점 수, 기본 50), `compare`다.
3. **읽기 범위는 REST와 한 곳이다.** 범위는 `kgread.Service.ObserveScope`가 읽기 필터(부여와 MCP의 등급 상한)에서 만들고, 두 툴은 이것을 다시 만들지 않는다. 그래서 REST와 같게 보이는 타입만 보이고, 숨긴 것은 없는 것과 같으며(`not_found.resource`), 범위 전체를 읽지 않는 호출자에게는 `meta.some_hidden`만 알리고 `hidden_count`는 주지 않는다. 객체 조건으로 타입의 행이 갈린 호출자가 그 타입의 개수·비율을 자원과 함께 지목하면 `permission.not_in_scope`(이유 `row_scope_aggregate`)로 거부하고, 목록에서는 그 지표를 뺀다(ADR-0203 결정 12).
4. **한도와 감사는 다른 툴과 같다.** 한도는 호출 전체를 지나는 `runLimited`가 건다: 동시 호출과 분당 호출을 세고, 시간당 읽은 객체 수가 찼으면 `rate_limited.compute_budget`으로 거절하며, 부른 뒤에는 돌려준 항목 수를 센다(`kg_health`는 자원 수, 자원 하나면 1, `kg_quality`는 잰 시점과 계열의 점 수). 감사(`mcp_read`)도 같은 `logRead`가 한 줄 남긴다(도구 이름, KG, 건수, 값 없음). 답이 `MaxResultBytes`(32KiB)를 넘으면 `limit`을 반으로 줄여 다시 묻고(바이트로 자르지 않는다) 자르면 `meta.truncated`와 `next`가 알린다. 자원 하나의 `downstream`이 너무 크면 그것을 빼고 `next`가 알린다. REST의 헬스·품질 경로는 지금까지 읽은 수를 세지도 읽기 기록에 남기지도 않았고 이번에도 그대로 둔다(따로 정할 일).
5. **scope key를 쓰는 부여의 수가 위험 이유에 든다.** 타입 오버레이의 변경이 scope key를 켜거나 끄거나, scope key 속성을 지우거나 이름을 바꾸거나, scope key가 있는 오버레이를 더하거나 지우면, 그 이름을 객체 조건(`object_conditions`)으로 쓰는 지금 유효한 부여(취소되거나 만료된 것은 뺀다. 한 부여가 이름 둘을 쓰면 한 번만 센다)의 수를 `proposalcheck`가 이유에 적는다. 부여가 하나라도 있으면 등급은 R3 이상이고 하한(floor)이다(누가 무엇을 보는지가 바뀌므로 KG의 내용과 상관없다). 이미 R3인 켜기, 속성 지우기, 오버레이 지우기는 그 이유에 수를 덧붙이고, R2인 끄기는 이유(`scope_key_off`)를 둔 채 R3이 되며, R1이던 이름 바꾸기는 새 이유 `scope_key_grants`를 받는다. 이름을 바꾸면 옛 이름과 새 이름을 함께 센다(옛 이름을 쓰던 부여는 덮지 못하게 되고 새 이름을 미리 쓴 부여는 덮기 시작한다). 그 이름을 쓰는 부여가 없으면 종류만으로 정한 등급(ADR-0217)을 그대로 둔다. 세는 일은 입력의 함수 `Input.ScopeGrants`(포트)로 받고 `proposalcheck`는 `access`를 가져오지 않는다. 조립 지점(`cmd/praxium/changesrisk.go`)이 `access.GrantStore.ListGrants`로 부여를 한 번 읽어 `access.CountNamingCondition`으로 센다(오버레이 항목이 있을 때만 읽는다). 부여를 읽지 못하면 등급을 낮추지 않도록 오류로 돌려준다. 부여를 읽을 수 없는 서버(내장 인증이 없는 서버)는 세지 않고 종류의 등급만 쓴다.
6. **새 속성 번호는 열린 제안이 잡은 번호 위에서 준다.** 번호를 주는 `nextNumber`(`praxium model apply`와 `/v1/type-overlays`가 같이 쓴다)가 장부의 카운터와 머리 모델의 다음 번호 외에, 열린 브랜치의 타입 오버레이 항목이 가진 가장 큰 조직 속성 번호(100000 이상) 다음 번호도 본다. 셋 가운데 가장 큰 값을 준다. 예약 표를 따로 두지 않고 열린 브랜치를 읽는다(제안이 닫히거나 병합되면 번호는 저절로 풀리거나 카운터가 올라간다). 병합 때의 번호 겹침 검사는 그대로 두며 마지막 방어다. 같은 제안을 다시 써서 새 번호를 다시 받으면 앞의 번호가 비는데, 번호는 넉넉하고 빈 번호는 해가 없다.
7. **구조.** `adapter.mcp`의 테스트가 `core.observe`를 가져올 수 있다(`test_may_import`, 관측성을 가진 읽기 세계를 만들려면 필요하다). 마이그레이션은 없다.

## 이유

- 에이전트에게 헬스를 읽을 길이 없으면 힌트(`health_hint`)를 보고도 원인을 물을 수 없다. 두 툴은 REST가 이미 가진 두 질의의 얇은 어댑터이고, 범위와 한도와 감사를 새로 만들지 않아야 REST와 어긋나지 않는다.
- 부여의 수를 이유에 적는 것은 사람이 "이 변경이 누구의 읽기를 바꾸는지"를 보고 판단하게 하는 일이다. 켜기와 끄기만이 아니라 이름 바꾸기와 지우기도 같은 효과(부여가 덮는 범위가 바뀐다)라서 같이 센다. 부여가 없으면 사람을 더 부르지 않아 승인 피로를 피한다(ADR-0217 대안과 같은 이유).
- 열린 브랜치를 읽는 쪽이 예약 표보다 낫다. 표는 제안을 닫을 때 번호를 풀어 주는 일을 따로 맡아야 하고 어긋날 수 있는데, 열린 브랜치는 이미 진실의 원천이다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 도구 이름을 하나(`kg_observe`)로 합친다 | 두 질의는 인자와 출력이 다르다. 합치면 입력 스키마가 분기되어 모델이 쓰기 어렵다 |
| REST의 헬스·품질 경로에도 읽은 수 한도를 건다 | 화면과 명령줄의 동작이 바뀌는 일이라 따로 정한다(ADR-0190 결정 7과 같은 이유) |
| 부여의 수가 0이어도 이름 바꾸기를 R2로 올린다 | 아무것도 깨지지 않는데 사람을 부른다. 부여가 있을 때만 R3이다 |
| 속성 번호 예약 표를 새 테이블로 둔다 | 마이그레이션과 해제 책임이 생긴다. 열린 브랜치의 항목이 이미 같은 정보다 |

## 결과

- REQ-1340, 1341, 1342(MCP 툴), REQ-1343(위험 이유의 부여 수), REQ-1344(번호 예약)를 닫고, REQ-187의 "MCP 툴은 아직"을 지운다.
- 못 한 것: REST의 헬스·품질 읽기에 한도와 읽기 기록을 거는 일, 수가 아니라 부여의 목록을 이유에 담는 일(수만 적는다).
