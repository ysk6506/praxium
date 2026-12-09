---
title: ADR-0187 제안 검사: 위험 등급, 변경 이유와 의도 비교, 병합 큐와 주체별 한도, 매핑의 합성 샘플 테스트
kind: decision
status: active
enforced_by:
  - backend/internal/proposalcheck/proposalcheck_test.go
  - backend/internal/definitions/proposalchecks_test.go
  - backend/internal/httpapi/fpc_proposal_test.go
  - backend/internal/ingest/sampletest_test.go
  - backend/cmd/praxium/fpc_checks_test.go
touches_protected:
  - docs/product-specs/requirements-definitions.md
  - harness/config/architecture.yaml
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/rest-api-feature-routes.md
amends:
  - adr: "0175"
    what: 승인이 위험 등급이 정한 사람 수와 역할을 채워야 승인 상태가 되고, 병합이 큐 순서와 필요 승인을 다시 확인한다
---
# ADR-0187 제안 검사: 위험 등급, 변경 이유와 의도 비교, 병합 큐와 주체별 한도, 매핑의 합성 샘플 테스트

## 맥락
승인자는 제안이 얼마나 위험한지, 작성자가 무엇을 기대했는지, 병합이 어떤 순서로 가는지를 알 수 없었다(REQ-171, REQ-219, REQ-220, REQ-221).
계산은 후보 KG를 돌리지 않고 정의의 변경 내용과 계보(ADR-0177)의 영향 범위에서 한다. 후보 KG 실행은 이 결정 밖이다.

## 결정
1. **새 단위 `core.proposalcheck`.** 등급 계산, 등급이 요구하는 승인, 드라이 런과 의도 비교, 드라이 런 캐시와 예산을 둔다. `core.definitions`는 항목 본문의 뜻을 모르는 채로 두고, 본문을 읽는 규칙은 이 단위가 가진다.
2. **등급.** 항목마다 변경에서 계산하고 제안의 등급은 그 가운데 가장 높은 것이다. 소스의 접속 변경(`ingest.ClassifyChange`), 식별 규칙·타입·데이터셋이 바뀐 피드, 지워진 피드나 항목, 낮아진 민감 등급, 등급을 모르는 종류의 항목은 KG 결과와 무관하게 R3(하한)이다. 이름·일정만 바뀐 소스와 테스트만 바뀐 매핑은 R0, 소스 켜기·끄기·순위와 조직 속성 추가는 R1, 그 밖의 소스·매핑 변경은 R2다. 변경이 닿는 타입이 5개, 의존 항목이 10개를 넘으면 R3(값은 가정).
3. **승인.** R0~R2는 한 사람, R3는 두 사람이고 한 사람은 `admin`이다. 승인은 필요를 채울 때까지 `in_review`로 두고(`Policy.Need`), 같은 사람(같은 위임자)은 한 번만 승인한다. 병합은 그 시점의 등급으로 승인을 다시 확인한다(`approvals_missing`). 혼자 쓰는 배포(`solo_approval`)에서 자기 승인은 한 번이면 된다. 승인에는 승인한 역할이 남는다.
4. **변경 이유.** `:record-rationale`이 계기(`trigger_ref`), 근거(KG 버전, 질의), 의도(`kg_effect`, 항목 수, 닿는 타입), 검토한 대안을 제안에 쓴다. 작성자나 `admin`이 초안·검토 중에만 쓰고, 바뀌면 승인이 무효가 된다. 내용 해시에는 들어가지 않는다.
5. **드라이 런.** `:dry-run`과 제안 조회가 변경 건수, `kg_effect`, 닿는 타입, 등급과 의도 비교(`intent_check`)를 준다. 결과는 (브랜치 내용 해시, 메인 브랜치 해시, 기준 해시) 키로 프로세스 메모리에 두어 재사용하고, 새로 계산하는 `:dry-run`만 주체의 하루 예산(기본 500)에서 뺀다. 예산이 떨어지면 `rate_limited.compute_budget`이다.
6. **병합 큐.** `GET /v1/merge-queue`는 승인된 제안을 승인 시각 순으로 보이고, 같은 항목을 바꾸는 앞선 제안을 `waits_for`로 알린다. 병합은 앞선 제안이 남아 있으면 `blocked.proposal`(`queue_order`)로 거절한다. 직렬 처리는 데이터 폴더 잠금이 이미 보장한다. `GET /v1/merge-policies`는 등급표, 한도, 자동 병합(꺼짐)을 보여 준다.
7. **주체별 한도.** 열린 브랜치 100, 대기(검토 중·승인됨) 제안 50, 하루 제안 500(가정, defaults.md 6절). 넘으면 `rate_limited.compute_budget`이다. 긴급 리버트는 세지 않는다.
8. **참조 소스 승인자.** 매핑 항목은 자기 이름에 더해 읽는 데이터셋을 가진 소스(메인 브랜치의 소스)를 범위로 가진다. 범위를 가진 승인 권한 부여가 아직 없어서 승인자의 범위는 지금도 전체다.
9. **합성 샘플 테스트.** 매핑 문서의 `tests`(이름별: `input` 행, `expect.objects`·`links`·`absent`·`problems`, `mode` contains/exact)를 병합 검사가 매핑의 미리 보기와 같은 실행기(`PreviewSamples`)로 돌리고, 실패는 `item_test_failed` 문제로 병합을 막는다.
10. **구조.** `adapter.http`가 `core.proposalcheck`를 가져올 수 있게 `architecture.yaml`에 더한다. 새 경로 `:record-rationale`, `:dry-run`을 계약에 넣고 `merge-queue`, `merge-policies`는 예정 목록에서 계약으로 옮긴다.

## 결과
- 새 의존성과 새 오류 코드가 없다.
- 남은 것: 후보 KG 실행으로 하는 드라이 런, 정책에 따른 자동 병합(클로즈드 베타), 첫 적용의 사람 확인을 실제로 보류하는 것, 계보상 영향받는 것만 적용을 보류하는 일, 범위를 가진 승인 권한.
