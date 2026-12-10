---
title: ADR-0129 새 수집 흐름의 실행기(상태 기계), 끝과 멈춤, 실행 보고
kind: decision
status: active
enforced_by:
  - TLOCK001
  - GOCOV001
  - backend/internal/ingest/flw_run_test.go
  - backend/internal/ingest/flw_end_test.go
  - backend/internal/ingest/flw_edge_test.go
  - backend/internal/ingest/flw_plan_test.go
  - backend/internal/pgingestrun/flw_parity_test.go
  - backend/internal/pgingestrun/flw_resume_test.go
  - backend/internal/pgingestrun/flw_end_test.go
  - backend/internal/pgingestrun/flw_report_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0128-cleaning-step-of-the-new-ingestion-flow-and-the-apply-side.md
updates_docs:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/ingestion-at-scale.md
amends:
  - adr: "0128"
    what: 결정 2의 정리 시작 조건(격리와 차이가 모두 끝남)
amends_tests:
  - go:backend/internal/pgingest::TestStlAStatementThatFailsLeavesThePlaceWhereItWasAndTheCleaningGoesOnToWhatOneThatDidNotFailLeaves
  - go:backend/internal/pgingest::TestStlARecordOfTheRunThatTheCleaningDidNotWriteIsRefused
  - go:backend/internal/pgingest::TestStlARecordThatOnlyMakesALinkIsUsedAndTheNextRunOfItsSourceDoesNotReadItAgain
  - go:backend/internal/pgingest::TestStlTheStagedRowsOfAnotherSourceAreNotEmptiedAndItsRunWaitsAtTheGateWhileOneIsCleaned
  - go:backend/internal/pgingest::TestStlADatasetLeftOutWholeKeepsItsRawRecordsAndWaitsAndARunThatChangedNothingIsStillCleaned
  - go:backend/internal/pgingest::TestStlTheProblemsOfALinkDefinitionKeepANumberBelowZeroAndTheOnesOfAFeedOneOfZeroAndUp
  - go:backend/internal/pgingest::TestStlAfterTheCleaningTheRecordsNotSolvedAreTheStartOfTheNextRunAndNoReferencePointsAtWhatTheKGHasNot
  - go:backend/internal/pgingest::TestStlTheCleaningLeavesTheRawRecordsTheWaitsAndTheRepeatedKeysTheTestCleaningOfTheComparisonLeft
  - go:backend/internal/pgingest::TestStlWhatLivesAfterARunCleanedToTheEndIsWhatTheOldPipelineLeavesAndIsFrozen
  - go:backend/internal/pgingest::TestStlACleaningCutOffIsTakenOverFromItsBucketAndEndsAsOneThatWasNotAndABucketIsDoneOnce
  - go:backend/internal/pgingest::TestStlTheSizeOfABucketAndTheOrderOfTheRowsDoNotChangeWhatTheCleaningLeaves
  - go:backend/internal/pgingest::TestStlTheCleaningBeginsOnceForARunThatIsSettlingWhoseComputingIsDoneAndWhoseTablesAreItsOwn
  - go:backend/internal/pgingest::TestStlARecordUnderTwoObjectsOfWhichOneIsComputedKeepsTheLinesOfTheOtherAndAFeedAndALinkDefinitionOfOneNumberAreApart
  - go:backend/internal/pgingest::TestStlEachKindOfRecordOfTheRunHasTheLinesTheTableOfTheCleaningSaysAndItsFate
  - go:backend/internal/pgingest::TestStlABucketOfTheCleaningReadsTheLinesOfItsRecordsAndNotTheRestOfTheTablesSoWhatItReadsDoesNotGrowWithTheSource
  - go:backend/internal/pgingest::TestStlTheStateOfARunSaysItsStageItsJobsAndWhichStepsAreDoneAsTheRunGoes
test_change_reason: 정리의 시작 조건에 차이(5단계 뒷부분)의 끝남이 더해졌다(이 결정 6). 정리 테스트의 준비가 격리 뒤에 차이를 하도록(stlCompute, stlComputeOf에 dfiDo 한 줄, 고정 준비의 counts에 diff 끝남과 calc_job 6) 바뀌었고, 실행 상태 테스트에는 차이 단계 한 줄(끝남 Diff 참), 시작 조건 테스트에는 "격리만 끝난 실행은 정리를 시작하지 못한다"는 단언 하나가 더해졌다. 기존 단언은 하나도 빠지거나 느슨해지지 않았다.
decision_hash: 2476704c649c7749
amended_by:
  - adr: "0130"
    what: 결정 10 멈춤 자리의 입력과 멈춘 실행의 기록
  - adr: "0148"
    what: 결정 2의 전체 계산의 계기(묶음의 해시와 함께, 소스 상태에 따로 적은 계산 규칙의 번호도 견준다)
  - adr: "0154"
    what: 결정 11의 실행 보고 필드(recompute에 multi_source_attributes와 decided_by_source_id를 더한다)
---
# ADR-0129 새 수집 흐름의 실행기(상태 기계), 끝과 멈춤, 실행 보고

## 맥락

새 흐름의 단계 1~5, 7~9는 들어와 있고 각 단계는 자기 자리를 실행 기록(`sync_run`)에 남긴다(ADR-0098, 0102, 0108, 0114~0123, 0127, 0128). 단계를 순서대로 잇고, 끊긴 실행을 이어받고, 실행을 끝내거나 남겨 두는 실행기는 없었다. 서버(I-8)가 이 실행기를 쓰므로 종료와 취소의 구분, 실패의 분류, REST로 그대로 나갈 실행 보고가 필요하다. 설계 책임자 결정은 I-7 결정 1~9와 I-8 결정 D3(계획은 KG에 붙은 모든 소스·매핑의 묶음), D5(안전장치 넷, 이유 코드), D10(종료 때 끝내지 않음), D11(이어받을 때 정의가 바뀌었으면 `failed(config)`)이다.

## 결정

1. **실행기는 `core.ingest`의 `Flow`이고 `Run(ctx, lease, cancel)`이 한 실행을 끝까지 몬다.** 수신 → (KG 관문) → 원본 차이 → 식별 → 확장 → 객체 → 링크 → 격리 → 차이 → 문제 집계 → 멈춤 자리 → 적용(청크) → 변동 값 → 정리 → 끝이다. 단계마다 실행 기록을 다시 읽어(`RunStateReader`) 다음 할 일을 정한다. 포트는 `FlowStore`(실행 기록과 각 단계 포트, `RunKeeper`, `RunTotalsReader`, `Receiver`), `FlowGraph`(KG의 세대, KG 리스 갱신, `graph.StagedApplier`), `KGApplier`(`*graph.Applier`: KG 리스, 포기, 확정)다. `adapter.pgingest`의 `Store`가 `FlowStore`를, `adapter.pgstore`가 `FlowGraph`를 구현한다.
2. **계획 묶음 `PlanBundle`(D3).** 실행은 소스 하나를 받지만 계산의 계획은 그 KG에 붙은 모든 소스의 계획(`CompileScale`)을 소스 번호(`src_no`)로 묶은 것이다. 묶음은 컴파일하지 않는다: 정의를 읽고 컴파일하는 일은 호출자(서버, 명령줄)가 한다. `NewPlanBundle`(번호로)과 `NewPlanBundleByID`(소스 ID와 번호로)가 만들고, 각 단계의 시작 값(피드 표, 카드, 스킴 번호, 링크 정의, 정리의 피드 표, 원본 차이의 데이터셋별 퇴역 여부 = 삭제 규칙 `absent_in_full`)은 묶음의 함수 한 곳에서 만든다. 실행 동안 시작 때 받은 묶음을 쓴다. **정의 세트 해시**(`DefinitionSet`)는 모델 해시와, 소스마다 (번호, 소스 정의, 매핑 정의)의 JSON을 한 번에 해시한 것이다. 다른 소스의 매핑이 바뀌어도 이 소스의 계산이 그것을 읽으므로 다른 세트다.
3. **이어 가기 분기표.** 계산은 `calc_job`과 "계산 테이블이 그 실행의 것인가"로 시작 단계를 정한다. 이미 지난 단계는 부르지 않는다(원본 차이는 자기 일이 지나면 "시작 안 함"으로 보여 처음부터 다시 하기 때문이다).

   | 단계 | `calc_job` | 계산 테이블 | 할 일 |
   |---|---|---|---|
   | `receiving` | — | — | 수신이 끝나지 않았으면(카운트에 `receive` 없음) 수신을 처음부터. 끝났으면 수신하지 않고 관문만 다시(`AdvanceRun`) |
   | `computing` | 아무거나 | 그 실행의 것이 아님 | 원본 차이부터(고정 시각으로) |
   | `computing` | 0, 1 | 그 실행의 것 | 원본 차이(자리에서 이어 감)부터 |
   | `computing` | 2 | 그 실행의 것 | 식별(이어 감)부터 |
   | `computing` | 3 | 그 실행의 것 | 확장(이어 감)부터 |
   | `computing` | 4 | 그 실행의 것 | 객체(끝났으면 보고만), 링크(이어 감)부터 |
   | `computing` | 5 | 그 실행의 것 | 격리(이어 감)부터 |
   | `computing` | 6 | 그 실행의 것 | 차이(이어 감 또는 보고만), 문제 집계, 멈춤 자리 |
   | `applying` | — | — | 계산하지 않는다(첫 청크가 커밋되면 차이는 얼어 있다). 머리의 진행(`StagedProgress`)에서 남은 청크부터 |
   | `volatile` | — | — | 처음 구간부터(같은 값은 쓰지 않으므로 멱등) |
   | `settling` | — | — | 정리의 일과 구간에서. ① 확정이 남았을 때만 KG 리스를 얻는다 |
   | `awaiting_confirmation` | — | — | 이 실행기는 확인을 주지 않는다. 남겨 둔다(`awaiting_confirmation`) |

   일 번호(`RunJob*`)는 `pgschema.CalcJob*`과 같고 테스트가 그 일치를 지킨다.
4. **고정 시각.** 실행기는 실행의 시각을 처음 한 번 `counts.run.at`에 쓰고(`FixRunTime`, 이미 있으면 그것을 돌려준다), 원본 차이의 시작 시각과 4단계의 "본 시각"(초 단위 UTC)을 언제나 그 시각으로 준다. 원본 차이를 처음부터 다시 할 때도, 다른 시계를 가진 서버가 이어받을 때도 같다.
5. **두 임대.**

   | 임대 | 얻음 | 늘림 | 놓음 |
   |---|---|---|---|
   | 실행 임대(`RunLease`) | 호출자(`OpenRun`, `AcquireRun`) | 각 단계의 쓰기, 관문·KG 리스를 기다리는 동안 매번, 청크와 변동 값 구간 사이 | 끝(`EndRun`, `EndRunEmptied`, 정리 ⑧). 남길 때는 놓지 않고 만료를 기다린다 |
   | KG 쓰기 리스(`graph.Lease`)와 세대 | `applying`에 들어갈 때, 이어받은 `volatile`, 정리 ①을 할 때(`SealConfirmer`를 만들기 전), 포기할 때 | 청크와 변동 값 구간 사이(`KGTerm`, 기본 `graph.DefaultLeaseTTL`) | 정리 ① 구간이 기록된 뒤, 그리고 `Run`이 돌아올 때(이미 놓았으면 하지 않음) |

   `SealConfirmer`는 KG 리스를 쥔 실행기가 만들어 정리에 넘긴다(ADR-0128 결정 9). 그 `Applier` 필드는 `Seal`만 가진 인터페이스(`Sealer`)로 넓혔다(`*graph.Applier`가 그대로 맞는다).
6. **정리 시작 조건.** `BeginSettle`은 격리와 차이가 **둘 다** 끝났을 때만 시작한다(ADR-0128 결정 2와 알려진 한계의 넘김). 실행 상태에도 `Done.Diff`를 더했다.
7. **기다림.** 관문(`CodeKGGateTaken`)과 KG 리스(`graph.CodeLeaseHeld`)는 같은 규칙으로 기다린다: 간격 5초, 720번(1시간, `DefaultFlowWaitInterval`, `DefaultFlowWaitTries`), 기다릴 때마다 실행 임대를 늘린다. 끝까지 막히면 실행을 끝내지 않고 남긴다(`kg_gate_taken`, `kg_lease_held`). 관문 때문에 수신을 다시 하지 않는다.
8. **종료는 끝이 아니다(D10).** 서버가 내려가며 `ctx`를 취소하면 실행은 그 자리에 남고(`shutdown`), 다음 서버가 `AcquireRun`으로 이어받는다. 사람의 취소는 별도 신호(`cancel` 채널)이고, 실행기는 작업 문맥의 `Err`가 그 신호를 곧바로 보게 해서 단계가 다음 단위 앞에서 멈춘다. 둘이 겹치면 종료가 이긴다.

   | 취소가 닿은 자리 | 처리 |
   |---|---|
   | `receiving`, `computing`, 적용 전(`pending`, `empty`) | 준비 표를 비우고 `canceled`(코드 `ingest_run_canceled`) |
   | 청크 사이(`open`) | KG를 포기(`Applier.Abandon`)한 뒤 준비 표를 비우고 `canceled` |
   | 적용이 끝난 뒤(`done`), `volatile`, `settling` | 받지 않고 끝까지 간다 |

   준비 표 비우기와 끝은 한 트랜잭션이다(`EndRunEmptied`: 소스의 수신 파티션, 그 실행의 것일 때만 계산 테이블). 임대를 잃은 서버(`CodeRunLeaseLost`, `CodeRunHeld`)는 아무것도 쓰지 않고 조용히 돌아오고(`lease_lost`), 이미 끝난 실행은 `over`로 돌아온다.
9. **실패와 끝 분류.** 실패는 `failed`와 분류·코드·문장으로 끝난다. 문장에는 소스의 값이 들어가지 않는다: 소스 오류(`SourceError`)는 그 `Message`, 나머지는 분류의 뜻 문장이다. 적용 중(청크 사이)이면 먼저 포기한다. **`volatile`과 `settling`의 실패는 끝내지 않는다**(적용한 것은 되돌리지 않으므로 남겨 두고 다시 하거나 I-7c의 버림을 쓴다, `stuck`). 적용이 끝난 `applying`도 같다.

   | 오류 | 분류 | 코드 |
   |---|---|---|
   | 소스 오류(`SourceError`) | 그 분류(config·transient·product) | `source_` + 종류 |
   | 기한 넘김, `Timeout()`·`Temporary()`인 오류 | transient | 그 코드 |
   | `ingest_definitions_changed`, `invalid_value`, `not_found`, `unsupported`, `read_only_violation`, `conflict`, `graph_kg_not_found`, `graph_semantic_too_low` | config | 그 코드 |
   | `graph_apply_in_progress`, `graph_generation_changed`, `graph_head_moved`(세 번 다시 읽어도), `graph_lease_lost`, `pgconn_connection_lost`, `pgconn_outcome_unknown`, `pgconn_role_changed` | transient | 그 코드 |
   | `ingest_run_stage`, `internal`, 그 밖 | product | 그 코드 |

   청크가 머리가 움직였다(`graph_head_moved`)고 하면 진행을 다시 읽어 세 번까지 이어 간다. **정의가 바뀌었으면(D11)** 실행 기록의 정의 세트 해시와 지금 묶음의 해시가 다를 때(또는 묶음에 그 소스의 계획이 없을 때) 이어 가지 않고 `failed(config, ingest_definitions_changed)`로 끝낸다. `volatile`·`settling`은 정의를 읽지 않으므로(정리는 시작 때의 피드 표를 쓴다) 끝까지 간다. 소스 표시는 I-7c의 일이다.
10. **멈춤 자리.** 차이와 문제 집계 뒤, 적용으로 넘기기 전에 `Guard.Judge(ctx, report)`를 부른다. 기본(`nil`)은 멈추지 않는다. 멈추면 준비 표를 비우고 `canceled`와 그 이유 코드로 끝낸다(I-7c가 안전장치를 채운다).
11. **실행 보고 `RunReport`.** 실행 기록의 카운트(`RunTotals`)와 모델로 만들고(`RunReportOf`), 건수와 코드만 담는다. 문제 종류별 개수는 수신이 데이터셋마다 센 것(`receive.datasets[].problems`)과 차이 뒤 `calc_problem`을 종류별로 한 문장으로 세어 카운트에 남긴 것(`TallyProblems`, `counts.problems`)의 합이다.

   | 필드 | 뜻 |
   |---|---|
   | `at` | 실행의 고정 시각(UTC) |
   | `datasets[]` | 받은 데이터셋마다: `dataset`, `pages`, `records`, `unreadable`, `skipped`, `coverage`(complete·seen_only·incomplete), 원본 차이의 `added`, `modified`, `unchanged`, `deleted`, `unseen`, `returned`, `duplicates`, `released` |
   | `coverage` | 완전성 세 갈래의 데이터셋 수: `complete`, `seen_only`, `incomplete` |
   | `identify` | `bound`, `new_objects`, `new_keys`, `dropped`, `unresolved`, `lost_claims`, `left`(계획이 없어 보지 않은 레코드), `unsettled`(묶지 못한 쌍) |
   | `expand` | `everything`, `old_objects`, `expand_retiring_new`(아직 퇴역하지 않은 퇴역 후보) |
   | `recompute` | `objects`, `recompute_retiring_all`(이미 퇴역한 것까지 why 4 전부), `empty`, `left`, `too_many`, `unreadable`, `isolated` |
   | `links` | `links`, `missing`, `ambiguous`, `conflicts`, `lost` |
   | `isolate` | `idents`, `missing`, `retiring`, `cardinality` |
   | `diff` | `rows`, `chunks`, `fingerprint`(변경 지문 앞 12자), `retired_objects`(닫힌 객체 수, 최종 숫자), `tally[]`(`kind`, `type` 모델의 타입 이름, `change`, `rows`) |
   | `problems[]` | 문제 종류(`code`)별 개수(`count`), 코드 순 |
   | `warnings[]` | `identify_unsettled`(결정 9: 문제 줄 없이 경고), `identify_left`, `recompute_left` 중 0이 아닌 것 |

   관계식: `diff.retired_objects` = `expand.expand_retiring_new` ≤ `recompute.recompute_retiring_all`. 필드 이름과 뜻은 바꾸지 않는다(필드 목록을 테스트가 고정한다).

## 이유

- 단계마다 실행 기록을 다시 읽으면 실행기는 자기 기억이 없고, 어느 서버가 어느 자리에서 이어받아도 같은 분기표를 탄다.
- 원본 차이를 일이 지난 뒤에 부르면 계산 테이블을 비우고 처음부터 하므로, 분기표가 지난 단계를 부르지 않는 것이 맞다.
- 취소를 `ctx`의 원인으로만 알리면 다른 고루틴이 문맥을 취소하기 전에 단위 하나가 더 돌 수 있다. `Err`가 신호를 곧바로 보면 멈추는 자리가 정해진다.
- `volatile`·`settling`을 실패로 끝내면 다음 실행의 수신과 원본 차이가 준비 표를 비워 적용한 변화와 영구 레코드가 어긋난다. 남겨 두는 것이 고칠 경로(버림, 다시 시도)를 남긴다.

## 대안과 기각 사유

- **정의 세트 해시를 실행의 소스만으로 만든다.** 4단계는 다른 소스의 레코드를 그 소스의 매핑으로 읽으므로 다른 매핑이 바뀐 계산을 이어 가게 된다. 기각.
- **관문을 끝까지 기다리지 못하면 `failed(transient)`로 끝낸다.** 받은 행을 버리고 다시 받게 된다. 남겨 두면 이어받은 서버가 수신 없이 관문만 다시 한다. 기각.
- **변동 값의 구간 자리를 기록한다(`volatile_part`).** 커서가 두 값이라 열 하나에 들어가지 않고, 같은 값은 쓰지 않아 처음부터 다시 해도 같다. 열은 쓰지 않는다.
- **문제 종류별 개수를 정리 ④에서 센다.** 정리 전에 멈춘 실행과 멈춤 자리의 보고에 없게 된다. 기각.

## 알려진 한계

- 문제 집계는 `calc_problem`을 한 문장으로 센다. 문제 줄 수에 비례하는 읽기이고 구간으로 나누지 않았다(P4의 "3천만 행을 한 문장으로" 경우는 모든 행이 문제일 때다).
- KG 리스는 `graph.Applier`의 소유자 이름으로 잡힌다. 죽은 서버의 KG 리스는 TTL이 지날 때까지 다른 서버를 기다리게 한다(기다림 규칙 안에서).
- 이미 퇴역한 후보가 있는 실행(`recompute_retiring_all` > `expand_retiring_new`)은 진짜 PostgreSQL 테스트로 만들지 못했다. 관계식의 등호와 부등호는 퇴역이 있는 실행들에서 확인한다.
- `awaiting_confirmation`은 다루지 않는다(I-8).

## 결과

- 같은 캡처를 옛 `Runner`와 실행기에 주면 다섯 실행(새로 옴, 바뀜과 다른 랙으로 감, 안 보임, 퇴역) 뒤마다 상태 해시가 같고 `Verify`가 통과하며, 해시를 테스트에 얼렸다(`TestFlwTheKGTheRunnerMakesIsTheOneTheOldPipelineMakesFromTheSameCapturesAndIsFrozen`). I-7d에서 옛 길이 없어져도 기대값이 남는다.
- 계산의 각 단계 안, 적용 직전, 청크 사이, 마지막 청크 뒤, 변동 값, 정리에서 서버가 내려가고 다른 서버가 다른 시계로 이어받아도 같은 KG 해시와 같은 보고(얼린 JSON)로 끝난다.
- 요구사항 REQ-989~992.
