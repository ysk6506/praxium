---
title: ADR-0154 소스 사이에서 무엇이 정했는지 보이기 — 진 값의 문장, 실행 보고의 수, 순위 동점 알림, 레코드 문제의 REST, 실행마다 남기는 안전장치의 이유
kind: decision
status: active
enforced_by:
  - TLOCK001
  - API041
  - backend/internal/ingest/cfv_decide_test.go
  - backend/internal/pgingestrun/cfv_problems_test.go
  - backend/internal/pgingestrun/cfv_guard_test.go
  - backend/internal/httpapi/cfv_problems_test.go
  - backend/internal/ingestsvc/cfv_service_test.go
  - backend/cmd/praxium/cfv_import_test.go
  - backend/cmd/praxium/cfv_mask_test.go
  - backend/internal/pgingestrun/cfv_resume_test.go
  - backend/internal/ingestpgcheck/ipr_rank_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-web-cli-release.md
  - docs/design-docs/adr/0129-runner-of-the-new-ingestion-flow-ends-leases-and-the-run-report.md
  - docs/design-docs/adr/0130-safeguards-source-marks-computation-of-everything-and-the-discard.md
  - docs/design-docs/adr/0135-rest-routes-of-the-runs-of-sources-the-contract-and-the-problem-codes.md
  - docs/design-docs/adr/0148-precedence-of-sources-in-one-kg.md
amends_tests:
  - apps/web/src/data/runReport.test.ts::=report
  - go:backend/internal/httpapi::TestEveryAnswerFitsTheContract
  - go:backend/internal/httpapi::TestProblemsKeepTheirShapeAndCatalogue
  - go:backend/internal/httpapi::TestEveryOperationAsksForTheRoleItDeclares
  - go:backend/internal/httpapi::TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer
  - go:backend/internal/ingest::TestFlwTheReportOfARunHasTheFieldsOfTheDesignAndCountsTheStepsOfTheRun
  - go:backend/internal/pgingest::TestFlwARunCutOffInEachStepOfItsComputingIsTakenOverAndEndsWithTheKGAndTheReportOfARunThatWasNot
  - go:backend/internal/pgingest::TestFlwARunCutOffBeforeItsApplyBetweenItsChunksAndInItsCleaningIsTakenOverAndEndsWithTheKGAndTheReportOfARunThatWasNot
  - go:backend/internal/pgingest::TestGrdTheServiceStopsAFirstApplyAndTheRunChangesNothingPermanentAndTheSameInputAcceptedEndsAsARunWithNoGuard
test_change_reason: ADR-0148 결정 10이 실행 보고에 두 소스 이상이 준 속성의 수와 소스 id로 정한 수를 더하고 레코드 문제를 읽는 REST 경로 하나를 더하게 했다. 보고의 필드를 고정한 테스트와 얼린 보고(소스 하나라 두 수는 0)는 필드 둘을 더해 기대가 늘었고, 계약의 모든 연산을 도는 적합성 테스트의 샘플 표는 새 경로의 샘플 한 줄을 더해 덮는 경로가 하나 늘었다. 웹의 보고 샘플은 계약의 새 필수 필드 둘을 더했다. 단언은 줄지 않았다.
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-web-cli-release.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0129"
    what: 결정 11의 실행 보고 필드(recompute에 multi_source_attributes와 decided_by_source_id를 더한다)
  - adr: "0130"
    what: 결정 4의 기록(멈추지 않은 실행도 찾은 이유를 counts.guard에 멈춤 여부와 함께 남긴다)
  - adr: "0135"
    what: 결정의 경로 목록과 실행의 응답(레코드 문제의 경로와 실행 응답의 guard를 더한다)
  - adr: "0148"
    what: 결정 10의 문장과 목록(같은 소스 안의 판정을 둘로 가르고 경로의 이름과 커서를 정한다)
decision_hash: 88f772e61c632121
amended_by:
  - adr: "0157"
    what: 알려진 한계의 PostgreSQL 소스 시크릿 가리기를 푼다(읽은 행에서 비밀번호를 가린다)
---
# ADR-0154 소스 사이에서 무엇이 정했는지 보이기

## 맥락

[ADR-0148](0148-precedence-of-sources-in-one-kg.md)은 한 KG에 소스가 여럿일 때의 순위 규칙을 정했고 구현을 다섯 변경(7-1~7-5)으로 나눴다. 이 결정은 셋째(7-3)를 구현하면서 정한 것을 적는다: 진 값의 `source_conflict` 문장이 무엇이 정했는지 말하는 방법, 실행 보고의 두 수, 정의를 넣을 때의 알림, 레코드 문제를 읽는 REST 경로(ADR-0148 결정 10이 "이름은 구현하는 변경이 정한다"고 남긴 것), 끝에서 끝까지 사례. 설계 책임자가 두 가지를 더했다. 안전장치의 이유를 REST가 준다(지금은 `counts.guard`가 응답에 없어 웹만 쓰는 사람은 왜 멈췄는지 모른다). 그리고 멈추지 않은 실행의 이유도 남기고 보인다(지금은 멈춘 실행만 이유를 남기고, 명령줄은 `definitions_changed`나 `computation_rules_changed`로 전체를 계산하고도 말하지 않는다). 무엇이 이기는지는 바꾸지 않는다. 계산 규칙의 번호(`ingest.ComputationRules`)도 올리지 않는다. 같은 링크의 순서(7-2), `:1` 끝의 경쟁(7-4), 실행 화면(7-5)은 이 변경의 범위가 아니다.

## 결정

1. **진 값의 문장은 끝에 무엇이 정했는지 말한다.** 앞부분(속성, 객체, 두 값, 피드, 이긴 레코드의 데이터셋과 키)은 그대로이고 `; decided by …`를 붙인다. 판정은 이긴 값과 진 값이 값의 순서에서 처음 갈린 단계다. 순서와 판정이 어긋나지 않도록 `ingest`의 `valueOrder` 한 함수가 (갈린 단계, 앞인가)를 돌려주고 `valueBefore`와 판정(`decidedBy`)이 둘 다 이것을 읽는다. 문장은 다섯이다.

   | 갈린 단계 | 문장의 끝 |
   |---|---|
   | 속성의 `rank` | `decided by the rank of the attribute (-1 before 0)` |
   | 소스의 자리, `rank`가 다름 | `decided by the rank of the source (src_a of rank 1 before src_b of rank 2)` |
   | 소스의 자리, `rank`가 같음 | `decided by the ids of the sources, whose ranks are the same (0): src_a before src_b; give the sources ranks to decide it` |
   | 같은 소스, `opened_seq` | `decided by the later record of the same source src_a` |
   | 같은 소스, 같은 때 열림(피드, 데이터셋, 키, 컬럼) | `decided by the order of the feeds, datasets and keys of the same source src_a (both records were opened at once)` |

   ADR-0148 결정 10은 넷(같은 소스의 나중 레코드)을 적었다. 한 실행에서 함께 열린 같은 소스의 두 레코드는 `opened_seq`가 같아 "나중"이 아니므로 다섯째 문장으로 갈랐다. 문장에 드는 것은 정의의 순위와 소스 id뿐이고 소스의 값은 지금처럼 두 값과 키다. 시크릿 가리기(REQ-744)는 수신 때 행에 적용되므로 그대로 적용된다.
2. **실행 보고의 두 수.** `recompute`에 `multi_source_attributes`(이번에 계산한 객체에서 두 소스 이상이 값을 준 속성의 수. 값이 같아도 든다)와 `decided_by_source_id`(그 가운데 소스 사이의 판정이 소스 id였던 수)를 더한다. 소스 사이의 판정은 이긴 값과 "다른 소스의 첫 값"(이긴 소스가 없다면 이길 값)이 갈린 단계다. 속성의 순위가 정했으면 소스 id로 센 것이 아니다. 페이지마다 Go가 세고(`RecomputedPage`) 저장소가 페이지를 넣는 트랜잭션에서 더하므로(`RecomputeCounts.MultiSource`, `BySourceID`) 페이지를 두 번 넣지 않는 규칙(ADR-0119)으로 두 번 세지 않는다. 전체 계산이 아닌 실행에서는 KG 전체의 수가 아니다(계약의 설명에 적었다). 명령줄의 `recompute` 줄과 웹의 보고 묶음(`runReport.ts`의 이름표 둘)에도 나온다. 계약의 두 필드는 다른 보고 필드처럼 필수다.
3. **정의를 넣을 때의 알림.** 순수 함수 `ingest.RankTies(plans)`가 계획들에서 (타입, 속성)마다 서로 다른 소스의 두 피드가 같은 속성 `rank`와 같은 소스 `rank`로 주는 쌍을 찾는다. 같은 소스의 두 피드는 동점이 아니다. 결과는 (앞 소스, 뒤 소스, 타입, 속성, 속성 `rank`)의 순서이고 같은 계획에 같은 결과다. 병합 검사(ADR-0143)는 `cmd.praxium`의 `setCheck`이고 그 결과를 정의 저장소에 넘기는 `definitions.CheckFunc`에는 알림의 자리가 없다(`core.definitions`는 고치지 않는다). 그래서 한 번에 끝나는 제안이 브랜치를 열기 전에 같은 세트를 판정하는 `setCheck.compiled`가 계획을 돌려주고, 그 계획의 동점을 `ingest import`(와 `-data-dir`을 준 `ingest run`)가 `warning: the sources … both give Type.attr …` 한 줄씩 낸다. 저장과 병합은 막지 않는다. 바뀐 것이 없어 저장하지 않은 경우에도 낸다.
4. **레코드 문제의 REST는 `GET /v1/kgs/{kg}/sources/{source_id}/record-problems`다.** KG에 든 것이라 `/v1/kgs/{kg}/` 아래이고(rest-api.md 3-15), 실행의 하위 자원이 아닌 것은 한 실행의 기록이 아니라 KG에 지금 남은 문제이기 때문이다.
   - **권한.** 이유에 소스의 값이 들어 KG의 내용과 같은 급이다. 객체를 읽는 경로와 같은 `x-required-role: read`(능력 `read`)로 판정한다. 소스 정의와 실행 이력을 읽는 능력(`read_definitions`)만 가진 주체는 403 `permission.role_missing`과 필요한 역할 `read`를 받는다. 지금 실행 경로들도 `read`를 요구하므로 역할 표의 내장 역할 사이에서는 차이가 없고, 테스트는 `read_definitions`만 허락하는 판정기로 이 차이를 확인한다.
   - **모양.** 줄은 `kind`, `dataset`, `key`(부분을 `|`로 이음), `field`, `reason`이다. 필터링은 `filter[kind][equals|in]`이고 고정된 종류 목록(`ingest.RecordProblemKinds`, 저장소의 `pgschema.ProblemKinds`와 같음을 테스트가 확인한다) 밖은 400 `invalid_input.param_invalid`다. 한 페이지는 `limit` 1~1000(기본 100)이다. 순서는 (데이터셋, 키, 필드, 종류, 이유)이고 모두 바이트 순(`COLLATE "C"`, `ingest.ProblemBefore`)이다.
   - **커서.** 실행 목록과 같은 규칙(불투명한 글, 같은 필터에만, 틀리면 `invalid_input.cursor_invalid`)이다. 담는 것은 페이지가 끝난 자리(데이터셋, 키, 필드, 종류)와 그 넷이 같은 문제를 지금까지 몇 개 줬는지다. 이유는 담지 않는다. 이유에는 소스의 값이 들고 칸 하나만큼 길어 주소에 실을 수 없기 때문이다. 다음 페이지는 그 넷이 같은 문제를 이유의 순서로 준 수만큼 건너뛴 나머지와 그 넷보다 뒤의 문제다. 그 사이에 실행이 문제를 바꿔도 오류 없이 이어 읽고, 같은 순간의 목록이라는 보장은 없다(계약에 적었다).
   - **전체 수.** 첫 페이지(커서 없음)에만 `result_complete.total`을 주고 뒤의 페이지는 `null`이다. 페이지마다 세면 끝까지 읽는 비용이 페이지 수만큼 곱해진다.
   - **읽기.** `pgingest.ReadSourceProblems`가 소스의 데이터셋을 id 순으로 돌며 데이터셋마다 인덱스 `record_problem_record`(소스, 데이터셋, 키)의 범위로 읽는다. 페이지는 자기 줄과 그다음 한 줄, 시작하는 키의 줄만 읽고 앞 페이지들을 다시 읽지 않는다(서버가 고른 계획에서 문제 수 400과 1200에 같은 줄 수를 읽는 테스트). 명령줄의 `SourceProblems`(앞 20개와 전체 수)는 이 함수의 첫 페이지다.
   - **없는 것.** 정의에도 KG에도 없는 소스와 없는 KG는 404 `not_found.resource`다. 정의에 있지만 KG에 붙지 않은 소스는 빈 목록이고 전체 수 0이다. 정의에서 지웠지만 KG에 레코드가 남은 소스는 남은 문제를 준다(ADR-0150 결정 6의 지금 동작).
   - 서비스(`ingestsvc.Service.RecordProblems`)가 KG를 이름이나 id로 찾고 저장소를 읽는다. 경로의 포트는 `httpapi.IngestService`에 더하지 않고 따로 된 `IngestProblems`이며 `*ingestsvc.Service`가 구현한다. 그것이 없는 서비스와 서비스 없이 뜬 서버는 503 `server.ingest_disabled`다. 실행 화면(7-5)은 실행 응답의 `kg`와 `source_id`로 이 경로를 부른다.
5. **안전장치의 이유는 실행마다 남기고 보인다.** 실행기가 안전장치의 판정을 받은 뒤 멈추지 않으면, 찾은 이유가 하나라도 있을 때 `GuardKeeper.KeepGuard`로 실행 기록의 `counts.guard`에 멈춤 여부(`stop: false`)와 함께 쓴다. 멈춘 실행이 끝에서 쓰는 자리(ADR-0130 결정 4)와 같다. 쓰기는 임대의 시도 번호를 조건으로 하고 실행이 `computing`일 때만 받으며, 이어받은 서버가 다시 판정하면 같은 이유를 다시 쓴다. 실행기 저장소의 포트(`FlowStore`)는 넓히지 않았다. 실행기 테스트의 가짜가 모든 메서드를 가지고 있어 포트를 넓히면 그 가짜를 쓰는 잠긴 테스트가 모두 바뀌기 때문이다. 대신 서비스의 저장소 포트(`ingestsvc.Store`)가 `GuardKeeper`를 요구하고 PostgreSQL 저장소가 구현하므로 서비스와 명령줄의 실행은 언제나 남긴다.
   - 읽기: `RunTotals.Guard`(실행 기록에서), `FlowResult.Guard`, `ingestsvc.Run.Guard`.
   - REST: 실행 응답(하나와 목록)의 필수 필드 `guard`는 `SyncRunGuardReason`의 배열이다. 줄마다 `code`, `stop`, `type`, `closed`, `live`, `datasets`, `left_out`, `seen_only`이고 그 이유에 없는 수는 `null`이다(`mass_loss`에서 500개 이상을 닫는 타입은 살아 있는 수를 세지 않아 `live`가 `null`). 판정 전의 실행과 이유가 없는 실행은 빈 배열이다.
   - 명령줄: `guard <코드> stop=<참거짓> …` 줄을 실행 결과의 이유로 내고, 멈추지 않은 이유마다 `note: <코드> did not stop the run: …` 한 줄이 무엇을 했는지(전체를 다시 계산함, 읽지 못한 데이터셋은 그대로 둠, 넘겨서 닫음) 말한다. `-json`의 `guard`도 같은 목록이다.
6. **끝에서 끝까지 사례**(`adapter.ingestpgcheck`의 `ipr_rank_test.go`). 지어낸 자산 대장 소스(`src_asset_register`, `rank` 1)와 모니터링 소스(`src_monitoring`, `rank` 2)가 서버 둘을 일련번호로 식별한다. 모니터링 매핑은 `power_state`에만 `rank: -1`을 적는다. 서비스 정책의 안전장치로 돌리며 ①~⑧을 확인한다: ① 이름이 다르고 키가 같으면 한 객체이고 이름은 자산 대장의 것 ② 전원 상태만 모니터링의 것 ③ 모니터링만 바뀐 실행 뒤에도 그대로 ④ 자산 대장의 파일을 주지 않은 실행(`incomplete`를 넘김) 뒤에도 그대로 ⑤ 자산 대장의 레코드가 닫힌 뒤 객체는 남고 이름은 모니터링의 것 ⑥ 순위를 뒤바꾼 정의의 다음 실행(`definitions_changed`를 넘김)이 모든 객체를 계산해 값이 바뀌고 객체 id는 그대로 ⑦ 되돌린 정의로 값이 돌아옴 ⑧ 소스를 붙인 순서와 수집한 순서를 바꾼 KG의 같은 결과. 진 값의 문장과 실행 보고의 수도 본다. ⑨(같은 링크의 속성)는 7-2가 병합되지 않아 넣지 않았다. 세 테스트로 나눠 나란히 돈다.

## 이유

- 순서와 판정을 한 함수에서 꺼내면, 순서에 단계가 더해지거나 바뀔 때 문장이 다른 것을 말할 수 없다.
- 커서에 이유를 담지 않은 것은 이유에 든 값(두 칸의 글)이 주소에 실리지 않게 하고 커서의 길이를 키의 길이로 묶기 위해서다. 키는 응답의 줄에도 있는 값이다. 같은 (데이터셋, 키, 필드, 종류)의 문제는 한 레코드 한 필드의 것이라 몇 개 되지 않아 건너뛰는 비용이 작다.
- 권한을 객체 읽기와 같게 두면 레코드 문제가 KG의 내용을 우회하는 길이 되지 않는다.
- 넘어간 실행의 이유를 남기면 "왜 이 실행이 KG 전체를 다시 계산했나"를 실행 기록만으로 답할 수 있다. 멈춘 실행과 같은 자리에 같은 모양으로 두어 읽는 곳이 하나다.

## 대안과 기각 사유

- **커서에 이유까지 담는다(설계 초안).** 이유에 소스의 값이 들고 셀 하나만큼(수만 자) 길어질 수 있어 주소와 프록시의 한도를 넘는다. 이유의 해시로 정렬하면 이유의 순서라는 약속이 깨진다. 기각.
- **페이지마다 전체 수를 센다.** 문제가 많은 소스를 끝까지 읽으면 페이지 수 × 전체 수만큼 읽는다. 기각(첫 페이지에만).
- **경로를 실행의 하위 자원(`/v1/sync-runs/{run_id}/problems`)으로 둔다.** 레코드 문제는 실행의 기록이 아니라 KG에 지금 남은 것이고, 실행 이력을 읽는 권한으로 KG의 값을 읽게 된다. 기각.
- **`httpapi.IngestService`와 실행기의 `FlowStore`에 메서드를 더한다.** 그 포트를 구현한 테스트의 가짜가 바뀌어 그 가짜를 쓰는 잠긴 테스트가 모두 바뀐다. 따로 된 포트(`IngestProblems`, `GuardKeeper`)로 두고 실제 구현이 컴파일 때 확인한다. 기각.
- **알림을 병합 검사의 결과(`definitions.Problem`)로 낸다.** 그 자리는 막는 문제의 자리이고 `core.definitions`를 고쳐야 한다. 기각.
- **보고의 두 수를 계약에서 필수가 아닌 필드로 둔다.** 웹의 보고 샘플(잠긴 테스트)을 고치지 않아도 되지만 다른 보고 필드와 어긋나고, 서버는 언제나 낸다. 기각(샘플 하나를 `amends_tests`로 고쳤다).

## 결과

잠긴 테스트의 변경(옛 기대 → 새 기대). 모두 단언이 같거나 늘었다.

| 테스트 | 옛 기대 | 새 기대 | 같음·강함 | 근거 |
|---|---|---|---|---|
| `ingest::TestFlwTheReportOfARunHasTheFieldsOfTheDesignAndCountsTheStepsOfTheRun` | 보고의 필드 목록, `recompute`에 7개 | 같은 목록에 `recompute.multi_source_attributes`, `recompute.decided_by_source_id`를 더함. 집계에 두 수(5, 2)를 넣고, 보고가 그대로 옮기는지 보는 조건 둘을 기존 단언에 더함(단언 수는 9 그대로) | 강함 | 결정 2 |
| `pgingest::TestFlwARunCutOffInEachStepOfItsComputing…`, `pgingest::TestFlwARunCutOffBeforeItsApply…`, `pgingest::TestGrdTheServiceStopsAFirstApply…` | 얼린 보고(`flwFrozenReport`)의 `recompute`에 7개 | 같은 얼린 보고에 두 수 0을 더함(소스 하나) | 같음(같은 단언, 필드가 늘어 더 많이 견줌) | 결정 2 |
| `httpapi::TestEveryAnswerFitsTheContract`, `TestProblemsKeepTheirShapeAndCatalogue`, `TestEveryOperationAsksForTheRoleItDeclares`, `TestWithoutAnAuthenticatorOnlyTheOpenRoutesAnswer` | 샘플 표(`requestSamples`)가 계약의 모든 연산을 덮음 | 새 경로의 샘플(서비스 없는 서버의 503) 한 줄을 더함 | 강함(덮는 연산이 하나 늘었다) | 결정 4 |
| 웹 `runReport.test.ts`의 `report` 샘플 | `recompute`에 7개 | 두 필드 0을 더함(계약의 필수 필드) | 같음(샘플만, 단언은 그대로) | 결정 2 |

- 바뀌지 않은 것: 값과 식별자의 순서(`valueBefore`의 결과)와 그것을 고정한 테스트, 묶음의 해시, 얼린 그래프 해시, 계산 규칙의 번호, 문장의 앞부분을 보는 테스트(`rcp_make_test.go`, `rcp_left_make_test.go`, `rcp_conflict_parity_test.go`의 (데이터셋, 키) 비교).
- 새 테스트: 문장 다섯과 순서·판정의 일치, 두 수, 동점(`cfv_decide_test.go`), 질의의 검사와 문제의 순서, 실행기가 이유를 남기는 길(`ingest`의 `cfv_records_test.go`), 페이지와 커서, 바뀐 뒤의 이어 읽기, 거절, 읽는 줄 수, 남기는 이유(`pgingest`의 `cfv_problems_test.go`, `cfv_guard_test.go`), 경로와 권한과 실행 응답의 `guard`(`httpapi`의 `cfv_problems_test.go`), 서비스(`cfv_service_test.go`), 알림과 명령줄의 `note` 줄(`cfv_import_test.go`), 끝에서 끝까지 사례(`ipr_rank_test.go`), 소스 둘의 실행이 객체 계산과 적용 도중에 끊기고 다른 서버가 이어받아도 두 수를 한 번만 세고 안전장치의 이유가 끊기지 않은 실행과 같음(`pgingest`의 `cfv_resume_test.go`), 두 HTTP 소스의 값에 든 각자의 시크릿 값이 진 값의 문장, 레코드 문제 REST의 응답, 실행 목록, 서버 로그 어디에도 나오지 않음(REQ-744, `cmd.praxium`의 `cfv_mask_test.go`).
- 알려진 한계: 실행 화면은 아직 레코드 문제와 이유를 보이지 않는다(7-5). 같은 링크의 속성과 `:1` 끝의 문장은 7-2와 7-4가 정한다. 알림은 정의를 넣는 명령줄에만 있고 REST로 정의를 넣는 경로가 생기면 그 응답에도 실어야 한다. 커서의 건너뛰기는 그 사이에 같은 (데이터셋, 키, 필드, 종류)의 문제가 바뀌면 그 안에서 줄 하나를 겹치거나 빠뜨릴 수 있다(같은 순간의 목록이라는 보장이 없는 것의 한 경우). 행에서 시크릿 값을 가리는 일(REQ-744)은 HTTP 어댑터의 규칙이고 PostgreSQL 소스 어댑터는 읽은 행에서 자기 비밀번호를 가리지 않는다(미리 보기만 이름으로 가린다). 그 소스의 데이터에 비밀번호가 들어 있으면 값과 문장에 그대로 남는다. 이 변경의 범위 밖이라 따로 정한다.
- 릴리스 노트(순서 9)에 적을 것을 계획에 남겼다: 판을 올린 뒤 첫 실행의 전체 계산과 `computation_rules_changed`, 실행 응답의 `guard`, 레코드 문제의 경로.
