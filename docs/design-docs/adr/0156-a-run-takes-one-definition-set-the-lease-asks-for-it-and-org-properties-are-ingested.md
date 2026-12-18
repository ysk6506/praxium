---
title: ADR-0156 실행이 정의 세트 하나를 잡는다 — 리스의 실효 해시, KG를 실행의 세트로 가져오기, 만들 때의 기록 줄, 조직 속성으로 수집 — ADR-0142의 단계 6
kind: decision
status: active
enforced_by:
  - backend/internal/ingestsvc/rhs_set_test.go
  - backend/cmd/praxium/rhs_cli_test.go
  - backend/cmd/praxium/modelstart_test.go
  - backend/cmd/praxium/ingestimport_test.go
  - backend/internal/pgstore/rhs_made_test.go
  - backend/internal/pgingest/rhs_runset_test.go
  - backend/internal/ingest/rhs_codes_test.go
touches_protected:
  - harness/config/test-lock.json
  - AGENTS.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/adr/0139-command-line-ingestion-and-local-on-postgresql.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
  - docs/design-docs/adr/0152-the-definitions-a-server-holds-following-the-head-at-the-start-and-the-reads.md
updates_docs:
  - ARCHITECTURE.md
  - AGENTS.md
  - README.md
  - docs/guides/ingest-definitions.md
  - docs/design-docs/definitions-on-kg.md
  - docs/design-docs/ingestion-service.md
  - docs/guides/org-model.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0139"
    what: 결정 8의 조직 속성이 든 모델의 거절(걷는다)과 결정 10의 local이 표준 모델만 받는다는 것
  - adr: "0142"
    what: 결정 15의 부르는 곳(실행의 시작이 따라가기를 부른다)과 결정 17의 리스가 거절될 때(머리를 따라가지 않고 KG를 실행의 세트로 가져온다)
  - adr: "0152"
    what: 결정 3의 실행 서비스가 main을 서버가 든 해시로 만든다는 것(실행이 잡은 세트로 만들고 기록 줄을 함께 쓴다)
amends_tests:
  - go:backend/cmd/praxium::TestOrgPropertiesGoFromTheFileThroughIngestionToQueriesAndSurviveARestart
  - go:backend/cmd/praxium::TestARenamedOrgPropertyKeepsItsOldNameInMappingsAndADeprecatedOneIsRefused
  - go:backend/cmd/praxium::TestImpStoresTheDocumentsBesideTheOrgPropertiesAndAgainChangesNothing
  - go:backend/internal/ingestsvc::TestSvcAStartOnAModelWithOrgPropertiesIsRefusedBeforeMainIsMade
  - go:backend/internal/ingest::TestOsmAModelWithOrganizationPropertiesIsRefusedAsASetting
test_change_reason: ADR-0142 단계 6(REQ-795)이 PostgreSQL의 KG에 조직 속성이 든 정의 세트로 수집하게 해서, ADR-0139가 1차 클로즈드 베타 동안 넣은 조직 속성 모델의 거절이 없어졌다. 그때 약하게 한 세 테스트는 원래의 단언(조직 속성으로 수집되고 조회에 보인다)으로 되돌리고, 거절을 단언하던 두 테스트는 거절하는 함수와 코드가 없어져 지우며 새 테스트가 반대의 동작을 단언한다. 단언은 줄지 않았다.
decision_hash: 6a0ab48050fc7832
amended_by:
  - adr: "0162"
    what: 결정 4의 다른 세트의 실행을 확인하고 옮기는 일과 서버 시작이 실행을 보지 않는다는 것(한 트랜잭션과 KG의 정의 잠금, 시작도 본다)과 이어받은 실행이 연 세트를 남긴다는 것(이어받은 세트로 고친다)
  - adr: "0260"
    what: 결정 4의 KG를 옮기기 전에 보는 실행과 관문을 옛 세트에 먼저 주는 순서(확인을 기다리는 실행은 줄에 끼지 않는다)
---
# ADR-0156 실행이 정의 세트 하나를 잡는다

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트 `D-n`을 따라가게 하는 설계이고 열 단계로 구현한다. 이 결정은 단계 6이다: 실행 서비스가 서버가 든 묶음에서 읽고(결정 14), 실행을 열 때 KG가 쓰는 정의를 확인하고 옮기며, 리스 요청에 실효 해시를 싣고(결정 11, 17), 명령줄 수집을 새 흐름으로 옮기는 변경([ADR-0139](0139-command-line-ingestion-and-local-on-postgresql.md))이 넣은 조직 속성의 거절을 걷는다. 단계 5([ADR-0152](0152-the-definitions-a-server-holds-following-the-head-at-the-start-and-the-reads.md))가 넘긴 두 한계도 여기서 푼다.

이 변경 전의 코드는 이랬다.

- 서버의 실행은 시작할 때마다 정의 저장소의 머리를 따로 읽고 컴파일했다([ADR-0133](0133-server-reads-definitions-and-secrets-and-assembles-source-readers.md) 결정 3). 그래서 서버가 든 묶음과 실행이 읽는 세트가 다를 수 있었고, 실행이 가진 해시는 머리에 저장된 해시였다(ADR-0152 판단 9).
- 리스 요청은 정의 세트를 싣지 않았다(`graph.LeaseRequest.DefinitionSetHash`는 0, [ADR-0144](0144-record-of-the-definitions-a-kg-writes-with-and-the-lease-that-holds-them.md) 결정 3). 실행이 다른 세트를 쓰는 KG에 써도 저장소는 모델이 같으면 막지 않았다.
- 실행 서비스가 만든 KG에는 기록 줄(`kg_definition_event`)이 없어 세트 0으로 읽혔다. 그 사이에 더 앞 세트의 서버가 뜨면 자신을 앞으로 판정했다(ADR-0152 결과의 둘째 한계).
- 실행 서비스, `ingest run`, `local`은 조직 속성이 든 모델을 `ingest_model_not_standard`로 거절했다(ADR-0139 결정 8). 그때 잠긴 테스트 셋의 단언을 약하게 했다.

## 결정

1. **실행은 서버가 든 묶음 하나를 잡는다.** 실행을 열 때(이어받을 때와 소스 읽기도) 서버는 머리 따라가기를 한 번 부르고, 그 뒤 든 묶음을 잡는다. 계획, 레지스트리, 세트 번호, 실효 해시가 모두 그 묶음의 것이다. 정의 저장소를 읽고 소스와 매핑을 컴파일하는 곳은 묶음을 만드는 한 곳(따라가기의 (나))뿐이다. 따라가기는 한 번에 하나만 돌고 (가)에서 머리가 든 것과 같으면 끝나므로, 실행마다 하는 일은 이 변경 전에 실행마다 머리를 읽던 일과 같다. 그래서 REQ-709의 "서버를 다시 시작하지 않아도 다음 실행이 새 정의를 쓴다"가 그대로 선다. 실행이 부르는 따라가기는 도는 중의 따라가기(ADR-0152 결정 5의 둘째 경우)다: 조립이 실패하거나 어느 KG가 더하기가 아니면 든 것을 바꾸지 않고, 조립의 실패는 그 실행만 설정 실패(`config`)로 만든다. 주기와 반영 요청(단계 7)이 오면 실행이 부르는 일은 그대로 두어도 되고, 그때 다시 본다.
   - 명령줄 `ingest run`도 같은 길이다. 서버처럼 저장소를 든 것의 모델 제공자로 열고, 시작할 때 `-data-dir`의 정의(없으면 표준 모델과 `D-0`)를 따라간 뒤, 그 묶음으로 실행한다. `-data-dir`이면 두 문서를 저장한 뒤의 머리가 묶음이다. 두 파일만의 실행은 표준 모델의 계획과 `D-0`이다.
   - 실행이 잡은 세트를 말하는 쪽은 선택 포트 `ingestsvc.HeldSources`다(`DefinitionsOf`, `Bring`). 서버의 소스 키트와 명령줄이 구현한다. 구현하지 않은 소스(테스트의 가짜, 세트를 들지 않는 호출자)의 실행은 세트를 남기지 않고 리스에 해시를 싣지 않는다. 포트를 `Setup`이 아니라 `Sources`에 둔 것은 아래 "대안"에 적었다.

2. **리스 요청에 실효 해시를 싣는다.** 실행의 적용기는 `graph.Options.DefinitionSet`에 실행이 잡은 세트의 실효 해시를 받고, KG의 리스를 그 해시로 청한다. 그래서 KG가 다른 세트를 쓰는 동안 실행은 적용하지 못한다(ADR-0142 결정 11). 실행 하나의 쓰기는 모두 한 `D-n`의 것이다.

3. **KG를 실행의 세트로 가져온다.** 실행을 열기 전과 리스가 `graph_lease_definitions_differ`로 거절될 때 서비스는 KG를 실행의 세트로 가져오고, 거절된 리스는 한 번 더 청한다. 가져오기는 조립부의 일이고 따라가기의 옮기기(ADR-0152 결정 4의 (마))를 KG 하나에 쓴다: 저장소의 쓰기 판단이 `follow_pending`(서버가 앞)이면 먼저 그 KG의 물리 더하기(`ExtendStorageSchema`, 모양이 이미 모델을 가지면 아무것도 쓰지 않는다), 그 뒤 앞뒤를 보고 서버 자신의 이름으로 리스를 잠깐 잡아 옮긴다. 결과는 넷으로 나뉜다.

   | 가져오기의 결과 | 실행을 열 때 | 리스가 거절됐을 때 |
   |---|---|---|
   | 옮겼거나 이미 같음 | 연다 | 리스를 다시 청한다 |
   | 아직 옮기지 못함(`graph_lease_held`: 다른 쪽이 리스를 쥠. 열 때는 결정 4도) | 연다(리스가 가져온다) | 실행기의 리스 기다림 규칙대로 기다리고, 다 기다리면 남긴다(`kg_lease`) |
   | KG가 실행의 세트보다 앞(`ingest_kg_definitions_ahead`) | 시작을 거절한다(설정) | 실행을 `failed(config)`로 끝낸다 |
   | 가져올 수 없음(`ingest_kg_definitions_not_moved`: 모양과 모델이 충돌, 열 수 없는 KG) | 시작을 거절한다(설정) | 실행을 `failed(config)`로 끝낸다 |

   실행 기록의 문장은 코드마다 다음에 할 일을 말한다. 앞인 KG는 "서버가 정의의 머리를 들게 한 뒤(시작할 때 든다) 다시 실행하라"이고, 명령줄의 거절 문장은 그 정의의 폴더를 `-data-dir`로 주라고 말한다. 리스 거절이 그대로 남은 경우(`graph_lease_definitions_differ`, 가져온 사이에 다시 바뀜)도 설정 실패다.

4. **다른 세트의 실행이 끝나지 않은 KG는 옮기지 않는다.** 실행은 열 때 잡은 세트로 끝까지 간다(ADR-0142 결정 17). 그런데 실행은 적용할 때만 KG의 리스를 잡으므로, 수신과 계산 동안 KG의 리스는 비어 있다. 그 사이 다른 실행이나 따라가기가 KG를 옮기면 앞의 실행은 적용하지 못한다. 그래서 KG를 옮기기 전에 그 KG의 끝나지 않은 실행 가운데 다른 세트로 열린 것(세트를 남기지 않은 실행도 다른 것으로 센다)이 있는지 실행 기록에서 읽고, 있으면 옮기지 않는다(`follow_pending`). 실행을 열 때의 가져오기와, 실행 기록이 열린 뒤의 따라가기(서버의 실행이 부르는 것, 명령줄의 시작)가 이것을 본다. 서버가 시작할 때의 따라가기는 실행 기록을 열기 전이라 보지 않는다: 앞 서버가 남긴 실행은 이 서버가 그때 든 세트로 이어받고, 계획 묶음이 달라졌으면 `ingest_definitions_changed`로 끝난다(ADR-0129 D11, 그대로).
   - **실행들의 차례는 KG의 관문이 정한다.** 실행은 계산부터 정리까지 KG의 관문(한 KG에 일하는 실행 하나, ADR-0129)을 쥐고, KG의 리스는 관문을 쥔 동안에만 청한다. 실행 기록은 관문을 옛 세트의 실행에 먼저 준다: 세트를 남긴 실행은 그 KG의 끝나지 않은 실행 가운데 더 낮은 번호의 세트(또는 세트 없음)로 열린 것이 있으면, 관문이 잡힌 것처럼 수신에 머물러 기다린다(`ingest_kg_gate_taken`, 실행기의 관문 기다림 규칙 그대로). 세트를 남기지 않은 실행은 아무에게도 양보하지 않는다. 번호로 한쪽만 양보하므로 서로 기다리는 일이 없다.
   - 그래서 리스가 거절됐을 때의 가져오기는 다른 실행을 기다리지 않는다. 그 실행이 관문을 쥐었으므로 다른 실행은 이 실행보다 먼저 적용하지 않는다. 이 규칙이 없던 첫 구현은 새 세트의 실행이 관문을 쥔 채 옛 세트의 실행이 끝나기를 기다리고, 옛 세트의 실행은 관문을 기다려 둘 다 남았다(CI의 관문에서 테스트가 찾았다).

5. **실행 기록에 세트 번호와 실효 해시를 남긴다.** 실행 기록 옆 표 `sync_run_definitions`(마이그레이션 0014, 더하기만)에 실행마다 `D-n`과 실효 해시를 실행을 여는 트랜잭션에서 쓴다. 기존 표는 바꾸지 않는다. `sync_run.definition_set_hash`는 그대로 계획 묶음 해시(`flowplan.go`: 그 KG에 붙은 소스들의 계획과 모델)이고, 이어받은 실행을 견주는 값(ADR-0129 D11)과 소스의 표시(`applied_definition_set`, `set_changed`, ADR-0130)가 그것을 쓴다. 둘의 관계는 아래와 같다.

   | 값 | 무엇의 해시 | 어디에 | 누가 쓰나 |
   |---|---|---|---|
   | 실효 해시 | 정의 저장소의 세트 `D-n` 전체(이 빌드의 표준 모델이 기준) | KG의 기록, 버전, 리스 요청, `sync_run_definitions` | KG가 어느 세트로 쓰는지, 버전 ID |
   | 계획 묶음 해시 | 그 KG에 붙은 소스들의 계획과 모델 | `sync_run.definition_set_hash`, `source_state.applied_definition_set` | 이어받은 실행의 비교, 전체 계산의 표시 |

   그래서 다른 KG의 소스만 바뀐 세트는 실효 해시는 바뀌고 계획 묶음 해시는 그대로다(이어받은 실행은 끝나지 않고 새 세트로 간다). 서비스의 실행 읽기(`ingestsvc.Run.Definitions`)가 둘을 준다. REST의 실행 응답에는 아직 싣지 않는다(계약을 바꾸는 일은 실행 화면과 함께).

6. **KG를 만들 때 기록 줄을 쓴다**(설계 책임자의 결정 2). 저장소의 `CreateKG`가 KG를 만드는 첫 트랜잭션에서, 제공자가 준 모델의 세트 번호가 0이 아니면 기록 줄 하나(그 번호, 실효 해시, 모델 해시, `from_seq` 1, 세대 1, `follow`, 만든 시각)를 쓴다. 세트 0(표준 모델뿐)은 줄을 쓰지 않는다: 줄이 없는 KG는 "세트 0, 만들 때의 해시"이므로 같은 말이다(ADR-0144 결정 2). 그래서 적합성 사례(줄이 없는 KG로 시작한다)는 그대로다. 옛 KG(줄 없음)는 시작할 때 따라가기의 (마)가 줄을 쓰므로 그대로 둔다. 이제 실행이 만든 KG를 더 앞 세트의 서버가 열면 그 서버는 세트 번호로 자신을 뒤로 판정하고 KG를 되돌리지 않는다.

7. **조직 속성의 거절을 걷는다.** `core.ingest`의 `CodeModelNotStandard`와 `RequireStandardModel`을 지우고, 실행 서비스, `ingest run`, `local`(서버 계획의 `admit`)이 그것을 부르지 않는다. 조직 속성이 든 정의로 `main`을 처음 만들 수 있고(ADR-0134 결과의 한계가 풀린다), 매핑이 조직 속성에 넣은 값이 REST(`find` 필터, 객체 상세, 타입 응답)에 보인다. REST의 시작 거절은 `conflict.ingest_config_error`의 일반 갈래 그대로이고 이 코드가 더 나오지 않을 뿐이다(이 코드만을 위한 매핑은 없었다).

8. **같은 세트 번호에서 구조는 같고 해시만 다른 표준 모델의 판(ADR-0152 결과의 첫째 한계)은 풀지 않는다**(설계 책임자의 결정 4, 8-7~8-9에서 푼다). 이 변경이 그 길을 넓히지 않는지 봤다. 그런 판의 서버가 KG를 자신보다 뒤로 판정하는 곳은 저장소의 판단(`orderOf`) 하나이고 이 변경은 그것을 바꾸지 않는다. 바뀐 것은 그 판정이 드러나는 모양이다: 전에는 실행의 쓰기가 저장소의 어긋남(`pgstore_schema_mismatch`)으로 실패했고, 이제는 리스가 거절되고 가져오기가 `ingest_kg_definitions_ahead`로 실행을 끝낸다. 결정 6의 줄은 그 판정에 새 KG를 더하지 않는다(시작할 때의 따라가기가 쓰던 줄을 먼저 쓸 뿐이다).

## 이유

- **실행이 따라가기를 부르는 이유.** 실행이 든 묶음만 읽고 따라가기를 부르지 않으면, 주기(단계 7)가 오기 전까지 서버를 다시 시작해야 새 소스로 실행할 수 있다. 실행마다 머리를 따로 읽게 두면 서버가 든 모델과 실행의 모델이 달라져, 조직 속성을 더한 세트의 실행은 저장소의 판단에서 `server_behind`가 된다(저장소는 서버가 든 모델로 판단한다). 실행이 부르면 두 문제가 함께 풀리고 비용은 전과 같다.
- **리스가 거절될 때 머리를 따라가지 않고 KG를 가져오는 이유.** 실행은 열 때의 세트로 끝까지 간다. 머리를 따라가 서버가 새 세트를 들어도 그 실행의 리스는 여전히 옛 해시다. 도움이 되는 경우는 KG가 실행의 세트보다 뒤인 경우뿐이고(열 때 리스가 잡혀 있어 못 옮긴 경우), 그 경우에 필요한 것은 KG를 실행의 세트로 옮기는 일이다.
- **못 옮기면 기다리는 이유.** 다른 실행이 KG의 리스를 쥐었거나 (열 때) 다른 세트의 실행이 끝나지 않은 것은 잠깐의 일이다. 실패로 끝내면 사람이 다시 실행해야 하고, 실행기에는 이미 리스를 기다리는 규칙이 있다.
- **관문을 옛 세트에 먼저 주는 이유.** 관문은 이미 한 KG의 일을 한 줄로 세운다. 그 줄의 순서를 세트의 번호로 정하면, 열 때 잡은 세트로 끝까지 간다(ADR-0142 결정 17)는 약속을 시계와 상관없이 지킨다. 새 세트의 실행이 먼저 일하게 두면 옛 세트의 실행은 KG가 앞선 뒤에 적용하려다 실패하고, 어느 쪽이 먼저 관문에 닿는지는 시간이 정한다.
- **끝나지 않은 실행을 실행 기록에서 읽는 이유.** 실행이 수신과 계산 동안에도 KG의 리스를 쥐면 같은 KG의 다른 소스가 그동안 적용하지 못한다(ADR-0129가 리스를 적용 때만 잡게 한 이유). 실행 기록은 실행마다 세트를 남기므로 "다른 세트의 실행이 끝나지 않았다"를 그대로 읽을 수 있다.
- **실행 기록에 옆 표를 두는 이유.** 실행 기록의 기존 컬럼은 계획 묶음 해시이고 그 뜻에 기대는 곳(D11, 소스의 표시)이 있다. 뜻을 바꾸지 않고 더하기만 한다.

## 대안과 기각 사유

- **실행은 든 묶음만 읽고 따라가기는 부르지 않는다(지시서 초안).** 단계 7 전까지 REQ-709(다시 시작 없이 새 정의)가 깨지고, 그 잠긴 테스트를 약하게 해야 한다.
- **실행이 머리를 따로 읽어 자기 묶음을 만든다.** 조직 속성을 더한 세트의 실행은 서버가 든 모델과 달라 저장소가 쓰기를 `server_behind`로 거절한다.
- **리스가 거절되면 머리를 따라가고 한 번 다시 청한다(지시서 초안).** 결정 3의 이유. 실행의 세트가 뒤인 경우에는 다시 청해도 같은 거절이다.
- **못 옮기면 곧바로 `failed(config)`(지시서 초안).** 다른 소스의 실행이 적용하는 동안 시작한 실행이 모두 실패한다.
- **실행이 열 때부터 KG의 리스를 쥔다.** 같은 KG의 소스들이 수신과 계산을 나란히 하지 못하고, 긴 수신이 다른 소스의 적용을 막는다.
- **세트를 말하는 포트를 `Setup`에 둔다.** 뜻으로는 더 가깝다. 그러나 테스트가 그것을 만들려면 `Sources.Begin`을 새로 선언해야 하고, 같은 폴더의 잠긴 테스트가 이미 `Begin`이라는 메서드를 호출하고 선언해서 잠금 도구가 이름으로 이어 그 테스트들의 지문이 바뀐다. `Sources`에 두면 테스트는 기존 가짜를 품고 새 이름(`DefinitionsOf`, `Bring`)만 더한다.
- **KG를 만들 때 모든 KG에 줄을 쓴다.** 세트 0의 줄은 줄이 없는 것과 뜻이 같고, 적합성 사례(줄 없는 KG로 시작해 옮긴 줄이 첫 줄이다)를 바꿔야 한다.
- **조직 속성의 거절을 실행 서비스에만 걷는다.** 명령줄과 서버가 다르게 동작하고(ADR-0139의 이유), 같은 거절이 세 곳에 남는다.

## 결과

- 잠긴 테스트의 변경은 아래 표와 같다. ADR-0139가 약하게 한 셋은 원래의 단언으로 되돌렸고(새 흐름의 출력 이름으로), 거절을 단언하던 둘은 거절이 없어져 지우고 새 테스트가 반대의 동작을 단언한다.

| 테스트 | 무엇이 바뀌었나 | 성격 |
|---|---|---|
| `cmd/praxium::TestOrgPropertiesGoFromTheFileThroughIngestionToQueriesAndSurviveARestart` | ADR-0139 전의 단언으로 되돌림: 조직 속성으로 수집(`recompute objects=3`, 문제 없음), `local -store-dsn-file -data-dir`을 두 번 띄워 `find`의 속성 필터 다섯, 객체 상세, 타입 응답, 같은 파일의 두 번째 실행은 `diff rows=0`. 쓰던 도우미 `irpNotStandard`, `irpLocalOn`은 이 셋만 썼으므로 지웠다 | 강함(되돌림) |
| `cmd/praxium::TestARenamedOrgPropertyKeepsItsOldNameInMappingsAndADeprecatedOneIsRefused` | 옛 이름과 새 이름의 매핑이 모두 수집되고(종료 코드 0), 물러난 속성의 매핑은 정의 오류(그대로). `ingest run -data-dir`이 매핑을 폴더에 저장하므로(ADR-0139 결정 2) 수집은 폴더의 사본으로 하고, 그 사본에서는 저장된 매핑이 쓰는 속성을 물러나게 하는 `apply`가 같은 문장으로 거절됨을 더 단언한다 | 강함(되돌림) |
| `cmd/praxium::TestImpStoresTheDocumentsBesideTheOrgPropertiesAndAgainChangesNothing` | 폴더의 `ingest run`이 성공한다(`end=succeeded`). ADR-0139 전의 단언 | 강함(되돌림) |
| `ingestsvc::TestSvcAStartOnAModelWithOrgPropertiesIsRefusedBeforeMainIsMade` | 삭제. 같은 시작이 이제 `main`을 그 세트로 만들고 조직 속성의 값을 수집한다(`TestRhsAStartOnAModelWithOrgPropertiesMakesMainOfItsSetAndKeepsTheSet`) | 결정 |
| `ingest::TestOsmAModelWithOrganizationPropertiesIsRefusedAsASetting` | 삭제. 함수와 코드가 없어졌다 | 결정 |

- 새 테스트(PostgreSQL은 템플릿 데이터베이스): `ingest`의 `rhs_codes_test.go` 하나(세 코드의 갈래와 문장), `pgstore`의 `rhs_made_test.go` 하나(만들 때의 기록 줄, 앞 세트의 다른 모델은 `server_behind`, 세트 0은 줄 없음), `pgingest`의 `rhs_runset_test.go` 둘(옆 표의 컬럼, 쓰기와 읽기, 음수 거절, 실행과 함께 지워짐; 관문을 옛 세트에 먼저 줌), `ingestsvc`의 `rhs_set_test.go` 넷(조직 속성의 `main`과 기록 줄과 실행의 세트, 리스의 해시와 한 번의 가져오기, 시작 거절과 실행의 끝과 남김, 다른 세트의 실행이 끝나지 않은 KG와 실행 기록의 쪽), `cmd/praxium`의 `rhs_cli_test.go` 여섯(실행이 만든 KG를 앞 세트의 서버가 뒤로 판정, 매핑만 바뀐 세트는 물리 일 없이 줄 하나와 새 해시의 버전, 세트가 뒤인 명령줄 실행의 거절, 소스가 둘인 KG의 표시, PostgreSQL 저장소 위의 가져오기의 갈래: 물리 더하기 뒤의 옮기기, 다른 쪽이 리스를 쥔 KG, 다른 세트의 실행이 끝나지 않은 KG, 실행 기록을 읽지 못함, 모양이 충돌하는 KG, 없는 KG; 데이터베이스 없이: 명령줄이 따라간 세트를 들고 읽을 수 없는 폴더와 실행의 소스가 없는 머리를 거절함, 서버의 실행이 따라가기의 실패와 소스가 없는 머리를 설정 실패로 끝냄, 관문을 기다리는 실행과 실패한 실행의 문장).
- 결정 6의 줄은 실행 서비스가 `main`을 만든 직후의 가져오기(결정 3)도 같은 값으로 쓴다(줄이 없는 KG는 모델 해시가 "만들 때의 해시"로 읽혀 옮길 것으로 보인다). 그래서 명령줄의 테스트는 두 길 가운데 어느 하나로도 통과하고, 만드는 트랜잭션에서 쓰는 것은 저장소의 테스트(`rhs_made_test.go`)가 잠근다. 그 테스트는 줄을 쓰지 않게 바꾸면 실패하고, 다른 세트의 실행이 끝나지 않은 KG를 옮기지 않는 규칙(결정 4)을 걷으면 `ingestsvc`의 넷째 테스트가, 관문을 옛 세트에 먼저 주는 규칙을 걷으면 `pgingest`의 둘째 테스트가 실패함을 확인했다. `ingestsvc`의 넷째 테스트는 두 실행의 읽기를 모두 붙잡아 두고 옛 세트의 실행부터 놓으므로, 끼어드는 차례가 시간에 기대지 않는다.
- 예외 상황의 확인: 실행 도중 새 세트가 들어옴(앞 실행은 옛 세트로 끝나고 버전은 옛 해시, 다음 실행이 새 세트와 새 해시)은 서비스 수준에서 확인했다. 서버가 죽고 이어받는 실행의 `ingest_definitions_changed`는 기존 테스트 그대로다. 조직 속성의 값이 질의 스키마의 뷰(`"org.x"`)에 보이는 것은 끝에서 끝까지 확인하지 않았다: 질의 스키마의 컬럼은 저장소의 테스트(`qsc_query_test.go`)가, 값이 문서에 들어가는 것은 이 변경의 테스트가 확인한다.
- 명령줄 `ingest run`을 `-data-dir` 없이 KG에 할 때, 그 KG가 번호가 있는 세트를 쓰면(서버나 `-data-dir`의 실행이 옮긴 KG) 이제 시작이 거절된다. 전에는 모델이 같으면 두 파일의 정의로 그 KG에 썼다. 결정 2의 뜻(한 실행의 쓰기는 KG가 쓰는 세트의 것)대로이고 거절 문장이 `-data-dir`을 안내한다.
- 웹 화면은 새 코드를 `conflict.ingest_config_error`의 일반 문장(서버의 코드를 보인다)으로 보인다. 코드마다의 문장은 실행 화면을 손볼 때 더한다.
- **남는 한계.**
  - 서버가 시작할 때의 따라가기는 다른 프로세스(다른 서버, 명령줄)의 끝나지 않은 실행을 보지 않는다(결정 4). 여러 서버는 정의의 PostgreSQL 저장이 먼저다(ADR-0142 결정 26).
  - 실행의 세트를 읽는 일과 실행을 여는 일은 한 트랜잭션이 아니다. 그 사이에 다른 쪽이 KG를 옮기면 그 실행은 리스에서 `ingest_kg_definitions_ahead`로 끝난다(다시 실행하면 새 세트로 간다).
  - 도는 중의 따라가기에서 (다) 동안 저장소가 읽어 둔 KG의 접근이 따라가는 모델로 판단되는 일(ADR-0152 결과)은 그대로다. 이 변경으로 실행이 따라가기를 부르므로 그 경우(따라가기가 든 것을 바꾸지 못하고 끝남)가 도는 중에도 생길 수 있다. 단계 7에서 저장소가 읽어 둔 접근을 버리는 길과 함께 푼다.
