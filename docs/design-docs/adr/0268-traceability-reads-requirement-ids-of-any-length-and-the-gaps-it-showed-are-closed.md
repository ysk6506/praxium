---
title: ADR-0268 요구-시험 추적 검사는 네 자리 번호도 읽고, 그래서 드러난 빈 곳과 겹친 번호와 결함을 고친다
kind: decision
status: active
enforced_by:
  - harness/src/advisory.test.ts
  - harness/src/checks/traceability.test.ts
  - harness/src/checks/go-traceability.test.ts
  - harness/src/checks/doc-claims.test.ts
  - backend/internal/httpsource/hlr_missed_test.go
  - backend/cmd/praxium/restoutside_test.go
touches_protected:
  - harness/src/advisory.ts
  - harness/src/advisory.test.ts
  - docs/design-docs/adr/0169-fast-mode-notices-instead-of-failures-and-the-test-lock-off.md
  - harness/src/checks/traceability.ts
  - harness/src/checks/go-test-units.ts
  - harness/src/checks/doc-claims.ts
  - harness/src/checks/traceability.test.ts
  - harness/src/checks/go-traceability.test.ts
  - harness/src/checks/doc-claims.test.ts
  - harness/src/checks/api-lint.test.ts
  - harness/src/checks/api-routes.test.ts
  - harness/src/checks/ci-go-test-cost.test.ts
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
updates_docs:
  - AGENTS.md
  - docs/design-docs/harness-guide.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
amends:
  - adr: "0169"
    what: 결정 4를 되돌려 요구사항 추적(TRACE*)을 모두 다시 실패로 올림
decision_hash: 59ee991a587ff154
---
# ADR-0268 요구-시험 추적 검사는 네 자리 번호도 읽고, 그래서 드러난 빈 곳과 겹친 번호와 결함을 고친다

## 맥락

요구-시험 추적 검사(`traceability.ts`)는 요구 표의 행, `예정` 행, 시험의 참조를 모두 `REQ-\d{3}`으로 읽었다. 번호가 1000을 넘은 뒤에도 그대로였다.

- REQ-1000부터의 요구 행(370개가 넘는다)은 요구로 읽히지 않아 시험이 있는지 검사받지 않았다.
- 시험에 적은 네 자리 번호는 앞 세 자리만 읽혔다. 예를 들어 REQ-2052는 REQ-205로 읽혀, 없는 연결이 있는 것처럼 보일 수 있었다.
- Go 시험의 표시를 읽는 곳(`go-test-units.ts`)과 문서의 번호 참조를 확인하는 곳(`doc-claims.ts`)도 같은 식이었다.

원인은 번호의 자릿수를 정규식에 고정한 것이다. 네 자리 행을 일부러 넣어 검사가 실패하는지 보는 시험이 없어서 번호가 늘어난 것을 아무도 알아채지 못했다.

## 결정

1. 요구 번호는 세 자리 이상(`REQ-\d{3,}`)이고 늘 단어 경계까지 통째로 읽는다. 세 곳(`traceability.ts`, `go-test-units.ts`, `doc-claims.ts`)을 같이 고친다. 무엇을 요구하는지는 바꾸지 않는다. 예외 목록에는 아무것도 더하지 않는다.
2. 고친 검사가 새로 알린 빈 곳 41개(모두 네 자리)는 이렇게 처리한다.
   - 있는 시험이 그 요구를 이미 확인하면 표시만 단다(15개). REQ-1323에는 단언 하나를 더했다.
   - 확인하는 시험이 없거나 일부만 확인하면 작은 시험을 새로 쓴다(24개).
   - 코드가 요구와 어긋난 결함은 고친다(1개, REQ-1458, 아래 4).
   - 요구 문장이 결정과 어긋난 것은 문장을 고치고 시험을 단다(1개, REQ-1905, 아래 5).
3. 겹친 번호(`TRACE004`)는 나중에 생긴 행(`git log -S`로 확인)에 새 번호를 주고 그 행을 가리키던 시험 표시, 주석, 문서 참조를 함께 옮긴다. REQ-2080~2089 가운데 2080~2086을 쓴다.

| 옛 번호 | 새 번호 | 옮긴 행 |
|---|---|---|
| REQ-999 | REQ-2080 | 표준 모델 고정을 푼 행(ADR-0243). 옛 행은 REQ-999로 남고 "풀림"과 새 번호를 적었다 |
| REQ-1300 | REQ-2081 | 스트림의 열린 실행(ADR-0228) |
| REQ-1301 | REQ-2082 | `volatile`만 바꾸는 조각(ADR-0228) |
| REQ-1302 | REQ-2083 | 보류와 안전장치가 걸린 실행(ADR-0228) |
| REQ-1303 | REQ-2084 | 스트림 입구의 감사(ADR-0228) |
| REQ-1304 | REQ-2085 | 스트림이 남기는 양(ADR-0228) |
| REQ-1340 | REQ-2086 | MCP의 `kg_health`, `kg_quality`(ADR-0232) |

같은 번호를 쓰는 질의의 REQ-1300~1304(ADR-0223)와 Kafka의 REQ-1340(ADR-0231)은 그대로다. 확정된 ADR-0232의 본문에 있는 "REQ-1340, 1341, 1342(MCP 툴)"의 1340은 이제 REQ-2086이다(본문은 고치지 않는다).

4. 추적 검사를 고치며 드러난 결함(REQ-1458, ADR-0239). 여러 단계로 읽는 HTTP 소스에서 앞 단계가 읽지 못한 값(404, 빈 답, 묶음에서 답에 없는 값)이 바로 다음 단계까지만 전해지고 그 뒤 단계에서는 사라졌다. 세 단계 가운데 첫 단계에서 빠진 것이 있어도 마지막 데이터셋이 완전하다고 판단할 수 있었다. 완전한 수집은 보이지 않는 객체를 닫을 수 있으므로 위험한 결함이다.
   - 원인은 단계마다 "읽지 못한 것"을 넘길 때 잘못된 값(`invalid`)만 세고 건너뛴 값(`skipped`)은 빠뜨린 것, 그리고 묶음 요청의 중간 단계가 답에 없는 값을 세지 않은 것이다.
   - 한 곳(`scan.missed`)에서 둘을 함께 세고, 단계의 끝, 읽기를 공유하는 데이터셋, 중간 묶음 단계가 모두 그 수를 넘겨받게 했다.
   - 지금의 5%/3건 규칙은 단계의 수를 더해서 잰다. 단계마다 따로 재지 않아 "본 것만"으로 낮춰 볼 수는 있지만 "완전하다"고 잘못 말하지는 않는다. 규칙은 바꾸지 않았다.

5. REQ-1905는 "REST 바깥에 남는 일은 셋뿐"이라고 했지만 기준인 ADR-0254 결정 8의 표는 다섯 가지다. 문장을 그 표에 맞춘다. 새 시험(`restoutside_test.go`)은 프로그램의 명령을 모두 "바깥에 남는 다섯 가지", "같은 일을 하는 REST 경로가 있음", "서버의 일이 아닌 개발·측정·파일 도구" 가운데 한 곳에 넣고, 어느 쪽도 아닌 명령이 생기거나 적은 경로가 계약에 없으면 실패한다. REQ-1929(ADR-0256 결정 7)도 같이 확인한다. 두 결정은 다섯 가지를 묶는 방식이 조금 다르다(ADR-0256은 `api harden`을 "서버 기계의 도구"에 넣었다). 이 시험은 ADR-0254의 표를 기준으로 삼는다.
6. REQ-1685의 "전체 900초"는 지금 규칙으로 고친다. 한도는 조각마다 900초, 패키지 840초이고 조각 하나가 630초를 넘으면 `GOTEST008`로 실패한다(ADR-0258). 630초를 확인하는 시험을 `ci-go-test-cost.test.ts`에 더했다. "패키지를 쪼개지 않는다"는 Go 패키지를 나누지 않는다는 뜻이라, 한 패키지의 시험 실행을 시험 이름으로 나누는 것(0267번 결정, 아직 main에 없다)과 어긋나지 않는다.
7. 검사를 고치기 전부터 있던 알림도 같이 없앤다. 예외 목록은 쓰지 않는다.
   - `예정`인데 시험이 가리키던 8개(`TRACE006`): 다 구현된 것은 구현으로(REQ-104), 일부만 있는 것은 "일부 구현"으로 고치고 남은 일을 행에 적었다(REQ-262, 423, 424, 436, 618). 시험이 확인하지 않는 요구를 가리키던 표시는 지우고 `예정`으로 둔다(REQ-134, 633: `bench ingest`의 시험은 규모와 메모리가 같은 범위인지를 확인하지 않는다). 423, 424, 436의 행이 미룬 이유로 적던 표준 모델 고정은 ADR-0243이 풀었으므로 그렇게 적었다. 표준 모델에 값을 적는 일 자체는 하지 않았다.
   - 시험이 없던 2개(`TRACE001`): REQ-232는 "일부 구현"이다. 변경 알림의 `volatile_written`과 링크의 `volatile` 거절은 있는 시험에 표시를 달았고, 충족 표시는 코드가 없어 남았다. REQ-484는 있는 시험 두 개에 표시를 달고, "지금 값은 `full_read`뿐"이라는 낡은 말을 지금의 네 값으로 고쳤다.
   - 시험에 이어지지 않던 주석 표시(`TRACE007`): 그 단언이 있는 시험 함수의 설명 주석으로 옮겼다. 다른 시험이 이미 잇는 번호(REQ-173, 1940)는 대괄호만 뺐다.

8. 요구사항 추적(`TRACE*`)은 모두 알림이 아니라 실패다(ADR-0169 결정 4를 되돌린다). 시험 없는 요구(`TRACE001`), 없는 요구를 가리키는 시험(`TRACE002`), 요구를 잇지 않은 명세 시험(`TRACE003`), 겹친 번호(`TRACE004`), 없는 ADR을 가리키는 `예정`(`TRACE005`), 시험이 가리키는 `예정`(`TRACE006`), 아무것도 잇지 않는 표시(`TRACE007`)이다. `advisory.ts`에서 `TRACE` 묶음을 통째로 뺀다.
   - 이유: 알림은 CI를 막지 않아서 그대로 두면 다시 쌓인다. 알림이 0개인 지금 올리면 한꺼번에 치울 것이 없다.
   - 규칙: 새 요구와 그 요구를 확인하는 시험은 같은 변경에 넣는다. 아직 만들지 않은 요구는 `예정` 표시를 달면 지금처럼 시험 없이 통과하고, 일부라도 만들어 시험이 가리키면 "일부 구현"이나 "구현"으로 바꾼다.
   - `advisory.test.ts`와 `traceability.test.ts`가 이 코드들이 `NOTE`가 아니라 실패이고 `예정` 행은 통과함을 확인한다. `advisory.test.ts`의 알림 예에 있던 `TRACE004`는 실패 쪽으로 옮겼다.

## 이유

- 번호의 자릿수를 정하지 않으면 다음에 자릿수가 늘어도 같은 일이 생기지 않는다.
- 겹친 번호는 먼저 생긴 쪽이 이미 여러 문서와 결정에 인용돼 있어 나중 쪽을 옮기는 편이 고칠 곳이 적다.
- 빈 곳을 예외로 두면 검사를 고친 뜻이 없다.

## 대안과 기각 사유

- 세 자리와 네 자리만 읽기(`\d{3,4}`): 다음 자릿수에서 같은 일이 생긴다.
- 빈 곳을 알림으로 남기고 검사만 고치기: 구현했다고 적은 요구를 아무것도 확인하지 않는 상태가 남고, 위의 결함도 드러나지 않았다.

## 결과

- 네 자리 요구에도 시험이 없으면 실패한다(결정 8). 시험 없이 요구만 먼저 적는 변경은 `예정` 표시를 달아야 CI를 지난다.
- 이 결정 뒤의 추적 검사에는 알림이 없다.
- 남은 것(요구 행에 적혀 있다): 충족 표시(REQ-232, ADR-0015), 표준 모델에 점대점과 인자 값 적기(REQ-423, 424, 436), 별칭마다의 버전과 거절(REQ-262), 규모 검증의 질의 지연(REQ-618).
