---
title: ADR-0206 소스 프리셋과 가상화 관리 도구의 관계 매핑 표를 요구사항에서 뺀다
kind: decision
status: active
enforced_by:
  - none
no_enforcement_reason: 요구사항에서 줄을 빼는 결정이다. 빼고 남은 요구사항은 각자 시험이 있고, 번호를 가리키는 문서의 연결은 TRACE 검사와 DOC 검사가 본다.
touches_protected:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0008-ingestion.md
  - docs/design-docs/adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md
  - docs/design-docs/adr/0059-model-links-and-redundancy-loss.md
updates_docs:
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/ingestion.md
  - docs/design-docs/model-links.md
  - docs/design-docs/sources-and-adapters.md
  - docs/design-docs/glossary.md
  - docs/references/owner-requirements-from-terrarium.md
amends:
  - adr: "0008"
    what: 결정 1의 프리셋(소스 제품에 맞춘 데이터)과 그 요구사항 REQ-110을 뺀다. 어댑터는 그대로다
  - adr: "0058"
    what: 프리셋 없이 정의가 요청을 적는 방식이 첫 구현이 아니라 계속 가는 방식이 된다. 프리셋을 나중에 더하지 않는다
  - adr: "0059"
    what: 가상화 관리 도구의 관계 매핑 표(REQ-433)와 표를 인스턴스에서 확인한 뒤 확정한다는 요구(REQ-434)를 뺀다
amends_tests: []
decision_hash: 2af52f335030189f
---
# ADR-0206 소스 프리셋과 가상화 관리 도구의 관계 매핑 표를 요구사항에서 뺀다

## 맥락

제품 책임자가 정했다. 사용자는 소스와 매핑 정의(JSON), 정제 연산, 링크 조건, 매핑 제안과 미리 보기로 어떤 제품의 응답이든 직접 매핑할 수 있다.

## 결정

1. **뺀 요구사항 줄.** REQ-110(어댑터와 프리셋), REQ-433(가상화 관리 도구의 관계 매핑 표), REQ-434(매핑 표와 추가할 타입의 확정 조건)를 요구사항 문서에서 없앤다. 이 번호나 프리셋을 할 일로 가리키는 설계 문서, 안내서, 용어집의 언급은 "ADR-0206으로 뺌"으로 고치거나 지운다. 번호는 다시 쓰지 않는다.
2. **어댑터.** 파일, HTTP JSON, 읽기 전용 SQL 어댑터는 REQ-401과 이미 구현한 요구가 다룬다. 프리셋을 빼도 바뀌지 않는다.
3. **특정 제품에 맞춘 정의.** 사용하는 쪽이 자기 정의로 둔다. 제품은 제품별 정의 파일을 포함하지 않는다.
4. **매핑하지 않은 값과 관계 쌍을 알려 주는 일반 검사.** 표가 주던 쓸모("표에 없는 관계 쌍을 문제 목록에 남김")는 이 일반 검사로 따로 다룬다. 이 변경에서는 만들지 않고 결정에만 적는다.
5. **예정 경로와 수집 봉투의 필드.** 예정 경로 `GET /v1/presets`를 계획에서 없애고, 아무 데서도 쓰지 않는 수집 봉투의 `preset` 필드(읽기만 하고 쓰지 않았다)를 지운다. 봉투에 모르는 필드가 있어도 거절하지 않으므로, 이 필드를 보내는 수집기도 그대로 받는다.

## 이유

- 프리셋은 제품별로 미리 써 둔 정의 파일일 뿐이어서 새 능력이 아니다. 어떤 제품이든 사용자가 직접 매핑할 수 있다.
- 관계 매핑 표는 링크 정의를 줄여 쓰는 문법일 뿐이라 새 능력이 아니다.
- 특정 제품에 맞춘 정의는 그 제품을 쓰는 쪽이 자기 정의로 두는 편이 맞고, 공개 제품이 약속할 일이 아니다.

## 결과

- 요구사항에서 REQ-110, 433, 434가 사라진다.
- 계획 경로에서 `/v1/presets`가 사라진다.
- REQ-263의 "REQ-110에서 분리한 요구"는 "ADR-0206으로 뺌"을 덧붙인 채 남는다.
