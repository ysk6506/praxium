---
title: ADR-0171 HTTP 소스의 실용성 결함 여섯 개 — 본문 페이지 넘김, 상수 컬럼, 준비 테이블 한도, JSON-RPC 인증 실패, 다음 명령 안내, 이름과 값의 목록
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/hpf_defs_test.go
  - backend/internal/httpsource/hpf_http_test.go
  - backend/cmd/praxium/hpf_cli_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0090-http-postgres-source-definitions-and-ingest-adapter-parts.md
updates_docs:
  - docs/design-docs/sources-and-adapters.md
  - docs/guides/ingest-definitions.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0090"
    what: 경로의 문법에서 [?이름=값]을 아직 지원하지 않는 표기에서 컬럼 경로가 읽는 표기로
amends_tests:
  - go:backend/internal/ingest::TestAdpPathGrammar
  - go:backend/internal/httpsource::TestTheRequestIsMadeInOnePlaceWithTheTwoMethodsAndNoOtherNetworkCodeIsImported
  - go:backend/internal/httpsource::TestTheValuesOfASecretAreTakenOutInOneFileAndNothingIsLoggedOrPrinted
  - go:backend/internal/ingest::TestFlwACanceledRunEndsBeforeItsApplyAndBetweenItsChunksAndGoesOnToItsEndOnceItsApplyIsComplete
  - go:backend/internal/ingest::TestFlwACleaningTakenOverConfirmsTheGraphOnlyWhenItsFirstJobIsLeftAndVolatileValuesBeginAgain
  - go:backend/internal/ingest::TestFlwAFailedRunEndsByTheClassOfItsErrorWithItsApplyAbandonedAndIsNotEndedOnceItsApplyIsComplete
  - go:backend/internal/ingest::TestFlwARunGoesThroughTheStepsAndTheStagesInTheOrderOfTheDesign
  - go:backend/internal/ingest::TestFlwARunTakenOverGoesOnFromTheStepItsRecordSaysAndDoesNotBeginAStepThatIsPastAgain
  - go:backend/internal/ingest::TestFlwARunWaitsAtTheGateWithoutReceivingAgainAndIsLeftWhenEveryWaitFindsItTaken
  - go:backend/internal/ingest::TestFlwAServerThatGoesDownOrLostTheRunLeavesItAndARunThatIsOverOrWaitsIsLeftToo
  - go:backend/internal/ingest::TestFlwTheRunnerRefusesWhatItIsNotGivenAndLeavesARunWhoseRecordItCannotReadOrWrite
  - go:backend/internal/ingest::TestFlwTheRunnerWaitsForTheLeaseOfTheKGAndHeadsThatMovedAndTheGuardStopsARunBeforeItsApply
  - go:backend/internal/ingest::TestFlwTheWaitHasDefaultsAndStopsWhenTheServerGoesDown
  - go:backend/internal/ingest::TestGrdADiscardEndsTheRunAndMarksItsSourceOnceItsApplyIsCompleteAndTakesBackChunksApplied
  - go:backend/internal/ingest::TestGrdTheRunnerGivesTheSafeguardsTheDatasetsOfTheSourceAndEndsARunTheyStopWithTheirCodeAndReasons
test_change_reason: 실제 API 수집에서 배열의 원소를 이름으로 골라 읽어야 해서 [?이름=값]을 구현한다. 이 테스트는 a[?kind=x]를 아직 읽지 않는 표기로 거절하는지 묻는데, 이제 읽는 표기이므로 그 사례를 읽히는 사례로 옮기고 닫히지 않은 형태 넷을 거절 사례에 더했다. 사례는 줄지 않았고 [*]를 거절하는 단언은 그대로다. 나머지 키는 본문이 쓰는 비테스트 코드가 바뀐 것이다. 실행기의 받는 단계(flow_stages.go의 receive)가 한도를 넘은 실행을 끝내는 길을 더했고, 안전장치의 이유(GuardReason)에 숫자 둘을 더했으며, HTTP 어댑터의 소스 파일이 바뀌어 소스를 읽는 구조 테스트 둘의 입력이 달라졌다. 이 테스트들의 사례와 단언은 바꾸지 않았다.
decision_hash: f691aa574cc69ab3
amended_by:
  - adr: "0239"
    what: 요청 본문의 폼 인코딩과 목록 값을 더한다(결정 3)
---
# ADR-0171 HTTP 소스의 실용성 결함 여섯 개

## 맥락

실제 API를 수집해 보니 HTTP 소스가 쓸 수 없는 모양이 여섯 있었다. 페이지 값을 요청 본문에 실어야 하는 API(POST 검색, JSON-RPC), 응답에 없는 고정 값, 아주 큰 실행의 준비 테이블, HTTP 200으로 오는 JSON-RPC의 인증 실패, 다음에 칠 명령의 안내, "이름: 값"의 목록에서 값 하나 고르기이다.
기존 정의는 모두 그대로 돌아야 한다.

## 결정

1. **페이지 값의 위치 `pagination.params_in`(`query`가 기본, `body`).** `page`, `offset`, `cursor`가 읽는다. `body`면 `page_param`, `offset_param`, `size_param`, `cursor_param`은 본문 안의 경로(`params.page`)이고 없는 객체는 만든다. 번호와 크기는 JSON의 숫자, 소스가 준 커서는 글자이다. 정의가 쓴 본문과 겹치거나 서로 안팎이 되는 경로, 객체가 아닌 값을 지나는 경로, POST가 아닌 요청은 정의 오류이다. `cursor_in: body`는 그대로 돌고(이름 하나가 키 하나), `params_in`과 다르게 적으면 오류이다.
2. **상수 컬럼 `columns[].value`.** HTTP와 PostgreSQL의 컬럼에만 쓰고 `paths`와 함께 쓸 수 없다. 행은 레코드를 읽지 않고 이 값을 가진다.
3. **실행이 받는 동안 준비 테이블에 넣는 바이트의 한도 `limits.max_stage_bytes`(기본 8 GiB).** 실행이 실제로 쓰는 임시 디스크는 받는 단계의 준비 테이블(`StagePage`를 페이지마다 한 번의 COPY로 넣는다)이다. 파일로 내리는 스풀은 없다. 바이트는 행의 글자 길이와 행마다 64바이트이다. 한도를 넘게 하는 페이지는 넣지 않고 실행을 `canceled`(`ingest_guard_stop`)로 끝내며 준비 테이블을 비우고, 이유 `stage_limit`(`bytes`, `limit`)을 실행 기록의 `guard`에 남긴다. 받는 도중에 끝나므로 `accept`로 넘길 수 있는 이유(`GuardCodes`)가 아니다. 다른 한도처럼 올리는 것은 연결을 바꾸는 변경이다.
4. **JSON-RPC 인증 실패의 분류.** 성공 상태의 응답에서 레코드를 못 찾고 본문에 `error.code`나 `error.message`가 있으면, 코드가 401·403이거나 메시지에 인증 거절의 말(`unauthorized`, `forbidden`, `permission denied`, `invalid token` 등)이 있을 때 `auth_failed`, 그 밖은 `request_rejected`이다. 말에는 코드의 숫자만 넣고 소스의 메시지는 넣지 않는다. 분류 규칙을 정의에서 지정하는 것은 하지 않았다(필요가 보이면 더한다).
5. **다음 명령의 안내.** `ingest init`의 끝에 HTTP나 PostgreSQL 소스를 서버에 올리고(`ingest import -endpoint`) 실행을 시작하는(`POST /v1/sync-runs`) 단계를 더한다. `ingest import`가 그런 소스를 저장하면 "`ingest run`은 파일만 읽는다"는 줄 대신 같은 안내를 낸다. 파일 소스의 출력은 그대로이다.
6. **경로의 `[?이름=값]`.** 컬럼 경로가 읽는다(`property[?name=summary.guest.ipAddress].value`). 값은 글자 그대로 맞추고 따옴표로도 적을 수 있다. 원소가 없으면 값 없음이고 둘 이상이면 그 레코드는 `unreadable_line`(이유 `ambiguous_path`)이다. 응답을 읽는 도중에 꺼내는 자리(`records_path`, `total_path`, `next_cursor_path`, `next_path`, 토큰의 경로)는 아직 읽지 않고 `source.path.unsupported`로 거절한다. 단계는 문자열 하나로 `Path`에 담는다(NUL로 시작하는 이름은 쓸 수 없다).

## 이유와 대안

- `cursor_in`을 넓히지 않고 `params_in`을 더한 것은 `cursor_in`의 이름이 키 하나라는 옛 뜻을 지키기 위해서이다.
- 한도를 `accept`의 이유로 하지 않은 것은 이미 멈춘 뒤에는 넘길 것이 없기 때문이다. 대안인 "받은 만큼 적용"은 불완전한 데이터로 객체를 닫을 위험이 있어 기각했다.
- 요구사항은 REQ-1171부터 REQ-1176이다.
