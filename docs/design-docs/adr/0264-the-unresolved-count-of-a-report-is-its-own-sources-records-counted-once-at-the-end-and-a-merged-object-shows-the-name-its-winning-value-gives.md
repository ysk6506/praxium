---
title: ADR-0264 실행 보고의 풀리지 않은 수는 이 소스의 레코드를 끝에서 한 번 센 것이고, 합친 객체는 이긴 이름 값을 표시 이름으로 보인다
kind: decision
status: active
enforced_by:
  - backend/internal/pgingest/rpc_report_test.go
  - backend/internal/pgingest/rpc_ctx3_test.go
  - backend/internal/pgduplicates/ctxmove_test.go
  - backend/internal/duplicates/mergename_test.go
  - backend/internal/duplicates/mergepick_test.go
  - backend/internal/graph/valueorder_test.go
  - backend/cmd/praxium/merged_name_pg_test.go
  - backend/cmd/praxium/merged_parent_pg_test.go
  - backend/cmd/praxium/dupdecision_guard_pg_test.go
touches_protected:
  - docs/design-docs/adr/0242-duplicate-management-candidates-found-by-evidence-merge-and-split-decided-by-people-and-overlap-warnings-in-the-trial.md
updates_docs:
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0242"
    what: 합친 객체의 값을 고르는 순서를 구현이 쓰는 대로(속성 순위, 소스 순위, 소스 id, 나중에 본 값, 남는 쪽) 적고, 객체가 보이는 이름도 이긴 이름 값이다
decision_hash: d4ec16c3c563dce7
---
# ADR-0264 실행 보고의 풀리지 않은 수는 이 소스의 레코드를 끝에서 한 번 센 것이고, 합친 객체는 이긴 이름 값을 표시 이름으로 보인다

## 맥락

ADR-0262, ADR-0263의 독립 검증에서 나온 남은 일 세 가지와 릴리스 노트 검증의 관찰 하나를 이 결정이 갚는다.

1. **보고의 `identify.unresolved`가 많이 센다.** 다른 소스의 한도 행이 이미 있는 행과 같은 키를 갖고, 같은 실행이 그 부모(프로젝트, 스케줄러)를 만들 때 생긴다. 아무것도 빠지지 않은 실행(변형 b)이 풀리지 않음 1을 보고했고, 하나가 정말로 빠진 실행(변형 a)은 2를 보고했는데 문제 목록의 `context_parent_missing`은 1이었다. 바로 적용한 실행과 확인을 기다렸다가 적용한 실행이 모두 그랬다.
2. **안내서에 적을 것.** 같은 키의 자식이 셋 이상 한꺼번에 부딪칠 때의 후보와, 중복 결정을 담은 제안이 다음 실행을 `definitions_changed`로 멈추는지.
3. **시험.** 문맥이 정확히 셋인 키를 소스의 행부터 KG까지 끝까지 수집하는 시험이 합성 정의로 필요했다.
4. **합친 객체의 표시 이름이 다시 계산하고 나면 바뀐다.** 두 소스가 합쳐진 서버에 다른 이름(srvA1, srvB1)을 주고 srvB1 쪽을 남기도록 병합하면, 병합 직후에는 srvB1이 보이고 다음 실행 뒤에는 srvA1이 보였다(같은 입력의 두 계산이 다른 값을 줬다).

**원인 1.** 식별의 씨 뿌리기 단계는 계획에 든 모든 소스의 풀리지 않은 레코드를 다시 읽는다(부모를 이 실행이 만들었을 수 있으므로). 그 레코드들이 이 실행의 `Counts.Unresolved`에 더해졌고, 여러 단계가 같은 레코드를 되풀이해 더했다(이름 없는 레코드를 남기는 단계, 완전하지 않은 묶음을 남기는 단계, 묶이지 않은 레코드를 남기는 단계, 객체를 만들지 못한 레코드를 찾는 단계). 그래서 "이 실행이 끝났을 때 남은 수"가 아니라 "이 실행이 지나가며 마주친 횟수"가 됐고, 다른 소스의 레코드(그 문제는 `other_sources`로 센다)도 섞였다.

**원인 4.** 합치는 계획(`duplicates.mergedObject`)은 값을 이긴 쪽으로 고르는데 객체의 이름은 남는 쪽의 이름을 그대로 썼다. 다시 계산(`ingest.choose`)은 이긴 `name` 값으로 객체 이름을 정한다.

## 결정

1. **`unresolved`는 실행이 끝났을 때 이 소스의 레코드 중 식별이 풀리지 않은 수다.** 끝에서 한 번 센다(`identifyRun.finish`). `{ref}`의 `unresolved` 상태인 식별 행을 `{rec}`와 합쳐 이 실행의 소스 번호로 거른다. 씨 뿌리기가 다시 읽은 다른 소스의 레코드, 중간에 풀린 레코드, 여러 번 돌며 마주친 레코드는 세지 않는다. 증분으로 올리던 곳은 모두 없앴다. 다른 소스의 같은 문제는 이미 `other_sources`로 센다.
2. **같음의 식.** `report.identify.unresolved` = 이 실행의 `problems`의 `context_parent_missing` 건수 = 끝난 뒤 KG에 이 소스가 가진 풀리지 않은 식별 행의 수. 바로 적용한 실행과 확인을 기다렸다가 적용한 실행, 이 실행이 부모를 같이 만든 경우, 여러 번 도는 경우 모두 같다. 시험이 식을 지킨다(`TestRpcTheUnresolvedOfAReportAreTheRecordsOfItsOwnSourceThatHaveNoObjectWhenItEnds`).
3. **`waiting`은 그대로 둔다.** 기다리는 수는 KG 전체에서 기다리는 행을 소스별로 세는 것이 설계다(ADR-0205, ADR-0218). 같은 입력으로 부풀어 오르는 것을 재현하지 못했고(기존 `mpr` 쌍둥이 시험이 이미 확인한다) 고치지 않았다.
4. **중복 결정은 `definitions_changed`를 부르지 않는다. 의도한 대로다.** `identity_exceptions`는 소스의 정의 세트 해시에 들어가지 않는다(ADR-0242 결정 3). 합치기와 분리 뒤에 다음 실행은 멈추지 않는다. 멈춘 것으로 보이는 것은 (가) 같은 타입을 쓰는 둘째 소스를 처음 수집한 뒤 첫 소스의 다음 실행이 한 번 멈추는 것(ADR-0235 결정 4)이거나 (나) 결정과 같은 제안에 정의 변경이 들어 있는 경우다. 설계는 바꾸지 않고 안내서에 적고 시험으로 잠근다(`TestDdgADecisionAboutTwoObjectsDoesNotStopTheNextRunsAsAChangeOfDefinitionsDoes`).
5. **같은 키의 자식이 셋 이상이면 후보는 쌍이고 병합마다 하나다.** N개면 N-1쌍이고 사람이 한 쌍씩 합친다. 한꺼번에 합치지 않는 것은 ADR-0263의 결정(조용히 합치지 않는다)이 이유다. 안내서에 적고 시험으로 잠근다(`TestCmvThreeChildrenOfOneKeyUnderThreeMergedServersAreRaisedAsTwoPairs`).
6. **합친 객체의 값은 다시 계산과 같은 순서 하나로 정한다.** 순서는 `graph.OrderValues` 하나다(속성 순위, 소스 순위와 소스 id, 같은 소스에서는 나중에 연 레코드, 피드, 데이터셋, 키, 칸). 다시 계산(`ingest.valueOrder`)과 병합 계획(`duplicates.MergeJob`)이 둘 다 이 함수를 부른다. ADR-0242 결정 4는 "순위가 같으면 나중에 수집한 값"이라 적었으나 구현은 소스 id를 먼저 본다(소스 id는 정의의 값이라 같은 입력이면 늘 같다). 이 결정이 구현대로 바로잡는다.
   - **레코드를 읽을 수 있으면 병합이 다시 계산의 계산기(`ObjectComputer`, 분리가 쓰는 `ValueComputer`)에게 값을 묻는다.** 살아남는 객체와 흡수된 객체와 그 아래로 합쳐진 객체들의 레코드를 모두 한 묶음으로 주고, 두 객체가 모두 값을 가진 속성은 계산기가 준 값을 쓴다. 그래서 병합 직후와 다음 실행이 같은 입력에서 같은 값을 고른다.
   - **레코드를 읽을 수 없으면(계산기가 없거나 만들지 못함)** 두 객체가 말하는 것(속성 순위, 소스 순위, 소스 id, 레코드 참조)으로 같은 함수에 묻는다. 이때는 레코드를 연 순서를 모르므로(모르는 칸은 두 값 모두 0) 레코드 참조의 바이트 순서가 정한다. 옛 규칙은 두 객체가 마지막으로 계산된 시각을 보고 같으면 남는 쪽을 골랐다. 그 때문에 남는 객체를 어느 쪽으로 고르느냐에 따라 값이 달랐다.
   - **같은 소스의 두 객체가 병합에 이르는가: 이른다.** 후보를 찾는 검사(`duplicates.Scanner`)는 소스로 거르지 않는다. 한 소스가 키 둘로 준 같은 첫째 소켓의 프로세서 둘은 부모 서버가 병합되면 후보(`same_key_under_merged_parents`)가 되고, 사람이 `same`으로 결정하면 병합된다. 실제 서버로 재현했고 옛 규칙에서는 남는 객체를 어느 쪽으로 고르느냐에 따라 합친 객체의 이름이 `c-1`과 `u-1`로 갈렸다(고치기 전에 빨갛게 확인, `TestMnmTwoObjectsOfOneSourceKeepTheSameValueWhicheverStaysAndAfterARun`). 같은 식별 키를 가진 두 레코드는 수집이 한 객체로 묶고 소스의 `duplicate` 문제로만 남으므로 병합에 오지 않는다.
7. **합친 객체의 표시 이름은 이긴 `name` 값이다.** 이름 값이 글이 아니거나 비면 남는 객체의 이름을 쓴다. 남는 객체로 어느 쪽을 골랐든 같다(`TestTheNameOfAMergedObjectIsTheWinningValueOfItsNameWhicheverObjectStays`, `TestMnmTheNameOfAMergedServerIsTheSameAfterTheMergeAndAfterEveryRun`).
8. **문맥이 셋인 키의 수집을 끝까지 시험한다.** 표준 모델에는 문맥이 셋인 키가 없으므로(가장 큰 것이 둘) 합성 링크 타입 `SCOPED_TO`를 더한 모델을 컴파일과 적용기에 준다(`TestRpcAKeyOfThreeContextsIsIngestedFromTheRowsToTheKG`). 서버의 저장소는 표준 모델만 알아서 그래프 해시의 타입별 합계 검사는 이 시험에서 하지 않는다. 실제 서버(HTTP)로는 표준 모델의 키만 시험할 수 있다.

## 이유

- 보고의 수가 문제 목록과 같아야 사람이 두 곳을 맞춰 볼 수 있다. 증분으로 센 수는 실행의 경로(단계의 수, 다시 읽은 범위)에 기대고, 끝에서 센 수는 끝난 상태에만 기댄다.
- 같은 입력으로 계산하면 병합 직후와 이후가 같아야 한다. 이름이 그렇지 않았던 것이 결함이다.

## 대안과 기각 사유

- **씨 뿌리기가 다른 소스의 레코드를 읽지 않게 한다.** 부모를 이 실행이 만들면 다른 소스의 자식이 이 실행에서 풀릴 수 있어야 한다. 기각.
- **증분으로 센 수에서 다른 소스의 몫을 빼다.** 단계마다 소스를 알아야 하고 중복도 남는다. 끝에서 한 번 세는 것이 단순하다. 기각.
- **`definitions_changed`가 중복 결정을 정의 세트에 넣는다.** 결정은 KG가 가진 상태이고 정의가 아니다. 사람이 결정을 내릴 때마다 모든 소스가 승인을 요구하게 된다. 기각.

## 들어가는 길 (진입점)

| 일 | 어디서 | 시험 |
|---|---|---|
| 풀리지 않은 수(바로 적용, 확인 뒤 적용) | `pgingest/identify_end.go`의 `finish` | `pgingest/rpc_report_test.go` |
| 병합 계획의 표시 이름(자동 적용, 제안의 병합) | `duplicates/mergeplan.go`의 `shownName` | `duplicates/mergename_test.go`, `cmd/praxium/merged_name_pg_test.go` |
| 값을 고르는 순서(다시 계산과 병합) | `graph/valueorder.go`의 `OrderValues`, `ingest/recompute_decide.go`의 `valueOrder`, `duplicates/mergeplan.go`의 `choose`와 `pick`, 값 계산기를 주는 `duplicates/apply_task.go`의 `applyMerge` | `graph/valueorder_test.go`, `duplicates/mergepick_test.go`, `ingest/cfv_decide_test.go` |
| 중복 결정과 `definitions_changed` | `ingest/guard.go`, `pgingest/marks.go`(바꾸지 않음) | `cmd/praxium/dupdecision_guard_pg_test.go` |
| 문맥 셋의 키 수집 | `ingest.CompileScale`와 식별(바꾸지 않음) | `pgingest/rpc_ctx3_test.go` |

## 결과

- 보고의 `unresolved`가 끝난 상태를 말한다. 숫자의 뜻이 바뀌므로 이 보고를 읽는 도구는 `other_sources`와 함께 본다. API의 모양은 그대로다.
- **한계 1.** 기다리는 수의 부풀림은 재현하지 못했다. 재현되면 이 결정의 식과 같은 방식으로 끝에서 센다.
