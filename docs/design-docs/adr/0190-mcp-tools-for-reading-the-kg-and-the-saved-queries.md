---
title: ADR-0190 KG를 읽는 MCP 툴과 저장한 질의의 툴
kind: decision
status: active
enforced_by:
  - backend/internal/mcpapi/tools_read_test.go
  - backend/internal/mcpapi/tools_query_test.go
  - backend/internal/kgread/limits_test.go
  - backend/internal/queryexec/builtin_test.go
  - backend/internal/contract/mcp_test.go
  - backend/cmd/praxium/mcp_tools_test.go
touches_protected:
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-access.md
  - harness/config/architecture.yaml
updates_docs:
  - docs/design-docs/kg-mcp.md
  - docs/guides/connect-agents.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-access.md
  - ARCHITECTURE.md
amends_tests: []
decision_hash: 3858685034e5ba95
amended_by:
  - adr: "0207"
    what: MCP의 기본 툴이 여섯에서 일곱이 된다. `kg_cypher`가 더해진다. REQ-599("임의의 SQL을 받는 툴이 없다")는 그대로이고, 이 툴은 SQL이 아니라 적재한 그래프에 읽기 전용 Cypher를 보낸다(결정 14)
  - adr: "0232"
    what: MCP의 기본 툴이 일곱에서 아홉이 된다. `kg_health`, `kg_quality`가 더해진다
---
# ADR-0190 KG를 읽는 MCP 툴과 저장한 질의의 툴

## 맥락

`/mcp`는 전송과 `kg_whoami`만 있었다(ADR-0068). 에이전트가 KG를 읽으려면 찾기, 객체 읽기, 이웃, 도달 집합, 스키마 설명이 필요하고(ADR-0080), 저장한 질의(ADR-0186)는 `mcp`로 내보낸 것마다 툴이 되어야 한다.

## 결정

1. **기본 툴 여섯.** `kg_find`, `kg_get`, `kg_neighbors`, `kg_reachable`, `kg_schema`, `kg_whoami`. `kg_catalog`는 두지 않고 `kg_schema`가 대신한다. 모두 읽기 전용 주석이 있고 `kg`(기본 `main`)와 `detail`(`brief` 기본, `full`)을 받는다. 설명문은 고정된 영어 한 줄이다. 계약 파일 `contract/mcp/tools.json`이 이 여섯의 이름, 설명, 입력과 출력 스키마를 갖고 등록부와 대조한다.
2. **같은 코어를 쓴다(REQ-512).** 찾기, 읽기, 이웃은 REST와 같은 `kgread.Service`의 `AskFind`, `AskGet`, `AskNeighbors`를 부른다(데이터 모양에 쓴 타입을 어댑터가 모르도록 `...Any` 형태를 더했다). 스키마 설명은 `kgread.Service.Schema`로 코어에 두었다(모델의 이름, 설명, 속성, 링크 규칙과 조인 예시, 민감 등급 `open` 밖의 속성은 개수만). 저장한 질의의 오류를 문제 코드로 바꾸는 일은 `kgread.QueryProblemOf`로 옮겼고 REST도 이것을 쓴다(`httpapi`의 `Query*` 타입은 별칭이라 REST의 동작은 바뀌지 않는다). `mcpapi`는 전송과 모양만 맡는다.
3. **도달 집합은 그래프 함수를 지난다.** `queryexec.Executor.Reachable`이 서버가 만든 문장(`reachable(...)` 함수를 `object`와 조인)을 `PathBuiltin`, 에이전트 채널(200행)로 돌린다. 링크 타입 이름은 `^[a-z_][a-z0-9_]{0,62}$`만 받고 객체는 `ref`를 값으로 묶는다. 예산을 넘으면 오류(`invalid_input.query_failed`, 이유 `budget`)다. 어댑터는 `mcpapi.Graph`, `mcpapi.Queries` 포트로 이것을 받고 조립 지점(`cmd/praxium/mcpdesk.go`)이 질의 책상으로 구현한다. `-queries`가 없는 서버에서는 두 툴이 `server.unavailable`(이유 `queries_not_served`)로 답한다.
4. **저장한 질의의 툴(REQ-597).** `expose`에 `mcp`가 있는 질의마다 툴 `q_<id의 -를 _로>`가 더해진다. 설명문은 정의의 설명 그대로이고, 입력은 `params`(+`kg`, `detail`)에서, 출력은 저장할 때 받아 적은 열(`prefixItems`)에서 나온다. 계약 파일에는 없고 `tools/list`가 저장한 질의를 읽어 이름순으로 섞는다. 같은 정의에서는 호출자와 호출 횟수와 관계없이 바이트까지 같다(REQ-598). 깨진 질의도 목록에 두고(목록은 정의가 바뀔 때만 바뀐다) 부르면 `conflict.state_not_allowed`(이유 `saved_query_broken`)로 답한다. 부르는 사람의 등급으로 돈다. 임의 SQL 툴은 없고 계약 검사가 이를 고정한다(REQ-599).
5. **결과와 크기(REQ-507).** `{meta, next, data}`. `meta`는 줄인 엔벨로프(KG, 세대, 변경 번호, 근거 등급별 개수, `result_complete`, `truncated`, `returned`, `next_cursor`, `hidden`, `values_truncated`), `next`는 고정된 글이다. 목록이 `MaxResultBytes`(32KiB)를 넘으면 항목 수를 반으로 줄여 유스케이스에 다시 묻는다(바이트로 자르지 않는다). 객체 하나가 크면 `include`를 속성만으로 줄여 다시 읽고 `next`가 알린다. 값의 글은 `kgread.CleanText`로 정리하고 500자를 넘으면 자르고 `meta.values_truncated`로 알린다(REQ-510).
6. **값이 없다는 것(REQ-509).** 모르는 값은 `value: null`과 등급 `unknown`, 오래된 값은 `stale: true`, 가려진 값은 `masked: true`(둘 다 `value: null`), 그 타입에 없는 속성은 목록에 없음, 숨겨진 객체는 `meta.hidden`이다. `stale`은 읽기 조건 `max_staleness`가 툴 인자로 열려야 나온다(열지 않았다).
7. **계정별 한도(REQ-513, REQ-519).** `kgread.AccountLimits`가 계정별 동시 호출, 분당 호출, 시간당 읽은 객체 수를 센다. 넘으면 기다리게 하지 않고 툴 결과(`isError`)로 `rate_limited.concurrency`, `rate_limited.requests`, `rate_limited.compute_budget`과 기다릴 초를 준다. 시작값은 4, 120, 20000이고 `-mcp-concurrent`, `-mcp-calls-per-minute`, `-mcp-objects-per-hour`로 바꾸며 0은 한도 없음이다. `kg_whoami`가 값을 알린다. 한도는 MCP에만 걸고 REST에 걸지 않았다(REST는 따로 정한다).
8. **운영과 토큰(REQ-502, REQ-543).** 운영 모드에서 꺼져 있고 서비스 계정의 `viewer`만 받는 것은 ADR-0068에서 구현되어 있어 테스트로 확인만 했다. 토큰을 받는 인자가 어떤 툴에도 없음은 계약 검사가 고정한다.
9. **구조 계약.** `adapter.mcp`의 테스트가 `core.graph`, `core.query`, `core.model`로 읽기 세계를 만든다(`test_may_import`).
10. **남긴 것.** 공식 적합성 테스트(REQ-516)는 새 외부 도구가 필요해 남긴다. `kg_get`의 `max_staleness`와 읽기 조건 인자, 스키마 설명의 민감 등급별 거르기(등급 부여가 생길 때)와 질의 스키마의 모델 설명 테이블에서 읽는 일, 한도를 REST에 거는 일은 남긴다.

## 이유와 대안

- 스키마 설명을 모델 설명 테이블이 아니라 레지스트리에서 읽는다: 같은 데이터이고 DB가 없는 서버도 답하며 모델이 바뀌어도 한 곳(`held`)을 따라간다. 질의 스키마의 `model_*` 뷰와 값이 어긋나는지는 확인하지 않았다.
- 한도를 한 곳(`kgread`)에 두되 REST에는 걸지 않았다: REST에 걸면 화면과 명령줄의 동작이 바뀌어 따로 정할 일이다.
- 깨진 질의를 목록에서 빼는 길은 기각했다. 목록이 점검의 결과에 따라 바뀌면 같은 정의에서 같은 바이트라는 약속이 깨진다.
- 요구사항: REQ-500, 501, 507, 508, 509, 510, 512, 513, 519, 543, 589, 596, 597, 598, 599.
