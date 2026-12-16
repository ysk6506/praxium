---
title: ADR-0164 판 내리기 — kg definitions accept, 내보낸 판의 기록으로 정하는 판 올림의 앞뒤, 내릴 수 있는 판의 판정 — ADR-0142의 단계 9
kind: decision
status: active
enforced_by:
  - backend/internal/pgstore/dgr_accept_test.go
  - backend/internal/pgschema/dgr_released_test.go
  - backend/internal/pgconn/dgr_migrate_test.go
  - backend/internal/httpapi/dgr_accept_test.go
  - backend/internal/cli/dgr_accept_test.go
  - backend/cmd/praxium/dgr_accept_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
  - docs/design-docs/adr/0149-opening-a-kg-by-inclusion-the-reasons-and-the-shape-that-keeps-what-it-had.md
updates_docs:
  - ARCHITECTURE.md
  - README.md
  - docs/releases/v0.1.0-beta.1.md
  - docs/design-docs/definitions-on-kg.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/guides/release.md
  - docs/product-specs/requirements-definitions.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0142"
    what: 결정 12의 번호가 같을 때의 앞뒤(기록 줄의 표준 모델과 내보낸 판의 기록이 먼저)와 결정 21·22의 판정 자료(판마다 형식 번호와 표준 모델의 매니페스트를 빌드에 담은 기록)
  - adr: "0149"
    what: 결정 4의 번호가 같을 때의 앞뒤(레코드의 모델 해시로 가리는 일은 표준 모델이 같거나 모를 때만)
amends_tests:
  - go:backend/internal/httpapi::TestEveryAnswerFitsTheContract
  - go:backend/internal/httpapi::TestProblemsKeepTheirShapeAndCatalogue
  - go:backend/internal/httpapi::TestEveryOperationAsksForTheRoleItDeclares
  - go:backend/internal/httpapi::TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer
test_change_reason: ADR-0142 결정 20(REQ-813)이 KG를 서버의 정의로 내리는 REST 경로 하나(POST /v1/kgs/{kg}/definitions:accept, operator)를 더하게 했다. 계약의 모든 연산을 도는 적합성 테스트 넷이 같은 샘플 표를 쓰므로, 새 경로의 샘플 한 줄(보는 역할의 호출은 403)을 더해 덮는 경로가 하나 늘었다. 기존 줄과 단언은 그대로이고 줄지 않았다.
decision_hash: 2cbb7d4b33a5aadb
amended_by:
  - adr: "0243"
    what: 결정 3의 "이 빌드가 기록을 가진 판"에 이 빌드 자신이 든다(릴리스 기록은 지난 빌드를 알아보는 데만 쓴다)
---
# ADR-0164 판 내리기 — accept, 내보낸 판의 기록, 내릴 수 있는 판의 판정

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트 `D-n`을 따라가게 하는 설계이고 열 단계로 구현한다. 이 결정은 단계 9다: 프로그램을 앞 판으로 내린 서버가 KG에 다시 쓰게 하는 명령(결정 20), 내릴 수 없는 판을 미리 말하는 일(결정 21), 표준 모델이 판 사이에서 더하기만 한다는 테스트(결정 22). 제품 책임자의 요구는 "프로그램 판을 내릴 수 있어야 한다"이다.

설계 책임자가 단계 4~6을 병합한 뒤 정한 것이 하나 더 있다(베타 전 필수). 판 올림의 앞뒤를 휴리스틱이 아니라 내보낸 판의 목록으로 정한다. 지금까지는([ADR-0149](0149-opening-a-kg-by-inclusion-the-reasons-and-the-shape-that-keeps-what-it-had.md) 결정 4, [ADR-0152](0152-the-definitions-a-server-holds-following-the-head-at-the-start-and-the-reads.md) 결과, [ADR-0156](0156-a-run-takes-one-definition-set-the-lease-asks-for-it-and-org-properties-are-ingested.md) 결정 8) 세트 번호가 같으면 서버 모델의 계획을 물리 모양과 견주고, 모양이 다 가지면 레코드의 모델 해시가 서버의 것일 때만 앞으로 봤다. 그래서 같은 세트 번호에서 이름·설명과 모델 버전만 바꾼 표준 모델(해시는 다르고 모양은 같다)의 새 판은 자신을 뒤로 판정해, 판을 올릴 때마다 쓰기가 `server_behind`로 막힐 수 있었다.

시작할 때의 코드: `kg_definition_event`의 줄은 세트 번호, 실효 해시, 모델 해시만 적었다. 공용 마이그레이션의 실행기는 이 빌드가 아는 단계만 대조했다(더 새 단계가 있는 DB에서 뜨는지는 테스트가 잠그지 않았다). 내보낸 판의 표준 모델과 형식 번호는 어디에도 없었다.

## 결정

### 내보낸 판의 기록과 판 올림의 앞뒤

1. **판마다 기록 하나를 빌드에 담는다.** `backend/internal/pgschema/testdata/released/<판>.json`에 판의 이름, 형식 번호(`generator`, `storage`, `definitions_file`, `secrets_file`, `identity_file`, `journal`), 그 판의 표준 모델의 매니페스트(기본 검색 집합, KG 번호 0)를 둔다. `pgschema`가 `go:embed`로 담고(`Releases`) 판의 순서는 시맨틱 버저닝으로 정한다(`CompareVersions`). 첫 기록은 지금의 표준 모델을 "0판"(`0.json`)으로 적은 것이다. 기록은 `praxium version --record <판>`이 한 줄로 내고 저장소의 형식 명령(`pnpm format`)이 펼친다. 파일은 133KB(3,506줄)다. 표준 모델의 타입이 168개라 작지 않지만 매니페스트 그대로가 `Diff`의 입력이라 줄이지 않았다(통계 묶음을 빼도 120KB).
2. **기록 줄이 표준 모델을 말한다.** 마이그레이션 0015가 `kg_definition_event`에 `standard_hash`(널 가능, 32바이트)를 더한다(더하기만). 이 저장소가 쓰는 모든 줄(따라가기의 옮기기, KG를 만들 때의 첫 줄, `accept`)에 쓰는 쪽의 표준 모델의 해시(레지스트리 해시)를 적는다. 포트의 `graph.DefinitionEvent`는 바꾸지 않는다(메모리·파일 저장소에는 물리 모양이 없어 앞뒤를 가리지 않는다. 적합성 사례와 잠긴 테스트가 그대로다). `SchemaModel.Standard`가 서버의 표준 모델이고 0이면 이 빌드의 것이다(테스트가 다른 판의 서버를 흉내 낼 때만 채운다).
3. **앞뒤(ADR-0142 결정 12, ADR-0149 결정 4를 고친다).** 모델이 같으면 같다. 세트 번호가 다르면 번호가 정한다(그대로 먼저). 번호가 같으면 KG가 쓰는 줄의 표준 모델을 본다.
   - 서버의 것과 같으면(두 정의 저장소가 같은 번호를 가진 경우) 앞의 판정(모양과 레코드의 모델 해시)을 쓴다.
   - 이 빌드가 기록을 가진 판의 것이면 서버가 앞이다(줄을 앞 판이 썼다).
   - 줄이 말하는데 이 빌드가 모르면 서버가 뒤다(더 새 판이 썼다).
   - 줄이 말하지 않으면(이 변경 전에 쓴 줄) 앞의 판정을 쓴다. 줄이 없는 KG는 만들 때의 해시를 표준 모델로 보되, 그것이 이 빌드가 아는 표준 모델(자기 것이나 기록의 것)이 아니면(정의가 든 세트로 만든 옛 KG) 앞의 판정을 쓴다.
   - 같은 판정을 쓰기의 판단, 물리 더하기의 "뒤인 서버는 더하지 않는다"(ADR-0149 결정 9), 따라가기, `accept`가 쓴다. 쓰기의 판단은 뒤인 서버에게 `follow_pending`보다 `server_behind`를 먼저 말한다(뒤인 서버는 모양에 더하지 않으므로 기다릴 것이 없다).
4. **표준 모델은 판 사이에서 더하기만 한다(결정 22).** 테스트가 "기록이 있는 모든 판의 표준 모델에서 지금으로의 `Diff`가 더하기"를 잠근다(`AdditiveSince`). 더하기가 아닌 변경은 이 테스트(와 표준 모델의 해시를 잠그는 테스트)를 고치는 결정 기록과 "KG를 다시 만든다"는 릴리스 노트가 있어야 들어온다.

### accept

5. **경로와 명령.** `POST /v1/kgs/{kg}/definitions:accept`(`operator`, `Idempotency-Key`, 본문 `{"dry_run": bool}`)와 `praxium kg definitions accept [--kg main] [--dry-run]`. 답은 `outcome`(`accepted`, `would_accept`, `nothing_to_do`), 두 쪽(세트 번호, 실효 해시, 모델 해시, 표준 모델 해시), `from_change_seq`, `leaving`이다. 서버의 저장소가 KG의 정의 기록을 두지 않으면(메모리, 파일) `conflict.state_not_allowed`(`no_definitions_record`)다. 새 문제 코드는 없다.
6. **받는 조건.** 서버가 KG가 쓰는 정의보다 뒤(결정 3의 앞뒤. 모델이 같고 KG의 세트 번호가 더 크면 리스가 서버를 거절하므로 이것도 뒤)이고 물리 모양이 서버 모델을 포함하면 받는다. 같거나 앞이면 할 일이 없다(서버가 따라가며 스스로 옮긴다). 거절은 저장소의 이유를 그대로 싣는다: 더 새 생성기의 모양은 `generator_ahead`이고 메시지가 올리기 전 백업의 복원을 말한다. 옛 생성기는 `generator_behind`, 충돌이나 모양이 서버 모델을 포함하지 않으면 `not_additive`다(`accept`는 모양에 더하지 않는다). 리스가 잡혀 있거나 적용이 반쯤이거나 복원 중이면 `conflict.state_not_allowed`(`lease_held`, `apply_in_progress`, `restoring`)이고 아무것도 쓰지 않는다.
7. **미리 보기.** 모양에는 있고 서버 모델의 계획에는 없는 속성 번호를 타입마다 모으고(타입이 통째로 없으면 그 타입 전체), 지금 행에서 그 값이 있는 객체를 타입마다 한 문장으로 센다: 문서 컬럼의 키 존재(`doc ?| 번호들`)와 변동 값 표의 컬럼. 드라이 런의 역할(문장 5분)로 읽는다. 플래너의 추정으로 `2,000,000`행(`AcceptCountLimit`)이 넘는 표는 그만큼의 행이 담긴 페이지 표본(`TABLESAMPLE SYSTEM`)으로 세고 `estimated`라고 말한다. 잰 것: 행 1,000,000개(문서 키 12개, 표 890MB)의 표에서 정확히 세는 문장이 0.28~0.71초, 1% 표본이 5ms였고 표본의 어긋남은 1%였다. 그래서 타입 하나에 1초 안팎이 상한이다. 객체 수는 숨김을 빼지 않는다(운영자의 명령이고 객체를 내지 않는다).
8. **실행.** 서버 자신의 이름으로 KG의 리스를 30초 잡고, 쓰는 트랜잭션에서 머리를 잠그고 리스와 엔진을 확인한 뒤 같은 판단을 다시 하고, 기록에 한 줄(`cause: accept`, 서버의 세트 번호, 실효 해시, 모델 해시, 표준 모델, `from_seq` = 적용 번호 + 1)을 쓰고, 리스를 돌려준다. 그 뒤 질의 스키마를 서버의 모델로 이름마다 한 트랜잭션에 다시 만든다. 물리 모양과 그 레코드는 건드리지 않는다. 질의 스키마 도중에 멈추면 줄은 남고, 이 빌드의 서버가 다음에 시작할 때 자기 모델의 물리 더하기(새로 더할 것은 없고 레코드의 해시와 질의 스키마만 바뀐다)가 고친다. KG가 쓰는 줄이 서버의 것이 되므로 앞 판의 서버는 그 뒤 쓴다.
9. **그 뒤.** 다음 실행은 계획 묶음 해시가 달라 전체를 계산하고 안전장치 `definitions_changed`에서 멈춘다(받아들이면 간다. [ADR-0130](0130-safeguards-source-marks-computation-of-everything-and-the-discard.md) 그대로). 앞 판이 모르는 속성의 값은 지금 행에서 빠지고 이력에 남는다. 매핑이 새 판의 속성을 쓰면 앞 판의 서버는 시작에서 컴파일이 실패해 거절되고(ADR-0152 결정 5), 도는 중이면 실행이 설정 실패로 끝난다. 두 문장이 `praxium definitions revert`로 정의를 되돌리라고 말한다(명령은 단계 8). 새 판의 서버를 다시 띄우면 줄의 표준 모델이 앞 판의 기록에 있으므로 스스로 앞으로 옮긴다(기록이 한 줄 더).

### 내릴 수 있는 판의 판정

10. **`praxium version --compat`**(사람용과 `--json`)이 이 빌드의 형식 번호와 표준 모델 해시를 내고, 기록을 가진 판마다(이 빌드의 이름과 같은 기록은 빼고) "내릴 수 있음"(`can_go_back`) 또는 "올리기 전 백업이 필요함"(`needs_backup`, 올린 형식과 번호)을 판정한다. 판정은 기계적이다: 이 빌드의 형식 번호가 그 판의 것보다 큰 것이 하나라도 있거나 표준 모델이 그 판의 것에 더하기가 아니면 백업이다. 그 판의 기록에 없는 형식은 그 판이 읽지 않으므로 세지 않는다. 릴리스 노트에는 앞 판의 줄을 그대로 적는다(릴리스 안내서). 워크플로는 바꾸지 않았다.
11. **서버의 로그.** 시작할 때 생성기를 올리는 맞추기 전에, 옛 생성기의 KG마다 경고 한 줄("이 뒤로 옛 생성기의 빌드는 이 KG를 열지 못하고 돌아가는 길은 올리기 전 백업")을 남긴다(`GeneratorsBehind`). 저장 형식 번호를 올리는 단계는 마이그레이션이라 이 로그가 없다(그런 판은 `--compat`이 백업이 필요하다고 판정한다).
12. **공용 마이그레이션이 더 적용된 DB에서 앞 판이 뜬다.** 실행기는 자기 단계만 대조하고 공용 단계는 더하기만 한다(0015도 널 가능 컬럼 하나). 이 빌드가 모르는 번호의 단계, 표, 컬럼이 있는 DB에서 `Open`이 성공하고, 저장 형식 번호가 더 크면 거절함을 테스트가 잠근다.

## 이유

- **기록을 빌드에 담는 이유.** 프로그램이 판정해야 하는 것은 "이 줄을 쓴 표준 모델이 나보다 앞 판의 것인가"이고, 그 답은 내보낸 판의 목록이다. 모양과 해시만으로는 이름·설명만 바뀐 판을 가리지 못한다. 목록은 판을 낼 때만 늘고 같은 파일이 결정 22의 테스트의 입력이다.
- **줄마다 표준 모델을 적는 이유.** 레지스트리 해시(조직 속성 포함)에서는 표준 모델을 다시 꺼낼 수 없고, 실효 해시는 세트의 항목과 섞여 있다. 줄을 쓰는 빌드는 자기 표준 모델을 알므로 한 컬럼으로 충분하다.
- **포트를 바꾸지 않는 이유.** 앞뒤를 가리는 곳은 물리 모양이 있는 PostgreSQL 저장소 하나다. 포트의 형에 칸을 더하면 적합성 사례와 그것을 견주는 잠긴 테스트가 바뀌고 메모리·파일 저장소의 저널 형식까지 닿는다.
- **같은 표준 모델이나 모르는 줄에서 앞의 판정을 남기는 이유.** 이 변경 전에 쓴 줄과 정의 저장소 둘이 같은 번호를 가진 경우를 가릴 다른 근거가 없다. 지금 빌드의 기록은 자기 것 하나라서 이 빌드 안에서는 기존의 모든 판정이 그대로이고, 기존 테스트가 고치지 않고 통과한다.
- **미리 보기의 상한을 표본으로 두는 이유.** 정확한 수는 표에 비례해 수억 행에서 수십 초가 되고, 명령의 목적(값이 빠질 규모를 알리는 것)에는 1% 안팎의 어긋남이면 충분하다. 상한을 넘으면 세지 않는 방법은 정보를 버린다.
- **accept가 질의 스키마만 다시 만드는 이유.** 모양은 더하기만 한다(ADR-0142 결정 8). 앞 판의 서버가 모양에 더하면 레코드의 해시가 바뀌어 새 판의 서버가 돌아왔을 때 판단의 근거가 흔들린다. 질의 스키마는 서버의 모델로 만들어야 SQL 사용자가 앞 판이 모르는 컬럼을 보지 않는다.

## 대안과 기각 사유

- **판 올림을 세트로 적는다(ADR-0142 결정 2의 `origin: bootstrap`).** 정의의 PostgreSQL 저장이 먼저이고 오픈 베타의 일이다. 파일 저장소에서 판을 올릴 때마다 세트가 생기면 서버 여러 대가 같은 저장소에 서로 다른 판의 세트를 쓴다.
- **표준 모델의 해시 목록만 담는다(매니페스트 없이).** 결정 22의 테스트가 판 사이의 `Diff`를 보려면 매니페스트가 필요하고, 두 파일을 따로 두면 어긋날 수 있다.
- **모르는 줄도 앞의 판정으로 가린다.** 더 새 판이 쓴 줄을 앞 판이 모양으로 판정하면, 새 판이 이름만 바꾸고 조직 속성을 더한 경우 앞 판이 자신을 앞으로 보아 KG를 끌어당긴다.
- **accept는 프로그램 판만 내린다(같은 세트 번호일 때만 받는다).** 옛 데이터 폴더로 뜬 서버(세트 번호가 더 작은 서버)도 같은 이유(리스와 쓰기의 거절)로 막혀 있고 같은 명령 하나로 풀리는 것이 운영자에게 단순하다. 다만 이 경우 매핑도 옛 것으로 돌아가므로 정의를 되돌리는 길(`definitions revert`)이 따로 있다. 이 선택은 설계 책임자가 다시 볼 지점이다.
- **미리 보기의 수를 정확히만 센다.** 결정 7의 이유. 상한 없이 세면 큰 KG에서 명령이 요청 시간 한도에 걸린다.
- **릴리스 워크플로가 판정을 노트에 넣는다.** 워크플로(보호 경로)를 바꾸는 일이 되고, 노트는 사람이 검토해 병합하는 파일이다. 명령이 줄을 내고 안내서가 그 줄을 옮겨 적게 했다.

## 결과

- REQ-813~815의 예정 표시를 떼고 동작을 적는다. REQ-792의 "번호가 같으면"을 결정 3대로 고친다. [KG가 정의 세트를 따라간다](../definitions-on-kg.md)의 3.3절, 5.3절, 5.4절, 7절, [릴리스 만들기](../../guides/release.md)의 5절, [기능별 경로](../rest-api-feature-routes.md), [아키텍처](../../../ARCHITECTURE.md)의 `adapter.http`·`adapter.pgschema`·`adapter.pgstore` 행, [지금의 순서](../../exec-plans/active/plan.md)의 8-9, README의 "지금 되는 것", v0.1.0-beta.1 릴리스 노트 초안의 "올리는 사람이 할 일" 1번을 고친다.
- 잠긴 테스트: 적합성 테스트 넷의 샘플 표에 새 경로 한 줄(머리말의 `amends_tests`). 고치지 않은 `pgstore`의 테스트 전부(ADR-0149의 앞뒤 판정 표 포함)가 그대로 통과한다.
- 새 테스트(PostgreSQL은 템플릿 데이터베이스): `pgschema` 둘(모든 판에서 지금이 더하기, 기록의 거절과 판의 순서), `pgconn` 하나(더 새 단계의 DB), `pgstore` 여덟(앞뒤 표, 이름만 바뀐 새 판의 시작과 쓰기와 앞 판의 `server_behind`, 올림·내림·올림을 두 번 돌려 같은 버전 ID와 기록, 생성기와 리스의 거절, 질의 스키마 도중에 멈춘 accept를 다음 시작이 고침, 미리 보기의 셈과 표본, 같은 모델의 옛 세트와 엔진과 옛 생성기 목록, 반쯤 된 적용과 복원 중의 거절과 판단할 수 없는 모델), `httpapi` 둘, `cli` 하나, `cmd/praxium` 넷(REST와 명령으로 accept와 리스 충돌과 새 판 서버의 자동 전진과 더 새 생성기의 거절, 상태로 거절한 오류의 이유, `version --compat`, 시작 로그와 실행의 문장).
- 덮임(하한 그대로): `adapter.pgstore` 92.9%(하한 92.5), `adapter.pgschema` 95.4%(95), `adapter.pgconn` 95.9%(95), `adapter.http` 94.9%(94.5), `adapter.cli` 96.4%(96), `cmd.praxium` 95.8%(95.5). 새 테스트의 시간은 `pgstore`의 여덟이 함께 9초 안팎(템플릿 데이터베이스, 질의 스키마를 만드는 것은 하나), `cmd/praxium`의 넷이 3초 안팎이다.
- 남는 한계: 서버 여러 대에서 "더 새 판의 서버가 남아 있지 않음"은 검사하지 않는다(ADR-0142 결정 26, 서버 등록 정보가 생길 때). 생성기와 저장 형식을 올린 판에서 내리는 길은 백업 복원뿐이다. 미리 보기의 수는 표본일 때 추정이다. 이 변경 전에 쓴 줄(표준 모델이 없다)은 첫 릴리스 전의 개발 빌드에만 있다.
