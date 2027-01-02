---
title: ADR-0242 중복 관리 - 다른 기준으로 생긴 중복 후보 찾기, 사람의 같다/다르다 결정과 합치기·되돌리기, 시험 실행의 겹침 경고
kind: decision
status: active
enforced_by:
  - backend/internal/model/judge_test.go
  - backend/internal/duplicates/scan_test.go
  - backend/internal/duplicates/overlap_test.go
  - backend/internal/pgduplicates/pgduplicates_test.go
  - backend/internal/kgread/duplicates_test.go
  - backend/internal/httpapi/duplicates_rest_test.go
  - backend/internal/httpapi/trial_overlaps_test.go
  - backend/cmd/praxium/dupdesk_test.go
  - backend/cmd/praxium/trial_overlap_pg_test.go
  - backend/internal/duplicates/apply_test.go
  - backend/internal/duplicates/mergeplan_test.go
  - backend/internal/duplicates/exceptions_test.go
  - backend/internal/duplicates/hashkey_test.go
  - backend/internal/pgduplicates/merge_test.go
  - backend/internal/pgingest/idn_exceptions_test.go
  - backend/internal/httpapi/duplicates_propose_test.go
  - backend/internal/definitions/rebase_test.go
  - backend/internal/query/resolve_test.go
  - backend/internal/kgread/resolve_test.go
  - backend/internal/kgsql/resolve_pg_test.go
  - backend/internal/duplicates/survivor_test.go
  - backend/internal/pgduplicates/survivor_test.go
touches_protected:
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-ingestion.md
  - harness/config/architecture.yaml
  - harness/config/api-contract.yaml
updates_docs:
  - docs/product-specs/requirements-model-storage.md
  - ARCHITECTURE.md
decision_hash: 41a4a868a4541e13
amended_by:
  - adr: "0255"
    what: 결정 3의 연결 금지 간선과 결정 4의 분리가 되돌리는 것
  - adr: "0264"
    what: 합친 객체의 값을 고르는 순서를 구현이 쓰는 대로(속성 순위, 소스 순위, 소스 id, 나중에 본 값, 남는 쪽) 적고, 객체가 보이는 이름도 이긴 이름 값이다
  - adr: "0266"
    what: 사람만 합친다는 원칙을 약한 근거 후보로 좁혀 식별 키가 이으면 합치고, 합치기·분리를 다시 계산으로 바꾸며, 결정에 대표 레코드를 더하고 모순은 저장하지 않는다
---
# ADR-0242 중복 관리

요구사항은 REQ-1700~1729를 쓴다. 바탕은 ADR-0243 D(식별 키 확장, 같은 줄이면 같은 대상 표, 판정 3가지), ADR-0245(정의 쓰기 길, 시험 실행의 `possible_overlaps`), ADR-0199(식별 이력 읽기)이다.

## 맥락

- 여러 사람이 각자 수집 경로를 만든다. 한 경로는 시리얼 번호로, 다른 경로는 호스트 이름으로만 서버를 만들면 같은 서버가 두 객체가 된다. 두 객체는 같은 키를 갖지 않으므로 식별 단계가 합치지 못한다.
- 이미 있는 것: 같은 키 값은 소스가 달라도 한 객체가 된다(ADR-0052). 서로 다른 객체가 같은 키를 주장하면 `identity_conflict`로 보고한다(ingestion-at-scale-identity 2.2, 2.4). 식별 이력 `identity_event`는 읽기만 구현했다(REQ-104). 표준 모델 2판은 `identity_equivalence`와 판정 3가지(`same`, `possibly_same`, `conflict`)를 정했으나 이를 쓰는 코드가 없다.
- 없는 것: (a) 중복 후보 찾기, (b) 사람이 같다/다르다를 정하는 길과 그에 따른 합치기·분리, (c) 새 수집 경로를 저장하기 전의 겹침 경고.
- 원칙(kg-model 10.2, 10.4): 합치기는 결정적 규칙이나 사람의 결정으로만 한다. 확률로 맞춘 것은 후보를 제안할 뿐이다. 사람의 결정은 정의의 예외 목록이라는 버전 있는 데이터이고 제안과 승인을 거친다(ADR-0007, ADR-0011, ADR-0014). 식별 이력은 되감지 않는다(10.5).

## 결정

### 1. 판정 함수 하나를 모든 곳이 쓴다

`model` 패키지에 순수 함수 `JudgeIdentity(type, a, b)`를 둔다. a, b는 객체 하나의 식별 키 값과 근거 값의 묶음이다. 결과는 `same`, `possibly_same`, `conflict`, `none` 가운데 하나와 근거 목록이다. 후보 찾기(결정 2), 결정 제안의 미리 보기(결정 4), 시험 실행의 겹침(결정 6)이 같은 함수를 쓴다.

1. `same`: `identity_equivalence`의 같은 줄에서 강한 키의 값이 하나라도 맞는다. 자리표시 값(`placeholder_values`)과 `never` 목록의 키는 맞아도 세지 않는다. 범위(`scope`)가 다른 값(소스 범위 키가 다른 소스에서 온 것, 호스트 범위 키가 다른 호스트에서 온 것)은 맞는 것으로 보지 않는다. `reuse: reusable`인 키는 강하게 세지 않는다.
2. `conflict`: 같은 줄에서 강한 키 둘이 서로 다른 값으로 어긋난다(서로 다른 시리얼). 합치지 않는다. 약한 근거가 아무리 많아도 `conflict`가 이긴다.
3. `possibly_same`: `conflict`가 아니고 약한 근거의 점수가 문턱(기본 0.5) 이상이다. 점수는 근거마다 가중치 w를 두고 `1 - ∏(1 - w)`로 합친다(독립이라고 가정하는 값이다).
4. 약한 근거는 `identity_equivalence`의 새 선택 필드 `evidence`가 적는다: `[{id, weight, keys}]`. 근거의 키는 속성, 식별자 체계, 객체 이름(`name`)이고 링크를 거치는 근거는 이번에 두지 않는다. 서버와 네트워크 장비의 표준값은 관리 주소(0.5), 호스트 이름(0.3), 이름(0.2)이다. 호스트 이름과 이름만으로는 0.44라 문턱에 못 닿는다. 같은 줄의 약한 키(BMC의 MAC 등)가 맞으면 무게 0.9의 근거로 센다. 가중치는 측정하지 않은 가정이며 `docs/design-docs/defaults.md`에 적는다. 필드가 없는 타입은 후보를 만들지 않는다(조용히 넓히지 않는다). 조직은 속성 오버레이와 같은 길로 자기 타입의 근거를 더한다. 이 필드는 모델 해시에 들지 않는다(`identity_equivalence`처럼).
5. 거짓 양성을 줄이는 장치: 자리표시 값 제외, 근거의 값을 `max_block`(기본 20)개를 넘는 객체가 갖고 있으면 그 값은 근거에서 뺀다(`shared_value`로 세어서 보고한다. 공용 주소나 기본값이 이런 값이다), 같은 타입이나 상위·하위 타입 사이만 비교한다, `conflict`는 후보로 올리지 않는다.

### 2. 후보 찾기 (a)

- **언제 돌리나.** 수집 실행의 끝에서 도는 것이 아니라, KG마다 변경 번호(`change_seq`)를 따라가는 작업이 돈다. 실행 끝에서 도는 길은 실행을 늘리고 실패하면 실행이 영향을 받으며, 스트림과 지정 재수집으로 바뀐 것을 놓친다. 작업은 마지막으로 본 변경 번호(`watermark_seq`)부터 머리까지의 바뀐 객체만 본다. 실행이 적용을 마칠 때 작업을 깨우고, 주기(기본 5분)마다 깨어난다. 처음에는 변경 번호 0부터이고 같은 방식으로 나눠서 끝까지 간다.
- **규모.** 한 번의 패스에 객체 5만 개 또는 30초 가운데 먼저 닿는 것까지만 본다(둘 다 서버 설정, 상한 안에서). 바뀐 객체마다 근거 종류(최대 8) × 같은 값을 가진 객체(최대 `max_block`)만 비교하므로 비용의 위가 객체당 비교 160번이다. 3천만 객체의 첫 전체 훑기도 패스를 이어 가며 끝나고, 도는 동안 질의와 수집을 막지 않는다(읽기만 하고 KG를 잠그지 않는다). 근거로 쓰는 속성은 타입 표의 검색 색인 집합에 넣어 값으로 바로 찾는다(새 보조 표를 만들지 않는다). 그 가운데 한 가지만으로 후보를 만들 수 있는 근거(관리 주소)만 넣는다. 호스트 이름과 이름은 둘이 겹쳐도 문턱에 못 닿아 찾을 일이 없으므로 색인을 만들지 않는다. 후보 표는 타입마다 상한(기본 10만)이 있고 넘으면 `candidate_cap_reached`로 알리며 점수가 낮은 것부터 더하지 않는다. 증분만 하고 전체를 다시 훑는 길은 없다. 근거의 정의가 바뀌었을 때만 관리자가 `:rescan`(그 타입만)을 부른다.
- **결과는 어디에 두나.** KG에 `POSSIBLY_SAME_AS` 링크로 쓰지 않는다. 이유: 후보는 추정이라 KG(진실)에 섞이면 안 되고, 후보가 수만 개일 때 링크 쓰기와 이력과 변경 알림이 늘며, 후보를 닫는 일이 링크 폐기가 되어 이력이 쌓인다. 새 표 `dup_candidate`(마이그레이션 0033)에 둔다. `POSSIBLY_SAME_AS` 링크 종류는 표준 모델에 그대로 두되, 사람이 `possibly_same`을 "같지는 않지만 관련 있다"로 뜻하고 쓰는 소스를 위한 것이라는 설명을 모델 설명에 더한다. 이 ADR은 그 링크를 만들지 않는다.
- **후보 한 줄.** `candidate_id`(KG와 타입과 두 객체 번호의 해시, 작은 쪽이 앞이라 방향이 없다), 두 객체 참조, 타입, 판정(`same`, `possibly_same`), 점수, 근거 목록(근거 id, 일치한 속성 이름이나 체계 이름, 값의 해시만. **값 자체는 저장하지 않는다**), 처음과 마지막으로 본 변경 번호, 상태(`open`, `decided`, `stale`)와 결정이 든 항목 리비전. 한쪽 객체가 폐기되거나 이미 합쳐지거나 근거가 사라지면 `stale`이 되고 7일 뒤 지운다.
- **`same` 후보.** 강한 키가 맞는데 서로 다른 객체인 경우다(한쪽에 키가 나중에 생겨서 생긴다). 식별 단계는 이를 `identity_conflict`로 보고만 하고 합치지 않았다. 이 ADR도 식별 단계가 몰래 합치게 하지 않고 후보 맨 위에 둔다. 합치는 길은 사람의 결정 하나뿐이다(서버 정책 `solo_approval`, `auto_merge`가 켜진 서버에서는 제안이 바로 병합되는 것이 전부 같다, ADR-0245).
- **작업의 안전.** KG의 쓰기 임대(lease)를 잡지 않는다. 읽기 워터마크를 지킨다(ingestion-at-scale-identity 9의 읽기 워터마크 질문). 작업이 죽으면 `watermark_seq`부터 이어 하고, 같은 후보를 다시 만나면 `candidate_id`가 같아 덮어쓴다.

### 3. 사람의 결정은 정의의 예외 목록이다 (b-1)

- 새 정의 종류 **`identity_exceptions`**(항목 id 접두어 `ix.`, 타입마다 항목 하나)를 더한다. 정의 종류가 일곱에서 여덟이 된다. 항목은 행의 목록이고 행은 다음과 같다: `pair`(두 객체 참조를 정렬한 것이 행의 키), `verdict`(`same`, `different`), `survivor`(`same`일 때 남는 객체. 비면 먼저 만들어진 쪽, 같으면 작은 ID), `reason`(필수), `evidence_ref`(근거로 본 후보의 `candidate_id`), `keys`(두 객체의 강한 키의 체계 이름과 값. 식별 키는 `open` 등급이다. 다시 구축할 때 객체 ID 없이도 짝을 찾는 데 쓴다).
- 항목은 그 타입의 범위에 속한다(access-control 9-1). 쓰기는 ADR-0245의 길 하나다(초안, 검증, 제안, 승인, 적용). 행마다 키가 다르므로 두 제안이 다른 쌍을 고치면 자동으로 병합되고, 같은 쌍을 서로 다르게 고치면 3-way 충돌이다(definitions 7-1).
- **다르다.** 그 쌍은 후보로 다시 올라오지 않는다. 식별 단계는 이 행을 연결 금지로 읽는다: 한 행이 두 키를 같이 주어도 그 두 키 사이의 간선은 끊고 `identity_conflict`로 보고한다(제품 책임자의 결정). 후보 작업이 짝을 `decided`로 두고 새 근거가 와도 열지 않는다. 다만 이후에 같은 줄의 강한 키가 맞게 되면(한쪽이 키를 얻어서) 후보로 올리지 않고 문제 목록에 `decision_contradicted`로 올린다. 사람이 다시 봐야 하기 때문이다.
- **같다.** 결정 4가 합친다. 행은 합친 뒤에도 남는다. 이 행이 있어야 같은 키가 다시 나타나도 합쳐진 상태가 유지되고, 처음부터 다시 구축하는 KG도 같은 내용이 된다(kg-model 10.5의 "내용은 같아야 한다"). 식별 단계는 `same` 행의 두 키를 한 행에 같이 온 두 키처럼 연결 요소 계산에 간선으로 넣는다(제품 책임자의 결정. KG를 처음부터 다시 만들어도 사람의 결정이 같은 결과로 재현되어야 하고, 이 경로의 시험을 둔다)(ADR-0108의 라벨 전파가 이미 이런 간선을 받는다). 이미 합쳐진 KG에서는 이 간선이 이미 한 객체의 키라서 아무 일도 하지 않는다.
- **정의 해시.** 예외 항목은 소스 세트 해시(ADR-0235)에 넣지 않는다. 결정 4가 KG에 바로 적용하고 이미 있는 색인이 이후 실행을 이끌기 때문이다. 처음부터 다시 구축하는 경로만 예외 항목을 읽는다. 항목 수정이 모든 소스의 전체 계산을 일으키지 않는다.
- **감사.** `duplicate_decision_proposed`, `duplicate_decision_applied`(제안 번호, 쌍의 참조, 판정, 이유의 글자 수만. 값과 이유 본문은 감사에 넣지 않는다), `identity_merge_applied`, `identity_split_applied`, `duplicate_scan` (개수만).

### 4. 합치기와 되돌리기 (b-2)

한 작업(`dupapply`)이 KG마다 정의의 머리와 `dup_merge` 기록(마이그레이션 0033)을 맞춘다(바라는 상태와 적용한 상태를 맞추는 반복이라 죽었다 다시 떠도 안전하다). KG의 쓰기 임대를 잡고 한 쌍씩 한다. 수집 실행이 임대를 쥐고 있으면 기다리고, 결정의 상태는 `waiting_for_lease`로 보인다.

**합치기(`same` 행인데 아직 합쳐지지 않은 쌍).** 남는 쪽을 S, 흡수되는 쪽을 R이라 한다.
1. S의 ID는 그대로다. R은 폐기(`retired_seq`)되고 식별 이력에 `merge`(R이 S로)가 변경 번호와 함께 남는다. R의 옛 ID로 읽으면 S를 가리킨다.
2. 식별 색인(`object_key`)에서 R의 줄을 S로 돌린다. 식별자(`object_identifier`)는 R의 줄을 닫고 S에 새 줄을 연다. 이후 수집의 행이 R의 키로 와도 S가 된다. S가 같은 체계의 다른 값을 이미 가졌어도 둘 다 둔다(키의 값은 시기별로 여럿일 수 있다).
3. 링크: R의 링크마다 끝을 S로 바꾼 새 링크를 만들고 옛 링크를 폐기한다. 같은 종류와 구분자와 끝의 링크가 S에 이미 있으면 새로 만들지 않고 그 링크에 합친다(근거 참조가 합쳐진다). `identity_event`의 `link_id_map`에 옛 링크 ID와 새 링크 ID의 대응을 남기고 변경 알림과 충족률은 이를 삭제와 추가가 아닌 대응으로 쓴다(kg-model 10.4).
4. 속성: 남는 쪽을 먼저 보지 않는다. 합친 뒤에는 두 객체에 값을 주던 소스들이 한 객체에 값을 주는 셈이므로 기존 여러 소스의 순위 규칙(PR #201의 순위)을 그대로 따른다. 두 객체의 값 가운데 순위가 높은 소스의 값이 남고, 순위가 같으면 나중에 수집한 값, 그래도 같을 때만 남는 쪽(S)의 값이 남는다(제품 책임자의 결정). 한 쪽에만 있는 값은 근거 등급과 원본 참조와 함께 남는다. 값이 서로 다르면 진 값을 문제 목록에 `merge_value_differs`로 올린다(문제에는 값이 아니라 속성 위치와 등급만 싣는다).
5. 객체의 최소 등급(`min_grade`)은 둘 가운데 높은 쪽이다. 행 범위 키가 서로 다르면(결정 7) 승인 단계가 막고 미리 보기가 `scope_changes`로 보여 준다.
6. 한 쌍의 링크가 `merge_max_links`(기본 5만)을 넘으면 거절한다(`too_large`). 청크로 나눠 적용한다. 식별 이벤트는 마지막 청크에서 쓴다(그래프 적용기의 규칙, `graph.Batch`).
7. `dup_merge`에 R의 색인 줄(`sig_hash`)과 옮긴 식별자 줄과 변경 번호를 적는다. 분리가 이것을 읽는다.

**분리(같다로 합쳐졌고 지금 그 쌍의 행이 `different`).** 되돌리기는 `POST /v1/kgs/{kg}/identity-events/{id}:revert`(설계에 있던 길)가 그 쌍의 행을 `different`로 바꾸는 제안을 만들어 준다. 승인되면 작업이 분리한다: R의 옛 ID를 되살리고(식별 이력 `split`, 되살림의 규칙은 kg-model 10.4와 같다) `dup_merge`의 색인과 식별자를 R로 돌려준다. R의 값과 링크는 R의 키를 가진 원본 레코드를 영향 집합의 출발 레코드로 표시해서 다음 계산이 다시 만든다. 식별 이력은 되감지 않고 분리가 새 이벤트로 남는다. 합친 결과와 분리 사이에 S가 받은 값 가운데 R의 레코드에서 온 것은 값의 원본 참조로 가려 R로 돌아간다. 분리가 끝나면 쌍은 `different`라 후보로 다시 오르지 않는다.

**`same` 행만 지우는 제안(철회, 리버트)**: 이미 합쳐진 것은 그대로다(definitions 8-2의 "이미 병합된 ID는 자동으로 분리되지 않는다"). 쌍은 후보 목록에 `merged_without_decision`으로 보이고, 분리하려면 `different` 제안이 필요하다. `different` 행만 지우면 쌍이 후보로 다시 올라올 수 있다.

### 5. API와 MCP (후보 읽기와 결정 제안)

| 길 | 설명 | 권한 |
|---|---|---|
| `GET /v1/kgs/{kg}/duplicate-candidates` | 후보 목록. 필터: `object_type`, `verdict`, `min_score`, `state`, `source_id`(두 객체 가운데 어느 한쪽의 소스), `evidence`, `object_id`. 정렬은 점수 내림차순과 `candidate_id`. 커서와 `limit`, 총개수는 한도 안(ADR-0241) | KG를 읽는 역할. 두 객체를 모두 읽을 수 있는 후보만 |
| `GET /v1/kgs/{kg}/duplicate-candidates/{id}` | 후보 하나: 두 객체의 요약, 근거(호출자의 등급 안에서 값을 읽어 보여 준다. 등급 밖은 `masked`), 소스별 출처, 합치면 일어날 일의 미리 보기(옮겨질 링크 수, 값이 다른 속성 위치, `scope_changes`) | 같음 |
| `POST /v1/kgs/{kg}/duplicate-candidates/{id}:propose` | 본문 `{verdict, survivor?, reason}`. 예외 목록 항목에 행을 더하는 제안을 만들어 준다(`POST /v1/proposals`와 같은 흐름, 사람이 항목을 직접 쓰지 않는다). 응답은 제안과 드라이 런의 차이 요약 | `editor`(그 타입 범위, 두 객체 읽기) |
| `GET /v1/kgs/{kg}/duplicate-scans` | 작업 상태: `watermark_seq`, 뒤처진 변경 수, 마지막 패스, `shared_value`, `candidate_cap_reached`, 패스의 개수 | KG를 읽는 역할 |
| `POST /v1/kgs/{kg}/duplicate-scans:rescan` | 한 타입을 처음부터 다시 훑는다 | `operator` |
| `GET /v1/kgs/{kg}/identity-events`, `POST .../{id}:revert` | 설계에 있던 길을 이 결정이 구현한다 | 읽기, `editor` |

- **MCP**는 읽기 전용이라(ADR-0068) 도구 하나 `kg_duplicates`만 더한다: 후보 목록과 후보 하나를 같은 필터로 읽고, `detail`은 `brief`와 `full`(근거 포함)이다. 결정을 만드는 도구는 없다. 에이전트는 `kg_duplicates`로 보고 사람이 화면이나 REST로 제안한다. 에이전트가 제안을 만들 수 있게 할지는 이 ADR이 정하지 않는다(MCP가 읽기만 한다는 결정을 바꾸는 일이다).
- 계약에 `DuplicateCandidate`, `DuplicateEvidence`, `DuplicateDecisionRequest`, `DuplicateScan`을 더한다.

### 6. 시험 실행의 겹침 경고 (c)

ADR-0245의 `possible_overlaps` 자리를 채운다. 시험이 만들 객체(KG에 이미 없는 것)마다 그 식별 키와 근거 값으로, KG에 이미 있고 **이번 후보가 아닌 소스가 만든** 객체를 `JudgeIdentity`로 비교한다. 시험 스키마의 객체와 KG의 객체는 읽기 전용 보기로 한 질의에서 만난다.

- 항목: `{type, trial_ref, existing_object_id, existing_name, verdict, score, evidence_kinds, existing_source_ids}`. 값과 해시는 싣지 않는다(시험의 `samples`처럼 위치와 근거 종류만). `trial_ref`는 시험이 적용되면 그 객체가 받을 ID이다. 이미 있는 객체의 이름은 시험에 저장하지 않고 읽을 때 호출자의 권한으로 다시 읽는다. 점수 내림차순에서 50개까지이다. 개수, 잘림, 숨김은 계약의 배열 `possible_overlaps`를 객체로 바꾸지 않으려고 같은 층의 `possible_overlaps_total`, `possible_overlaps_truncated`, `possible_overlaps_hidden_total`로 둔다.
- 비용: 시험이 만들 새 객체는 2000개까지 본다(넘으면 `possible_overlaps_truncated`). 근거 값 찾기는 후보 찾기와 같은 색인과 같은 판정을 쓴다. 이 소스만 만든 객체는 겹침에서 뺀다(그것은 이 소스의 이전 작업이다).
- 읽을 수 없는 객체(행 범위)는 항목 없이 개수만 센다(`possible_overlaps_hidden_total`). 소스를 `inspect_sources`로 볼 수 없는 호출자는 항목을 모두 못 보고 개수만 받는다. 시험의 목록은 `possible_overlaps_total`만 주고 항목은 한 건을 읽을 때 준다.
- 같은 시험 안의 두 행이 서로 겹치는 것(같은 소스 안의 중복)은 이 결정의 범위 밖이고, 소스가 이미 `duplicate` 문제로 보고한다.

### 7. 권한과 민감 등급

- 후보 읽기: 두 객체를 모두 읽을 수 있는 호출자에게만 보인다. 한쪽만 읽으면 후보가 없는 것과 같다(개수도 주지 않는다. access-control 14의 "숨겨진 항목의 수도 정보" 때문이다). 근거의 값은 속성의 민감 등급을 따라 호출자의 한도 안에서만 보이고 밖은 `masked`다. 후보 표에는 값이 없고(해시만) 값은 읽을 때 일반 읽기 길로 가져온다.
- 결정 제안: 그 타입의 항목을 쓸 수 있는 `editor`와 두 객체의 읽기. 승인: 그 타입 범위의 `approver`이고 **두 객체를 모두 읽을 수 있어야 한다**. 두 객체의 행 범위 키 값이 다르면(서로 다른 팀의 객체를 합치면 한쪽의 접근 범위가 바뀐다) 승인자의 범위가 둘을 모두 덮지 않으면 `scope_widens`로 막는다. 최소 등급이 높은 쪽이 남는다.
- 시험의 겹침: `inspect_sources` 권한 위에 후보가 가리킬 객체의 읽기 권한을 더 요구한다(access-control 7-6의 원본을 읽는 경로 규칙).

### 8. 하지 않는 것과 그 이유

- **타입이 다른 쌍**(서버와 미확인 객체 `UnknownObject` 등)은 찾지 않는다. 미확인 객체는 단서 해시뿐이라 근거 값이 없고, 타입이 다르면 같은 줄의 키 표가 없어 판정의 바탕이 없다. 먼저 미확인 객체가 타입을 얻는 길(식별 단서가 풀리는 일)이 정해져야 한다.
- **셋 이상을 한 번에 합치는 결정**은 만들지 않는다. 쌍의 연속으로 같은 결과가 나오고, 군집 전체를 한 제안으로 받으면 어느 쌍이 틀렸는지 승인자가 가려 낼 수 없으며 남는 쪽과 행 범위의 검사가 쌍마다 달라서 한 제안의 검사 규칙이 복잡해진다.
- **같은 시험 안의 행끼리 겹침**은 `possible_overlaps`에 넣지 않는다. 그것은 한 소스 안의 중복이라 소스의 `duplicate` 문제로 이미 보고되고, `possible_overlaps`가 알리려는 것(다른 소스가 이미 만든 객체와의 겹침)이 아니다.
- 합치기는 같은 타입의 두 객체만 한다. 하위 타입이 다르면 더 좁은 타입이 남는다.

## 이유

- 후보를 따로 두는 이유: 추정과 진실을 섞지 않고, 3천만 객체에서 후보가 만드는 쓰기를 KG의 쓰기 길(이력, 알림, 해시)에 태우지 않으려는 것이다.
- 결정을 정의에 두는 이유: 사람의 같다/다르다가 코드 변경처럼 검토되고, 되돌리고, 감사에 남고, KG를 새로 구축해도 재현되려면 정의의 버전 있는 데이터여야 한다. KG의 데이터로 두면 구축마다 사라진다.
- 합칠 때 KG에 바로 적용하는 이유: 소스 세트 전체 계산(ADR-0235)을 일으키지 않고 한 쌍의 비용으로 끝내려는 것이다. 다시 구축하는 경로만 예외를 읽으면 결과가 같다.
- 문턱, 가중치, `max_block`은 측정하지 않았다. 설정이고 `defaults.md`에 가정으로 둔다. 거짓 양성이 많으면 사람의 일이 늘 뿐이고 자동으로 합치지 않으므로 틀려도 데이터가 망가지지 않는다.

## 대안과 기각 사유

- **후보를 `POSSIBLY_SAME_AS` 링크로 쓴다.** 위 이유로 기각. 링크에는 속성이 없어(ADR-0243) 점수와 근거를 담을 수도 없다.
- **식별 단계가 약한 근거로 자동 합친다.** kg-model 10.2가 막는다. 기각.
- **실행 끝에서 후보를 찾는다.** 스트림, 지정 재수집, 다른 소스의 변경이 놓치고 실행이 길어진다. 변경 번호를 따르는 작업이 이 모두를 한 번에 본다.
- **결정을 KG의 객체나 링크로 둔다.** 구축을 다시 하면 사라지고 검토와 승인과 되돌리기를 따로 만들어야 한다. 기각.
- **합치기를 원본 레코드 재계산만으로 한다.** 정확하지만 소스 세트의 전체 계산이 된다. 대신 KG에 바로 적용하고, 예외 항목을 다시 구축 경로에서 읽는 것으로 같은 결과를 보장한다.

## 결과 (구현 계획)

- 마이그레이션 0033: `dup_candidate`, `dup_scan_state`, `dup_merge`. KG를 지울 때 함께 지운다.
- 코드: `model`의 `JudgeIdentity`와 `evidence`, 후보 작업과 결정을 적용하는 작업의 새 유닛(의존 방향은 `harness/config/architecture.yaml`과 Go 의존 검사에 맞춘다), `pgstore`의 합치기·분리 쓰기, 식별 단계의 예외 간선, `httpapi`와 `mcpapi`의 길, 시험 실행의 `possible_overlaps`.
- 시험(합성): 시리얼로 만든 서버와 호스트 이름으로 만든 서버가 같은 관리 주소를 가지면 후보가 된다. 서로 다른 시리얼이면 후보가 아니다. 자리표시 값과 공용 값은 근거가 아니다. 같다로 정하면 하나가 되고(링크와 속성이 옮겨지고 옛 ID는 S를 가리킨다), 분리하면 다시 둘이 된다. 다르다로 정하면 다시 올라오지 않는다. 시험 실행에서 겹침 경고가 나온다. 권한: 한쪽만 읽는 호출자는 후보를 못 본다. 값이 `masked`로 나온다. 다시 구축한 KG가 같은 내용이다.
- 요구사항 REQ-1700~1710을 `requirements-model-storage.md`에 둔다. 구현한 것(REQ-1700~1702, REQ-1708~1710)은 구현으로, 나머지는 예정으로 적는다.
- 이 ADR은 PR #238(ADR-0245)의 `trial-ingests`와 정의 쓰기 길 위에 얹으므로 그 변경이 병합된 뒤의 기준에서 구현한다.

## 구현 상태

- 구현함 (1차): 판정 함수와 약한 근거 표(결정 1, 모델 패키지), 후보 찾기의 핵심(결정 2의 증분 훑기, 값 색인 포트, 후보 저장 포트와 메모리 저장, 새 유닛 `core.duplicates`).
- 구현함 (2차, REQ-1702, REQ-1708~1710):
  - 후보 저장과 값 색인의 PostgreSQL 구현(새 유닛 `adapter.pgduplicates`), 마이그레이션 0033(`dup_candidate`, `dup_scan_state`, `dup_merge`), 후보 작업(`cmd/praxium/dupdesk.go`). 작업은 KG마다 변경 번호를 따라가고, 수집 실행이 끝나면 깨며 5분마다 깬다. 한 패스는 객체 5만 개 또는 30초이고 한 번의 순회(라운드)는 10분을 넘지 않는다. 후보에는 값 대신 해시만 둔다.
  - 후보 읽기: `GET /v1/kgs/{kg}/duplicate-candidates`와 한 건, `duplicate-scans`, `duplicate-scans:rescan`(관리자와 운영자), MCP 도구 `kg_duplicates`. 두 객체를 모두 읽을 수 있는 호출자에게만 보인다. 일부만 읽는 호출자는 한 요청에서 후보 1000개까지 살피고(`scan_window`), 총개수는 살핀 만큼만 알려 `gte`로 답한다. 숨겨진 후보의 수는 어디에도 주지 않는다. 정렬은 점수 내림차순뿐이다.
  - 시험 실행의 `possible_overlaps`(결정 6). 시험 스키마의 새 객체를 KG의 색인으로 찾아 같은 판정으로 견준다.
  - 근거 속성의 색인: 관리 주소(`primary_address`)를 서버 등 8개 타입의 검색 색인 집합에 더했다(`pgschema/searchset.go`). 보조 표는 만들지 않았다.
- 마이그레이션 번호: 시험 실행의 마이그레이션은 main의 `0032_trial_ingest.sql`이다(ADR-0245). 이 ADR의 것은 0033과 0034이다. main의 0029~0032 뒤로 번호에 빈틈이 없다(마이그레이션은 빈 번호를 허용하지 않는다. `pgconn/migrate.go`).
- KG를 만드는 비용(ADR-0243 결정 8의 방법: 한 서버에서 SQL을 차례로 실행해 문장 종류별로 쟀고, 같은 기계에서 색인을 더하기 전과 뒤를 번갈아 5번씩 재어 평균을 냈다. 표준 모델 221종, 표·색인·통계 단계만).

  | 문장 | 더하기 전 (문장 수, ms) | 더한 뒤 (문장 수, ms) |
  |---|---|---|
  | 색인 | 830, 411 | 838, 385 |
  | 표 | 328, 453 | 328, 420 |
  | 통계 | 440, 112 | 440, 110 |
  | 합계 | 약 977 | 약 916 |

  색인 문장이 8개(1.0%) 늘었다. 시간의 차이는 재는 사이의 흔들림 안이라 비용이 늘었다고 볼 수 없다. 뷰, 함수, 권한은 검색 색인 집합과 관계가 없어 같다. 3천만 객체의 값 찾기는 크기를 키워서 재지 않았고, 시험(`TestTheLookupByAddressUsesTheIndexOfTheSearchSet`)이 값 찾기가 표 전체를 읽지 않고 색인을 쓴다는 것만 확인한다.
- 구현함 (3차, REQ-1703~1707): 결정 3, 4, 5의 나머지.
  - 정의 종류 `identity_exceptions`(종류 7에서 8, 항목 id 접두사 `ix.`, 타입마다 항목 하나, 행의 키는 정렬한 `pair`). 검사, 행 단위 세 방향 병합(`definitions.Config.Rebase`로 낡은 항목을 행 키마다 합친다), 타입 범위 권한(`edit_definitions`를 타입 범위로 판정), 위험 등급을 갖고 소스 집합 해시에는 들지 않는다(ADR-0235). 사람은 항목을 직접 쓰지 않고 `POST /v1/kgs/{kg}/duplicate-candidates/{id}:propose`가 ADR-0245의 한 흐름으로 제안을 만든다. 응답은 제안과 드라이 런 요약, 합치기 미리 보기(`merge_preview`: 옮겨질 링크 수, 값이 다른 속성 위치, `scope_changes`)이다. 감사 줄 `duplicate_decision_proposed`는 이유의 길이만 담는다.
  - 적용 작업 `dupapply`(`duplicates.Reconciler`): 정의 머리의 행과 `dup_merge` 기록을 KG마다 맞춘다(바라는 것과 적용한 것을 견주므로 다시 시작해도 안전하다). 합치기는 결정 4의 1~7을 지킨다(R 은퇴와 식별 이력 `merge`, `object_key` 이동, 식별자 닫고 열기, 링크 재연결과 `link_id_map`, 속성 승자, `merge_value_differs`, `min_grade`, `scope_widens`, `merge_max_links` 5만 초과 `too_large`, 조각 나눠 적용하고 식별 이벤트는 마지막 조각). KG 쓰기 임차권은 한 쌍씩 잡고 못 잡으면 `waiting_for_lease`로 보인다. 마이그레이션 0034(`dup_apply`와 후보 상태 `merged_without_decision`).
  - 분리: `POST /v1/kgs/{kg}/identity-events/{id}:revert`가 그 쌍의 행을 `different`로 바꾸는 제안을 만든다. 승인되면 작업이 R를 되살리고(식별 이력 `split`) `dup_merge`의 색인과 식별자를 R로 돌려주고 R의 원본 레코드를 영향 집합의 출발 레코드로 표시한다. `same` 행만 지우면 분리하지 않고 후보가 `merged_without_decision`으로 보인다. 합치기의 승인은 두 객체를 모두 읽는 승인자만 하고(`approver_cannot_read_both`), 행 범위 키가 있는 타입은 `scope_widens`로 막는다.
  - 식별 단계: 정의 머리의 행을 `ingest.IdentifyStart.Exceptions`로 받아 `same` 행은 두 키를 한 행의 두 키처럼 잇는 간선(별칭 슬롯)이고, `different` 행은 한 레코드가 두 키를 함께 가지면 뒤 키를 떼고 `identity_conflict`를 보고한다(값은 말하지 않는다). 남은 객체의 id가 다시 만들어도 같도록 살아남는 쪽의 키가 먼저 쓰인다. KG를 처음부터 다시 만든 결과가 결정의 합치기와 같은 내용임을 시험한다(`TestIdnAKGMadeAgainFromTheSourcesHasTheContentOfTheMergeOfTheDecision`).
  - 읽기: `GET /v1/kgs/{kg}/identity-events`와 한 건. 합쳐진 옛 id로 객체를 읽으면 살아남은 객체가 답하고 `resolved_from`이 옛 id를 말한다. MCP는 읽기만이고 결정 도구는 없다.
  - 감사: `duplicate_decision_proposed`, `duplicate_decision_applied`, `identity_merge_applied`, `identity_split_applied`. 쌍 참조, 평결, 이유의 길이만 남기고 값과 이유 글은 남기지 않는다.
  - 후보 근거의 값 해시는 설치마다 다른 해시 키(ADR-0244, TD-0019)로 만든다(`duplicates.KeyedValueHash`). 키가 없는 시험은 키 없는 해시를 쓴다.
- 구현함 (4차, REQ-1704, REQ-1705): 결정 4의 1(옛 ID로 읽으면 S를 가리킨다)을 객체 ID를 받는 모든 읽기로 넓혔다. 처음의 구현은 스냅숏을 읽는 엔진의 `get`에만 있었고, PostgreSQL 서버가 쓰는 질의 스키마의 읽기(`kgsql`)는 폐기된 객체가 어느 뷰에도 없어서 옛 ID를 찾지 못했다.
  - 읽기(`get`, `batch-get`, `neighbors`, 도달 집합)를 묻는 유스케이스(`kgread.Service`)가 먼저 묻고, 그 ID의 객체가 없다는 답이 오면 합치기 기록(`dup_merge`)에서 그 ID를 흡수된 객체의 키(기본 키 `kg_id, absorbed`)로 한 건씩 찾아(`pgduplicates.Store.SurvivorsOf`) 살아남은 객체를 같은 읽기 도구로 같은 호출자로서 다시 읽는다. 식별 이력 전체를 읽지 않으므로 없는 ID를 물어도 비용이 이력의 크기에 달리지 않는다(에이전트는 틀린 ID를 자주 묻는다). 합쳐진 사슬은 최대 8번(`duplicates.MaxMergeHops`)까지 따라가고, 사슬이 그보다 길거나 고리를 이루면 찾지 못한 것으로 한다. 분리된 쌍(`state = 'split'`)은 풀리지 않는다. 호출자가 살아남은 객체를 읽을 수 없으면 처음의 "없음"이 그대로 답이므로 살아남은 객체가 있다는 사실도 드러나지 않는다. 읽는 시점이 변경 번호로 고정돼 있으면 그 번호에 적용된 합치기만 보고(`merge_seq`와 `split_seq`), 봉인한 버전으로 읽을 때와 합치기 기록을 갖지 않는 서버에서는 풀지 않는다. 계획은 시험이 확인한다(`TestTheLookupOfOldIDsUsesTheKeyOfTheLedgerAndNeverScansIt`: 2만 건의 기록에서 기본 키의 인덱스 스캔이고 전체 읽기가 아니다). `expect`는 스냅숏 엔진이 읽으므로 엔진이 식별 이력으로 푼다. 새 마이그레이션은 필요 없었다.
  - 답에는 `resolved_from`이 있다(`get`, `neighbors`, 도달 집합, `expect`, `batch-get`의 각 항목). `batch-get`은 물은 ID마다 항목 하나를 물은 순서대로 주고(옛 ID와 살아남은 객체의 ID를 함께 물으면 같은 객체가 두 번 나온다), 풀린 ID의 항목은 첫 읽기와 같은 변경 번호로 읽는다. 후보 읽기, 겹침 이름 읽기, 합치기 전 객체 읽기는 있는 객체만 읽으므로 풀지 않는 읽기(`BatchGetExact`)를 쓴다.
  - MCP의 읽기 도구는 같은 유스케이스를 쓰므로 따로 한 일이 없다.
- ADR이 흐릿하거나 코드와 어긋나 이렇게 골랐다.
  - `merge_value_differs`와 `decision_contradicted`는 소스별 레코드 문제 목록이 아니라 `dup_apply.problems`에 두고 후보 읽기의 `problems`와 `apply_state`로 보인다. 위치와 등급만 담는다.
  - 후보의 `decided` 상태는 작업이 정의의 행을 비추어 쓴 사본이다(`Store.Decide`). 정의가 원본이다.
  - `dup_merge.merge_seq`는 합치기 적용의 첫 변경 번호이고, 합치기 전 상태는 `merge_seq - 1`에서 읽는다. 살아남는 쪽을 정하지 않은 행은 먼저 만들어진 쪽(라이브 행의 `SeqFrom`)이 남는다.
  - 승인 관문은 주 KG를 읽는 권한으로 판정하고 `approveStep`에서 승인자의 범위 검사보다 앞서 돈다. 개수 규칙을 어기는 합치기(카디널리티)는 거절하고 `blocked`로 보인다.
  - 합친 결과의 `min_grade`는 두 객체 가운데 높은 쪽이다(적용기에 덮어쓰기 `ObjectUpsert.MinGrade`를 더했다).
  - 식별 단계는 식별자 계열 키와 속성 키(속성들을 `+`로 이은 키)를 행의 `keys`로 찾는다. 한 레코드가 두 키를 함께 가질 때만 `different` 행으로 끊고, 다른 키를 거쳐 이어지는 사슬은 끊지 않는다.
  - 분리가 합친 뒤 S가 받은 값 가운데 R의 레코드에서 온 것을 돌려주는 일은 R의 원본 레코드를 다시 계산하는 데 맡긴다(분리 직후가 아니라 다음 계산에서 돌아온다).
  - 해시 키 병합(#235)은 main에 들어와 이 브랜치가 main을 합쳤다. 이 ADR의 마이그레이션 번호는 0033, 0034로 빈틈이 없다.
  - 합쳐진 옛 id로 읽는 모든 읽기가 살아남은 객체로 답한다(4차, 아래). 처음에는 `GET /v1/kgs/{kg}/objects/{id}`(질의 `get`)에만 있었다.
  - 합치기 승인 뒤 되돌리기 초안은 합쳐진 쪽 객체가 지금 없으므로 합치기 전 변경 번호에서 읽고, 그 번호를 읽을 수 없으면 KG 전체를 읽는 호출자만 되돌릴 수 있다. 이때 행의 키는 지금 읽을 수 있는 객체의 것에 옛 행의 것을 더해 지킨다.
- 알려진 한계: 식별 단계의 예외는 실행 상태에 실려 한 번에 수천 행까지를 생각했다(행마다 키 두 개의 해시). 더 크면 별도 표로 옮겨야 한다.
