---
title: ADR-0225 제안 거절, 감사 기록 조회, 오류 코드의 params, 동시 수정의 If-Match 한 가지 규칙
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/reject_proposal_test.go
  - backend/internal/httpapi/proposal_changes_test.go
  - backend/internal/httpapi/audit_filters_test.go
  - backend/internal/pgstore/audit_test.go
  - backend/internal/contract/problems_params_test.go
  - backend/internal/contract/preconditions_test.go
  - backend/internal/httpapi/problem_witness_test.go
  - backend/internal/httpapi/problem_codes_scan_test.go
  - backend/internal/httpapi/alerts_rest_test.go
  - backend/internal/httpapi/grants_rest_test.go
  - backend/internal/httpapi/sourceops_test.go
touches_protected: []
updates_docs:
  - docs/design-docs/rest-api-feature-routes.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
amends: []
amends_tests: []
decision_hash: 5cd840994016385c
amended_by:
  - adr: "0253"
    what: 오류 본문에 `detail`(무슨 일인지), `instance`, `fix`(무엇을 하면 되는지)와 필드 오류의 `message`를 더한다(RFC 9457 멤버는 맨 위 그대로), 412의 `changed_fields`(읽은 때의 내용을 알 때만)
---
# ADR-0225 제안 거절, 감사 기록 조회, 오류 코드의 params, 동시 수정의 If-Match 한 가지 규칙

## 맥락

화면 팀이 계약만 보고 만들 때 막히는 곳이 넷 있었다. 승인자가 제안을 거절할 길이 없었다(닫기만 있고 사유가 필수가 아니었다). 감사 기록은 기간과 행위자로 거를 수 없었다. 오류 코드 목록에는 params의 키가 없었고 정의 검사 코드가 빠져 있어, 화면이 코드마다 문구를 만들 재료가 모자랐다. 바꾸기의 동시 수정 막이가 자원마다 달랐다(헤더 `If-Match`, 본문의 `current_version`, `expect_version`, `content_hash`, 아예 없음).

## 결정

1. **제안 거절.** `POST /v1/proposals/{proposal_id}:reject`(본문 `content_hash`와 필수 `reason`). 승인할 수 있는 사람이 같은 규칙으로 거절하고(작성자 제외), 제안과 브랜치가 `closed`(`close_reason: rejected`, `close_note`)가 된다. 감사 기록에 `definition_proposal_rejected`(막히면 `definition_rejection_refused`)를 남긴다. 승인 화면의 재료는 `GET /v1/proposals/{id}/entries`(항목마다 차이), 제안 상세(위험 이유, 드라이 런), 정의 계보로 채운다.
2. **감사 기록 조회.** 기간(`filter[at][range]=<시작>..<끝>`), `action`(같음, 목록, `prefix`), `actor`, `target_kind`, `target_id`, `outcome`로 거르고 여섯 열로 정렬한다. 기존 색인(`audit_record_at` 외 셋)으로 충분하고 큰 표에서 순차 읽기가 없음을 테스트가 EXPLAIN으로 확인하므로 마이그레이션은 없다. 한 번에 읽는 상한(5,000줄)에 걸리면 `meta.result_complete`가 알린다.
3. **오류 코드.** `GET /v1/catalog/error-codes` 항목은 `params`(키 목록)와 `kind`(`problem`, `definition_check`)를 갖고, 정의 검사 코드가 합쳐진다. 코드와 키는 계약이다. 서버가 쓰는 코드 문자열이 목록에 없으면 테스트가 실패하고, 테스트 중 서버가 보낸 모든 문제와 필드 오류의 키가 목록에 없어도 실패한다(이 검사로 코드에 있던 목록 밖 코드 `invalid_input.body_malformed`를 고쳤다). 사람이 읽는 문구는 화면 팀이 만든다.
4. **동시 수정은 한 규칙.** 정의 경로 밖의 바꿀 수 있는 자원은 읽을 때 `ETag`(목록 항목과 상세에는 필드 `etag`도), 바꾸거나 지울 때 `If-Match`를 쓴다. 헤더가 없으면 428 `invalid_input.precondition_required`, 다르면 412 `conflict.version_mismatch`(`current_etag`와 `ETag` 헤더), `*`는 아무 태그, 쉼표로 나열한 여러 태그는 그중 하나와 맞으면 된다. 판정은 `call.ifMatch` 한 곳이고, 계약 테스트가 모든 PUT, PATCH, DELETE와 아래 표의 액션이 `If-Match`, 412, 428을 선언하고 읽기 답이 `ETag`를 주는지 검사한다.

| 자원과 바꾸기 | 이전 | 이후 |
| --- | --- | --- |
| 저장한 질의, 목표, 알림 규칙, 간선 정의, 타입 오버레이(PUT, DELETE) | `If-Match` 헤더(ADR-0222) | 그대로 |
| 그래프 저장소(PATCH, DELETE), KG(PATCH) | `If-Match` 헤더, 자원별 판정 함수 | 그대로, 판정은 `ifMatch` 한 곳 |
| 시크릿 설정(PATCH, DELETE) | `If-Match` 헤더, 따로 만든 판정 함수 | 그대로, 판정은 `ifMatch` 한 곳 |
| 시크릿 새 버전 | 본문 `current_version`(선택) | `If-Match` 필수, `current_version` 없앰 |
| 시크릿 버전 폐기 | 없음 | `If-Match` 필수 |
| 권한 부여 철회 | 없음(두 번 하면 409) | `If-Match` 필수, `GET /v1/grants/{grant_id}`와 목록의 `etag` |
| 알림 확인, 묵음, 묵음 해제 | 없음 | `If-Match` 필수, 태그는 상태, 재발, 확인, 묵음, 해결로 만든다 |
| 정의 항목 쓰기 | 본문 `if_match`(ADR-0222) | 그대로(정의 경로) |
| 브랜치 편집 | 본문 `expect_version` | 그대로(정의 경로) |
| 제안 승인과 거절 | 본문 `content_hash`(승인하는 내용이 그것임을 묶는다) | 그대로 |
| 사용자와 서비스 계정 비활성, 토큰 폐기, 시크릿의 `hold-sources`와 `release-sources`, 질의 스위치 복원, 동기화 실행 취소와 확정과 버림 | 없음 | 없음. 한 방향의 상태 전이이거나 되풀이해도 결과가 같고 상태 자체가 조건이다 |

## 결과

화면은 읽을 때 받은 태그를 바꿀 때 `If-Match`로 보낸다. 시크릿 새 버전, 시크릿 버전 폐기, 권한 철회, 알림 처리는 헤더를 새로 요구한다(없으면 428). 알림 확인을 되풀이하면 이전 태그로는 412가 되므로 화면은 다시 읽고 보낸다.
