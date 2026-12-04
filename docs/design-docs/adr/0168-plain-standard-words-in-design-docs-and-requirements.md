---
title: ADR-0168 설계 문서와 요구사항의 낯선 말을 표준 용어로 바꾸고, 결정 기록은 용어집의 대응 목록으로 읽는다
kind: decision
status: active
enforced_by:
  - harness/src/checks/doc-terms.ts
touches_protected:
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion-usability.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-web-cli-release.md
updates_docs:
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/glossary.md
  - docs/exec-plans/active/plan.md
decision_hash: b5a90e59272b154c
---
# ADR-0168 설계 문서와 요구사항의 낯선 말을 표준 용어로 바꾸고, 결정 기록은 용어집의 대응 목록으로 읽는다

## 맥락

설계 문서, 요구사항, 안내서에 한국의 IT 실무자가 쓰지 않는 지어낸 말이 많이 쌓였다. 예를 들면 `판`(프로그램 버전), `머리`(최신 정의 세트), `든 세트`(서버가 쓰고 있는 정의 세트), `따라가기`(반영), `끝에서 끝까지`(E2E), `관문`(게이트) 같은 말이다. 제품 책임자가 문서를 읽고 무슨 뜻인지 알 수 없다고 했다. 이 저장소는 다른 개발팀이 포크해 이어 갈 수 있어야 하고, 그 팀의 개발자와 코딩 에이전트는 문서만 보고 일한다. 용어집의 규칙(ADR-0029: 현장에서 통용되는 표준 용어를 쓰고 새 말을 지어내지 않는다)은 있었지만, 검사가 읽는 사전에는 여러 뜻을 가진 일상어를 넣을 수 없어서 이런 말을 막지 못했다.

사용자가 읽는 안내서와 릴리스 노트는 앞서 고쳤다(#165, `v0.1.0-beta.2`).

## 결정

1. **설계 문서, 요구사항, ARCHITECTURE.md, 문서 색인, 계획의 낯선 말을 표준 용어로 바꾼다.** 뜻, 숫자, 결정, 요구사항의 번호와 상태와 근거 열, 명령, 코드 이름, 오류 코드, 링크 주소는 바꾸지 않는다. 코드 블록 안은 그대로 둔다. 요구사항 문장은 테스트가 그대로 읽지 않는 것을 확인하고 바꾼다.
2. **결정 기록은 바꾸지 않는다.** 확정된 결정 기록은 본문을 바꿀 수 없다(DOC070). 대신 [용어집](../glossary.md)에 "결정 기록의 옛 표현" 목록을 두고, 옛 결정 기록은 그 목록의 대응으로 읽는다. 새 결정 기록은 표준 용어로 쓴다.
3. **검사의 사전에는 넣지 않는다.** 옛 표현 대부분이 여러 뜻을 가진 일상어(`판`, `자리`, `쪽`, `물러나다`)라서 용어집의 규칙상 사전의 항목이 될 수 없다(`ambiguous_words`). 뜻이 하나인 합성어(`든 세트`, `머리 정의`)를 넣으면 고칠 수 없는 옛 결정 기록이 `WORD003`으로 실패한다. 그래서 재발은 작성할 때의 규칙(용어집의 쓰는 법)과 검토로 막는다.

## 결과

- 설계 문서 57개 가운데 고칠 말이 있던 문서, 요구사항 문서 10개, ARCHITECTURE.md, 문서 색인의 손으로 쓴 부분, 계획을 고쳤다. 줄 수는 거의 그대로다.
- 정의 세트 설계 문서의 제목이 "KG에 정의 세트를 반영하기"가 되었고, 그 문서를 가리키는 링크 글자를 맞췄다.
- 문서 색인의 문서 목록은 생성되는 부분이라 다음 정리 작업이 새 제목으로 다시 만든다.

## 알려진 한계

- 옛 결정 기록 165개에는 옛 표현이 남는다. 읽는 사람은 용어집의 목록을 봐야 한다.
- 새 문서에 지어낸 말이 다시 들어오는 것을 검사가 모두 막지는 못한다. 문서를 검토할 때 용어집의 쓰는 법에 비춰 본다.
