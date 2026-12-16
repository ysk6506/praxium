---
title: "ADR-0174 정의 항목 REST: 목록, 하나 읽기, 검사, 미리 보기, 적용과 어댑터 목록"
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/defitems_test.go
  - backend/cmd/praxium/defitems_test.go
touches_protected:
  - docs/design-docs/adr/**
updates_docs:
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/definitions.md
amends:
  - adr: "0058"
    what: 정의 항목 REST의 모양과 이번에 구현하는 범위를 정함
amended_by:
  - adr: "0178"
    what: 소스 탐색의 샘플 핸들을 미리 보기에 잇고, 소스 목록에 능력과 보호 상태를 더함
  - adr: "0241"
    what: definition-items의 apply와 validate를 없애고 제안 경로로 모은다(결정 2)
---
# ADR-0174 정의 항목 REST: 목록, 하나 읽기, 검사, 미리 보기, 적용과 어댑터 목록

## 맥락

소스와 매핑 편집 화면이 부를 REST가 필요하다(REQ-496, REQ-446, REQ-485). 정의 저장소(ADR-0132)에는 저장 경로(`proposeOnce`)와 컴파일 검사가 이미 있다.

## 결정

1. **라우트.** `GET /v1/adapters`, `GET /v1/definition-items`, `GET /v1/definition-items/{item_id}`(저장된 문서 그대로가 내보내기), `POST /v1/definition-items:validate`, `:preview`, `:apply`. 읽기는 읽는 권한, 적용은 편집자다.
2. **적용은 기존 저장 경로를 그대로 쓴다.** 한 요청에 항목 여러 개를 담아 한 번에 저장하고(컬럼을 지운 소스와 그것을 읽던 매핑을 함께 고친다), 저장 전에 모든 소스와 매핑을 함께 컴파일해 깨지면 거절한다. 오류는 문서·위치(JSON 포인터)·코드와 함께 준다. `Idempotency-Key`와 `If-Match`(`"r<리비전>"`)를 받는다.
3. **능력 나눔.** `ClassifyChange`가 접속 변경이라고 하면 `run_sources`가 있어야 저장되고, 없으면 거절한다(REQ-439, REQ-745). 저장은 감사 줄(`audit:true`)로 남긴다(REQ-445).
4. **시크릿.** 값이 들어 있다고 확실한 문서는 저장하지 않고 거절한다(REQ-440). 없는 시크릿을 가리키는 정의는 저장되고, 실행이 "시크릿을 넣으라"고 답한다.
5. **`disabled`.** 꺼진 소스는 저장은 되고 실행이 거절된다(`conflict.state_not_allowed`, 이유 `disabled`).
6. **미리 보기는 요청이 준 샘플로만 계산한다.** 저장된 원본 레코드와 소스 탐색의 샘플 핸들은 그 경로가 생길 때 잇는다. 값은 `inspect_sources`가 있을 때만 준다.

## 결과

- 새 의존성과 새 오류 코드가 없다.
- 남은 것: 저장된 레코드로 하는 미리 보기, `GET /v1/sources`의 정의·리비전·능력, KG마다의 묶음(REQ-438), 명령줄의 내보내기 명령.
