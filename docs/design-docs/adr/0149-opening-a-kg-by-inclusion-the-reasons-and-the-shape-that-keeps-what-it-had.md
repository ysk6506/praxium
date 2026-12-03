---
title: ADR-0149 포함으로 여는 KG, 어긋남의 이유, 물러나도 남는 모양 — PostgreSQL 저장소의 단계 4
kind: decision
status: active
enforced_by:
  - backend/internal/pgschema/cover_test.go
  - backend/internal/pgstore/oia_open_test.go
  - backend/internal/pgstore/schema_startup_test.go
  - backend/cmd/praxium/oia_rest_test.go
touches_protected:
  - harness/config/test-lock.json
  - harness/config/coverage-floor.json
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
updates_docs:
  - docs/design-docs/definitions-on-kg.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0142"
    what: 결정 9의 읽기 조건(이 빌드의 생성기, 충돌이 없으면 열림)과 결정 24의 이유(generator_behind를 더함)
amends_tests:
  - go:backend/internal/pgstore::TestSchemaStartupLeavesAKGThatDiffersInMoreThanTheGeneratorRefused
  - go:backend/internal/pgstore::TestV2wAWriteIsRefusedWhenTheSchemaWasMadeFromAnotherModel
  - go:backend/internal/pgstore::TestV2eAServerThatHoldsAnotherModelRefusesTheKG
  - go:backend/internal/pgstore::TestPxtTheAccessAServerKeepsOfAKGFollowsTheRecordOfItsShape
  - go:backend/internal/pgstore::TestPxtAnExtensionOfAClosedKGOrOfAModelThatIsNotAnAdditionChangesNothing
test_change_reason: ADR-0142 결정 8·9·10·12와 REQ-791·792가 KG를 같음이 아니라 포함으로 열고, 검색 집합만으로는 닫지 않으며, 물리 더하기가 모양을 줄이지 않고, 쓰는 정의를 물리 더하기 뒤에 옮기라고 요구한다. 그래서 해시나 검색 집합만 바꿔 어긋남을 만든 사례는 매니페스트가 정말 다르거나 충돌하는 사례로 바꿔 같은 단언을 지키고, 더한 뒤 쓰는 사례에는 옮기는 걸음과 그 전의 거절을 더하며, 표준 모델로 돌아가는 사례는 더하기가 된 동작을 단언한다. 단언의 수는 줄지 않았다.
decision_hash: e334b981a2b3d318
amended_by:
  - adr: "0164"
    what: 결정 4의 번호가 같을 때의 앞뒤(레코드의 모델 해시로 가리는 일은 표준 모델이 같거나 모를 때만)
---
# ADR-0149 포함으로 여는 KG, 어긋남의 이유, 물러나도 남는 모양

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트 `D-n`을 따라가게 하는 설계이고 열 단계로 구현한다. 이 결정은 단계 4다: KG를 여는 조건(결정 9), 앞뒤 판정(결정 12), 어긋남의 이유(결정 24), 서버가 시작할 때 모델 차이를 따라가는 일. 단계 3([ADR-0145](0145-physical-addition-the-check-of-making-a-kg-the-value-gate-and-the-access-cache.md))이 넘긴 두 가지도 여기서 정한다: (가) 새 모델에서 빠진 속성 때문에 물리 더하기가 `pgschema_not_additive`로 멈추는 것, (나) 물리 더하기가 새 모델의 검색 집합에 없는 인덱스를 지우는 것.

시작할 때의 코드는 이랬다.

- 읽기와 쓰기의 입구 9곳이 같은 판단(`CheckSchemaMatch`)을 썼다. 생성기 버전과 세 해시(모델, 번호 매김, 검색 집합)가 서버의 것과 모두 같아야 열렸다. 검색 집합만 달라도 KG가 닫혔다.
- 오류는 `pgstore_schema_mismatch` 하나이고 무엇이 다른지만 말했다.
- 저장소는 목록 행의 해시(만들 때의 값)로 모델을 찾았다.
- 서버 시작의 맞추기는 생성기 차이만 따라갔고, 모델·번호 매김·검색 집합이 다른 KG는 거절한 채 두었다.

## 결정

1. **포함 판정은 `pgschema`의 순수 함수다.** `Relate(모양, 계획)`이 다섯 관계(같음, 모양이 더 많음, 모델이 더 많음, 서로 다른 것을 가짐, 충돌)를 주고, `Covers(have, want)`는 `have`가 `want`를 포함하는지(`Diff(want, have)`가 더하기라는 것에서 생성기와 검색 집합을 뺀 것), `Keeping(모양, 계획)`은 계획에 모양에만 있는 것을 남긴 계획, `ManifestOf`는 모델의 계획의 매니페스트(문장 없이)다. 비교하는 것은 **값이 놓이는 자리**뿐이다: 타입, 속성 번호와 값 종류와 자리(문서, 변동 값의 표), 모든 타입의 변동 속성. 충돌은 같은 번호의 속성이 다른 값 종류나 다른 자리인 것과 모든 타입의 변동 속성이 다른 것이다. 검색 집합, 통계 객체의 묶음, 생성기 버전, KG 번호, 해시는 세지 않는다. 속성 번호는 원장이 내려가지 않아 다시 쓰이지 않으므로(ADR-0142 이유) 번호가 같으면 같은 속성이다.

2. **읽기는 이 빌드의 생성기이고 충돌이 없으면 연다.** 어느 쪽이 더 많이 가져도 된다. 서버가 모르는 속성 번호의 값은 읽기가 건너뛰고(ADR-0053 결정 6, REST의 `query get` 한 건과 질의 엔진의 `get`으로 확인했다), 모양에 자리가 없는 서버의 속성은 값이 없다. 저장소의 읽기는 모델이 아니라 매니페스트와 행의 타입 번호로 표를 고르므로(값의 표는 매니페스트에서, 객체의 표는 등록 표의 타입 번호에서) 모양에 없는 표를 찾지 않는다.
   - **"서로 다른 것을 가짐"도 연다.** ADR-0142 결정 9는 "한쪽이 다른 쪽을 포함하면"이라고 적었다. 그런데 (가)의 결정으로 모양이 빠진 속성을 남기면, 리버트 뒤에 새 속성을 더한 모델은 모양과 서로 다른 것을 갖는다. 이것은 충돌이 아니고 다음 물리 더하기("모양 ∪ 새 모델")가 풀 상태다. 읽기는 위의 이유로 안전하다. 그래서 읽기의 조건은 "충돌이 없음"이고, 결정 9를 이만큼 고친다.
   - **옛 생성기의 모양은 읽지 않는다.** 결정 9의 "서버가 아는 생성기"를 "이 빌드의 생성기"로 읽는다. 이 빌드의 읽기는 자기 생성기의 표만 읽는다: 생성기 5는 변동 값을 `prov`에서 컬럼으로 옮겼고([ADR-0101](0101-storage-shape-for-queries-value-column-name-indexes-utc-times-generator-5.md)), 그 앞의 모양을 이 빌드로 읽으면 값이 조용히 빠진다. 옛 생성기의 KG는 서버가 시작할 때 맞추고, 그 전에는 이유 `generator_behind`로 거절한다.

3. **쓰기는 셋을 본다.** (1) 읽기의 조건, (2) 물리 모양이 쓰는 쪽의 모델을 포함함(아니면 `follow_pending`: 물리 더하기가 아직이다), (3) 쓰는 쪽의 모델이 KG가 쓰는 정의의 모델과 같음(아니면 앞뒤 판정으로 `follow_pending` 또는 `server_behind`). 정의 세트(실효 해시)의 같음은 리스가 본다([ADR-0144](0144-record-of-the-definitions-a-kg-writes-with-and-the-lease-that-holds-them.md), 실행 서비스가 해시를 넘기는 것은 단계 6). 저장소는 모양과 모델만 본다. 그래서 매핑만 다른 세트는 저장소에서는 열리고 리스에서 갈린다.
   - KG가 쓰는 정의는 `kg_definition_event`의 마지막 줄이고 없으면 목록 행의 해시(세트 0)다. 줄이 없는 KG의 모델은, 제공자가 그 해시로 준 모델이 그 세트의 것이면(`SchemaModel.DefinitionSet`) 그 레지스트리의 해시이고, 아니면 그 해시 자체다(ADR-0144의 관례: 항목이 없는 세트는 레지스트리의 해시). KG는 그 세트의 모델로만 만들어지므로(ADR-0145 결정 4) 조직 속성이 든 세트로 만든 KG도 바로 쓰인다.
   - 쓰기는 이미 머리를 잠근 트랜잭션에서 레코드의 해시를 다시 읽는다(ADR-0145 결정 6, `generatorStill`). 같은 문장에서 KG가 쓰는 정의의 마지막 줄도 읽고, 읽어 둔 것과 다르면 접근을 버리고 지금의 레코드와 정의로 판단한다. 이 함수의 역할은 그대로이고 판단만 쓰기의 판단으로 바꿨다.
   - 접근은 읽기가 열리면 캐시에 둔다. 쓰기가 캐시의 판단에 거절되면 레코드와 정의를 한 번 다시 읽고 판단한다(다른 서버가 더하거나 옮겼을 수 있다).

4. **앞뒤 판정(결정 12).** 모델이 같으면 같다. 아니면 세트 번호로 정한다(`SchemaModel.DefinitionSetNo`를 더했다. 단계 5가 채운다). 번호가 같으면(프로그램의 판만 다르면) 모델의 포함 관계로 정하는데, KG가 쓰는 모델은 해시만 알므로 서버 모델의 계획을 물리 모양과 견준다(모양은 KG가 쓰는 모델을 포함한다).
   - 계획에 모양에 없는 것이 있으면(모델이 더 많음, 서로 다른 것을 가짐) 서버가 앞이다. 표준 모델은 판 사이에서 더하기만 하기 때문이다(결정 22).
   - 모양이 계획을 다 가지면, 레코드의 모델 해시가 서버의 것일 때만 앞이고 아니면 뒤다. 물리 더하기는 뒤인 서버가 하지 않으므로(결정 7) 레코드의 해시는 "모양이 마지막으로 더해진 모델"이고, 앞으로 가는 서버의 것이다.
   - 한계: 같은 세트 번호에서 이름이나 설명만 바꾼 표준 모델(구조가 같고 해시만 다름)은 아직 더하지 않은 새 판이 "뒤"로 판정된다. 서버 시작의 물리 더하기도 하지 않고 쓰기는 `server_behind`다. 그런 판은 결정 22의 잠긴 테스트와 표준 모델의 해시를 잠그는 테스트가 결정 기록을 요구하므로 몰래 들어오지 않는다. 판 올림을 세트로 적는 일(ADR-0142 결정 2의 `origin: bootstrap`)이 오면 번호로 정해진다.

5. **이유는 다섯이다.** 코드는 `pgstore_schema_mismatch` 그대로이고, 오류의 형(`MismatchError`)이 이유를 싣고 `MismatchReason(err)`가 읽는다(`definitions.LimitError`, `StaleError`와 같은 방식). 메시지는 다음에 할 일을 말한다.

   | 이유 | 언제 | 읽기 | 메시지가 말하는 다음 일 |
   |---|---|---|---|
   | `generator_ahead` | 더 새 판이 만든 모양 | 거절 | 그 판 이상의 빌드를 쓴다 |
   | `generator_behind` | 옛 판이 만든 모양(이 결정이 더함) | 거절 | 이 빌드의 서버가 시작할 때 맞춘다. 남았으면 시작 로그의 이유를 본다 |
   | `not_additive` | 모양과 모델이 충돌 | 거절 | 맞는 모델을 들거나 KG를 다시 만든다 |
   | `follow_pending` | 모양에 서버 모델의 자리가 아직 없음, 또는 KG가 옛 정의로 씀 | 열림 | 서버가 따라가며 더하고 리스가 비면 옮긴다 |
   | `server_behind` | KG가 서버보다 앞인 정의로 씀 | 열림 | 이 서버는 그 정의를 들 때까지 쓰지 않는다 |

   `CheckSchemaMatch`(생성기와 세 해시가 모두 같음)는 "바로 그 모델"이 필요한 일에 남는다: 다시 만들기, 통계 객체 만들기, 질의 스키마를 그 모델의 계획으로 다시 만드는 일, 할 일이 없는 맞추기. 이 거절은 이유를 싣지 않는다. REST의 `params.reason`은 저장소의 오류가 REST 문제 코드로 가는 길(지금은 `server.internal`)과 함께 단계 5에서 잇는다.

6. **저장소는 KG가 쓰는 정의의 해시로 모델을 찾는다.** 단계 3이 남긴 물음의 답이다. 목록 행의 해시는 만들 때의 값이라 정의를 옮긴 뒤에는 틀리고, 레코드의 해시는 레지스트리의 해시(세트의 실효 해시가 아님)이며 (가) 뒤의 모양은 어느 모델의 계획도 아니다. 제공자는 "정의 세트의 해시로 모델을 준다"(결정 14의 최종 모양: KG별 기록, 해시로 모델 찾기)이므로 찾는 키는 KG가 쓰는 세트다. 지금의 제공자(표준 모델, 테스트의 제공자)는 해시와 상관없이 든 모델을 주므로 동작은 그대로이고, 제공자를 서버가 든 묶음으로 바꾸는 일은 단계 5다.

7. **물러나도 남는다(단계 3의 (가)).** 물리 더하기(`ExtendStorageSchema`)는 계획을 `Keeping(모양, 새 모델의 계획)`으로 바꿔 `Diff`한다. 모양에만 있는 타입, 속성(문서와 변동 값), 검색 집합의 항목이 남는다. 그래서 조직 속성을 지운 세트나 리버트한 세트를 따라가도 멈추지 않고, 남은 칸의 값도 남는다. 레코드의 해시는 새 모델의 것이 된다(모양이 마지막으로 더해진 모델). 질의 스키마는 새 모델의 계획으로 만든다(빠진 속성은 타입 뷰에 없다). 남은 칸에는 쓰기에서 값이 들어오지 않고(쓰는 정의에 없다), 읽기에서 그 값을 어떻게 보일지는 폐기된 속성의 보임(단계 8)이 정한다. **`pgschema.Diff`는 바꾸지 않았다**: 생성기 맞추기(`AdjustStorageSchema`)의 동작과 `Diff`의 잠긴 테스트가 그대로이고, "모양을 포함하는 계획"은 물리 더하기의 경로 한 곳에서만 만든다.

8. **검색 인덱스는 값을 바꾸지 않는다(단계 3의 (나)).** 포함 판정이 검색 집합을 세지 않으므로 인덱스가 더 많거나 적어도 읽기와 쓰기가 열린다. 물리 더하기는 `Keeping`이 모양의 검색 항목을 남기므로 인덱스를 지우지 않는다. 새 모델의 검색 집합에 있는 인덱스는 더한다. 생성기 맞추기는 그대로다(모델이 같을 때만 부르므로 지우는 인덱스가 없다).

9. **뒤인 서버는 더하지 않는다.** 물리 더하기의 첫 트랜잭션이 스키마 작업의 잠금 아래에서 KG가 쓰는 정의를 읽고 앞뒤를 판정해, 뒤이면 `server_behind`로 거절하고 아무것도 바꾸지 않는다. 뒤인 서버가 더하면 모양은 그대로여도 레코드의 해시와 질의 스키마가 옛 모델로 바뀌어 앞뒤 판정이 뒤집힌다. 질의 스키마를 다시 만드는 시작의 일(`remakeQuery`)은 레코드가 서버의 모델일 때만 하므로 뒤인 서버는 하지 않는다.

10. **쓰는 정의는 모양이 그 모델을 포함할 때만 옮긴다.** ADR-0145 결정 7이 넘긴 검사다. `AdoptDefinitions`는 제공자가 요청한 세트로 준 모델의 레지스트리 해시가 요청의 모델 해시와 같으면(서버가 그 모델을 알면) 모양이 그 계획을 포함하는지 보고, 아니면 `follow_pending`으로 거절한다(물리 더하기가 먼저다, 결정 10). 서버가 모르는 모델로의 옮기기는 판단하지 않는다(적합성 사례가 지어낸 모델 해시로 옮기는 것도 그대로 된다). 옮긴 뒤에는 그 KG의 접근을 버린다.

11. **서버 시작(REQ-685).** `AdjustOldSchemas`는 레코드의 세 해시가 서버 모델의 것과 같으면 전과 같다(생성기 맞추기, 또는 질의 스키마만 다시 만들기). 다르면 물리 더하기를 부른다: 생성기의 단계도 함께 하고, 모양은 줄지 않으며, 뒤인 서버는 결정 9로 거절된다. 결과는 맞춤, 또는 이유와 함께 둠(`not_additive`, 다른 실행이 짓는 중, `server_behind`, 복원 중)이다. 로그 문구는 "이 빌드와 든 모델로 맞췄다", "그대로 두었다(이유)"로 고쳤다.

12. **잠긴 테스트.** 먼저 고치지 않은 테스트를 전부 돌려 실제로 결과가 달라진 것만 골랐다(`pgstore` 전체에서 다섯, 지문 검사도 이 다섯만 바뀌었다). `CodeSchemaMismatch`를 단언하는 나머지(`schema_values_test.go`, `schema_exec_test.go`, `ingest_tables_test.go`, `kgmake_test.go`, `kgmake_query_test.go`, `qsc_gaps_test.go`)는 생성기 차이이거나 "바로 그 모델"의 검사(`CheckStorageSchema`, `FinishStorageStats`)라 그대로 통과한다. 해시 글자나 검색 집합만 바꿔 어긋남을 만든 사례는 매니페스트가 정말 다른 사례로 바꿔 단언을 지켰다.

   | 테스트 | 옛 기대 | 새 기대 | 성격 |
   |---|---|---|---|
   | `pgstore::TestSchemaStartupLeavesAKGThatDiffersInMoreThanTheGeneratorRefused` | 사례 "the model differs"(레코드의 해시만 `other`): 맞추지 않고 이유와 함께 둠, 생성기 2 그대로, 표를 만들지 않음, 거절 | 그 사례를 "모델이 정말 다르고(모양에 서버가 모르는 속성) KG가 더 새 정의(D-1)로 씀"으로 바꿈: 같은 네 단언(두고 이유, 생성기 2, 표 없음, 거절). 해시만 다른 KG는 이제 차이가 없어 맞춰지므로(결정 11) 그 사례는 단언을 지킬 수 없다 | 같음 |
   | `pgstore::TestV2wAWriteIsRefusedWhenTheSchemaWasMadeFromAnotherModel` | 검색 집합만 다른 모델의 서버: 쓰기 넷과 읽기 넷이 모두 `pgstore_schema_mismatch` | 표준 속성의 값 종류가 다른(충돌하는) 모델의 서버: 같은 여덟이 모두 `pgstore_schema_mismatch`. 검색 집합만으로는 KG가 닫히지 않는다(결정 8) | 같음 |
   | `pgstore::TestV2eAServerThatHoldsAnotherModelRefusesTheKG` | 검색 집합만 다른 모델: 스냅숏이 거절됨, 없는 KG는 `graph_kg_not_found` | 충돌하는 모델: 같은 두 단언 | 같음 |
   | `pgstore::TestPxtTheAccessAServerKeepsOfAKGFollowsTheRecordOfItsShape` | 더한 서버가 더한 뒤 곧바로 새 속성의 값을 씀 | 더한 뒤 쓰는 정의를 옮기기 전의 쓰기가 거절됨을 더하고, 옮긴 뒤 씀(결정 10의 두 걸음). 나머지 단언(옛 레코드를 가진 서버가 두 번 거절되고 쓰지 않음, 앞선 서버가 더한 뒤 씀, 값이 둘)은 그대로 | 강함 |
   | `pgstore::TestPxtAnExtensionOfAClosedKGOrOfAModelThatIsNotAnAdditionChangesNothing` | "표준 모델로 돌아감"과 "다른 값 종류"가 `pgschema_not_additive`이고 아무것도 바꾸지 않음 | "다른 값 종류"는 그대로, "표준 속성의 다른 값 종류"를 더해 더하기가 아닌 사례가 둘. "표준 모델로 돌아감"은 결정 7로 더하기가 되어: 표가 바뀌지 않고, 모양이 조직 속성의 자리를 가지며, 레코드가 표준 모델의 해시를 가짐 | 결정 |

## 이유

- **값의 자리만 비교하는 것이 결정 9의 뜻이다.** 여는 조건은 "읽고 쓰는 값이 틀리지 않는가"이고, 그것은 속성이 어디에 어떤 값 종류로 놓이는가로 정해진다. 해시는 이름과 설명과 인덱스까지 담아서, 같음을 요구하면 값과 상관없는 차이로 KG가 닫힌다.
- **쓰기에서 모델의 같음을 저장소가 보는 이유.** 리스가 실효 해시를 갖는 것은 단계 6이고 그 전에는 쓰기를 지키는 것이 저장소의 판단뿐이다. 모델이 다른 서버가 쓰면 버전이 KG가 쓰는 정의의 해시로 확정되는데 값은 다른 모델의 것이 된다(결정 9의 기각한 대안 "포함하면 쓰기도 연다"). 모델의 같음은 실효 해시의 같음에 들어 있으므로 단계 6 뒤에는 리스와 겹치지만 어긋나지 않는다.
- **레코드의 해시를 "마지막으로 더해진 모델"로 쓰는 이유.** 같은 세트 번호에서 KG가 쓰는 모델의 매니페스트는 저장되어 있지 않다. 레코드는 앞으로 가는 서버만 바꾸므로(결정 9) 그 해시가 순서를 말한다. 새 표나 칸을 더하지 않으므로 생성기 버전과 마이그레이션이 그대로다.
- **"모양 ∪ 새 모델"을 물리 더하기에서만 만드는 이유.** `Diff`는 두 매니페스트의 순수한 차이이고 생성기 맞추기와 질의 스키마의 표시가 그것에 기댄다. 남겨 두는 규칙은 따라가기의 것이다(ADR-0142 결정 8).

## 대안과 기각 사유

- **`Diff`가 빠진 속성을 더하기로 본다.** `Diff`의 잠긴 테스트("a document attr gone", "a type is gone")가 바뀌고, 생성기 맞추기와 KG 만들기의 같은 모델 검사가 빠진 것을 놓친다.
- **읽기도 "한쪽이 다른 쪽을 포함"만 연다(결정 9의 글자).** 리버트 뒤에 새 속성을 더한 서버가 물리 더하기를 하기 전까지 읽기가 `not_additive`(틀린 이유)로 닫힌다. 읽기는 충돌만 아니면 안전하다.
- **옛 생성기의 모양도 읽는다(결정 9의 "서버가 아는 것"을 넓게 읽음).** 생성기 5 앞의 모양은 변동 값이 다른 자리에 있어 읽기가 값을 조용히 빠뜨린다(완전하지 않은데 완전).
- **옛 생성기를 `follow_pending`이나 `not_additive`로 말한다.** 앞은 "리스가 비면 된다"는 뜻이라 다음 일이 틀리고, 뒤는 더하기로 맞출 수 있는 경우가 대부분이라 틀리다.
- **쓰기는 모양만 본다(정의의 같음은 리스에 위임).** 단계 6 전에는 아무도 정의를 보지 않아, 판을 내린 서버가 새 정의의 KG에 옛 모델로 쓴다. 단계 3의 잠긴 테스트(`TestPxtTheAccessAServerKeepsOfAKGFollowsTheRecordOfItsShape`)의 "옛 레코드를 가진 서버는 쓰지 않는다"도 거짓이 된다.
- **쓰기에서 실효 해시까지 같음을 본다.** 적합성 사례가 지어낸 세트 해시와 같은 모델로 옮긴 뒤 쓰므로 사례가 실패한다. 세트의 같음은 리스의 것이다(ADR-0144).
- **같은 번호에서 구조가 같고 해시만 다르면 앞으로 본다.** 두 판의 서버가 함께 돌면 서로 레코드를 바꿔 끌어당긴다(결정 12가 막으려는 것). 못 정할 때는 옮기지 않는 쪽을 골랐다.
- **REST의 `params.reason`을 이 변경에서 잇는다.** 저장소의 오류를 REST 문제 코드로 바꾸는 표에 이 코드가 없고(지금은 `server.internal`), 계약의 문제 코드를 더하는 일이 된다. 서버가 든 묶음과 읽기 쪽을 잇는 단계 5에서 함께 한다.

## 결과

- REQ-791·792의 예정 표시를 떼고 동작을 적는다(이유 다섯, 검색 집합, 모양이 줄지 않음). REQ-685의 본문을 새 동작으로 고친다.
- [KG가 정의 세트를 따라간다](../definitions-on-kg.md)의 5.2·5.3·5.5절과 구현 단계 4, [지금의 순서](../../exec-plans/active/plan.md)의 8-4를 고친다.
- 덮임: `pgschema` 95.3%(하한 94.5 → 95.0, `floor(95.3×2)/2`), `pgstore` 92.6%(하한 92.5 그대로).
- 남는 것: 단계 5(서버가 든 묶음과 제공자, 세트 번호를 `SchemaModel`에 채움, 따라가기가 물리 더하기와 옮기기를 부름, REST의 이유), 단계 6(리스의 실효 해시), 단계 8(남은 칸의 값의 보임).
