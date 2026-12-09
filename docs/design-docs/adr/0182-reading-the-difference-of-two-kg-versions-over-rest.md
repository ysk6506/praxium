---
title: ADR-0182 두 KG 버전의 차이를 REST로 읽는다
kind: decision
status: active
enforced_by:
  - backend/internal/query/diff_test.go
  - backend/internal/httpapi/kg_versions_test.go
touches_protected:
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-definitions.md
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/rest-api-resources-graph.md
amends_tests: []
---
# ADR-0182 두 KG 버전의 차이를 REST로 읽는다

## 맥락
KG 버전은 바뀌지 않는 확정 지점이지만(ADR-0009), 두 버전의 차이를 읽는 길이 없었다. 정의를 바꾸고 수집한 뒤 "무엇이 달라졌나"를 사람과 에이전트가 같은 길로 읽어야 한다.

## 결정
1. **경로 둘.** `GET /v1/kgs/{kg}/graph-versions`(확정 버전 목록, 오래된 것부터, 페이지 나눔)와 `GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}`(앞 버전에서 뒤 버전까지의 차이). 한 버전을 읽는 경로는 그대로 예정이다.
   경로의 `diff`는 자원 이름이 아니라 두 자원을 견주는 동작이므로 단수 허용 목록(`singular_segments`)에 더한다.
2. **차이는 두 버전을 나란히 읽어 만든다.** 두 스냅샷을 ID 순서로 함께 걸으며 양쪽에 있는 것의 내용 해시를 견준다. 변경 기록(`change_entry`)을 합치지 않으므로 저장소 종류와 무관하고 청크 나눔에 영향받지 않는다. 변하는 속성(`volatile`)은 버전에 없으므로 차이에도 없다.
3. **모양.** 객체와 링크마다 `added`, `changed`, `retired`. 바뀐 것은 속성마다 `added`, `changed`, `removed`와 앞뒤 값(등급과 근거가 바뀌면 그것도), 속성이 아닌 필드(`display_name`, `grade`, `basis`)의 앞뒤. 개수는 객체와 링크 따로. 순서는 객체(ID순), 링크(ID순)이고 `limit`과 `cursor`로 나눈다. `shape=summary`는 개수만. 거름 조건은 `filter[entity]`, `filter[type]`, `filter[change_kind]`.
4. **읽기 권한.** 볼 수 없는 객체와 그 끝에 걸린 링크는 세지도 보이지도 않는다. 읽을 수 있는 한도를 넘는 속성은 값을 비우고 `masked`로 표시한다(변경이 있었다는 사실은 남는다).
5. **거절.** 없는 버전은 `not_found.resource`(`graph_version`), 잘못된 `entity`·`type`·`change_kind`는 `invalid_input.field`, 다른 차이의 커서는 `invalid_input.cursor_invalid`.

## 결과
- 다음에 하는 일: 한 버전 읽기, 변경 번호 사이의 차이(`changes`), 명령줄과 웹 화면.
