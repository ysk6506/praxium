---
title: ADR-0139 명령줄 수집과 local을 PostgreSQL 위의 새 흐름으로 — 플래그, 실행의 주인, 출력, 엑셀과 조직 속성의 거절, 표준 모델 고정
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/cmd/praxium/irp_run_test.go
  - backend/cmd/praxium/ingest_test.go
  - backend/cmd/praxium/ingestkeep_test.go
  - backend/cmd/praxium/local_test.go
  - backend/cmd/praxium/modelstart_test.go
  - backend/internal/pgingest/prb_read_test.go
  - backend/internal/model/smf_frozen_test.go
touches_protected:
  - harness/config/test-lock.json
  - AGENTS.md
  - .github/workflows/release.yml
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-ingestion-usability.md
  - docs/product-specs/requirements-web-cli-release.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-model-storage.md
  - docs/design-docs/adr/0040-excel-workbook-source-read-with-the-standard-library.md
  - docs/design-docs/adr/0041-cli-usability-local-mode-and-keeping-ingestion-results.md
  - docs/design-docs/adr/0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md
updates_docs:
  - README.md
  - AGENTS.md
  - ARCHITECTURE.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/guides/org-model.md
  - docs/guides/release.md
  - docs/design-docs/ingestion.md
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/temporary-console.md
  - docs/exec-plans/active/plan.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-ingestion-usability.md
  - docs/product-specs/requirements-web-cli-release.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-model-storage.md
amends_tests:
  - go:backend/cmd/praxium::TestACSVInALocalCodePageStopsInspectAndRunWithWhatToDo
  - go:backend/cmd/praxium::TestACutListOfUndeclaredColumnsSaysHowManyThereAre
  - go:backend/cmd/praxium::TestARenamedOrgPropertyKeepsItsOldNameInMappingsAndADeprecatedOneIsRefused
  - go:backend/cmd/praxium::TestAReportThatHoldsOnlyItsFirstProblemsSaysSo
  - go:backend/cmd/praxium::TestATabSeparatedFileIsSaidToNeedTheDelimiterAndReadWithIt
  - go:backend/cmd/praxium::TestAWorkbookWithoutTheSheetFailsTheRunAndSaysWhichSheetsItHas
  - go:backend/cmd/praxium::TestAllThreeStartsRefuseDefinitionsThatCannotBeUsedAndSayHowToGoOn
  - go:backend/cmd/praxium::TestFilesThatAreNoWorkbookGiveAClearErrorWhateverTheyAreNamed
  - go:backend/cmd/praxium::TestGlobalFlagsMayFollowTheCommand
  - go:backend/cmd/praxium::TestImpStoresTheDocumentsBesideTheOrgPropertiesAndAgainChangesNothing
  - go:backend/cmd/praxium::TestIngestDataDirKeepsTheKGAndTheStateAcrossRuns
  - go:backend/cmd/praxium::TestIngestDataDirRefusesAFolderThatDoesNotFitItsState
  - go:backend/cmd/praxium::TestIngestDataDirRefusesALockedOne
  - go:backend/cmd/praxium::TestIngestHelpPointsToTheGuideAndExplainsTheSummaryLines
  - go:backend/cmd/praxium::TestIngestInitWritesExamplesThatRunAndSaysWhatToTypeNext
  - go:backend/cmd/praxium::TestIngestRunExitCodesAndTheLastLine
  - go:backend/cmd/praxium::TestIngestRunHelpExplainsTheOutputAndTheExitCodes
  - go:backend/cmd/praxium::TestIngestRunListsAtMostTwentyProblems
  - go:backend/cmd/praxium::TestIngestRunReadsAWorkbookAndShowsWhereWhatWentWrongIs
  - go:backend/cmd/praxium::TestIngestRunReadsFilesAndSecondRunChangesNothing
  - go:backend/cmd/praxium::TestIngestRunRefusesWhatItCannotRun
  - go:backend/cmd/praxium::TestIngestRunReportsBadRows
  - go:backend/cmd/praxium::TestIngestRunSaysWhatItDidNotCollectAndWhetherItKeptTheResult
  - go:backend/cmd/praxium::TestIngestRunShowsTheRowsThatOnlyLostACellAndTheObjectsThatWait
  - go:backend/cmd/praxium::TestIngestRunStopsAtALimitOfTheSourceAndNamesIt
  - go:backend/cmd/praxium::TestIngestVerdictLineIsGrammatical
  - go:backend/cmd/praxium::TestInspectDraftsASourceThatRunsOnceTheNaturalKeyIsChosen
  - go:backend/cmd/praxium::TestLocalChecksThePortBeforeAnythingAndRefusesBadArguments
  - go:backend/cmd/praxium::TestLocalExplainsABuildWithoutTheWebUI
  - go:backend/cmd/praxium::TestLocalSaysWhatToDoWhenThereIsNothingToServe
  - go:backend/cmd/praxium::TestLocalServesMCPWithTheTokenOfTheRun
  - go:backend/cmd/praxium::TestLocalServesTheKGOfAFolderWithoutMakingUpData
  - go:backend/cmd/praxium::TestLocalTokenIsNewEveryRunAndOnlyInTheAddress
  - go:backend/cmd/praxium::TestLocalWarnsForANonLoopbackAddress
  - go:backend/cmd/praxium::TestLocalWithMCPOffAnswersJSON404
  - go:backend/cmd/praxium::TestOrgPropertiesGoFromTheFileThroughIngestionToQueriesAndSurviveARestart
  - go:backend/cmd/praxium::TestTheExamplesGiveTheirServersAnIdentifierThatFindsThem
  - go:backend/cmd/praxium::TestTheGuideThatInitWritesSpeaksOfTheNewBehaviour
  - go:backend/cmd/praxium::TestTheSummaryLineCountsTheRowsSkippedForHavingNoKey
  - go:backend/cmd/praxium::TestTheSummaryLineSaysHowManyHiddenRowsAndColumnsWereRead
  - go:backend/cmd/praxium::TestTheTableFormShowsNestedValuesAndTheJSONFormIsUnchanged
  - go:backend/cmd/praxium::TestUndeclaredColumnsComeAfterTheProblemsAboutTheData
test_change_reason: 설계 책임자의 결정(I-7 결정 4)으로 ingest run과 local이 데이터 폴더의 파일 스토어와 옛 실행기 대신 PostgreSQL 위의 새 흐름(실행기, 실행 서비스, 명령줄 정책)으로 돈다. 그래서 출력의 줄과 항목(collected·received·changed=true 대신 coverage·records·diff rows), 결과를 남기는 자리(데이터 폴더 대신 데이터베이스), local의 플래그(-store-dsn-file)가 바뀌었다. 제품 책임자의 결정으로 1차 클로즈드 베타는 엑셀 워크북을 수집하지 않고 표준 모델만 쓴다(2026-12-02). 테스트마다 무엇이 그대로이고 무엇이 강해지거나 결정으로 바뀌었는지는 본문의 표에 있다. 데이터 폴더의 KG와 상태가 어긋난 경우를 다루던 테스트 하나와 엑셀 수집 테스트 넷은 그 경우가 없어져 지웠다.
amends:
  - adr: "0041"
    what: 결정 3의 수집 결과를 데이터 폴더에 남기기, 결정 6의 local이 폴더의 KG를 파일 스토어로 여는 것, 결정 7의 릴리스 확인 흐름(ingest run -data-dir)
  - adr: "0040"
    what: 결과의 ingest run이 parser xlsx 데이터셋을 읽는다는 부분 — 1차 클로즈드 베타는 읽기 전에 거절하고 inspect만 남는다
  - adr: "0134"
    what: 결정 2의 시작 순서 — KG를 고르거나 만들기 전에 조직 속성이 든 모델을 거절한다(1차 클로즈드 베타)
decision_hash: e8704fad8c1d3485
amended_by:
  - adr: "0146"
    what: 결과의 알려진 한계(정의를 고친 실행에도 수신 단계의 문제 줄이 남는다)
  - adr: "0156"
    what: 결정 8의 조직 속성이 든 모델의 거절(걷는다)과 결정 10의 local이 표준 모델만 받는다는 것
  - adr: "0202"
    what: 1차 베타 `local`의 수집 기본값과 `local`의 키와 입력 폴더 위치를 하지 않는다
---
# ADR-0139 명령줄 수집과 local을 PostgreSQL 위의 새 흐름으로 — 플래그, 실행의 주인, 출력, 엑셀과 조직 속성의 거절, 표준 모델 고정

## 맥락

새 흐름의 실행기([ADR-0129](0129-runner-of-the-new-ingestion-flow-ends-leases-and-the-run-report.md)), 안전장치와 명령줄 정책([ADR-0130](0130-safeguards-source-marks-computation-of-everything-and-the-discard.md)), 정의 가져오기와 `CompileSet`([ADR-0132](0132-import-of-definitions-key-generation-and-a-named-key-link.md)), 서버의 실행 서비스([ADR-0134](0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md))와 끝에서 끝까지의 적합성 테스트([ADR-0131](0131-end-to-end-check-of-the-new-flow-and-the-frozen-old-comparisons.md))가 들어왔다. 그런데 사람이 치는 `praxium ingest run`과 `praxium local`은 아직 옛 길이었다. 옛 `Runner`가 메모리에서 돌고, `-data-dir`이면 데이터 폴더의 내장 파일 스토어에 KG를 두고 수집 상태를 `ingest-state.json`에 적었다([ADR-0041](0041-cli-usability-local-mode-and-keeping-ingestion-results.md) 결정 3·6). 설계 책임자의 결정(I-7 결정 4)은 명령줄도 서버와 같은 새 흐름으로 PostgreSQL 위에서 돌게 하는 것이다. 나눔에서 이 변경은 I-7d1b다. 옛 코드의 삭제는 1차 클로즈드 베타 뒤다.

그 사이 제품 책임자가 정한 것이 셋 있다.

- **1차 클로즈드 베타는 엑셀 워크북을 수집하지 않는다.** 새 흐름의 파일 어댑터는 CSV와 JSON Lines만 읽는다.
- **1차 클로즈드 베타는 표준 모델만 쓴다(2026-12-02).** PostgreSQL의 KG는 만들 때의 모델 해시에 묶이고([ADR-0085](0085-new-kg-storage-implementation-decisions-and-the-schema-plan-unit.md) 결정 6), 저장소는 표준 모델만 안다. 그래서 조직 속성이 든 모델로는 `main`을 만들 수 없다(ADR-0134의 결과). 이 길을 여는 일(과 모델이 바뀐 KG를 여는 일)은 따로 설계하고 베타 뒤에 구현한다.
- **표준 모델은 고치지 않는다. 조직에 필요한 것은 조직 속성으로 더한다(kg-model.md 13.1, [ADR-0050](0050-org-properties-as-overlays-in-the-model.md)). 베타 동안 표준 모델의 해시를 얼린다.** 표준 모델의 해시가 바뀐 판을 내면 그 전에 만든 KG가 모두 `schema_mismatch`로 열리지 않고, 푸는 명령이 없다.

## 결정

1. **`ingest run`의 플래그.** `-store-dsn-file <파일>`(필수. 연결 문자열은 파일에서만 읽고 어디에도 출력하지 않는다. `api serve -store postgres`와 같은 도우미), `-source`, `-mapping`, `-input <데이터셋>=<파일>`(여럿), `-kg`(기본 `main`, 없으면 만든다), `-data-dir`(정의의 폴더, 2), `-accept <코드,…>`(4), `-json`, `-times N`, `-fail-on-problem`. 없는 `-store-dsn-file`은 명령줄 오류(종료 코드 2)이고 "데이터 폴더는 이제 KG를 담지 않는다"고 말한다. 조립은 `ingestpgcheck`의 것과 같다: 파일 어댑터(`filesource.PageSource`), 실행 서비스(`ingestsvc`), 실행 기록(`pgingest.Store`), KG 저장소(`pgstore`), 명령줄 정책(`CommandLinePolicy`).
2. **`-data-dir`의 뜻.** 이제 KG가 아니라 정의(소스, 매핑, 조직 속성)의 폴더다. 주면 두 문서를 먼저 그 폴더의 정의 저장소에 저장하고(`ingest import`와 같은 길, REQ-476) 저장된 모든 소스와 매핑을 `CompileSet`으로 함께 컴파일해 묶음을 만든다. 없으면 두 파일만으로 묶음을 만들고, 정의에 없는 소스가 붙은 KG는 거절한다(그 소스의 정의가 없어 계산이 틀린다). 옛 `ingest run`이 남긴 `ingest-state.json`이 있는 폴더는 그 파일을 읽지 않는다고 한 줄로 알린다(옮기는 길은 두지 않는다. 같은 파일을 다시 수집하면 된다).
3. **실행의 주인과 이어 하기.** 명령줄의 주인은 `praxium-cli@<컴퓨터 이름>`이다. Ctrl-C는 실행을 끝내지 않고 남긴다(종료 코드 1, "같은 컴퓨터에서 같은 명령을 다시 하면 이어서 한다"). 같은 소스에 끝나지 않은 실행이 있으면 그 주인이 자기 이름이면 곧바로 이어받고, 서버나 다른 컴퓨터의 것이면 거절하고 임대가 끝나면 이어받을 수 있다고 말한다.
4. **안전장치.** 명령줄 정책대로 대량 소실과 "데이터셋이 모두 빠짐"(불완전)만 멈추고, 첫 적용과 정의가 바뀐 뒤의 첫 적용은 멈추지 않는다. 멈춘 실행은 이유와 수(`guard mass_loss stop=true type=… closed=… live=…`)를 보이고 종료 코드 1이며, 확인한 사람이 `-accept mass_loss`(쉼표로 여럿)로 넘긴다. 이름은 정책의 이유 코드 그대로다. 모르는 코드는 명령줄 오류다.
5. **출력(설계 책임자의 결정 (가)).** 사람이 읽는 줄은 실행 보고(`RunReport`)를 그대로 옮긴다: 실행 줄(`ingest run=N source=… kg=… end=… at=…`), 데이터셋마다의 줄(coverage, 쪽, 레코드, 읽지 못함, 건너뜀, 비교의 수), 식별·확장·재계산·링크·격리의 수, 차이의 줄, 문제의 수, 경고, 안전장치의 이유. 그 뒤에 그 소스의 레코드 문제 앞 20줄(종류, 데이터셋, 키, 필드, 이유)을 읽기 포트 하나(`pgingest.Store.SourceProblems`, 한 번에 1000개까지)로 읽어 보이고, 남은 수를 한 줄로 말한다. `undeclared_column`은 세기만 하고 줄로 보이지 않는다. `-json`이면 같은 내용이 실행마다 JSON 하나다. 마지막 줄은 문제 수의 요약과 결과를 보는 명령(`praxium local -store-dsn-file …`)이다. 종료 코드는 0·1·2·20 그대로다.
6. **파일의 첫 쪽 확인.** 실행 전에 `-input`의 파일마다 첫 쪽을 읽어 본다. 정의의 컬럼이 머리글에 없으면 그 데이터셋은 이번에 읽지 않는다고 알리고(`shape_changed`), 읽을 수 없는 파일(UTF-8이 아님, 구분자)은 데이터베이스에 닿기 전에 무엇을 하면 되는지와 함께 실패한다. 새 흐름은 그런 실패를 실행의 분류 문장으로만 남기므로, 사람에게 하던 안내를 잃지 않으려는 것이다.
7. **엑셀의 거절.** 소스에 `parser: xlsx` 데이터셋이 있으면 아무것도 읽기 전에 `ingest_workbook_not_read`로 거절하고 "시트를 CSV UTF-8로 저장해 csv로 읽으라"고 말한다. `ingest inspect`는 그대로 워크북을 보여 주고, `ingest init`의 엑셀 예제는 살펴보기용으로 남는다.
8. **조직 속성이 든 모델의 거절(제품 책임자의 결정 (B)).** 코드와 문장은 `core.ingest` 한 곳(`CodeModelNotStandard = ingest_model_not_standard`, `RequireStandardModel`)에 두고, 분류는 설정(`config`)이다. `ingest run`은 정의를 컴파일한 뒤(매핑의 오류가 먼저 나온다) 파일을 읽거나 정의를 저장하기 전에, `local`은 시작할 때, 실행 서비스는 KG를 고르거나 `main`을 만들기 전에 같은 것을 쓴다. 그래서 REST의 시작 요청은 기존 설정 오류의 갈래로 이 코드를 받는다. 저장소의 문장(`the definition set of the KG is not the model the server holds`)은 사용자에게 나가지 않는다. 조직 속성의 정의, 검사, 저장, 컴파일까지는 그대로다.
9. **표준 모델 고정(제품 책임자의 결정).** 표준 모델은 1차 클로즈드 베타 동안 고치지 않는다. 조직에 필요한 것은 사용자가 조직 속성으로 더한다. PostgreSQL의 KG는 만들 때의 모델 해시에 묶여서, 표준 모델의 해시가 바뀐 판을 내면 기존 KG가 모두 `schema_mismatch`로 열리지 않고 푸는 명령이 없기 때문이다. KG가 모델의 변경을 따라가는 설계는 베타 뒤다. 잠긴 테스트(`smf_frozen_test.go`)가 내장 표준 모델의 `model_version`(1), 모델 해시(`2d42f2f3…74a6bf`), 번호의 해시(`3b9b3505…eb6f1e`)를 얼린 값과 견주고, 다르면 이유와 길을 말하며 실패한다. 번호의 해시도 얼린다: 행이 번호로 속성과 타입을 가리키므로 번호가 바뀌어도 기존 KG를 읽지 못한다. 이름, 표시 이름, 설명은 해시에 들지 않으므로 막지 않는다(같은 파일의 둘째 테스트가 확인한다). 이 값을 바꾸려면 그 테스트를 `amends_tests`에 적는 새 결정이 필요하고, 그것이 장치다.
10. **`local`.** `praxium local -store-dsn-file <파일> [-data-dir <정의 폴더>] [-addr] [-mcp=false]`는 그 데이터베이스의 KG `main`을 읽기만 하며 낸다. 토큰, 루프백 경고, 웹 UI가 없는 빌드의 안내는 그대로다(`serveSession`). `main`이 없거나 첫 실행이 끝나지 않았으면 `ingest run -store-dsn-file`을 하라고 안내한다. **소스는 실행하지 않는다**(REQ-444의 "`local`에서 소스 수집은 기본 켜짐"은 1차 클로즈드 베타에서 쓰지 않는다. 플래그도 두지 않는다). 수집은 `ingest run`의 일이고, `local`이 도는 동안에도 `ingest run`을 할 수 있다.
11. **릴리스 확인.** `scripts/release-smoke.sh`는 `scripts/with-postgres.sh`가 띄운 버리는 PostgreSQL에서 CSV 예제를 `ingest run -store-dsn-file`로 수집하고 `local -store-dsn-file`의 API가 그 객체를 주는지 본다(엑셀은 `inspect`만). 제품 책임자가 허락해서 `.github/workflows/release.yml`의 `build` 작업에 그 앞 단계 하나(`scripts/ci-install-postgres.sh`)를 더하고 확인 단계를 `scripts/with-postgres.sh`로 감쌌다. 권한, 액션, 시크릿, 다른 단계(이미지를 만드는 단계 포함)는 바꾸지 않았다.

### 바뀌거나 지운 잠긴 테스트

모두 `backend/cmd/praxium`의 것이다. "같음"은 단언의 뜻이 그대로이고 새 출력의 이름으로 옮긴 것, "강함"은 단언이 늘어난 것, "결정"은 위 결정으로 뜻이 바뀐 것이다.

| 테스트 | 무엇이 바뀌었나 | 판정 |
|---|---|---|
| `TestIngestRunReadsFilesAndSecondRunChangesNothing` | 실행 둘이 따로 찍히고, 첫째는 객체 10·링크 8과 Rack 추가와 서버 데이터셋 레코드 3, 둘째는 `diff rows=0`과 `end=succeeded`를 각각 단언한다(전에는 출력 전체에 문자열이 있는지만 봤다) | 강함 |
| `TestIngestRunReportsBadRows` | `missing_identity`의 수와 줄에 키(`key=SV-1`)까지 단언한다. 옛 `unused=` 대신 새 비교 수 `unchanged=` | 강함 |
| `TestIngestRunRefusesWhatItCannotRun` | 사례가 그대로 남고 "데이터베이스 없음"(종료 코드 2)이 더해졌다 | 강함 |
| `TestIngestRunListsAtMostTwentyProblems` | 25개 가운데 20줄과 남은 5개의 줄. 문장이 "그 소스의 레코드가 가진 문제"로 바뀌었다 | 같음 |
| `TestIngestRunExitCodesAndTheLastLine`, `TestIngestVerdictLineIsGrammatical` | 0·20과 마지막 줄의 단언 그대로, 마지막 줄의 결과 위치가 데이터베이스로 | 같음 |
| `TestIngestRunHelpExplainsTheOutputAndTheExitCodes` | 도움말이 새 출력의 항목과 `-store-dsn-file`, `-accept`, 종료 코드를 설명한다 | 같음 |
| `TestIngestRunSaysWhatItDidNotCollectAndWhetherItKeptTheResult` | `-input` 없는 데이터셋 알림 그대로, "결과를 남기지 않았다" 대신 데이터베이스의 KG와 `local` 명령 | 결정(결과는 늘 남는다) |
| `TestIngestDataDirKeepsTheKGAndTheStateAcrossRuns` | 같은 단언(두 번째 실행 차이 0, 한 시간 간격 세 번은 닫지 않고 25시간 뒤 닫음)을 데이터베이스에서. 상태 파일이 있는지 보던 줄은 뺐다 | 결정(상태는 데이터베이스) |
| `TestIngestDataDirRefusesALockedOne` | 다른 프로세스가 잠근 정의 폴더를 알리고 실행을 하지 않는다 | 같음 |
| `TestIngestDataDirRefusesAFolderThatDoesNotFitItsState` | 삭제. 데이터 폴더에 KG와 상태가 함께 있지 않아 어긋날 일이 없다 | 결정 |
| `TestIngestRunShowsTheRowsThatOnlyLostACellAndTheObjectsThatWait` | 틀린 값 하나가 객체를 막지 않고(객체 2, 링크 2) 문제 줄에 키와 필드가 있다 | 강함 |
| `TestIngestInitWritesExamplesThatRunAndSaysWhatToTypeNext` | CSV 예제가 문제 없이 돌고(객체 10, 링크 8), 엑셀 예제는 읽기 전에 거절되고 살펴보기는 된다 | 결정(엑셀) |
| `TestTheExamplesGiveTheirServersAnIdentifierThatFindsThem` | 식별자의 세 표기(콜론, 하이픈, 붙여 씀)로 찾기를 CSV 서버로. 엑셀 서버의 둘은 CSV 서버로 바꿨다 | 결정(엑셀) |
| `TestACSVInALocalCodePageStopsInspectAndRunWithWhatToDo` | 같은 안내("not UTF-8", 데이터셋 이름)를 데이터베이스에 닿기 전에 | 강함 |
| `TestATabSeparatedFileIsSaidToNeedTheDelimiterAndReadWithIt` | 쉼표로는 구분자 안내와 `shape_changed` 알림, 탭으로는 두 행 | 강함 |
| `TestInspectDraftsASourceThatRunsOnceTheNaturalKeyIsChosen` | 초안이 키를 고르면 돌아 객체 3 | 같음 |
| `TestIngestHelpPointsToTheGuideAndExplainsTheSummaryLines` | 안내서 경로와 새 항목, 엑셀을 수집하지 않는다는 말과 CSV로 저장하는 길 | 결정(엑셀) |
| `TestAWorkbookWithoutTheSheetFailsTheRunAndSaysWhichSheetsItHas`, `TestIngestRunReadsAWorkbookAndShowsWhereWhatWentWrongIs`, `TestIngestRunStopsAtALimitOfTheSourceAndNamesIt` | 삭제. 워크북을 수집하지 않는다(시트, 셀 주소, 시트 한도의 안내는 `inspect`와 `xlsx` 유닛의 테스트에 남는다) | 결정(엑셀) |
| `TestFilesThatAreNoWorkbookGiveAClearErrorWhateverTheyAreNamed` | `inspect`의 다섯 사례 그대로, `run`은 읽기 전에 엑셀 거절 | 결정(엑셀) |
| `TestTheSummaryLineSaysHowManyHiddenRowsAndColumnsWereRead` | 삭제. 숨은 행과 열은 워크북의 것이다 | 결정(엑셀) |
| `TestTheSummaryLineCountsTheRowsSkippedForHavingNoKey` | 건너뛴 행 수가 데이터셋 줄에 있다. 새 보고는 이유별로 나누지 않는다(`skipped`) | 결정(새 보고의 모양) |
| `TestTheGuideThatInitWritesSpeaksOfTheNewBehaviour` | `ingest init`이 쓰는 안내서가 말해야 하는 낱말 여섯 가운데 옛 보고의 `waiting_objects`(닫히기를 기다리는 객체 수)를 새 보고에서 그 자리의 낱말인 데이터셋 줄의 `unseen`(사라진 채 세는 레코드 수, 6절)으로 바꿨다. 나머지 다섯은 그대로 | 같음 |
| `TestACutListOfUndeclaredColumnsSaysHowManyThereAre`, `TestUndeclaredColumnsComeAfterTheProblemsAboutTheData` | `undeclared_column`은 수와 `ignore_undeclared_columns` 안내만 있고 줄이 없으며, 데이터의 문제 줄은 키와 함께 나온다 | 같음 |
| `TestAReportThatHoldsOnlyItsFirstProblemsSaysSo` | 20줄과 "480개 더(모두 500)" | 같음 |
| `TestOrgPropertiesGoFromTheFileThroughIngestionToQueriesAndSurviveARestart` | 제품 책임자의 결정(2026-12-02, 1차 클로즈드 베타는 표준 모델만)으로 단언이 바뀜: 조직 속성이 파일→수집→질의→다시 시작까지 이어지는 확인은 PostgreSQL KG가 조직 속성을 받을 때 되살린다. 지금은 속성이 저장되고, 두 번의 `ingest run`과 `local`이 같은 코드로 거절되며, 데이터베이스에 KG가 생기지 않았음을 단언한다 | 결정 |
| `TestARenamedOrgPropertyKeepsItsOldNameInMappingsAndADeprecatedOneIsRefused` | 같은 결정으로 단언이 바뀜(위와 같은 문장). 옛 이름과 새 이름의 매핑이 컴파일되어 모델 거절까지 가고(정의 오류가 아님), 물러난 속성은 정의 오류로 거절되는 단언은 그대로다 | 결정 |
| `TestImpStoresTheDocumentsBesideTheOrgPropertiesAndAgainChangesNothing` | 같은 결정으로 단언이 바뀜(위와 같은 문장). 가져오기와 그 뒤의 단언은 그대로이고, 폴더의 `ingest run`은 모델 거절이다 | 결정 |
| `TestAllThreeStartsRefuseDefinitionsThatCannotBeUsedAndSayHowToGoOn` | 세 시작(`ingest run`, `local`, `api serve`)이 깨진 정의를 같은 안내로 거절하는 단언 그대로. `ingest run`과 `local`에 테스트 데이터베이스를 준다 | 같음 |
| `TestLocalServesTheKGOfAFolderWithoutMakingUpData`, `TestLocalTokenIsNewEveryRunAndOnlyInTheAddress`, `TestLocalExplainsABuildWithoutTheWebUI`, `TestLocalWarnsForANonLoopbackAddress` | 단언 그대로, `local`이 데이터베이스를 연다(`-store-dsn-file`) | 같음 |
| `TestLocalSaysWhatToDoWhenThereIsNothingToServe` | 없는 파일, 닿지 않는 데이터베이스(연결 문자열의 비밀번호가 출력에 없음), KG 없는 데이터베이스, 폴더만 준 명령줄의 넷 | 강함 |
| `TestLocalChecksThePortBeforeAnythingAndRefusesBadArguments` | 사례 그대로, 플래그 이름만 | 같음 |
| `TestLocalServesMCPWithTheTokenOfTheRun`, `TestLocalWithMCPOffAnswersJSON404`, `TestGlobalFlagsMayFollowTheCommand`, `TestTheTableFormShowsNestedValuesAndTheJSONFormIsUnchanged` | 테스트의 본문은 그대로이고, 부르는 도우미(`startLocal`, `keepSample`)가 데이터베이스를 쓰게 되어 지문이 바뀌었다 | 같음 |

새 테스트: `irp_run_test.go`(9개: 두 번의 실행, `-json`, 문제 20줄, 대량 소실과 `-accept`, 모두 빠진 실행, 엑셀 거절, 닿지 않는 데이터베이스, Ctrl-C와 이어 하기, `-data-dir`), `prb_read_test.go`(문제 읽기 포트), `osm_standard_test.go`·`svc_standard_test.go`(조직 속성 모델의 거절), `smf_frozen_test.go`(표준 모델 고정).

## 이유

- 명령줄과 서버가 같은 실행기, 같은 실행 기록, 같은 서비스를 쓰면 "명령줄에서 됐는데 서버에서 다르다"가 없다. 실행 기록이 같은 자리에 남아 화면과 REST가 명령줄의 실행도 본다.
- 주인을 컴퓨터 이름에 묶으면 Ctrl-C 뒤에 같은 명령을 다시 치는 사람이 기다리지 않고, 다른 사람의 실행을 가로채지 않는다.
- 출력을 실행 보고에서 그대로 옮기고 문제는 읽기 포트 하나로 읽으면, 명령줄과 화면(뒤의 실행 화면)이 같은 수를 보인다.
- 조직 속성과 엑셀을 읽기 전에 거절하면 아무것도 반쯤 저장되지 않고, 사용자가 저장소의 문장 대신 무엇이 안 되고 무엇을 하면 되는지 읽는다.
- 표준 모델을 얼리지 않으면, 모델의 작은 수정 하나가 베타 사용자의 KG를 모두 열 수 없게 만든다. 테스트로 얼리면 그 수정이 결정 없이 들어올 수 없다.

## 대안과 기각 사유

- **명령줄은 옛 길로 두고 서버만 새 흐름으로**: 두 길의 결과가 갈라지고 옛 코드를 지울 수 없다. 기각.
- **`-data-dir`이 여전히 KG를 담게(내장 파일 스토어 위의 새 흐름)**: 새 흐름은 PostgreSQL의 표에 기대고 파일 스토어는 걷어 낼 대상이다(ADR-0080). 기각.
- **조직 속성 모델을 테스트에서만 다른 `ModelProvider`로 통과시키기**: 제품에서는 실패하는데 테스트만 통과한다. 기각.
- **명령줄의 주인을 실행마다 무작위로**: Ctrl-C 뒤에 같은 사람이 1분을 기다려야 한다. 기각.
- **안전장치를 넘기는 플래그를 하나(`-force`)로**: 무엇을 넘기는지 사람이 고르지 않는다. 정책의 이유 코드를 그대로 받는다.

## 결과

- `praxium ingest run`과 `local`은 PostgreSQL 18 이상이 있어야 한다. README, AGENTS.md, 안내서, 화면의 안내 문구, 요구사항(REQ-268, 269, 291~295, 444, 998, 999)을 함께 고쳤다.
- 옛 `ingest run`이 남긴 데이터 폴더(KG와 `ingest-state.json`)는 읽지 않는다. 같은 파일을 새로 수집한다.
- 1차 클로즈드 베타는 CSV·JSON Lines와 표준 모델만 수집한다. 조직 속성이 든 모델로 PostgreSQL의 KG를 만들기와 모델이 바뀐 KG를 열기는 정의의 버전 관리와 함께 베타 뒤에 한다([진행 중 계획](../../exec-plans/active/plan.md)의 "클로즈드 베타 뒤로 미룬 것"). 부채 대장은 예산이 차서 더하지 않았다.
- 표준 모델을 바꾸는 변경은 `smf_frozen_test.go`를 `amends_tests`에 적는 새 결정이 있어야 들어온다.
- 옛 `Runner`와 상태 파일의 코드는 남아 있다(삭제는 베타 뒤). 명령줄은 더 이상 그 코드를 부르지 않는다.
- 릴리스 작업은 PostgreSQL을 설치하는 단계 하나만큼 길어진다.
- 알려진 한계(이 결정이 만든 것은 아니고 명령줄이 보이게 했다): 매핑(정제)을 고쳐 다시 실행하면 값은 고쳐지지만, 바뀌지 않은 레코드가 수신 단계에서 얻은 문제 줄(`invalid_value` 등)은 그 레코드가 바뀌어 다시 들어올 때까지 그 소스의 문제로 남는다(ADR-0128의 정리 규칙). 그래서 `problem` 줄이 "completed without problems" 위에 보일 수 있다. 안내서(7절)에 적었고, 정의가 바뀐 실행에서 수신 단계의 문제를 다시 계산할지는 따로 정한다.
