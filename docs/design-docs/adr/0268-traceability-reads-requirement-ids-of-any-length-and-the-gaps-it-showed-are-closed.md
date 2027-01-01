---
title: ADR-0268 요구-시험 추적 검사는 네 자리 번호도 읽고, 그래서 드러난 빈 곳과 겹친 번호와 결함을 고친다
kind: decision
status: active
enforced_by:
  - harness/src/checks/traceability.test.ts
  - harness/src/checks/go-traceability.test.ts
  - harness/src/checks/doc-claims.test.ts
  - backend/internal/httpsource/hlr_missed_test.go
touches_protected:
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
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
decision_hash: e8b49ea220726fa0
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
   - 요구 문장이 코드와 어긋난 것은 표시를 달지 않고 남긴다(1개, REQ-1905, 아래 "남은 것").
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

## 이유

- 번호의 자릿수를 정하지 않으면 다음에 자릿수가 늘어도 같은 일이 생기지 않는다.
- 겹친 번호는 먼저 생긴 쪽이 이미 여러 문서와 결정에 인용돼 있어 나중 쪽을 옮기는 편이 고칠 곳이 적다.
- 빈 곳을 예외로 두면 검사를 고친 뜻이 없다.

## 대안과 기각 사유

- 세 자리와 네 자리만 읽기(`\d{3,4}`): 다음 자릿수에서 같은 일이 생긴다.
- 빈 곳을 알림으로 남기고 검사만 고치기: 구현했다고 적은 요구를 아무것도 확인하지 않는 상태가 남고, 위의 결함도 드러나지 않았다.

## 결과

- 네 자리 요구에 시험이 없으면 이제 알린다(빠른 모드에서는 ADR-0169에 따라 알림이다).
- 남은 것:
  - REQ-1905는 "REST 바깥에 남는 일은 셋뿐"이라고 하지만 ADR-0254 결정 8의 표와 ADR-0256(REQ-1929)은 다섯 가지다. 요구 문장을 고칠지 정해야 해서 표시를 달지 않았다.
  - REQ-1685의 "전체 900초"는 ADR-0258부터 조각마다의 한도다.
  - 이 검사를 고치기 전부터 있던 알림(REQ-232와 REQ-484의 `TRACE001`, `예정` 행 8개의 `TRACE006`, 주석 표시의 `TRACE007`)은 이 결정의 범위 밖이다.
