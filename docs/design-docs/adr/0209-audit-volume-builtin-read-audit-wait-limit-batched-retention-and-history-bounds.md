---
title: ADR-0209 감사 기록의 양과 사용량 집계 - 내장 읽기 감사, 기다림의 상한, 나눠 지우기, 이력 한도를 기록 종류마다
kind: decision
status: active
enforced_by:
  - backend/internal/kgsql/wait_test.go
  - backend/internal/queryexec/exec_test.go
  - backend/internal/kgread/reads_test.go
  - backend/internal/httpapi/usage_rest_test.go
  - backend/internal/pgstore/audit_test.go
  - backend/internal/consumers/consumers_test.go
  - backend/cmd/praxium/grants_audit_test.go
touches_protected:
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-query-api.md
  - docs/design-docs/adr/0194-scoped-grants-and-the-durable-audit-record.md
  - docs/design-docs/adr/0201-who-reads-what-consumer-history-from-the-audit-record.md
updates_docs:
  - docs/guides/operate-the-server.md
  - docs/design-docs/kg-queries.md
  - docs/design-docs/defaults.md
amends:
  - adr: "0194"
    what: 결정 9의 질의 줄에서 내장 읽기의 문장을 감사 기록 표에서 뺀다
  - adr: "0201"
    what: 결정 1의 20만 줄 한도를 기록 종류마다 두고, 결정 2의 REST 읽기 줄을 모든 읽기로 넓힌다
amends_tests: []
decision_hash: 5a3bcbb843b8eb42
amended_by:
  - adr: "0220"
    what: 결정 8의 감사 줄이 쓰는 연결과 기다림의 동시 상한
---
# ADR-0209 감사 기록의 양과 사용량 집계 - 내장 읽기 감사, 기다림의 상한, 나눠 지우기, 이력 한도를 기록 종류마다

## 맥락

전체 점검에서 감사 기록이 읽기 한 번에 여러 줄씩 쌓이고, 보존 기간이 지난 줄을 지우는 일이 시간 제한에 걸리며, 사용량 집계가 그 줄 때문에 틀어진다는 점이 나왔다(B6, B7, B8, R2-06, R2-07, R2-08).
원인은 하나다. 내장 읽기(찾기, 객체, 이웃, 도달 집합)를 질의 실행기로 돌리면서 문장마다 감사 줄이 생겼고, 최신 데이터를 기다리는 동안의 확인(`SELECT 1`)까지 같은 길로 갔다.

## 결정

1. **기다림은 실행기를 거치지 않는다.** `min_seq`를 기다리는 동안의 확인은 `queryexec.Executor.Readable`이 한다. KG의 헤드 행만 읽는 내부 확인이라서 감사 줄도, 계정 몫도, 한도 계산도 없다. 100ms마다 확인하고, 요청 컨텍스트가 끊기면 즉시 멈춘다.
2. **기다림에는 서버가 정한 상한이 있다.** 상한은 30초(`query.MaxWaitTimeout`, 서비스의 `MaxWait`로 바꿀 수 있다)다. 더 긴 `wait_timeout`은 오류로 거절하지 않고 상한으로 줄이며, 응답의 `meta.warnings`에 `wait_timeout_capped: …`를 싣는다. 계약이 `wait_timeout`을 아무 기간이나 받게 해 왔으므로 줄이는 쪽이 덜 깨진다(거절하려면 새 오류 코드가 필요하다). 줄여도 번호에 못 닿으면 기존 `stale.min_seq_not_reached`다. 상한은 SQL 읽기와 스냅샷 읽기 둘 다에 걸린다(`kgread.Service`가 한 곳에서 건다).
3. **내장 읽기의 문장은 로그에만 남는다.** `path = builtin`인 실행기 호출은 구조화 로그(`query_audit`)에만 쓰고 감사 기록 표에는 쓰지 않는다. 데이터베이스가 권한을 거절한 경우(`denied`)만 표에도 `target_kind = builtin_read`로 남긴다(누가 넘으려 했는지를 잃지 않는다). 자유 질의(`statement`)와 저장한 질의(`saved_query`)는 그대로다. 소비 이력은 `builtin_read`와, 이 결정 전에 쌓인 `statement` 중 `detail.path = builtin`인 줄을 자유 질의(`ad_hoc_statements`)로 세지 않는다.
4. **"누가 무엇을 읽었나"는 읽기의 줄 하나가 맡는다.** 데이터를 돌려주는 모든 읽기(찾기, 객체, 이웃, 도달 집합, 값 검사, 두 버전의 차이)가 성공하면 REST는 `rest_read`, MCP는 `mcp_read` 한 줄을 쓴다. 건드린 타입·속성과 결과 수는 `kgread.Result`의 `Reads`와 `Count`이고, 읽기 결과를 만드는 공통 끝맺음(`done`) 한 곳에서 채운다. REST는 응답을 쓰는 한 곳(`answerRead`)에서 줄을 쓴다. 이전에는 GET 형태의 찾기·객체·이웃만 줄이 있었고 POST 질문(`queries:*`)과 값 검사, 차이, 도달 집합은 없었다. 이 결정으로 빠지는 것은 문장 해시 단위의 실행 기록뿐이고, 그것은 로그에 있다. 실행기가 거절한 읽기(바쁨, 한도, 시간 초과)는 응답이 오류이므로 읽기 줄이 없고 로그에만 남는다. 이 점은 거절된 읽기는 줄을 쓰지 않는다는 ADR-0201의 규칙과 같다.
5. **보존 삭제는 나눠서 한다.** 한 문장의 `DELETE`는 적용 역할의 60초 제한에 걸릴 수 있다(줄마다 트리거와 인덱스 4개를 거친다). `AuditTable.Purge`는 오래된 줄부터 1만 행씩, 배치마다 따로 트랜잭션을 열어 지운다. 한 번의 호출은 500배치(500만 줄)에서 멈추고, 멈췄다고 알린다(`PurgeLeft`). 서버 작업은 그렇게 멈춘 동안 이어서 부르고, 컨텍스트가 끝나거나 배치가 실패하면 멈춰서 다음 날 이어 간다(지운 줄은 이미 지워진 채다). 지운 줄이 있는 호출마다 `audit_purged` 줄을 쓰고, 지운 뒤 실패했으면 `partial`을 단다. 마이그레이션과 인덱스 추가는 없다(`at` 인덱스와 기본 키로 충분하다).
6. **소비 이력의 줄 한도는 기록 종류마다 20만 줄이다.** `mcp_read`, `rest_read`, `query_audit`가 한도를 나눠 쓰지 않는다. 한 종류가 한도를 넘으면 그 종류만 오래된 줄이 잘리고, 응답의 `window.truncated_records`(`unread-items`는 `meta`)가 어느 종류인지 말한다(`truncated`는 하나라도 잘렸을 때 참). 한도와 정확히 같은 줄 수는 잘린 것이 아니다.
7. **잘린 이력으로는 "안 읽힘"을 판정하지 않는다.** `unread-items`는 이력이 잘렸으면 남은 줄에서 읽힌 흔적이 없는 타입·속성·피드를 `object_types`, `attributes`, `feeds`가 아니라 `undetermined`에 담는다(잘리지 않았으면 `undetermined`는 비어 있다). 잘린 쪽 줄에 읽은 기록이 있었을 수 있기 때문이다. 읽힌 흔적이 있는 것은 어느 쪽이든 읽힌 것이다.
8. **REST 읽기 줄은 요청 안에서 동기로 쓴다.** 동기를 유지한다. 이유: (가) 응답이 나간 읽기는 줄이 이미 있다. 묶음으로 쓰면 서버가 죽을 때 묶음에 든 줄을 잃고, 감사 기록의 "누가 읽었나"에 구멍이 난다. (나) 줄 수 부담의 대부분은 읽기 한 번에 쌓이던 내장 읽기 줄(결정 3)이었고, 이제 읽기 한 번에 줄 하나다. (다) 묶음 쓰기는 대기열, 가득 찼을 때의 동작, 종료 때 비우기가 더해져 정해야 할 것이 는다.
   - 쓰지 못했을 때: 읽기는 거절하지 않는다. 줄 쓰기는 5초 제한 안에서 한 번 시도하고, 실패하면 오류 로그를 남기고 응답은 그대로 보낸다. 읽기를 닫는 쪽(fail closed)은 값을 꺼내는 시크릿 열기에만 있는 원칙이다(ADR-0194 결정 6). 읽기 줄은 소비 이력의 재료이고 읽기를 막는 관문이 아니다. 같은 데이터베이스가 읽기를 답하므로, 쓰지 못할 정도로 아픈 상태면 읽기도 곧 실패한다.
   - 서버가 죽을 때 잃는 양: 응답이 나간 읽기는 없고, 응답 중이던 읽기 한 건만 줄이 없을 수 있다.
   - 다시 볼 조건: 쓰기 풀 대기가 읽기 지연으로 보이면 묶음 쓰기로 바꾼다. 그때의 값은 묶음 1초 또는 1000줄, 대기열이 차면 읽기가 기다리고(줄을 버리지 않는다), 종료 때 비우며, 비정상 종료에서는 최대 1초 분량을 잃는다고 받아들인다. 일 단위 집계 표(ADR-0201의 대안)는 이 한도를 넘는 규모에서 더한다.

## 이유

- 읽기의 감사는 읽기의 경로가 한 줄만 말하면 충분하다. 같은 요청의 문장마다 또 쓰면 줄이 늘 뿐 새로 아는 것이 없고, 소비 이력이 두 번 센다.
- 기다림은 읽기가 아니라 준비 상태를 보는 일이다. 실행기의 감사와 한도를 거치면 기다리는 요청이 서버의 감사와 풀을 갉아먹는다.
- 지우는 일은 쌓인 양에 비례해 길어진다. 한 문장으로 두면 쌓일수록 영원히 실패하는 쪽으로 간다.
- 잘린 이력으로 "안 읽힘"을 말하면 운영자가 쓰이는 속성을 지울 수 있다. 모르는 것은 모른다고 말한다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 내장 읽기 문장을 요청당 한 줄 요약으로 표에 쓴다 | 읽기 줄이 이미 그 요약이다. 두 줄이 같은 읽기를 말한다 |
| 너무 긴 `wait_timeout`을 새 오류 코드로 거절한다 | 계약이 아무 기간이나 받아 왔고, 거절은 클라이언트를 깨뜨린다 |
| 읽기 줄을 묶음으로 쓴다 | 비정상 종료에서 줄을 잃고 정할 것이 는다. 측정으로 필요가 보이면 한다(결정 8) |
| 월별 파티션으로 지운다 | 마이그레이션이 필요하고, 줄을 지우는 트리거를 거치지 않는 길을 따로 설계해야 한다 |

## 결과

- 마이그레이션은 없다. 인덱스도 더하지 않는다.
- `GET /v1/usage-records`의 `window`와 `GET /v1/unread-items`의 `meta`에 `truncated_records`, `unread-items`의 `data`에 `undetermined`가 늘었다(더하기만 한다).
- `wait_timeout`의 설명에 서버 상한이 더해졌다. 질의 읽기 한도가 REST에는 없는 점(R2-09)은 이 결정이 다루지 않는다.
