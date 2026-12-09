---
title: ADR-0202 남은 웹 화면 요구와 로컬 모드 수집 기본값 요구를 요구사항에서 뺀다
kind: decision
status: active
enforced_by:
  - none
no_enforcement_reason: 요구사항에서 줄을 빼는 결정이다. 빼고 남은 요구사항은 각자 시험이 있고, 번호를 가리키는 문서의 연결은 TRACE 검사와 DOC 검사가 본다.
touches_protected:
  - docs/product-specs/requirements-web-cli-release.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements.md
  - docs/design-docs/adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md
  - docs/design-docs/adr/0069-screens-live-in-this-repo-and-stay-replaceable.md
  - docs/design-docs/adr/0080-redesign-storage-and-queries-on-one-postgresql.md
  - docs/design-docs/adr/0139-command-line-ingestion-and-local-on-postgresql.md
updates_docs:
  - docs/design-docs/temporary-console.md
  - docs/design-docs/rest-api-resources-additions.md
  - docs/design-docs/source-editing.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0069"
    what: 화면이 이 리포지토리에 있다는 결정의 요구사항 REQ-209를 뺀다. 이미 있는 `apps/web`은 그대로다
  - adr: "0058"
    what: 소스와 매핑을 편집하는 화면(REQ-448)을 요구사항에서 뺀다
  - adr: "0080"
    what: 화면의 내장 읽기(REQ-591)와 질의 화면(REQ-601)을 요구사항에서 뺀다
  - adr: "0139"
    what: 1차 베타 `local`의 수집 기본값과 `local`의 키와 입력 폴더 위치를 하지 않는다
amends_tests: []
decision_hash: 0faca7ef07e8f01a
---
# ADR-0202 남은 웹 화면 요구와 로컬 모드 수집 기본값 요구를 요구사항에서 뺀다

## 맥락

제품 책임자가 정했다. 웹 화면은 사내에서 백엔드를 검증한 뒤 따로 만든다. 로컬 모드의 수집 기본값은 하지 않는다.

## 결정

1. **뺀 요구사항 줄.** REQ-209(화면의 위치와 교체하기 쉬운 구조), REQ-448(소스와 매핑 편집 화면), REQ-591(화면의 내장 읽기), REQ-601(질의 화면)을 요구사항 문서에서 없앤다. 이 번호를 가리키는 안내서, 계획, 설계 문서의 언급은 "ADR-0202로 뺌"으로 고치거나 지운다.
2. **REQ-624.** 질의 화면과 화면의 계획 표시는 빼고, REST로 끝난 내용(실행 계획, 저장할 때 예상 비용과 행 수, 어긋남 경고, 계획의 설정)만 남긴다.
3. **REQ-444.** 개발 모드와 `local`에서 수집이 켜짐인 기본값, `local`의 키 위치, `local`의 입력 폴더 위치, `local`의 실행과 정의 쓰기 경로를 뺀다. 구현한 플래그(기본은 모든 모드에서 꺼짐)만 남긴다. 1차 베타의 `local`은 읽기만 하고 수집은 `ingest run`이다(ADR-0139 그대로).
4. **그대로 두는 것.** 이미 있는 화면 코드(`apps/web`)와 이미 구현한 화면 요구(REQ-275~279, 296~299, 315~319, 381, 407~409, 449, 736, 779 등)는 그대로 둔다. 코드는 바꾸지 않는다.
5. **계획.** 화면에 관한 할 일은 "사내에서 따로"로 적는다.

## 이유

- 화면의 설계(UX와 UI)는 사내에서 백엔드를 검증한 뒤에 하는 편이 맞고, 지금 요구사항에 예정으로 남겨 두면 이 리포지토리가 하지 않을 일을 약속하게 된다.
- `local`은 읽기 전용으로 쓰고 수집은 `ingest run`으로 하면 되므로, 켜짐 기본값과 `local` 전용 키·폴더 위치는 필요가 없다.

## 결과

- 요구사항에서 REQ-209, 448, 591, 601이 사라진다. 번호는 다시 쓰지 않는다.
- REQ-624, REQ-444의 `일부 구현` 표시를 내린다.
