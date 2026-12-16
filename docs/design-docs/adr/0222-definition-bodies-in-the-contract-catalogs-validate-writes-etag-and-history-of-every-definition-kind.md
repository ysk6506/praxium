---
title: ADR-0222 정의 종류마다 본문 스키마와 목록과 검사와 쓰기를 계약에 둔다 - ETag와 이력을 모든 종류에 준다
kind: decision
status: active
enforced_by:
  - backend/internal/defkinds/defkinds_test.go
  - backend/internal/httpapi/definition_kinds_test.go
  - backend/cmd/praxium/kds_kinds_test.go
touches_protected:
  - harness/config/architecture.yaml
updates_docs:
  - docs/design-docs/rest-api-feature-routes.md
  - docs/product-specs/requirements-definitions.md
  - docs/guides/definitions-and-upgrades.md
amends: []
amends_tests: []
decision_hash: f3e2d7995fda3050
amended_by:
  - adr: "0232"
    what: 타입 오버레이의 새 속성 번호를 열린 제안이 잡은 번호 위에서 준다
  - adr: "0241"
    what: 정의 종류 일곱 개가 같은 경로 모양을 쓴다(결정 2)
  - adr: "0239"
    what: 정의 본문의 스키마에 `oneOf`를 쓰고 변환 단계를 글자나 객체로 쓴다(결정 12)
---
# ADR-0222 정의 종류마다 본문 스키마와 목록과 검사와 쓰기를 계약에 둔다 - ETag와 이력을 모든 종류에 준다

## 맥락

사내 화면 팀이 정의 편집 폼을 OpenAPI 계약만 보고 만들려면 문서의 필드, 닫힌 값, 검사 결과의 위치, 쓰는 길이 계약에 있어야 한다. 저장한 질의(ADR-0208)만 그렇게 되어 있었고, 목표, 알림 규칙, 간선 정의, 타입 오버레이는 쓰는 라우트가 없거나 검사 문장이 글뿐이었다.

## 결정

1. 정의 종류(소스, 매핑, 타입 오버레이, 저장한 질의, 간선 정의, 목표, 알림 규칙)마다 본문 스키마를 계약에 둔다. 문서를 읽는 Go 구조체와 doc 주석에서 만들고(`praxium contract defschemas`, 새 단위 `adapter.defkinds`), 설명, enum, 기본값은 규칙표에 두며, 계약이 코드가 만든 것과 다르면 테스트가 실패한다. 병합 정책은 정의 종류가 아니라 서버 설정이라 다루지 않는다.
2. 닫힌 목록(정제 연산, 파서, 수집 방식, 정의 종류, 오류 코드 따위)은 검사가 쓰는 코드의 목록에서 만들어 `GET /v1/catalog/{catalog_name}`으로 읽는다. 검사가 받는 값과 목록은 같은 목록에서 나온다.
3. 검사가 알리는 문제는 필드 위치(JSON Pointer), 코드, params, 영어 문장을 가진다. 정의 항목, 제안의 합친 검사, 의도와 마이그레이션 차이가 같다. 코드는 지우거나 다시 쓰지 않는다.
4. 목표, 알림 규칙, 간선 정의, 타입 오버레이는 종류마다 `POST`, `PUT`, `DELETE`와 `:validate` 라우트로 쓴다. 라우트가 브랜치와 제안을 만들고 위험 등급과 승인 경로는 바꾸지 않는다. 타입 오버레이는 사람이 쓰는 모양으로 받아 `praxium model apply`와 같은 계획으로 ID와 번호를 채운다. 마이그레이션은 없다.
5. 정의 항목을 읽으면 `ETag`(`"r<개정>"`)가 오고 바꾸기와 지우기는 `If-Match`가 필요하다(428, 412). 간선 정의 읽기의 `ETag`도 같은 모양이 된다. 정의 경로에만 적용한다.
6. 모든 종류의 항목에 개정 목록, 개정 하나, 두 개정의 차이(JSON Pointer 단위)를 준다.
7. 웹 생성 코드의 이름 목록 `apps/web/src/api/generated/types.ts`는 서식 도구(biome)가 이름을 한 줄씩 풀어서 스키마가 늘면 500줄 한도를 넘는다. 서식 도구나 검사 설정은 바꾸지 않고, 생성기가 이름 목록을 `types.ts`, `types-names-02.ts`처럼 여러 파일로 나누어 쓴다(파일마다 청크 12개). 연산 파일은 이름을 가진 목록에서 직접 가져온다.
