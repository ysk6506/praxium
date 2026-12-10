---
title: ADR-0160 `:1` 끝을 두고 겨루는 링크의 순서 — 소스의 자리로 한 번 지나기, 순서 표, 손대지 않는 링크, 문장, 계산 규칙 4 (순위 규칙의 넷째 구현)
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/ingest/isr_order_test.go
  - backend/internal/pgingestrun/slo_flow_test.go
  - backend/internal/pgingestrun/slo_seats_test.go
  - backend/internal/pgingestrun/dfi_card_test.go
  - backend/internal/pgschema/isr_generation_test.go
  - backend/internal/ingestpgcheck/ipl_links_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0123-isolation-of-the-fifth-step-identifiers-ends-and-cardinality.md
  - docs/design-docs/adr/0148-precedence-of-sources-in-one-kg.md
amends_tests:
  - go:backend/internal/pgingest::TestIsoAStepOfTheLinksThatNeedsATableThatIsDamagedFailsWithAnError
  - go:backend/internal/pgingest::TestIsoAStepOfTheIdentifiersThatNeedsATableThatIsDamagedFailsWithAnError
  - go:backend/internal/pgingest::TestIsoAnIdentifierIsKeptByTheObjectTheKGHasItWithElseTheSmallestIDAndTheOthersLoseTheLineOnly
  - go:backend/internal/pgingest::TestIsoALinkWhoseEndIsNotThereIsTakenOutAndOneWhoseEndRetiresGoesWithItAndIsNoProblem
  - go:backend/internal/pgingest::TestIsoAPlaceHeldToOneLinkIsKeptByTheLinkTheKGHasElseBySmallestIDAndTheOthersAreTakenOut
  - go:backend/internal/pgingest::TestIsoAServerThatTakesTheRunOverInThePhaseOfTheIdentifiersEndsWhereOneThatDidNotStopEnds
  - go:backend/internal/pgingest::TestIsoAServerThatTakesTheRunOverInThePhasesOfTheCardinalityEndsWhereOneThatDidNotStopEnds
  - go:backend/internal/pgingest::TestIsoAServerThatTakesTheRunOverInThePhaseOfTheEndsEndsWhereOneThatDidNotStopEnds
  - go:backend/internal/pgingest::TestIsoTheStepBeginsAfterTheFourthStepOncePutsAPageOnceAndRefusesAServerThatLostItsLease
  - go:backend/internal/pgingest::TestIsoThePlacesOfTheCardinalityHangNeitherOnThePagesNorOnTheNumbersOfTheLinks
  - go:backend/internal/pgingest::TestIsoTheIdentifiersTakenOutHangNeitherOnThePagesNorOnTheNumbersOfTheObjects
  - go:backend/internal/pgingest::TestIsoAnIdentifierManyObjectsSayIsReadOnceSoTheRowsReadGoWithTheObjects
  - go:backend/internal/pgingest::TestIsoAStartManyLinksHaveIsReadOnceForAPageSoTheRowsReadGoWithTheLinks
  - go:backend/internal/pgingest::TestDfiTheLinksTheDifferenceClosesAreTheOnesTheCheckOfTheCardinalityLetsGoAndTheKGKeepsItsPlaces
  - go:backend/internal/pgschema::TestControlReservesThePartitionPrefix
  - go:backend/internal/ingest::TestLkoTheStartOfTheLinksCarriesTheOrderOfTheSourcesOfTheBundleAndRefusesTwoOrdersOfOneSource
test_change_reason: ADR-0148 결정 6이 `:1` 끝의 순서를 소스의 순서부터로 바꿨고, 격리는 그 자리를 이번 실행의 링크 계산이 받은 정의에서 읽는다. 격리 테스트의 픽스처(isoNewFix)가 실행 기록에 그 정의를 적게 됐고(사례와 단언은 그대로), 한 테스트는 실행 기록의 그 자리를 지우지 않게 같은 뜻의 문장으로 바꿨으며, 규모 테스트는 새 문장도 반드시 재게 넓혔다. 이름이 "KG가 자리를 지킨다"고 말하는 차이 테스트는 소스 사이에서는 그렇지 않으므로 같은 본문에 두 소스의 경우를 더한 새 이름의 테스트로 바꿨다. 생성기 번호 14→15와 계산 규칙 번호 3→4를 단언하는 두 테스트는 그 숫자만 바뀐다. 단언을 줄이거나 느슨하게 한 것은 없다.
updates_docs:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/design-docs/ingestion-service.md
  - docs/guides/ingest-definitions.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0123"
    what: 결정 4의 순서(소스의 자리, 같은 자리에서 KG에 있던 링크, 링크 id로 한 번 지나고 생성기 15의 순서 표로 읽는다)
  - adr: "0148"
    what: 결정 6의 이번 실행이 건드리지 않은 링크(레코드를 이번 실행이 읽지 않은 KG 링크는 자리를 지킨다)
decision_hash: bb08f55d37c7a3f4
---
# ADR-0160 `:1` 끝을 두고 겨루는 링크의 순서

## 맥락

[ADR-0148](0148-precedence-of-sources-in-one-kg.md) 결정 6은 `:1` 끝을 두고 겨루는 링크가 (그 링크에 쓰이는 레코드의 소스의 순서, 같은 소스 안에서 KG에 있고 이번에도 남는 링크, 링크 id)의 전순서로 한 번 지나며 자리를 받는다고 정했다. 이 결정은 그 구현(계획의 7-4)이고, 구현하면서 정해야 했던 것을 적는다. 소스의 자리(`SourcePlaces`)와 계산 규칙의 번호는 [ADR-0150](0150-source-rank-order-of-sources-and-computation-rules.md)(7-1)이, 같은 링크의 순서와 링크 정의에 실린 자리는 [ADR-0153](0153-order-of-the-records-of-one-link-by-the-order-of-the-sources.md)(7-2)이 넣었다.

바꾸기 전의 격리 ③([ADR-0123](0123-isolation-of-the-fifth-step-identifiers-ends-and-cardinality.md) 결정 4)은 `stage_link`를 링크 id 순서로 지났다. KG에 있고 다시 staged된 링크가 먼저라는 것은 지나는 순서가 아니라 예외(`isoTaken`: 뒤에 오는 KG의 링크가 앞의 새 링크의 자리를 막는다)였고, 이번 실행이 건드리지 않은 KG 링크(`isoFixedSQL`, `isoKGLinkStays`)는 늘 자리를 지켰다. 그래서 두 소스가 한 서버의 랙을 다르게 말하면 먼저 수집된 쪽이 남았다.

먼저 확인한 것(코드를 읽고 테스트로 확인했다).

- **영향 집합의 확장 (마)는 겨루는 KG 링크의 레코드를 실행의 레코드로 만든다.** `pgingest/expand_rules.go`의 `expLimitOutSQL`과 `expLimitInSQL`은 실행의 레코드가 묶인 객체(그리고 끝 키가 찾는 객체, 옛 링크의 끝)에서 `:1` 쪽 링크를 찾고, `expProducers`가 그 링크를 대상으로 가진 From 참조의 레코드를 모두 `calc_record`에 넣는다(`expAddProducers`). 그 레코드는 링크를 다시 만들어(다시 staged된 KG 링크) 순서 안에서 겨루거나, 다시 만들지 않아 차이가 닫는다. 그래서 순위가 뒤인 소스의 이미 있던 링크가 그 소스의 레코드가 바뀌지 않았어도 밀려나고, 그 레코드에 `cardinality` 문제와 진 참조를 쓸 수 있다(정리는 소스를 가리지 않고 실행의 레코드의 참조와 문제를 쓴다, `stlRefsSQL`, `stlProblemsSQL`).
- 이번 실행이 건드리지 않은 KG 링크가 실행의 링크와 한 `:1` 끝을 겨루는 경우는 셋뿐이다: 수집이 아닌 길로 들어온 링크, KG가 이미 규칙을 어긴 경우(모델의 차수가 바뀐 뒤), (마)가 닿지 않는 경우. 마지막은 문맥이 선언한 링크([ADR-0138](0138-links-the-contexts-declare-and-keys-of-a-scheme-and-properties.md))의 부모 쪽 끝이 `1:`인 결합에서 레코드가 새 부모를 찾을 때다. 문맥 링크의 끝은 4단계(`rclCtxEndsSQL`)가 만들어 확장할 때 `calc_end`에 없기 때문이다.
- 진 레코드는 미해결(진 주장) 참조를 가지므로 **어느 소스의 실행이든** 식별이 다시 읽는다(`identify_load.go`의 "add the records that are not solved"). 그래서 이긴 레코드가 닫히는 실행이 진 레코드의 링크를 들인다.

## 결정

1. **지나는 순서.** `:1` 끝을 가진 결합의 링크는 (그 링크에 쓰이는 레코드의 소스의 자리, 같은 자리에서 KG에 있는 링크가 먼저, 링크 id의 바이트)의 전순서로 한 번 지난다. 순서는 Go의 함수 하나(`ingest.SeatBefore`)이고 페이지도 이 순서로 자른다. 링크의 자리(`SeatLink.Place`)는 이번 실행이 만든 링크면 링크 계산이 고른 레코드(`calc_linkwin.src_no`, 7-2가 순서로 고른 것)의 소스의 자리이고, 이번 실행이 건드리지 않은 KG 링크면 그 링크를 대상으로 가진 해결된 From 참조(`record_ref`, 인덱스 `record_ref_link`) 가운데 이번 실행이 읽지 않는 레코드의 소스의 자리 중 가장 앞(7-2의 "자리가 앞인 소스의 레코드가 쓰인다")이다. 그런 참조가 없는 KG 링크(수집이 아닌 길로 들어온 것)는 `SeatNoSource`(-1)로 모든 소스보다 앞이다.
2. **자리는 이번 실행의 링크 계산이 받은 것을 쓴다.** `BeginIsolate`가 실행 기록의 `recompute_links.defs`(ADR-0153 결정 3)에서 소스마다 (번호, 자리, 순위)를 읽고 `source_state`에서 소스 id를 붙여 격리의 자리(`isolate.order`)에 적는다. 이어받는 서버도 같은 자리를 쓴다. 다른 소스 순서로 이어받는 서버는 링크 계산이 이미 거절한다(`DefsText`, 테스트로 잠갔다). 자리가 없는 소스의 레코드를 만나면 내부 오류로 멈춘다: ② 국면이 순서 표를 쓸 때(이번 실행의 링크), ③이 손대지 않는 KG 링크와 앞 쪽이 잡은 자리를 읽을 때. 자리를 0으로 지어내지 않는다(ADR-0153과 같다). 자리를 적지 않은 격리 단계(이 결정 전의 프로그램이 시작한 것)도 내부 오류로 멈추고 실행을 버리라고 말한다.
3. **순서 표를 둔다(생성기 15).** 계산 표 `calc_seatlink`(자리, `fresh` = KG에 없음, `ref`, 링크 번호, 키는 앞의 셋)이다. ② 국면의 단위가 끝이 없는 링크를 뺀 뒤 같은 트랜잭션에서 그 범위의 `:1` 타입 링크를 이 표에 쓰고(`isoSeatOrderSQL`), ③은 이 표의 키 범위를 페이지로 읽는다(`isoSeatLinksSQL`). 커서는 (자리, `fresh`, `ref`)의 세 값이다(`IsolateCursor.Place`, `Fresh`, `Ref`). 표는 넣기만 하고(I3) `ComputeTables()`에 들어 실행이 끝나면 비워진다. 이미 있는 표는 바꾸지 않는다.
4. **막는 것은 둘이다.** 순서에서 앞에 와서 자리를 차지한 링크(이 쪽은 메모리, 앞 쪽은 `calc_seat`과 그 링크, `IsolatePage.Holders`)와, 이번 실행이 건드리지 않은 KG 링크다. 다시 staged된 KG 링크는 순서 안에서 자기 차례에 자리를 차지하므로 옛 예외(`isoTaken`의 "뒤에 오는 KG 링크")는 없어지고, `isoFixedSQL`은 손대지 않는 링크만 준다. 진 링크는 자리를 차지하지 않으므로 `1:1` 사슬도 한 번에 정해지고 쪽의 크기와 링크의 번호가 결과를 바꾸지 않는다.
5. **이번 실행이 건드리지 않은 KG 링크는 자리를 지킨다(ADR-0148 결정 6을 고친다).** 그 링크의 자리가 뒤여도 밀어내지 않는다. 이번 실행은 그 레코드를 읽지 않아 참조를 진 주장으로 바꾸거나 문제를 쓸 수 없고, 링크만 닫으면 레코드가 닫힌 링크를 해결된 대상으로 가진 채 남아 다시 읽히지 않는다. 결정 1의 확인대로 (마)가 겨루는 링크의 레코드를 읽으므로 이것은 수집이 아닌 링크, 규칙을 어긴 KG, (마)가 닿지 않는 문맥 링크의 부모 끝에서만 생긴다. 진 링크의 문장이 그렇게 말한다. 이 경우를 없애려면 (마)가 문맥 끝의 부모를 찾아야 하고 그것은 확장 규칙의 변경이라 뒤로 미룬다.
6. **차이는 그대로다.** 차이가 닫는 조건(`isoKGLinkStays`, [ADR-0127](0127-difference-of-the-fifth-step-order-chunks-counts-and-fingerprint.md) 결정 3)은 바꾸지 않았다. 밀려난 KG 링크는 다시 staged된 링크이고 격리가 `calc_isolated`에 적으므로 남지 않는 조건이 되어 차이가 닫는다. 격리가 남긴다고 본 손대지 않는 링크는 차이도 닫지 않는다(두 소스의 경우를 차이 테스트에 더했다).
7. **`cardinality`의 문장.** 앞부분(옛 흐름의 문장)은 그대로이고 뒤에 `; the link from X to Y keeps the place, as …`로 무엇이 정했는지를 붙인다. 넷: 소스의 순위(`its source src_a comes first in the order of the sources (its rank 0 is before the rank 1 of src_b)`), 순위가 같아 소스 id(`… (both have the rank 0 and src_a is before src_b by its id)`), 같은 소스에서 먼저 있던 링크(`the KG had it before (both are of the source src_a)`), 링크 id(`its id l-10 is before l-11 (…)`). 자리를 지키는 링크는 둘: `the KG has it and no ingestion made it`, `the KG has it and the run did not read the record of src_b that made it`. 소스는 id와 순위로 말하고 자리 번호는 쓰지 않는다(ADR-0153 결정 5와 같다).
8. **계산 규칙의 번호를 4로 올린다.** 이 변경은 `:1` 끝에서 어느 링크가 남는지를 바꾸므로, 3으로 적용한 소스의 다음 실행은 전체를 계산하고 서비스는 `computation_rules_changed`로 멈춘다(테스트로 확인했다). 첫 릴리스 전이라도 올린다(ADR-0153 결정 6과 같은 이유).

## 이유

- 순서를 한 함수와 한 표의 키로 두면 페이지가 몇 개든 "한 번 지남"이 성립하고, 이어받는 서버가 세 값의 커서에서 같은 순서를 잇는다. 다시 staged된 KG 링크를 예외가 아니라 순서로 다루면 그 링크가 다른 끝에서 졌을 때 앞의 새 링크를 필요 없이 막지 않는다.
- 자리를 링크 계산이 받은 정의에서 읽으면 같은 링크의 레코드를 고른 자리와 그 링크가 겨루는 자리가 어긋날 수 없다(의미의 구현은 하나, ADR-0006).
- 순서 표는 ② 국면이 이미 `stage_link`를 번호로 한 번 읽는 김에 쓴다. 읽는 행은 링크 수에 비례하고 국면이 늘지 않는다.

## 대안과 기각 사유

- **페이지마다 `stage_link`를 `calc_linkwin`과 조인해 (자리, …)로 정렬한다.** 소스는 `stage_link`의 열이 아니라 인덱스로 그 순서를 읽을 수 없고, 페이지마다 실행의 링크를 모두 읽어 제곱이 된다. 기각.
- **`stage_link`에 자리 열을 더한다.** 4단계가 쓰는 표와 적용이 읽는 표를 바꾸고, 자리는 정의에서 오는 실행의 값이다. 기각(ADR-0153이 `calc_linkwin`에 자리 열을 기각한 것과 같다).
- **자리마다 `stage_link`를 다시 지난다.** 자리를 가릴 인덱스가 없어 소스 수만큼 전체를 읽고 페이지의 크기가 읽는 행을 정하지 못한다. 기각.
- **다시 staged된 KG 링크의 예외를 같은 자리 안에 남긴다(지나는 순서는 자리, 링크 id).** 섞인 소스의 `1:1` 사슬에서 뒤 자리의 KG 링크가 다른 끝에서 지면 같은 자리의 앞 새 링크가 필요 없이 빠진다. 기각.
- **이번 실행이 건드리지 않은 KG 링크도 자리가 뒤면 밀어낸다.** 결정 5의 이유로 레코드가 닫힌 링크를 가진 채 남는다. 기각.
- **그런 링크를 만나면 실행을 실패시킨다.** (마)가 닿지 않는 문맥 링크가 있는 KG는 그 소스의 실행이 늘 실패한다. 기각.
- **(마)가 문맥 끝의 부모를 찾게 넓힌다.** 문맥 끝은 4단계가 만들어 확장은 그 정의를 모른다. 확장 규칙과 그 고정 사례를 바꾸는 일이라 이번 범위를 넘는다. 뒤로 미룬다.
- **자리를 `IsolateStart`에 따로 싣는다.** 계획에서 시작을 만드는 모든 길이 채워야 하고 링크 계산의 자리와 어긋날 수 있다. 기각(ADR-0153의 같은 대안과 같은 이유).

## 결과

- 요구사항: REQ-778을 구현했다(예정 표시를 지웠다).
- 새 테스트: `backend/internal/ingest/isr_order_test.go`(순서와 문장의 여섯 경우, 손대지 않는 링크, 페이지를 넘은 자리와 그 링크, 섞인 소스의 `1:1` 사슬을 무작위 열 두 번 × 쪽 크기 1~4와 따로 쓴 한 번 지남의 대조, 계산 규칙 4), `backend/internal/pgingestrun/slo_flow_test.go`(두 소스가 한 서버의 랙을 다르게 말함: 순위 둘과 수집 순서 둘, 순위를 뒤바꾼 실행과 처음부터 그 순위로 만든 KG의 같음과 다른 소스의 차이 0줄, 이긴 레코드가 닫히는 실행, 규칙 3으로 적용한 소스의 멈춤과 받아들인 실행, 다른 소스 순서로 링크 계산을 이어받는 서버의 거절), `backend/internal/pgingestrun/slo_seats_test.go`(SQL로 만든 두 소스: 이번 실행의 링크는 `calc_linkwin`의, 손대지 않는 링크는 `record_ref`의 소스를 읽음, 두 소스의 레코드가 받치는 링크는 앞 자리, 순서 표, 쪽 크기와 번호 순서, 쪽 사이에서 서버가 바뀐 실행, 순서에 없는 소스의 내부 오류 둘과 자리 없는 단계), `backend/internal/pgingestrun/dfi_card_test.go`(두 소스에서 격리가 뺀 KG 링크와 차이가 닫는 링크가 같음), `backend/internal/pgschema/isr_generation_test.go`(생성기 15), `backend/internal/ingestpgcheck/ipl_links_test.go`(끝에서 끝까지 ⑨ 같은 링크의 속성, ⑩ 가상 머신의 호스트, 수집 순서, 순위 뒤바꿈).
- 잠긴 테스트의 변경(옛 기대 → 새 기대). 단언을 줄이거나 느슨하게 한 것은 없다.

  | 테스트 | 무엇이 바뀌었나 | 같음·강함 | 근거 |
  |---|---|---|---|
  | `pgingest::TestIsoAStepOfTheLinksThatNeedsATableThatIsDamagedFailsWithAnError`, `…OfTheIdentifiers…`, `TestIsoAnIdentifierIsKept…`, `TestIsoALinkWhoseEndIsNotThere…`, `TestIsoAPlaceHeldToOneLink…`, `TestIsoAServerThatTakesTheRunOver…`(셋), `TestIsoThePlacesOfTheCardinality…`, `TestIsoTheIdentifiersTakenOut…`, `TestIsoAnIdentifierManyObjects…` | 본문은 그대로이고 도우미 `isoNewFix`가 실행 기록에 그 플랜의 링크 정의(소스 하나, 자리 0)를 적는다. 이것이 없으면 결정 2대로 내부 오류다 | 같음 | 결정 2 |
  | `pgingest::TestIsoTheStepBeginsAfterTheFourthStep…` | 위의 도우미에 더해, `recompute_links`를 통째로 바꾸던 두 문장이 `finished`만 바꾼다(`jsonb_set`). 단언은 그대로 | 같음 | 결정 2 |
  | `pgingest::TestIsoAStartManyLinksHaveIsReadOnceForAPage…` | 도우미에 더해 반드시 잴 문장에 ② 국면의 순서 쓰기를 더했다(한도는 그대로) | 강함 | 결정 3 |
  | `pgingest::TestDfiTheLinksTheDifferenceClosesAreTheOnesTheCheckOfTheCardinalityLetsGoAndTheKGKeepsItsPlaces` → `…LetsGoWhateverTheSourceOfTheirRecords` | 이름이 소스 사이에서 맞지 않는 규칙을 말한다. 같은 본문에 두 소스의 경우(격리가 뺀 KG 링크 하나 = 차이가 닫는 링크 = 남지 않는 링크)를 더했다 | 강함 | 결정 5, 6 |
  | `pgschema::TestControlReservesThePartitionPrefix` | 생성기 번호 14 → 15 | 같음 | 결정 3 |
  | `ingest::TestLkoTheStartOfTheLinksCarriesTheOrderOfTheSourcesOfTheBundleAndRefusesTwoOrdersOfOneSource` | 계산 규칙 번호 3 → 4 | 같음 | 결정 8 |

- 알려진 한계: (마)가 닿지 않는 문맥 링크의 부모 끝에서는 결정 5대로 먼저 있던 링크가 남는다(진 레코드의 문장이 그렇게 말한다). 섞인 소스의 `1:1` 사슬에서 순위가 앞인 소스의 링크가 가운데 있으면 양옆의 두 링크가 빠진다. 링크 id만으로 정하던 규칙 3에서는 가운데 하나가 빠졌다(순서가 정한 결과이고 테스트가 고정한다). 진 레코드는 이긴 링크가 남는 동안 실행마다 다시 읽혀 다시 진다(미해결 참조의 규칙 그대로). 릴리스 노트에 계산 규칙의 번호가 4가 되고 생성기가 15가 된 것을 적는다.
