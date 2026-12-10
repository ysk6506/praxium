---
title: ADR-0153 같은 링크를 만든 레코드의 순서 — 소스 사이는 소스의 순서, Go와 SQL이 같은 자리, 계산 규칙 3 (순위 규칙의 둘째 구현)
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/ingest/lko_order_test.go
  - backend/internal/pgingestmake/lko_flow_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0122-recompute-links-step-of-the-new-ingestion-flow.md
amends_tests:
  - go:backend/internal/pgingest::TestRclTheSameLinkMadeByTheRecordsOfTwoSourcesIsMadeByTheLaterSourceAndTheOtherIsUnresolvedAndTold
  - go:backend/internal/pgingest::TestStlARecordThatOnlyMakesALinkIsUsedAndTheNextRunOfItsSourceDoesNotReadItAgain
test_change_reason: ADR-0148 결정 5가 같은 링크의 소스 사이 순서를 소스 번호가 큰 소스에서 소스의 순서가 앞인 소스로 바꿨다. 옛 규칙을 이름과 기대로 고정한 테스트 하나는 새 이름의 테스트(TestLkoTheSameLinkOfTwoSources…)로 바꿨고, 새 테스트는 같은 단언(링크의 출처와 속성, 두 레코드의 참조 상태, 진 레코드의 문제)에 진 레코드의 이유 글, 소스 번호를 뒤바꾼 경우, 페이지의 크기를 바꾼 경우를 더해 순위 두 가지로 본다. 다른 하나는 링크만 만드는 레코드가 쓰이는 것을 보는 테스트인데, 두 소스의 순위가 같으면 이제 다른 소스의 레코드가 쓰이므로 그 레코드의 소스를 순위로 앞에 두는 설정 한 줄만 바꿨고 단언은 그대로다.
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/product-specs/requirements-ingestion.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0122"
    what: 결정 7의 전순서(소스 번호 대신 소스의 자리가 앞에 서고, 자리가 앞인 소스의 레코드가 가장 뒤)
decision_hash: dbc6ff83f950bae7
---
# ADR-0153 같은 링크를 만든 레코드의 순서

## 맥락

[ADR-0148](0148-precedence-of-sources-in-one-kg.md) 결정 5는 여러 레코드가 같은 링크(같은 타입과 두 끝)를 만들 때 속성을 쓰는 레코드를 **소스의 순서가 앞인 소스의 레코드**로 정했고, 같은 소스 안은 지금처럼 (링크 정의, 걸러진 행은 뒤, 데이터셋 번호, 자연 키)의 가장 뒤로 남겼다. Go의 고름과 SQL의 창이 같은 순서를 쓰고, SQL은 순서를 다시 만들지 않고 Go에게서 자리를 받는다. 이 결정은 그 구현(계획의 7-2)이고, 구현하면서 정해야 했던 것을 적는다. 소스의 `rank`와 소스의 순서(`PlanBundle.SourcePlaces`), 값과 식별자의 순서, 계산 규칙의 번호는 [ADR-0150](0150-source-rank-order-of-sources-and-computation-rules.md)(7-1)이 넣었다.

바꾸기 전의 코드는 [ADR-0122](0122-recompute-links-step-of-the-new-ingestion-flow.md) 결정 7 그대로였다: `ingest.LinkOrder.Before`가 (소스 번호, 링크 정의, 걸러진 행, 데이터셋 번호, 자연 키)로 견주고 `ElectLinks`가 가장 뒤를 고른다. `pgingest`의 `rclConflictsSQL`이 같은 순서(`ORDER BY x.src_no, x.def_no, x.held, x.dataset_no, x.key`)의 창으로 속성이 다른 앞 레코드에 `source_conflict`를 낸다. 소스 번호는 소스가 KG에 처음 붙은 순서라서 링크의 속성이 그 이력에 따라 달라졌다. 같은 순서를 쓰는 다른 문장은 `rcl*`과 `iso*`에 없다(`src_no`로 찾아 확인했다. 격리의 `:1` 끝 경쟁은 7-4가 바꾼다).

## 결정

1. **`LinkOrder`에 소스의 자리(`Place`)를 싣는다.** `Before`는 먼저 자리를 견주고 **자리가 뒤인 소스의 레코드를 앞**에 놓는다. 자리 0이 소스의 순서에서 첫째이므로, 고름이 "가장 뒤"를 쓰는 규칙(`ElectLinks`)을 그대로 두고도 순서가 앞인 소스의 레코드가 이긴다. 자리가 같으면 지금 순서다: 소스 번호, 링크 정의, 걸러진 행은 뒤, 데이터셋 번호, 자연 키의 바이트. 계획 묶음은 소스마다 다른 자리를 주므로 소스 번호는 자리가 같은 두 소스(묶음에는 없다)만 가른다. 그래서 전순서이고 소스 번호와 수집 순서는 결과에 들지 않는다. 주석은 "소스 사이는 순서가 앞인 소스가 이기고, 소스 안은 뒤가 이긴다"고 적는다.
2. **자리는 계획 묶음의 것을 그대로 쓴다.** 흐름에서는 `PlanBundle`이 자기 `places`(`SourcePlaces`)를 링크의 시작(`linksStart`)과 링크 계산기(`LinkComputer`)에 넘긴다. 계획을 직접 받는 길(`NewLinkComputer`, `RecomputeLinkDefsOf`)은 객체의 계산기처럼 같은 함수(`sourcePlaces`)로 그 계획들의 자리를 얻는다. 순서를 만드는 함수는 여전히 하나다.
3. **SQL은 Go가 준 자리를 쓴다.** 링크 정의(`RecomputeLinkDef`)가 그 소스의 자리(`Place`)와 순위(`Rank`)를 싣고, 실행 기록의 링크 계산 상태(`counts.recompute_links.defs`)에 남는다. 링크 계산은 그것으로 두 가지를 한다.
   - 페이지마다 이미 이긴 레코드(`calc_linkwin`)를 읽을 때 소스 번호로 자리를 붙여 `ElectLinks`에 넘긴다. 실행의 정의에 없는 소스의 레코드는 내부 오류로 멈춘다.
   - `rclConflictsSQL`은 (소스 번호, 자리, 순위)의 세 배열(`$3`~`$5`)을 `unnest`해 레코드와 조인하고 창을 `p.place DESC, x.src_no, x.def_no, x.held, x.dataset_no, x.key COLLATE "C"`로 놓는다. 조인과 순서의 글은 상수(`rclWhoSources`, `rclWhoOrder`) 하나이고 대조 테스트가 그 글을 그대로 쓴다.
   - `calc_linkwin`, `calc_linklost`에 열을 더하지 않는다. 생성기 버전과 KG의 저장 스키마는 그대로다.
   - 정의의 글(`DefsText`)은 자리나 순위가 0이 아니면 `@자리,순위`를 붙인다. 그래서 다른 소스의 순서로 이어받는 서버는 거절되고(묶음의 해시가 같으면 자리도 같다, ADR-0150 결정 2), 자리와 순위가 0인 정의(소스가 하나이고 `rank`를 적지 않은 경우)는 글이 전과 같다. `Validate`는 한 소스의 정의들이 자리나 순위를 둘 가지거나 자리가 음수이면 거절한다.
4. **문맥이 선언한 링크(ADR-0138)도 같다.** 숨은 링크 정의도 같은 계산기(`made`)에서 후보가 되고 같은 자리를 받는다. 두 소스의 문맥이 같은 링크를 선언하면 순서가 앞인 소스의 레코드가 쓰인다(테스트 하나).
5. **링크의 `source_conflict` 문장.** 두 레코드의 소스가 같으면 지금 문장("the later one is used")이다. 다르면 쓰인 레코드가 왜 쓰였는지 말한다: 순위가 다르면 "its rank 0 is before the rank 1 of src_b", 순위가 같으면 "both have the rank 0 and src_a is before src_b by its id". 소스 id는 공용 표 `source_state`에서 읽는다. 값의 문장과 실행 보고의 수는 7-3이 한다.
6. **계산 규칙의 번호를 3으로 올린다**(ADR-0148 결정 12의 장치). 이 변경은 어느 링크 레코드가 쓰이는지를 바꾸므로, 2로 적용한 소스의 다음 실행은 전체를 계산하고 서비스는 `computation_rules_changed`로 멈춘다. 링크만 옛 규칙의 결과로 남지 않게 하려는 것이다. 7-1과 같은 릴리스에 나가도 올린다(설계 책임자의 결정): 첫 릴리스 전이라 올라오는 KG는 없고, 올리지 않으면 7-1과 7-2 사이의 판으로 만든 KG가 옛 링크로 남는다.
7. **7-4가 쓸 자리.** "링크에 쓰이는 레코드의 소스"는 지금 열로 읽힌다(코드를 읽어 확인했고 테스트는 7-4가 한다). 이번 실행이 만든 링크는 `calc_linkwin`의 `src_no`(키는 링크 id `ref`, 기본 키)이고, 이번 실행이 건드리지 않은 KG의 링크는 그 링크를 대상으로 가진 From 참조(`record_ref`의 `role` From, `target_no` = 링크 번호, 인덱스 `record_ref_link`)의 `src_no`다. 진 레코드의 From 참조는 대상이 없으므로 링크마다 한 줄이다. 자리는 같은 세 배열로 받으면 된다. 표와 생성기는 바꾸지 않아도 된다.

## 이유

- `Before`가 자리를 앞에 두면 고름(`ElectLinks`), 페이지의 경계(`Displaced`), 진 레코드의 참조, 문제의 사슬이 모두 그대로 일한다. 바뀌는 것은 순서 하나다.
- 자리를 정의와 함께 실행 기록에 남기면 이어받는 서버도 같은 자리를 쓰고, 다른 자리로 이어 가는 것을 글의 비교로 막는다. SQL이 순위와 id로 순서를 다시 만들면 의미의 구현이 둘이 된다(ADR-0006).
- 자리와 순위를 정의마다 싣는 것은 중복이지만, 테스트와 흐름이 모두 쓰는 `RecomputeLinkDefsOf`가 그대로 자리를 주므로 새 인자를 더하지 않아도 된다. 정의는 소스마다 몇 개뿐이다.
- 문장이 소스 id와 순위를 말하면 운영자가 어느 정의(`rank`)를 고치면 되는지 안다.

## 대안과 기각 사유

- **`calc_linkwin`과 `calc_linklost`에 자리 열을 더한다.** 페이지마다 자리를 쓰면 조인이 없지만 생성기 버전을 올려야 하고 자리가 바뀌면 남은 줄이 옛 자리를 가진다. 자리는 실행마다 정의에서 오므로 표에 둘 이유이 없다. 기각.
- **`Before`는 그대로 두고 고름이 "가장 앞"을 쓴다.** 소스 사이와 소스 안의 방향이 반대라서 한 방향의 고름으로는 둘을 함께 쓸 수 없다. 자리를 거꾸로 견주는 것이 바꾸는 곳이 가장 적다. 기각.
- **실행의 시작(`RecomputeLinksStart`)에 소스마다의 자리 목록을 따로 둔다.** 계획에서 시작을 만드는 모든 길(테스트의 도우미 포함)이 새 필드를 채워야 하고, 빠뜨리면 Go(계획에서 얻은 자리)와 SQL(빈 자리)이 어긋난다. 정의에 실으면 어긋날 수 없다. 기각.
- **자리를 모르는 소스의 레코드를 자리 0으로 읽는다.** 조용히 다른 순서가 된다. 내부 오류로 멈춘다. 기각.
- **문장에 자리 번호를 쓴다.** 자리는 프로그램 안의 번호이고 정의에 없다. 운영자가 보는 것은 순위와 id다. 기각.
- **계산 규칙의 번호를 올리지 않는다(7-1과 같은 릴리스라서).** 7-1만 든 판으로 계산한 KG가 있으면 링크만 옛 규칙으로 남는다. 기각(설계 책임자의 결정).

## 결과

- 요구사항: REQ-769를 구현했다(예정 표시를 지웠다). REQ-766의 링크 부분을 확인했다. REQ-869와 REQ-870의 글을 새 순서에 맞췄다.
- 새 테스트: `backend/internal/ingest/lko_order_test.go`(전순서와 자리의 방향, 두 소스의 고름이 소스 번호·끝의 순서·페이지와 무관, 문맥의 링크, 묶음의 자리가 시작과 계산기에 감, 계산 규칙 3), `backend/internal/pgingestmake/lko_flow_test.go`(두 소스의 같은 링크와 진 레코드와 문장을 소스 번호와 페이지 크기를 바꿔, Go와 SQL 창의 대조, 수집 순서 A→B와 B→A, 이긴 레코드가 닫힌 뒤와 마지막 레코드가 닫힌 뒤, 순위 변경과 되돌림, 규칙 2로 적용한 소스의 멈춤과 받아들인 실행).
- 잠긴 테스트의 변경(옛 기대 → 새 기대). 단언을 줄이거나 느슨하게 한 것은 없다.

  | 테스트 | 옛 기대 | 새 기대 | 같음·강함 | 근거 |
  |---|---|---|---|---|
  | `pgingest::TestRclTheSameLinkMadeByTheRecordsOfTwoSourcesIsMadeByTheLaterSourceAndTheOtherIsUnresolvedAndTold` → `pgingest::TestLkoTheSameLinkOfTwoSourcesIsMadeByTheSourceFirstInTheOrderAndTheOtherRecordIsUnresolvedAndToldWhyWhateverTheNumbersAndPages` | 순위가 같은 두 소스에서 번호가 큰 소스(`src_rcl_b`)의 M7이 링크를 만들고(위치 5), SV7은 미해결, 문제는 `link_conflict/ds_sv/SV7` | 순위가 같으면 id가 앞인 `src_rcl_a`의 SV7(위치 3), M7은 미해결, 문제는 `link_conflict/ds_mt/M7`. 순위 1과 0이면 `src_rcl_b`의 M7. 두 경우 모두 이유 글 전체, 링크·참조·문제·이유가 소스 번호를 뒤바꾸고 페이지 크기(1과 기본)를 바꾼 두 KG에서 같음, 페이지 크기 1에서 뒤 페이지의 레코드가 앞 페이지의 승자를 밀어낸 경우가 한 번 이상, 링크 1·진 레코드 1·문제 1의 수 | 강함(같은 단언에 이유 글, 번호와 페이지 크기를 바꾼 비교, 순위 둘을 더함. 이름이 옛 규칙을 말해 새 이름으로 잠근다) | 결정 1, 3, 5 |
  | `pgingest::TestStlARecordThatOnlyMakesALinkIsUsedAndTheNextRunOfItsSourceDoesNotReadItAgain` | 두 소스의 순위가 같고(`rclTwo`) 둘째 소스의 M7이 번호로 이겨 쓰임 | 둘째 소스를 순위 0, 첫째를 1로 둬(`lkoTwo(t, 1, 0, false)`) M7이 순서로 이겨 쓰임. 나머지 본문과 단언은 그대로 | 같음(설정 한 줄) | 결정 1 |
- 알려진 한계: `:1` 끝의 경쟁(격리 ③)은 7-4 전까지 지금 규칙이다(먼저 있던 링크, 링크 id). 옛 흐름(`backend/internal/ingest/linkbuild.go`)은 소스 하나씩이라 바꾸지 않았다. 릴리스 노트에 계산 규칙의 번호가 3이 된 것을 적는다.
