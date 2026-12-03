---
title: ADR-0162 다시 시작 없는 반영 — 머리의 변경 표시, 주기, 반영 요청, 상태, 실행이 잡은 묶음, 옮기기와 실행 열기의 잠금 — ADR-0142의 단계 7
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/rld_follow_test.go
  - backend/cmd/praxium/rld_pg_test.go
  - backend/cmd/praxium/rld_cli_test.go
  - backend/internal/httpapi/rld_definitions_test.go
  - backend/internal/contract/rld_contract_test.go
  - backend/internal/definitions/rld_mark_test.go
  - backend/internal/definitionsfile/rld_mark_test.go
  - backend/internal/pgstore/rld_forget_test.go
  - backend/internal/pgingest/rld_moves_test.go
  - backend/internal/pgschema/rld_lock_test.go
  - backend/internal/ingestsvc/rld_takeover_test.go
touches_protected:
  - harness/config/test-lock.json
  - harness/config/coverage-floor.json
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
  - docs/design-docs/adr/0152-the-definitions-a-server-holds-following-the-head-at-the-start-and-the-reads.md
  - docs/design-docs/adr/0156-a-run-takes-one-definition-set-the-lease-asks-for-it-and-org-properties-are-ingested.md
updates_docs:
  - ARCHITECTURE.md
  - docs/design-docs/definitions-on-kg.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/guides/org-model.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-operations.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0142"
    what: 결정 15의 겹친 요청은 앞의 결과를 받는다는 것(실행의 시작과 반영 요청은 도는 것이 끝난 뒤의 따라가기를 받는다)과 결정 16의 표시가 같으면 열지 않는다는 것(60번에 한 번은 연다)
  - adr: "0152"
    what: 결정 3의 제공자가 어떤 해시에도 든 묶음의 모델을 준다는 것(끝나지 않은 실행이 잡은 세트의 해시에는 그 세트의 모델)과 결정 4의 (가)를 세트를 읽은 뒤에 견준다는 것(변경 표시를 먼저 읽는다)
  - adr: "0156"
    what: 결정 4의 다른 세트의 실행을 확인하고 옮기는 일과 서버 시작이 실행을 보지 않는다는 것(한 트랜잭션과 KG의 정의 잠금, 시작도 본다)과 이어받은 실행이 연 세트를 남긴다는 것(이어받은 세트로 고친다)
amends_tests:
  - go:backend/internal/httpapi::TestEveryAnswerFitsTheContract
  - go:backend/internal/httpapi::TestFiltersSelectWhatTheModelHolds
  - go:backend/internal/httpapi::TestProblemsKeepTheirShapeAndCatalogue
  - go:backend/internal/httpapi::TestEveryOperationAsksForTheRoleItDeclares
  - go:backend/internal/httpapi::TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer
  - go:backend/cmd/praxium::TestRvtDefinitionsHistoryAndTheCommandLines
test_change_reason: ADR-0142 단계 7(REQ-796·797)이 계약에 경로 둘(GET /v1/definitions-status, POST /v1/definitions:reload)을 더해서, 계약의 모든 연산을 표본 요청으로 부르는 표(samples_test.go의 requestSamples)에 반영 요청의 기대 상태(뷰어는 403) 한 줄을 더했다. 그 표를 이름으로 따라가는 잠긴 테스트 다섯의 지문이 바뀌었을 뿐 단언은 그대로이고 줄지 않았다. 또 단계 8(ADR-0163)의 TestRvtDefinitionsHistoryAndTheCommandLines는 `definitions` 뒤의 없는 명령의 예로 `status`를 썼는데, 이 단계에서 `definitions status`가 생겨 그 예를 `nope`로 바꿨다. 같은 단언(종료 코드 2와 사용법 줄)이 그대로 있고 `definitions status`의 명령줄은 rld_cli_test.go가 단언한다.
decision_hash: 919412c95a48985b
---
# ADR-0162 다시 시작 없는 반영

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트 `D-n`을 따라가게 하는 설계이고 열 단계로 구현한다. 이 결정은 단계 7이다: 주기와 반영 요청(결정 15), 머리의 변경 표시(결정 16), `definitions status`와 헬스 상태, `model apply`의 `--endpoint`(결정 18). 제품 책임자의 요구는 "정의 변경은 서버를 다시 시작하지 않고 반영된다"이다.

설계 책임자는 이 단계에 셋을 더 맡겼다.

- **도는 중의 따라가기를 완성한다.** 단계 6([ADR-0156](0156-a-run-takes-one-definition-set-the-lease-asks-for-it-and-org-properties-are-ingested.md))부터 실행이 시작할 때 따라가기를 부르므로 도는 중에도 든 묶음이 바뀐다. 든 묶음이 바뀌면 저장소가 읽어 둔 KG의 접근을 버려 다음 요청과 다음 실행이 새 판정을 받게 하고, 도는 실행은 잡은 묶음으로 끝까지 간다.
- **경합을 닫는다.** ADR-0156 결정 4가 남긴 두 틈: (가) 다른 세트의 실행이 끝나지 않았는지의 확인과 옮기기가 한 트랜잭션이 아니다 (나) 서버가 시작할 때의 따라가기는 다른 프로세스의 실행을 보지 않는다.
- 단계 6이 `server_behind`로 거절된 쓰기에서 따라가기를 이미 하면 중복 없이 확인만 한다.

이 변경 전의 코드는 이랬다.

- 따라가기는 서버 시작과 실행의 시작에서만 불렸고, 부를 때마다 정의 파일을 통째로 열었다(항목 5,000개면 이 기계에서 약 110밀리초, 결과의 측정).
- 겹친 호출은 앞의 결과를 받았다. 그래서 주기가 생기면, 머리를 이미 읽은 주기의 따라가기에 방금 `ingest import`한 실행의 시작이 붙어 옛 세트를 받을 수 있다.
- 저장소의 모델 제공자는 어떤 해시에도 든 묶음의 모델을 줬다([ADR-0152](0152-the-definitions-a-server-holds-following-the-head-at-the-start-and-the-reads.md) 결정 3). 저장소는 KG의 쓰기를 그 모델로 판정하므로, 모델이 바뀐 세트를 든 뒤 옛 세트의 실행이 쓰면 `follow_pending`으로 거절됐다. 지금까지는 저장소가 읽어 둔 접근(옛 판정)이 캐시에 남아 있는 동안만 우연히 통과했고, 물리 더하기가 접근을 버리면 실패했다(테스트로 확인했다).
- 물리 더하기((다)) 동안 제공자는 따라가는 묶음을 주지만, 캐시에 남은 접근은 옛 모델의 판정이라 도는 중의 따라가기가 그 KG를 더하지 않고 넘어갈 수 있었다.

## 결정

1. **머리의 변경 표시(ADR-0142 결정 16).** 정의 저장소의 선택 포트 `definitions.HeadMarker`(`HeadMark(ctx) (string, error)`)를 둔다. 표시는 머리가 같은 동안 같고, 머리를 옮기는 쓰기는 반드시 표시를 바꾼다(머리를 옮기지 않는 쓰기도 바꿀 수 있다). 메모리 어댑터는 머리 번호(`D-n`)다. 파일 어댑터는 파일을 열지 않고 `Disk.Mark`(새 메서드)로 읽는 파일의 크기, 수정 시각(나노초), 식별 번호(유닉스는 장치와 아이노드)다. 쓰기는 임시 파일을 이름 바꾸기로 놓으므로 크기와 시각이 같아도 식별 번호가 바뀐다. 파일이 없으면 `none`이다. 시작점의 `Disk`만 `os`를 쓴다(규칙 그대로).
   - **표시를 먼저 읽고 머리를 읽는다.** 그 사이에 파일이 바뀌면 새 파일을 통째로 읽고 옛 표시를 남기므로, 다음 따라가기가 다시 읽는다. 거꾸로 하면 새 표시를 옛 내용과 함께 남겨 바뀐 것을 놓친다.
   - **표시가 같아도 60번에 한 번은 연다**(설계 책임자의 결정 4). 수정 시각의 해상도가 낮은 파일 시스템에서 크기, 시각, 식별 번호가 모두 같은데 내용이 다른 경우는 원자적 교체에서 사실상 없지만, 안전망이 싸다. 반영 요청은 표시와 상관없이 연다.
   - 표시를 읽지 못하면(권한 등) 표시가 없는 것으로 보고 머리를 읽는다. 데이터 폴더가 없는 서버의 표시는 바뀌지 않는다.
2. **따라가기가 배운 것.** 따라가기는 든 세트의 표시(맞춘 표시)와, 파일만으로 정해지는 이유(조립 실패, 더하기가 아닌 KG)로 들지 못한 머리의 표시와 그 결과를 기억한다. 표시가 맞춘 표시이면 머리를 읽지 않고 남긴 KG만 다시 해 보고, 거절된 표시이면 앞의 거절을 그대로 돌려준다(깨진 파일을 주기마다 열지 않는다). 저장소의 실패(연결 끊김 등)로 들지 못한 것은 기억하지 않고 다음 주기에 다시 한다.
3. **남긴 KG는 머리가 그대로여도 다시 옮긴다.** 리스가 잡혔거나 다른 세트의 실행이 끝나지 않아 `follow_pending`으로 남긴 KG와 실패로 남긴 KG를 주기마다 다시 해 본다(그 KG의 물리 더하기, 그 뒤 옮기기. 실행의 가져오기와 같은 함수 `settleKG`). `server_behind`나 더하기가 아닌 KG는 머리가 바뀔 때까지 다시 하지 않는다. 그래서 "실행이 리스를 쥔 KG는 실행이 끝난 다음 주기에 옮겨진다"가 실행이 없어도 선다.
4. **주기.** `api serve -store postgres -store-data-dir`의 서버는 `-definitions-poll`(기본 10초, 0이면 끔)마다 따라간다. 틱은 조립부의 `wiring.ticks`가 주고(실제는 `time.NewTicker`), 시각은 주입받은 `kernel.Clock`이다. 테스트는 자기 채널로 틱을 보내 끼어드는 지점을 고정한다. 서버가 내려갈 때 주기를 멈추고 도는 따라가기가 끝나기를 기다린 뒤 저장소를 닫는다. 든 세트가 바뀌면 로그에 한 줄, 머리를 들지 못하면 이유가 바뀔 때마다 경고 한 줄이다. `local`, `-store file`, 메모리 서버, 폴더가 없는 서버는 주기가 없다(파일 저장소 서버는 폴더를 잠그므로 범위 밖, ADR-0142 결정 18).
5. **반영 요청과 겹침(ADR-0142 결정 15를 고친다).** 따라가기는 여전히 한 번에 하나만 돈다. 부르는 쪽에 따라 겹침을 나눈다.
   - 서버 시작과 주기(`follow`)는 도는 따라가기가 있으면 그 결과를 받는다(앞과 같다).
   - 실행의 시작과 반영 요청(`followAfter`)은 자기가 온 뒤에 머리를 읽은 따라가기의 결과가 필요하다. 도는 것이 있으면 그것이 끝나기를 기다린 뒤 다음 따라가기를 받는다. 기다린 호출들은 그 다음 하나를 나누고, 기다린 호출 가운데 처음 것(또는 그때 온 주기)이 그것을 돌린다. 그래서 한 무더기의 호출이 만드는 따라가기는 둘을 넘지 않는다. 반영 요청은 표시와 상관없이 머리를 읽는다.
   - 이유: `ingest import` 뒤 곧바로 시작한 실행이나 `model apply --endpoint`의 반영 요청이 그 병합 전에 머리를 읽은 주기의 결과를 받으면 옛 세트를 쓰거나 옛 세트를 보고한다.
6. **든 묶음이 바뀌면 저장소가 읽어 둔 접근을 버린다.** PostgreSQL 저장소에 `ForgetAccesses`를 둔다. 세대 번호를 올리고 캐시를 비운다. 접근은 제공자에게 모델을 묻기 전에 세대를 읽고 그 세대와 함께 캐시에 들어가며, 다른 세대의 접근은 쓰지 않는다. 그래서 버리는 동안 옛 모델로 판정되던 접근이 캐시에 다시 들어가도 쓰이지 않는다. 따라가기는 물리 더하기를 시작할 때(제공자가 따라가는 묶음을 주기 시작한다), 끝낼 때, 든 것을 바꾼 뒤에 버린다.
7. **도는 실행은 잡은 묶음으로 끝까지 간다(ADR-0152 결정 3을 고친다).** 보관소는 끝나지 않은 실행이 잡은 묶음을 세트의 실효 해시로 기억한다(실행이 묶음을 잡을 때 등록하고, 실행의 설정을 닫을 때 해제한다). 저장소의 모델 제공자는 그 해시에는 그 세트의 모델을 주고, 다른 해시에는 앞과 같이 따라가는 묶음이나 든 묶음의 모델을 준다. 저장소는 KG의 접근을 그 KG가 쓰는 세트의 해시로 찾으므로(ADR-0149 결정 6), 실행의 세트로 쓰는 KG는 실행이 쓰는 모델로 판정된다. 다른 세트의 실행이 끝나지 않은 KG는 옮기지 않으므로(결정 8) 그동안 그 KG에 쓰는 것은 그 실행의 세트뿐이고, 리스가 세트를 확인한다. 실행이 끝나 마지막으로 해제한 묶음이 든 것이 아니면 제공자의 답이 바뀌므로 접근을 버린다. 그 KG는 그 뒤 든 모델로 판정되어 `follow_pending`이 되고 다음 주기가 옮긴다.
   - 물리 더하기((다))도 같은 제공자로 판단하므로, 실행이 잡은 세트로 쓰는 KG는 (다)에서 더해지지 않고 남긴 KG가 되어 다음 주기가 더한다(결정 3). 더한 뒤에도 실행의 쓰기는 열려 있다(모양이 실행의 모델을 포함한다).
8. **확인과 옮기기를 한 트랜잭션과 잠금으로 묶는다(ADR-0156 결정 4를 고친다).** KG의 정의 잠금(`pg_advisory_xact_lock`, 키는 KG의 ID)을 둔다.
   - 쓰는 정의의 옮기기(`AdoptDefinitions`)는 리스와 머리 행을 확인한 같은 트랜잭션에서 이 잠금을 혼자 잡고, 그 KG의 끝나지 않은 실행 가운데 다른 세트(또는 세트 없음)로 열린 것을 읽어, 있으면 `follow_pending`으로 거절한다. 서버 시작, 주기, 반영 요청, 실행의 가져오기, 명령줄이 모두 이 길이라 **서버가 시작할 때도, 어느 프로세스의 실행이든** 본다.
   - 실행을 여는 트랜잭션(`pgingest`)은 같은 잠금을 나눠 잡고, KG가 실행의 세트보다 높은 번호의 세트로 쓰면 `ingest_kg_definitions_ahead`로 열지 않는다. 그래서 옮기기와 열기는 서로를 본다: 열기가 먼저면 옮기기가 그 실행을 보고 기다리고, 옮기기가 먼저면 열기가 앞선 KG를 보고 거절한다(그 실행은 적용할 세트가 없었다).
   - 문장(잠금, 다른 세트의 실행, KG가 쓰는 세트 번호)은 두 유닛이 함께 쓰는 `pgschema`에 둔다(실행의 끝난 단계 목록도 거기 있다).
   - 앞의 확인(조립부의 `runGuard`, `ingestsvc.RunWithOtherSet`)은 그대로 둔다. 리스를 잡기 전에 싸게 걸러 주고 거절 문장을 만든다. 막는 것은 트랜잭션의 확인이다.
9. **이어받은 실행은 그 서버가 든 세트를 남긴다.** 실행을 이어받은 서버는 그때 든 묶음으로 실행을 이어 간다(ADR-0156). 실행 기록 옆 표의 세트를 그 묶음의 것으로 고친다(`KeepRunSet`, 시도 번호가 있는 임대 아래). 이것이 없으면 결정 8로 서버 시작의 따라가기가 그 KG를 옮기지 않고, 이어받은 실행은 자기의 옛 기록 때문에 자기 KG를 가져오지 못해 기다리다 남는다.
10. **반영 요청과 상태의 경로.** 계약에 두 경로를 더한다(`definitions-overview`의 부분집합이고 이름은 경로 규칙의 복수형을 따른다).
    - `GET /v1/definitions-status`(읽기): `definition_store`(`file`, `none`), `held`(든 세트의 `set_no`, `set_hash`), `head`(마지막으로 읽은 머리, 못 읽었으면 null), `failure`(들지 못한 이유: `definitions_unusable`, `kgs_not_added`, 들었으면 null), `kgs[]`(`kg`, `name`, `applied_set_no`, `applied_set_hash`, `from_seq`, `state`, `reason`), `checked_at`. KG의 상태는 부를 때 저장소에서 읽는다: 저장소의 쓰기 판단의 이유가 있으면 그것(`follow_pending`, `server_behind`, `not_additive`, `generator_ahead`, `generator_behind`), 열 수 없으면 `unavailable`, 아니면 세트로 `followed`, `server_behind`, `follow_pending`.
    - `POST /v1/definitions:reload`(`operator`, `Idempotency-Key`): 표시와 상관없이 따라간 뒤 같은 모양으로 답한다. 데이터 폴더가 없는 서버는 할 일이 없다고(`definition_store: none`) 답한다. 감사 로그에 한 줄 남긴다.
    - `/v1/health/ready`에 `definitions`(`held_set_no`, `head_followed`, `kgs_not_followed`)를 더한다. 메모리의 상태만 읽어 비용이 없다. 든 세트가 머리와 다르거나 남긴 KG가 있어도 준비됨(200)이다: 서버는 든 세트로 일한다.
    - 정의를 다루는 서버가 없게 조립된 서버(테스트)는 상태를 "폴더 없음, 모델이 세트 0"으로 답한다.
11. **명령줄.** `praxium definitions status [--endpoint …] [--token …] [--json]`이 상태를 읽어 서버 한 줄과 KG마다 한 줄로 말한다. `model apply`와 `ingest import`의 `-endpoint`(와 `-token`, `-config`)는 병합 뒤 반영을 요청해 같은 줄을 말한다. 서버에 묻지 못했거나 서버가 다른 세트를 든 채면 종료 코드 1로 말한다(정의는 저장됐고 서버는 주기 안에 따라간다). `-endpoint`가 없으면 묻지 않는다(환경 변수의 주소만으로는 묻지 않는다).
12. **`server_behind`로 거절된 쓰기(설계 책임자의 결정 5).** 단계 6이 이미 한다: 실행의 리스가 정의 때문에 거절되면 KG를 실행의 세트로 한 번 가져오고(앞이면 `ingest_kg_definitions_ahead`) 다시 청한다. 머리를 따라가는 일은 실행의 시작이 이미 했다. 중복을 더하지 않았다.

## 이유

- **표시를 포트로 두는 이유.** 정의의 PostgreSQL 저장이 오면 같은 자리에 머리 행의 번호와 해시가 들어간다(ADR-0142 결정 16). 파일 어댑터는 저장소를 열지 않고 표시를 읽어야 하므로 `Disk`에 메서드를 더했다. 크기와 시각만으로는 같은 초 안의 두 쓰기를 못 가를 수 있어 식별 번호를 더했다.
- **실행의 시작과 반영 요청이 다음 따라가기를 받는 이유.** 결정 5에 적었다. 주기와 서버 시작은 이 보장이 필요 없어 앞의 결과를 그대로 받는다. 따라가기는 여전히 하나씩 돈다.
- **제공자를 고치는 이유.** 저장소는 KG가 쓰는 세트의 해시로 모델을 찾는다(ADR-0149 결정 6). 한 서버에 모델 하나(ADR-0152 결정 3)는 "도는 실행은 잡은 묶음으로 끝까지 간다"(ADR-0142 결정 17)와 맞지 않았다: 모델이 바뀐 세트를 든 뒤 옛 세트의 실행이 쓰면 저장소가 서버를 앞으로 판정해 거절한다. 실행이 잡은 세트만 그 모델로 주므로 서버가 아는 모델이 실행의 수만큼 늘 뿐이고, 판정 규칙(ADR-0149)은 그대로다.
- **트랜잭션 안의 확인에 잠금을 더하는 이유.** 기본 격리 수준에서는 옮기기가 실행 기록을 읽고 실행 열기가 줄을 쓰는 두 트랜잭션이 서로를 보지 못한 채 둘 다 확정된다. 같은 잠금을 한쪽은 혼자, 한쪽은 나눠 잡으면 둘 가운데 뒤의 것이 앞의 것을 본다. 열기끼리는 서로 막지 않는다.
- **상태를 부를 때 읽는 이유.** KG의 쓰는 정의는 실행의 가져오기와 다른 서버도 옮긴다. 따라가기가 기억한 결과는 금방 낡는다. 헬스는 자주 불리므로 메모리의 요약만 준다.

## 대안과 기각 사유

- **파일 감시.** ADR-0142에서 기각한 그대로다.
- **표시가 같으면 절대 열지 않는다.** 해상도가 낮은 파일 시스템에서 바뀐 것을 영영 놓칠 수 있다. 60번에 한 번(기본 주기로 10분에 한 번) 여는 비용은 작다(결과의 측정).
- **겹친 호출은 모두 앞의 결과를 받는다(지시서 초안, ADR-0142 결정 15).** 결정 5의 이유. 반대로 모든 호출이 새 따라가기를 돌리면 주기와 실행이 겹칠 때마다 두 번 연다.
- **든 묶음이 바뀌면 접근만 버린다(제공자는 그대로).** 도는 실행의 쓰기가 거절된다(테스트 `TestRldARunGoesToItsEndWithItsSetWhileTheServerFollowsAnother`가 이 길을 막으면 실패함을 확인했다).
- **실행이 쓰기마다 자기 모델을 저장소에 넘긴다.** 저장소의 쓰기 길 전체와 포트(`graph.Writer`)를 바꿔야 한다. 리스가 이미 세트를 확인하므로 KG가 쓰는 세트의 모델로 판정하면 같은 뜻이 된다.
- **확인을 직렬화 격리로 묶는다.** 실행 기록과 KG 기록을 쓰는 다른 트랜잭션까지 직렬화 실패의 재시도를 받아야 한다. 잠금 하나가 좁고 분명하다.
- **헬스가 머리를 들지 못하면 준비 안 됨(503)으로 답한다.** 서버는 든 세트로 읽기와 실행을 계속하므로 트래픽을 끊을 이유가 없다. 경고는 `head_followed`와 로그로 낸다.
- **`definitions-overview`를 그대로 구현한다.** 브랜치, 제안, 큐는 아직 REST가 없다(오픈 베타). 지금 낼 수 있는 부분만 따로 이름을 붙였다(복수형 규칙으로 `overview`는 쓸 수 없다).

## 결과

- **잴 것(ADR-0142 "구현 전에 잴 것").** 정의 파일의 변경 표시와 열기(항목 100, 1,000, 5,000개, 이 기계, `BenchmarkRldTheMarkAndTheReadingOfTheHead`): 아래 표. 표시는 1ms 아래라는 가정이 맞다. 열기는 요청의 길 밖(따라가기)에서 하고, 따라가기가 머리를 읽는 동안에도 읽기 요청은 든 묶음으로 바로 답한다(`TestRldReadsGoOnWhileAFollowingReadsTheHead`).

| 항목 | 표시 읽기 | 머리 읽기(열기와 실효 해시) |
|---|---|---|
| 100 | 0.006ms | 42ms (할당 21MB) |
| 1,000 | 0.002ms | 48ms (할당 31MB) |
| 5,000 | 0.003ms | 112ms (할당 73MB) |

  잰 곳: 2코어 Intel Xeon 2.1GHz 컨테이너, 각 20번의 평균(`go test ./cmd/praxium -run '^$' -bench BenchmarkRld -benchtime 20x -benchmem`). 표시는 항목 수와 상관없이 파일 하나의 `stat`이다. 머리 읽기의 대부분은 항목 수가 적어도 드는 표준 모델 묶음의 조립이다. 기본 주기(10초)에서 표시만 읽으면 서버의 몫은 거의 없고, 안전망(60번에 한 번)으로 5,000개 항목을 여는 비용은 10분에 약 0.1초다.

- **예외 상황의 확인(지시서).** 깨진 파일과 조립 실패는 앞의 것을 유지하고 상태와 헬스가 말하며 고친 뒤 다음 주기에 회복한다(`TestRldABrokenHeadKeepsTheSetHeldUntilItIsCorrected`, `TestRldAFollowingReadsTheHeadOnlyWhenItsMarkChangesAndOnceInSixtyAllTheSame`). 파일이 교체되는 순간의 읽기는 옛것이나 새것 가운데 하나이고 다음 따라가기가 다시 본다(`TestRldTheMarkOfAFolderIsReadBeforeTheHeadSoAReplacedFileIsNotMissed`). 표시를 읽지 못하면 따라갈 때마다 머리를 읽고, 서버가 내려가며 끊은 따라가기는 실패로 말하지 않는다(`TestRldAMarkThatCannotBeReadReadsTheHeadAndAStopIsNoFailure`). 반영 요청과 주기의 겹침(`TestRldAReloadAndAPeriodThatMeetRunOneFollowingAtATime`). 세트를 연달아 셋 병합하면 마지막 것만 KG에 적힌다(`TestRldAServerFollowsWhatModelApplyMergesWithoutARestart`). 실행이 리스를 쥔 KG는 `follow_pending`이고 실행이 끝난 다음 주기에 옮겨진다(`TestRldThePeriodMovesAKGOnceItsLeaseIsFree`, 리스만 쥔 경우와 `TestRldARunGoesToItsEndWithItsSetWhileTheServerFollowsAnother`, 실행 기록이 있는 경우). 권한 없는 주체의 반영 요청은 403(`TestRldTheRoutesOfTheDefinitionsSayWhatTheFollowingSays`, 계약의 표본), 데이터 폴더 없는 서버는 할 일 없음(`TestRldAServerWithoutAFolderHasNothingToFollow`, 명령의 출력은 `TestRldTheCommandsSayWhatAServerHoldsOfTheDefinitions`). 주기 0은 반영 요청으로만(`TestRldThePeriodMovesAKGOnceItsLeaseIsFree`). 든 묶음이 바뀐 뒤 읽기와 쓰기가 옛 캐시로 판정되지 않음(`TestRldAKGIsJudgedAgainByTheModelOfTheProviderOnceTheAccessesAreDropped`, 모델을 묻는 중인 호출을 붙잡아 둔다, `-race`). 옮기기가 트랜잭션 안에서 다른 세트의 실행을 보는 것(`TestRldAKGDoesNotMoveWhileARunReadsItByAnotherSet`). 두 경합(`TestRldAMoveAndTheOpeningOfARunOfAnotherSetSeeEachOther`: 한쪽 트랜잭션이 잠금을 쥔 채 다른 쪽이 잠금을 기다리는 것을 `pg_locks`에서 본 뒤 놓는다. 잠금을 걷으면 두 방향 모두 실패함을 확인했다). 이어받은 실행의 세트(`TestRldARunTakenOverKeepsTheSetOfTheServerThatTookIt`, 고치지 않으면 실패함을 확인했다).
- **잠긴 테스트.** 고친 것은 계약 표본 표의 한 줄뿐이다. 그 표를 따라가는 다섯이 `amends_tests`다(아래). REQ-373의 "다시 시작해야 반영된다"를 단언하는 잠긴 사례는 없었다(`modelstart_test.go`의 사례는 다시 시작해도 같다는 것만 단언한다). 요구사항 본문만 고쳤고 새 동작은 새 테스트가 단언한다.

| 테스트 | 무엇이 바뀌었나 | 성격 |
|---|---|---|
| `httpapi::TestEveryAnswerFitsTheContract` | 표본 표 `requestSamples`에 `POST /v1/definitions:reload`의 기대 상태 403(표본은 뷰어로 부른다) 한 줄 | 같음(더하기) |
| `httpapi::TestFiltersSelectWhatTheModelHolds` | 같은 표를 이름으로 따라가 지문만 바뀜 | 같음 |
| `httpapi::TestProblemsKeepTheirShapeAndCatalogue` | 같음 | 같음 |
| `httpapi::TestEveryOperationAsksForTheRoleItDeclares` | 같음 | 같음 |
| `httpapi::TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer` | 같음 | 같음 |

- **남는 한계.**
  - 정의의 저장이 파일인 동안 서버 여러 대는 각자 같은 파일을 본다(ADR-0142 결정 26). 여러 대의 진짜 길은 정의의 PostgreSQL 저장이다.
  - 실행이 잡은 세트의 모델은 그 실행이 끝날 때까지 서버의 메모리에 남는다(실행은 서버마다 넷까지).
  - 같은 세트 번호에서 구조는 같고 해시만 다른 표준 모델의 판(ADR-0152 결과의 첫째 한계)은 단계 9가 푼다.
  - 웹 화면은 아직 이 두 경로를 쓰지 않는다(호출 코드만 생성했다).
