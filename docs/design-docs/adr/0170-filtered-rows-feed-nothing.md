---
title: ADR-0170 걸러진 행은 아무것도 먹이지 않고 그 행만으로 있던 객체는 그 실행에서 닫는다 — ADR-0052 결정 3의 수정
kind: decision
status: active
enforced_by:
  - backend/internal/pgingestrun/hld_flow_test.go
  - backend/internal/ingest/semantics_test.go
  - backend/cmd/praxium/ingestsemantics_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0052-ingestion-semantics-that-do-not-go-wrong-quietly.md
  - docs/design-docs/adr/0086-redesign-ingestion-for-tens-of-millions-of-objects.md
updates_docs:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/ingestion.md
  - docs/design-docs/pipeline.md
  - docs/design-docs/ingestion-at-scale.md
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/design-docs/ingestion-service.md
  - docs/guides/ingest-definitions.md
amends:
  - adr: "0052"
    what: 결정 3의 걸러진 행의 기다림(걸러진 행은 사라진 행과 같은 연속 3번과 24시간을 기다리며 그동안 행을 그대로 먹인다는 것)과 "걸러진 행의 객체를 먹이지 않고 닫기만 늦추기"를 기각한 이유
  - adr: "0086"
    what: 결정 3의 수정(걸러진 행이 이번 계산의 끝에서 살아 있을 객체에 붙는다는 것)과 걸러진 행의 키와 끝 키와 주장을 `held`로 싣는 것
amends_tests:
  - go:backend/internal/ingest::TestAFilterTypoDoesNotCloseObjectsAtOnceButAfterTheWaitOfAVanishedRow
  - go:backend/internal/ingest::TestAFilteredRowIsNotRetiredWhereAVanishedRowIsNot
  - go:backend/internal/ingest::TestAVanishedRowAndAFilteredRowAreWaitingObjectsInTheSameCount
  - go:backend/internal/ingest::TestMendingTheFilterInTimeKeepsEverythingAndRestartsTheCount
  - go:backend/internal/ingest::TestTheLinkOfAFilteredRowIsMadeFromItsCellsAndReportsNothing
  - go:backend/internal/ingest::TestPrepareMarksTheRowsARefinementFiltersOutAndGivesTheirKeysAsHeldWithTheRewritesAfterTheFilter
  - go:backend/internal/ingest::TestIsrTheOrderOfTheCheckIsThePlaceOfTheSourceThenTheLinkTheKGHasThenTheIDByItsBytes
  - go:backend/internal/ingest::TestLkoTheStartOfTheLinksCarriesTheOrderOfTheSourcesOfTheBundleAndRefusesTwoOrdersOfOneSource
  - go:backend/internal/pgingest::TestPgiAKeyAnEndAndAClaimOfARowThatARuleFilteredOutAreHeldAndKeepTheNumberOfTheirFeed
  - go:backend/internal/pgingest::TestIdnARecordTheComparisonClosedOrLetGoOfTakesNoPartAndMakesNoObjectKeyOrIdentifierWhileTheOtherRecordsAreIdentified
  - go:backend/internal/pgingest::TestIdnTwoObjectsThatSayTheyHaveOneIdentifierGetItByTheRuleAndTheLoserIsToldAndAFeedThatMakesNoObjectFindsTheOnesThereAre
  - go:backend/internal/pgingest::TestRclTheLinkOfADuplicateIsMadeByTheRecordThatComesLastACellThatGaveNoValueIsSaidAndAHeldRecordOrABlankKeyIsNoProblem
  - go:backend/internal/pgingest::TestRclThePageSizeAndTheOrderOfTheRowsDoNotChangeWhatIsStagedAndTheReportCountsTheRowsThatWereWritten
  - go:backend/internal/pgingest::TestRclTheStagedLinksAreTheOnesTheOldPipelineMakesFromTheSameCaptures
  - go:backend/internal/pgingest::TestRdfADatasetReadAsWhatWasSeenCountsNoAbsenceAndADatasetLeftOutWholeCountsNothingAndADatasetThatNeverRetiresWaitsForNothing
  - go:backend/internal/pgingest::TestRdfAKeyHasOneReasonByOrderOfWeightSoWhatIsLetGoOfIsToldByTheWaitAndWhatIsShownAgainByTheCounts
  - go:backend/internal/pgingest::TestRdfAKeyThatRepeatsKeepsItsProblemFromItsStartThroughTheRunsThatDoNotChangeItToItsEnd
  - go:backend/internal/pgingest::TestRdfARowWhoseHashIsTheSameAndWhoseFilteringTurnsOverMakesTheObjectsTheOldPipelineMakes
  - go:backend/internal/pgingest::TestRdfEveryFateOfAKeyIsToldAndTheWaitsAreCountedAtTheTimeOfTheRun
  - go:backend/internal/pgingest::TestRdfTheComparisonGivesTheRawRecordsTheWaitsTheCountsAndTheLiveObjectsTheOldPipelineGivesForTheSameCaptures
  - go:backend/internal/pgingest::TestRdfTheComparisonGivesWhatTheOldPipelineGivesForRandomCapturesAndAnyCutOfTheBuckets
  - go:backend/internal/pgingest::TestRdfWhatIsMadeDoesNotDependOnHowTheWorkIsCutIntoBuckets
  - go:backend/internal/pgingest::TestFrzRdfTheComparisonGivesTheRawRecordsTheWaitsTheCountsAndTheLiveObjectsTheOldPipelineGaveAsFrozen
  - go:backend/internal/pgingest::TestSloAKGWhereTheLinkTheKGHadKeptTheEndIsStoppedForTheRules3AndTheRunAcceptedTakesTheRackOfTheSourceFirstInTheOrder
  - go:backend/internal/pgingest::TestStlADatasetLeftOutWholeKeepsItsRawRecordsAndWaitsAndARunThatChangedNothingIsStillCleaned
  - go:backend/internal/pgingest::TestStlTheCleaningLeavesTheRawRecordsTheWaitsAndTheRepeatedKeysTheTestCleaningOfTheComparisonLeft
test_change_reason: ADR-0052 결정 3(REQ-360)이 바뀌어 걸러진 행의 동작이 달라졌다. 옛 동작을 단언하던 테스트는 새 동작을 단언하도록 고쳤고(걸러진 행은 키와 끝 키와 주장을 내지 않고, 값을 쓰지 않고, 그 행만으로 있던 객체는 그 실행에서 닫히고, 걸러진 행의 기다림은 세지도 쓰지도 않는다), 걸러진 행의 기다림만 보던 테스트 셋은 사라진 행의 기다림을 보도록 이름과 단언을 바꿨다. 계산 규칙의 번호를 5로 올려서 규칙 번호를 박아 둔 테스트의 숫자도 바뀌었고, 옛 흐름과 새 흐름이 같은 결과를 내는지 보는 비교 테스트와 고정된 결과의 해시는 걸러진 행이 없는 셈으로 다시 맞췄다. 사라진 행의 기다림(연속 3번과 24시간)과 걸러지지 않은 행의 결과를 단언하는 줄은 줄이지 않았다. 새 테스트(`hld_flow_test.go`, `semantics_test.go`의 넷, `ingestsemantics_test.go`의 하나)가 새 동작을 잠근다.
decision_hash: f55ab3589646cf9d
---
# ADR-0170 걸러진 행은 아무것도 먹이지 않고 그 행만으로 있던 객체는 그 실행에서 닫는다

## 맥락

[ADR-0052](0052-ingestion-semantics-that-do-not-go-wrong-quietly.md) 결정 3은 `filter`로 걸러진 행을 파일에서 사라진 행과 같은 규칙(연속 3번과 24시간)으로 닫기로 했다. 설명을 하나로 하려는 것이었고, 기다리는 동안 걸러진 행을 그대로 먹여 객체와 링크를 유지했다. 실제 API 수집에서 이 규칙의 결함 둘이 나왔다.

1. **걸러진 행의 값이 진짜 값을 덮어쓴다.** 걸러진 행도 먹이므로 그 행의 값(예: 다른 날짜)이 같은 속성의 진짜 값 위에 "나중이 이긴다"로 쓰였다. 첫 적용에서도 그랬고, 다른 피드가 같은 실행에서 만든 객체에도 걸러진 행의 키가 붙었다.
2. **바뀌는 행은 끝내 놓아지지 않는다.** 걸러진 행의 내용이 실행마다 바뀌면 "바뀜"의 판정이 "놓아 줌"보다 먼저여서 기다림이 만료로 표시된 채 다시 먹여졌고, 만료를 읽는 곳이 없어 영원히 닫히지 않았다.

## 결정

1. **걸러진 행은 아무것도 먹이지 않는다.** 객체도 링크도 만들지 않고 어떤 값도 쓰지 않는다. 이 행의 키와 끝 키와 주장은 만들지 않아서(`held`는 항상 거짓) 다른 피드가 만든 객체에도 붙지 않는다. 첫 적용도 같다. `ingest run`(명령줄)과 서버의 실행, 옛 상태 파일의 흐름과 PostgreSQL의 흐름이 모두 그렇다.
2. **걸러진 행만으로 살아 있던 객체는 그 실행에서 닫는다.** 그 피드가 `retires_objects`이고 다른 관측하는 피드가 없을 때다. 링크도 함께 닫힌다. `deletion: none`인 데이터셋은 닫지 않는다.
3. **연속 3번과 24시간의 기다림은 파일이나 응답에서 사라진 행에만 남는다.** 사라짐은 소스의 일시적인 누락일 수 있어서 기다린다([ADR-0033](0033-ingestion-vertical-slice-from-a-file-source.md)의 기본값 그대로). 걸러진 행은 행이 있는데 규칙이 뺀 것이라서 기다릴 이유이 없다.
4. **걸러진 행의 기다림은 더 쓰지 않는다.** 옛 상태 파일의 `filtered` 기록은 읽어도 쓰지 않고 읽기가 실패하지도 않는다. PostgreSQL의 기다림 표에 있던 걸러진 행의 기다림은 그 데이터셋을 읽는 다음 비교가 지우고 세지 않는다. 실행 결과의 `released`는 계약에 있는 이름이라서 두되 언제나 0이다.
5. **계산 규칙의 번호를 4에서 5로 올린다.** 다음 실행이 모든 것을 다시 계산하므로, 이 변경 전에 걸러진 행이 쓴 값과 붙들던 객체가 그 실행에서 고쳐진다. 서버는 새 규칙을 `accept`할 때까지 `computation_rules_changed`로 멈추고, 명령줄은 전부 다시 계산한다.

## 이유

- 걸러진 행은 "있는데 규칙이 뺀 행"이고, 사라진 행은 "소스가 말하지 않은 행"이다. ADR-0052는 규칙을 하나로 하려고 둘을 묶었지만, 묶은 대가가 틀린 값과 영원히 못 닫는 객체였다.
- ADR-0052가 "먹이지 않고 닫기만 늦추기"를 기각한 이유는 링크가 바로 끊긴다는 것이었다. 기다림을 없애면 이 이유도 없어진다. 걸러진 행은 값도 링크 대상도 주지 않고 닫을 때는 함께 닫으면 된다.
- 필터 실수로 객체가 한꺼번에 닫히는 위험은 이미 있는 장치가 막는다. 서버는 정의가 바뀐 첫 실행을 `definitions_changed`로 멈추고, 한 번에 닫히는 수가 크면 `mass_loss`가 적용하기 전에 멈춘다.
- 두 결함이 한 원인(걸러진 행을 먹이는 것)에서 나와서 한 변경으로 함께 없어진다. 기다림을 고쳐 만료를 읽게 하는 길은 첫 적용의 틀린 값을 그대로 둔다.

## 대안과 기각 사유

- **먹이되 만료를 고쳐 놓아 준다(처음의 계획).** 첫 적용에서 걸러진 행의 값이 쓰이는 결함이 남고, 걸러진 행의 규칙과 사라진 행의 규칙이 둘이라는 점도 그대로다.
- **먹이지 않고 닫기만 3번 늦춘다.** 기다리는 동안 링크가 `st.Links`에서 빠져 바로 끊긴다. 객체만 남고 관계는 사라져 사용자가 더 헷갈린다.
- **걸러진 행에 더 짧은 기다림(예: 1번)을 둔다.** 규칙이 셋이 되고 틀린 값의 결함은 그대로다.

## 결과

- **필터를 고친 뒤 같은 행이 다시 들어오면 객체는 새로 만들어진다.** 닫힌 객체는 같은 식별 키로 복원되는 규칙([ADR-0033](0033-ingestion-vertical-slice-from-a-file-source.md), [pipeline](../pipeline.md))을 그대로 따른다. 이력은 이어진다.
- **필터 한 줄로 객체가 바로 닫힐 수 있다.** 닫히는 수가 크면 `mass_loss`가 멈추고, 정의를 바꾼 서버는 첫 실행에서 멈춘다. 적용하지 않고 미리 보는 실행(후보 KG)은 아직 없고 뒤로 미뤄져 있다([수집 설계 식별](../ingestion-at-scale-identity.md)).
- **업그레이드한 뒤 첫 실행은 전체 재계산이다.** 서버는 `computation_rules_changed`로 멈추고 운영자가 `accept`한다.
- **남는 빚.** `held` 열과 `Released` 필드와 `WaitFiltered`·`CalcWhyReleased`·`FateFiltered` 상수는 스키마와 계약의 호환 때문에 남기고 새 계산은 쓰지 않는다(`held`는 언제나 거짓, `released`는 언제나 0). 다음 스키마 판이나 계약 판에서 지운다.
- 잠긴 테스트: 머리말의 `amends_tests`. 새 테스트는 PostgreSQL 흐름의 셋(`hld_flow_test.go`: 첫 적용과 다른 피드가 만든 객체에 값이 없음, 그 실행에서 닫힘과 사라진 행은 3번과 24시간을 기다림, 이미 쓰인 틀린 값이 다음 실행에서 고쳐짐), 옛 흐름의 넷(`semantics_test.go`), 명령줄의 하나(`ingestsemantics_test.go`)다.
