---
title: ADR-0266 어떤 레코드가 한 객체인지는 지금 레코드와 사람의 결정에서 한 곳이 계산하고, 결정 적용과 분리도 그 계산을 다시 돌리는 것으로 한다
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/identity_cases_pg_test.go
  - backend/cmd/praxium/identity_cases_more_pg_test.go
  - backend/cmd/praxium/identity_cases_seq_pg_test.go
  - backend/cmd/praxium/identity_cases_e_pg_test.go
  - backend/cmd/praxium/identity_decide_pg_test.go
  - backend/cmd/praxium/identity_decisions_pg_test.go
  - backend/cmd/praxium/identity_props_pg_test.go
  - backend/cmd/praxium/identity_cause_pg_test.go
  - backend/cmd/praxium/identity_redirect_pg_test.go
  - backend/cmd/praxium/identity_blocked_pg_test.go
  - backend/cmd/praxium/identity_kept_pg_test.go
  - backend/cmd/praxium/identity_model_check_test.go
  - backend/cmd/praxium/identity_model_random_test.go
  - backend/cmd/praxium/upgrade_beta3_pg_test.go
  - backend/internal/ingest/identgroup_test.go
  - backend/internal/pgingest/identify_assign_pg_test.go
touches_protected:
  - docs/design-docs/adr/0114-expansion-of-the-affected-set-and-retire-candidates.md
  - docs/design-docs/adr/0007-kg-model.md
  - docs/design-docs/adr/0008-ingestion.md
  - docs/design-docs/adr/0108-identify-step-slots-rounds-and-groups-in-sql.md
  - docs/design-docs/adr/0242-duplicate-management-candidates-found-by-evidence-merge-and-split-decided-by-people-and-overlap-warnings-in-the-trial.md
  - docs/design-docs/adr/0255-a-split-off-object-is-read-again-as-itself-and-a-split-gives-back-all-the-merge-moved.md
  - docs/design-docs/adr/0263-the-children-of-a-parent-that-a-duplicate-merge-absorbed-are-found-again-by-lines-the-merge-adds-and-a-split-takes-away.md
  - docs/design-docs/adr/0264-the-unresolved-count-of-a-report-is-its-own-sources-records-counted-once-at-the-end-and-a-merged-object-shows-the-name-its-winning-value-gives.md
  - docs/design-docs/adr/0265-merge-split-and-upgrade-end-with-the-kg-that-a-build-from-nothing-would-give-by-computing-the-affected-range-again.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
  - harness/config/architecture.yaml
amends_tests:
  - go:backend/internal/pgingest::TestIdnTwoObjectsThatSayTheyHaveOneIdentifierGetItByTheRuleAndTheLoserIsToldAndAFeedThatMakesNoObjectFindsTheOnesThereAre
  - go:backend/internal/pgschema::TestControlReservesThePartitionPrefix
  - go:backend/internal/pgingest::TestIdnASetOfKeysThatIsStillGivenWidensTheRangeToNothingUnderTheObjects
  - go:backend/internal/pgingest::TestIdnAChainOfRecordsLongerThanTheTurnsOfTheDefaultIsOneObjectAndTheTurnsItTakesGrowMoreSlowlyThanItsLength
  - go:backend/internal/pgingest::TestIdnTheSameChainWithTheLimitOfTheTurnsRaisedIsOneObjectAndMakesTheSameObjectInAnyOrderOfTheRows
  - go:backend/internal/pgingest::TestIdnAChainOfRecordsInAnyOrderIsOneObjectWhenTheTurnsEndBeforeItsEndAndGoEndsTheSearchAndNothingIsLeftWhenItCannotHoldIt
  - go:backend/internal/pgingest::TestIdnARunThatStopsWhileGoEndsTheSearchForTheGroupsGoesOnAndMakesWhatARunThatDoesNotStopMakes
  - go:backend/internal/pgingest::TestIdnAChainThatIsLeftAndARecordOfALaterRoundThatSharesAKeyWithItAreLeftTogetherAndThenMadeOneObject
  - go:backend/internal/pgingest::TestIdnARecordThatSharesAKeyOnlyWithARecordThatIsLeftWithAChainIsLeftWithThemAndTheNextRunMakesThemAllOneObject
  - go:backend/internal/pgingest::TestIdnAGroupOfALaterRoundThatSharesAKeyWithAChainThatIsLeftIsLeftWholeEvenWhenItsOwnSearchDoesNotEndAndARunTakenOverLeavesTheSame
  - go:backend/internal/pgingest::TestIdnTheKeyOfAGroupIsLookedAtOnceInTheEarlierRoundsForAPairTheyLeftAndWhatThatReadsGrowsWithTheGroup
  - go:backend/internal/pgingest::TestIdnGoReadsAPageOfTheGroupsThatAreNotWholeByItsRangeAndWhatAPageReadsDoesNotGrowWithThePairsThatAreLeftToRead
  - go:backend/internal/pgingest::TestIdnARecordOfAGroupOfSeveralObjectsWhoseKeyThePairsOfTwoObjectsHaveIsNotBoundToEitherAndIsAConflict
  - go:backend/internal/pgingest::TestIdnARecordOfAGroupOfSeveralObjectsWhoseKeysAreEachOfOneObjectButOfTwoIsNotBoundToEither
  - go:backend/internal/pgingest::TestIdnTheObjectsTheIdentificationMakesAreTheObjectsTheOldPipelineMakesForTheSameCaptures
  - go:backend/internal/pgingest::TestIdnARoundWhoseSearchIsStoppedByItsLimitBindsNoGroupThatIsNotWholeAndLeavesTheRecordsOfItUnresolvedAndCounted
  - go:backend/internal/pgingest::TestIdnTwoKeysOfAPairThatIsOneThingJoinAndOfAPairThatIsTwoThingsAreKeptApartWhenTheKGIsMadeAgain
  - go:backend/internal/pgingest::TestIdnGoReadsAndWritesTheEndOfASearchOnlyWhereTheRunIsAtItAndEachReadExtendsTheLeaseOfTheAttemptThatHoldsIt
  - go:backend/internal/pgingest::TestIdnTheKeysOfARecordFindNoObjectOneObjectOrSeveralAndTheGroupsAreMadeWhateverTheOrder
  - go:backend/internal/pgingest::TestFrzIdnTheObjectsTheIdentificationMakesAreTheOnesTheOldPipelineMadeFromTheSameCapturesAsFrozen
  - go:backend/internal/pgschema::TestKeyDiffFromGeneratorSixteenToSeventeenAddsTheCopyOfTheKeysTheTablesOfARunAndOnlyTheCauseColumnToATableThatIsThere
  - go:backend/internal/pgingest::TestMvAClosedIdThatComesBackWithNoKeyOfTheOtherIsToldToHaveComeBack
  - go:backend/internal/pgingest::TestIdnTheIDsOfTheGroupsGivenByTheDatabaseAreThoseOfTheRules
  - go:backend/cmd/praxium::TestCvgTheUpgradeBringsBackTheValuesThatWereLost
  - go:backend/cmd/praxium::TestCvgABlockedDecisionSaysWhatToDo
  - go:backend/cmd/praxium::TestCvgWhatARunComputedBeforeAMergeAndAppliedAfterItIsComputedAgain
  - go:backend/cmd/praxium::TestCvgAnAbsorbedRecordThatComesBackAfterTheSplitHasItsLinksAgain
  - go:backend/cmd/praxium::TestCvgASplitAfterAKeyChanged
  - go:backend/cmd/praxium::TestIdentityChainUnderDecisionsSettlesInOneTurn
  - go:backend/cmd/praxium::TestCvgTheKGIsWhatItWouldBeIfBuiltFromNothingAfterEveryStep
  - go:backend/cmd/praxium::TestSplAKeyLineThatCannotBeToldIsGivenToASideByTheDecision
  - go:backend/cmd/praxium::TestSplAWrongKeyAssignmentIsCorrectedByMergingAndSplittingAgainWithNothingChangedInTheSource
  - go:backend/cmd/praxium::TestSplAKeyThatCannotBeAttributedStopsTheSplit
  - go:backend/cmd/praxium::TestCvgAKGFirstReadUnderChainedDecisionsTakesTheFirstOfThemBack
  - go:backend/cmd/praxium::TestIdentityE9AnObjectThatStaysLosesTheValuesOfASplit
  - go:backend/internal/pgduplicates::TestTheLookupOfOldIDsUsesTheKeyOfTheLedgerAndNeverScansIt
  - go:backend/internal/duplicates::TestTheKeyAssignmentsOfARowAreJudgedAndKeptInOrder
  - go:backend/internal/ingestpgcheck::TestIpsAKnownLimitARowThatConnectsTwoObjectsTheEarlierRunsMadeApartDoesNotMergeThemWhileOneRunOfTheSameFilesMakesOne
  - go:backend/cmd/praxium::TestBrnAJoinAnEarlierReleaseMadeGetsItsRecord
  - go:backend/cmd/praxium::TestMrbAMergeOfAnEarlierReleaseHasItsRecordsGivenToTheSurvivor
  - go:backend/internal/pgingest::TestMvAnObjectThatIsSplitOffComesBackWithItsKeysAndTheOneThatStaysLosesTheValuesItGave
  - go:backend/internal/pgingest::TestPrkARecordOfASourceTheDefinitionsNoLongerHaveLeavesTheObjectsItStandsUnderAsTheyAre
  - go:backend/cmd/praxium::TestIdentityRandomOrdersGiveWhatTheReferenceModelGives
  - go:backend/cmd/praxium::TestSplASplitServerIsReadAgainIntoItself
  - go:backend/cmd/praxium::TestIdentityTheEventOfAnOldIDIsNotReverted
  - go:backend/internal/pgingest::TestExpAnObjectIsOnlyACandidateForRetirementWhenAFeedThatRetiresMadeIt
  - go:backend/internal/pgingest::TestExpAnObjectThatARecordOfAnotherSourceStandsUnderIsNotACandidateAndOneThatNoRecordStandsUnderIs
test_change_reason: 이 결정이 직접 요구하는 저장 표(키 사본 record_key, 실행의 병합 전 ID calc_memory)로 KG 스키마 생성기 판이 16에서 17이 된다. 생성기 판 번호를 고정한 확인 한 줄만 17로 바꾸고 나머지 단언은 그대로다. 결정 2-4(나)(강한 키의 값이 다른 두 묶음은 잇지 않는다)에 따라, 시리얼이나 방 안의 이름이 서로 다른 레코드를 한 객체로 기대하던 pgingest 식별 시험은 연쇄를 약한 키로 만들고, 두 객체에 걸친 레코드는 자기 강한 키의 객체에 붙고 identity_conflict가 남는 것으로 기대값을 고친다. 옛 방식과 견주는 시험은 시리얼이 둘인 묶음이 객체 둘이 되는 만큼만 다르게 둔다. 결정 2~4의 순위별 ID 배정은 실행의 배정 표(calc_group 등)와 결정의 자리 표를 저장에 더하고, 결정 4의 대표 레코드를 찾는 색인을 키 사본에 더하므로, 생성기 17이 더하는 단계의 목록을 고정한 시험에 그 표와 색인을 더한다(이미 있는 표의 변경은 identity_event.cause 열 추가 하나뿐이다). 결정 3의 배정이 연결되면서 시험 보조를 맞춘 것이 있다. 키 줄이 따라가지 않는 경우를 만드는 이동 시험은 실행의 새 키 줄을 비우고, 배정 비교 시험의 임시 표에 unnamed 열을 더한다(단언은 그대로다). 결정 1(객체와 색인은 출력이고 매번 레코드와 결정에서 계산한다)에 따라, 옛 릴리스가 값을 잃은 상태를 만든 시험은 다음 실행에서 값이 그대로 있다고 확인하고(옛 확인은 값이 사라졌다는 것), 병합 중 키가 바뀐 뒤 옛 uuid를 적은 자식은 부모가 없다(context_parent_missing)는 보고를 허용한다. 연쇄 시험은 결정 4(이 KG가 읽지 않은 남는 쪽의 ID는 만들지 않는다)에 따라 남는 쪽 원천을 먼저 읽고, 나중에 읽는 순서는 새 시험이 확인한다. 결정 6(결정이 바뀌면 다시 계산하고 분리 배치·키 줄 배정·병합 장부를 없앤다)에 따라, 키 줄을 물어 분리를 멈추거나 배정하던 시험은 분리가 바로 적용되고 레코드마다 자기 키를 갖는지(key_assignments를 담은 요청은 422) 확인하고, 옛 ID 조회의 실행 계획 시험은 식별 이력의 색인을 보며, 결정이 끝났는지 기다리는 시험 보조는 dup_result를 읽는다. 결정 8에 따라 E9의 남는 객체는 이름만 남고 그 값의 출처는 없다. 결정 행의 key_assignments를 판정하던 단위 시험은 어떤 행이든 그 필드가 있으면 거절하고, 저장된 옛 행은 계속 읽는지 확인한다. 결정 6에 따라 관계 개수 제한은 결정을 막지 않으므로, 제한에 걸린 결정을 blocked로 기다리던 시험은 적용됨(applied)과 링크 문제(cardinality)를 확인하고, blocked가 실제로 나오는 계산할 수 없는 경우는 새 시험(TestIdentityADecisionThatWouldCloseAFrozenObjectIsBlocked)이 확인한다. 결정 7에 따라 결정의 계산은 KG 줄의 자기 차례라서 수집 실행이 KG를 쓰는 동안에는 끝나지 않으므로, 실행 중에 병합이 적용되기를 기다리던 시험은 그동안 계산되지 않음을 확인하고 실행 뒤의 결과(처음부터 만든 KG와 같음)는 그대로 확인한다. 결정 1에 따라 흡수된 쪽에 레코드가 하나도 없을 때의 분리는 그 객체를 되살리지 않으므로(레코드가 돌아오면 되살아난다), 그 순간 분리 사건을 기다리던 시험은 계산이 끝났음만 기다리고 나머지 확인은 그대로다. 결정 10은 병합 사건에 흡수 쪽의 대표 레코드를 적게 하므로 식별 이력 표에 열 둘(rep_hash, rep_feed)이 더해지고, 생성기 17이 더하는 단계의 목록을 고정한 시험에 그 둘을 더한다(열을 더하기만 하는 것은 같다). 결정 10의 안내 사건(cause가 redirect)은 병합 결정이 아니므로 서 있는 병합을 세는 시험 보조는 그것을 빼고 센다. 결정 2(레코드가 이으면 합친다)에 따라, 지난 실행들이 따로 만든 두 객체를 나중의 행이 잇는 경우를 둘로 남는 알려진 한계로 고정하던 시험은 이름을 바꿔 하나로 합쳐지고 병합 사건(cause가 record)이 남는지 확인한다(두 소스의 이름 값이 달라 source_conflict 하나를 알린다). 실행이 병합 이력 전체를 읽지 않고 결정 10의 안내 대상을 찾도록 식별 이력에 색인 둘(남는 쪽 identity_event_into, 대표 레코드 identity_event_rep)을 두므로, 생성기 17이 더하는 단계의 목록을 고정한 시험에 그 둘을 더한다(색인을 더하기만 한다). 결정 9(키 조합이 바뀌지 않은 레코드는 다시 읽혀도 식별 범위를 넓히지 않고, 연결은 레코드가 아니라 서로 다른 키 조합 단위로 계산한다)에 따라, 바뀌지 않는 레코드가 이미 주는 키 조합과 똑같은 키를 주는 새 레코드는 아무것도 새로 잇지 않으므로 범위를 넓히지 않는다. 그런 새 행을 더하면 원래 레코드까지 범위에 든다고 기대하던 범위 시험은 새 레코드만 범위에 드는 것으로 기대값을 고친다. 결정 6(업그레이드)에 따라, 이전 릴리스에서 합친 KG를 보던 두 시험(TestBrn…, TestMrb…)의 앞전제를 바꾼다. 옛 전제(앞 릴리스가 병합 기록 없이 붙여 놓았다, 병합을 적용해 dup_merge에 남겼다)는 베타 3에서 올라오는 KG에서는 일어날 수 없다(베타 3에는 dup_merge 장부가 없다). 새 전제는 '베타 3이 identity_conflict로 떼어 두었고 업그레이드 계산이 잇는다'이다. 지키는 요구(업그레이드가 합친 것이 이어지고 병합 기록이 생겨 되돌릴 수 있다, 레코드가 남는 객체에 걸리고 소스 하나만 다시 읽어도 값이 남는다)는 같다. 식별 이력이 흡수된 키를 저장하면서(결정 10) 같은 판 17이 absorbed_keys 열도 더하므로, 판 16에서 17로 가는 단계 목록을 고정한 시험에 그 열 한 줄을 더하고 나머지 단언은 그대로다. 결정 10은 분리 사건에도 원인을 적게 하므로, 원인이 비어 있는 분리 사건을 기대하던 이동 시험 한 줄은 원인이 record인 분리 사건(레코드가 바뀌어 갈라졌다)을 확인하고 나머지 단언은 그대로다. 결정 8(원문을 못 읽는 레코드는 저장된 키 사본으로 계산에 참여한다)에 따라, 정의에서 빠진 소스의 레코드만 받치는 객체도 계산에 들어가 읽을 수 없는 객체로 세어지고(2개에서 3개), 그 레코드만 만든 링크는 닫히지 않고 그대로 남는다. 그 시험은 객체와 링크가 실행 전과 같은지 확인한다. 결정 2-4의 보충(`same`으로 한 무리가 된 레코드의 강한 값은 한 값으로 본다)에 따라 기준 모델(identity_model*_test.go)의 다툼 판정에 같은 규칙을 넣었다. 결정이 없는 계산의 기대값은 하나도 바뀌지 않았고, 설계 때의 모델 프로그램 재생은 그 프로그램에 없는 이 보충을 빼고 같은 기대값으로 돈다. 결정 6의 업그레이드 요약에 나눈 객체 수(split)를 더했으므로, 베타 3 업그레이드 시험의 요약 확인 한 줄에 split 0을 더하고 나머지 단언은 그대로다. 결정 10의 absorbed_keys를 속성 값이 아니라 키 값에서 채우려고, 속성이 아닌 키 속성의 값을 주장 표에 식별자 방식 없이(scheme_no 0) 함께 담는다. 주장 표의 모든 행을 식별자로 넣어 옛 상태를 만들던 시험 준비 한 줄에 식별자 주장만(scheme_no > 0) 고르는 조건을 더하고, 단언은 그대로다. 무작위 순서 시험의 두 가지를 고친다. 기준 모델의 식별자 기대값 — 객체의 식별자는 체계마다 값 하나이고(ADR-0148 결정 4, 소스 순서→나중에 열린 레코드→자연 키) 모델은 객체의 레코드가 주는 BMC MAC 전부를 기대해 틀렸다. 무작위 처리 장치 작업 — 부모를 적는 방식(시리얼/UUID)이 바뀐 레코드는 서버에서는 다른 데이터셋의 다른 레코드이고 옛 레코드는 폐기 조건(연속 여러 번의 전체 읽기와 지난 시간)을 채울 때까지 남는 것이 정상이므로, 작업이 방식을 바꾸기 전에 옛 레코드를 뺀다. - go:backend/cmd/praxium::TestIdentityRandomOrdersGiveWhatTheReferenceModelGives 같은 시험에서 값을 고르는 기대값 둘을 더 고친다. 같은 자리에서 열린 레코드는 피드, 자연 키 순서로 고른다(ADR-0150 결정 3, 모델은 피드를 빠뜨렸다). 처음부터 만든 KG는 그 KG가 레코드를 연 순서로 기대값을 낸다(KG의 순번은 KG가 바뀔 때만 늘어, 객체를 만들지 못하는 수집들의 레코드는 한 자리에서 열린다). The reference model counts a disputed key as none a record keeps, as decision 2-4 takes it from every record (found by random order seed 173). The random order test runs four fixed orders in CI instead of one. - go:backend/cmd/praxium::TestSplASplitServerIsReadAgainIntoItself 스트림 변경을 읽는 부분의 기다림 조건에 "그 소스의 실행이 모두 끝남"을 더한다. 값은 실행이 끝나기 전(정리 단계 전)에 읽히는데 시험이 값만 기다려, 바로 이은 실행과 시험 수집이 가끔 409 conflict.ingest_run_open으로 거절됐다. 단언은 그대로다. - go:backend/cmd/praxium::TestIdentityTheEventOfAnOldIDIsNotReverted 레코드가 모두 한 객체로 옮겨 가 닫히는 객체에 안내 사건을 남기는 결정(결정 8·10 보충)의 직접 결과로, 이 시험의 앞 단계(a/1이 S1을 잃고 M1로 a/2의 객체에 붙음)에서 S1 객체의 안내 사건 s1→s2가 하나 더 남는다. 안내 사건이 s2→s1 하나라는 단언을, s1→s2가 정확히 하나이고 s2→s1이 정확히 하나이며 둘 다 되돌릴 수 없다는 단언으로 바꾼다. - go:backend/internal/pgingest::TestExpAnObjectThatARecordOfAnotherSourceStandsUnderIsNotACandidateAndOneThatNoRecordStandsUnderIs 와 go:backend/internal/pgingest::TestExpAnObjectIsOnlyACandidateForRetirementWhenAFeedThatRetiresMadeIt 결정 8 보충(레코드가 다른 객체로 옮겨 가 빈 객체는 폐기 설정과 관계없이 닫는다)에 따라, 두 시험의 시나리오(레코드의 키가 바뀌어 다른 객체로 감)에서 그 객체는 이제 후보다. 옛 단언은 옮김 규칙을 뺀 실행(옮겨 간 레코드가 없는 조건)에서 그대로 두고, 규칙을 둔 실행에서 후보가 된다는 단언을 더한다. 무작위 비교 시험의 비교 모델은 두 가지를 ADR대로 고쳤다. 흡수한 레코드가 모두 소스에서 사라진 병합을 되돌리면 분리 사건을 기다리지 않는다(결정 10, 새로 열리는 객체가 없다). 한 소스의 두 링크가 하나만 허용하는 끝을 다툴 때 KG에 있던 링크가 남은 것은 차이로 보지 않되(결정 6 보충, ADR-0123 결정 4), 링크 하나와 문제 하나씩이 서로 맞바뀐 경우만이다.
breaks_contract:
  - GET /v1/identity-exceptions/{type_name}#200 /data/document/rows[]/key_assignments[]
  - GET /v1/identity-exceptions/{type_name}#200 /data/document/rows[]/key_assignments[]/keeps
  - GET /v1/identity-exceptions/{type_name}#200 /data/document/rows[]/key_assignments[]/line
  - GET /v1/identity-exceptions/{type_name}#200 /data/document/rows[]/key_assignments
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/key_reason
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/key
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/line
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/owner
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/sides[]
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/sides
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/sources[]
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines[]/sources
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/key_lines
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/key_reason
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/key
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/line
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/owner
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/sides[]
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/sides
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/sources[]
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines[]/sources
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/problems[]/key_lines
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/key_reason
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/key
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/line
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/owner
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/sides[]
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/sides
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/sources[]
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines[]/sources
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/key_lines
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/key_reason
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/key
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/line
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/owner
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/sides[]
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/sides
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/sources[]
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines[]/sources
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/problems[]/key_lines
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/key_reason
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/key
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/line
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/owner
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/sides[]
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/sides
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/sources[]
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines[]/sources
  - GET /v1/kgs/{kg}/identity-events/{event_id}#200 /data/key_lines
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/key_reason
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/key
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/line
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/owner
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/sides[]
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/sides
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/sources[]
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines[]/sources
  - GET /v1/kgs/{kg}/identity-events#200 /data[]/key_lines
  - POST /v1/identity-exceptions body application/json /rows[]/key_assignments[]
  - POST /v1/identity-exceptions body application/json /rows[]/key_assignments[]/keeps
  - POST /v1/identity-exceptions body application/json /rows[]/key_assignments[]/line
  - POST /v1/identity-exceptions body application/json /rows[]/key_assignments
  - POST /v1/identity-exceptions:validate body application/json /rows[]/key_assignments[]
  - POST /v1/identity-exceptions:validate body application/json /rows[]/key_assignments[]/keeps
  - POST /v1/identity-exceptions:validate body application/json /rows[]/key_assignments[]/line
  - POST /v1/identity-exceptions:validate body application/json /rows[]/key_assignments
  - POST /v1/kgs/{kg}/identity-events/{event_id}:revert body application/json /key_assignments[]
  - POST /v1/kgs/{kg}/identity-events/{event_id}:revert body application/json /key_assignments[]/keeps
  - POST /v1/kgs/{kg}/identity-events/{event_id}:revert body application/json /key_assignments[]/line
  - POST /v1/kgs/{kg}/identity-events/{event_id}:revert body application/json /key_assignments
  - PUT /v1/identity-exceptions/{type_name} body application/json /rows[]/key_assignments[]
  - PUT /v1/identity-exceptions/{type_name} body application/json /rows[]/key_assignments[]/keeps
  - PUT /v1/identity-exceptions/{type_name} body application/json /rows[]/key_assignments[]/line
  - PUT /v1/identity-exceptions/{type_name} body application/json /rows[]/key_assignments
  - GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}#200 /data/state
  - GET /v1/kgs/{kg}/duplicate-candidates#200 /data[]/state
contract_break_reason: 분리를 레코드에서 다시 계산하므로 키 줄을 나눌 일이 없다. 후보·식별 이력·문제의 키 줄 목록 key_lines와 그 안의 line, key, key_reason, sides, sources, owner, 그리고 결정 행과 되돌리기 요청의 키 줄 배정 key_assignments(그 안의 line, keeps)는 뜻이 없어져 계약에서 빠진다. key_assignments를 담은 요청은 422로 거절한다(결정 6과 깨지는 변경). 웹 화면은 이 필드들을 쓰지 않는다. 후보 상태 merged_without_decision은 어느 코드도 쓰지 않아(병합은 레코드와 결정에서 계산한다) state의 값에서 빠진다. 웹 화면은 이 값을 따로 다루지 않는다.
updates_docs:
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/design-docs/definitions.md
  - docs/design-docs/kg-model.md
  - docs/design-docs/kg-storage.md
  - docs/guides/definitions-and-upgrades.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/ingestion-at-scale.md
  - docs/design-docs/pipeline.md
  - docs/design-docs/defaults.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
amends:
  - adr: "0007"
    what: 폐기된 객체를 강한 키나 기간 안일 때만 옛 ID로 복원하는 조건을 결정 3의 순위로 대체한다
  - adr: "0008"
    what: 결정의 식별 항목에 있는, 강한 키나 기간 안일 때만 옛 ID로 되살리는 조건을 결정 3의 순위로 대체한다
  - adr: "0108"
    what: 키 색인에서 찾은 객체에 레코드를 거는 규칙을, 키로 이은 묶음과 ID 우선순위로 바꾼다
  - adr: "0242"
    what: 사람만 합친다는 원칙을 약한 근거 후보로 좁혀 식별 키가 이으면 합치고, 합치기·분리를 다시 계산으로 바꾸며, 결정에 대표 레코드를 더하고 모순은 저장하지 않는다
  - adr: "0255"
    what: 분리 배치와 키 줄 가르기(key_lines, key_assignments)를 없애고, 결정에 걸린 레코드는 키가 바뀌어도 결정을 따른다
  - adr: "0263"
    what: 색인 줄 복사와 충돌 목록을 없앤다. 결정 2의 섞기(XOR)는 남긴다
  - adr: "0264"
    what: 결정 6의 병합 계획용 값 고르기를 없앤다. 값 순서 하나와 결정의 KG 전체 적용은 남긴다
  - adr: "0265"
    what: 결정 2~5, 9, 11의 병합 기록과 이어 하기를 없앤다. 지킬 것(결정 1)과 결정 6~8, 10은 남긴다
  - adr: "0114"
    what: 참조가 retirable이 아니어도, 그 객체의 레코드가 다른 객체로 옮겨 가서 남은 레코드가 없으면 퇴역 후보다(결정 8 보충). 레코드가 사라진 경우는 그대로다
decision_hash: b55a10ccb71dd23a
---
# ADR-0266 정체 계산을 한 곳에서

묶음과 ID 규칙은 손으로 하는 사고 실험과, 작은 프로그램의 무작위 순서 검사로 확인했다. "(보충)"은 설계 메모에 없어 이 문서에서 채운 것이다.

## 맥락

중복 객체 관리는 결함을 하나 고칠 때마다 다른 결함이 나왔다. 구조를 따져 본 원인은 넷이다.

1. "A와 B는 한 객체다"가 다섯 곳(결정 정의, 병합 기록 `dup_merge`, 식별 이력, 객체의 폐기 번호, 키 색인)에 적힌다. 쓰는 길이 여럿(수집의 키 잇기, 결정 적용기의 객체 옮기기, 이력에서 기록 되살리기, 업그레이드 정리, 자식 병합·분리)이고 길마다 남는 쪽을 따로 정한다. 어긋난 것을 맞추는 코드가 서로 고쳐 써서 끝없는 반복이 생겼다.
2. 같은 뜻을 두 벌 구현한다. 같다(키를 잇기 / 객체를 옮기기), 값과 링크(배치 계획 / 다시 계산).
3. 결정 적용은 KG별 작업 줄(gate)을 보지 않고 KG를 쓴다. 수집은 계산하는 동안 쓰기 임대가 없어서, 낡은 차이를 적용하거나 `graph_head_moved`로 실패한다.
4. 적용이 거래 여러 개이고, 멈춘 자리마다 이어 하는 코드가 따로 있다.

## 용어

| 말 | 뜻 |
|---|---|
| 레코드 | 원본 한 줄과 그것을 읽는 피드 하나(`소스, 데이터셋, 원본 키, 피드`). 한 줄이 서버와 CPU를 만들면 레코드 둘이다 |
| 키 | 레코드가 주는 식별 키 하나. 문맥 키는 (타입, 부모, 값의 서명) |
| 묶음 | 이어진 키와 그 키를 준 레코드. 묶음 하나가 객체 하나 |
| 키로 만든 ID | `NewObjectID(타입, 키)`. 같은 타입과 키면 언제나 같다 |
| 지금 객체 | 마지막으로 적용한 계산에서 레코드가 있던 객체 |
| 병합 전 ID | 병합이 레코드를 다른 객체로 옮길 때 적어 둔 앞 객체의 ID |
| 결정 | `identity_exceptions`의 행. 같다(`same`) 또는 다르다(`different`) |
| 대표 레코드 | 결정할 때 한 쪽 객체의 ID를 만든 키를 주던 레코드. 결정 행에 해시로 적는다 |

## 결정

### 1. 원칙

- **P1. 입력은 셋이다.** (가) 소스의 지금 레코드와 그 키(원문과, 원문을 못 읽을 때 쓰는 키 사본), (나) 사람의 결정, (다) ID를 잇기 위한 최소 기억(지금 객체, 병합 전 ID, 객체 목록). 객체, 색인 줄, 식별자, 값, 링크, 식별 이력, 결정의 적용 상태, 후보 상태는 출력이고 다시 입력으로 읽지 않는다. 예외는 결정 8의 얼린 객체다.
- **P2. 어느 레코드가 한 객체인지는 식별 한 곳만 정한다.** 결정 적용, 분리, 업그레이드는 다시 계산할 범위를 정할 뿐이다.
- **P3. KG를 바꾸는 일은 KG마다 한 줄로 선다.** 계산과 적용은 같은 차례 안에서, 계산을 시작할 때의 head 위에서 끝낸다.
- **P4. 한 차례는 처음부터 다시 해도 같은 결과다(멱등).** 결정 적용용의 따로 된 이어 하기 코드를 두지 않는다. 수집 실행의 묶음 단위 이어받기는 그대로다.

**(보충) 정의에서 빠진 소스.** 정의에서 빠진 소스의 레코드는 그 소스가 마지막으로 준 레코드로서 계속 계산의 입력에 든다(ADR-0150 결정 6 그대로). 정의 파일에 없다는 것만으로 객체를 지우지 않는다. 다른 데이터 폴더를 읽거나 정의를 잘못 고쳐 수집한 것이 지워지는 일을 막기 위해서다. 소스의 레코드를 모두 닫는 일은 명시적인 소스 제거 기능의 몫이며 이 ADR의 범위 밖이다.

### 2. 정체 계산

범위(결정 9)의 레코드에 대해 다음을 한다.

1. **키.** 레코드가 주는 키를 모은다. 문맥 키는 부모가 먼저 정해져야 하므로 **조상 사슬이 짧은 레코드부터** 여러 번 돈다. 타입 순서로는 돌 수 없다(리소스 풀, 테넌트는 자기 타입이 문맥이다).
2. **결정의 자리와 편.** 결정에 나오는 객체마다 지금 어느 키·레코드인지 찾는다(결정 4). `same` 행으로 이어지는 객체(한 나무)는 한 편이고 그 키들을 **먼저 잇는다**. 그래서 어떤 객체가 이 KG에 없어도 나머지가 이어진다. 데이터 때문에 `different`인 두 객체가 한 편이 되게 하는 `same` 행은 (행의 쌍 순서로) 건너뛰고 `decision_contradicted`로 알린다.
3. **끊기.** 한 레코드가 `different`인 두 편의 키를 함께 주면 뒤 키를 그 레코드에서 빼고 `identity_conflict`를 낸다. 두 객체가 함께 가진 키로는 끊지 않는다(ADR-0255 결정 1).
4. **레코드 연결.** 키 우선순위 단계마다 한다(같은 우선순위는 한 단계). 단계 p에서는 다음과 같다.
   - (가) 단계 p 전까지 이은 묶음을 기준으로, 단계 p의 키 값 v마다 v를 가진 레코드들이 닿는 묶음을 구한다(앞 단계의 키가 없는 레코드는 혼자 한 묶음이다).
   - (나) 그 묶음들 가운데 둘이 같은 방식(같은 scheme, 또는 같은 속성 조합)의 강한 키를 **서로 다른 값**으로 가지면 v는 **다툼 키**다. v를 가진 모든 레코드에서 v를 뺀다(누구도 갖지 않는다). 닿는 묶음의 모든 레코드에 `identity_conflict`를 내고, 그 묶음들을 중복 후보로 낸다. (보충) 한 값을 중복 검사의 `max_block`(기본 20)보다 많은 객체가 주장하면 그 다툼은 후보를 내지 않는다(`identity_conflict`는 알린다). 여럿이 가진 값은 자리표시 값이라 어느 둘이 같다는 근거가 아니고, 쌍의 수가 객체 수의 제곱으로 늘기 때문이다.
   - (다) 남은 값으로 잇는다. 이은 덩어리 안의 두 묶음이 그래도 어긋나면(강한 키 없는 묶음을 거쳐 이어진 경우. 견줄 값에는 각 묶음의 레코드가 이 단계에서 주는 값도 넣는다) 그 덩어리에서 둘 이상의 묶음을 잇던 단계 p의 값을 모두 다툼 키로 뺀다. 드문 경우이고, 넘치게 끊는 쪽이 안전하다. 끊고 나면 각 묶음은 단계 p 전 상태라 다시 어긋날 수 없으므로 한 번으로 끝난다.
   - (라) 한 묶음 안에서 같은 방식의 값이 둘인 것(한 레코드가 스스로 준 값, 앞 단계의 키로 이미 한 묶음인 레코드들이 주는 값)은 어긋남이 아니다(보충).
   - 다툼 키는 레코드 집합과 결정 집합만의 함수다. 레코드의 순서, 키 서명, 앞 상태와 무관하다. `same` 결정이 키를 더해 주는 것으로는 견줄 값을 늘리지 않는다. 그러지 않으면 `same` 결정이 레코드로 함께 있던 것을 갈라놓는다.
   - (보충) 결정도 입력이다(P1(나)). `same` 나무의 객체를 이루는 레코드(결정 없이 계산한 묶음 가운데 그 객체의 자리 키를 가진 것)는 한 무리다. 먼저 레코드만으로 다툼 키를 정하고, 한 무리의 레코드가 주는 같은 방식의 강한 값들을 한 값으로 보고 (나)와 (다)를 다시 판정한다. v는 두 판정에서 모두 다툼이고, v를 주는 레코드가 한 무리 밖에도 있을 때만 다툼 키다. 그래서 `same`은 다툼 키를 없앨 뿐 만들지 않고, 레코드로 함께 있던 것을 갈라놓지 않는다. 같은 무리 안에서는 `identity_conflict`가 없어지고, 합친 객체에 같은 방식의 강한 값이 둘 있는 것은 `merge_value_differs`로 알린다. 합치기 전 두 객체의 값을 견줄 때는 강한 키의 속성을 뺀다. 강한 키의 두 값은 두 객체였던 적이 있든 없든(새 KG, 결정 뒤에 온 레코드) 한 곳에서, 계산을 적용한 뒤 `same` 결정의 레코드가 지금 걸린 객체의 강한 키를 보고 값이 둘인 키의 이름으로 알린다. 알림은 결정의 쌍이 아니라 지금 객체마다 한 번이고(결정의 두 ID가 모두 지금 객체가 아니어도 알린다), 실행마다 새로 써서 값이 하나가 되면 없어진다. `different`는 지금처럼 서로 잇지 않는 조건이다. 모든 키가 다툼 키인 레코드는 어느 객체에도 걸지 않고 미해결로 남긴다. 다툼 키의 색인 줄은 지운다.
   - (보충) `different`의 두 편은 서로 맞지 않는 것으로 친다(`same` 무리를 한 묶음으로 보는 위의 보충과 대칭이다). 편은 결정 대상이 가진 강한 키 값으로 정한다. 두 편의 레코드나 묶음이 함께 주는 **약한** 키 값은 강한 키 값이 서로 다른 두 묶음이 함께 주는 것처럼 다툼 키다. 그 값만 주는 레코드는 어느 객체에도 걸지 않고 미해결(`identity_conflict`)로 남는다. 그러지 않으면 그 약한 값이 읽는 순서에 따라 한쪽 객체에 붙는다. 한 레코드가 두 편의 강한 키를 함께 주면 어느 편의 말도 아니므로 여기에 넣지 않는다(3번의 끊기가 다룬다). 강한 값 자체는 이 규칙으로 빼지 않고, 결정이 없는 계산의 결과는 바뀌지 않는다.
   - (보충) 다툼 키는 식별자 주장에도 같다. 색인 줄을 지우듯 그 값은 어느 객체의 식별자도 아니다. 그 값을 주장한 레코드는 진 주장처럼 `identity_conflict`로 남고 다음 실행에서 다시 읽는다.
   - 이렇게 뺀 뒤 (키 우선순위, 키 서명) 순서로 잇고, `different`인 두 편을 만나게 하는 연결은 거절해 뒤 키를 그 레코드에서 빼며 `identity_conflict`를 낸다.

   "두 객체가 함께 주장하는 키는 어느 쪽에 대해서도 말하지 않는다"(REQ-882)를 키 단위로 지키는 것이다.
5. **ID**(결정 3).
6. **값, 식별자, 링크.** 묶음의 레코드로 값을 `graph.OrderValues` 하나로 고르고, 식별자를 정하고, 링크 참조를 묶음으로 풀어 링크를 만든다. 관계 개수 제한은 정체에 영향을 주지 않는다. 결정 없이 수집할 때와 같은 문제 코드와 같은 선택 규칙으로 링크만 처리한다(ADR-0123).
   - (보충) 선택 규칙에는 같은 소스 안에서 KG에 있고 이번에도 남는 링크가 `:1` 끝을 지키는 것이 들어 있다(ADR-0123 결정 4, REQ-849). 그래서 병합 뒤 남는 링크는 처음부터 만든 KG가 고른 링크와 다를 수 있다. 객체, 링크의 수, `cardinality` 문제의 수는 같다.
7. **출력.** 앞 상태와의 차이를 낸다: 객체 열기와 닫기, 색인 줄, 식별자, 링크, 중복 후보, 식별 이력(결정 10).

부모가 합쳐지면 그 아래 같은 (타입, 서명)의 자식은 같은 키가 되어 저절로 한 묶음이 되고, 부모가 나뉘면 다시 둘이 된다. 자식 병합 장치, 색인 줄 복사, 충돌 목록이 필요 없다.

(보충) 자식은 부모가 정해진 뒤에 정한다. 같은 실행에서 아직 객체가 정해지지 않은 레코드가 남아 있는 객체를 부모로 가리키는 자식은 그 레코드가 정해질 때까지 기다린다. 그러지 않으면 자식이 옛 부모를 따라가, 읽는 순서에 따라 합친 부모 아래에 같은 자식이 둘 남는다.

**레코드가 객체를 합쳐도 되는 이유.** 식별 키가 같다는 것은 정의상 같은 실체라는 뜻이다. ADR-0242의 "합치는 길은 사람의 결정 하나뿐"은 주소·이름 같은 **약한 근거**로 찾은 후보를 합칠 때의 원칙으로 좁힌다. 처음 수집은 지금도 키를 함께 주는 레코드로 한 객체를 만든다. 결과가 지금 레코드 집합만으로 정해지려면 나중에 온 레코드도 같아야 한다. 대신 레코드가 이미 있는 두 객체를 합치면 식별 이력에 병합 사건(`cause: record`)을 남겨 보이게 하고, 사람이 `different`로 되돌릴 수 있다(`different`가 이긴다). 약한 키(BMC MAC 등)도 식별 키라서 이 규칙으로 합친다. 재사용되거나 복제된 값이 다른 장비를 합칠 수 있고, 그때는 사건을 보고 `different`로 바로잡는다.

### 3. ID 규칙과 기억

기억은 레코드마다 **지금 객체**(`record_ref`)와 **병합 전 ID**, 그리고 **객체 목록**(ID, 처음 나온 변경 번호, 병합돼 닫혔는지)이다. 색인 줄은 "이 키가 지금 어느 ID인가"를 빨리 찾는 출력이다. 병합 전 ID는 병합이 레코드를 옮길 때만 적는다(여러 번이면 첫 것). 레코드가 직전 키를 하나도 안 가지게 되면 후보를 만들기 전에 지우고, 그 ID로 돌아가면 지운다. 분리 때 흡수됐던 ID를 되찾는 용도다.

묶음 하나의 ID 후보(앞이 이긴다):

1. 그 묶음에 걸린 `same` 나무의 뿌리(남는 쪽) 가운데 KG에 있는 것
2. 묶음의 키로 만든 ID 가운데 **열려 있는** 것
3. **지금 객체**(열린 것): 직전 키를 지닌 레코드가 그 객체에 있고, 그 객체에 원래 있던(병합 전 ID가 없는) 레코드도 묶음에 있을 때 (보충) 다툼 키는 레코드가 지닌 키가 아니다(결정 2-4 (나)). 바뀌지 않은 직전 키가 다툼 키뿐이면 직전 키를 안 지닌 것이고, 새 키가 만드는 ID를 받는다.
4. 병합 전 ID. **다른 묶음이 가진 키로 만든 ID는 뺀다**
5. 묶음의 키로 만든 ID 가운데 닫힌 것(되살림)
6. 새 ID(남는 쪽이 있으면 그 우선 키, 아니면 묶음의 우선 키)

배정은 순위별로 모든 묶음에 대해 한다(2번을 다 준 뒤 3번). 같은 순위에서 여러 묶음이 한 ID를 주장하면 키 우선순위(모델 순서, 서명)가 앞인 묶음이 갖는다. 한 묶음에 후보가 여럿이면 `seq_from`이 이른 것, 그다음 ID가 작은 것이다. `different`의 한 쪽 묶음은 상대 객체의 ID를 갖지 않는다. 다툼 키는 어느 묶음의 키도 아니므로 그 키로 만든 ID는 후보 2, 5, 6에 나오지 않고, 후보 4의 "다른 묶음이 가진 키의 ID 제외"에도 걸리지 않는다(병합 전에 그 ID였던 묶음은 되찾을 수 있다. 다툼 키는 아무도 갖지 않으므로 ID가 겹치지 않는다). 키가 다 바뀐 레코드는 지금처럼 새 객체다(REQ-882, ADR-0255 결정 8). 자식 묶음의 키 ID는 지금 부모 ID 아래에서 만든 것이다. 이번에 어느 묶음도 갖지 않은 ID는 닫고(얼린 것은 빼고), 다시 나타나면 같은 ID로 되살린다.

**두 번째 계산이 아무것도 바꾸지 않는 이유.** 첫 계산을 적용하고 같은 레코드와 결정으로 다시 계산한다.

1. 묶음은 레코드의 키와 결정만 보므로 같다. 각 묶음 B가 같은 ID X를 받으면 된다. 두 번째에는 모든 레코드가 직전 키를 지녔고 지금 객체가 X다.
2. X가 뿌리(후보 1)였으면 다시 후보 1이다.
3. B의 키 k로 만든 `⟨k⟩`가 열려 있는데 X가 아닌 경우를 본다. 첫 계산에서 다른 묶음이 `⟨k⟩`를 가질 길은 후보 3뿐이다(1은 k가 든 묶음의 나무, 2·5·6은 자기 키, 4는 제외 조건). 그러면 `⟨k⟩`는 첫 계산 전부터 열려 있었으므로(얼린 객체도 같다) B도 후보 2로 견줬고, (`seq_from`, ID)가 앞선 X를 골랐거나 X가 뿌리다. 그래서 두 번째에도 X를 고른다. X가 후보 3이나 4에서 온 것이면 B에는 열린 `⟨k⟩`가 없었다(있었으면 후보 2에서 받았다).
4. X가 키의 ID도 뿌리도 아니면 첫 계산에서 후보 3이나 4였다. 3이면 원래 있던 레코드가 그대로고, 4면 돌아온 레코드의 병합 전 ID를 지워 원래 있던 레코드가 된다. 어느 쪽이든 두 번째의 후보 3이다. 3번에 따라 앞선 후보가 없으므로 X를 받는다. 키의 ID인 X는 두 번째에 열려 있으므로 후보 2다.
5. 레코드가 옮겨 가지 않으므로 병합 전 ID, 객체의 열림, 식별 이력도 바뀌지 않는다. 자식은 조상 사슬이 짧은 것부터의 귀납으로 같다(부모 ID가 같으면 키가 같다).

계산이 자기 출력을 보고 다시 계산을 걸지 않으므로 반복 횟수를 셀 것도 없다.

**ID 약속의 범위.** 묶임, 값, 링크는 `same`을 철회하면 늘 병합 전과 같다. 객체 ID는 다음을 다 만족할 때만 보장하고, 그 밖에는 "흡수됐던 ID를 되찾는 것이 원칙"이다.

- `same`을 넣고 다른 변화 없이 철회한다.
- 흡수 ID가 흡수 쪽이 가진 키로 만든 것이다. (구현 주석: "흡수 쪽이 가진 키"는 흡수 쪽 **묶음**의 키다. 객체 아래 레코드가 스스로 적은 키만으로 읽으면 이 보장이 깨지는 순서가 있다.)
- 흡수 쪽 키로 만든 다른 살아 있는 객체가 없다.
- 흡수 쪽 레코드가 그 전에 병합으로 옮겨진 적이 없다.

증명: 묶음은 기억을 보지 않으므로 철회하면 흡수 쪽 묶음이 병합 전과 같다. 흡수 ID를 Y라 한다. 병합으로 Y가 닫혔으면 흡수 쪽 레코드가 모두 옮겨 가 병합 전 ID가 Y이고, 철회할 때 열린 키 ID가 없고(둘째, 셋째 조건) 원래 있던 레코드도 없어 후보 4가 Y다. Y가 닫히지 않았으면(`different`로 일부 레코드가 Y에 남은 경우) Y는 이 묶음의 키로 만든 열린 ID라 후보 2가 Y다.

보장 밖에서 ID가 달라져도 옛 ID로 읽으면 지금 객체에 닿는다(결정 10의 안내 사건).

### 4. 결정이 무엇을 가리키는가

세 방식을 견줬다.

| 상황 | 객체 ID만(키의 ID, 레코드가 처음 있던 ID) | 레코드 쌍만 | 키 먼저 + 대표 레코드 |
|---|---|---|---|
| 합친 동안 키가 바뀜 | 처음부터 만들면 × | ○ | ○ |
| 빈 KG에 결정 먼저 | 키의 ID를 "KG에 없어도" 보면 ○ | ○ | ○ |
| 다른 KG, 새 KG | 키가 바뀌었으면 × | 같은 소스를 읽어야 ○ | ○ |
| 소스 교체(원본 키가 바뀜) | ○ | 결정이 조용히 풀림 | ○ |
| 모두 사라졌다 돌아옴 | 키가 같으면 ○ | 원본 키가 같으면 ○ | 둘 중 하나만 같으면 ○ |

레코드가 처음 있던 객체의 ID는 그 KG가 키가 바뀌기 전에 그 레코드를 읽었을 때만 있으므로 결정을 거는 데 쓸 수 없다. **결정 행에 대표 레코드를 함께 저장한다.** 원본 키는 원문이 아니라 해시다: (소스 id, 데이터셋, 원본 키)를 KG와 무관한 같은 방식으로 해시한다. 해시 옆에 피드 이름을 적는다(보충. 한 줄이 같은 타입의 객체 둘을 만들 수 있다).

결정에 나오는 객체마다 아래를 차례로 보고, **처음으로 무엇이든 찾은 단계**의 것이 그 객체의 자리다.

1. 그 객체 ID를 만든 키
2. 그 객체의 대표 레코드
3. 그 객체의 나머지 `keys`
4. 없으면 그 객체는 이 KG에 없다. 편에 이을 것이 없는 결정은 문제 목록에 올린다.

- 1이 먼저라 바깥 결정의 `keys`가 안쪽에서 흡수한 키를 다시 끌어오지 않는다.
- 대표 레코드가 그 객체의 키를 하나도 안 가지면(원본 줄을 다른 장비에 다시 씀, 또는 값 고침 — 데이터만으로는 구별 못 한다) 결정은 위 순서대로 걸되 "확인할 것"으로 보인다.
- 대표 레코드는 서버가 제안을 만들 때 채운다. 한 객체에 많아야 4개. 정의 스키마의 `DefDuplicatesExceptionRow`에 `records` 필드가 더해진다.
- 남는 쪽 ID가 이 KG에 없으면(빈 KG, 다른 KG에서 정한 결정) 글자 그대로 만들지 않는다. 그 묶음은 결정 3의 후보 2~5를 그대로 따르고, 없으면 후보 6이다. 곧 남는 쪽의 키가 묶음에 있으면 그 우선 키로, 없으면 묶음의 우선 키로 만든 새 ID다(순서를 하나로 둬야 위 증명이 선다). 그 KG가 아직 읽지 않은 레코드의 키로는 ID를 만들지 않는다. 결정에는 키의 서명만 있고 ID는 키의 값으로 만든다. 그래서 남는 쪽 레코드를 나중에 읽는 KG의 ID는 먼저 읽는 KG와 다를 수 있다. 남는 쪽 레코드가 없어도 남는 쪽 ID가 KG에 있으면 그 ID를 쓴다.
- 한 객체가 결정 여러 행에 나오면 행마다 자리를 찾아 모두 합친다(보충. 그러지 않으면 뒤 결정의 대표 레코드가 앞 결정의 자리를 덮어 레코드가 떨어져 나간다).
- 결정은 서버의 모든 KG에 같은 뜻으로 적용한다(ADR-0264 결정 11).

### 5. 모순되는 결정은 저장할 때 거절한다

견주는 단위는 객체 ID다.

1. `same` 행(흡수 → 남는 쪽)은 **나무 모양**이다. 한 객체는 한 번만 흡수되고, 고리가 없다.
2. `different`의 두 객체는 `same`으로 이어진 같은 나무에 있지 않다.

| 거절 코드 | 언제 | `fix` |
|---|---|---|
| `identity_exceptions.row.contradiction` | A~B 같다, B~C 같다인데 A~C 다르다(어느 것이 나중이든) | `These two are one object through the decisions in chain. Change one of those decisions to different, then decide this pair.` |
| `identity_exceptions.row.merged_twice` | 이미 X에 흡수된 객체를 Y에 합침 | `The object is already merged into survivor. Decide survivor and the other object instead.` |
| `identity_exceptions.row.already_same` | 이미 한 나무인 둘을 또 `same` | `The two are already one object through the decisions in chain. There is nothing to decide.` |

- 지금의 정의 문서 검사와 같은 모양(422 `invalid_input.field`)이다. `duplicates.ExceptionsDoc.Check`와 정의 세트 검사(상위·하위 타입에 걸친 것)에 두고 제안을 만들 때와 병합할 때 돈다.
- 이 규칙으로 막을 수 없는 것은 데이터가 만드는 모순이다. 그때는 `different`가 이기고 상태를 `decision_contradicted`로 알린다.
- 부모가 합쳐져 하나가 된 자식끼리의 `different`는 지금의 409 `parent_merged_first`로 거절하고, 다른 KG에서 정해 여기 걸리면 `decision_contradicted`다.

### 6. 결정, 분리, 업그레이드

- **결정이 바뀌면** 그 결정의 객체가 있는 묶음의 레코드와 그 아래 자식을 범위로 하는 **다시 계산 차례**를 KG의 줄에 넣는다. 원본을 읽지 않는 실행이고 결정 2의 계산을 돌린다.
- **`same` 철회**는 "같다고 말하지 않음"이다. 레코드가 잇지 않으면 나뉘고, 레코드가 이으면 결정 2의 4를 따른다. **`different`**는 레코드가 이어도 떼어 놓는다. 잇던 레코드는 한쪽에만 남고 다른 쪽 키는 그 레코드에서 빠진다(결정 2의 3, 4). 그래서 한쪽에 남을 레코드가 잇던 레코드뿐이면 그쪽 객체는 되살아나지 않고, 그쪽 키만 주는 다른 레코드가 있어야 되살아난다(보충).
- **지켜지지 못하는 결정은 둘뿐이다.** 모순(`decision_contradicted`)과 못 읽는 객체 때문에 계산할 수 없음(`blocked`, 원인 코드와 `fix`). 관계 개수 제한으로는 막지 않는다.
- **적용 상태**는 계산의 결과다. 차례가 줄에 있으면 `applying`, 마지막 계산이 지켰으면 `applied`. 어느 행(행의 해시)을 어떻게 했는지는 출력 표 하나에 두고, 지금 결정과 다른 것이 "다시 계산할 것"이다.
- **업그레이드.** v0.1.0-beta.3에는 병합이 없다. KG마다 한 번 **전체를 범위로 계산하는 차례**를 돌린다. 지금 객체(`record_ref`)와 키 사본을 채우고 결정 2의 규칙을 KG 전체에 적용한다. **지금 `identity_conflict`로 둘인 객체 가운데 강한 키 값이 어긋나지 않는 것은 업그레이드 때 합쳐진다.**
  - 업그레이드만 예외로 두지 않는다. "처음부터 만든 것과 같다"는 업그레이드한 KG에도 지킨다.
  - 옛 `identity_conflict`를 `different` 결정으로 바꿔 넣지 않는다. 사람이 내린 결정이 아니라 지난 읽기 순서의 결과였다.
  - 대신 보이게 한다. 합쳐진 객체마다 식별 이력에 병합 사건(`cause: upgrade`)을 남기고, 합쳐진 쌍의 수를 로그에 쓰고, 목록은 `identity-events`의 `filter[cause][equals]=upgrade`로 읽는다. 업그레이드 안내서와 릴리스 노트에 "합쳐진 것을 확인하고, 다른 것이면 `different`로 되돌린다"를 적는다.
  - 개발 빌드의 `dup_merge`는 옮길 것 없이 지운다(병합은 결정에서 다시 계산된다).
- 후보 훑기는 그대로다. 후보 상태는 결정과 KG에서 계산한다.

### 7. 동시성

- KG마다 줄 하나에 수집 실행, 결정 다시 계산, 업그레이드 정리가 선다. 결정 적용기의 직접 쓰기를 없앤다. 다시 계산 차례는 **자기 종류의 차례**이고 소스의 실행 자리를 빌리지 않는다.
- 차례는 시작할 때의 결정을 읽는다.
- 사람의 확인을 기다리는 실행은 줄에서 빠지고(ADR-0260), 확인되면 다시 계산하고 적용한다.
- `graph_head_moved`는 결함일 때만 난다. 나면 다시 계산한다.

### 8. 원문을 못 읽을 때와 얼린 객체

- 수집 때 레코드마다 **마지막 식별 키(서명)와 문맥 부모 참조**를 표 하나에 저장한다. 원문을 못 읽어도(선언이 바뀜, 소스를 쓸 수 없음) 이 사본으로 계산한다. 입력의 사본이지 계산 결과가 아니다. 사본은 계산을 적용할 때 갱신한다("직전 키" = 마지막으로 적용된 계산의 키). 문맥 키의 직전 키는 부모 객체 ID가 아니라 부모 키의 서명으로 견준다(보충: 부모가 합쳐지거나 나뉘어도 자식의 키는 그대로다).
- 그래도 계산할 수 없는 객체(사본도 원문도 없는 옛 객체, 객체를 폐기하지 않는 피드의 레코드 없는 객체, 수집이 만들지 않은 링크·객체)는 **얼린다**: 닫지도 나누지도 않고 그대로 둔다. 결정이 그것을 닫거나 나눠야 하면 그 결정만 `blocked`다.
- 폐기할 수 있는 객체(`expRetirable`)만 닫는다.
- (보충) 객체를 폐기하지 않는 피드의 규칙(레코드 없는 객체를 닫지 않고 얼린다)은 레코드가 피드에서 **사라진** 객체의 것이다. 레코드가 피드에 그대로 있는데 식별 결과로 다른 객체로 옮겨 가서 객체에 남은 레코드가 없으면, 그 객체에는 남을 근거가 없으므로 피드의 폐기 설정과 관계없이 닫는다. 처음부터 만든 KG에는 그 객체가 없다.
- 남겨야 하는 객체에서 분리로 레코드가 빠지면, 그 레코드가 준 값과 식별자는 지우고 이름만 남긴다(REQ-1932의 "합치기 전 상태로"를 바꿈).

### 9. 범위

바뀐 레코드와 바뀐 결정에서 시작해 더해지는 것이 없을 때까지 넓힌다.

- 결정의 상대 쪽 묶음
- 범위 묶음이 주장하는 ID를 지금 가진 묶음
- 문맥 키의 자손(첫 문맥은 색인, 둘째 이후는 링크)
- 빠진 레코드의 옛 객체
- 범위에 든 레코드의 키를 주는 다른 레코드, 더해지는 것이 없을 때까지(연결을 거절해 뺀 키 포함. 보충: 거절한 연결 너머까지 봐야 일부 계산이 전체 계산과 같다)
- (보충) 계산하는 동안 레코드가 다른 객체로 옮겨 가거나 어느 객체에도 걸리지 않게 된 객체의 자손. 원인(레코드, 결정, 업그레이드)은 묻지 않는다. 범위를 처음 넓힐 때에는 부모가 옮겨 갈지 알 수 없는 경우(같은 새 약한 키를 함께 주는 새 레코드 둘 등)가 있어, 옮겨 간 것을 본 뒤에 그 자손을 더해 다시 계산한다. 레코드가 옮겨 가지 않는 실행에서는 아무것도 더하지 않는다.

**키 조합이 바뀌지 않은 레코드는 다시 읽혀도 식별 범위를 넓히지 않는다.** 연결은 레코드가 아니라 서로 다른 키 조합 단위로 계산한다. 값 다시 계산의 범위는 지금처럼 따로다. 전체를 범위로 하는 계산은 시험과 점검용으로 남긴다.

### 10. 식별 이력

- 병합·분리 사건은 앞 상태와의 차이에서 만든다. 닫히는 객체의 옛 키가 Y에 있으면 병합, 새로 열리거나 되살아나는 객체가 X의 옛 키를 가지면 분리다. 닫혔던 ID를 되살리면 다른 객체와 상관이 없어도 되살림 사건을 남긴다(그래야 그 ID의 앞선 병합을 더는 따라가지 않고, 따라가기가 고리를 만들지 않는다). 부모를 따라 합쳐진 자식은 `cause: parent_merge`다. 링크의 옛 ID와 새 ID의 대응(`link_map`)도 차이에서 만든다.
- **레코드가 모두 옮겨 가 닫히는 객체(보충).** 색인 줄이 따라가지 않은 채 닫히는 객체의 레코드가 다른 객체로 옮겨 갔으면 옛 ID가 어디로 갔는지 남긴다. 옮겨 간 객체가 하나면 병합 사건(`cause: redirect`, 되돌릴 수 없음), 둘 이상이면 옮겨 간 객체마다 분리 사건(`retired`는 옮겨 간 객체, `into`는 닫힌 옛 객체)이다. 다툼 키는 아무도 갖지 않고 바뀐 키는 옛 객체에 없던 것이라, 이 사건이 없으면 옛 ID를 따라갈 수 없고 업그레이드 요약의 분리 수에서도 빠진다. ID 순위(결정 3)는 그대로다.
- **원인(보충).** 병합·분리 사건은 `cause`를 갖고 API가 그대로 내보낸다. `filter[cause]`(`equals`, `in`)로 거른다.
  - 원인은 **어느 실행이 계산했는지가 아니라 무엇이 바뀌었는지**로 정한다.
  - `decision`: 그 KG를 지난번에 계산한 뒤 바뀐 결정(새 결정, 고친 결정, 거둔 결정)이 닿는 객체(결정의 두 객체와, 병합 사건을 따라 그것이 들어간 객체)에서 합쳐지거나 갈라졌다. 병합은 `same` 결정이 두 객체의 키를 잇거나 한 나무로 묶는 경우도 `decision`이다. 수집 실행이 결정의 차례보다 먼저 계산해도 같다. 같은 실행에서 레코드도 바뀌었으면 `decision`을 앞세운다.
  - `record`: 그 밖에 레코드가 바뀌어 합쳐지거나 갈라졌다.
  - `parent_merge`: 부모를 따라 자식이 합쳐지거나 갈라졌다. 분리에도 같은 이름을 쓴다.
  - `redirect`: 안내 사건.
  - `upgrade`: 업그레이드 차례에서 레코드 때문에 합쳐지거나 갈라졌다.
  - 되살림 사건과, 원인을 적기 전에 저장한 사건은 `cause`가 없고 `filter[cause]`에 걸리지 않는다.
- **흡수된 쪽의 키(보충).** 병합 사건은 흡수된 객체가 그때 가진 정체 키(키 종류, 값)를 저장하고 `absorbed_keys`로 내보낸다. 키 종류의 이름은 결정 줄의 `keys`와 같다. 열린 속성만 키가 될 수 있어(ADR-0113) 비밀 값은 담기지 않고, 그래도 지금 모델에서 열린 속성이 아닌 것은 내보내지 않는다. 안내 사건은 앞 병합의 키를 물려받는다. 객체였던 적이 없는 ID(처음 수집부터 한 객체였던 `same`)의 사건에는 키가 없다. 병합을 되돌릴 때 흡수된 객체에서 읽을 키가 없으면 저장한 강한 키를 결정 줄에 적는다.
- **지켜진 `same`마다** 흡수된 ID의 병합 사건을 이력에 남긴다. 처음 수집부터 이어져 흡수된 객체가 없었던 경우에도 남겨 `identity-events`의 되돌리기가 되게 한다. 사건에는 결정의 쌍을 함께 적는다.
- 레코드가 두 객체를 합친 사건은 `cause: record`(업그레이드 차례에서는 `cause: upgrade`)이고 되돌릴 수 있다(되돌리기는 `different` 결정). 사건에 흡수된 쪽의 키와 대표 레코드 해시를 함께 적어 되돌리기 결정에 쓴다(보충).
- 옛 객체 ID로 읽기는 식별 이력의 마지막 병합(뒤에 분리·되살림이 없는 것)을 따른다.
- **안내 사건.** 분리(결정 철회 포함)에서 흡수됐던 ID 대신 다른 ID가 쓰이면 "옛 ID → 지금 ID"를 남긴다. 이를 위해 모든 병합 사건(결정, 레코드, 부모)에 흡수 쪽의 키와 대표 레코드 해시를 적는다. 계산을 적용할 때, 닫혀 있는 ID Y의 마지막 병합 사건에 적힌 대표 레코드가 있는 객체 Z가, Y를 지금 따라가면 닿는 객체와 다르면 `Y → Z` 병합 사건(`cause: redirect`, 되돌릴 수 없음)을 남긴다(보충: 종류와 `cause`). 더 남길 것이 없을 때까지 본다(앞의 안내가 뒤의 따라가기를 바꾼다). 대표 레코드가 없어졌으면 남기지 않는다. Y가 살아 있으면(그 키를 다른 레코드가 주면) Y는 그 객체로 읽히고 안내하지 않는다. 일부 범위를 계산할 때는 이번에 열리거나 닫히거나 되살아난 ID를 거치는 사건과, 대표 레코드가 범위에 든 사건을 본다.
- 안내 사건을 만들 때 앞선 사건을 읽지만 쓰는 곳은 식별 이력뿐이다. 묶임과 ID 계산은 이력을 읽지 않는다(P1).

### 11. 걷어 내는 것과 남기는 것

- 걷어 냄: `dup_merge`와 그 쓰기 전부, 결정 적용기의 객체 쓰기, 병합·분리 배치 계획, 이어 하기와 고치기 코드, 자식 병합과 색인 줄 복사, 늦은 키 가르기, 반복 횟수 세기.
- 남김: 후보 훑기, 결정 정의, 식별 SQL(결정 2로 넓힘), 값 순서, 식별 이력(출력), 링크 ID 규칙, 부모가 없어진 자식을 따라가는 조회.
- **감사(보충).** 식별의 변화는 식별 이력(결정 10)이 기록하고, 감사 로그는 사람의 일을 기록한다: 결정 제안과 되돌리기(`duplicate_decision_proposed`, 되돌리기는 `identity_event`를 함께 적는다), 정의 쓰기, 결정의 반영(`duplicate_decision_applied`). 계산이 한 병합·분리를 하나씩 적던 `identity_merge_applied`, `identity_split_applied`와 `recompute_repeated`는 새 경로에 없다.

## 들어가는 길

| 일 | 어디서 | 새 계산의 입구 | 걷어 내는 것 |
|---|---|---|---|
| 수집 실행 | `ingest/flow_stages.go`의 `compute` → `pgingest/identify.go` | 범위 단계를 새로 두고 `decide`를 묶음·ID 규칙으로 바꾼다 | `Flow.Scope`, `Joins: keyJoins()`, `pgstore/kgstaged_join.go` |
| 스트림 변경 | `ingestsvc/streamwindow.go` → 같은 단계 | 같음 | 같음 |
| 시험 수집, 명령줄 `ingest run`, `ingest import` | 같은 단계(시험 스키마에서는 KG를 읽기만) | 같음 | 같음 |
| 결정 저장 | `kgread/duplicates_draft.go`, `duplicates/exceptions.go`의 `Check` | 대표 레코드 채우기, 모순 거절(새로) | — |
| 결정이 바뀜 | `cmd/praxium/dupdesk.go`의 `applyKG` | `ingestsvc/recompute.go`(자기 종류의 차례) | `duplicates.Reconciler.Pass`의 적용 부분 |
| 되돌리기 요청 | `kgread`의 `identity-events/{id}:revert` | 제안 → 위와 같음 | `MergeKeyLines`, `key_assignments` 검사 |
| 업그레이드 | `pgschema/generations.go`와 채우기 차례 | 다시 계산 차례 | `duplicates/recontext.go`, `born.go` |
| 옛 ID 읽기 | `kgread/resolve.go` → `SurvivorsOf` | 식별 이력 | `pgduplicates`의 `dup_merge` 조회 |
| 후보, 적용 상태 읽기 | `kgread/duplicates*.go` | 결과 표 | `dup_apply`의 상태 쓰기 |

`ingest.Runner`(`ingest/run.go`, `derive.go`)의 식별은 시험이 SQL 식별과 견주는 데만 쓴다. 규칙이 바뀌면 이 견줌 시험(`pgingest/*parity*`)의 기대를 함께 정해야 한다.

## 앞 결정과의 관계

| ADR | 바뀌는 것 | 남는 것 |
|---|---|---|
| 0108 | "색인에 있는 키를 가진 레코드는 그 첫 키의 객체"라는 규칙 | SQL로 하는 것, round와 label 단계 |
| 0242 | 결정 2의 "합치는 길은 사람의 결정 하나뿐"(약한 근거 후보로 좁힘), 결정 3의 "이미 두 객체면 `same`을 잇지 않는다", 행의 모양(`records`), 결정 4의 절차, 철회해도 합친 채, `waiting_for_lease`, `too_large` | 후보 찾기, 판정 함수, 결정은 정의, 약한 근거로는 자동으로 합치지 않는다, `different` |
| 0255 | 결정 3~6(분리 배치, `key_lines`, `key_assignments`), 결정 8 가운데 결정에 걸린 레코드 | 결정 1, 2, 8(키가 다 바뀌면 새 객체) |
| 0263 | 결정 1, 3, 4, 6, 7 | 결정 2(XOR 섞기), 결정 8 |
| 0264 | 결정 6 가운데 병합 계획의 값 고르기, 결정 9 | 값 순서 하나, 이름, `waiting`, 결정 11 |
| 0265 | 결정 2~5, 4-1, 9의 옮긴 객체 표시, 11 | 결정 1(처음부터 만든 것과 같다), 6, 7, 8, 10 |

`docs.ts link-amends`는 봉인할 때 돌린다.

## 이유

- 정체를 정하는 곳이 하나면 곳끼리 맞추는 코드가 필요 없다. 합치기, 분리, 업그레이드가 수집과 같은 코드를 지나므로 시험이 지키는 범위가 겹친다.
- 결과가 지나온 순서에 덜 기댄다. 무작위 작업 순서의 KG를 처음부터 만든 KG와 견주는 시험이 곧 명세가 된다.

### 공개 자료와 견줌

| 공개 자료에서 본 것 | 이 결정 |
|---|---|
| 새 레코드를 기존 묶음에 붙이기만 하는 증분은 순서에 기대고 품질이 가장 낮았다([Gruenheid 외, VLDB 2014](http://www.vldb.org/pvldb/vol7/p697-gruenheid.pdf)) | 영향받는 묶음을 통째로 다시 계산한다 |
| 이어 계산한 것이 처음부터 한 것과 같으려면 알고리즘에 그 성질이 있어야 한다([Whang & Garcia-Molina](https://stevenwhang.com/IncrementalER_VLDBJ.pdf)) | 부분 = 전체를 시험으로 고정한다 |
| 묶음 수가 정해져 있지 않으면 must-link와 cannot-link의 모순은 저장할 때 알 수 있다([Davidson & Basu](https://web.cs.ucdavis.edu/~davidson/constrained-clustering/CAREER/Survey.pdf)) | 결정 5 |
| 사람 결정에 결과 ID를 섞으면 무엇을 같다고 했는지 흐려진다([nomenklatura 코드](https://github.com/opensanctions/nomenklatura/blob/main/nomenklatura/resolver/resolver.py)) | 키와 대표 레코드로 건다 |
| 병합을 상태로 저장하면 분리 때 값·관계·외래키를 따로 되돌려야 한다([분리의 영향](https://docs.informatica.com/master-data-management/multidomain-mdm/10-4/data-steward-guide/managing-data/editing-and-adding-records-manually/effects-of-unmerging-a-row.html)) | 병합 상태를 두지 않는다 |
| 묶음 ID를 최소 레코드 ID로 정하면 소속이 바뀔 때 흔들린다([Splink](https://github.com/moj-analytical-services/splink/discussions/873), [Senzing](https://senzing.zendesk.com/hc/en-us/articles/4415858978067-How-does-an-Entity-ID-behave)) | ID는 소속 판정과 따로 정한다 |

## 대안과 기각 사유

- **지금 구조를 두고 결함마다 고친다.** 결함이 되풀이됐다.
- **`dup_merge`를 유일한 원본으로 만든다.** 기록과 레코드가 어긋난 때가 남고, 값과 링크를 두 벌 계산한다.
- **KG 전체를 매번 다시 만든다.** 비용이 KG 크기에 비례한다(시험·점검용으로만).
- **결정을 객체 ID로만, 또는 레코드 쌍으로만 저장한다.** 결정 4의 표.
- **결정에 순번을 달아 뒤의 것이 지게 한다.** 저장할 때 거절하는 쪽이 사람에게 바로 보인다.
- **객체를 합치거나 나누는 실행을 사람 확인으로 멈춘다.** 채택하지 않았다(결정 2의 4).
- **따로 있는 두 객체는 다리 레코드가 와도 합치지 않는다.** "합쳐진 객체는 뒷받침 레코드가 와도 안 나눈다", "결과는 지금 레코드 집합만으로 정해진다"와 함께 만족할 수 없다. 레코드 집합이 같은 두 길이 다른 답을 요구한다. 마지막 것이 이 설계의 중심이라 첫째를 좁혔다.
- **두 묶음이 각각 다른 레코드로 받쳐지면 잇지 않는다.** UUID만 주는 소스를 더하면 합쳐져 있던 객체가 나뉜다.
- **관계 개수 제한을 정체 계산에 넣는다.** 링크는 정체 뒤에 나오므로 순환이고, 객체가 저절로 나뉜다.

## 깨지는 변경

| 대상 | 영향 |
|---|---|
| 레코드가 이미 있는 두 객체의 키를 함께 줌 | 지금은 앞 키의 객체에 걸고 `identity_conflict`. 새 규칙은 값이 어긋나지 않으면 **합친다**(REQ-882의 그 대목이 바뀐다) |
| **업그레이드** | **지금 `identity_conflict`로 둘인 객체 가운데 강한 키 값이 어긋나지 않는 쌍이 업그레이드 때 합쳐진다.** 되돌리려면 `different` 결정 |
| `identity-events` | `cause`에 `record`, `upgrade`, `redirect`와 `filter[cause]`가 더해진다. 분리 뒤 옛 ID를 안내하는 병합 사건이 생긴다. 처음 수집부터의 병합도 사건이 있다. 분리 사건이 데이터만으로 새로 생길 수 있다 |
| `key_lines` (후보, 식별 이력, `problems`) | 없어진다 |
| `key_assignments` (결정 행, 되돌리기 요청, 정의 스키마) | 없어진다. 받으면 422 |
| 결정 제안 | 모순이면 422(새 코드 셋). 지금 받던 것을 거절한다 |
| 결정 행 | `records` 필드가 더해진다 |
| 후보의 `apply_state` | `waiting_for_lease`, `too_large`가 더 나오지 않는다. `blocked(graph_cardinality)`가 없어지고 링크 문제만 남는다 |
| 후보의 `state` | `merged_without_decision`이 나오지 않는다 |
| `problems`의 `merge_refused` 위치 | `graph_cardinality`, `graph_identifier_taken`, `key_origin_unclear`, `recompute_repeated`가 없어진다. "결정을 걸 곳이 없음", "확인할 것"이 더해진다 |
| 결정에 걸린 레코드의 키 변경 | 새 객체로 가지 않고 합친 객체에 남는다(REQ-1932의 그 대목이 바뀐다) |
| 남겨야 하는 객체의 분리 | 빠지는 값은 지우고 이름만 남는다(REQ-1932) |
| 옛 ID 읽기(`resolved_from`), MCP `kg_duplicates`의 모양 | 유지 |

## 무작위 검사에서 찾은 구멍과 고침

손으로만 따라가면 놓치는 순서가 있어, 묶음과 ID 규칙만 작은 프로그램으로 옮겨 무작위 순서를 돌렸다(레코드 5개, 키 S·U·M, 키 바꿈·삭제·결정·철회, 작업마다 한 번 계산). 문맥 키(자식), 값과 링크, 일부 범위 계산, 얼린 객체는 넣지 않았다. 아래 고침은 모두 본문에 반영했다.

| # | 고치기 전의 문제(2만 번 가운데) | 예 | 고침 |
|---|---|---|---|
| A | `same` 결정이 레코드로 함께 있던 것을 **갈라놓는다**(474) | 처음 UUID만 읽어 생긴 객체 `⟨U⟩`에 시리얼 S1 레코드가 붙었다. 사람이 "이 객체와 시리얼 S2 객체는 같다"고 한다. `⟨U⟩`의 자리는 키 U라 U~S2를 먼저 잇고, 그러면 S1~U 연결이 "시리얼이 어긋남"으로 거절돼 S1 레코드가 떨어져 나간다 | 값 어긋남은 레코드의 연결만 놓고 판정(결정 2의 4) |
| B | **같은 입력의 두 번째 계산이 바꾼다**(2) | a{U,M2}, d{S2,U2} → `same`(`⟨U⟩` 남음) → a가 {S2,M1}로 바뀜 → 철회 → d가 {U2}. d는 병합 전 ID `⟨S2⟩`로 돌아가는데, 다음 계산에서 S2를 가진 a가 열린 `⟨S2⟩`를 가져간다 | 병합 전 ID에서 다른 묶음이 가진 키의 ID를 뺀다(결정 3의 4) |
| C | 분리해도 흡수됐던 ID가 아니라 오래전에 닫힌 다른 ID가 되살아난다 | 묶음에 닫힌 키 ID와 병합 전 ID가 따로 있으면 앞의 것이 이긴다 | 병합 전 ID를 닫힌 키 ID 앞에 두고, ID 약속의 범위를 좁힌다(결정 3) |

A, B를 고친 규칙으로 무작위 순서 12만 개(값 2~3개, 작업 9~16개)를 돌려 "두 번째 계산의 변화, ID 겹침, `different`가 한 묶음, `same`이 갈라놓음"이 모두 0이었다. 반례를 찾는 검사이지 증명이 아니다. 두 번째 계산의 증명은 결정 3에 있다.

ID 약속의 문장별 결과(`same` 뒤 철회, 키 값 2개와 3개를 각각, 실패/검사한 수):

| 문장 | 값 2개 | 값 3개 |
|---|---|---|
| 조건 없음, 바로 철회 | 94/22025 | 66/26036 |
| 흡수 ID가 자기 키, 다른 객체가 그 키의 ID를 안 씀, 바로 철회 | 73/21114 | 56/25034 |
| 위 + 그 전에 병합으로 옮겨진 적 없음(**결정 3의 보장**) | **0/19915** | **0/23522** |
| 위 + 병합 동안 흡수 쪽 키와 무관한 레코드가 바뀜 | 12/19689 | 7/23158 |

"흡수 쪽의 키가 병합 동안 안 바뀌었으면 반드시 원래 ID"는 성립하지 않는다. 전에 데이터로 병합된 적이 있는 객체는 철회 때 그 더 옛날 ID를 되찾고, 병합 동안 다른 레코드가 바뀌어도 ID가 달라지는 순서가 있다. 더 넓게 약속하려면 병합마다 옮긴 기록을 다시 두어야 하는데, 그것이 걷어 내려는 `dup_merge`다.

## 열린 질문

- **한 키 값을 아주 많은 레코드가 주는 경우**(자리표시 값 등). 지금도 한 객체로 묶이는 위험이고, 새 계산에서는 그 키의 레코드 전부가 다시 계산 범위가 된다. "한 키 값을 너무 많은 레코드가 주면 그 키를 잇는 데 쓰지 않고 문제로 보고"하는 문턱을 둘지 정해야 한다. 값은 정하지 않는다. 구현에서 잰 뒤 정한다. 식별자 체계의 `placeholder_values`는 알려진 값만 거른다.
- **병합 동안 무관한 레코드가 바뀐 뒤 철회하면 드물게 ID가 다르다**(12/19689, 7/23158). 확인한 가장 작은 예의 원인: `different`가 함께 있어 `same`이 흡수 객체의 레코드 일부만 옮기면 흡수 ID가 닫히지 않아 옮겨 간 레코드에 병합 전 ID가 적히지 않고, 뒤에 남는 쪽 ID의 원래 레코드가 빠지면 옮겨 간 레코드가 그 ID를 이어받는다. 나머지 건은 하나씩 보지 않았다.

## 정해진 것

| 항목 | 결정 |
|---|---|
| 연결 | 값이 어긋나는 강한 키를 가진 두 묶음만 안 잇는다. 레코드 병합은 사건(`cause: record`) |
| 업그레이드 | 같은 규칙으로 KG 전체를 계산한다. 합쳐진 것은 사건, 로그, 안내서로 보인다 |
| 키가 다 바뀐 레코드 | 새 객체(지금 동작) |
| ID | 병합 전 ID를 기억한다. 후보는 뿌리, 열린 키 ID, 지금 객체, 병합 전 ID, 닫힌 키 ID, 새 ID. 같은 ID 주장의 키 우선순위는 같은 순위에서만 |
| 잇는 순서 | (키 우선순위, 키 서명) |
| 결정 | 대표 레코드 해시, `same` 나무, 모순 422, 데이터 모순은 `different` 우선, 철회는 "같다고 말하지 않음", 지켜진 `same`마다 병합 사건 |
| 계산 | 조상 사슬 길이 순서, 관계 개수 제한은 링크 문제로만, 범위 넓히기, 키 조합 단위, 키 사본과 얼린 객체, 자기 종류의 차례 |
| 그 밖(이 문서의 판단) | 식별자 임자는 지금 규칙(순서에 달림), 상위·하위 타입을 같다고 하면 좁은 타입, 레코드가 닫히면 병합 전 ID와 키 사본도 지움, 휘발 값은 다음 실행에서 바로잡힘 |

## 알고 받아들이는 결과

- 서로 다른 시리얼의 두 묶음이 UUID 하나를 주장하면(복제한 VM 등) 키 서명 순서가 임자를 정한다. 새 레코드가 오면 UUID만 주는 레코드가 객체 사이를 옮겨 갈 수 있다(후보로 보고).
- 약한 키로도 객체가 합쳐진다(결정 2).
- 같은 값(자리표시 UUID 등)을 수천 레코드가 주면 범위가 그만큼 커진다. 성능 측정에 넣는다.
- 분리했을 때 객체 ID가 병합 전과 다를 수 있다(위 C).
- 키로 만든 ID는 그 키를 지금 주는 쪽으로 간다. 레코드가 안 바뀐 객체도 옛 키를 다른 레코드가 주기 시작하면 ID가 바뀔 수 있다.
- `different`가 있으면 `same`을 더할 때 레코드로 함께 있던 것이 갈라질 수 있다(`different`가 이긴다).
- 원본 줄을 다른 장비에 다시 쓰면 결정이 새 장비를 따라갈 수 있다("확인할 것"으로 보임). 값 고침과 구별할 수 없다.
- 다툼 키는 잘못 들어온 한 줄 때문에도 생긴다. 그 줄이 멀쩡한 장비의 키와 같은 값을 다른 시리얼로 주면, 그 값은 두 쪽 모두에서 빠지고 둘 다 알린다. 그 값만 주던 레코드(예: UUID만 읽는 두 번째 소스)는 다툼이 풀릴 때까지 미해결이다. 어느 쪽이 옳은지는 레코드만으로 알 수 없으므로 한쪽에 주지 않는다. 사람이 두 객체를 `same`으로 정하거나(결정 2-4 보충: 합친 객체가 그 값을 갖는다) 소스의 값을 고쳐 푼다.

## 구현 계획

### 걷어 낼 것

파일은 `backend/internal/` 아래다. 줄 번호는 93e6ad03 기준이다.

| 곳 | 걷어 내는 것 |
|---|---|
| `duplicates/` 통째 | `apply_split.go`, `apply_recompute.go`, `apply_resolve.go`, `born.go`, `repeats.go`, `recontext.go`, `mergeplan.go`, `splitplan.go`, `splitlinks.go`, `splitvalues.go`, `splitsurvivor.go`, `keylines.go`, `apply_mem.go`(결과 표의 메모리 구현으로 바꿈) |
| `duplicates/apply.go` | `MergeRecord`(:72), `Ledger`(:103), `Pass`의 적용 부분(:198), `work`(:243-289), `reopenGone`(:331) |
| `duplicates/apply_task.go` | `decide`(:16)부터 `applyMerge`(:203), 사슬·키 줄(:255-398), `heldApart`(:450). `checkContradiction`(:423)은 문제 보고로 남김 |
| `duplicates/survivor.go` | `FollowMerges`(:16)를 식별 이력 기준으로 다시 씀 |
| `pgduplicates/` | `linkrefs.go`, `recompute.go`, `recontext.go`, `attribute.go`, `born.go` 통째. `ledger.go`의 `Records`(:43)부터 `returnKeys`(:244), `SetApply`·`ApplyOf`(:255-305)는 결과 표로, `KeyHolders`(:338), `SurvivorsOf`(:365)는 다시 씀 |
| `pgschema`, `pgstore` | `bornmerge.go`, `kgstaged_join.go` |
| `pgingest/` | `identify_exceptions.go`의 `joinKeysSQL`(:82), `preferSQL`(:109). `identify_decide.go`의 `decideSteps`(:149) 가운데 색인으로 거는 문장들. `identify_round.go`의 `standingSQL`(:41). `identify_gone.go`의 `movedSQL`(:22)과 `boundStep`(:163)(`downSQL`은 범위에 씀) |
| `ingest/` | `identexc.go`의 `keyJoins`(:32) |
| `cmd/praxium/` | `dupdesk.go`의 `scope`(:269), `reconciler`(:293)·`applyDecisions`(:314)의 적용 부분, `setKeys`·`setValues`(:356-399), `MergeKeyLines`(:477). `dupapply.go`의 `Placer`(:69-93) |
| `kgread/` | 식별 이력의 `key_lines`(`identity_events.go`:338-354), 되돌리기의 줄 검사(`duplicates_draft.go`:150-230) |
| 테이블 | `dup_merge` 전체, `dup_apply`(결과 표로 대신) |

규모 추정(재지 않은 어림): 시험 아닌 Go 코드 약 4,500~5,000줄을 걷어 낸다(`duplicates` 약 3,100, `pgduplicates` 약 1,100, 나머지 약 500). 새 코드는 1,500~2,500줄. 걷어 내는 함수의 단위 시험 약 1,600줄은 같은 요구를 보는 동작 시험으로 옮기고, 요구가 바뀌는 시험은 `amends_tests`로 적는다.

### 남길 것

후보 훑기(`duplicates/scan*.go`, `overlap.go`, `candidate.go`, `store.go`), 결정 정의(`exceptions*.go`, `draft.go`), `model/judge.go`, 식별의 load·label·settle·ask·claims·finish 단계, 부모 없는 자식 조회, 값 다시 계산, 링크 단계, 차이와 적용.

### 새로 만들 것

| 순서 | 일 | 자리 |
|---|---|---|
| 1 | 키 사본 표(레코드의 키 서명, 부모 참조, 레코드 해시, 병합 전 ID). 키 해시로 찾는 색인 | KG 스키마 세대 단계, 식별의 마무리에서 씀 |
| 2 | 범위 단계(결정 9) | 지금의 `gone` 단계를 바꿈 |
| 3 | 결정의 자리와 편(결정 4) | `keys` 뒤 |
| 4 | 끊기, 순서대로 연결, 거절(결정 2의 3, 4). 결정 수와 다중 키 조합 수에 비례하는 Go의 순수 함수 | `labels` 단계 주변 |
| 5 | ID 정하기(결정 3) | `decide`. 문맥 타입은 지금처럼 `ask` |
| 6 | 거절한 연결을 중복 후보로 내기(두 객체는 근거를 함께 갖지 않아 후보 훑기가 못 찾는다) | 마무리 |
| 7 | 색인 줄, 차이에서 식별 이력 사건과 `link_map` | `finish`와 차이 뒤 |
| 8 | 결정 저장: 대표 레코드 채우기, 모순 검사 | 정의 검사 |
| 9 | 다시 계산 차례(자기 종류), 결과 표(`kg, 타입, 쌍, 행 해시, 결과, 원인 코드`) | 작업 줄 |
| 10 | 옛 ID 안내 사건(결정 10) | 차이 뒤의 식별 이력, `kgread/resolve.go` |
| 11 | 업그레이드 병합 보이기: `cause: upgrade`, `filter[cause]`, 로그의 수, 안내서와 릴리스 노트 | 계약, `docs/guides/definitions-and-upgrades.md` |

### 마이그레이션

- 공통 DB: 0040이 결과 표를 만들고 `dup_merge`, `dup_apply`를 지운다. 0033~0039는 개발 DB가 있으므로 고치지 않고 더한다.
- KG 스키마: 키 사본 표를 더하는 세대 단계, 그다음 KG마다 채우기 차례(모든 레코드의 원문에서 키를 다시 만든다. 비용을 잰다). 채우기 전에는 다른 차례가 그 KG를 바꾸지 않는다.
- `records`가 없는 옛 결정 행(개발 빌드)은 키로만 건다. 이미 저장된 모순 행은 멈추지 않고 문제 목록에 올린다.
- **후보의 `merged_without_decision`(보충).** 쓰는 코드가 없어 계약 enum과 DB CHECK에서 뺀다(공통 DB 0043). 그 값의 옛 행(개발 빌드)은 0041처럼 옮긴다: 훑기가 찾은 적 없는 쌍(`verdict`가 `none`)은 지우고, 나머지는 `open`으로 돌린다.

## 시험 계획

### 지켜야 할 성질 (비교 시험에 고정)

`converge_world` 비교 시험을 넓힌다. 비교는 레코드의 묶임, 값, 링크, 식별자, 색인이고 ID와 이력은 뺀다(ID를 보는 것은 따로 적는다).

| 성질 | 시험 방법 |
|---|---|
| 부분 재계산 = 전체 재계산 | 작업 하나마다 전체를 범위로 한 계산을 돌려 바뀐 것 0(ID까지) |
| 같은 입력 두 번 = 변화 없음 | 모든 시나리오 끝에 검사하는 도우미 |
| 도착 순서를 섞어도 같다 | 소스 순서, 줄 나눔, 결정이 들어오는 때를 섞어 여러 번 만들고 견줌. 값이 같은 순위에서 갈리는 자료는 연 순서가 결과라서 순위를 다르게 만들고 동점은 전용 시험 |
| 옛 ID가 길을 잃지 않는다 | 작업마다, 대표 레코드가 남아 있는 모든 옛 ID를 따라가면 그 레코드의 지금 객체에 닿고, 고리가 없고, 두 번째 계산이 사건을 더하지 않는다(모델 검사에서 3만 순서씩 셋, 모두 0) |
| 결정 취소 = 원상복구 | `same`/`different`를 넣었다가 빼면 묶임, 값, 링크가 넣기 전과 같다. 연쇄의 중간 것 포함. 객체 ID는 사례 시험으로 본다 |
| `same`은 가르지 않는다 | `different`가 없을 때, `same`을 더해도 함께 있던 레코드가 갈라지지 않는다 |
| 순수 함수의 무작위 시험 | 묶음과 ID 배정만 DB 없이 무작위 순서로 돌려 두 번째 계산, ID 겹침, `different`, `same`, ID 보장을 검사 |
| 모델과 구현이 같다 | 설계 검증에 쓴 모델 프로그램과 Go 구현을 같은 무작위 순서로 돌려 묶음과 ID를 견준다(같은 입력 → 같은 결과) |
| `different`의 두 객체는 한 묶음이 아니다 | 모든 비교 지점에서 검사 |
| 값이 어긋나지 않는 레코드는 객체를 나누지 않는다 | 객체마다 그 키의 일부만 주는 레코드를 더해 나뉨 0 |
| 부모 병합 → 분리 뒤 자식이 원래 부모를 따른다 | 무작위 작업에 자식 있는 부모의 결정 |
| 처음부터 만든 KG와 같다 | 지금 시험. 빼는 것은 ADR-0265 결정 1의 목록에서 `blocked` 항목을 지우고 얼린 객체를 더한 것 |

무작위 작업에 넣을 것: 결정의 추가·철회·바꿈, 거절돼야 하는 모순 결정, 키 값 바꾸기, 두 객체를 잇는 레코드의 생김과 없어짐, 부모 레코드 삭제, 폐기하지 않는 피드, 원본 키 다시 쓰기, 소스 교체, 읽을 수 없게 된 데이터셋, 두 KG.

### 모델 프로그램

설계 검증에 쓴 작은 프로그램(파이썬, 저장소에 아직 없음)이 위 무작위 시험의 기준이다. 구현할 때 `harness/` 밖의 시험 자료로 옮긴다. Go 시험이 프로그램을 직접 부르지 않고, 프로그램이 만든 순서와 기대 결과를 파일로 두고 읽는 것을 먼저 검토한다(CI에 파이썬을 더하지 않는다).

### 사례 시험

결정 걸기, 연결 거절, ID 배정, 모순 검사는 순수 함수라 DB 없이 표 시험으로 둔다. PostgreSQL 시험은 사례마다 하나씩 작은 데이터로 `cmd/praxium/identity_cases_pg_test.go`에 둔다(CI의 900초 한도).

| 사례 | 시험 |
|---|---|
| 1 | `TestIdentityOneSourceReadAfterSameKeepsTheOtherValues` |
| 2 | `TestIdentityInnerRevertOfAChainSplitsOnlyThatObject` |
| 3 | `TestIdentityDecisionHoldsAfterAKeyChangeInAKGBuiltFromNothing` |
| 4 | `TestIdentityDifferentChildrenUnderMergedParentsIsRefused` |
| 5 | `TestIdentitySameBeforeFirstReadThenDifferent` |
| 6a, 6b | `TestIdentityParentRecordGoneWhileMerged`, `TestIdentitySplitWhenSurvivorSideHasNoRecord` |
| 7 | `TestIdentityPartOfFollowsAfterSplit` |
| 8 | `TestIdentityKeyMovedToAnotherRecordAndSourceRefs` |
| 9 | `TestIdentityParentKeyChangedClosesChildrenOfTheOldKey` |
| 10 | `TestIdentityChildNameTieIsTheSameRule` |
| 11 | `TestIdentityChainUnderDecisionsSettlesInOneTurn` |
| 12 | `TestIdentityRunAndDecisionTakeTurns` |
| 13, 14 | 기존 시험 유지, 범위 단계의 실행 계획 시험 |
| 15 | `TestIdentityUpgradeFromBeta3AndFromADevelopmentMerge` |
| 16 | `TestIdentityCardinalityIsALinkProblemUnderADecision` |
| 결정 4, 5 | `TestDecisionHoldsWhenTheSourceIsReplaced`, `TestDecisionOfAChildTypeHoldsByItsRecords`, `TestDecisionContradictionIsRefused`, `…MergedTwiceIsRefused`, `…AlreadySameIsRefused`, `TestTwoProposalsThatContradictTogether` |
| E1~E22 | 사례 이름대로 |
| E22~E26 | 순서 그대로의 시험 |
| 옛 ID 안내 | 전에 데이터로 병합된 객체를 `same` 뒤 철회, 병합 동안 무관한 레코드 변경, 안내 뒤 그 ID의 되살림: 옛 ID 읽기가 지금 객체를 답한다 |
| 후보의 옛 상태 | `TestLdgNoCandidateIsMergedWithoutADecisionAnyMore` |
| 식별 이력의 원인과 흡수된 키 | `TestIdentityAnEventSaysItsCauseAndTheKeysOfTheAbsorbedObject`, `TestIdentityTheCauseOfADecisionAboutChildrenIsTheDecision`, `TestIdentityARunOfASourceThatComputesAChangedDecisionSaysTheDecision`, 업그레이드는 `TestUpbTheUpgradeFromBeta3MergesWhatTheRecordsHoldTogether` |
| 정의에서 빠진 소스 | `TestPrkARecordOfASourceTheDefinitionsNoLongerHaveLeavesTheObjectsItStandsUnderAsTheyAre` |

(보충) 서버와 기준 모델을 견주는 무작위 순서 시험(`TestIdentityRandomOrdersGiveWhatTheReferenceModelGives`)은 CI에서 고정 seed 넷(3~6)을 돌린다. 커밋마다 seed를 바꾸는 방법은 쓰지 않는다. 결과가 실행마다 같아야 하기 때문이다(REQ-001). 넓게 덮는 일은 정체 계산을 바꿀 때 seed를 주어(`-idw.seed`, `-idw.seeds`) 손으로 돌린다. 실패하면 CI 출력에 seed와 단계가 나온다.

### 결함 넣기

범위에서 결정 상대·주장 ID 임자·자손·옛 객체·같은 키를 주는 레코드를 하나씩 빼기, 병합 전 ID 끄기, 다른 묶음 키 ID 제외 끄기, 값 어긋남을 결정까지 넣고 보기, 다툼 키를 그대로 두기, 다툼 키의 둘째 확인(덩어리) 끄기, 동점 기준을 `opened_seq`로, 대표 레코드 단계 빼기, 키 단계를 대표 레코드 뒤로, 연결 거절 끄기, 모순 검사 끄기, 키 사본을 안 쓰기, 얼린 객체 닫기, 차이의 사건 끄기. 앞 검증에서 "키로 찾는 링크 레코드 표시 빼기"를 비교 시험이 못 잡았으므로 전용 시험을 둔다.

## 성능 측정 계획

15만 객체 KG(합성)에서 지금(main)과 견준다. 목표는 10% 이내. 측정용 시험은 커밋하지 않는다.

| 재는 것 | 비고 |
|---|---|
| 새 소스의 첫 실행(2건, 1만 건), 큰 첫 적재(CPU 10만, 부모 없음/있음) | 다중 키 레코드마다 받침을 색인으로 찾는 비용 |
| 값만 바뀐 실행(1,000줄) | 범위가 안 넓어져야 한다 |
| 키 하나가 바뀐 실행, 묶음 1 / 100 / 1만 레코드 | |
| 결정 적용 2 / 200 / 2,000쌍 | 지금은 2,000쌍 13.6~19.8s |
| 스트림 사건 1건 | 차례를 여는 고정 비용 |
| 업그레이드의 전체 계산(키 사본 채우기 포함) | 비용과 합쳐지는 쌍의 수 |
| 키 하나를 1천, 1만, 10만 레코드가 줄 때의 다시 계산 범위와 시간 | '열린 질문'의 문턱을 정할 자료 |
| 결정 2만 행의 모순 검사 | |

## 요구사항 제안 (REQ-2040~2079)

구현과 함께 `docs/product-specs/`에 옮겼다. 2057의 중복 후보는 수집 실행이 아니라 중복 스캔이 만든다. 레코드의 `identity_conflict`와 키 사본에서 아무도 갖지 않는 키를 찾아, 그 키를 주장하는 객체의 쌍을 낸다.

| 번호 | 내용 |
|---|---|
| 2040 | 어느 레코드가 한 객체인지는 지금 레코드와 결정으로만 정한다. 같은 입력으로 다시 계산하면 아무것도 바뀌지 않는다 |
| 2041 | 결정의 적용과 분리는 KG의 작업 줄에서 자기 종류의 차례로 다시 계산해 한다 |
| 2042 | 수집 실행과 결정 적용이 겹쳐도 실패하지 않고, 둘 다 끝나면 순서와 관계없이 같은 KG다 |
| 2043 | ID는 결정의 남는 쪽, 열린 키 ID, 지금 객체, 병합 전 ID, 닫힌 키 ID, 새 ID 순이다 |
| 2044 | 분리하면 묶임, 값, 링크가 병합 전과 같다. 흡수됐던 객체는 원칙으로 옛 ID를 되찾고, 결정 3의 조건에서는 반드시 되찾는다 |
| 2045 | 지켜진 `same`은 처음 수집부터 이어진 것도 병합 사건이 있고 되돌릴 수 있다 |
| 2046 | 병합·분리 사건과 링크 ID의 대응은 앞 상태와의 차이에서 난다 |
| 2047 | 옛 객체 ID로 읽으면 지금 객체로 답한다 |
| 2048 | 합친 부모 아래 같은 키의 자식은 저절로 하나가 된다 |
| 2049 | 모순되는 결정은 저장할 때 코드와 `fix`로 거절한다 |
| 2050 | 결정은 대표 레코드의 해시를 함께 적고, 키가 바뀌거나 소스가 바뀌어도 지킨다. 걸 곳이 없으면 문제로 알린다 |
| 2051 | `different`는 레코드 연결이 돌아가는 경우에도 지킨다 |
| 2052 | 원문을 못 읽는 레코드는 저장한 키로 계산에 참여한다 |
| 2053 | 계산할 수 없는 객체는 닫지도 나누지도 않고, 걸린 결정만 `blocked`다 |
| 2054 | 일부 범위를 계산한 결과는 전체를 계산한 결과와 같고, 들어오는 순서가 묶임을 바꾸지 않는다 |
| 2055 | 키 조합이 안 바뀐 레코드 때문에 식별 범위를 넓히지 않는다 |
| 2056 | 관계 개수 제한은 결정을 막지 않고 링크 문제로만 알린다 |
| 2057 | 같은 방식의 강한 키가 서로 다른 값인 두 묶음이 함께 주장하는 키 값은 어느 쪽도 갖지 않고, 두 묶음의 레코드에 알리며 중복 후보로 낸다 |
| 2058 | 업그레이드는 KG 전체를 한 번 계산해 같은 규칙을 적용하고 키 사본을 채운다 |
| 2059 | 레코드가 이미 있는 두 객체를 합치면 `cause: record`의 병합 사건이 남고 `different`로 되돌린다 |
| 2060 | 키가 다 바뀐 레코드는 새 객체다 |
| 2061 | 남겨야 하는 객체에서 분리로 빠지는 값은 지우고 이름만 남긴다 |
| 2062 | `same` 결정은 레코드로 함께 있던 것을 가르지 않는다(`different`가 없을 때) |
| 2063 | 업그레이드로 합쳐진 쌍은 병합 사건(`cause: upgrade`), 로그의 수, 안내서로 알린다 |
| 2064 | 분리에서 흡수됐던 ID 대신 다른 ID가 쓰이면 안내 사건을 남겨 옛 ID로 읽어도 지금 객체로 답한다 |
| 2070 | 병합·분리 사건은 원인(`cause`)을 말하고 `filter[cause]`로 거를 수 있다 |
| 2071 | 병합 사건은 흡수된 객체의 키를 저장해 내보내고, 되돌리기는 그 강한 키를 결정 줄에 적는다 |
| 2072 | 원인과 키를 적기 전에 저장한 사건은 두 필드 없이 답한다 |
| 2073 | 후보에 `merged_without_decision` 상태는 없다. 옛 행은 `open`이 되거나 없어진다 |
| 2074 | 정의에서 빠진 소스의 레코드는 마지막으로 준 그대로 계산의 입력에 남는다. 정의에 없다는 것만으로 객체를 지우지 않는다 |

## 사고 실험

### 적는 법

- 서버의 키 순서: S(제조사+시리얼) → U(system_uuid) → M(BMC MAC). CPU의 키: (부모, 소켓) → 자기 시리얼.
- `⟨S⟩`는 키 S로 만든 ID. `a{S,U}`는 소스 A의 레코드 a가 키 S, U를 준다는 뜻. `[..] ⇒ X`는 묶음과 그 ID.
- 합성 값: `S=(Acme, SN-1)`, `U=uuid-1`, `M=02:00:00:00:00:0a`, 이름 `web-1.example.test`, 주소 192.0.2.10, 랙 `r1.example.test`, `r2.example.test`.
- 위 결정을 글자대로 따라갔다. "같음"은 처음부터 만든 KG와 ID를 빼고 같은가, "ID"는 사람이 기대할 만한가.

### 요약

| # | 사례 | 같음 | ID | 비고 |
|---|---|---|---|---|
| 1 | 값 사라짐 | ○ | ○ | |
| 2 | 연쇄 병합과 중간 분리 | ○ | ○ | |
| 3 | D1 합친 동안 키 변경 뒤 분리 | ○ | ○ | 지금과 달리 합친 동안에는 합친 채 |
| 4 | D2 합친 부모의 자식 `different` | ○ | ○ | |
| 5 | S1 같다 → 첫 수집 → 다르다 | ○ | ○ | |
| 6a | B1 합친 채 부모 레코드 삭제 | ○ | ○ | |
| 6b | s3 남는 쪽 레코드 없이 분리 | ○ | ○ | |
| 7 | B2 분리 뒤 PART_OF | ○ | ○ | |
| 8 | B3 키가 빠지고 옮겨 감 | ○ | ○ | |
| 9 | 부모 키 변경과 옛 자식 | ○ | ○ | |
| 10 | 자식 이름 동점 | ○ | ○ | |
| 11 | 무한 반복 s2, s11 | ○ | ○ | |
| 12 | 수집과 결정의 겹침 k2 | ○ | ○ | |
| 13 | KG 만들기 422 | 해당 없음 | | |
| 14 | 큰 첫 수집 | ○ | ○ | |
| 15 | 업그레이드 | ○ | ○ | 업그레이드 때 합쳐짐(사건으로 보임) |
| 16 | 관계 개수 제한 | ○ | ○ | |

### 1. 값 사라짐 (남는 쪽이 B, 한 소스만 다시 읽음)

a{S} → `⟨S⟩`. b{U} 메모리 256 → `⟨U⟩`. 결정 `same`, 남는 쪽 `⟨U⟩`.

| 단계 | 계산 | 출력 |
|---|---|---|
| 결정 차례 | 편 {S(a), U(b)} → [a,b] ⇒ `⟨U⟩` | `⟨S⟩` 닫기, 줄 S→`⟨U⟩`, 병합 사건 `⟨S⟩`→`⟨U⟩` |
| A만 다시 읽음(이름 바뀜) | 키 조합이 그대로라 식별 범위를 안 넓힘 | 값만 객체의 모든 레코드로 다시: 메모리 그대로 |

판정: ○.

### 2. 연쇄 병합과 중간 분리

a{S}, b{U}, c{M}. d1: `same(⟨S⟩,⟨U⟩)` 남는 `⟨S⟩`. d2: `same(⟨S⟩,⟨M⟩)` 남는 `⟨M⟩`. 나무 `⟨U⟩`→`⟨S⟩`→`⟨M⟩`.

| 단계 | 계산 | 출력 |
|---|---|---|
| d1 뒤 | [a,b] ⇒ `⟨S⟩`, [c] ⇒ `⟨M⟩` | 병합 U→S |
| d2 뒤 | 편 {S, U, M} → [a,b,c] ⇒ `⟨M⟩`(뿌리) | 병합 S→M |
| d1 → `different` | `⟨S⟩`의 자리는 ID를 만든 키 S([a])뿐. 편 {S,M} → [a,c] ⇒ `⟨M⟩`, [b] ⇒ `⟨U⟩` | `⟨U⟩` 되살림, 분리 |

판정: ○. 바깥(d2)을 먼저 되돌려도 [a,b] ⇒ `⟨S⟩`, [c] ⇒ `⟨M⟩`.

### 3. D1 — 합친 동안 흡수된 쪽의 키가 바뀌고 분리

a{S}, b{U}, `same` 남는 `⟨S⟩`. 그 뒤 b의 uuid가 U→U2.

| 단계 | 계산 | 출력 |
|---|---|---|
| d 뒤 | [a,b] ⇒ `⟨S⟩` | 병합 U→S |
| b가 U2 | `⟨U⟩`의 자리: 키 U 없음 → 대표 레코드 b → 편 {S(a), b'} → [a,b'] ⇒ `⟨S⟩` | 줄 U 지우고 U2 → `⟨S⟩` |
| d → `different` | [a] ⇒ `⟨S⟩`. [b']: b는 U→U2 때 직전 키가 없어 병합 전 ID를 지웠다 → 새 `⟨U2⟩` | 분리 |
| 견줌: 둘째 단계를 처음부터 | 대표 레코드로 [a,b'] 하나 | 같음 ○ |

판정: ○. 기존 시험 `TestSplAKeyThatChangedOnASingleKeyLeavesNoGhostAfterTheSplit`이 보는 대로 b'는 흡수됐던 ID가 아닌 새 객체다. 지금 코드는 둘째 단계에서 b'를 새 객체로 두는데, 새 설계는 결정을 따라 합친 채다(깨지는 변경).

### 4. D2 — 합친 부모의 자식을 다르다로

a{S}(`X`), b{U}(`Y`), ac{(S,0)} → `C1`, bc{(U,0)} → `C2`, `same` 남는 X.

| 단계 | 계산 | 출력 |
|---|---|---|
| d 뒤 | [a,b] ⇒ X. 자식 키 (X,0) 하나: [ac,bc] ⇒ `C1`(`seq_from`이 이른 것) | 병합 C2→C1 `parent_merge` |
| `different(C1,C2)` 제안 | 키가 같아 뗄 수 없다 → 409 `parent_merged_first` | 없음 |
| 부모 분리 | X, Y. (X,0) ⇒ `C1`, (Y,0) ⇒ `C2` | 둘 다 제자리 |

판정: ○. 다른 KG에서 정한 결정이 여기 걸리면 `decision_contradicted`.

### 5. S1 — 결정이 먼저, 첫 수집, 그리고 다르다로

빈 KG에 `same(⟨S⟩,⟨U⟩)` 남는 `⟨S⟩`.

| 단계 | 계산 | 출력 |
|---|---|---|
| A 첫 수집 | `⟨U⟩`는 아직 없다. [a] ⇒ `⟨S⟩` | 열기 |
| B 첫 수집 | 범위에 결정 상대 [a]. 편 → [a,b] ⇒ `⟨S⟩` | 지켜진 `same`: 닫힌 `⟨U⟩`와 병합 사건 |
| d → `different` | [a] ⇒ `⟨S⟩`, [b] ⇒ `⟨U⟩`(객체 목록에 있음) | `⟨U⟩` 되살림, 분리 사건 |

판정: ○.

### 6a. B1 — 합친 채 남는 쪽의 부모 레코드 삭제

a{S}(X), b{U}(Y), `same` 남는 X. 자식 ac, bc → `C1`. a 삭제(폐기하는 피드).

| 단계 | 계산 | 출력 |
|---|---|---|
| 부모 | `⟨S⟩`는 자리가 없고 `⟨U⟩`는 [b]. 남는 ID X가 KG에 있다 → [b] ⇒ X | 줄 S 지움 |
| 자식 | ac의 부모 키 S를 주는 묶음 없음 → 풀리지 않음. [bc] ⇒ `C1` | `C1`은 bc의 값만 |

판정: ○. 서버 하나, CPU 하나, ac는 `context_parent_missing`.

### 6b. s3 — 남는 쪽에 레코드가 없는 병합을 분리

6a 뒤에 `different`.

| 단계 | 계산 | 출력 |
|---|---|---|
| 분리 | [b] ⇒ `⟨U⟩` | `⟨U⟩` 되살림, X 닫기 |
| 자식 | [bc] 부모 `⟨U⟩` → `⟨U,0⟩` | `C2` 되살림, `C1` 닫기, PART_OF 옮김 |

판정: ○. 분리 직후 바로 맞는다. a의 피드가 폐기하지 않으면 X는 닫지 않고, b의 값은 지우고 이름만 남는다(결정 8).

### 7. B2 — 분리 뒤 PART_OF

a{S}, b{U}, ac{(S,0)}=`C1`, bd{(U,1)}=`D`. 합친 뒤 `different`.

| 단계 | 계산 | 출력 |
|---|---|---|
| 합침 | (X,1)은 새 키지만 bd의 키(부모 키 U의 서명, 소켓 1)는 그대로 → `D`는 지금 객체 유지 | PART_OF `D→Y`를 닫고 `D→X` 열기, `link_map` |
| 분리 | (Y,1) ⇒ `D` | PART_OF `D→Y` 열기 |

판정: ○.

### 8. B3 — 키가 빠지거나 다른 레코드로 옮겨 감, 링크의 출처

a{S,U}, b{U}(랙 r1에 놓임). 그 뒤 a에서 U가 빠짐.

| 단계 | 계산 | 출력 |
|---|---|---|
| 처음 | [a,b] ⇒ `⟨S⟩` | LOCATED_IN `X→r1` 출처 b |
| a{S} | [a] ⇒ `⟨S⟩`, [b] ⇒ `⟨U⟩`(지금 객체 `⟨S⟩`는 [a]가 키의 ID로 가짐) | 분리 사건, LOCATED_IN `⟨U⟩→r1` |

판정: ○(처음부터면 둘). 레코드가 잇지 않으니 나뉜다. S만 주는 c가 더 있어도 같다. U가 그대로이고 링크를 만드는 레코드만 바뀌면 링크의 출처만 다시 계산된다.

### 9. 부모의 키 변경과 옛 자식

a{U} 서버 P=`⟨U⟩`. ac(같은 줄), ec{(U,1)}(다른 소스가 U로 부름). a의 uuid가 U→U2.

| 단계 | 계산 | 출력 |
|---|---|---|
| 부모 | a는 직전 키가 없음 → 새 `⟨U2⟩` | P 닫기 |
| ac | 부모 키가 바뀌어 직전 키가 없음 → `⟨U2,0⟩` | 새 자식 |
| ec | 부모 키 U를 주는 묶음 없음 → 풀리지 않음 | 그 객체 닫기 |

판정: ○(지금 동작, REQ-2036).

### 10. 자식 이름 동점

같은 키 CPU 둘이 한 객체, 같은 순위, 이름만 다름. 값은 `graph.OrderValues`(나중에 연 레코드)다. 같은 KG에서 두 번 계산하면 같다. 처음부터 만든 KG와 견줄 때는 연 순서를 맞춘다(ADR-0265의 예외 그대로). ID는 키가 정한다. 판정: ○.

### 11. 무한 반복 s2, s11

a{S}, b{U}, c{M}. d1 `same` 남는 `⟨S⟩`(S~U), d2 `same` 남는 `⟨M⟩`(S~M)를 먼저 두고 빈 KG에 수집.

| 단계 | 계산 | 출력 |
|---|---|---|
| 첫 수집 | 편 {S,U,M} → 하나. 뿌리 `⟨M⟩`가 KG에 없고 기존 ID도 없어 남는 쪽 키로 만든다(`⟨M⟩`) | 열기 하나, 병합 사건 둘 |
| 다시 계산 | 같음 | **0** |
| d1 → `different` | [a,c] ⇒ `⟨M⟩`, [b] ⇒ `⟨U⟩` | `⟨U⟩` 되살림 |
| 다시 계산 | 같음 | **0** |

판정: ○. 반대 방향 병합 기록이 생길 곳이 없고 차례는 결정이 바뀔 때 한 번 선다.

### 12. 수집과 결정의 겹침 (k2)

| 단계 | 일 |
|---|---|
| R 계산 | 시작할 때의 결정(없음)으로 계산. b의 객체 `⟨U⟩` 열기 |
| 결정 병합 | 다시 계산 차례가 줄에서 기다린다(`applying`) |
| R 적용 | head가 그대로라 적용된다 |
| 결정 차례 | 새 head 위에서 [a,b] ⇒ 남는 쪽, 병합 사건 |

판정: ○.

### 13. KG 만들기 422

정의 세트를 따라가는 동안의 문제라 정체 계산과 관계없다. ADR-0265 결정 10이 남는다.

### 14. 큰 첫 수집 — 부모 소스 없이 CPU 10만 줄

첫 수집은 부모 키를 주는 묶음이 없어 모두 풀리지 않고 범위가 넓어지지 않는다. 부모 소스가 오면 기다리던 줄이 범위에 들어 각자 새 ID를 갖는다. 판정: ○. 범위 단계, "없는 부모 말하기"(REQ-2038), 연결의 받침 조회가 모두 색인으로 한 번씩이어야 한다.

### 15. 업그레이드

| 경우 | 결과 |
|---|---|
| beta.3, 충돌 없음 | 전체를 계산해도 묶임이 그대로다. 키 사본만 채운다 |
| beta.3, a{S}, b{U}, c{S,U} (지금은 둘 + 충돌) | 값이 어긋나지 않아 합친다. `cause: upgrade` 사건. 처음부터 만든 것과 같다 |
| beta.3, a{S1}, b{U}, c{S2,U} | 시리얼이 다르다. 그대로 둘 |
| 개발 빌드의 병합 | 전체 계산이 결정에서 다시 만든다. 철회됐는데 합친 채였던 것은 레코드가 잇지 않으면 나뉜다 |

판정: ○. 사람이 보지 않은 병합이 업그레이드 때 생긴다(사건으로 보임).

### 16. 관계 개수 제한

X(a{S}, 랙 r1), Y(b{U}, 랙 r2), `same`. 합치고, 랙 링크는 결정 없이 수집할 때와 같은 규칙으로 하나만 남기고 `cardinality` 문제를 낸다. b가 r1로 고치면 문제만 없어지고, a만 r3로 옮겨도 객체는 안 나뉜다. 판정: ○.

### 더 찾은 경우

| # | 경우 | 결과 | 판정 |
|---|---|---|---|
| E1 | 한 레코드 r{S,U}, `different(⟨S⟩,⟨U⟩)`, b{U} | r에서 U를 뺌 → 둘, `identity_conflict` | ○ |
| E2 | r1{S,M}, r2{M,U}, `different(⟨S⟩,⟨U⟩)` | r2의 연결을 거절 → 둘 | ○ |
| E3 | `same(A,B)`, `same(B,C)`, `different(A,C)` | 셋째를 저장할 때 422 `row.contradiction` | ○ |
| E4 | 다른 KG: 서버가 `⟨U⟩`(a{S,U}), 다른 객체 c{M}, `same(⟨S⟩,⟨M⟩)` 남는 `⟨S⟩` | 남는 ID가 없어 `⟨U⟩` 유지 | ○ |
| E5 | 문맥 3개 키, P2 둘이 합쳐짐 | 자식도 저절로 하나. 서명에 지금 부모 ID를 섞어 다시 씀. 자손은 링크로 찾음 | ○ |
| E6 | 깊은 문맥(리소스 풀 p0⊂p1⊂p2), p1 둘 같다 | 사슬 길이 순서로 p1 다음에 p2 | ○ |
| E7 | 식별자 하나를 두 묶음이 주장 | 지금 규칙. 처음부터 만든 것과 다를 수 있음(지금도) | △ |
| E8 | 수집이 만들지 않은 링크가 흡수될 객체에 있음 | 객체를 얼리고 그 결정만 `blocked` | ○ |
| E9 | 폐기하지 않는 피드의 객체, 레코드 0 | 얼림. 분리로 비워지면 이름만 | ○ |
| E10 | 서버 8천 줄이 만든 사이트 객체에서 한 줄 삭제 | 키 조합이 그대로라 식별 범위를 안 넓힘, 값만 | ○ |
| E11 | 선언이 바뀌어 원문을 못 읽는 레코드가 묶음을 잇고 있음 | 키 사본으로 계산 → 그대로 | ○ |
| E12 | 합친 쌍의 남는 쪽만 바꾸는 결정 | 묶음 그대로, ID만 뒤집힘(닫기·되살림, 병합 사건) | ○ |
| E13 | 두 객체의 키가 서로 바뀜: a S→T, b T→S | 키의 ID를 따라가 a는 `⟨T⟩` | ○ |
| E14 | a의 S→S9, 동시에 옛 S를 가진 새 q | q가 `⟨S⟩`, a는 `⟨S9⟩` | ○ |
| E15 | 대표 레코드의 줄을 다른 장비에 다시 씀. (가) 옛 S를 c가 아직 줌 (나) 아무도 안 줌 | (가) 결정이 c를 따름 (나) 새 장비에 결정이 붙음. 둘 다 "확인할 것" | (나) △ |
| E16 | U가 다른 장비 q로 가고 b는 U2로 고침 | 결정이 q를 따름, "확인할 것" | △, 키를 먼저 보는 대가 |
| E17 | a{S}, e{S,U} 뒤에 UUID만 주는 d{U} | 시리얼이 하나뿐이라 그대로 한 객체 | ○ |
| E18 | 두 묶음이 같은 순위로 같은 ID를 주장 | 키 우선순위가 앞인 묶음 | ○ |
| E19 | a{S1,U}, 뒤에 b{S2,U}(복제) | U는 다툼 키: a, b 모두 U를 갖지 않고 `identity_conflict`와 후보. 해시와 순서에 무관 | ○. 있던 객체 a도 U를 잃는다(알고 받아들이는 결과) |
| E20 | a{S,M}, d{U,M}: 약한 키 M을 함께 씀 | 한 객체 | ○(규칙대로). M이 재사용된 값이면 `different`로 바로잡음 |
| E21 | a{S1,M}, b{S2,M} | M은 다툼 키: 아무도 안 갖는다. 시리얼이 달라 둘 | ○ |
| E22 | 고치기 전 규칙에서 ID가 틀리던 순서: (가) 따로 있던 X에 키가 다 바뀐 a가 합류하고 다시 계산 (나) 레코드 병합 뒤 남는 쪽 시리얼 정정 (다) 나뉜 객체의 b가 U를 잃고 M만 남음 | (가) 두 번 다 X (나) 쓰던 객체 유지(지금 객체) (다) 있던 `⟨U⟩` 유지 | ○ |
| E23 | 위 '찾은 구멍' A: 약한 쪽 키의 ID를 가진 객체에 `same` | 레코드가 안 갈라진다 | ○ |
| E24 | 위 '찾은 구멍' B | 두 번째 계산의 변화 0 | ○ |
| E25 | 전에 데이터로 병합됐거나 키가 바뀐 이력이 있는 객체를 합쳤다가 철회 | 묶임은 같고 ID는 다를 수 있다 | △, 보장 밖(결정 3) |
| E26 | d{S1,M}, b{S2,M}은 둘(`⟨S1⟩`, `⟨S2⟩`). d가 S1을 잃어 `⟨S2⟩`로 합쳐짐 → `same(⟨S2⟩,⟨U⟩)` 남는 `⟨U⟩` → 철회 | b, d는 `⟨S2⟩`가 아니라 더 옛날 `⟨S1⟩`을 되찾는다(보장 밖). `⟨S2⟩`로 읽으면 안내 사건 `⟨S2⟩`→`⟨S1⟩`을 따라간다 | △ |
