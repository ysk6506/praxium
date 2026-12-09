---
title: "ADR-0177 정의의 계보 REST: 계보 그래프, 영향 분석, 값의 규칙 추적"
kind: decision
status: active
enforced_by:
  - backend/internal/lineage/lineage_test.go
  - backend/internal/httpapi/lineage_test.go
  - backend/cmd/praxium/defitems_lineage_test.go
touches_protected:
  - docs/design-docs/adr/**
  - harness/config/architecture.yaml
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/definitions-lineage.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
amends:
  - adr: "0014"
    what: 결정 11의 계보를 저장하지 않고 문서에서 계산하는 첫 구현의 모양과 범위를 정함
amended_by:
  - adr: "0201"
    what: 결정 5가 미룬 `readers`를 영향 분석에 더한다
---
# ADR-0177 정의의 계보 REST: 계보 그래프, 영향 분석, 값의 규칙 추적

## 맥락

사용자는 "이 속성 값은 어느 소스·데이터셋·매핑 규칙에서 왔나", "이 정의를 누가 쓰나", "바꾸면 무엇이 영향받나"를 물을 수 있어야 한다(REQ-122, REQ-172, REQ-186). 소스와 매핑은 이미 정의 저장소의 항목이고(ADR-0132), 객체와 링크는 원본 레코드의 참조(`<소스>/<데이터셋>/<행 키>`)를 가진다.

## 결정

1. **계보는 저장하지 않고 요청 때 문서에서 계산한다.** 머리의 소스와 매핑 문서(정제의 연산은 고정 목록이다)에서 그래프를 만든다. 새 테이블이 없다. 노드는 소스, 데이터셋, 컬럼, 정제, 피드, 객체 타입, 속성, 식별자, 링크 타입, 링크 속성이고, 간선은 데이터가 흐르는 쪽으로 `has_dataset`, `has_column`, `reads`, `column_from`, `filters`, `maps_to`, `produces`, `defines_link`다.
2. **라우트.** `GET /v1/definitions-lineage`(전체, 또는 `item_id`·`node`에서 `direction`으로), `POST /v1/definitions-lineage/what-depends`(대상과 작업 `modify`·`retire`·`delete`), `GET /v1/definitions-lineage/trace`(값의 규칙). 읽는 권한이면 되고 정의 항목 서비스가 있는 서버에서만 답한다(`server.ingest_disabled`).
3. **영향 분석의 분류.** 흐름을 따라가는 대상(항목, 소스, 데이터셋, 컬럼, 피드)은 거기서 만들어지는 항목·타입·속성·링크 타입을, 타입·속성·링크 타입은 그것을 만드는 매핑을 답한다. 삭제나 폐기에서 문서가 없어지는 것을 이름으로 가리키고 그 길이 모두 직접이면 `will_break`, 행이나 값만 달라지면 `may_change`다. 수정은 모두 `may_change`다. 대상을 가진 항목 자신은 쓰는 쪽에 넣지 않는다.
4. **값의 추적.** 값이 가진 `source_ref`로 레코드를 가리키고, 그 소스의 매핑에서 그 데이터셋을 읽는 피드(또는 링크 정의)의 규칙을 찾아 컬럼, 순위, 근거, 사이의 정제 연산을 답한다. 값마다 규칙을 저장하지 않으므로(ADR-0008) 답은 머리의 정의에 대한 것이고, `kg`를 주면 그 KG가 같은 정의 세트로 만들어졌는지(`built_with_these_definitions`) 함께 답한다.
5. **이번에 안 하는 것.** 저장해 둔 범위와 서비스 계정의 사용 이력(`readers`), 열린 제안(`open_proposals`), 타입의 객체 수는 그 저장 구조가 생길 때 더한다. 브랜치의 오버레이 위의 계산과 도출한 그룹, 기대 조건, 목표, 알림 규칙 노드도 그 항목이 생길 때 더한다.

6. **하네스 설정.** 새 단위 `core.lineage`(core.ingest만 읽는다)를 `architecture.yaml`에 등록하고 `adapter.http`가 읽을 수 있게 한다. 경로 이름은 아래와 같다.
7. **경로 이름.** `definitions-lineage`는 하나의 그래프이고 `trace`는 동작이라 복수형이 아니다. 설계 문서(rest-api-resources-data.md 5-3)가 이미 정한 이름이라서 하네스의 `singular_segments`에 둔다.

## 결과

- 새 의존성과 새 오류 코드가 없다.
- 응답은 `readers`, `open_proposals`, `object_count`, `unreadable`을 아직 주지 않는다(설계 문서 12-4 중 `depends`와 타입 목록까지).
