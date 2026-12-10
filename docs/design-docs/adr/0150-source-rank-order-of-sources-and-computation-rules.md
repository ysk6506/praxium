---
title: ADR-0150 소스의 rank와 소스의 순서, 값·식별자의 순서, 계산 규칙의 번호와 따로 된 멈춤의 이유 (순위 규칙의 첫 구현)
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/ingest/srk_order_test.go
  - backend/internal/ingest/srk_rules_test.go
  - backend/internal/pgingestrun/prk_flow_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/adr/0130-safeguards-source-marks-computation-of-everything-and-the-discard.md
  - docs/design-docs/adr/0135-rest-routes-of-the-runs-of-sources-the-contract-and-the-problem-codes.md
amends_tests:
  - go:backend/internal/ingest::TestRcpTheOrderOfTheValuesIsAStrictTotalOrder
  - go:backend/internal/ingest::TestRcpTheValueChosenDoesNotDependOnTheOrderTheLinesAreRead
  - go:backend/internal/ingest::TestRcpTheIdentifierOfAnObjectIsTheFirstOfAStrictTotalOrder
  - go:backend/internal/ingest::TestEveryCodeOfTheTableIsGivenByACaseAtItsPlace
  - go:backend/internal/pgingest::TestGrdTheFirstRunOfANewSourceComputesEverythingAndTheCleaningPutsOutTheMarksThatTheNextRunsDoNotSee
  - go:backend/internal/ingestsvc::TestIsrARefusedAcceptIsToldApartFromOtherInvalidValues
  - apps/web/src/data/runs.test.ts::[REQ-736] the body of a start and what is checked before it is sent > lists the four reasons of the safeguards, each with its words
  - apps/web/src/runs-screen.test.tsx::[REQ-736] the sources and the form to start a run > explains each reason in easy words next to its box
test_change_reason: ADR-0148이 소스 사이의 순서를 opened_seq와 소스 번호에서 소스의 순서(소스 rank, 소스 id)로 바꾸고, 계산 규칙의 번호를 소스 상태에 따로 적어 그 번호가 다르면 따로 된 안전장치 이유로 멈추게 정했다. 값과 식별자의 전순서를 고정한 성질 테스트는 같은 수의 줄(256과 32)과 같은 단언으로 새 순서를 본다. 오류 코드 표, 표시의 JSON, 받는 이유의 목록은 새 항목 하나씩을 더해 기대가 늘었다. 사례 수와 단언은 줄지 않았다.
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/sources-and-adapters.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
  - docs/exec-plans/active/plan.md
amends:
  - adr: "0130"
    what: 결정 1의 이유 코드 표(계산 규칙이 바뀐 첫 적용 computation_rules_changed를 더한다)
  - adr: "0135"
    what: 결정 5의 accept가 받는 코드(computation_rules_changed가 더해진다)
decision_hash: 276f767449bd43e5
---
# ADR-0150 소스의 rank와 소스의 순서, 값·식별자의 순서, 계산 규칙의 번호와 따로 된 멈춤의 이유

## 맥락

[ADR-0148](0148-precedence-of-sources-in-one-kg.md)은 한 KG에 소스가 여럿일 때의 순위 규칙을 정했고 구현을 다섯 변경(7-1~7-5)으로 나눴다. 이 결정은 그 첫째(7-1)를 구현하면서 정해야 했던 것을 적는다: 소스 정의의 `rank`와 그 검사, 소스의 순서를 만드는 곳, 값과 식별자의 순서, 계산 규칙의 번호를 적는 자리와 멈춤의 이유 이름(ADR-0148 결정 12가 "구현하는 변경이 정한다"고 남긴 것), 정의에서 지운 소스의 지금 동작(ADR-0148의 알려진 한계)이다. 같은 링크의 순서(7-2), 문제 문장과 실행 보고의 수와 레코드 문제의 REST(7-3), `:1` 끝의 경쟁(7-4), 실행 화면(7-5)은 이 변경의 범위가 아니다. 옛 흐름(`merge.go`, `derive.go`)은 소스 하나씩이고 지울 코드라서 고치지 않았다.

## 결정

1. **소스의 `rank`.** `ingest.Source.Rank`(`json:"rank,omitempty"`)이다. 0 이상의 정수이고 생략하면 0이다. 음수는 정의 오류 `source.rank.negative`(포인터 `/rank`, 인자 `source`, `value`)이고 정수가 아닌 값(`1.5`, `"1"`)은 지금의 `definition.wrong_kind`다. 0은 쓰지 않으므로 `rank`를 적지 않은 옛 정의의 JSON과 계획 묶음의 해시가 그대로다. `ClassifyChange`의 표에서 `Source.Rank`는 매핑의 변경이다(소스에 묻는 것이 없다). 속성의 `rank`는 지금처럼 음수를 받고 검사를 더하지 않았다(테스트가 고정한다). 정의 형식 버전은 올리지 않는다.
2. **소스의 순서는 한 함수가 만든다.** `sourcePlaces`가 계획들에서 소스 번호마다 자리(0부터)를 (소스의 `rank` 오름, 소스 id의 바이트 오름)으로 정한다. 계획 묶음이 만들 때 한 번 부르고 `PlanBundle.SourcePlaces()`(복사본)로 내보낸다(7-2와 7-3이 쓴다). 객체의 계산기(`ObjectComputer`)는 받은 계획들에서 같은 함수로 자리를 얻는다. 흐름에서 그 계획들은 묶음의 것이므로 자리는 묶음의 자리와 같고, 계획을 직접 받는 테스트도 같은 규칙을 쓴다. 묶음의 해시는 소스 정의(`rank` 포함)를 담으므로, 이어받는 서버는 해시가 같을 때만 실행을 이어 가고 그때 자리도 같다.
3. **값과 식별자의 순서.** `valueBefore`는 (속성의 `rank` 오름, 소스의 자리, 같은 소스 안에서 `opened_seq` 내림, 피드 번호, 데이터셋 번호, 자연 키의 바이트, 컬럼)이다. `identBefore`는 (소스의 자리, `opened_seq` 내림, 자연 키, 피드 번호, 값)이다. 자리는 소스마다 다르므로 소스 번호의 비교는 "같은 소스인가"로만 남고 순서에서 빠진다. 식별자 줄에서는 소스 번호를 지웠다. 진 값의 `source_conflict` 문장은 이 변경에서 바꾸지 않는다(7-3).
4. **계산 규칙의 번호를 따로 적는다(ADR-0148 결정 12의 방법).** 프로그램의 번호는 `ingest.ComputationRules`이고 이 변경에서 2다(1은 ADR-0115의 "나중에 열린 레코드, 그다음 소스 번호"). 계획 묶음의 해시에는 넣지 않는다. 공용 표 `source_state`에 `applied_computation_rules`(정수, 0 이상, 기본 0)를 더한다(마이그레이션 0013, 더하기만). 옛 행은 0이라 판을 올린 뒤 첫 실행이 전체를 계산한다. 생성기 버전과 KG의 저장 스키마는 바뀌지 않는다.
   - 실행은 수신을 시작할 때 표시를 한 문장으로 읽어 `counts.marks`에 고정하면서 `rules`(그때 프로그램의 번호)와 `rules_changed`(적용한 적이 있고 적용한 번호가 다름)를 함께 남긴다. `SourceMarks.RulesChanged`가 참이면 `Full()`이다.
   - 정리 ⑤는 적용한 정의 세트와 함께 **표시에 남은 `rules`**를 쓴다. 프로그램의 상수가 아니다. 그래서 표시를 남기지 않은 옛 실행을 이어받은 서버는 0을 쓰고 다음 실행이 전체를 계산한다. 옛 규칙으로 정한 값이 새 규칙의 값과 섞여 남지 않는다.
   - ADR-0146의 다시 계산(`Recheck`)은 정의가 바뀐 때만 켠다. 규칙만 바뀐 실행은 정의가 같으므로 정의에 기대는 문제가 같고, 흐름 테스트가 문제 표가 그대로임을 확인한다.
   - 복원(`MarkRestoredSourcesSQL`)은 이 열을 건드리지 않는다. 복원은 이미 전체 계산을 켜고, 그 계산은 지금 프로그램의 규칙으로 한다.
5. **따로 된 멈춤의 이유는 `computation_rules_changed`다.** `ingest.GuardRulesChanged`이고 `GuardCodes()`의 첫째(코드 순)다. 정의가 같고 번호만 다르면 이 이유 하나이고, 정의도 바뀌었으면 `computation_rules_changed`와 `definitions_changed`가 둘 다 나온다(하나만 받으면 멈춘다). 첫 적용에서는 둘 다 나오지 않는다(`first_apply`). 서비스 정책은 멈추고 명령줄 정책은 `definitions_changed`와 같이 멈추지 않고 전체를 계산한다. 계약의 `SyncRunStart.accept`와 `invalid_input.accept_invalid`의 `params.allowed`에 더했다(더하기만이라 호환성을 깨지 않는다). 사람이 읽는 문장은 계약의 `accept` 설명, 웹의 받아들일 이유 안내("계산 규칙이 바뀜": 정의는 바뀌지 않았다는 것과 할 일), 웹의 안전장치 멈춤 안내, 명령줄의 도움말에 있다.
6. **정의에서 지운 소스의 지금 동작을 테스트로 고정한다(ADR-0148의 알려진 한계).** 묶음에 계획이 없는 소스의 레코드는 읽지 못하는 줄이다(`readLineWhy`: "is of a source or dataset that has no plan"). 그래서 다른 소스의 전체 계산에서 그 레코드가 받치는 객체는 그대로 두고 `unreadable`과 `left`로 센다(객체의 id, 이름, 폐기 여부가 그대로다). 그 소스의 레코드만 만들던 링크는 다시 만들어지지 않아 닫힌다. 소스 떼기를 정할 때 이 동작을 함께 정한다.

## 이유

- 묶음의 해시에 규칙의 번호를 섞으면 무엇이 바뀌었는지 가를 수 없다(ADR-0148 결정 12). 열 하나는 공용 표의 더하기라 KG의 저장 스키마와 생성기 버전에 닿지 않는다.
- ⑤가 표시에 남은 번호를 쓰면 실행 하나 안에서 규칙이 섞였을 때 다음 실행이 반드시 전체를 계산한다. 프로그램의 상수를 쓰면 그런 실행이 "새 규칙으로 적용했다"고 적어 섞인 값이 남는다.
- 자리를 한 함수가 만들면 묶음, 객체의 계산, 뒤의 링크 계산이 다른 규칙을 쓸 수 없다.
- 이유 이름은 `definitions_changed`와 같은 꼴(무엇이 바뀌었나)로 짓고, 정의의 규칙(삭제 규칙 등)과 헷갈리지 않게 `computation_`을 붙였다.

## 대안과 기각 사유

- **해시 둘(규칙 번호를 뺀 것과 넣은 것)을 견준다.** 열을 더하지 않지만 실행과 리스가 해시를 둘 들고 다녀야 하고, 무엇을 적용했는지가 소스 상태에 보이지 않는다. 설계 책임자가 열을 골랐다. 기각.
- **이유 이름을 `rules_changed`로 짓는다.** 짧지만 매핑의 규칙(정제, 삭제 규칙)이 바뀐 것으로 읽힌다. 기각.
- **⑤가 프로그램의 상수를 쓴다.** 위의 이유. 기각.
- **이어받는 서버의 규칙 번호가 표시의 번호와 다르면 실행을 거절한다.** 판을 섞어 도는 일이 드물고 ⑤가 표시의 번호를 써서 다음 실행이 바로잡으므로 지금은 두지 않는다. 기각(필요하면 뒤에 더한다).
- **안전장치의 이유를 끝의 글(`end.reason`)에 넣어 REST로 보인다.** 이유를 REST로 내는 일은 7-3이 레코드 문제와 함께 정한다. 기각(지금 화면은 "멈춘 이유는 아직 볼 수 없다"는 안내에 판을 올린 뒤의 경우를 더했다).

## 결과

잠긴 테스트의 변경(옛 기대 → 새 기대). 모두 사례 수와 단언이 같거나 늘었다.

| 테스트 | 옛 기대 | 새 기대 | 같음·강함 | 근거 |
|---|---|---|---|---|
| `ingest::TestRcpTheOrderOfTheValuesIsAStrictTotalOrder` | 256줄(속성 rank, `opened_seq`, 소스 번호, 피드, 데이터셋, 키, 컬럼, 값의 두 값씩)이 엄격한 전순서 | 256줄에서 소스 번호 대신 자리를 두 값으로 바꾸고 소스 번호는 자리와 거꾸로 둔 줄이 엄격한 전순서 | 같음(줄 수와 세 단언이 그대로, 같은 줄의 비교에 자리를 더함) | 결정 3 |
| `ingest::TestRcpTheValueChosenDoesNotDependOnTheOrderTheLinesAreRead` | 위의 줄 11개를 모든 순서로 섞어도 같은 승자 | 새 줄로 같은 검사 | 같음 | 결정 3 |
| `ingest::TestRcpTheIdentifierOfAnObjectIsTheFirstOfAStrictTotalOrder` | 32줄(`opened_seq`, 키, 소스 번호, 피드, 값)이 엄격한 순서 | 32줄(`opened_seq`, 키, 자리, 피드, 값) | 같음 | 결정 3 |
| `ingest::TestEveryCodeOfTheTableIsGivenByACaseAtItsPlace` | 표의 모든 코드에 사례 | 사례 하나(`rank: -1` → `source.rank.negative`, `/rank`)를 더함 | 강함 | 결정 1 |
| `pgingest::TestGrdTheFirstRunOfANewSourceComputesEverythingAndTheCleaningPutsOutTheMarksThatTheNextRunsDoNotSee` | 표시의 JSON에 6개 키 | `rules`(=`ComputationRules`)와 `rules_changed`(false)를 더한 8개 키 | 강함 | 결정 4 |
| `ingestsvc::TestIsrARefusedAcceptIsToldApartFromOtherInvalidValues` | 받는 이유 4개 | `computation_rules_changed`를 더한 5개 | 같음(목록 전체를 같게 봄) | 결정 5 |
| 웹 `runs.test.ts`의 "lists the four reasons …" → "lists the five reasons …" | 이유 4개와 각 글 | 이유 5개와 각 글, 새 이유의 안내가 "정의는 바뀌지 않았습니다"를 말함 | 강함(단언 하나 더함, 이름이 바뀌어 새 키로 잠근다) | 결정 5 |
| 웹 `runs-screen.test.tsx`의 "explains each reason in easy words next to its box" | 받아들일 이유의 체크박스 4개, 체크박스마다 10자 넘는 안내 | 체크박스 5개, 체크박스마다 10자 넘는 안내 | 같음(같은 단언, 이유 하나가 늘어 체크박스 수만 바뀜) | 결정 5 |

- 바뀌지 않은 것: 묶음의 해시를 기대값으로 가진 테스트(`rank`가 0이면 JSON이 그대로이고 규칙의 번호는 해시에 없다), 얼린 그래프 해시(소스 하나), `rcp_conflict_parity_test.go`(소스 하나), `TestRcpAnObjectsLinesThatAreTheLaterRecordWinTheLowerRankFirst`(한 소스 안의 순서는 그대로).
- 새 테스트: 소스의 순서와 번호 무관(`TestSrkTheOrderOfTheSourcesIsTheRankAndThenTheIdAndNeverTheNumberOfTheSource`), 값과 식별자(`srk_order_test.go`), `rank`의 검사와 변경의 분류와 해시, 규칙 번호의 이유와 정책(`srk_rules_test.go`), 실제 서버의 흐름(`prk_flow_test.go`: 수집 순서와 나중에 바뀐 레코드, 순위 변경과 되돌림과 다른 소스의 차이 0줄, 멈춘·일부만 읽힌·`disabled` 소스, 규칙 번호의 멈춤과 받아들임과 차이 0줄, 두 이유, 명령줄, 정의에서 지운 소스).
- 알려진 한계: 명령줄은 멈추지 않은 이유를 출력하지 않는다(실행의 끝이 멈춘 실행의 이유만 남긴다. `definitions_changed`도 같다). REST와 실행 화면은 안전장치의 이유(`counts.guard`)를 아직 보이지 못한다(7-3). 링크의 순서는 7-2 전까지 소스 번호를 쓴다. 릴리스 노트에 계산 규칙의 번호가 2가 된 것을 적는다.
