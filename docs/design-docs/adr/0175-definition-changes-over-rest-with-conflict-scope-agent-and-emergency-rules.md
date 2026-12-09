---
title: ADR-0175 정의의 브랜치, 제안, 병합을 REST로 열고 충돌, 승인 범위, 에이전트 승인 금지, 긴급 리버트, solo 표시를 더한다
kind: decision
status: active
enforced_by:
  - backend/internal/definitions/rules_test.go
  - backend/internal/httpapi/dfc_changes_test.go
  - backend/cmd/praxium/dfc_desk_test.go
touches_protected:
  - harness/config/architecture.yaml
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-access.md
updates_docs:
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/rest-api-feature-routes.md
amends_tests: []
---
# ADR-0175 정의의 브랜치, 제안, 병합을 REST로 열고 충돌, 승인 범위, 에이전트 승인 금지, 긴급 리버트, solo 표시를 더한다

## 맥락
브랜치, 제안, 승인, 병합, 복원은 `definitions` 패키지와 명령줄에만 있었다. 웹 화면과 에이전트가 같은 길로 부르려면 REST가 필요하고, 충돌과 승인과 리버트의 검사가 빠져 있었다.

## 결정
1. **경로.** 설계 문서의 이름을 따른다: `GET, POST /v1/branches`, `GET /v1/branches/{id}`, `POST /v1/branches/{id}/items:batch`, `GET /v1/branches/{id}/conflicts`, `GET /v1/proposals`, `GET /v1/proposals/{id}`, `POST /v1/proposals/{id}:request-review|approve|close`, `POST /v1/definition-sets/{set_no}/restores`. 제안은 브랜치와 하나로 열리므로 `POST /v1/proposals`는 두지 않는다. 큐가 없는 동안 사람이 병합하는 `POST /v1/proposals/{id}:merge`를 더한다(큐가 생기면 서버가 병합하고 이 경로는 남기지 않는다).
2. **병합 전에 충돌 셋을 잡는다.** 같은 항목을 둘이 수정한 것(`same_item`, 기존의 stale), 한 이름을 두 항목이 갖게 되는 의미 충돌(`semantic`), 병합 결과가 검사에 걸리는 결과 충돌(`result`). `Conflicts`는 쓰지 않고 보여 주며 병합은 의미 충돌을 거절한다.
3. **승인.** 사람만 승인한다(`Actor.Kind`, 에이전트는 `RunID`와 `OnBehalfOf`를 남긴다). 작성자, 에이전트가 대신한 사람, 같은 위임자는 승인하지 못한다. 승인자는 바뀐 항목의 소속 범위를 가져야 하고(`Policy.Belongs`, `ApproverScopes`), 조직 표준 항목은 `model_steward`가 승인한다. 범위를 가진 권한 부여가 아직 없어서 승인자의 범위는 전체로 본다.
4. **리버트.** 영향(병합 검사가 거절하는 것)이 있으면 막고 보여 준다(`blocked.proposal`, `dry_run`으로 미리 본다). `admin`만 `emergency_reason`을 붙여 진행하고, 제안과 승인에 긴급 표시가 남으며 `admin`이 그 제안을 승인할 수 있다. 리버트는 언제나 새 제안이다. 질의 측을 이전 KG 버전에 고정하는 것은 이 결정 밖이다.
5. **solo.** 공개 설정 `-solo-approval`(기본 꺼짐)을 켜면 승인에 `solo`가 표시되고 감사 줄에 남으며 준비 상태(`/v1/health/ready`)에 `warnings`가 나온다.
6. **서버 연결.** 데이터 폴더가 있으면 요청마다 폴더를 열고, 바꾸는 요청은 명령과 같은 잠금을 잡는다. 잠금이 잡혀 있으면(파일 저장소를 쓰는 서버 자신이 잡은 경우 포함) `server.unavailable`로 답한다. 새 헤드는 서버의 기존 따라가기가 받는다.
7. **구조.** 경로는 `definitions` 서비스를 그대로 쓰므로 `adapter.http`가 `core.definitions`를 가져올 수 있게 `harness/config/architecture.yaml`의 허용 목록에 더한다(아래 방향으로만 가져오고, 서비스는 HTTP를 모른다).
