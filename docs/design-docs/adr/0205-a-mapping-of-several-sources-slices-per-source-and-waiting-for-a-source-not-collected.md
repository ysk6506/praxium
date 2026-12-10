---
title: ADR-0205 한 매핑이 여러 소스를 쓴다 - 소스마다 조각으로 자르고 아직 수집하지 않은 소스를 기다림으로 센다
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/msrc_test.go
  - backend/internal/ingest/dset_test.go
  - backend/internal/pgingestmake/msr_flow_test.go
  - backend/internal/lineage/lineage_test.go
  - backend/internal/proposalcheck/candidate_test.go
  - backend/cmd/praxium/firstapply_test.go
  - backend/cmd/praxium/defitems_test.go
touches_protected:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0086-redesign-ingestion-for-tens-of-millions-of-objects.md
  - docs/design-docs/adr/0200-source-extras-input-folder-statistics-line-template-sample-source-limits-credential-flag-and-checks.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/ingestion-at-scale.md
amends:
  - adr: "0086"
    what: 매핑 하나가 소스 하나만 가리킨다는 가정을 풀어 매핑을 소스마다 조각으로 자르고, 한 번도 수집하지 않은 소스를 기다리는 값과 링크를 문제가 아닌 "기다림"으로 센다
  - adr: "0200"
    what: 결정 10이 미룬 REQ-478(한 매핑이 여러 소스를 가리키는 일)을 한다
amends_tests: []
decision_hash: 53651537a9c7ec98
amended_by:
  - adr: "0218"
    what: 결정 5의 "한 번도 올리지 않은 소스"를 "성공한 실행이 KG에 적용된 적 없는 소스"로 바로잡고, 기다림에 이유와 소스별 개수를 붙이고, 오래 가는 기다림을 신호와 헬스로 드러내고, 풀 수 없는 실행이 기다림을 다시 읽지 않게 한다
---
# ADR-0205 한 매핑이 여러 소스를 쓴다 - 소스마다 조각으로 자르고 아직 수집하지 않은 소스를 기다림으로 센다

## 맥락

지금은 매핑 문서 하나가 소스 하나만 가리킨다. 곧 올 "소스 프리셋"과 "가상화 관리 도구 관계 매핑"은 관리 도구와 모니터링 도구처럼 소스 둘 이상을 한 매핑에서 합쳐야 한다(REQ-478, ADR-0200 10절이 따로 정하자고 미룬 일). 어려운 점은 계획, 식별, 다시 계산이 모두 "실행 하나는 소스 하나의 수집이고, 레코드는 (소스, 데이터셋, 키)이며, 그 소스의 원본 레코드만 읽는다"는 ADR-0086의 틀 위에 있다는 것이다. 그 틀을 깨면 SQL, 번호 매기기, 증분 계산이 모두 같이 바뀐다.

## 결정

1. **가리키는 말.** 매핑의 피드, 정제, 합치기(join), 이어붙이기(union)는 다른 소스의 데이터셋을 `<소스 id>.<데이터셋 id>`로 가리킨다. 점은 id에 들어갈 수 없는 글자라(ADR-0075) 모호하지 않다. 점이 없는 이름은 매핑이 짝을 이룬 자기 소스의 데이터셋이나 자기 정제이고, 자기 소스가 없는 매핑이 점 없는 데이터셋 이름을 쓰면 `mapping.dataset.source_needed`로 거절한다. 모르는 소스, 소스에 없는 데이터셋, 모양이 틀린 가리킴은 각각 `mapping.dataset.source_unknown`, `mapping.dataset.not_in_source`, `mapping.dataset.reference_invalid`이다.
2. **실행의 단위는 그대로 소스의 실행이다.** 매핑을 "조각"으로 자른다. 조각은 한 소스의 데이터셋을 읽는 피드, 정제, 링크 정의의 묶음이고 그 소스의 계획이 된다(이름은 그 소스가 아는 대로 점 없이, 매핑 id는 그대로). 한 소스의 조각은 매핑이 달라도 실행을 시작할 때 소스의 계획 하나로 합친다(`MergePlansBySource`). 그래서 소스 A의 실행은 A의 원본 레코드만 읽고 A의 일정, 자격 증명, 안전장치를 그대로 따른다. 다른 소스의 객체는 지금도 그랬듯이 KG의 키 색인으로 찾는 값만 붙이는 피드가 닿는다. 매핑 수준의 실행(여러 소스를 한꺼번에 읽는 실행)은 만들지 않는다: 소스마다 일정과 자격 증명과 안전장치가 다른데 한 실행이 그것을 모두 지켜야 하기 때문이다.
3. **식별과 닫기.** 객체의 근거 참조 `소스/데이터셋/키`는 바뀌지 않고 소스마다 쓴다. 두 소스의 조각이 같은 객체에 근거를 대면 둘 다 남는 동안 객체가 있고, 한쪽이 사라져도 다른 쪽이 있으면 남는다. 닫기는 ADR-0086 그대로 근거가 모두 사라질 때다. 조각이 정의에서 빠지거나 바뀌면 정의 변경으로 보아 전체 계산을 한다(안전장치의 `definitions_changed`).
4. **다시 계산은 소스의 바뀜에서 시작한다.** 영향 집합은 바뀐 레코드와 풀리지 않은 참조에서 시작해 객체로 퍼지는 ADR-0086 그대로이고, 한 소스만 바뀐 실행은 그 소스의 조각이 닿는 객체만 다시 계산한다. 다른 소스의 조각이 같은 객체를 만들면 그 소스의 근거도 읽으므로 결과는 전체 계산과 같다. 이것을 속성 테스트로 지킨다(소스 A만 바뀐 증분 실행의 KG가 전체 계산의 KG와 같다, REQ-634).
5. **아직 수집하지 않은 소스는 기다림으로 센다.** 정의에는 있으나 KG에 한 번도 올리지 않은 소스의 피드가 만드는 객체 타입이 필요한 값(`value_without_object`), 링크 끝(`link_target_missing`), 부모(`context_parent_missing`)는 문제가 아니라 "기다림"이다. 계산이 쓴 그 문제들을 문제 집계 전에 `calc_problem`에서 덜어 실행 기록의 `waiting` 개수로 센다. 참조는 풀리지 않은 채로 남아 있어 그 소스의 실행이 풀어 준다. 보고(`RunReport`, REST의 `SyncRunReport`)는 `waiting`(종류별)과 `waiting_sources`(소스 id)를 싣고, 기다리는 것이 없으면 둘 다 뺀다. 집계와 보고서는 기다림을 문제 수에 넣지 않는다. 필요한 객체를 만들 소스가 정의에 없으면 지금처럼 문제이다.
6. **계보, 후보 KG 시험 계산, 첫 적용 확인은 조각을 따른다.** 셋 다 이미 소스별 계획을 돈다. 계보 그래프는 조각마다 `MappingDoc`을 두어 소스마다 열과 데이터셋에서 속성까지 이어지고(같은 매핑 문서가 두 번 나타나도 된다), 후보 계산은 소스마다 조각을 계산해 합산하고, 첫 적용은 매핑이 바뀌면 그 매핑이 읽는 모든 소스를 붙든다(`reachedByMapping`). 매핑 하나의 미리보기(`POST ...:preview`)는 한 소스의 계획이므로 매핑이 여러 소스를 읽으면 샘플의 데이터셋이 가리키는 한 소스를 고르고, 둘 이상이거나 없으면 어느 소스의 샘플을 줄지 말하는 문장으로 거절한다.
7. **지금 막는 것.** 링크 정의의 양쪽 피드가 서로 다른 소스의 데이터셋을 읽는 것(`mapping.link.across_sources`), 합치기와 이어붙이기의 입력이 서로 다른 소스인 것(`mapping.refinement.across_sources`), 여러 소스를 읽는 매핑에 매핑 자신의 시험(`tests`)을 두는 것(`mapping.tests.across_sources`)은 오류로 거절한다. 다른 소스의 객체에 닿는 일은 값만 붙이는 피드가 키 색인으로 한다. 소스를 가로지르는 파생 데이터셋(`-d`)의 입력은 같은 소스여야 한다.
8. **DB와 계약.** 마이그레이션은 없다. REST는 `SyncRunReport`에 `waiting`, `waiting_sources`를 더한다(없으면 빠지는 선택 필드). CLI의 실행 출력은 `waiting`을 보이고 소스 이름을 적는다.

## 이유

- 소스마다 조각으로 자르면 SQL, 번호 매기기, 실행의 소유가 그대로이고 바뀌는 곳은 컴파일과 실행을 시작하는 자리뿐이다. 두 매핑으로 나눈 것과 같은 계획이 나오는지 실제 PostgreSQL에서 시험한다.
- 기다림을 문제와 따로 세면 처음 연결하는 날 문제가 쏟아지지 않고, 그 소스를 수집한 뒤에는 저절로 풀린다. 문제로 남기면 사용자가 지울 수 없는 문제를 보게 된다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 매핑 수준의 실행 하나가 여러 소스를 읽는다 | 소스마다 일정, 자격 증명, 안전장치가 달라 한 실행이 다 지킬 수 없고, 실행과 레코드의 소유(ADR-0086)가 흐려진다 |
| 영향 집합 SQL이 여러 소스의 원본을 한꺼번에 읽는다 | 번호와 SQL이 모두 바뀌고, 한 소스의 실행이 다른 소스의 권한을 읽게 된다 |
| 소스 사이의 링크 끝을 직접 잇는다 | 링크의 도착쪽 해석이 소스마다 따로이다. 값만 붙이는 피드가 키 색인으로 이미 하는 일이라 길이 하나 더 필요 없다 |

## 결과

- REQ-478의 남은 몫 중 여러 소스를 가리키는 일과 "아직 수집하지 않음"으로 세는 일을 닫는다.
- 못 한 것: 소스를 가로지르는 링크 끝과 `via`, 소스를 가로지르는 합치기와 이어붙이기, 여러 소스를 읽는 매핑의 자체 시험, 다른 매핑 문서의 피드를 링크 정의가 id로 가리키는 것, 미리보기에서 여러 소스의 샘플을 한꺼번에 받는 것.
