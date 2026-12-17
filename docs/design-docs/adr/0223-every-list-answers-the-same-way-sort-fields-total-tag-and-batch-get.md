---
title: ADR-0223 모든 목록이 같은 방식으로 답한다 - 하나의 메타, 정렬과 필드 선택, 요청할 때의 총 개수, 본문 해시 ETag, 객체 정렬과 `batch-get`, 목록 규칙을 하네스가 검사한다
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/lcv_lists_test.go
  - backend/internal/httpapi/lcv_objects_test.go
  - backend/internal/httpapi/lcv_observe_test.go
  - backend/internal/query/lcv_sort_test.go
  - backend/internal/kgsql/lcv_parity_test.go
  - backend/internal/kgread/lcv_batch_test.go
  - harness/src/checks/api-lint.test.ts
touches_protected:
  - harness/src/checks/api-lint-operations.ts
  - harness/src/checks/api-lint.ts
  - harness/src/checks/api-lint.test.ts
  - harness/src/test-support/api-fixture.ts
updates_docs:
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/harness-guide.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-query-api.md
amends: []
amends_tests: []
decision_hash: aa154da9edc84735
amended_by:
  - adr: "0241"
    what: 총 개수에 상한과 total_relation을 두고 API019를 바꾼다(결정 1)
  - adr: "0253"
    what: 객체 찾기와 이웃, 도달 집합, 일괄 읽기, 버전 차이가 `data.items`가 아니라 `data` 배열로 답하고, 목록의 ETag를 모든 목록으로 넓힌다
---
# ADR-0223 모든 목록이 같은 방식으로 답한다 - 하나의 메타, 정렬과 필드 선택, 요청할 때의 총 개수, 본문 해시 ETag, 객체 정렬과 `batch-get`, 목록 규칙을 하네스가 검사한다

## 맥락

화면은 목록마다 다른 코드를 써야 했다. 정의 읽기 목록(객체 유형, 권한, 감사 기록)은 필터, 정렬, 필드 선택, 총 개수, ETag를 모두 갖지만 다른 목록은 빠진 칸이 많았다. 객체 목록과 링크 목록은 정렬과 필드 선택이 없었고, 제안과 브랜치 목록은 계약에 정렬과 필드가 없고 ETag도 없었다. 동기화 실행 목록은 정렬, 필드, 총 개수가 없고 페이지 상한이 다른 목록(1,000)과 달랐다(100). 레코드 문제는 첫 페이지에만 총 개수를 줬고, 이벤트와 타임라인은 총 개수도 "더 있음"도 말하지 않았고, `metrics:query`는 페이지를 넘길 수 없었다. 목록 메타도 영역마다 따로 만든 스키마(`KGListMeta`, `IdentityListMeta`, `SyncRunListMeta` 같은 것)가 여섯 개가 넘었다. 객체 목록은 이름만 주기 때문에 화면이 줄마다 `queries:get`을 불러야 했다(N+1).

## 결정

1. **메타는 두 모양뿐이다.** `ListMeta`(`trace_id`, `result_complete`, 가려진 것이 있을 때 `hidden`)와, 개수를 못 세거나 요청할 때만 세는 목록의 `PagedListMeta`(`result_complete`가 `PageComplete`로 `total`이 null일 수 있다). 레지스트리 목록의 `model_hash`가 붙은 메타는 `RegistryListMeta`로 이름을 바꿨다. 영역마다 따로 만든 메타 스키마는 없앴다. `ResultComplete`에 `has_more`(`next_cursor`가 있을 때만 true)를 더했다. 이 변경은 응답에 필드를 더하기만 하므로 깨는 변경이 아니다(`ResultComplete.total`은 계속 필수 정수이다).
2. **총 개수는 요청할 때만 센다.** 동기화 실행, 레코드 문제는 `total=true`일 때 센다(레코드 문제는 첫 페이지에서는 늘 센다). 동기화 실행은 가장 최근 5,000개 안에서만 세고 넘으면 null이다. 이벤트, 타임라인, `metrics:query`는 총 개수 없이 `has_more`만 준다. 알림과 헬스의 `some_hidden`, `hidden_count`는 그대로 두고 `meta.hidden`(`Hidden`)을 함께 준다.
3. **정렬과 필드 선택을 선언한다.** 브랜치, 제안, KG, 그래프 버전, 동기화 실행, 레코드 문제가 `sort`와 `fields`를 계약에 선언한다. 동기화 실행은 기본(최신순) 밖의 정렬을 가장 최근 5,000개 안에서 메모리로 하고 잘리면 `reason: sort_window`로 알린다. 레코드 문제는 문제가 5만 개를 넘는 출처의 정렬을 `invalid_input.param_invalid`로 거절한다(저장소의 순서는 바꾸지 않았다). 한 페이지가 가득 차도 뒤에 항목이 없으면 `next_cursor`를 주지 않는다(동기화 실행, 타임라인은 한 개를 더 읽어 안다). 동기화 실행의 페이지 상한은 서비스 쪽을 바꾸지 않고 HTTP 층이 서비스 페이지를 이어 채워서 1,000으로 맞췄다.
4. **본문 해시 ETag.** 레지스트리 모델 해시로 태그를 붙일 수 없는 목록(브랜치, 제안, 동기화 실행, 레코드 문제, 타임라인, 소스, 알림, 알림 규칙, 헬스, 목표, 지표, 객체 링크)은 KG 읽기와 같이 본문의 해시를 `ETag`로 주고 `If-None-Match`에 304로 답한다. `Cache-Control: no-store`는 `private, no-cache`로 바뀐다.
5. **제안 목록에 위험 등급.** `risk_grade`, `approvals_needed`, `approvals_given`을 항목에 준다. 값은 제안이 보여 주는 드라이런(캐시가 있으면 그것, 호출자의 예산은 쓰지 않는다)과 같다. 합쳐졌거나 닫힌 제안은 null이다. `fields`에 위험 필드가 없고 `filter[risk_grade]`도 없으면 드라이런을 계산하지 않고, 있으면 돌려줄 한 페이지의 항목만(필터가 있으면 모든 제안을) 계산한다. 브랜치는 위험 등급을 갖지 않는다(등급은 제안의 것이다).
6. **객체 정렬(M2)과 `fields`.** `GET /v1/kgs/{kg}/objects`와 `queries:find`는 `sort`로 `object_id`, `display_name`, `object_type`, 또는 후보 유형이 모두 갖는 속성(최대 3개, 마지막에 객체 ID)을 받는다. 속성은 글이나 숫자 한 종류여야 하고, 휘발성이거나 폐기됐거나 호출자의 등급 한도 위에 있으면 거절한다(`invalid_input.sort_field_unknown`, `permission.hidden_attribute`). 값이 없는 객체는 방향과 관계없이 맨 뒤다. 커서는 마지막 항목의 정렬 값을 담는다. 스냅숏 엔진과 SQL 읽기가 같은 순서를 낸다(패리티 테스트). `fields`에 속성 이름(최대 20개)을 적으면 항목에 `attributes`가 `get`과 같은 모양으로 붙고 등급 한도 위의 값은 가려진다. 링크 목록과 `queries:neighbors`는 `step`, `link_type`, `direction`, `peer_type`, `peer_display_name`으로 정렬하고 `fields`로 항목의 필드를 고른다.
7. **`POST /v1/kgs/{kg}/objects:batch-get`.** `object_ids` 1개에서 100개(중복은 한 번)를 `get`과 같은 `include`, 같은 등급 가림과 객체 조건 권한으로 한 상태에서 읽는다. 없는 객체와 읽을 수 없는 객체는 구별하지 않고 `not_found`에 담는다. 돌려준 객체 수만큼 시간당 읽은 객체 수에 센다(REQ-519, REQ-1237). 읽기 역할이 필요하다. 읽기 포트는 선택적 `BatchReader`로 더했고, 없는 읽기는 id마다 `get`으로 대신한다.
8. **하네스 규칙 `API019`.** GET이고 데이터가 배열이거나 `cursor`와 `items`가 있는 모든 목록은 `filter`, `sort`, `fields`(매개변수), `total`(`result_complete`의 속성)을 선언하거나 경로 정의의 `x-list-exempt`에 그 칸의 이유를 적어야 한다. 이유가 비었거나, 선언한 것을 면제하거나, 네 가지가 아닌 이름을 면제하면 거절한다. 규칙을 더하는 것이고 기존 검사는 완화하지 않았다. 닫힌 카탈로그, 시간 순서의 피드처럼 지원할 수 없는 칸은 이유를 적어 면제했다.

## 이유

화면이 목록을 한 가지로 다루려면 선언이 계약에 있어야 하고, 선언을 빼먹는 일을 사람이 아니라 검사가 막아야 한다. 총 개수를 요청할 때만 세게 한 것은 세는 비용이 큰 목록(실행 기록, 문제)에서 매 페이지의 비용을 늘리지 않으면서 필요한 화면에는 값을 주기 위해서다. 깨는 변경을 피하려고 `total`이 필수 정수인 `ResultComplete`를 그대로 두고, 세지 못하는 목록에는 별도의 `PageComplete`를 썼다.

## 한계(알려 둔 것)

- 동기화 실행의 정렬과 총 개수는 가장 최근 5,000개 안이다. 저장소에서 세는 `CountRuns`는 만들지 않았다.
- 레코드 문제의 정렬은 메모리에서 하고 5만 개를 넘으면 거절한다.
- 본문 해시 ETag는 본문을 만든 뒤에 계산하므로 304도 목록을 한 번 읽는다. 읽기를 줄이는 것이 아니라 전송을 줄인다.
- 제안 목록은 캐시가 없는 제안마다 드라이런을 한다(필터가 있을 때는 모든 제안).
- 그 밖의 목록(권한, 토큰, 비밀 값, 질의 같은 것)의 ETag와 객체 목록 밖의 `fields` 선택은 이번에 바꾸지 않았다.

## 대안과 기각 사유

- `ResultComplete.total`을 nullable로 바꾸기: 계약의 기존 필수 정수를 깨는 변경이라 기각했다.
- 총 개수를 늘 세기: 실행 기록과 레코드 문제의 비용이 크다.
- `objects:batch-get`을 만들지 않고 `fields`만 두기: `fields`는 한 유형 목록의 줄을 채우고, id를 이미 아는 화면(링크 목록, 검색 결과)은 `batch-get`이 필요하다. 둘 다 둔다.

## 결과

- REQ-1300부터 REQ-1308까지가 이 결정의 요구사항이다.
- 못 한 것: 동기화 실행의 저장소 쪽 정렬과 개수, 레코드 문제의 저장소 쪽 정렬, 나머지 목록의 본문 해시 ETag.
