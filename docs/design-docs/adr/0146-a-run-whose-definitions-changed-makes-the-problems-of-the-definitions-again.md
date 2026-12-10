---
title: ADR-0146 정의가 바뀐 실행은 정의에 기대는 레코드 문제를 그 소스의 모든 레코드에 대해 다시 계산한다
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/ingest/rck_recheck_test.go
  - backend/internal/pgingestrun/rck_problems_test.go
  - backend/cmd/praxium/rckguide_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0115-recompute-objects-step-of-the-new-ingestion-flow.md
  - docs/design-docs/adr/0128-cleaning-step-of-the-new-ingestion-flow-and-the-apply-side.md
  - docs/design-docs/adr/0139-command-line-ingestion-and-local-on-postgresql.md
updates_docs:
  - docs/guides/ingest-definitions.md
  - docs/design-docs/ingestion-at-scale.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0128"
    what: 결정 4의 수신이 남긴 종류는 받지 않은 레코드에서 그대로 남는다는 것(정의가 바뀐 실행은 다시 계산한 줄로 바꾼다)
  - adr: "0115"
    what: 결정 9의 값만 붙이는 피드의 invalid_value는 지금 받은 레코드만 낸다는 것(정의가 바뀐 실행은 다시 읽은 레코드도)
  - adr: "0139"
    what: 결과의 알려진 한계(정의를 고친 실행에도 수신 단계의 문제 줄이 남는다)
decision_hash: ce8ff41153a2490c
---
# ADR-0146 정의가 바뀐 실행은 정의에 기대는 레코드 문제를 그 소스의 모든 레코드에 대해 다시 계산한다

## 맥락

매핑(정제)을 고쳐 같은 파일을 다시 실행하면 KG의 값은 고쳐지지만, 바뀌지 않은 레코드가 수신 단계에서 얻은 문제 줄(`invalid_value` 등)은 그 레코드가 바뀌어 다시 들어올 때까지 그 소스의 문제(`record_problem`)로 남았다. 정리 ④는 이번 실행이 다시 계산한 (레코드, 정의) 쌍의 줄만 바꾸고, 수신이 남긴 종류는 받은 레코드에서만 바꾸기 때문이다([ADR-0128](0128-cleaning-step-of-the-new-ingestion-flow-and-the-apply-side.md) 결정 4). 그래서 `praxium ingest run`이 `completed without problems` 위에 옛 정의의 `problem` 줄을 보였다([ADR-0139](0139-command-line-ingestion-and-local-on-postgresql.md)의 결과, 수집 정의 안내서 7절). 매핑을 고쳐 문제를 없애는 것이 수집의 기본 작업이므로 1차 클로즈드 베타 전에 고친다(설계 책임자의 결정).

코드를 읽어 확인한 것이 셋이다.

- 실행 보고의 문제 수(`problems kind=N`, REST의 실행 보고, 실행 화면)는 수신이 이번에 읽은 모든 행(바뀌지 않은 행 포함)의 문제와 계산 단계가 `calc_problem`에 쓴 문제의 합이다(`ingest.RunReportOf`, `pgingest.TallyProblems`). 둘 다 지금 정의로 계산하므로 옛 정의의 문제를 세지 않는다. 옛 줄이 남는 곳은 레코드 문제의 표(`record_problem`)이고, 이것을 읽는 곳은 명령줄의 `problem` 줄(`pgingest.Store.SourceProblems`)뿐이다.
- 정의가 바뀐 뒤 첫 실행은 이미 전체 계산을 한다([ADR-0130](0130-safeguards-source-marks-computation-of-everything-and-the-discard.md) 결정 5·7: 표시 `set_changed`). 열린 원본 레코드가 모두 실행의 레코드가 되고, 수신하지 않은 레코드는 Go가 보관된 칸으로 키를 다시 만든다(`ingest.KeyMaker.Rebuild`). 이 일은 수신과 같은 준비(`Preparer.Prepare`)를 하므로 수신이 같은 칸에서 찾을 문제를 이미 계산하고 버리고 있었다.
- 식별, 4단계, 5단계의 문제는 정의가 바뀐 실행에서 이미 모든 레코드에 대해 바뀐다. 전체 계산의 레코드는 모두 "다시 읽음"이고(ADR-0128 결정 4의 표 셋째 줄), 링크 정의의 줄과 그 단계들의 종류가 교체된다. 남는 것은 수신이 내는 둘(`missing_identity`, 객체를 만드는 피드의 `invalid_value`)과, 4단계가 받은 레코드에만 내는 값만 붙이는 피드의 `invalid_value`([ADR-0115](0115-recompute-objects-step-of-the-new-ingestion-flow.md) 결정 9)다.

## 결정

1. **문제를 두 갈래로 나눈다.** (가) 원본에 기대는 문제는 원본 레코드만으로 정해진다. (나) 정의에 기대는 문제는 정의(정제, 피드, 링크 정의의 컴파일과 값 검사)와 원본이 함께 정한다. 레코드 문제의 종류(`pgschema.ProblemKinds`)는 아래와 같다.

   | 코드 | 내는 곳 | 갈래 | 정의가 바뀐 실행에서 |
   |---|---|---|---|
   | `unreadable_line`, `incomplete_capture`, `undeclared_column` | 수신(페이지, 행 번호 -1) | (가) | 레코드 문제의 표에 없고 실행 보고에만 있다. 그대로 |
   | `shape_changed` | 수신(페이지: 선언한 컬럼이 없음) | (가) | 위와 같다 |
   | `shape_changed` | 4단계(칸을 지금 선언으로 읽지 못해 건너뛴 객체, `LeftUnreadable`·`LeftEmpty`) | (나) | 이미 바뀐다(ADR-0128의 `stlReplacedKinds`) |
   | `duplicate_key` | 원본 차이(정의 번호 없음) | (가) | 그대로. 키의 반복이 바뀔 때만 바뀐다 |
   | `missing_identity` | 수신(피드) | (나) | **이 결정으로 다시 계산한다** |
   | `invalid_value`(객체를 만드는 피드) | 수신 | (나) | **이 결정으로 다시 계산한다** |
   | `invalid_value`(값만 붙이는 피드) | 4단계(받은 레코드만) | (나) | **이 결정으로 다시 계산한다** |
   | `invalid_value`(링크 정의의 칸) | 4단계 링크 | (나) | 이미 바뀐다(링크 정의의 줄 모두) |
   | `value_without_object`, `identity_conflict`, `missing_name`, `context_parent_missing` | 식별 | (나) | 이미 바뀐다 |
   | `source_conflict` | 4단계 | (나) | 이미 바뀐다 |
   | `link_target_missing`, `link_target_ambiguous` | 4단계 링크 | (나) | 이미 바뀐다 |
   | `cardinality` | 5단계 격리 | (나) | 이미 바뀐다 |
   | `cell_error`, `formula_without_value` | 엑셀 시트 | (가) | 1차 클로즈드 베타는 엑셀을 수집하지 않는다 |

2. **정의가 바뀐 실행은 (나)를 그 소스의 지금 레코드 전체에 대해 다시 계산한다.** 기준은 실행이 수신을 시작할 때 고정한 표시 `set_changed`다(`ingest.SourceMarks.Recheck`). 전체 계산만 하는 실행(복원, 버림, 새 소스: `full_compute`)은 정의가 문제를 만든 때와 같으므로 하지 않는다. 실행기는 식별의 시작(`IdentifyStart.Recheck`, 전체 계산이 아니면 `invalid_value`로 거절)과 4단계의 시작(`RecomputeStart.Recheck`, 실행의 소스 번호)에 이것을 넘긴다.
   - **수신이 내는 둘은 식별이 만든다.** `Rebuild`는 다시 만든 키와 함께 수신이 같은 칸에서 찾을 문제(`RebuiltRow.Problems`, 피드 번호)를 준다. 식별을 `Recheck`로 시작한 실행이면 `PutRebuilt`가 키를 쓰는 같은 트랜잭션에서 실행의 소스 레코드의 것을 `calc_problem`에 쓴다(`pgingest/identify_recheck.go`). Go가 다시 읽는 레코드는 받지 않은 레코드 가운데 지금 선언으로 보관되고 닫히거나 놓아주지 않은 것(미해결, 돌아옴, 반복이 바뀜)이고, 받은 레코드는 지금처럼 수신의 줄을 쓴다.
   - **값만 붙이는 피드의 칸은 4단계가 낸다.** 실행의 소스의 레코드 가운데 Go가 다시 읽은 것(미해결, 반복이 바뀜. 돌아옴은 원래 낸다)의 줄도 받은 레코드처럼 `invalid_value`를 낸다(`ObjectComputer.rechecks`). 객체가 없는 행은 지금처럼 `value_without_object`만이다.
   - **정리 ④가 바꾼다.** 정의를 다시 계산한 실행이면 구간의 레코드 가운데 실행의 소스의 것으로 Go가 다시 읽은 것의 피드 줄 중 `missing_identity`와 `invalid_value`를 지우고(`stlProblemsGoneSQL`의 `$5`, `$6`), 이어서 지금처럼 `calc_problem`의 줄을 넣는다. (가)와 다른 소스의 줄은 건드리지 않는다.
3. **정의가 같은 실행은 지금과 같다.** `Recheck`가 거짓이면 다시 만든 문제를 쓰지 않고, 4단계의 조건과 정리의 문장은 그 항이 거짓이라 바뀐 레코드의 줄만 바뀐다. 데이터베이스가 하는 일은 같다. Go는 키를 다시 만들 때 원래 계산하던 문제를 버리지 않고 돌려줄 뿐이다.
4. **실행 보고의 수는 한 번씩 센다.** 수신은 이번에 읽은 모든 행의 문제를 이미 센다. 그래서 다시 만든 문제 가운데 이번 실행이 그 행을 받은 레코드의 것(수신 파티션에 같은 키의 행이 있음)은 종류별로 따로 세어 식별 상태에 두고(`counts.identify.reread`), 문제 집계(`TallyProblems`)가 그만큼 뺀다. 이번에 읽지 않은 레코드(주지 않은 데이터셋, 파일에서 빠진 행)의 다시 만든 문제와 4단계가 다시 읽은 레코드에 낸 문제는 센다. 그래서 정의가 바뀐 실행의 수는 옛 정의의 문제를 세지 않고, 지금 정의의 문제 가운데 이번 실행이 읽었거나 다시 계산한 것을 한 번씩 센다(한 키가 파일에 두 번 나오면 수신이 행마다 세는 것은 전과 같다). 보고의 필드와 출력 형식은 바꾸지 않는다.
5. **트랜잭션 구간.** 다시 만든 문제는 식별의 Go 단위 하나(키, 끝, 주장, 문제, 자리 이동, 임대 연장)가 한 트랜잭션이다. 정리 ④는 지금처럼 레코드 번호의 구간마다 한 트랜잭션(옛 줄 삭제, 받은 레코드의 수신 문제, 참조)이고 이어서 `calc_problem`의 블록 범위마다 한 트랜잭션으로 넣는다(ADR-0128 결정 2·3). 그래서 다른 연결은 정리 도중에 반쯤 바뀐 줄을 볼 수 있지만, 실행 하나의 끝 상태는 전부 아니면 전무다. 끊긴 실행은 다른 서버가 그 구간부터 이어 끊기지 않은 실행과 같은 줄과 보고로 끝나고, 정리 중에 버린 실행은 적용한 정의 세트를 쓰는 ⑤에 이르지 못했으므로 다음 실행이 다시 `set_changed`로 전부를 다시 계산한다.
6. **안전장치가 멈춘 실행은 문제 줄을 바꾸지 않는다.** 멈춘 실행은 정리를 하지 않고 준비 표를 비우므로(ADR-0130 결정 4) 레코드 문제의 표는 그대로다. 소스가 정의 세트를 적용하지 않았으므로 같은 정의로 넘겨 다시 돌린 실행이 다시 계산한다.

## 이유

- 정의가 바뀐 실행은 이미 모든 레코드를 읽고 키를 다시 만든다. 그 자리에서 문제를 함께 만들면 데이터베이스를 한 번 더 읽지 않고, 수신과 같은 함수로 만든 줄이라 받은 레코드의 줄과 뜻이 같다.
- 판단을 표시 `set_changed` 하나에 묶으면 정의가 같은 실행의 비용과 결과가 그대로이고, 이어받은 서버도 실행 기록에 고정한 같은 표시를 본다.
- 수신이 센 행을 빼면 매핑을 고친 사람이 보는 수가 이중으로 세지지 않고, 이번에 읽지 않은 레코드의 문제는 세어서 `problem` 줄이 "문제 없음" 위에 보이는 일이 없다.

## 대안과 기각 사유

- **정리 ④가 수신 파티션의 행을 키로 찾아 문제를 옮긴다.** 이번에 주지 않은 데이터셋과 파일에서 빠진 행은 수신 행이 없어 옛 줄이 남는다. 불완전한 데이터셋은 수신 행의 칸이 보관된 칸과 다를 수 있다. 기각.
- **정의가 바뀐 실행에서 그 소스의 (나) 줄을 레코드와 상관없이 모두 지운다.** 다른 선언으로 보관돼 이번에 다시 읽지 못한 레코드의 줄까지 사라진다. Go가 다시 읽은 레코드의 줄만 바꾼다. 기각.
- **`record_problem`이나 `calc_problem`에 "정의에 의존함" 열을 더한다.** 표의 모양 변경이고 생성기 버전이 오른다(REQ-680, ADR-0128 대안의 기각과 같은 이유). 기각.
- **전체 계산의 모든 실행(복원, 버림 포함)에서 다시 계산한다.** 정의가 같으면 같은 줄이 나오므로 얻는 것 없이 쓰기만 는다. 기각.
- **다시 만든 문제를 보고에서 모두 뺀다.** 이번에 읽지 않은 데이터셋의 새 문제가 `problem` 줄에만 있고 수에는 없어, 고치려던 혼란이 남는다. 기각.

## 알려진 한계

- 다른 선언(`decl_rev`)으로 보관돼 이번에 다시 받지 못한 레코드(그 데이터셋의 `-input`을 주지 않음)는 지금 정의로 읽을 수 없으므로 문제 줄이 그대로다. 선언의 리비전을 올리는 제품 코드는 아직 없다(ADR-0130의 한계).
- 값만 붙이는 피드의 줄이 건너뛴 객체(`TooMany`, `Unreadable`) 밑에 서면 4단계가 그 줄을 읽지 않으므로, 정의가 바뀐 실행에서 그 레코드의 옛 `invalid_value`는 지워지고 새로 나지 않는다. ADR-0128의 둘째 한계와 같은 모양이다.
- 정의 세트는 KG의 모든 소스와 매핑을 묶으므로 한 소스의 매핑을 고치면 다른 소스의 다음 실행도 `set_changed`이고 그 소스의 문제를 다시 계산한다. 결과는 같고 비용은 그 실행이 이미 하는 전체 계산 안에 있다.
- 정리 ④의 구간 사이에는 다른 연결이 반쯤 바뀐 줄을 읽을 수 있다. 명령줄은 실행이 끝난 뒤에 읽고, REST는 레코드 문제의 표를 읽지 않는다.

## 결과

- 수집 정의 안내서의 7절(고친 실행에 `problem` 줄이 없다)과 6절("정의를 바꾸면"), [수집의 규모 설계](../ingestion-at-scale.md)의 9단계 줄, 요구사항 REQ-984와 REQ-943을 고쳤다. `ingest init`이 쓰는 안내서 사본(`backend/internal/ingestcheck/guide/ingest-definitions.md`)도 같게 맞췄다.
- 테스트: 정제를 고치면 문제 수 0이고 `problem` 줄이 없음, 다른 레코드에 새 `invalid_value`가 생기면 그 줄만 남고 한 번씩 셈, 읽을 수 없는 줄과 키의 반복은 그대로, 주지 않은 데이터셋의 문제는 다시 계산되고 셈, 값만 붙이는 피드, 정의가 같은 실행과 전체 계산만 하는 실행은 그대로(`TestRckARunWhoseDefinitionsChangedMakesTheProblemsOfTheDefinitionsAgainForEveryRecordAndKeepsTheOnesOfTheSource`), 안전장치의 멈춤(`TestRckARunTheSafeguardStopsLeavesTheProblemsAsTheyWereAndTheRunThatGoesOnMakesThemAgain`), 식별과 정리에서 끊기고 이어받음(`TestRckARunWhoseDefinitionsChangedCutInItsKeysAndInItsCleaningEndsAsTheRunThatWasNot`), 정리 중 버림(`TestRckARunWhoseDefinitionsChangedDiscardedInItsCleaningLeavesTheNextRunToMakeTheProblemsAgain`), 다시 만든 문제를 쓰는 단위가 읽는 행이 레코드에 비례함(`TestRckAUnitThatWritesTheProblemsMadeAgainReadsWhatGoesWithItsRecordsSoTheRunGoesWithTheRecordsAndNotWithTheirSquare`), 안내서 7절의 따라 하기를 명령줄로(`TestRckTheWalkThroughOfTheGuideMendsTheMapAndTheNextRunShowsNoProblemLeft`), Go 쪽의 규칙(`rck_recheck_test.go`).
- 잠긴 테스트의 단언은 바꾸지 않았다.
