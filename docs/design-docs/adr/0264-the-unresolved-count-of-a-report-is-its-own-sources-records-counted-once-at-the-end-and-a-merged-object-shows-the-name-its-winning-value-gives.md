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
  - backend/cmd/praxium/merged_records_pg_test.go
  - backend/internal/pgingest/rpc_wait_test.go
  - backend/cmd/praxium/converge_cases_pg_test.go
touches_protected:
  - docs/design-docs/adr/0242-duplicate-management-candidates-found-by-evidence-merge-and-split-decided-by-people-and-overlap-warnings-in-the-trial.md
updates_docs:
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0242"
    what: 합친 객체의 값을 고르는 순서를 구현이 쓰는 대로(속성 순위, 소스 순위, 소스 id, 나중에 본 값, 남는 쪽) 적고, 객체가 보이는 이름도 이긴 이름 값이다
decision_hash: 8426844cbd4e9615
amended_by:
  - adr: "0265"
    what: 결정 3의 waiting은 이 소스의 줄만 센다. 결정 9(레코드를 남는 객체에 걸기)와 결정 10(읽는 쪽에서 사슬 따라가기)은 범위 다시 계산이 대신한다
  - adr: "0266"
    what: 결정 6의 병합 계획용 값 고르기를 없앤다. 값 순서 하나와 결정의 KG 전체 적용은 남긴다
---
# ADR-0264 실행 보고의 풀리지 않은 수는 이 소스의 레코드를 끝에서 한 번 센 것이고, 합친 객체는 이긴 이름 값을 표시 이름으로 보인다

## 맥락

ADR-0262, ADR-0263의 독립 검증에서 나온 남은 일 세 가지와 릴리스 노트 검증의 관찰 하나, 그리고 이 결정의 독립 검증에서 나온 결함(5, 6)과 시험 중 찾은 결함 하나(7)를 이 결정이 갚는다.

1. **보고의 `identify.unresolved`가 많이 센다.** 다른 소스의 한도 행이 이미 있는 행과 같은 키를 갖고, 같은 실행이 그 부모(프로젝트, 스케줄러)를 만들 때 생긴다. 아무것도 빠지지 않은 실행(변형 b)이 풀리지 않음 1을 보고했고, 하나가 정말로 빠진 실행(변형 a)은 2를 보고했는데 문제 목록의 `context_parent_missing`은 1이었다. 바로 적용한 실행과 확인을 기다렸다가 적용한 실행이 모두 그랬다.
2. **안내서에 적을 것.** 같은 키의 자식이 셋 이상 한꺼번에 부딪칠 때의 후보와, 중복 결정을 담은 제안이 다음 실행을 `definitions_changed`로 멈추는지.
3. **시험.** 문맥이 정확히 셋인 키를 소스의 행부터 KG까지 끝까지 수집하는 시험이 합성 정의로 필요했다.
4. **합친 객체의 표시 이름이 다시 계산하고 나면 바뀐다.** 두 소스가 합쳐진 서버에 다른 이름(srvA1, srvB1)을 주고 srvB1 쪽을 남기도록 병합하면, 병합 직후에는 srvB1이 보이고 다음 실행 뒤에는 srvA1이 보였다(같은 입력의 두 계산이 다른 값을 줬다).

5. **합친 객체가 한 소스만 다시 읽은 실행 뒤에 다른 소스가 준 값을 잃는다.** 서버 둘(src_pa의 srvA1과 src_pb의 srvB1)이 한 관리 주소로 후보가 되어 B를 남기고 합쳤다. 합친 직후 값은 맞다(`srvA1, Acme, SNA-1, uuid-b1, gpu-b1…`). 그 뒤 src_pb의 호스트 이름만 바꿔 src_pb만 돌리면 이름이 srvB1로 바뀌고 제조사와 시리얼 번호가 사라졌다. src_pa를 다시 돌려야 돌아왔다. 남기는 쪽이 A이면 괜찮았다. 고치기 전에 main(f3402ede)에서도 같았다.
6. **합친 객체의 다른 소스 자식(ADR-0263)이, 남는 객체의 소스를 다시 읽은 실행 뒤에 부모를 잃는다.** 5의 시험을 부모의 자식(`Cpu`, 다른 소스)이 있는 서버로 돌리다가 찾았다. 합친 뒤 src_pb만 돌리면 src_pc의 프로세서가 `link_target_missing`으로 고아가 됐고, src_pc를 다시 돌려야 돌아왔다. 이것도 main에서 같았다.
7. **기다리는 수가 같은 레코드를 두 번 센다.** 실행 보고의 `waiting`이 같은 레코드를 한 실행에서 두 번 센다(3건에 5건, 6건). 한계 1로 적었던 부풀림이다. 오래 기다리는 줄이 있는 소스를 전체 수집으로 읽을 때 재현했다.

**원인 1.** 식별의 씨 뿌리기 단계는 계획에 든 모든 소스의 풀리지 않은 레코드를 다시 읽는다(부모를 이 실행이 만들었을 수 있으므로). 그 레코드들이 이 실행의 `Counts.Unresolved`에 더해졌고, 여러 단계가 같은 레코드를 되풀이해 더했다(이름 없는 레코드를 남기는 단계, 완전하지 않은 묶음을 남기는 단계, 묶이지 않은 레코드를 남기는 단계, 객체를 만들지 못한 레코드를 찾는 단계). 그래서 "이 실행이 끝났을 때 남은 수"가 아니라 "이 실행이 지나가며 마주친 횟수"가 됐고, 다른 소스의 레코드(그 문제는 `other_sources`로 센다)도 섞였다.

**원인 5.** 한 실행이 객체의 값을 만들 때 읽는 줄은 객체 번호를 가리키는 식별 참조(`record_ref`의 역할 1)와 식별자 주장(역할 4)을 가진 레코드들이다. 다시 읽지 않은 레코드는 그 참조를 처음 찾은 객체에 그대로 둔다. 병합은 흡수된 객체를 폐기하므로(`retired_seq`) 그 객체를 가리키던 레코드(남는 쪽 소스가 다시 읽지 않은 레코드)가 남는 객체의 입력에서 빠졌다. 합친 직후의 값은 병합 계획이 두 객체의 값으로 계산해서 맞았다.

**원인 6.** 문맥의 끝(자식이 부모에게 거는 링크)의 `lookup_hash`는 자식을 식별할 때 찾은 부모의 객체 번호를 담는다. 다시 읽기만 하는 자식(다른 소스의 실행이 부모를 다시 계산해서 읽은 레코드)은 그 번호를 그대로 쓴다. 번호는 흡수된 부모의 것이므로 링크가 폐기된 객체에서 끝나 만들어지지 않았다. 키로 찾는 링크의 끝은 이미 합쳐진 사슬의 끝을 따라가는데(ADR-0255 결정 3) 문맥의 끝은 아니었다.

**원인 7.** 식별의 씨 뿌리기는 기다리는 줄을 다시 읽지 않고 그 수를 센다(`countDormant`). 그런데 전체 수집은 객체가 없는 레코드를 바뀐 것으로 다시 받으므로(`decide`) 그 레코드는 이 실행의 레코드가 되어 계산이 한 번 더 기다리는 줄로 센다. 같은 줄이 두 번 들어갔다.

**원인 4.** 합치는 계획(`duplicates.mergedObject`)은 값을 이긴 쪽으로 고르는데 객체의 이름은 남는 쪽의 이름을 그대로 썼다. 다시 계산(`ingest.choose`)은 이긴 `name` 값으로 객체 이름을 정한다.

## 결정

1. **`unresolved`는 실행이 끝났을 때 이 소스의 레코드 중 식별이 풀리지 않은 수다.** 끝에서 한 번 센다(`identifyRun.finish`). `{ref}`의 `unresolved` 상태인 식별 행을 `{rec}`와 합쳐 이 실행의 소스 번호로 거른다. 씨 뿌리기가 다시 읽은 다른 소스의 레코드, 중간에 풀린 레코드, 여러 번 돌며 마주친 레코드는 세지 않는다. 증분으로 올리던 곳은 모두 없앴다. 다른 소스의 같은 문제는 이미 `other_sources`로 센다.
2. **같음의 식(경우별).** 이 소스의 줄이 객체 없이 남는 이유는 부모가 없는 것(`context_parent_missing`), 이름이 없는 것(`missing_name`), 객체를 하나로 가르지 못한 것(`identity_conflict`의 "no object could be told"), 묶음이 다 모이지 않아 남긴 것(`identify.unsettled`)이다. 이 줄들은 모두 `unresolved`에 한 번씩 든다(`identity_conflict`는 객체를 가르지 못한 줄만 든다). 보고의 다른 곳에는 이렇게 나타난다.
   - **부모를 만들 수 있는 소스가 모두 수집된 KG:** `unresolved` = 이 소스의 `problems` 가운데 위 코드의 건수(`unsettled`는 문제 없이 `identify.unsettled`로만). 줄 하나는 문제 하나다.
   - **부모를 만들 수 있는데 아직 수집하지 않은 소스가 있을 때:** 그 부모가 없어서 남은 줄은 문제가 아니라 기다림이다(ADR-0205). 그 줄은 `problems`에서 빠지고 `waiting`의 `context_parent_missing`에 든다. 그래서 `unresolved` = `problems`의 `context_parent_missing`(이 소스) + 이 실행이 읽은 이 소스의 줄 가운데 기다림으로 간 것의 수. 예: 부모가 없는 줄 둘이 모두 아직 수집하지 않은 소스를 기다리면 `unresolved` 2, `problems` 0, `waiting` 2.
   - **`waiting`은 이 소스보다 클 수 있다(결정 3).** `waiting`의 `context_parent_missing`은 이 소스의 줄에 이 실행이 읽지 않고 센 다른 소스의 줄이 더해진 수라서 `unresolved`(이 소스의 줄만)보다 클 수 있다. 예: 한 소스의 줄 하나와 다른 소스의 줄 하나가 같은 소스를 기다리면 앞 소스의 실행은 `unresolved` 1, `waiting` 2.
   - 바로 적용한 실행과 확인을 기다렸다가 적용한 실행, 이 실행이 부모를 같이 만든 경우, 여러 번 도는 경우 모두 같다. 시험이 식을 지킨다(`TestRpcTheUnresolvedOfAReportAreTheRecordsOfItsOwnSourceThatHaveNoObjectWhenItEnds`와 `rpc_wait_test.go`의 두 시험).
3. **`waiting`은 KG 전체에서 기다리는 줄을 센다. 같은 줄은 한 번만 센다.** 설계는 그대로다(ADR-0205, ADR-0218): 실행이 읽은 줄은 계산이 기다림으로 옮기며 세고, 기다리는 소스를 이 실행이 풀 수 없어 다시 읽지 않은 줄(다른 소스의 줄 포함)은 씨 뿌리기가 센다. 고친 것은 둘이 겹치는 줄이다. 전체 수집은 객체가 없는 레코드를 다시 받으므로(`decide`) 그 레코드는 이 실행이 읽은 줄이고, 씨 뿌리기는 이 실행의 레코드(`calc_record`)에 이미 있는 줄을 세지 않는다(`countDormant`). 고치기 전에는 3건에 5건(그 다음 실행은 6건)을 보고했다(빨갛게 확인, `TestRpcALineThatWaitsForAParentIsCountedOnceAsUnresolvedAndAsWaitingAndNotAsAProblem`). `waiting`을 보는 도구는 값이 줄어든다(같은 줄을 두 번 세던 것이 한 번이 된다).
4. **중복 결정은 `definitions_changed`를 부르지 않는다. 의도한 대로다.** `identity_exceptions`는 소스의 정의 세트 해시에 들어가지 않는다(ADR-0242 결정 3). 합치기와 분리 뒤에 다음 실행은 멈추지 않는다. 멈춘 것으로 보이는 것은 (가) 같은 타입을 쓰는 둘째 소스를 처음 수집한 뒤 첫 소스의 다음 실행이 한 번 멈추는 것(ADR-0235 결정 4)이거나 (나) 결정과 같은 제안에 정의 변경이 들어 있는 경우다. 설계는 바꾸지 않고 안내서에 적고 시험으로 잠근다(`TestDdgADecisionAboutTwoObjectsDoesNotStopTheNextRunsAsAChangeOfDefinitionsDoes`).
5. **같은 키의 자식이 셋 이상이면 후보는 쌍이고 병합마다 하나다.** N개면 N-1쌍이고 사람이 한 쌍씩 합친다. 한꺼번에 합치지 않는 것은 ADR-0263의 결정(조용히 합치지 않는다)이 이유다. 안내서에 적고 시험으로 잠근다(`TestCmvThreeChildrenOfOneKeyUnderThreeMergedServersAreRaisedAsTwoPairs`).
6. **합친 객체의 값은 다시 계산과 같은 순서 하나로 정한다.** 순서는 `graph.OrderValues` 하나다(속성 순위, 소스 순위와 소스 id, 같은 소스에서는 나중에 연 레코드, 피드, 데이터셋, 키, 칸). 다시 계산(`ingest.valueOrder`)과 병합 계획(`duplicates.MergeJob`)이 둘 다 이 함수를 부른다. ADR-0242 결정 4는 "순위가 같으면 나중에 수집한 값"이라 적었으나 구현은 소스 id를 먼저 본다(소스 id는 정의의 값이라 같은 입력이면 늘 같다). 이 결정이 구현대로 바로잡는다.
   - **레코드를 읽을 수 있으면 병합이 다시 계산의 계산기(`ObjectComputer`, 분리가 쓰는 `ValueComputer`)에게 값을 묻는다.** 살아남는 객체와 흡수된 객체와 그 아래로 합쳐진 객체들의 레코드를 모두 한 묶음으로 주고, 두 객체가 모두 값을 가진 속성은 계산기가 준 값을 쓴다. 그래서 병합 직후와 다음 실행이 같은 입력에서 같은 값을 고른다.
   - **레코드를 읽을 수 없으면(계산기가 없거나 만들지 못함)** 두 객체가 말하는 것(속성 순위, 소스 순위, 소스 id, 레코드 참조)으로 같은 함수에 묻는다. 이때는 레코드를 연 순서를 모르므로(모르는 칸은 두 값 모두 0) 레코드 참조의 바이트 순서가 정한다. 옛 규칙은 두 객체가 마지막으로 계산된 시각을 보고 같으면 남는 쪽을 골랐다. 그 때문에 남는 객체를 어느 쪽으로 고르느냐에 따라 값이 달랐다.
   - **같은 소스의 두 객체가 병합에 이르는가: 이른다.** 후보를 찾는 검사(`duplicates.Scanner`)는 소스로 거르지 않는다. 한 소스가 키 둘로 준 같은 첫째 소켓의 프로세서 둘은 부모 서버가 병합되면 후보(`same_key_under_merged_parents`)가 되고, 사람이 `same`으로 결정하면 병합된다. 실제 서버로 재현했고 옛 규칙에서는 남는 객체를 어느 쪽으로 고르느냐에 따라 합친 객체의 이름이 `c-1`과 `u-1`로 갈렸다(고치기 전에 빨갛게 확인, `TestMnmTwoObjectsOfOneSourceKeepTheSameValueWhicheverStaysAndAfterARun`). 같은 식별 키를 가진 두 레코드는 수집이 한 객체로 묶고 소스의 `duplicate` 문제로만 남으므로 병합에 오지 않는다.
7. **합친 객체의 표시 이름은 이긴 `name` 값이다.** 이름 값이 글이 아니거나 비면 남는 객체의 이름을 쓴다. 남는 객체로 어느 쪽을 골랐든 같다(`TestTheNameOfAMergedObjectIsTheWinningValueOfItsNameWhicheverObjectStays`, `TestMnmTheNameOfAMergedServerIsTheSameAfterTheMergeAndAfterEveryRun`).
8. **문맥이 셋인 키의 수집을 끝까지 시험한다.** 표준 모델에는 문맥이 셋인 키가 없으므로(가장 큰 것이 둘) 합성 링크 타입 `SCOPED_TO`를 더한 모델을 컴파일과 적용기에 준다(`TestRpcAKeyOfThreeContextsIsIngestedFromTheRowsToTheKG`). 서버의 저장소는 표준 모델만 알아서 그래프 해시의 타입별 합계 검사는 이 시험에서 하지 않는다. 실제 서버(HTTP)로는 표준 모델의 키만 시험할 수 있다.

9. **합치기는 흡수된 객체에 걸린 레코드를 남는 객체에 건다(쓰기 쪽).** 병합 때 흡수된 객체를 가리키는 식별 참조(역할 1)와 그 레코드의 식별자 주장(역할 4)의 `target_no`를 합친 사슬의 끝(남는 객체의 마지막 합쳐진 상태)으로 바꾼다. 병합이 쓰는 같은 트랜잭션 안이다(`pgduplicates/rebind.go`의 `rebindRecords`, `Merged`가 부른다). 그러면 병합 계획이 값을 계산하는 레코드 묶음과 이후 실행이 읽는 레코드 묶음이 같은 집합이고, 결정 6의 "병합 직후와 이후가 같다"가 모든 실행에서 선다. ADR-0263의 `Recontext`와 같은 원칙이다(읽는 쪽에 별칭을 두지 않는다).
   - **분리는 되돌릴 일이 없다.** 분리는 합쳐진 객체들을 가리키는 모든 참조를 풀리지 않음으로 표시하고(`markRecords`) 다음 실행이 그 레코드를 키 색인으로 다시 읽어 제 객체에 묶는다. 분리가 값을 계산할 때는 참조를 사슬 아래의 객체들(`under`)로 묶어 읽으므로 레코드가 남는 객체를 가리켜도 같다. 그래서 병합 기록에 옮긴 참조를 따로 적지 않는다(`dup_merge.rebound`는 했는지의 표시일 뿐이다).
   - **이전 릴리스에서 합친 KG는 시작할 때 한 번 바로잡는다.** 마이그레이션 0039가 `dup_merge.rebound`(널은 아직, 참은 함)를 더한다. Reconciler의 `mend`가 ADR-0263의 `Recontext`와 같은 길로 `Rebind`를 한 번 부르고(감사 `identity_merge_records_followed`, 시작 로그 `references_given_to_survivors`) 표시를 켠다. 한 번 한 병합과 분리된 병합은 건드리지 않는다.
   - **다른 길을 쓰지 않은 이유.** 다시 계산이 흡수된 객체를 사슬로 따라가 읽으면 모든 실행의 입력 SQL에 읽는 쪽 별칭이 들어가고(`target_no = ANY(사슬)`) 부분 색인 `record_ref_target`의 이점이 없어진다. 쓰기는 병합마다 한 번이다.
   - 시험: `cmd/praxium/merged_records_pg_test.go`(고치기 전에 빨갛게 확인): 남는 쪽 A와 B, 바뀌는 소스 A와 B, 이름 칸과 다른 칸(`TestMrbARunOfOneSourceKeepsWhatTheOtherSourceGaveToAMergedObject`), 사슬로 합친 셋(`...AChainOfMerges...`), 분리 뒤 한 소스씩 읽기(`...ASplitAfterARunOfOneSource...`), 이전 릴리스 병합의 바로잡기(`...AMergeOfAnEarlierRelease...`, 참조를 되돌리고 표시를 지운 상태로 시작하고 바로잡기를 빼면 빨갛게 된다).
10. **문맥의 끝은 합쳐진 부모의 사슬 끝을 따라간다(읽는 쪽).** 다시 읽기만 하는 자식의 문맥 링크 끝은 레코드가 가진 부모 번호가 폐기되어 다른 객체에 합쳐졌으면 합쳐진 사슬의 끝에 건다(`recompute_links_ctx.go`의 `rclCtxLive`, 끝의 SQL `rclEndsSQL`). 키로 찾는 끝이 이미 하는 일(ADR-0255 결정 3)과 같다. 결정 9처럼 쓰기로 고치지 않은 이유: 자식의 문맥 링크 참조의 `lookup_hash`에 부모 번호를 새겨 고치면 분리 때 되돌릴 부모와 자식을 기록해야 하고, 이미 있는 끝의 읽기(키로 찾는 끝)와 맞출 수 있다. 분리되어 부모가 되살아나면 그 번호가 그대로 살아 있는 객체라 아무것도 따라가지 않는다. 시험: `TestMrbTheChildrenOfAMergedServerAndTheRecordsOfItsSourcesStayOnTheSurvivor`(고치기 전에 빨갛게 확인).
11. **중복 결정은 서버의 모든 KG에 적용된다. 의도한 대로다.** 결정은 KG가 아니라 서버의 정의(`identity_exceptions`)에 적힌다(ADR-0242 결정 3). 적용 작업(`dupapply`)은 KG마다 정의의 머리와 병합 기록을 맞춘다(ADR-0242 결정 4, "KG마다"). 객체 ID는 키의 내용으로 정해지므로 같은 서버에서 같은 키로 만든 객체는 KG가 달라도 같은 ID이고, 시험 KG에서 낸 결정은 그 쌍이 있는 다른 KG(주 KG)에도 적용된다. 설계는 바꾸지 않고 안내서에 적는다.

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
| 합친 객체에 걸린 레코드를 남는 객체에 걸기, 이전 릴리스 병합의 바로잡기 | `pgduplicates/rebind.go`(`rebindRecords`, `Rebind`), `pgduplicates/ledger.go`의 `Merged`, `duplicates/recontext.go`의 `mend`, 마이그레이션 `0039_dup_merge_rebound.sql` | `cmd/praxium/merged_records_pg_test.go` |
| 합쳐진 부모의 사슬 끝으로 가는 문맥 링크의 끝 | `pgingest/recompute_links_ctx.go`의 `rclCtxLive`, `recompute_links_sql.go`의 `rclEndsSQL` | `cmd/praxium/merged_records_pg_test.go` |
| 기다리는 수와 풀리지 않은 수의 식 | `pgingest/identify_load.go`의 `countDormant` | `pgingest/rpc_wait_test.go` |
| 문맥 셋의 키 수집 | `ingest.CompileScale`와 식별(바꾸지 않음) | `pgingest/rpc_ctx3_test.go` |

## 결과

- 보고의 `unresolved`가 끝난 상태를 말한다. 숫자의 뜻이 바뀌므로 이 보고를 읽는 도구는 `other_sources`와 함께 본다. API의 모양은 그대로다.
- `waiting`은 같은 줄을 한 번만 센다. 보고서를 읽던 도구는 값이 줄 수 있다.
- 마이그레이션 0039는 `dup_merge`에 열 하나를 더한다(널 허용, 기본값 없음). 새 서버는 시작할 때 이전 병합마다 한 번 레코드를 바로잡는다(KG의 쓰기 임대를 잡고 기다리는 실행이 있으면 다음 순회로 미룬다).
- **한계.** 결정 10은 문맥 링크의 끝만 읽는 쪽에서 따라간다. 다시 읽기만 하는 자식의 문맥 링크 참조(`lookup_hash`)의 부모 번호는 흡수된 객체의 것으로 남는다(분리 때 되돌릴 것이 없다는 장점이 있다).
