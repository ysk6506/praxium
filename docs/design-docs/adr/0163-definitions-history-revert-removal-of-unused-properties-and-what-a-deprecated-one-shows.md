---
title: ADR-0163 정의의 이력과 리버트, 쓰인 적 없는 조직 속성의 삭제, 폐기된 속성의 보임 — ADR-0142의 단계 8
kind: decision
status: active
enforced_by:
  - backend/internal/model/rvt_overlay_test.go
  - backend/internal/definitions/rvt_adjust_test.go
  - backend/cmd/praxium/rvt_revert_test.go
  - backend/cmd/praxium/rvt_pg_test.go
  - backend/cmd/praxium/rvt_paths_test.go
  - backend/internal/query/rvt_deprecated_test.go
  - backend/internal/pgschema/rvt_deprecated_test.go
  - backend/internal/kgread/rvt_deprecated_test.go
  - apps/web/src/data/columns.test.ts
touches_protected:
  - harness/config/test-lock.json
  - harness/config/coverage-floor.json
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
updates_docs:
  - docs/design-docs/definitions-on-kg.md
  - docs/guides/org-model.md
  - docs/product-specs/requirements-definitions.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0142"
    what: 결정 19의 지운 속성을 되살리는 조건(이름이 비었는지를 머리가 아니라 조정한 결과에서 본다)과 결정 23의 find에서 빠지는 곳(속성 필터에 더해 글 검색)
amends_tests:
  - go:backend/cmd/praxium::TestModelCheckComparesWithWhatIsStoredAndTakesNoLock
  - go:backend/cmd/praxium::TestModelApplyRefusesBreakingChangesWithTheWayAroundAndKeepsTheStore
  - go:backend/cmd/praxium::TestModelAddsToATraitAndWarnsOfASimilarStandardProperty
  - go:backend/cmd/praxium::TestOspTheCheckAndTheLayingOnOfChanges
test_change_reason: ADR-0142 결정 6과 REQ-811이 병합된 어느 세트의 매핑도 쓴 적 없는 조직 속성이 빠지는 변경을 삭제로 받게 했다. 네 테스트는 매핑이 없는 폴더에서 속성을 빼 "호환성을 깨는 변경"을 단언했는데, 그 속성은 이제 쓰인 적이 없어 지워진다. 그래서 같은 단언을 지키려고 속성을 빼기 전에 병합된 세트의 매핑이 그 속성을 쓰게(그다음 세트에서 매핑을 뺀다) 했다. 단언과 그 수는 그대로이고, 매핑을 넣고 뺀 두 세트 때문에 세트 번호의 기대값(D-1)만 D-3으로 바뀌었다. 반대의 동작(쓰인 적 없으면 지운다)은 새 테스트가 단언한다.
decision_hash: 1cf31a5b808a2514
---
# ADR-0163 정의의 이력과 리버트, 쓰인 적 없는 조직 속성의 삭제, 폐기된 속성의 보임

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트 `D-n`을 따라가게 하는 설계이고 열 단계로 구현한다. 이 결정은 단계 8이다: 정의의 이력과 리버트(결정 19), 쓰인 적 없는 조직 속성의 삭제(결정 6), 폐기된 속성의 보임(결정 23). 제품 책임자의 요구는 "정의를 되돌릴 수 있어야 한다"이다. 단계 7(주기와 반영 요청)과 단계 9(판 내리기)는 나란히 간다.

이 변경 전의 코드는 이랬다.

- 정의 저장소에는 `D-N`으로의 복원(`Restore`)이 있었지만 항목을 그대로 되돌릴 뿐이고 부르는 명령이 없었다. 지난 세트로 돌아가는 길은 `model export -set N`을 `apply`하는 것뿐이었고 조직 속성만 돌아갔다.
- 조직 속성이 빠지는 변경은 늘 호환성을 깨는 변경이었다(`ClassifyOverlay`). 오타로 더한 속성도 지울 수 없었다.
- 폐기 표시(`deprecated`)된 속성은 매핑이 쓰지 못할 뿐 읽기 쪽에서는 다른 속성과 같았다: `find`의 필터, 질의 스키마의 타입 뷰, 화면의 기본 컬럼에 그대로 있었다.

## 결정

1. **"쓰인 적 없음"의 판정은 모델 유닛의 순수 함수이고 입력은 정의 저장소의 이력뿐이다.** `model.UsedInMappings(표준 레지스트리, 대상, 이름들, 쓰임)`이 판정한다. 이름들은 그 속성이 오버레이 항목의 모든 리비전에서 가졌던 이름과 별칭이다(`NamesInHistory`). 쓰임(`MappingUses`)은 조립부가 모은다: 1부터 머리까지 모든 세트가 가졌던 항목 가운데 매핑 항목의 모든 리비전을 수집의 파서(`ingest.ParseMapping`)로 읽어, 피드의 속성과 식별 키 구성 요소(문맥 부모의 것까지)를 그 피드의 객체 타입과 함께 적는다. 글자를 찾지 않는다. 쓰임은 이름이 같고 타입이 대상, 대상의 하위 타입, 특성이면 그 특성을 가진 타입일 때 센다. **모호하면 "쓰였다"**: 레지스트리가 모르는 타입 이름, 레지스트리가 모르는 대상, 읽지 못하는 매핑 리비전(하나라도 있으면 모든 속성), 읽지 못하는 오버레이 리비전(그 항목의 모든 속성). 모델 유닛은 수집을 import하지 않으므로 파서를 부르는 쪽과 판정하는 쪽을 나눴다.

2. **분류.** `ClassifyOverlayWith(앞, 뒤, 쓰이지 않음)`가 빠진 속성 가운데 판정이 "쓰인 적 없음"이라고 한 것을 새 종류 `ChangeRemoved`로, 나머지를 그대로 `ChangeBreaking`으로 낸다. `ClassifyOverlay`는 판정 없이 부르는 같은 함수라 지금과 같다. `model check`는 `Removed`로 보이고(`--json`의 `removed`), `model apply`는 지운다. 속성이 모두 지워진 오버레이 항목(파일이 빼거나 속성 없이 쓴 것)은 세트에서 빠진다. 병합의 검사(`setCheck`)도 같은 판정을 쓰고, 이력에 병합할 세트의 매핑을 더해 판정한다. 병합의 검사는 속성이 빠질 때만 이력을 읽고, `model check`와 `apply`는 저장된 세트가 있으면 늘 읽는다(새 속성의 ID가 이력을 피해야 하므로).

3. **ID와 번호를 다시 주지 않는다.** `FillOverlaysAfter`는 오버레이 항목의 모든 리비전에 있던 속성 ID를 `taken`에 넣는다. 그래서 지운 이름으로 다시 더한 속성은 `pr.org.<대상>.<이름>_2`를 받는다. 번호는 원장이 이미 다시 주지 않는다. `FillOverlays`는 이력 없이 부르는 같은 함수다.

4. **복원의 조정은 호출자의 함수다.** `definitions.RestoreInput`에 `Adjust`(`AdjustFunc(itemID, kind, target, head)` → 본문, 빼기, 오류)와 브랜치 이름 `Name`을 더했다. 저장소는 `D-N`과 머리의 내용이 다른 항목마다 종류를 모른 채 부르고, 기본(`D-N`의 내용, `D-N`에 없으면 제거) 대신 돌려준 것을 얹는다. 결과가 머리와 같으면 바뀐 것이 아니다. `Adjust`가 없으면 지금과 같다(적합성 사례 `restore`가 그대로 통과한다). 미리 보기를 위해 쓰지 않고 바뀌는 것만 주는 `RestoreEntries`를 열었다. 저장소의 일이 아니라 서비스의 일이므로 적합성 사례를 더하지 않고 서비스의 테스트가 잠근다. ADR-0049 결정 2를 고치는 것은 ADR-0142가 이미 적었다.

5. **오버레이의 조정 규칙(`model.RestoreOverlay`).** 속성마다 정한다.

   | 속성 | 결과 | 표시 |
   |---|---|---|
   | 둘 다 가짐, 되돌리는 방향(머리 → `D-N`)이 추가나 호환 변경 | `D-N`의 것 | 없음 |
   | 둘 다 가짐, 되돌리는 방향이 호환성을 깨는 변경 | 머리의 것 | `kept`와 깨지는 이유 |
   | 머리에만 있음, 쓰인 적 없음 | 삭제 | `removed` |
   | 머리에만 있음, 쓰임 | 머리의 것을 폐기 표시(이미 폐기면 그대로) | `deprecated` |
   | `D-N`에만 있음(그 뒤 지운 것), 결과에서 이름과 별칭이 비어 있음 | 옛 ID와 번호로 되살림 | `revived` |
   | `D-N`에만 있음, 결과의 다른 속성이 그 이름을 가짐 | 두지 않음 | `not_revived` |

   ADR-0142 결정 19는 "그 이름이 **머리에서** 비어 있을 때"라고 적었다. 머리의 같은 이름 속성이 쓰인 적이 없으면 같은 리버트에서 지워지므로, 머리를 보면 둘 다 없어진다. 그래서 이름은 조정한 결과에서 본다(결정 19를 이만큼 고친다). 머리의 것이 쓰여 폐기 표시로 남으면 결과에 이름이 있으므로 결정 19와 같다. 같은 대상 안에서만 이름을 보므로, 되살린 속성의 이름을 다른 오버레이(그 타입이 가진 특성)의 속성이 가지면 병합의 검사가 모델을 세우지 못해 리버트를 거절한다(아무것도 쓰지 않는다). 이 규칙으로 리버트의 리버트(리버트 직전 세트로의 복원)는 리버트 전과 같은 내용이 되어 세트 해시가 같다(ADR-0049, 테스트가 잠근다).

6. **명령.** `praxium definitions history -data-dir d [-limit N] [--json]`은 세트마다 번호, 시각, 해시 앞 8자, 유래, 제안, 만든 사람, 메시지와 리버트가 되돌린 세트를 새것부터 보이고 잠금을 잡지 않는다. `praxium definitions revert -to D-N -data-dir d [-scope all|org] [-dry-run] [-m 메시지] [-solo-approval=false] [--json]`은 폴더의 잠금을 잡고, 지난 브랜치를 정리하고(`one-shot/definitions-revert`), 저장소의 복원으로 브랜치와 제안(`origin: restore`)을 연 뒤 한 번에 끝나는 제안과 같은 걸음(`reviewAndMerge`: 검토 요청, 단독 승인, 병합의 검사)으로 병합한다. `-scope org`면 소스와 매핑은 머리의 것을 둔다. 브랜치를 열기 전에 조정한 결과를 병합의 검사로 판정해, 실패하면 아무것도 쓰지 않는다. 그 실패가 "매핑이 폐기된 속성을 씀"(`mapping.attribute.deprecated`)이면 속성을 말하고 "속성도 함께 되돌려야 한다"(`-scope org`면 "`-scope all`로 하라")를 말한다. 자동으로 넓히지 않는다. `-dry-run`은 잠금을 잡지 않고 같은 판정까지 보인다(거절될 것이면 종료 코드 1). `model history`는 그대로 둔다. `--endpoint`(병합 뒤 반영 요청)는 반영 요청이 생기는 단계 7의 것이다.

7. **폐기된 속성의 보임은 모델의 한 곳이 정한다.** `Registry.VisibleProperties`와 `DeprecatedProperties`(그리고 `Property.IsDeprecated`)이다. 읽기 쪽은 이것만 본다.
   - 질의: `find`의 속성 필터는 `query_deprecated_filter`로 거절하고 REST는 새 문제 코드 `invalid_input.filter_field_deprecated`(400)로 답한다. 숨김 속성의 검사 뒤에 보므로 읽을 수 없는 속성의 존재를 더 알리지 않는다. `find`의 글 검색도 폐기된 속성의 값을 보지 않는다(결정 23의 "find 필터"를 이만큼 넓게 읽는다). `get`은 값을 그대로 주고 `deprecated: true`를 붙인다.
   - 계약: `AttributeValue`에 선택 필드 `deprecated`, 문제 코드 목록에 새 코드, `Property.status`의 설명. 빠지거나 좁아지는 것이 없어 호환성을 깨는 변경이 아니다. 타입 응답은 이미 속성마다 `status`를 준다.
   - 질의 스키마: 타입 뷰와 그 과거 함수의 컬럼, 컬럼 설명, `provenance`에서 뺀다(`qGen.columns`). 모델 설명 표(`model_attribute`)에는 남겨, 그것을 읽는 공통 뷰 `attribute`와 객체 상세 함수가 값을 그대로 읽는다. 생성기 버전은 올리지 않았다: 표준 모델에는 폐기된 속성이 없어 얼린 SQL이 그대로이고, 폐기 표시가 바꾸는 모델 해시 때문에 물리 더하기가 질의 스키마를 다시 만든다.
   - 화면: 타입 화면의 기본 컬럼에서 빼고(사람이 고를 수는 있다), 객체 상세의 속성 이름 옆에 "폐기됨"을 붙인다.

8. **끝에서 끝까지 확인**(설계 책임자의 결정 2, 3). 조직 속성 둘을 `ingest run`으로 PostgreSQL의 KG에 수집해 질의 스키마의 타입 뷰에서 값을 읽고, 도입 연도를 매핑에서 뺀 뒤 폐기 표시하고, 그 세트로 뜬 `local`이 따라간 뒤 다시 읽는다: 관리 부서는 타입 뷰 컬럼에 맞는 값으로 있고, 도입 연도는 타입 뷰에 컬럼이 없으며 공통 뷰 `attribute`와 객체 상세 함수에는 수집한 값이 있다. REST는 값에 `deprecated: true`를 붙이고, 그 속성의 필터를 새 코드로 거절하고, 타입은 `status: deprecated`를 말한다(`rvt_pg_test.go`). ADR-0156이 확인하지 못한 "질의 스키마 뷰로 조직 속성 값을 읽는 끝에서 끝까지"가 이것이다.

## 이유

- **판정을 이력에서만 하는 것**은 ADR-0142 결정 6 그대로다: 값은 컴파일된 매핑으로만 들어오므로 어떤 세트의 매핑도 이름을 쓴 적이 없으면 어느 KG에도 값이 없다. KG를 읽지 않으므로 KG가 여럿이거나 지워졌어도 답이 같다.
- **모호하면 "쓰였다"인 이유.** 잘못 지우는 비용(값이 남은 번호를 잃음)이 잘못 남기는 비용(폐기 표시로 물러나게 함)보다 훨씬 크다.
- **조정 함수를 호출자가 주는 이유.** 저장소는 항목의 뜻을 모르는 것이 ADR-0049의 경계다. 오버레이의 규칙은 모델이, 이력의 판정은 조립부가 안다.
- **브랜치를 열기 전에 검사하는 이유.** 한 번에 끝나는 제안과 같다(ADR-0143): 틀린 리버트가 닫힌 제안을 남기지 않는다. 병합이 같은 검사를 한 번 더 한다.
- **타입 뷰에서만 빼는 이유.** 타입 뷰는 "이 타입에 무엇을 물을 수 있나"이고, 공통 뷰와 객체 상세는 "무엇이 있었나"다. 값을 지우지 않는다는 결정 23을 질의 스키마에서도 지킨다.

## 대안과 기각 사유

- **판정을 `cmd`에 두고 글자를 찾는다.** 지시서가 금했다. 매핑의 형식이 바뀌면 틀리고, 다른 칸(소스 ID, 열 이름)에 같은 글자가 있으면 쓰였다고 잘못 본다.
- **조정을 적합성 사례로 잠근다.** 조정은 저장소가 아니라 서비스의 일이고, 사례를 더하면 사례를 돌리는 잠긴 테스트가 모두 바뀐다(ADR-0028). 서비스의 테스트가 같은 것을 잠근다.
- **리버트가 폐기된 속성을 쓰는 매핑을 만나면 속성도 자동으로 되돌린다.** 결정 19가 금했다(자동으로 넓히지 않는다). 사람이 알고 해야 하는 변경이다.
- **지운 속성을 되살리는 조건을 머리에서 본다(결정 19의 글자).** 위 결정 5. 머리의 같은 이름 속성이 쓰인 적 없으면 둘 다 사라진다.
- **글 검색은 폐기된 속성도 본다.** 필터만 막으면 같은 값을 글 검색으로 거르는 길이 남고, "물을 수 있는 속성"이 두 가지가 된다.
- **모델 설명 표에 폐기 여부 컬럼을 더한다.** 표의 모양이 바뀌어 얼린 SQL과 생성기 버전이 움직인다. 쓰는 곳(타입 뷰)이 이미 모델에서 만들어지므로 필요 없다.

## 결과

- 잠긴 테스트의 변경은 아래 표와 같다. 먼저 고치지 않은 테스트를 모두 돌려 실제로 결과가 달라진 것만 골랐다(`cmd/praxium`의 넷, 잠금 검사도 이 넷만 알렸다).

| 테스트 | 무엇이 바뀌었나 | 성격 |
|---|---|---|
| `cmd/praxium::TestModelCheckComparesWithWhatIsStoredAndTakesNoLock` | 속성을 빼기 전에 병합된 세트의 매핑이 두 속성을 쓰게 한다(넣는 세트와 빼는 세트). 단언은 그대로이고 저장된 세트의 기대값만 `D-1`에서 `D-3`(`stored_set` 1 → 3) | 같음 |
| `cmd/praxium::TestModelApplyRefusesBreakingChangesWithTheWayAroundAndKeepsTheStore` | 같은 준비 한 줄. 단언("a property gone"은 `Breaking`과 안내와 거절, 파일 그대로)은 바뀌지 않았다 | 같음 |
| `cmd/praxium::TestModelAddsToATraitAndWarnsOfASimilarStandardProperty` | 특성(`Locatable`)의 속성을 그 특성을 가진 타입(`Rack`)의 매핑이 쓰게 한다. 단언은 그대로 | 같음 |
| `cmd/praxium::TestOspTheCheckAndTheLayingOnOfChanges` | 같은 준비. 메시지의 기대값만 `against D-1`에서 `against D-3` | 같음 |

- 새 테스트: `model`의 `rvt_overlay_test.go` 여섯(삭제의 분류, 이력의 ID, 판정의 갈래 열셋, 조정의 속성 규칙과 리버트의 리버트, 항목 전체의 조정, 보이는 속성), `definitions`의 `rvt_adjust_test.go` 하나(조정 함수의 호출과 결과, 미리 보기가 쓰지 않음, 오류), `cmd/praxium`의 `rvt_revert_test.go` 다섯(삭제와 이름의 재사용과 옛 이름으로 쓴 속성, 운영자 시나리오와 `-scope org`의 거절과 리버트의 리버트의 해시, 되돌린 매핑이 폐기된 속성을 쓰면 거절, 매핑만의 리버트는 `D-1`의 해시, 지운 이름을 다시 준 뒤의 리버트(그 이름이 쓰였을 때와 아닐 때))과 `history`와 명령줄 하나, `rvt_pg_test.go` 하나(끝에서 끝까지, PostgreSQL), `rvt_paths_test.go` 셋(모호하면 쓰였다: 읽지 못하는 매핑 리비전과 문맥 부모의 구성 요소, 속성 없이 쓴 오버레이 항목이 빠짐; 리버트가 병합까지 가지 않는 길: 다른 프로세스가 연 폴더, 없는 폴더, 검토 중으로 남는 제안, 읽지 못하는 오버레이; 되살린 이름이 특성의 속성과 겹치면 거절), `pgschema` 둘(타입 뷰에서 빠짐, 질의 스키마의 이름), `query`, `kgread`, `contract`의 각 하나, 웹의 `columns.test.ts`.
- **잰 것.** 덮임(하한): `core.model` 98.7%(98), `core.definitions` 97.3%(97), `core.query` 93.9%(93.5), `adapter.pgschema` 95.6%(95), `cmd.praxium` 95.8%(95.5), `core.kgread` 95.9%(하한 94.5 → 95.5, `floor(95.9×2)/2`), `core.contract` 92.8%(하한 91.5 → 92.5, `floor(92.8×2)/2`). 뒤의 둘은 이 변경의 테스트가 다른 함수(`BindingsOf`, `Describe`)도 지나가 측정값이 하한보다 1점 넘게 올라서 올렸다. 시간: `cmd/praxium` 패키지 전체가 150초(PostgreSQL, 이 기계에서 다른 작업과 함께), 새 테스트는 끝에서 끝까지 확인이 8~10초(질의 스키마를 두 번 만든다), 나머지는 하나에 1.6초 아래다. 다른 패키지의 새 테스트는 각 0.5초 아래다.
- **남는 것.**
  - `definitions revert --endpoint`는 단계 7이 반영 요청을 만들 때 `model apply`와 같은 함수로 잇는다. 그때까지 출력은 "서버를 다시 시작해야 보인다"를 말한다.
  - 이력을 읽는 일은 세트를 1부터 머리까지 모두 연다(세트 수 × 항목 수). 파일 저장소는 이미 메모리에 있어 싸다. 정의의 PostgreSQL 저장이 오면 "한 번이라도 세트에 든 항목"을 한 문장으로 주는 읽기를 저장소에 둘지 다시 본다.
  - 웹 화면은 새 문제 코드를 일반 문장으로 보인다(화면에는 속성 필터가 없다).
  - `model history`의 "바뀐 속성 수"는 지운 속성을 바뀐 것으로 센다.
