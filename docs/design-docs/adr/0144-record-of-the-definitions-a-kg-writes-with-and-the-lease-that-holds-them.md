---
title: ADR-0144 KG가 쓰는 정의의 기록과 그것을 지키는 리스 — 마이그레이션 0012, 포트, 세 저장소, 적합성 사례
kind: decision
status: active
enforced_by:
  - backend/internal/graphcheck/graphcheck_test.go
  - backend/internal/pgstoreapply/graphcheck_test.go
  - backend/internal/filejournal/store_test.go
  - backend/internal/memstore/definitions_test.go
  - backend/internal/graph/definitions_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
updates_docs:
  - docs/design-docs/definitions-on-kg.md
  - docs/design-docs/kg-storage.md
  - docs/product-specs/requirements-definitions.md
amends:
  - adr: "0142"
    what: 결과 표의 단계 2와 3의 경계(PostgreSQL의 쓰는 정의 옮기기와 리스 확인을 단계 2로 당긴다)
amends_tests:
  - go:backend/internal/graph::TestCodesAreListedAndExplained
  - go:backend/internal/graphcheck::TestReferenceStorePassesTheSuite
  - go:backend/internal/graphcheck::TestSuiteCaseNamesAreFixed
  - go:backend/internal/pgstore::TestPostgresStorePassesTheSuite
  - go:backend/internal/pgstore::TestSuiteCaseNamesAreFixed
  - go:backend/internal/pgstore::TestV2StorePassesTheSuite
  - go:backend/internal/filejournal::TestFileStorePassesTheSuite
test_change_reason: ADR-0142가 KG마다 쓰는 정의의 기록과 리스의 정의 해시를 요구해(REQ-788, REQ-789) 저장소 포트의 적합성 사례에 여섯 개를 더하고 graph의 오류 코드에 리스 거절 하나를 더한다. 기존 사례는 이름, 순서, 단언이 그대로이고 줄지 않았으며, 표와 이름 목록은 늘기만 했다.
decision_hash: ee287edf484cf6ff
---
# ADR-0144 KG가 쓰는 정의의 기록과 그것을 지키는 리스

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트 `D-n`을 따라가게 하는 설계이고 열 단계로 구현한다. 이 결정은 단계 2다: KG마다 "어느 변경 번호부터 어느 `D-n`으로 쓰는가"의 기록(결정 7), 리스가 정의 세트를 갖는 것(결정 11), 그리고 그 기록이 버전 ID에 들어가는 것(결정 13)을 저장소 포트와 세 저장소(메모리, 파일 저널, PostgreSQL)에 만든다.

결과 표는 PostgreSQL의 쓰는 정의 옮기기와 리스 확인을 단계 3에 두었다. 그런데 적합성 사례는 세 저장소에서 모두 돌아야 하므로, 단계 2에서 사례를 더하면서 PostgreSQL만 빼면 반쪽 구현이나 저장소마다 다른 사례 표가 생긴다(설계 책임자의 결정).

## 결정

1. **마이그레이션 0012, 공용 표 `kg_definition_event`.** `(kg_id, ordinal)`이 키이고 `definition_set_no`(0 이상), `definition_set_hash`와 `model_hash`(32바이트), `from_seq`(1 이상), `generation`(1 이상), `cause`(`follow`, `accept`), `at`이 있다. `kg_id`는 `kg_catalog`를 가리키고 목록의 행이 지워질 때 함께 지워진다(`ON DELETE CASCADE`). 더하기만 하는 단계이고 `kg_catalog`와 KG의 저장 스키마는 바꾸지 않으므로 생성기 버전과 저장 형식 번호는 그대로다.

2. **포트는 `graph.DefinitionCatalog`이다.** 연산은 둘이다.
   - `AdoptDefinitions(ctx, AdoptRequest{KG, Lease, SetNo, SetHash, ModelHash, Cause, Now}) (KG, error)`: 요청이 KG가 지금 쓰는 것을 바꾸면 기록에 한 줄을 쓰고, 아니면 아무것도 쓰지 않는다. 같음은 세트 번호, 실효 해시, 모델 해시 셋이 같은 것이고 이유는 세지 않는다. 기록이 없는 KG는 "세트 0, 만들 때의 해시, 같은 모델 해시"로 본다. 새 줄의 `from_seq`는 머리의 적용 번호 + 1, `generation`은 그때의 세대, `at`은 요청의 시각(주입받은 시계)이다.
   - 거절: 요청이 온전하지 않으면 `CodeInvalidValue`(KG 없음, 음수 번호, 0인 해시, 모르는 이유), 리스가 그 KG의 것이 아니거나 `Now`에 끝났으면 `graph_lease_lost`, 엔진이 적용한 것보다 낮으면 `graph_semantic_too_low`, 나눠 적용하던 일이 반쯤이면 `graph_apply_in_progress`(한 적용 안에 두 정의가 섞이지 않게).
   - `DefinitionEvents(ctx, KGID)`: 기록을 순번대로 준다. "같은 것으로 옮기면 늘지 않는다"와 "복원이 되감지 않는다"를 사례가 확인하고, 단계 7의 `definitions status`가 쓸 읽기다.
   - 이 인터페이스는 `Catalog`와 `Store`에 넣지 않는다. 적합성 사례를 도는 세 저장소는 모두 구현하고, 사례가 형 단언으로 요구한다. `graph`의 단위 테스트용 저장소와 `ScratchStore`는 구현하지 않는다.

3. **리스가 정의 세트를 갖는다.** `LeaseRequest.DefinitionSetHash`가 있고, 값이 있으면 저장소는 KG가 쓰는 해시와 다를 때 리스를 주지 않는다. 0이면 검사하지 않아 기존 호출(`Applier.Acquire`)은 그대로다. 거절 코드는 `graph_lease_definitions_differ`다. 계약의 이름 규칙(`<유닛>_<무엇>`)과 같은 유닛의 리스 코드(`graph_lease_held`, `graph_lease_lost`)에 맞는다. 검사 순서는 다른 주인의 리스 → 엔진 → 정의다. 실행 서비스가 해시를 넘기는 것은 단계 6이다.

4. **`KG.DefinitionSetHash`는 지금 쓰는 정의 세트의 해시다.** 마지막 줄의 해시이고 줄이 없으면 만들 때의 값이다. `GetKG`, `ListKGs`, `Restore`, `AdoptDefinitions`가 이 값을 준다. 확정은 이미 이 값을 버전의 정의 세트 해시와 버전 ID의 입력으로 쓰므로 적용기는 바꾸지 않는다. 그래서 옮긴 뒤 확정한 버전은 새 해시를 갖고 ID가 달라지며, 앞 버전은 옛 해시 그대로다. PostgreSQL 저장소가 모델을 찾는 값은 여전히 목록의 행(만들 때의 값)이다. 모델이 바뀌는 경우는 단계 3·4가 다룬다.

5. **저장소마다.**
   - 메모리: 기록은 KG의 상태에 있고 줄을 더하면 KG의 해시가 바뀐다. 파일 저널의 기록 종류가 하나 는다(`kindAdopt`, 6). 스냅숏에는 부분 `D`가 늘고 KG 행은 지금 해시를 갖는다. 다시 읽을 때 순번이 이어지지 않거나 이유가 모르는 값이면 거절한다. 기록이 없는 옛 저널과 옛 스냅숏은 그대로 읽히고 KG는 만들 때의 값을 쓴다.
   - PostgreSQL: 옮기기는 한 트랜잭션이다. 쓰기와 같이 머리 행을 잠그고(복원, 삭제, 만들기 중인 KG는 거기서 거절), 리스 행을 공유 잠금으로 읽어 확인한 뒤 줄을 쓴다. 리스를 잡을 때는 리스 행을 배타 잠금한 뒤 마지막 줄을 읽으므로 둘이 엇갈리지 않는다. 커밋의 응답을 받지 못한 옮기기를 다시 보내면 같은 것이라 쓰지 않는다. 기록 읽기는 만드는 중, 지우는 중인 KG를 찾지 못한다(ADR-0125, ADR-0126). KG를 지우면 기록이 목록의 행과 함께 지워진다. 그래서 삭제의 마지막 트랜잭션이 쥐는 잠금이 2개(이 표와 그 기본 키 인덱스) 는다: 표준 모델의 KG에서 4,820개 → 4,822개(`TestIngestMakingAndDroppingAKGOfTheStandardModelFitsInTheDefaultLockTable`의 측정, REQ-683의 한도 안).

6. **단계의 경계를 옮긴다.** PostgreSQL의 쓰는 정의 옮기기와 리스 확인을 이 단계에 넣는다. [ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md) 결과 표의 단계 3에는 물리 더하기와 KG 만들기의 검사가 남는다. 실효 해시의 계산(이 판의 표준 모델을 기준으로 한 세트의 해시)은 그대로 단계 5다. 저장소는 받은 해시를 적을 뿐이다.

7. **적합성 사례 여섯 개.** 옮긴 뒤 확정한 버전은 새 세트를 갖고 ID가 달라진다 / 리스는 KG가 쓰지 않는 세트에 주지 않고 빈 해시는 검사하지 않는다 / 옮기기는 리스 아래에서만, 온전한 요청만, 반쯤 된 적용이 없을 때만 된다 / KG가 가진 것으로 옮기면 쓰지 않는다 / 복원은 기록을 되감지 않고 복원 뒤의 옮기기는 새 세대로 적힌다 / 같은 옮기기를 같은 순서로 두 번 돌리면 버전 ID 계열과 기록이 같다. 사례 표의 끝에 더하고 기존 사례는 그대로 둔다.

8. **판 내리기(측정).** 이 단계로 파일 저장소에 생기는 것을 앞 판(`origin/main`)으로 읽어 쟀다. 데이터 폴더 셋을 새 판으로 만들고 앞 판으로 열었다.

   | 폴더 | 앞 판 |
   |---|---|
   | 옮기기가 로그에 있음(닫지 않고 끝남) | 열지 못한다: `unsupported: a journal record has kind 6, which this build does not know` |
   | 옮기기가 스냅숏에 있음(서버가 닫히며 스냅숏을 씀) | 연다. KG는 새 해시를 갖고 기록은 없다(gob이 모르는 칸을 버린다) |
   | 옮기기가 없음 | 전과 같이 연다 |

   로그에 모르는 기록 종류가 있으면 앞 판이 열지 못하는 것은 [ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md) 결정 21의 "내릴 수 없는 판"과 같은 성격이지만 결정 21의 목록(생성기 버전, 저장 형식 번호, 정의 파일의 형식 버전)에는 없다. 기록의 형식 번호는 그대로이고 종류만 늘었기 때문이다. 이 결정은 고치지 않고 단계 9(내릴 수 있는 판의 판정)에 넘긴다. 앞 판이 모르는 종류를 건너뛰게 하는 길은 지금 판에서는 열 수 없다(이미 나간 판의 코드가 거절한다). PostgreSQL 저장소는 해당하지 않는다: 0012는 더하기만이고 앞 판은 표를 읽지 않는다.

## 이유

- **선택 인터페이스로 둔 이유.** `Catalog`에 연산을 넣으면 `graph`의 단위 테스트용 저장소(`fake_test.go`의 `liveStore`)와 `ScratchStore`도 구현해야 한다. `liveStore`는 패키지의 빈 변수(`var _ Store = ...`)로 모든 테스트의 지문에 들어가므로 메서드를 더하면 `graph`의 잠긴 테스트 48개의 지문이 바뀐다. 정의를 바꾸는 일은 실행 서비스와 서버의 따라가기만 하므로 저장소 셋이 구현하는 선택 인터페이스로 충분하고, 사례가 그것을 강제한다. 기존 선택 인터페이스(`IdentifierLister`)와 같은 모양이다.
- **같음에 모델 해시를 넣는 이유.** 프로그램의 판만 바뀌면 같은 `D-n`에 해시가 다르다(ADR-0142 결정 2). 모델 해시까지 같아야 같은 것으로 보면, 판 올림과 모델이 바뀐 옮기기가 모두 기록에 남는다.
- **이유를 세지 않는 이유.** `follow`와 `accept`는 같은 정의로 옮기는 두 길이다. 같은 정의로 다시 옮겨도 쓰는 것이 바뀌지 않으므로 기록을 늘리지 않는다.
- **반쯤 된 적용을 막는 이유.** 나눠 적용하는 중간에 옮기면 한 적용의 앞과 뒤가 다른 정의가 된다(ADR-0142 결정 17).

## 대안과 기각 사유

- **`Catalog`에 넣는다(지시서의 초안).** 위의 48개 지문 변경과, 정의를 다루지 않는 단위 테스트 저장소에 빈 구현을 강요한다.
- **`kg_catalog`에 칸을 더한다.** "목록의 행은 만들 때의 값"(ADR-0142가 고친 ADR-0089)과 맞지 않고, 지난 정의의 기록과 `from_seq`가 남지 않는다.
- **같음을 해시 하나로 본다.** 리버트로 같은 내용의 새 번호가 생기면(D-14의 해시가 D-11과 같은 경우) 기록이 옛 번호에 머물러 서버가 계속 앞이라고 판단한다.
- **이 단계는 PostgreSQL을 읽기만 한다(지시서의 초안).** 사례가 PostgreSQL에서 실패하지 않게 사례 표를 저장소마다 나눠야 한다. 설계 책임자가 기각했다.

## 결과

- 잠긴 테스트의 변경은 아래 표와 같다. 기존 단언은 그대로이고 사례와 이름 목록이 늘었다.

| 테스트 | 무엇이 바뀌었나 | 성격 |
|---|---|---|
| `graph::TestCodesAreListedAndExplained` | 코드 수 18 → 19(`graph_lease_definitions_differ`) | 결정 |
| `graphcheck::TestReferenceStorePassesTheSuite` | 사례 표에 여섯 줄(REQ-788, REQ-789) | 강함 |
| `graphcheck::TestSuiteCaseNamesAreFixed` | 고정한 이름 목록에 여섯 개 | 강함 |
| `pgstore::TestPostgresStorePassesTheSuite` | 사례 표에 여섯 줄 | 강함 |
| `pgstore::TestSuiteCaseNamesAreFixed` | 고정한 이름 목록에 여섯 개 | 강함 |
| `pgstore::TestV2StorePassesTheSuite` | 본문은 같음, 도는 사례가 여섯 늘었다 | 강함 |
| `filejournal::TestFileStorePassesTheSuite` | 본문은 같음, 도는 사례가 여섯 늘었다(두 설정 모두) | 강함 |

- REQ-788과 REQ-789의 예정 표시를 뗀다. 저장소 쪽(기록, 리스, KG와 버전의 해시, 세 저장소의 사례)은 이 단계가 하고, 실효 해시를 계산해 넘기는 쪽은 단계 5와 6이다.
- 남는 것: 적용기와 실행 서비스가 리스에 해시를 넣는 것(단계 6), 서버가 옮기기를 부르는 것(단계 5와 7), PostgreSQL의 물리 더하기와 KG 만들기의 검사(단계 3), 파일 저장소의 판 내리기 판정(단계 9).
