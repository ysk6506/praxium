---
title: ADR-0217 낡은 그래프는 읽지 않고 바로 다시 만든다, KG 전체의 변동은 통째로 읽는 호출자에게만 준다, scope_key와 소스 켜기·순위의 위험 등급을 올린다
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/falkorstale_test.go
  - backend/internal/httpapi/kg_whole_fields_test.go
  - backend/internal/proposalcheck/proposalcheck_test.go
touches_protected:
  - docs/design-docs/adr/0207-falkordb-on-both-lines-without-reading-error-words.md
  - docs/design-docs/adr/0208-saved-query-rest-save-by-proposal-query-approval-scope-sensitivity-grade-candidate-values-broken-queries-lineage.md
  - docs/design-docs/adr/0213-one-judgement-of-what-a-caller-sees-kg-source-type-and-object-on-every-read-entry.md
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/falkordb-graph-schema.md
  - docs/design-docs/definitions-at-agent-scale.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-operations.md
decision_hash: c9a11e4906dab229
amended_by:
  - adr: "0232"
    what: 결정 4가 미룬 일, 곧 scope_key를 쓰는 부여의 수를 위험 이유에 적는다
---
# ADR-0217 낡은 그래프는 읽지 않고 바로 다시 만든다, KG 전체의 변동은 통째로 읽는 호출자에게만 준다, scope_key와 소스 켜기·순위의 위험 등급을 올린다

## 맥락

3차 점검(R3-01, R3-02, R3-12, R3-17)이 세 가지를 찾았다. (1) 속성의 민감도를 올리면 FalkorDB 복사본의 속성 집합이 바뀌는데, 그래프를 고치는 때가 "다음에 성공한 소스 수집" 하나뿐이라 그 전까지 Cypher로 옛 값이 읽힌다(첫 적용 보류로 수집이 멈추면 며칠이 된다). (2) KG 상세, 목록, 버전 목록이 타입이나 행 조건으로 좁은 호출자에게도 KG 전체의 변경 번호와 해시와 복사 건수를 주어, ADR-0213 결정 2가 이벤트에서 막은 정보("무언가 바뀌었다")를 REST 자원이 그대로 준다. (3) `scope_key`를 켜고 끄는 일과 소스의 `rank`·`disabled` 변경이 위험 등급 R1이라 사람이 보지 않는다.

## 결정

1. **낡은 그래프는 정의가 바뀌는 때 바로 다시 만든다**(ADR-0207 결정을 고친다). 서버가 쥔 정의가 바뀔 때(병합, 따라가기의 묶음 교체)와 시작할 때, KG마다 지금 복사해야 할 속성 집합의 해시(`falkorsink.CopiedHashOf`)를 그래프 메타 노드의 `copied_hash`와 견준다. 다르면 그 KG의 그래프를 "낡음"으로 표시하고(`graph_export.stale`) 소스 수집을 기다리지 않고 전체 다시 만들기를 시작한다. 서버는 한 대이므로 진행 중인 복사와는 기존 KG별 잠금이 차례를 지킨다. 다시 만들기가 이미 돌고 있었다면 그것은 옛 집합으로 시작했으므로 끝난 뒤 한 번 더 한다. 첫 적용이 검토를 기다려 수집이 멈춘 소스가 있어도 이 정리는 일어난다(수집과 무관하다).
2. **다시 만들기가 끝나기 전에는 낡은 그래프를 읽지 않는다.** Cypher 읽기(REST `graph-store:query`, MCP `kg_cypher`는 같은 책상 `cypherDesk` 하나다)는 메타 노드의 `copied_hash`가 지금의 집합과 다르면 그래프에 질의를 보내지 않고 `conflict.state_not_allowed`(이유 `graph_rebuilding`, `retry_after_seconds`와 `Retry-After` 15초)로 거절한다. 비교는 읽을 때마다 하므로(서버가 정의를 따라가기 전에 다른 프로세스가 병합한 경우, 정리가 실패한 경우도) 정의가 바뀐 시점과 정리 시점 사이에 틈이 없다. 읽기가 낡음을 보면 다시 만들기가 돌고 있지 않을 때 그것을 시작한다(같은 KG에 30초에 한 번까지). 순서는 자격이 먼저다: 등급이 모자란 호출자는 전과 같이 `permission.not_in_scope`로 거절되고 이 판정과 다시 만들기를 일으키지 않는다. 해시가 없는 옛 그래프도 낡음이다(ADR-0207의 "한 번 다시 만든다"와 같다). 그래프 저장소의 상한을 바꾼 경우(`reload_required`)도 집합이 바뀌므로 같은 길을 탄다.
3. **KG 전체의 변동은 KG를 통째로 읽는 호출자(`ReadAccess.Whole()`, 곧 `ReadFilter.Exact()`)에게만 준다**(ADR-0213 결정 2와 같은 기준). 타입이나 행 조건으로 좁은 호출자의 응답에서 아래 필드는 **빠진다**(계약에서 선택 필드). 이 호출자의 범위에서 의미 있는 대체 값은 없어서(범위 안의 마지막 변경 번호는 읽을 때마다 행을 훑어야 한다) 값을 만들어 넣지 않는다.

| 자원 | 필드 | 통째로 읽는 호출자 | 좁은 호출자 | 이유 |
|---|---|---|---|---|
| KG 상세, 목록 | `head_change_seq`, `readable_through` | 준다 | 뺀다 | 숨은 객체의 변경도 센다 |
| KG 상세, 목록 | `kg_id`, `name`, `alias`, `role`, `state`, `definition_set`, `generation`, `projection_state`, `created_at` | 준다 | 준다 | 객체의 내용이 아니다 |
| `graph_export` | `nodes`, `relationships`, `removed`, `change_seq` | 준다 | 뺀다 | 전체 적재의 `nodes`는 KG의 객체 총수다 |
| `graph_export` | `via`, `graph`, `loaded`, `ok`, `code`, `whole`, `generation`, `at`, `running`, `stale` | 준다 | 준다 | 복사의 상태이고 건수가 아니다 |
| 버전 목록 | `change_seq`, `input_digest`, `graph_hash` | 준다 | 뺀다 | 해시는 숨은 객체만 바뀌어도 달라진다 |
| 버전 목록 | `kg_version_id`, `no`, `previous_kg_version_id`, `generation`, `definition_set`, `executor_version`, `hash_rule_version`, `seal_kind`, `created_at` | 준다 | 준다 | 버전의 이름과 순서이고 내용이 아니다 |

   이 필드에 기대는 기능은 좁은 호출자에게도 그대로 돈다. 버전 고정 읽기는 버전의 id(`kg_version_id`)로 하고 그 id는 목록에 남는다. 변경 번호로 고정하는 읽기(`change_seq`)의 번호는 읽기 응답의 `meta.as_of.change_seq`와 객체의 `valid.from_change_seq`에서 얻는다. 시험이 이 둘을 좁은 호출자(타입으로 좁은 것과 행 조건으로 좁은 것)로 지킨다. `If-Match`의 태그는 호출자가 받는 본문으로 만들므로 좁은 호출자의 KG 태그는 숨은 변경으로 움직이지 않는다.
4. **`scope_key`의 켜기는 R3, 끄기는 R2다**(ADR-0208 결정 3의 민감도 규칙과 같은 원칙: 열어 주는 쪽은 R3, 닫는 쪽은 R2). 부여는 속성 이름을 객체 조건으로 미리 적을 수 있고 그 속성이 `scope_key`가 아닌 동안은 아무것도 덮지 않는다. 켜면(기존 속성을 켜거나, 처음부터 `scope_key`인 속성을 더할 때 모두) 그 이름을 쓴 부여가 모르는 사이에 행을 덮기 시작해 읽는 범위가 넓어진다. 민감도를 내리는 것과 같은 종류이므로 R3(`scope_key_on`, 하한)이다. 끄면 그 이름을 조건으로 쓴 부여는 그 타입을 덮지 않게 되어 보유자가 타입의 객체를 모두 잃는다(조건이 그것 하나뿐이면 범위 있는 읽기가 거절된다). 닫는 쪽이라 R3은 아니지만 알리지 않은 장애이므로 사람이 본다: R2(`scope_key_off`)이고 닿는 소스의 첫 적용이 검토를 기다린다. 점검이 부여의 수를 세어 이유에 넣지는 않는다(`access`의 부여를 위험 계산이 읽지 않는다).
5. **소스의 `disabled`와 `rank` 변경은 R2다**(R1이었다). `rank`는 한 매핑을 여러 소스가 먹일 때 어느 소스의 값이 이기고 어느 소스가 레코드를 닫는지 정하고(ADR-0150, ADR-0160), `disabled`로 끄면 그 소스가 먹이던 객체는 안 보인 횟수와 기간이 차면 닫히고 그 소스를 한정 참조로 읽는 매핑이 멈추며(ADR-0205), 켜면 새 레코드가 KG로 들어오기 시작한다. 모두 KG의 결과를 바꾸므로 사람이 보고, 닿는 소스의 첫 적용이 검토를 기다린다. 이름과 시간대만 바뀌면 전처럼 R0이다.
6. 민감도를 올리는 오버레이(R2, 결정 3 of ADR-0208)의 이유 문장은 "KG 밖의 복사본이 옛 값을 가질 수 있다"에서 "복사본을 다시 만든다"로 바뀐다(결정 1).

## 이유

- 복사본은 KG가 아니라 정의가 바뀔 때 틀어진다. 정의가 바뀐 시점에 맞추는 것이 가장 짧은 틈이고, 읽을 때의 비교는 그 틈을 0으로 만든다(메타 노드의 해시가 읽는 쪽이 믿을 수 있는 유일한 기록이다).
- 읽기를 거절하는 쪽이 낡은 값을 돌려주는 쪽보다 안전하다. 사고 대응으로 민감도를 올린 경우에 옛 값이 며칠 읽히는 일이 가장 나쁘다.
- 같은 정보를 이벤트에서만 막으면 REST 자원이 그것을 대신 준다. 기준은 한 곳(`kgread.KGSight`)이다.
- `scope_key`와 민감도는 같은 종류의 일이다(누가 무엇을 보는지). 같은 원칙(열면 R3, 닫으면 R2)이 외우기 쉽다.

## 한계(알려 둔 것)

- **`meta.as_of.change_seq`와 버전 고정 읽기의 `as_of`는 그대로다.** 모든 읽기 응답이 읽은 시점의 변경 번호(KG 머리)를 말하므로 좁은 호출자가 읽기를 몇 번 불러 그 번호가 오르는 폭을 보면 결정 3이 가린 `head_change_seq`와 같은 정보를 얻는다. 이 번호는 같은 읽기를 다시 하거나(`change_seq`), `min_seq`로 기다리는 계약이 쓰는 것이라 값을 바꾸면 계약이 깨진다. 호출자의 범위 안에서 마지막으로 바뀐 번호를 쓰는 길은 읽을 때마다 비용이 든다. 따로 정한다(점검 후속).
- 버전 차이 응답의 `from`, `to`의 `change_seq`도 같은 이유로 그대로다.
- 부여가 속성을 이름으로 가리키는 수를 위험 점검이 세지 않는다(결정 4).
- 낡음 비교는 속성 이름의 집합만 본다. 타입이나 링크 타입이 새로 생겨도 속성이 없으면 해시가 같아 증분 복사가 이어진다(새 객체는 변경 목록으로 온다).

## 대안과 기각 사유

- 다시 만들기만 하고 읽기는 막지 않는다: 다시 만들기가 끝나기까지(큰 KG는 오래 걸린다) 옛 값이 읽힌다. 기각.
- 읽기를 막기만 하고 다시 만들기는 사람이 한다: 민감도를 올린 사람이 모르는 사이 그래프가 막힌 채로 남는다. 기각.
- 좁은 호출자에게 범위 안의 값으로 `head_change_seq`를 다시 계산해 준다: 읽을 때마다 행을 훑어야 하고 값의 뜻이 달라져 `min_seq`와 맞지 않는다. 기각.
- `scope_key` 끄기도 R3: 안전하게 닫히는 변경이고 민감도를 올리는 R2와 같은 종류다. 열린 부여가 없는 속성을 끄는 일까지 두 사람과 `admin`을 부르면 승인 피로로 검토가 형식이 된다(ADR-0208 결정 9의 이유와 같다). 기각.

## 결과

마이그레이션은 없다. 계약(OpenAPI)에서 KG의 `head_change_seq`, `readable_through`, `graph_export`의 `nodes`, `relationships`, `removed`, `change_seq`, 버전의 `change_seq`, `input_digest`, `graph_hash`는 필수가 아니게 되고 `graph_export.stale`(필수)이 더해진다. 웹 생성 코드가 바뀌고 KG 목록 화면은 빠진 번호를 `-`로 보인다.
