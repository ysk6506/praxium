---
title: ADR-0181 질의 실행기, 그래프 함수, 한도와 거절
kind: decision
status: active
enforced_by:
  - backend/internal/queryexec/exec_test.go
  - backend/internal/queryexec/adversarial_test.go
  - backend/internal/queryexec/screen_test.go
  - backend/internal/queryexec/graph_test.go
  - backend/internal/pgschema/edgeview_test.go
touches_protected:
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-access.md
  - harness/config/architecture.yaml
updates_docs:
  - docs/design-docs/query-execution.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-access.md
  - ARCHITECTURE.md
amends_tests: []
decision_hash: 2029dccab77c3f01
---
# ADR-0181 질의 실행기, 그래프 함수, 한도와 거절

## 맥락

ADR-0080이 정한 질의 실행기(사람이 쓴 SQL을 KG의 질의 스키마에 안전하게 돌리는 한 곳)와 그래프 함수가 구현되지 않았다. 질의 스키마와 등급 역할은 ADR-0113이 만들어 두었고, 그 역할로 바꾸는 일과 막는 일은 실행기의 몫으로 남아 있었다.
막는 방법은 데이터베이스의 권한이 1차이고 문장을 거르는 목록은 2차다.

## 결정

1. **새 유닛 `adapter.queryexec`.** 실행기는 `backend/internal/queryexec`에 둔다. 드라이버를 import하지 않고(서버 오류는 `pgconn.ServerError`로 받는다) 풀은 `pgconn.Pool`에서 받는다(`Pool.Handle`, `Pool.Size`, `Handle.Conn`을 더했다).
2. **순서.** 호출자와 경로 확인(임의 질의는 사람이고 그 능력이 있고 REST일 때만. 서비스 계정과 MCP는 거절), 끄기 목록, 문장 거르기, 풀 자리 얻기(기다리지 않고 "바쁨"), 명시적인 읽기 전용 반복 읽기 트랜잭션, 첫 문장으로 `head` 읽기와 시한 걸기, `SET LOCAL ROLE`과 검색 경로, `SELECT * FROM (\n…\n) q LIMIT $n`으로 돌리기, 행과 바이트 상한, 되돌리기, 감사.
3. **큰 적용 중인지는 `head`가 정한다.** `apply_id`가 있거나 `applied_seq`가 `readable_through`보다 크면 `_w` 세트를 쓰고 검색 경로도 그것이다. 문장이 지금 세트가 아닌 스키마를 적으면 거절한다(REQ-627, REQ-666).
4. **시한 두 겹.** 서버가 `context` 시한으로 취소하고, DB의 `statement_timeout`은 그보다 2초 길게, `transaction_timeout`과 유휴 트랜잭션 시한은 60초로 `SET LOCAL`한다. 임시 파일 한도(`temp_file_limit`)는 역할이 아니라 실행기가 트랜잭션마다 `SET LOCAL`한다(역할의 설정은 `SET ROLE`로는 적용되지 않기 때문이다). 이 값은 실행 계정만 바꿀 수 있어서 역할 바꾸기 앞에 건다.
5. **풀.** 임의 질의는 `QueryPool`(기본 4)을, 저장한 질의와 내장 읽기는 `ReadPool`(기본 8)을 쓴다. 풀 크기만큼의 자리를 실행기가 세고, 계정마다 한 풀에서 동시에 2개까지다. 임의 질의의 연결은 쓴 뒤 `driver.ErrBadConn`으로 버려 닫는다. 상한에 닿아 끊은 연결도 버린다.
6. **응답의 상한.** REST 1만 행과 16MB, MCP 200행과 32KB(약 8천 토큰), 행 하나는 1MB. 잘리면 `Truncated`와 좁히는 방법을 준다. 행 하나가 상한을 넘으면 `row_too_big`이다.
7. **거르기(2차).** 문장을 서버처럼 읽어(작은따옴표 문자열, `E''`, 달러 따옴표, 따옴표 이름, 중첩 주석) 둘 이상의 문장, 짝이 안 맞는 괄호, 조회가 아닌 시작, `SET`·`RESET`·`DO`·`CREATE` 같은 단어, 위험한 함수 이름, 지금 세트가 아닌 질의 스키마와 저장 스키마, 인자 수를 넘는 `$n`, `U&` 형태를 거절한다. 거절 목록에 없는 것은 데이터베이스가 막는다. 목록은 실행기의 시험이 DB만으로도 모두 막힘을 따로 확인한다.
8. **회수(`Harden`)와 확인(`CheckHardened`).** `PUBLIC`에서 위험한 함수(`set_config`, `pg_sleep*`, 어드바이저리 잠금, 큰 객체, 파일, 다른 세션, `pg_notify`, `txid_current`, 질의 글을 받는 함수 등), `plpgsql` 사용, `pg_stat_activity` 읽기를 회수하고 실행 계정에 준다. 슈퍼유저로 돌린다. `New`는 확인해서 회수가 안 된 DB에서는 실행기를 만들지 않는다.
9. **감사와 끄기.** 모든 호출(거절과 오류 포함)이 호출자, 경로, 문장의 해시(글은 남기지 않는다), 행 수, 걸린 시간, 결과로 `Auditor`에 간다. 저장한 질의의 id나 문장의 해시로 끄고, 끈 질의는 거절되고 그 거절도 감사에 남는다. **감사의 영구 저장과 운영자가 끄는 REST 액션은 이 변경에 없다**(메모리 구현과 포트까지).
10. **그래프 함수 `reachable`과 `shortest_path`.** 질의 스키마의 `plpgsql` 함수이고 호출자의 권한과 검색 경로로 돈다(`SECURITY INVOKER`, 검색 경로를 고정하지 않는다). `edges`는 뷰 이름의 목록이고 각 이름은 질의 스키마의 뷰로 `src`와 `dst` 컬럼이 있어야 한다. 링크 타입 뷰와 간선 정의의 뷰가 같은 길이다. 문장은 검사한 이름과 `%I`·`%L`로만 만든다. `reachable`은 시작점을 결과에 넣지 않는다. 한 단계씩 넓히고 단계에서 예산 + 1에서 자르며 넘으면 `PXBUD` 오류다(자르지 않는다). 기본은 깊이 12와 방문 20만, 하드 상한은 100만이다. `shortest_path`는 작은 쪽 경계에서 번갈아 넓히는 양방향 너비 우선이고 `via`는 지나온 뷰의 이름이다.
11. **간선 정의의 이름 규칙(REQ-600의 일부).** 뷰 이름은 id의 `-`를 `_`로 바꾼 것이고 타입 뷰, 링크 뷰, 공통 뷰, 그래프 함수의 이름이나 다른 정의의 이름과 같으면 거절한다(`pgschema.EdgeViewName`, `CheckEdgeViewNames`). 정의의 종류를 더하고 저장할 때 모든 KG에 뷰를 만들고 "쓸 수 없음"을 보이는 일은 정의 단계(구현 단계 4)로 남긴다.
12. **옛 Go 질의 엔진(`query`)은 지우지 않는다(REQ-230).** 내장 읽기(`find`, `get`, `neighbors`)가 아직 그 엔진 위에 있고 SQL로 옮기는 일이 이 변경이 아니다.

## 이유와 대안

- 역할이 1차이므로 거르기 목록이 틀려도 데이터베이스가 막는다. 시험은 거르기를 건너뛴 채(`raw`) 모든 공격이 DB만으로 막힘을 먼저 보이고, 그다음 실행기 전체를 지난 결과도 본다.
- 어드바이저리 잠금 시험이 `pg_try_advisory_lock`이 목록에서 빠진 것을 잡아서 접두사 `pg_try_advisory_`를 더했다.
- `temp_file_limit`을 역할 설정으로 거는 길은 `SET ROLE`로는 역할의 설정이 적용되지 않아서 기각했다.
- 풀이 가득 찼을 때 기다리게 하는 길은 장애를 숨기므로 기각했다(query-execution.md 2.1).
- 요구사항: REQ-577, REQ-578, REQ-579, REQ-580, REQ-581, REQ-582, REQ-583, REQ-584, REQ-585, REQ-586(일부), REQ-587, REQ-588, REQ-600(일부), REQ-627, REQ-666.
