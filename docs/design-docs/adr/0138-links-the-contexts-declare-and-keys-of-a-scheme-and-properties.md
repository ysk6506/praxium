---
title: ADR-0138 문맥이 선언한 링크를 새 흐름이 만든다 — 피드의 숨은 링크 정의와 context 국면, 스킴과 속성이 함께 있는 키
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/pgingest/ctl_links_test.go
  - backend/internal/pgingest/ctl_resume_test.go
  - backend/internal/ingest/rcl_ctx_test.go
  - backend/internal/ingest/scalecompile_schemeprops_test.go
  - backend/internal/ingestpgcheck/ipc_whole_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0122-recompute-links-step-of-the-new-ingestion-flow.md
  - docs/design-docs/adr/0131-end-to-end-check-of-the-new-flow-and-the-frozen-old-comparisons.md
updates_docs:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/guides/ingest-definitions.md
amends:
  - adr: "0122"
    what: 링크 정의 목록에 문맥의 숨은 정의와 context 국면을 더함
  - adr: "0131"
    what: 알려진 한계 가운데 문맥 링크와 스킴을 이름 짓는 속성 키
amends_tests:
  - go:backend/internal/ingestpgcheck::TestIpcEveryObjectOfTheWorldKeyedAsTheLoaderKeysItIsTheLoadersObjectAndTheLinksOfTheContextsAreNotMadeYet
test_change_reason: 문맥이 선언한 링크를 새 흐름이 만들고 스킴과 속성을 함께 가진 키를 매핑이 쓰게 되어 세계 전체 비교의 얼린 한계가 풀린다. 테스트 이름이 "링크를 아직 만들지 않는다"를 말하므로 바꾸고, 문맥 링크의 차이를 건너뛰던 것을 없애 객체와 문맥 링크의 모든 차이가 0이어야 한다고 단언한다(더 강해진다). 얼린 값은 바뀌는 이유를 표로 적었다. 단언을 줄이거나 넓힌 것은 없다.
decision_hash: 85fb3fa313e57208
amended_by:
  - adr: "0262"
    what: 키의 문맥 구성 요소가 하나가 아니라 셋까지이고, 둘째부터는 식별 색인의 서명에 섞인다
---
# ADR-0138 문맥이 선언한 링크를 새 흐름이 만든다

## 맥락

[식별의 설계](../ingestion-at-scale-identity.md) 2.5절과 [ADR-0086](0086-redesign-ingestion-for-tens-of-millions-of-objects.md) 결정 24는 "문맥의 선언이 그 링크도 만든다(자식에서 부모로, 그 링크 타입, 피드의 근거)"고 정했다. 컴파일은 같은 피드에서 같은 링크 타입의 링크 정의를 이미 거절한다(`mapping.link.duplicates_context`). 그런데 링크 계산([ADR-0122](0122-recompute-links-step-of-the-new-ingestion-flow.md))은 매핑의 링크 정의만 읽었다. 그래서 그 링크는 사람이 정의로 적을 수도 없고 흐름이 만들지도 않았다. [ADR-0131](0131-end-to-end-check-of-the-new-flow-and-the-frozen-old-comparisons.md)의 세계 전체 비교에서 개발 적재기의 KG에 있는 문맥 링크 310개가 수집한 KG에 없었다(알려진 한계).

같은 비교의 다른 한계도 있었다. 모델의 키 가운데 속성으로 되어 있으면서 식별자 스킴도 이름 짓는 키(`bmc`의 `mac_address`와 `is.bmc_mac`, `storage_volume`의 `wwn`과 `is.wwn`, `interface`의 `wwpn`과 `is.wwpn`)는 매핑으로 쓸 수 없었다. 매핑의 키는 스킴이거나 구성 요소 목록, 둘 중 하나였기 때문이다. 개발 적재기는 그 키를 구성 요소(속성)로만 만든다(`devload`의 `formKey`).

클로즈드 베타는 수집으로 만든 KG가 맞는지 보는 베타이므로 둘 다 베타 전에 고친다. 설계 책임자의 판단: 문맥 링크는 설계의 빈틈이 아니라 구현이 빠진 것이고, 문맥의 선언은 그 피드의 숨은 링크 정의다. 그래서 확장(3절의 다, 라, 마, 사), 격리(②끝이 없는 링크, ③차수), 차이(`isoKGLinkStays`)를 바꾸지 않고 그대로 적용해야 한다.

## 결정

1. **숨은 링크 정의.** 피드마다, 그 피드의 키가 가진 문맥의 링크 타입마다 링크 정의 하나를 링크 계산의 정의 목록에 더한다(`ingest.RecomputeLinkDef`의 `Context`). 번호는 그 소스의 매핑의 링크 정의 뒤(`링크 정의의 수 + i`, 피드의 순서, 그 안에서 첫 키의 순서)다. 그래서 문제의 정의 번호(`-(n+1)`, ADR-0128)가 매핑의 링크 정의와 겹치지 않는다. `Keys`는 그 링크 타입의 문맥을 가진 키의 자리(피드의 키 순서)이고, To 쪽은 없다(`ToFeed`는 -1). 한 피드의 두 키가 같은 링크 타입의 문맥을 가지면(`control_plane`의 두 키) 정의는 하나다. 그래야 한 레코드가 같은 링크를 두 번 만들어 스스로에게 지지 않는다.
2. **context 국면.** 링크 계산에 `ends` 다음 국면 `context`를 더한다. 문맥의 정의가 하나도 없는 실행은 이 국면을 지나지 않아 전과 같은 국면, 같은 쪽 수다. 이 국면은 이번 실행이 읽은 레코드(`calc_key`의 문맥 키)마다 부모를 식별과 같은 방법(`chainSQL`, 색인 `object_key`와 이번 실행이 묶은 키 `calc_newkey`)으로 다시 찾는다. 식별이 끝난 뒤이고 묶인 키는 옮겨 가지 않으므로 식별이 찾은 부모와 같다. 레코드와 정의마다 From 끝(`calc_end`) 하나를 쓴다. 쪽은 레코드 번호의 범위이고 쪽 쓰기와 자리 이동이 한 트랜잭션이다. 이미 있는 끝은 다시 쓰지 않는다.
3. **끝의 키는 부모다.** 문맥 끝의 키(16바이트)는 첫 바이트(부모 하나면 0, 그 정의의 키들이 서로 다른 부모를 주면 1), 0 일곱 바이트, 부모의 번호 여덟 바이트다. `from` 국면은 이 끝을 To 쪽 집계(`calc_tokey`) 없이 키가 가리키는 부모로 푼다. 부모 하나면 링크, 서로 다른 부모면 `link_target_ambiguous`(걸러진 행은 알리지 않음), 부모가 어느 표에도 없으면 링크도 문제도 없고 참조는 미해결이다. 링크의 값은 링크 정의와 같은 함수가 만든다. 속성은 없고, 등급과 근거는 피드의 것, 출처는 레코드(`소스/데이터셋/자연 키`)다.
4. **다시 읽기만 하는 레코드.** 확장이 더한 레코드(`why = Expanded`)는 `ends` 국면이 그 레코드의 From 참조(`record_ref`)가 가진 끝을 옮긴다(ADR-0122 결정 3). 문맥 끝의 키는 부모이므로 같은 부모로 다시 만든다.
5. **바꾸지 않는 것.** 승자 고르기(ADR-0122 결정 7: 같은 링크를 여러 레코드가 만들면 뒤가 이기고 진 레코드의 참조는 미해결), 격리, 차이, 정리, 확장 규칙, 스키마와 생성기 세대, 옛 `Runner`, 문맥 깊이 한도 4는 그대로다.
6. **스킴과 속성이 함께 있는 키.** 새 흐름의 컴파일(`CompileScale`)은 `scheme`과 `components`를 함께 적은 키를 받는다. 모델의 키 가운데 그 스킴과 그 속성들(순서까지)을 가진 키를 찾고, 키의 부분은 속성이다. 그래서 서명과 id가 개발 적재기와 같다. 스킴은 모델의 어느 키인지를 가리킬 뿐 식별자를 주장하지 않는다(식별자는 피드의 `identifiers`가 준다). 이 키에는 자기 `column`과 문맥이 없다. 지금의 컴파일(`Compile`)은 전처럼 거절한다. 스킴만, 속성만인 키는 그대로다.

## 2.5절이 정하지 않은 경우

- **문맥 키가 아닌 키로 식별된 행.** 행의 문맥 키가 부모를 찾았으면 링크를 만든다(행이 어느 키로 묶였든). 개발 적재기는 진실의 링크를 키와 무관하게 만들기 때문이다. 문맥 키의 칸이 비었거나 부모를 찾지 못하면 링크가 없다. 부모가 없어 식별되지 못한 행은 식별의 문제(`context_parent_missing`)만 남는다.
- **겹친 문맥.** 링크는 바로 위 부모로만 만든다. 조상의 문맥은 그 조상 피드의 선언이다.
- **부모 타입이 둘 이상인 문맥, 자기 타입이 부모인 문맥.** 매핑이 적은 부모 타입으로 찾은 객체로 만든다.

## 영향 집합과 격리 (바꾸지 않고 맞는지)

- (다)(바)는 객체와 주장에 관한 것이라 그대로다. (마)는 링크 타입과 `:1` 끝으로 찾으므로 문맥 링크도 같다. (사)는 퇴역하는 객체의 링크와 그 링크를 만든 레코드를 `record_ref`(역할 From, 대상 = 링크)로 찾으므로 부모가 퇴역하면 자식의 레코드를 다시 읽고 격리(②, 끝이 퇴역)가 링크를 뺀다.
- (라)는 바뀐 도착 행의 옛 끝 키와 새 끝 키를 쓰는 시작 행을 다시 읽는다. 문맥 링크의 도착 끝은 행이 아니라 식별이 찾은 부모 객체이고, 묶인 키는 옮겨 가지 않으므로 부모 쪽 행이 바뀌어도 자식의 부모는 바뀌지 않는다. 부모가 바뀌는 것은 자식의 행이 바뀔 때뿐이고 그 행은 출발 레코드다. 그래서 (라)가 더할 레코드가 없고 규칙을 바꾸지 않는다. 자식의 행이 다른 부모를 말하는 경우와 부모가 퇴역하는 경우는 고정 사례로 확인했다(`TestCtlTheLinkOfAContextFollowsItsObjectAndItsParentAndTheSameCaptureAgainChangesNothing`).
- TD-0020(복원 뒤의 전체 계산이 참조가 없어진 링크를 닫지 못함)은 문맥 링크에도 같은 규칙으로 적용된다. 이 결정에서 고치지 않는다.

## 이유

- 숨은 정의로 두면 참조(`record_ref`의 역할 From과 정의 번호), 승자, 격리, 차이, 정리가 문맥 링크를 다른 링크와 같은 길로 다룬다. 따로 된 구간을 두면 그 단계들에 문맥 링크의 길을 하나씩 더해야 한다.
- 부모를 끝의 키로 두면 To 쪽이 없는 링크를 위한 표나 열이 필요 없고, 다시 읽기만 하는 레코드의 끝도 기존 옮기기로 같은 부모가 된다. 스키마와 생성기 세대를 바꾸지 않는다.
- 국면을 문맥 정의가 있을 때만 지나면 문맥이 없는 실행의 실행 기록, 쪽 수, 잠긴 테스트가 그대로다.

## 대안과 기각 사유

- **식별이 남긴 부모(`calc_slot.ctx_no`)를 읽는 따로 된 구간.** 슬롯은 행이 묶인 라운드의 것만 있고 다시 읽기만 하는 레코드에는 없다. 또 링크의 번호, 승자, 참조를 같은 방식으로 다시 지어야 한다. 기각.
- **문맥 키 하나마다 정의 하나.** 같은 링크 타입의 키 둘을 가진 피드(`control_plane`)는 한 레코드가 같은 링크를 두 번 만들고 하나가 져서 실행마다 다시 읽힌다. 기각.
- **같은 링크를 만든 레코드를 모두 해결된 참조로 둔다.** 진 레코드가 미해결로 남지 않지만 격리(`isoTakeRefsSQL`은 이긴 레코드의 참조만 바꾼다)와 승자의 규칙을 바꿔야 한다. 설계 책임자의 조건(규칙을 바꾸지 않음)에 맞지 않아 하지 않았다. 아래 한계로 남긴다.

## 실행 기록

`recompute_links`의 정의 목록(`defs`)에 `Context`와 `Keys`가 더해지고(값이 없으면 쓰지 않음), 국면에 `context`, 수에 `contexts`(0이면 쓰지 않음)가 더해진다. 문맥이 없는 실행의 실행 기록은 글자까지 전과 같다. 이어받은 서버가 다른 정의를 주면 정의의 글(`DefsText`, 문맥 정의는 `소스/번호=피드<키들;`)이 달라 전처럼 `CodeConflict`다.

## 잠긴 테스트의 변경

`ingestpgcheck`의 세계 전체 비교(옛 이름 `TestIpcEveryObjectOfTheWorldKeyedAsTheLoaderKeysItIsTheLoadersObjectAndTheLinksOfTheContextsAreNotMadeYet`, 새 이름 `TestIpcEveryObjectOfTheWorldKeyedAsTheLoaderKeysItIsTheLoadersObjectWithTheLinksOfItsContext`)만 바뀐다. 다른 잠긴 테스트는 바뀌지 않는다: 그 테스트들의 매핑은 문맥 키가 없거나(국면을 지나지 않음) 부모를 만드는 피드가 없다(부모를 찾지 못해 끝이 없음).

| 얼린 값 | 옛 값 | 새 값 | 이유 |
|---|---|---|---|
| `ipcFrozenCarried` | 63 | 65 | `bmc`(객체 9개)와 `storage_volume`(4개)의 키를 매핑이 스킴과 속성으로 함께 쓴다(결정 6). 두 타입의 객체가 개발 적재기와 같은 id, 이름, 값이다 |
| `ipcFrozenLeft` | `bmc`, `mlag_domain`, `rack`, `storage_volume` | `mlag_domain`, `rack` | 위와 같다. 남은 둘은 집합 키와 깊이 한도 4(그대로)다 |
| `ipcFrozenContextLinks` | 310(수집한 KG에 없는 문맥 링크의 수) | 310(개발 적재기의 문맥 링크의 수) | 없던 310개가 모두 같은 타입, 같은 방향, 같은 두 끝으로 생겼다. 차이는 문맥 링크를 포함해 어느 쪽으로도 0이어야 한다(옛 테스트는 개발 적재기 쪽의 문맥 링크 차이를 건너뛰었다) |
| `ipcFrozenWorldTypes`, `ipcFrozenWithContext` | 67, 32 | 67, 32 | 그대로 |

도우미의 변경: `ipc_model_test.go`의 `form`이 스킴과 속성을 함께 가진 키를 남기던 갈래(`ipcWhyScheme`)를 지우고 그 키를 속성으로 만들며(개발 적재기와 같다), `identity`가 그 키에 `scheme`을 함께 적는다. `ipcWhole`에 개발 적재기의 문맥 링크 수(`links`)를 더했다.

## 알려진 한계

- **같은 링크를 많은 레코드가 만들면 진 레코드가 실행마다 다시 읽힌다.** 건물, 층, 방이 랙마다 한 줄에 되풀이되는 파일에서는 부모 쪽 피드의 행 대부분이 같은 문맥 링크를 만들고 진다(ADR-0122 결정 7). 진 레코드의 참조는 미해결이라 다음 실행의 출발 레코드가 된다. KG는 바뀌지 않고(두 번째 실행의 차이 0줄) 비용만 든다. 링크 정의에도 있던 성질이지만 문맥 링크에서 흔하다. 바꾸려면 승자와 격리의 규칙을 바꿔야 해서 따로 정한다.
- **부모가 퇴역한 뒤의 자식.** 묶인 키는 옮겨 가지 않으므로 자식은 퇴역한 부모의 키로 계속 식별되고, 문맥 링크는 실행마다 격리(②)되어 `link_target_missing`으로 알린다. KG는 바뀌지 않는다.
- **차이의 지문.** 링크를 만들던 중에 끊긴 실행은 새 링크의 번호가 달라 지문이 다르다(ADR-0127의 한계 그대로). KG와 차이의 줄은 같다.

## 결과

- 새 흐름의 KG가 개발 적재기의 KG와 문맥 링크까지 같다. 세계 전체 비교(시드 7, 규모 500)에서 객체, 값, 문맥 링크의 차이가 어느 쪽으로도 0이고, 개발 적재기의 문맥 링크 310개가 모두 수집한 KG에 있다. 매핑이 키를 쓸 수 있는 타입이 63개에서 65개가 되고(`bmc`, `storage_volume`), 빠지는 타입은 집합 키(`mlag_domain`)와 깊이(`rack` 하나)뿐이다.
- 요구사항 REQ-735. 고친 문서: [식별의 설계](../ingestion-at-scale-identity.md) 2.5절과 6절, [수집 정의 안내](../../guides/ingest-definitions.md) 4.1절.
