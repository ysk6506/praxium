---
title: ADR-0135 수집 실행과 소스의 REST 경로 — 시작·읽기·취소, 계약과 문제 코드, 서버의 서비스 연결, 웹 호출 코드
kind: decision
status: active
enforced_by:
  - GOARCH010
  - API030
  - backend/internal/httpapi/ingestrest_test.go
  - backend/internal/httpapi/ingestrest_refusal_test.go
  - backend/internal/httpapi/conformance_test.go
  - backend/internal/ingestsvc/isr_sources_test.go
  - backend/cmd/praxium/irw_test.go
touches_protected:
  - harness/config/architecture.yaml
  - harness/config/test-lock.json
  - ARCHITECTURE.md
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/adr/0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md
  - apps/web/src/api/generated/*.ts
updates_docs:
  - ARCHITECTURE.md
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-operations.md
amends:
  - adr: "0134"
    what: 결정 1의 서비스 API에 소스를 읽는 둘(Sources, Source)과 거절한 accept를 가리는 AcceptRefused를 더하고, 결정 10의 서버 배선이 서비스를 경로에도 넘긴다
amends_tests:
  - go:backend/internal/httpapi::TestANewTokenIsInOneAnswerOnlyAndItsKeyCannotBeUsedAgain
  - go:backend/internal/httpapi::TestARefusedTokenIsLoggedWithoutItAndAFailingCallerIsBlocked
  - go:backend/internal/httpapi::TestAnAdministratorManagesUsersAndTheAnswersFitTheContract
  - go:backend/internal/httpapi::TestAnOwnerSeesAndRevokesOnlyItsOwnTokensAndARevokedTokenIsRefusedAtOnce
  - go:backend/internal/httpapi::TestAnotherTokenIsShownToItsOwnerAndToAnAdministratorOnly
  - go:backend/internal/httpapi::TestConditionalReadsAnswerNotModified
  - go:backend/internal/httpapi::TestEveryAnswerFitsTheContract
  - go:backend/internal/httpapi::TestEveryOperationAsksForTheRoleItDeclares
  - go:backend/internal/httpapi::TestGetObjectAndItsLinks
  - go:backend/internal/httpapi::TestKGAnswersFitTheContract
  - go:backend/internal/httpapi::TestKGReadsKeepTimeAndConditions
  - go:backend/internal/httpapi::TestMethodsAndPathsOutsideTheContractAreProblems
  - go:backend/internal/httpapi::TestOldNamesAnswerAsAliases
  - go:backend/internal/httpapi::TestPanicInAHandlerBecomesAProblemAndIsLogged
  - go:backend/internal/httpapi::TestProblemsKeepTheirShapeAndCatalogue
  - go:backend/internal/httpapi::TestQuestionsAnswerLikeTheirShortForm
  - go:backend/internal/httpapi::TestServeIsGracefulAndReadyFollowsLife
  - go:backend/internal/httpapi::TestTheCurrentTokenSaysWhoIsCalling
  - go:backend/internal/httpapi::TestTraceIDComesFromTraceparentOrIsMade
  - go:backend/internal/httpapi::TestUIContentSecurityPolicyNamesEachKindOfLoadAndAllowsNoOtherOrigin
  - go:backend/internal/httpapi::TestUILeavesTheAPIToTheAPI
  - go:backend/internal/httpapi::TestUIPageIsNotStoredButBfcacheStaysPossible
  - go:backend/internal/httpapi::TestUIPagesCannotBeFramedOrLoadOutsideTheirOrigin
  - go:backend/internal/httpapi::TestUIServesThePageAndItsFiles
  - go:backend/internal/httpapi::TestUITurnsOffBrowserFeaturesItDoesNotUseAndKeepsItsOwnWindowGroup
  - go:backend/internal/httpapi::TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer
  - go:backend/internal/httpapi::TestWithoutUIConfiguredTheServerIsTheAPIOnly
  - go:backend/internal/ingestsvc::TestSvcACancelAskedOnAnotherServerIsSeenByTheOneThatDrivesTheRun
  - go:backend/internal/ingestsvc::TestSvcARunIsStartedDrivenToItsEndAndRead
  - go:backend/internal/ingestsvc::TestSvcARunLeftInTheMiddleIsTakenOverToTheSameEnd
  - go:backend/internal/ingestsvc::TestSvcARunTakenOverThatCannotBeDrivenEndsOrIsLeft
  - go:backend/internal/ingestsvc::TestSvcARunThatWaitsAndIsCanceledIsEndedOnlyWhenItsRecordAllows
  - go:backend/internal/ingestsvc::TestSvcAStartForMainMakesItWhenThereIsNone
  - go:backend/internal/ingestsvc::TestSvcATakeOverThatTheRecordRefusesSaysWhy
  - go:backend/internal/ingestsvc::TestSvcBeyondFourRunsAStartWaitsForAPlace
  - go:backend/internal/ingestsvc::TestSvcMainIsMadeOnceAndNotWithoutAnID
  - go:backend/internal/ingestsvc::TestSvcTheRunsAreListedAndAClosedServiceStartsNothing
  - go:backend/internal/ingestsvc::TestSvcTheSafeguardsAStartAcceptsAreGivenToTheGuardOfItsRun
  - go:backend/internal/ingestsvc::TestSvcTheSameNameTakesOverAtOnceAndAnotherOnceTheLeaseRanOut
  - go:backend/internal/ingestsvc::TestSvcWhatTheRecordRefusesOnTheWayOfAStartIsTheErrorOfTheStart
test_change_reason: 본문을 고친 테스트는 하나뿐이다. TestEveryOperationAsksForTheRoleItDeclares는 operator 역할을 요구하는 경로(새 시작과 취소)의 사례를 더했다(익명 401, 수집 전용 계정과 읽기 역할 403). 기존 사례와 단언은 그대로이고 단언이 하나 늘었다(9개에서 10개). 나머지 39개는 본문과 단언을 한 줄도 고치지 않았다. 그 가운데 httpapi의 테스트들은 사례 표(pathSamples, requestSamples)가 새 경로 여섯의 사례를 더했고(기존 항목은 그대로) 새 테스트 파일이 더한 선언(서비스의 가짜가 가진 Start, Get, List, Cancel, Sources, Source)이 같은 이름의 호출로 닿으며, ingestsvc의 테스트들은 새 테스트 파일의 Begin, Close, Defined 메서드가 같은 이름으로 닿아서 지문의 기대값 목록이 바뀌었다(지문은 이름으로 따라가며 넓게 잡는다). 줄어든 기대값이나 단언은 없고 사례만 늘었다. 새 테스트의 도우미 메서드는 접두(ir, isr)를 붙여 닿는 범위를 줄였고, 서비스의 인터페이스가 정한 이름만 남았다.
decision_hash: 61893aa0771644fc
amended_by:
  - adr: "0150"
    what: 결정 5의 accept가 받는 코드(computation_rules_changed가 더해진다)
  - adr: "0154"
    what: 결정의 경로 목록과 실행의 응답(레코드 문제의 경로와 실행 응답의 guard를 더한다)
  - adr: "0214"
    what: 결정 11의 server.ingest_disabled를 server.feature_disabled로 바꾼다
---
# ADR-0135 수집 실행과 소스의 REST 경로

## 맥락

서버의 수집 실행 서비스([ADR-0134](0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md))는 들어와 있었으나 밖에서 부를 길이 없었다. 바깥의 스케줄러(쿠버네티스 CronJob 등)와 사람이 실행을 시작하고, 읽고, 취소하려면 REST의 경로와 계약, 문제 코드, 권한, 감사가 필요하다. 이 변경은 I-8의 마지막 조각 I-8d이고 설계 책임자의 결정은 I-8의 D4(일정은 서버 안에 두지 않고 바깥 스케줄러가 시작을 부른다), D5(시작 요청의 `accept`), D7(취소 요청은 기록에 남는다)이다. 확인(`:confirm`), 버림(`:discard`), 문제 샘플(`/samples`), 정의와 시크릿을 쓰는 REST, 화면은 이 변경의 범위가 아니다.

## 결정

1. **경로 여섯.** 모두 `-source-ingestion`으로 뜬 서버에서만 일한다.

   | 경로 | 역할 | 답 |
   |---|---|---|
   | `POST /v1/sync-runs` | `operator`(`run_sources`) | 202, `Location: /v1/sync-runs/{번호}`, 실행. `Idempotency-Key` 필수 |
   | `GET /v1/sync-runs` | 읽기 | 실행 목록(최신순). 필터링 `kg`, `source_id`, `stage` |
   | `GET /v1/sync-runs/{run_id}` | 읽기 | 실행 하나 |
   | `POST /v1/sync-runs/{run_id}:cancel` | `operator` | 202, 실행 |
   | `GET /v1/sources` | 읽기 | 소스 목록. 필터링 `adapter`, 정렬 `name` |
   | `GET /v1/sources/{source_id}` | 읽기 | 소스 하나 |

   읽기의 역할은 `ingester`를 뺀 모든 역할이다. 역할을 가리는 일은 서비스가 있는지 보기 전에 한다(권한이 없는 호출자에게 서버가 무엇을 돌리는지 알리지 않는다).
2. **실행의 모양은 저장된 값 그대로다.** `id`(정수), `kg`, `source_id`, `kind`(`full`), `trigger`(`manual`, `automatic`), `apply_mode`, `stage`(실행의 단계 열 가지: `receiving`부터 `settling`까지의 작업, 끝난 `succeeded`, `failed`, `canceled`, `discarded`), `started_at`, `updated_at`, `ended_at`, `end`(끝나지 않았으면 null. 끝났으면 `class`, `code`, `reason`), `accept`, `cancel_asked_at`, `report`(실행 보고 [ADR-0129](0129-runner-of-the-new-ingestion-flow-ends-leases-and-the-run-report.md)를 그대로. 건수와 코드뿐이다). 설계 문서의 낱말(`queued`, `running`, `full_read`, `apply: auto`)은 기록에 저장된 값과 달라서 계약이 기록의 낱말을 따르고 문서를 고친다([수집 서비스와 실행](../ingestion-service.md) 8절). **싣지 않는 것**: 실행을 쥔 서버의 이름, 임대 시각, 시도 번호, 소스의 값, 소스에 닿는 주소와 접속 정보, 시크릿의 이름과 값, 서비스 오류의 글. 뷰는 계약이 이름 붙인 필드만으로 만들어서 서비스가 필드를 더해도 계약이 이름 붙이기 전에는 나가지 않는다.
3. **소스의 모양.** `id`, `name`, `adapter`, `collector`, `disabled`, `datasets`(`id`, `name`, `kind`, `receive_mode`. 컬럼은 없다), `last_run`(번호, KG, 단계, 시작과 끝 시각. 어떤 KG에서든 가장 최근 실행, 없으면 null). 정의에 있고 매핑이 있는 소스만 나온다. 한 소스가 매핑 둘이면 한 번만 나온다. 읽을 때 시크릿도 키도 열지 않고 이름도 풀지 않는다(`Catalog.Defined`).
4. **시작.** 본문은 `kg`, `source_id`, `accept`이다. 순서: 역할 → 서비스가 있는지 → 본문과 `Idempotency-Key` → 필드(`kg`, `source_id`가 있고 소스 id의 꼴이 맞는가) → 서비스의 `Start` → 감사 한 줄(`sync_run_started`: 누가, 번호, KG, 소스, `accept`) → 실행을 읽어 202. 같은 키와 같은 본문은 같은 202를 `Location`까지 다시 준다(`Idempotent-Replayed: true`). 키는 서버 프로세스 메모리에 10분 있다.
5. **`accept`(D5).** 서비스는 안전장치의 이유 코드(`ingest.GuardCodes()`: `first_apply`, `definitions_changed`, `incomplete`, `mass_loss`)가 아닌 값을 `invalid_value`로 거절하고 `AcceptRefused(err)`가 그 거절만 알아본다. REST는 그것을 400 `invalid_input.accept_invalid`(`params.allowed`: 받는 코드)로 답한다. 시작의 다른 `invalid_value`는 `accept` 탓이 아니므로 이 코드가 아니다. **새 소스의 첫 실행은 `accept: ["first_apply"]`가 없으면 안전장치가 멈춰** `canceled`와 `end.code` `ingest_guard_stop`으로 끝난다(`ingest_guard_stop`은 문제 코드가 아니라 실행이 끝난 코드다). 안내서의 예가 그것을 보인다.
6. **취소.** 없는 실행은 404, 끝난 실행은 409 `conflict.state_not_allowed`(`params.stage`), 아니면 서비스의 `Cancel`(기록에 처음 요청한 시각을 한 번 남긴다. ADR-0134 결정 5) 뒤 감사 한 줄(`sync_run_cancel_asked`)과 202로 실행을 준다. 202는 실행이 끝났다는 뜻이 아니라 요청을 받았다는 뜻이다. 읽는 쪽은 `stage`가 끝난 단계가 될 때까지 읽는다.
7. **문제 코드 다섯.** 계약의 고정 목록과 `contract/problems.go`에 함께 더한다.

   | 코드 | 상태 | 뜻 |
   |---|---|---|
   | `invalid_input.accept_invalid` | 400 | `accept`가 안전장치의 이유 코드가 아니다(`params.allowed`) |
   | `conflict.ingest_run_open` | 409 | 그 소스에 끝나지 않은 실행이 있다(`params.run_id`: 서비스의 `ExistingRun`. 그 사이 끝났으면 번호가 없다) |
   | `conflict.ingest_config_error` | 409 | 정의, 시크릿, 키 때문에 시작하지 못한다. 운영자가 고치고 다시 시작한다(`params.code`만) |
   | `server.ingest_disabled` | 503 | 서버가 `-source-ingestion`으로 뜨지 않았다. 없는 경로가 아니고 서버의 상태라서 404가 아니다 |
   | `server.ingest_service_closed` | 503 | 서버가 내려가는 중이라 시작하지 않는다 |

   서비스의 다른 거절은 이미 있는 코드로 옮긴다: 없는 실행·소스·KG는 `not_found.resource`, 끝난 실행의 취소는 `conflict.state_not_allowed`, 일시적인 이유는 `server.unavailable`, 그 밖은 `server.internal`. 설정·일시·제품 실패의 글에는 파일 경로나 이름이 들 수 있어 응답에 싣지 않고 서버 로그에 응답의 `trace_id`와 함께 남긴다.
8. **권한과 `meta.allowed_actions`.** 실행의 응답은 취소가, 소스의 응답은 시작이 가능한지를 준다. 이유 코드는 기존 규칙이다(`forbidden.role`: 역할이 모자란다, `conflict.state`: 끝난 실행). 시작과 취소는 감사 로그에 한 줄씩 남는다.
9. **서비스 연결.** `adapter.http`는 서비스 하나를 포트(`httpapi.IngestService`)로 받아(`Config.Ingest`) `core.ingestsvc`만 새로 가져온다. 코어 `ingest`를 직접 가져오지 않으려고 서비스가 필요한 상수와 타입(`MaxPage`, `EndClass`, `StageNames`, `AcceptCodes`, 코드들)을 다시 내놓는다. 이를 위해 `harness/config/architecture.yaml`의 `adapter.http`의 `may_import`에 `core.ingestsvc`를 더한다(이 ADR의 `touches_protected`). 서버는 서비스를 `-source-ingestion`일 때만 만든다(ADR-0134 결정 10). 서비스가 만들어질 때 부르는 `ingestReady`를 이어 붙여(`holdService`) `runServer`가 서비스를 붙들고, 있을 때만 `Config.Ingest`에 넣는다(비어 있는 포인터를 인터페이스에 넣지 않는다). 잠긴 `serveSources`의 시그니처는 그대로다.
10. **서비스의 읽기 둘.** `Sources(ctx)`와 `Source(ctx, id)`는 정의의 소스와 마지막 실행 참조를 준다. 정의를 가볍게 읽는 방법(`Catalog.Defined`, cmd의 `sourceKit`이 준다)이 있으면 그것을 쓰고 없으면 `Begin`과 계획을 쓴다.
11. **서비스가 없는 서버의 답을 정한다.** 여섯 경로 모두 503 `server.ingest_disabled`(역할이 맞는 호출자에게). 계약의 사례 표는 보는 사람(viewer) 역할로 부르므로 읽기 넷은 503, 시작과 취소는 403이다.
12. **웹 호출 코드.** `pnpm web:gen-api`로 다시 만들어 커밋한다. 화면은 만들지 않는다.

## 이유

- 경로의 낱말이 기록에 저장된 값 그대로이면 두 가지 이름을 오가는 변환이 없고, 서비스와 계약이 어긋나는 일은 적합성 테스트(계약 ↔ 서비스의 코드 목록)가 막는다.
- 오류의 글을 응답에 싣지 않는 것은 정의와 시크릿을 읽는 오류의 글에 경로와 이름이 들 수 있어서다. 응답은 코드와 `trace_id`로 충분하고 운영자는 서버 로그를 본다.
- `server.ingest_disabled`를 404가 아닌 503으로 둔 것은 "경로가 없다"와 "이 서버가 그 일을 하지 않는다"를 구분하기 위해서다. 스케줄러는 후자일 때 재시도하지 않고 사람이 서버의 플래그를 고쳐야 한다.
- `adapter.http`의 가져오기를 하나만 넓히고 서비스가 필요한 이름을 다시 내놓으면 `core.ingest`의 내부(`RunReport`의 구현, 안전장치)가 `adapter.http`에 새지 않는다.

## 대안과 기각 사유

- **시작을 `POST /v1/sources/{id}:run`으로 한다.** 실행은 자원이고 목록과 읽기와 취소가 `sync-runs` 아래에 있다. 설계 문서가 이미 `POST /v1/sync-runs`를 정했다.
- **응답에 안전장치가 멈춘 이유(`counts.guard`)를 싣는다.** 서비스가 읽는 쪽에 그 이유를 아직 주지 않고, 값이 아닌 코드지만 응답의 모양을 새로 정해야 해서 이 변경에 넣지 않았다. 알려진 한계에 적는다.
- **서비스가 꺼진 서버에서 경로를 등록하지 않는다(404).** 스케줄러가 설정 오류와 경로 오류를 가르지 못한다. 기각.
- **`accept`의 이름 목록을 계약에 적지 않고 서비스에만 둔다.** 화면과 스크립트가 입력을 미리 고르려면 목록이 계약에 있어야 한다. 계약에 적고 서비스의 목록과 같은지를 테스트가 견준다.
- **총 개수를 준다.** 서비스에 개수를 세는 읽기가 없고 이 변경은 서비스에 읽기를 둘만 더한다. 기각(알려진 한계).

## 알려진 한계

- 안전장치가 멈춘 실행의 이유(`counts.guard`)를 REST로 읽을 수 없다. `end.code`가 `ingest_guard_stop`인 것까지만 안다.
- 실행 목록에 총 개수가 없고, 서비스가 쪽이 가득 찼을 때 다음 쪽 표시를 주므로 마지막 쪽이 가득 차면 `next_cursor`가 있고 그 쪽은 비어 있다(계약의 설명에 적었다).
- `Idempotency-Key`의 답은 서버 프로세스의 메모리에 10분만 있다. 서버가 다시 뜨면 같은 키가 새 시작이 될 수 있고, 그때는 같은 소스의 열린 실행이 409로 막는다.
- 시작은 `disabled`인 소스도 막지 않는다(서비스의 기존 동작). 응답에 `disabled`가 있어 호출자가 가를 수 있다.
- `fields`로 필드를 줄인 소스 목록은 전체 항목의 스키마에 맞지 않는다(기존 목록과 같다).
- 취소는 202이고 실행이 곧 끝나지 않을 수 있다(취소를 받는 단계는 실행기의 규칙, ADR-0129).
- 확인(`:confirm`)과 버림(`:discard`), 문제 샘플, 정의와 시크릿을 쓰는 REST, 화면은 아직 없다.

## 결과

- 요구사항 REQ-716~719. 고친 문서: [수집 서비스와 실행](../ingestion-service.md) 8·9·12절, [서버 운영하기](../../guides/operate-the-server.md)(curl 시작·읽기·취소와 쿠버네티스 CronJob 주기 실행 예), [REST API](../rest-api.md)의 문제 코드 표, 기능별 경로와 자원의 표, ARCHITECTURE.md(`adapter.http`의 경로 수와 가져오기, 서비스 포트). 계약은 조각 `34-schemas-ingest`, `55-paths-ingest`와 `contract assemble`한 병합본이고 예정 경로 목록에서 여섯을 뺐다.
- 테스트: 세 적합성(서버가 내는 경로 = 계약, 답이 계약에 맞다, 역할이 선언대로다), 역할별 거절, 같은 키의 같은 실행, 같은 소스의 409와 열린 실행의 번호, 응답에 값과 시크릿과 소유자가 없음, 서비스가 꺼진 서버, 닫히는 서버(`ingest_service_closed`), 없는 실행과 소스, 알 수 없는 `accept`의 400, 실제 서버(PostgreSQL)에서 시작·재생·충돌·읽기·목록·취소·안전장치 정지와 첫 실행의 `first_apply`.
- 스키마와 마이그레이션은 바꾸지 않았다.
