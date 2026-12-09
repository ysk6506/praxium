---
title: ADR-0185 모델 규칙의 장치를 만든다 - 일반 규칙과 알림, 점대점 인자, 가정 min_alive, 컬럼 민감 등급
kind: decision
status: active
enforced_by:
  - backend/internal/model/general_test.go
  - backend/internal/model/point_to_point_test.go
  - backend/internal/model/redundancy_default_test.go
  - backend/internal/model/whole_needs_part_default_test.go
  - backend/internal/graph/general_rule_test.go
  - backend/internal/ingest/general_rule_test.go
  - backend/internal/ingest/sensitivity_test.go
touches_protected:
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-ingestion.md
updates_docs:
  - docs/design-docs/model-links.md
  - docs/design-docs/ingestion.md
  - docs/guides/ingest-definitions.md
amends: []
decision_hash: 0000000000000000
---
# ADR-0185 모델 규칙의 장치를 만든다 - 일반 규칙과 알림, 점대점 인자, 가정 min_alive, 컬럼 민감 등급

## 맥락

[ADR-0059](0059-model-links-and-redundancy-loss.md)의 1단계(일반 규칙과 알림)와 [ADR-0008](0008-ingestion.md)의 민감 등급 전파가 코드에 없었다. 1차 클로즈드 베타 동안 표준 모델은 고치지 않는다(REQ-999). 그래서 표준 모델의 내용을 바꿔야 하는 일은 하지 않고, 모델 파일 없이 되는 장치(검사와 기본값을 읽는 코드)만 만든다.

## 결정

1. **일반 규칙은 코드다.** 알려진 조합(모델의 바인딩)이 하나도 맞지 않을 때만 `Registry.BindingOrGeneral`이 일반 규칙을 쓴다. 규칙은 셋이다. (1) 누구나 `RedundancyGroup`(과 하위 타입)의 구성원이다. (2) 그룹이 그룹의 구성원이다(순환은 금지). (3) `runs_on`, `requires`, `supplied_by`, `realized_by`, `managed_by` 링크는 알려진 조합이 구성원 타입으로 가는 곳이면 그 그룹으로도 갈 수 있다. 일반 규칙의 바인딩은 N:M이고 인자를 좁히지 않으며 id가 없다. 모델과 모델 해시는 바뀌지 않는다.
2. **순환 검사는 적용 때 한다.** 적용 검사(`graph`)가 그룹이 그룹의 구성원이 되는 링크마다 도착에서 같은 링크 타입을 따라 올라가 출발에 닿으면 `graph_batch_invalid`로 거부한다. 같은 배치와 이미 있는 링크를 모두 본다.
3. **알림은 링크 정의마다 하나다.** 일반 규칙으로만 통과한 링크 정의는 거부하지 않는다. 정의를 검사할 때 알림(`general_rule_link`)이 생기고, 실행 보고의 `notices`에 코드별 건수로 나온다. 문제와 따로 세고 `-fail-on-problem`은 알림으로 실패하지 않는다. 명령줄 요약에는 `notice` 줄이 나온다. 보고의 `notices`는 지금 정의에서 계산하므로 지난 실행을 다시 읽는 응답에는 없다.
4. **점대점은 바인딩의 `point_to_point`다.** 켤 수 있는 것은 `connected_to` 링크 타입의 바인딩 가운데 양쪽 끝이 네트워크 층의 `Interface`(또는 하위 타입)인 것뿐이다. 모델 검사가 그 밖의 켬을 `model_binding_point_to_point`로 거부한다. 켜면 모델 해시에 들어가고, 꺼 두면 해시가 그대로다. 표준 모델에서 어느 바인딩을 켤지는 베타 뒤에 정한다. 계산이 이 값을 읽는 것은 영향 범위 계산이 다시 생길 때 한다.
5. **가정 `min_alive`는 종류별 표다.** `Registry.AssumedMinAlive`는 쌍(`HaPair`)과 묶음(`Lag`, `EcmpGroup`)에 1, 쿼럼 그룹에 구성원 수의 과반(`n/2 + 1`)을 준다. 구성에 따라 값이 달라지는 종류(RAID 그룹, 전원·냉각 그룹)는 기본값을 주지 않는다. 값의 근거 등급은 언제나 가정이고 읽는 쪽이 가정으로 보여야 한다.
6. **컬럼에 `sensitivity`(open, restricted, confidential)를 적고 정제를 거치며 전파한다.** 정제가 새로 만든 컬럼은 읽은 컬럼 가운데 가장 높은 등급이고, 이름이 바뀌어도 등급이 따라간다. 속성은 읽는 컬럼보다 등급이 낮을 수 없다(`mapping.attribute.sensitivity_below_column`). 낮추려면 속성 매핑에 `lower_sensitivity`(이유)를 적고, 그 매핑을 담은 정의 변경은 admin만 승인한다(`sensitivity_admin_required`).
7. **조직 표준의 승인과 비슷한 것 막기는 지금 있는 것으로 본다.** 조직 속성 변경은 모델 담당자(`model_steward`)가 승인하고(REQ-163), 표준 속성과 비슷한 이름은 경고가 나온다. 여기에 한 대상 안에서 밑줄만 다른 두 조직 속성도 경고한다. 새 타입을 만드는 길(ext 타입)과 비슷한 타입 찾기는 그 길이 생길 때 한다.

## 남긴 것

- 표준 모델 안의 변경은 하지 않았다(REQ-999): 그룹이 장비에 속하는 `PART_OF`의 `whole_needs_part`를 none으로(REQ-423, 기본값과 허용 값을 읽는 코드는 있다), 점대점을 켤 바인딩 3개(REQ-424), 올릴 알려진 조합.
- REQ-433, REQ-434는 실제 인스턴스에서 확인되기 전에는 확정하지 않는다. 이 결정은 관여하지 않는다.

## 결과

- 알려진 조합이 거부하던 그룹 관련 링크가 알림과 함께 통과한다. 그 밖의 링크는 그대로 거부된다.
- 열린 설정이 없는 기존 정의는 그대로 읽힌다(새 필드는 모두 선택이다).
