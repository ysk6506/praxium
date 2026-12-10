---
title: ADR-0199 모델의 뜻을 읽기에 싣는다 - 근거와 의도 대조, 속성별 신선도, 기대값 확인, 이중화 그룹 평가, 식별 이력
kind: decision
status: active
enforced_by:
  - backend/internal/model/freshness_test.go
  - backend/internal/query/expect_test.go
  - backend/internal/ingest/intent_test.go
  - backend/internal/ingestsvc/cfv_service_test.go
  - backend/internal/httpapi/kg_expect_test.go
  - backend/internal/pgstoreapply/rdn_group_test.go
touches_protected:
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
updates_docs:
  - docs/design-docs/kg-model.md
  - docs/design-docs/query-schema.md
  - docs/design-docs/defaults.md
  - docs/design-docs/model-links.md
amends_tests: []
decision_hash: c8e0b509eb458ff6
---
# ADR-0199 모델의 뜻을 읽기에 싣는다 - 근거와 의도 대조, 속성별 신선도, 기대값 확인, 이중화 그룹 평가, 식별 이력

## 맥락

[ADR-0007](0007-kg-model.md)이 정한 모델의 뜻(근거 등급과 종류, 속성별 신선도, 이중화 그룹의 3값 평가, 식별 이력) 가운데 저장과 일부 읽기는 있었다. 값과 링크는 등급과 근거 종류를 늘 함께 가지고, 그룹이 만드는 값(`min_alive`)도 같다. 빠진 것은 읽는 쪽이다. 신선도는 늘 `no_expected_period`였고, 기대값을 확인하는 읽기와 그룹을 평가하는 질의(ADR-0080이 옛 질의를 없앴다)와 식별 이력을 읽는 길이 없었다. 표준 모델은 베타 동안 고치지 않는다(REQ-999).

## 결정

1. **근거는 값, 링크, 그룹에 하나의 모양으로 실린다(REQ-103, REQ-106).** 등급(`fact`, `assumed`, `unknown`)과 근거 종류(`configured`, `observed`, `declared`, `derived`)는 다른 축이고 읽기마다 둘이 함께 나온다(`get`의 속성, SQL의 `grade`, `basis`, `provenance`). 그룹을 평가하는 읽기는 `min_alive`의 등급도 싣는다(5항). 모르는 값을 가정으로 메우지 않는다: 값이 없으면 "모른다"이고, "없다"라고 말하려면 완전성 선언이 있어야 한다. 완전성 선언은 정의의 한 종류다: 소스의 피드가 "이 객체 타입(링크 타입)을 이 범위에서 전부 준다"고 적고, 선언한 사람과 때는 정의의 이력이 가진다. 읽는 쪽은 모델 설명으로 선언을 보고 반조인("없다")을 쓸 수 있는지 안다. 선언의 저장은 정의 변경 관리(정의 저장소의 항목)와 함께 하고 이 결정은 모양만 정한다. 선언이 없는 동안 그룹 평가는 구성원 목록이 온전하다고 말하지 않고 "알려진 구성원"이라고 부른다.
2. **의도와 관측이 어긋나면 문제 목록에 오른다(REQ-106).** 한 속성에서 `configured` 값과 `observed` 값이 다투면(어느 쪽이 이기든) 진 쪽의 `source_conflict` 이유가 `intent and observation differ: `로 시작한다(`ingest.IntentMismatchPrefix`, `ingest.IsIntentMismatch`). 문제의 종류는 더하지 않는다(ADR-0122가 링크에서 같은 방식을 썼다). 링크와 그룹 구성원의 의도와 관측 대조는 남긴다.
3. **신선도는 속성마다, 값마다 계산한다(REQ-108, REQ-146).**
   - 속성 정의의 `change_class`(`static`, `slow`, `dynamic`)와 `history_kind`(`versioned`, `volatile`)는 이미 있다. `fresh_within`(선택, `90m`, `36h`, `7d`)을 더한다. 비우면 변경 속도의 기본이다: `static`은 기대 기간 없음, `slow`는 7일, `dynamic`은 1시간(가정, [기본값 표](../defaults.md)). 값이 있을 때만 모델 해시에 들어가므로 표준 모델의 해시는 그대로다. 조직 속성(오버레이)도 쓸 수 있고 바꾸는 것은 호환되는 변경이다. 레지스트리 읽기에는 `fresh_within_s`로 나온다.
   - 값에 저장한 `seen_at`은 쓴 때다. 바뀌지 않은 값은 다시 쓰지 않으므로 마지막으로 본 때가 아니다. 읽기는 값이 나온 소스(`source_ref`의 첫 부분)를 마지막으로 전체를 읽은 때(그 소스의 가장 늦은 성공한 전체 실행의 시작, `query.Observer`)와 `seen_at` 가운데 늦은 쪽을 `observed_at`으로 쓴다. 증분과 스트림 실행은 읽지 않은 레코드에 대해 말하지 않으므로 세지 않는다. 과거 시점 읽기에는 올리지 않는다(전체 읽기가 그 시점보다 늦을 수 있다). 서버는 실행 서비스가 있으면 30초 캐시를 거쳐 관찰자를 붙인다.
   - 응답에 싣는 것만 더한다. 값마다 `freshness`(`state`는 `fresh`, `stale`, `unknown`(기간이 있는데 시각을 모름), `no_expected_period`, 그리고 `observed_at`, `age_seconds`, `expected_seconds`), 응답 전체의 `freshness.state`(값 하나라도 `stale`이면 `stale`)와 `stale_count`. `max_staleness`는 `observed_at`을 기준으로 값을 쓰지 않고(`stale: true`) 조회 기준(`as_designed`, `as_observed`)은 그대로다. 경로의 구조는 바꾸지 않는다. SQL의 `seen_at`과 `<속성>_at`은 쓴 때다.
4. **기대값 확인은 `POST /v1/kgs/{kg}/value-checks`다(REQ-226).** 객체, 기대하는 값(속성 이름별), 기준 시각(`since`)을 주면 속성마다 `confirmed`, `not_yet`, `contradicted`, `unverifiable`로 답한다. 확인의 근거는 `observed`뿐이다: 값이 없거나(`no_value`), 근거 종류가 `observed`가 아니거나(`not_observed`), 등급이 `unknown`이거나, 시각을 모르거나, 읽는 사람에게 가려졌으면(`masked`) `unverifiable`이고, 그때 값은 응답에 싣지 않는다(판정으로 값이 새지 않게). 관측 시각이 `since`보다 이르면 `not_yet`(값이 같아도), 아니면 같을 때 `confirmed`, 다르면 `contradicted`다. 전체의 판정은 `contradicted`, `unverifiable`, `not_yet`, `confirmed` 순서로 가장 앞선 것이다(기다려서 풀리지 않는 것이 기다리면 풀리는 것보다 앞선다). `view`는 `as_observed`만 받는다. 저장된 값을 대조하고 소스를 다시 읽지 않는다(다시 읽는 확인은 `/mcp` 밖의 일이고 지정 재수집이 이어서 한다).
5. **이중화 그룹은 질의 스키마의 뷰 `redundancy_status`가 평가한다(REQ-102, REQ-432, REQ-189).** 질의 실행기와 SQL 위에 있고 따로 질의 경로를 두지 않는다. `RedundancyGroup`(과 하위 타입)마다 `MEMBER_OF`로 모인 구성원을 `oper_state`로 센다(`up`, `degraded`는 살아 있음, `down`은 죽음, 그 밖과 없음은 모름). 3값은 [kg-model.md 7.2](../kg-model.md)대로다: 살아 있는 수 `a` ≥ `min_alive`면 `ok`, `a` + 모름 < `min_alive`면 `failed`, 그 밖은 `unknown`. 구성원이 없으면 `unknown`이다. `min_alive`는 소스가 준 값(`stated`)이 먼저이고, 없으면 종류별 가정(`default`, `Registry.AssumedRuleOf`의 표를 SQL로 옮긴 것이고 등급은 `assumed`), 그것도 없으면 `none`이다. 임계가 없으면 가능한 모든 값에서 같은 결과일 때만 채택한다(모두 살아 있으면 `ok`, 살아 있을 수 있는 것이 없으면 `failed`). `status_facts_only`는 `fact`인 임계만 쓴다. `spare`는 살아 있는 수 − `min_alive`이고 0이면 잃을 구성원이 없다(`WHERE status = 'ok' AND spare = 0`이 "여유 0인 그룹"이다). 뷰는 그룹, `MEMBER_OF`, `oper_state`, `min_alive`가 있는 모델에서만 만든다.
6. **식별 이력은 뷰 `identity_event`로 읽는다(REQ-104).** 객체의 내부 ID는 처음 관측한 식별 키에서 정해져 바뀌지 않고, 병합과 분리와 되살림은 `identity_event`에 변경 번호 순서로 남는다(저장은 있었다). 뷰는 변경 번호, 순서, 때, 종류, 흡수된 객체와 남은 객체의 번호, 바뀐 링크의 옛 참조와 새 참조를 준다. 과거 시점의 읽기는 변경 번호 조건으로 하고 이력은 되감지 않는다.

## 남긴 것

- 완전성 선언의 저장과 읽기(1항): 정의 저장소의 항목으로 W2의 정의 변경 관리 위에서 한다. 이 결정은 모양만 정했다. REQ-103은 그때까지 일부다.
- 링크와 그룹 구성원의 의도와 관측 대조(2항), 의도와 관측이 다른 것만 모은 목록 읽기.
- 병합과 분리를 만드는 쪽(식별 예외 "같다/다르다"의 적용)과 흡수된 링크 ID의 대응을 변경 알림과 충족률에 쓰는 것(REQ-104의 나머지). 읽기 쪽 최소 형태까지 했다.
- 구성원 상태의 신선도를 그룹 평가에 쓰는 것(`oper_state_at`은 쓴 때다), 용량 방식(`capacity_sum`)의 그룹, 그룹의 그룹.
- 기대값 확인의 MCP 툴과 소스를 다시 읽는 확인.

## 결과

- 응답의 `freshness.state`가 값에 따라 `fresh`, `stale`일 수 있다(전에는 늘 `no_expected_period`). 기본값 때문에 `dynamic` 속성을 한 시간 넘게 못 본 응답은 `stale`이다. 실행 서비스가 없는 서버(관찰자가 없음)는 쓴 때만 안다.
- 모델 파일에 `fresh_within`을 쓰지 않은 모델은 해시와 저장이 그대로다.
- 새 경로 하나(`value-checks`)와 뷰 둘(`redundancy_status`, `identity_event`)이 생겼다. 응답에는 필드만 더했다.
