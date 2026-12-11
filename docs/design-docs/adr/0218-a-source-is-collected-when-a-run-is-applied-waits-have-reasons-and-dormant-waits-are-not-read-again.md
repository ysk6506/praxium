---
title: ADR-0218 소스가 수집됐다는 것은 실행이 적용됐다는 것이다 - 기다림에 이유를 붙이고, 풀 수 없는 실행은 기다림을 다시 읽지 않으며, 매핑 승인은 읽는 모든 소스의 범위를 요구한다
kind: decision
status: active
enforced_by:
  - backend/internal/ingestsvc/wtg_waiting_test.go
  - backend/internal/pgingest/msr_wait_test.go
  - backend/internal/observe/waiting_test.go
  - backend/cmd/praxium/msr_scope_test.go
touches_protected:
  - docs/design-docs/adr/0205-a-mapping-of-several-sources-slices-per-source-and-waiting-for-a-source-not-collected.md
  - docs/design-docs/adr/0086-redesign-ingestion-for-tens-of-millions-of-objects.md
  - docs/design-docs/adr/0195-definition-kinds-candidate-kg-and-first-apply-hold.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/ingestion-at-scale.md
  - docs/design-docs/ingestion-extensions.md
  - docs/design-docs/data-observability.md
  - docs/design-docs/defaults.md
  - docs/guides/ingest-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-definitions.md
amends:
  - adr: "0205"
    what: 결정 5의 "한 번도 올리지 않은 소스"를 "성공한 실행이 KG에 적용된 적 없는 소스"로 바로잡고, 기다림에 이유와 소스별 개수를 붙이고, 오래 가는 기다림을 신호와 헬스로 드러내고, 풀 수 없는 실행이 기다림을 다시 읽지 않게 한다
  - adr: "0086"
    what: 영향 집합의 출발 레코드인 "미해결 참조 전부" 가운데, 그 실행이 풀 수 없는 기다림은 뺀다
amends_tests: []
decision_hash: b8d2575895e3bedc
amended_by:
  - adr: "0234"
    what: 결정 4의 출발 레코드 "미해결 참조 전부"에서, 키로 찾는 링크 끝이 기다리는 키를 주는 끝이 없는 참조도 뺀다
---
# ADR-0218 소스가 수집됐다는 것은 실행이 적용됐다는 것이다 - 기다림에 이유를 붙이고, 풀 수 없는 실행은 기다림을 다시 읽지 않으며, 매핑 승인은 읽는 모든 소스의 범위를 요구한다

## 맥락

ADR-0205는 한 매핑이 여러 소스를 읽게 했고, 아직 수집하지 않은 소스가 만들 객체를 기다리는 값과 링크를 문제가 아닌 "기다림"으로 센다. 3차 점검(R3-04부터 R3-08)이 짚은 것은 다섯이다. 수집했는지를 소스 상태 행이 있는지로 가려서 실패하거나 거절된 첫 시작이 기다림을 문제로 바꾼다. 꺼 둔 소스와 중단된 소스를 기다리는 것은 영원히 풀리지 않는데 아무 신호가 없고 같은 타입의 진짜 오류를 가린다. 기다리는 참조가 모든 실행의 출발 레코드여서 작은 푸시 실행마다 같은 일을 되풀이한다. 매핑 승인 범위가 `<소스>.<데이터셋>` 참조를 못 알아봐서 소스 A의 승인자가 소스 B를 읽는 매핑을 혼자 승인한다. 첫 적용 보류가 푸시 소스의 다음 푸시를 이유 없이 409로 막는다.

## 결정

1. **수집됐다는 것은 그 소스의 실행이 성공해 KG에 적용된 적이 있다는 것이다.** 판정은 소스 상태 행의 `applied_definition_set`이다(성공한 실행의 정리가 쓰고, 첫 적용 전에는 비어 있다). 소스 상태 행은 시작할 때 만들어지므로 더는 쓰지 않는다. 마이그레이션은 없다. 지금 실행하는 소스 자신은 기다림의 대상이 아니다: 첫 실행의 자기 행이 객체를 못 찾으면 문제이다.
2. **기다림에는 이유가 붙는다**: `not_yet_ingested`(막는 것이 없고 아직 적용된 실행이 없음), `source_disabled`(정의에 `disabled`), `source_held`(운영자가 중단했거나 차단기가 열림). 기다림은 타입이 아니라 소스 단위로 센다: 한 행이 기다리는 소스마다 개수를 세어(두 소스를 기다리면 둘 다에 센다) 실행 보고의 `waiting_for`(`source`, `reason`, `count`)에 싣는다. 종류별 `waiting`과 `waiting_sources`는 그대로이고, 합은 `waiting`이 정확하다.
3. **오래 가는 기다림은 드러난다.** 실행의 신호 `waiting_records`(파이프라인, 상세는 `<이유>:<기다리는 소스 id>`)와 평가의 신호 `waiting_age`(소스, 같은 상세, 기다린 시간을 기준 시간으로 나눈 비율)를 낸다. 기다린 시간은 같은 기다림을 말한 보고의 연속 가운데 가장 오래된 보고부터이고(실패한 실행은 잇지도 끊지도 않고, 기다림이 없는 보고는 끊는다), 기준 시간은 기다리는 대상 소스의 주기의 `WaitFactor`(2, 신선도의 `StaleFactor`와 같은 값)배이고, 대상에 일정이 없으면 기다리는 소스의 주기, 둘 다 없으면 7일(가정)이다. 기준을 넘으면 기다리는 소스의 헬스가 `degraded`이고 이유(check)는 `waiting_too_long:<기다리는 소스 id>`이다. 기다림은 문제도 실패도 아니므로 문제 수와 안전장치는 세지 않는다.
4. **풀 수 없는 실행은 기다림을 다시 읽지 않는다.** 기다리는 참조는 기다리는 대상 소스의 피드가 만드는 타입의 객체가 올라와야 풀린다. 그래서 식별의 출발 레코드(`seed`)에서 "실행하는 소스의 피드가 그 타입의 객체를 만들지 않는" 기다리는 참조는 뺀다(`DormantRefs`). 뺀 레코드는 소스·참조별로 세어 실행 기록에 남기고(`identify.dormant_counts`) 보고의 `waiting`과 `waiting_for`에 더한다. 그 타입을 만드는 소스의 실행(풀 수 있는 실행)과 전체 계산은 지금처럼 읽는다. REQ-645의 "미해결 참조 전부"는 이것을 뺀 것이다.
5. **매핑 승인 범위는 읽는 모든 소스를 포함한다.** `<소스 id>.<데이터셋 id>`는 소스를 스스로 이름하므로 소스를 그대로 범위에 넣고, 점 없는 이름은 지금처럼 head의 소유 소스로 찾는다. 피드의 `dataset`, 정제의 `input`, 합치기의 `with`, 이어붙이기의 `inputs`를 모두 본다. 매핑이 읽는 모든 소스의 범위를 가진 승인자만 승인한다(REQ-221).
6. **첫 적용 보류 중인 소스에 온 푸시는 이유와 시점을 알고 거절된다.** 보류(ADR-0195)는 사람이 정의를 보기 전에 높은 등급의 세트가 KG에 쓰이지 않게 하는 것이라 푸시도 피할 수 없고, 열린 실행이 하나여서 보류 중에 다음 푸시를 받아 둘 곳이 없다(받아 두려면 `sync_run_input` 말고 새 표가 필요하다). 그래서 거절을 분명히 한다: 열린 실행이 확인을 기다리면 `conflict.ingest_run_open`의 `params.reason`이 `awaiting_review`이고 `params.retry_after_seconds`와 `Retry-After` 머리글이 검토가 끝나는 늦어도 그 시점(검토 한도, 기본 1시간)이다. 거절된 푸시는 받아 두지 않았으므로 보낸 쪽이 가진 채로 다시 보낸다. 받아 두는 대기열은 못 한 것으로 남긴다.

## 이유

- 실패한 첫 시작이 기다림을 문제로 바꾸면 ADR이 막으려던 "처음 연결하는 날 문제가 쏟아지는" 일이 소스가 실패한 날 일어난다. 적용 여부는 이미 정리 단계가 쓰는 값이라 새 열이 필요 없다.
- 기다림이 영원히 풀리지 않는 길(꺼 둠, 중단)은 막을 수 없고 사람의 일이다. 그래서 문제로 바꾸지 않고 이유와 시간으로 드러낸다.
- 풀 수 없는 실행이 기다림을 읽으면 기다림이 많을수록 작은 실행이 작아지지 않는다. 출발에서 빼는 것은 결과를 바꾸지 않는다: 그 타입의 객체를 만드는 실행이 아니면 그 참조는 풀리지 않는다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| `source_state`에 첫 성공 시각 열을 더한다 | `applied_definition_set`이 이미 같은 뜻이다. 마이그레이션이 번호 조율을 부른다 |
| 꺼 둔 소스와 중단된 소스를 기다리는 것은 다시 문제로 센다 | 소스를 잠시 중단하는 일이 문제 수천 개와 문제율 안전장치를 부른다. 이유와 시간으로 드러내는 편이 낫다 |
| 푸시 소스는 첫 적용 보류에서 뺀다 | 높은 등급의 세트가 검토 없이 KG에 쓰인다(REQ-220, REQ-418) |
| 보류 중의 푸시를 받아 쌓는다 | 열린 실행이 하나라 쌓을 곳이 새 표다. 마이그레이션은 이번 일이 아니다 |

## 결과

- REQ-478의 "아직 수집하지 않음"이 실행의 적용으로 바로잡히고, REQ-645의 출발 레코드가 풀 수 있는 것으로 줄고, REQ-221의 소스 범위가 한정 참조까지 닿는다.
- 못 한 것: 보류 중의 푸시를 받아 두는 대기열, 기다림의 보관 기한, 기다림 시각을 실행마다 다시 읽지 않고 한 곳에 두는 것(지금은 보고의 연속에서 읽고 한 번에 5000개까지 읽는다), 같은 타입을 만드는 소스가 여럿일 때 소스마다 맞는 행만 세는 것(행의 키로 어느 소스가 만들지는 알 수 없다).
