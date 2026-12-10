---
title: ADR-0159 식별의 계획 측정 넷을 한 테스트에서 나란히 재고, 혼자 돌 이유가 없는 테스트를 나란히 돌린다
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/pgingestmeasure/idn_plan_test.go
touches_protected:
  - harness/config/test-lock.json
amends_tests:
  - go:backend/internal/pgingest::TestIdnEveryStatementOfAUnitReadsTheRegistryByItsIndexesAndWhatItReadsOfItDoesNotGrowWithTheSource
  - go:backend/internal/pgingest::TestIdnWhenEveryRecordIsInTheSamePlaceAUnitReadsOfTheRegistryWhatItDidWhenTheyWereInManyAndNoMore
  - go:backend/internal/pgingest::TestPgiACallThatNeedsATableThatIsDamagedFailsWithAnError
  - go:backend/internal/pgingest::TestExpAnObjectTwoFeedsMakeOfWhichOneRetiresIsRetiredAsTheOldPipelineRetiresItWhicheverFeedLetsGoOfItFirst
  - go:backend/internal/pgingest::TestFrzExpAnObjectTwoFeedsMakeOfWhichOneRetiresIsRetiredAsTheOldPipelineRetiredItWhicheverFeedLetsGoFirstAsFrozen
  - go:backend/internal/pgingest::TestIsoAStepOfTheLinksThatNeedsATableThatIsDamagedFailsWithAnError
  - go:backend/internal/pgingest::TestIsoAStepOfTheIdentifiersThatNeedsATableThatIsDamagedFailsWithAnError
  - go:backend/internal/pgingest::TestExpAnObjectThatARecordOfAFeedThatMakesObjectsStandsUnderBesideAChangedRecordOfAFeedThatAddsValuesIsNoCandidate
  - go:backend/internal/pgstore::TestADamagedSchemaFailsEveryOperationInsteadOfAnsweringWrongly
  - go:backend/internal/pgstore::TestKgdANewKGWithTheNameOrTheIDOfOneBeingDeletedEndsThatDeleteFirst
  - go:backend/internal/pgstore::TestKgdADeleteThatStopsInTheMiddleKeepsTheKGClosedAndEndsWhenCalledAgainOrWhenAServerStarts
  - go:backend/internal/pgstore::TestV2eTheTestStoreMakesKGsAndTheCatalogFindsThemByIdNameAndMain
  - go:backend/internal/pgstore::TestHldTheWriteRefusalSaysWhetherTheServerMayWriteAndWhyNot
test_change_reason: 요구사항은 바뀌지 않았다. 모두 같은 테스트이고 단언과 입력은 그대로다. 식별의 계획 측정 둘은 한 테스트가 네 측정(장소가 흩어진 소스와 한곳에 모인 소스, 각각 작은 것과 큰 것)을 나란히 잰 뒤 두 하위 테스트에서 예전과 같은 단언을 하고, 나머지 열하나는 첫 줄에서 나란히 돌겠다고 알리는 한 줄만 더했다.
updates_docs: []
updates_docs_reason: 테스트를 나란히 돌리는 규칙(ADR-0120 결정 10)과 하네스의 명령은 그대로라 바뀌는 설계 문서가 없다. 바뀐 것은 테스트 안의 배치와 시간뿐이다.
decision_hash: 2f1e61c7e3051348
---
# ADR-0159 식별의 계획 측정 넷을 한 테스트에서 나란히 재고, 혼자 돌 이유가 없는 테스트를 나란히 돌린다

## 맥락

ADR-0151 뒤에도 관문의 Go 테스트는 시간 제한(600초)에 붙어 있다. `GOTEST007`(ADR-0158)이 보인 값은 다음과 같다.

- #154 관문(vCPU 4개): 전체 520.2초, `internal/pgingest` 511.6초, `internal/pgstore` 398.2초.
- #155의 첫 관문: 600.1초에서 멈췄다. `pgingest`는 끝나지 않았고 병렬 테스트 35개가 자리를 기다렸다.
- 같은 커밋을 다시 돌린 관문: 389.8초(`pgingest` 383.2초)로 통과했다. 러너에 따라 약 1.5배 차이가 난다.
- 오래 걸린 테스트(첫 관문): `TestIdnEveryStatement…` 232.9초, `TestIdnWhenEveryRecord…` 91.4초.

Go는 한 패키지 안에서 `t.Parallel`을 부르지 않은(직렬) 최상위 테스트를 차례로 모두 돌린 뒤에 병렬 테스트를 푼다. 그래서 `pgingest`의 벽시계 시간은 대략 직렬 테스트의 합과 병렬 나머지를 자리 수로 나눈 값의 합이다. 직렬 단계는 CPU 하나만 쓴다.

직렬 최상위 테스트(이 기계, CPU 2개, `pgingest`와 `pgstore`를 함께 돌림)는 두 갈래다.

| 갈래 | `pgingest` | `pgstore` |
|---|---|---|
| 측정 때문에 혼자 도는 것(목록 `pgiSerial`·`sxSerial`·`sapSerial`·`v2rSerial`, 또는 읽은 행 수·계획·잠금·시간을 재는 것) | 계획 측정 둘(합쳐 152초, 혼자 돌린 값), 읽은 행 수·잠금을 재는 테스트 열넷(합쳐 약 65초) | 잠금 테이블 측정 42~81초, 청크의 잠금 11~12초, 잠금 대기 두 개 10초, 뷰 만들기 시간 5~8초 |
| 측정이 아닌데 `t.Parallel`을 부르지 않은 것(도우미를 하위 테스트에서 불러 `pgconn.TestInParallel`이 건너뛰었거나, 도우미가 나란히 돌리지 않는 것) | 손상 사례(16초), 두 피드의 물러남 두 개(7초, 5초), 격리의 손상 두 개(3초씩), 값만 더하는 피드(3초) | 손상된 스키마(10초), 삭제의 멈춤 두 개(5초, 3초), 테스트 저장소의 목록(3초), 쓰기 거절(3초) |

## 결정

1. **식별의 계획 측정 넷을 나란히 잰다.** `TestIdnEveryStatement…`가 네 측정(장소가 흩어진 소스 7,000건·21,000건, 한곳에 모인 소스 3,000건·9,000건)을 병렬 하위 테스트로 한꺼번에 재고(`idnSideBySide`), 다 끝난 뒤 두 하위 테스트에서 예전 두 테스트의 단언을 그대로 한다. `TestIdnWhenEveryRecord…`의 단언은 이 테스트의 하위 테스트 `WhenEveryRecordIsInTheSamePlace…`로 옮겼다. 이 테스트는 계속 `pgiSerial`에 있어 이 단위의 다른 테스트와 함께 돌지 않는다. `pgiSerial`의 옛 이름 한 줄은 남겨 두었다. 지우면 목록을 읽는 모든 테스트의 잠금 지문이 바뀐다.
2. **측정이 아닌 직렬 테스트 열하나를 나란히 돌린다.** 첫 줄에서 `pgiParallel(t)`, `sxParallel(t)`, `pgconn.TestInParallel(t)` 중 하나를 부른다. 각 테스트는 자기 데이터베이스를 쓰고, 환경 변수, 패키지 전역, 서버 전체의 설정을 쓰지 않고, 잠금 테이블이나 계획이나 시간을 측정하지 않는다. 측정 테스트는 그대로 혼자 돈다.

## 측정이 흔들리지 않는 근거

계획 측정이 세는 것은 서버가 그 문장에 준 계획(`EXPLAIN ANALYZE`, `idnHook`이 조인의 종류를 정한다)에서 각 릴레이션이 내놓은 행 수다. 계획은 그 데이터베이스의 통계에서만 나오고, 넷은 각자 데이터베이스를 쓴다. 다른 데이터베이스가 함께 돌아 바뀌는 것은 시간뿐이다. 그 시간 차이는 지금도 같은 서버에서 다른 패키지가 함께 돌며 생긴다(`go test ./...`는 패키지를 나란히 돌린다).

재 본 것: 같은 두 테스트를 혼자(전) 한 번, 나란히(후) 두 번 돌려 "rows read by a unit" 줄 66개를 견주었다(나란히 둔 두 번은 따로 돌린 것과 패키지 전체 실행 안에서 돈 것).

- 나란히 둔 두 번은 66줄이 모두 같았다.
- 혼자 돌린 것과는 8줄이 달랐다. 모두 큰 소스의 `calc_slot` 한 값(혼자 285.83, 나란히 283)이다. 이 값은 혼자 돌려도 흔들린다. ADR-0151 때 main에서 혼자 돌렸을 때는 283이었다(루프의 평균이라 소수가 나온다).
- 단언의 한도(단위당 4,000행, 작은 소스의 1.5배+50행)와는 차이가 크다.

## 해 보았지만 하지 않은 것

- **측정 테스트를 별도 패키지로 옮기기.** 패키지가 나뉘면 `go test`가 `pgingest`와 나란히 돌리므로 임계 경로에서 가장 크게 빠진다. 하지 않은 이유는 셋이다.
  1. 측정이 쓰는 갈고리(`Store.identSeen`)와 도우미(`rdfNew`, `idnScaledWith`, `idnApply`, `rdfSettle`, 실행 열기)가 이 패키지의 내보내지 않은 이름이다. 옮기려면 제품 코드에 테스트용 갈고리를 내보내고 도우미 수백 줄을 옮겨야 한다.
  2. 덮임: 하네스는 단위의 덮임을 그 단위 패키지의 테스트로만 잰다. 갈고리의 줄은 다른 테스트(흐름, 이어 가기, 시드 등 테스트 파일 12개)도 덮지만, 계획 측정만 거치는 길이 있는지는 옮겨 보고 재야 한다.
  3. 잠금 키가 모두 바뀐다.

  비용에 비해 결정 1이 같은 방향의 효과를 대부분 낸다.
- **잠금 테이블 측정(`TestIngestMakingAndDroppingAKG…LockTable`)의 부분을 나란히 재기.** 부분마다 한 트랜잭션이 기본 잠금 테이블의 80%까지 잡을 수 있다. 나란히 두면 실제 잠금 테이블(64 × 연결 200)이 넘쳐 실패할 수 있으므로 하지 않았다.
- **`TestPxtAnExtensionStoppedAtAnyStep…`(관문에서 90초).** 이미 병렬 테스트라 직렬 단계에 들지 않는다. 사례를 나란히 두려면 사례마다 저장소를 따로 열어야 하고, 사례가 저장소의 갈고리(`schemaSeen`)를 바꾸므로 지금 구조로는 나눌 수 없다.
- **실행 중에 KG를 만드는 일을 템플릿으로 바꾸기**(적합성 스위트의 `graph.NewTestKG`). `graph/fixture.go`와 `graphcheck`는 잠긴 지원 코드다. 세 어댑터의 적합성 사례 지문이 한꺼번에 바뀌므로 하지 않았다.

## 전과 후

이 기계(CPU 2개)에서는 CPU가 꽉 차므로 나란히 둔 효과가 작다. 관문(vCPU 4개)에서는 직렬 단계가 CPU 하나만 쓰므로 효과가 더 크다.

- 계획 측정 두 테스트를 혼자 돌렸을 때: 전 152초(109초 + 43초) → 후 108초. 가장 긴 하위 측정(흩어진 큰 소스)이 78초다.
- 관문에서의 예상: 계획 측정 324초(느린 러너)가 가장 긴 하위 측정 쪽으로 줄어든다. 직렬에서 병렬로 옮긴 테스트(이 기계에서 `pgingest` 약 38초, `pgstore` 약 24초)는 직렬 단계에서 빠진다.

## 결과

- 단언, 입력, 테스트의 수(최상위 하나가 하위 테스트가 되었다), 시간 제한은 그대로다.
- 관문의 `GOTEST007`로 효과를 확인한다.
- 남은 직렬 시간은 혼자 돌아야 하는 측정이다: 계획 측정의 가장 긴 하나, 잠금 테이블 측정, 읽은 행 수를 재는 테스트들.
