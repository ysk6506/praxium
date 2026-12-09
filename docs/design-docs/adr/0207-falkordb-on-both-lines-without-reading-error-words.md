---
title: ADR-0207 FalkorDB 두 계열(6.2.x, 4.22.x)에서 같게 동작한다 — 오류 글을 읽지 않고, 실수는 실수로 보내고, 진짜 서버는 한 명령으로 확인한다
kind: decision
status: active
enforced_by:
  - backend/internal/falkorsink/compat_test.go
  - backend/internal/falkorsink/compat_export_test.go
  - backend/internal/falkorsink/check_test.go
  - backend/cmd/praxium/falkorcheck_test.go
  - backend/internal/falkorsink/schema_test.go
  - backend/internal/falkorsink/readquery_test.go
  - backend/internal/kgread/cypher_test.go
  - backend/internal/httpapi/graphquery_test.go
  - backend/internal/mcpapi/tool_cypher_test.go
  - backend/cmd/praxium/graphquery_test.go
touches_protected:
  - docs/design-docs/adr/0172-copying-the-kgs-into-falkordb-graphs.md
  - docs/design-docs/adr/0173-graph-stores-and-the-graph-store-of-each-kg-through-rest.md
  - docs/design-docs/adr/0190-mcp-tools-for-reading-the-kg-and-the-saved-queries.md
  - docs/design-docs/adr/0194-scoped-grants-and-the-durable-audit-record.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
updates_docs:
  - docs/guides/operate-the-server.md
  - docs/guides/connect-agents.md
  - docs/design-docs/falkordb-graph-schema.md
  - docs/design-docs/kg-mcp.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/access-control.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
amends:
  - adr: "0172"
    what: 그래프가 있는지와 인덱스가 있는지를 오류 글(`empty key`, `already indexed`)이 아니라 `GRAPH.LIST`와 `CALL db.indexes()`로 본다. 실수의 리터럴, 같은 묶음 안의 같은 id, 종류가 섞인 목록의 속성을 바꾼다. 시험용 가짜 서버가 서버 버전별 글과 응답 모양을 따른다
  - adr: "0173"
    what: 그래프 저장소가 `max_sensitivity`(기본 `open`)를 가진다. 연결을 만들거나 고칠 때 주고, 바꾸면 `PATCH`의 응답이 `reload_required`를 준다. 테이블 `graph_store`에 열이 하나 더해진다(마이그레이션)
  - adr: "0190"
    what: MCP의 기본 툴이 여섯에서 일곱이 된다. `kg_cypher`가 더해진다. REQ-599("임의의 SQL을 받는 툴이 없다")는 그대로이고, 이 툴은 SQL이 아니라 적재한 그래프에 읽기 전용 Cypher를 보낸다(결정 14)
  - adr: "0194"
    what: 감사 기록에 작업 `graph_query`가 더해진다(질의의 해시와 행 수만, 값은 없다)
amends_tests: []
decision_hash: e2b424bca94a95fe
---
# ADR-0207 FalkorDB 두 계열(6.2.x, 4.22.x)에서 같게 동작한다 — 오류 글을 읽지 않고, 실수는 실수로 보내고, 진짜 서버는 한 명령으로 확인한다

## 맥락

FalkorDB는 6.2.x(Rust 엔진, 기본 서버 Valkey)와 4.22.x(C 엔진, 유지보수) 두 계열로 나온다. 점검에서 코드가 서버 버전에 기대는 곳이 나왔다. (1) 없는 그래프의 `GRAPH.DELETE`와 이미 있는 인덱스를 오류 글(`empty key`, `already indexed`)로 알아본다: 6.x의 글은 확인하지 못했고, 글이 다르면 첫 적재가 한 번도 안 된다. (2) `2.0`을 `2`로 보내 정수로 저장된다. (3) 가짜 서버가 4.x의 글과 응답 모양에 고정되어 있어서 위 둘을 시험이 못 잡는다. 이 환경에서는 진짜 서버를 실행할 수 없다.

## 결정

1. **오류 글을 읽지 않는다.** 그래프가 있는지는 `GRAPH.LIST`로 본다(이미 연결 시험과 안내서의 권한이 요구하는 명령이라 새 권한이 없다). 없으면 `GRAPH.DELETE`를 보내지 않고, 지우다 실패하면 목록을 한 번 더 보고 이미 사라졌으면 오류로 보지 않는다. 인덱스는 패스마다 한 번 `CALL db.indexes()`를 읽어 레이블과 속성마다(결정 10) 인덱스가 있으면 만들지 않는다. 만들기가 거절되면 목록을 다시 읽어 그 사이에 생겼는지 본다. 목록의 모양을 못 읽으면(열 이름이 다름) 인덱스를 만들고 그 오류는 오류로 둔다(오류에 `praxium falkordb check`를 안내한다).
2. **실수는 소수점이나 지수가 있는 리터럴로 보낸다.** `2.0`, `0.1`, 1e21 이상과 1e-6 미만은 지수(`1.0e21`, `1.5e-7`, 더하기 기호 없이, 가수에 소수점)로 쓴다. 정수 범위를 넘는 십진수 글은 실수로 보낸다(정밀도는 잃는다). NaN과 무한대는 파라미터에 리터럴이 없어 오류이고, 속성 모양은 그런 값을 만들지 않고 글로 둔다.
3. **한 묶음 안의 같은 id는 하나로 합친다.** 같은 쿼리에 같은 `praxium_id`의 행이 둘이면 뒤의 행 하나만 보낸다. MERGE가 같은 키를 한 묶음에서 두 번 받을 때의 동작이 서버마다 다르다(4.x는 처음 만든 노드에 맞추고 6.0.4 이후는 입력 행을 먼저 모두 맞춰 본 뒤 만든다고만 알려져 있다).
4. **종류가 섞인 목록은 JSON 글로 담는다.** 글만, 참거짓만, 정수만 든 목록(빈 목록 포함)만 목록 속성이다. 서버가 섞인 목록을 받는지가 확인되지 않았고, 받지 않으면 묶음 전체가 실패하기 때문이다.
5. **가짜 서버를 진짜에 가깝게 한다.** 쓰기에는 통계 한 묶음만, 읽기에는 머리·행·통계 세 묶음으로 답한다. 정수와 실수를 리터럴의 모양으로 구분하고, 64비트에 안 맞는 정수와 더하기 기호가 든 지수, NaN, 무한대는 거절한다. 서버 버전별 말(`FakeStyle`: 없는 그래프, 있는 인덱스의 오류 글, 서버와 모듈 버전)을 바꿔 시험할 수 있고, 말이 아무것도 안 알려 주는 스타일도 있다. 6.x 스타일의 글은 실제 글을 모르므로 일부러 4.x와 다르게 지어 둔 것이다. `GRAPH.LIST`는 그래프 이름을 돌려주고 `CALL db.indexes()`에 답한다. 시간 초과, `NOPERM`, `LOADING`, `BUSY`, 대기열 가득 같은 서버 오류를 `FaultOn`으로 낼 수 있다. 같은 id가 둘인 묶음을 세어 시험이 보게 한다.
6. **진짜 서버는 `praxium falkordb check`로 한 번에 확인한다.** REST `:test`를 넓히지 않는다. 연결 시험은 읽기만 하는 일인데 이 확인은 그래프를 만들고 지우는 쓰기이고, 응답 모양과 계약과 화면 생성 코드를 바꾸지 않고 명령줄 하나로 끝내는 편이 가볍다. 명령은 `-falkordb-*` 연결 플래그만 받고(비밀번호는 파일), `praxium_check_<무작위>` 그래프를 만들어 내보내기와 같은 쿼리로 버전, 명령 권한, 인덱스 목록, 정수·실수 왕복, 이스케이프와 목록, 같은 id의 MERGE, 관계 만들기와 지우기, 그래프 지우기(없는 그래프 포함)를 확인하고 지운다. 실패한 단계가 있으면 종료 코드 1이고 비밀번호는 어느 줄에도 나오지 않는다. 버전은 `MODULE LIST`와 `INFO`로 읽으며 거절되면 모르는 것으로 지나간다.
7. **지원 버전 표를 안내서에 둔다.** 4.22와 6.2 두 계열이다(`falkorsink.SupportedLines`가 같은 표를 쓴다). 안내서의 도커 명령은 `falkordb/falkordb:6.2.1`과 `falkordb/falkordb:v4.22.6`으로 버전을 고정한다. 코드로 안전하게 만들 수 없는 것(큰 KG의 성능, 서버의 시간 제한, 가변 길이 경로 예시, TLS)은 안내서에 확인 절차로 남긴다.

8. **이름 붙인 제품 결정: "FalkorDB를 지원한다"는 FalkorDB의 API도 쓸 수 있다는 뜻이다.** 그래서 위의 호환 수정에 이어 같은 가지에서 아래 아홉 가지를 한 결정으로 둔다. 그래프는 사람과 도구가 Cypher로 읽는 곳이 되므로 모양을 계약으로 하고, 읽는 길을 둘(REST와 MCP) 열되 그래프에 없는 접근 통제를 그 길이 대신하게 한다.
9. **그래프의 모양은 공개 계약이다**(`docs/design-docs/falkordb-graph-schema.md`, REQ-520). 노드(타입 이름의 레이블, 조상 타입의 레이블, `praxium_id`, `praxium_name`, 값), 관계, 값의 형식, 메타 노드, 인덱스를 문서에 적고 스키마 버전(`falkorsink.SchemaVersion`, 지금 1)을 둔다. 시험(`TestTheShapeOfTheGraphIsFixed`)이 합성 모델로 실제 그래프의 모양을 고정하고 문서의 `스키마 버전:` 줄이 상수와 같은지 본다. 속성과 인덱스를 더하는 것은 버전을 올리지 않고, 레이블, 관계 타입, 속성 이름, 값의 형식, 메타 노드의 속성이 바뀌거나 없어지면 올린다. 부모 타입이 있는 타입의 노드는 조상의 레이블도 달아(`MERGE`로 자기 타입, `SET n:`로 조상) 조상 타입으로도 찾는다. `PraxiumGraph`라는 이름의 타입은 거절한다.
10. **노드 타입마다 조회용 인덱스를 만든다**(REQ-522): `praxium_id`, `praxium_name`, 타입의 식별 키 속성. 결정 1의 방식(목록을 읽고 없는 것만)으로 만든다.
11. **메타 노드 `:PraxiumGraph`를 적재마다 마지막에 고친다**(REQ-521): `kg`, `kg_version_id`, `applied_seq`, `generation`, `schema_version`, `max_sensitivity`, `copied_hash`, `loaded_at`. 변경 번호가 곧 "여기까지는 모두 들어 있다"는 뜻이도록 데이터를 모두 쓴 뒤에 쓴다. 바뀐 것이 없으면 쓰지 않는다(그래서 "바뀐 것이 없으면 쿼리를 보내지 않는다"가 그대로다). 가짜 서버는 메타 노드를 KG의 노드 수에서 빼서 센다.
12. **그래프 저장소가 `max_sensitivity`를 가진다**(REQ-523). 기본은 가장 보수적인 `open`이라 지금과 같다: `open`보다 높은 속성은 복사하지 않는다. 올리면 그 등급까지의 속성이 들어가고, 그래프를 읽는 사람은 그 등급 이상이어야 한다(결정 14). 값을 바꾸면 다음 적재가 그래프를 다시 만들고(결정 18), 값을 바꾸는 `PATCH`는 응답에 `reload_required: true`를 준다(ETag의 대상인 저장소의 모양에는 넣지 않는다). 플래그만 쓰는 KG는 `-falkordb-max-sensitivity`를 따른다. 마이그레이션은 `graph_store`에 열 하나(`max_sensitivity text NOT NULL DEFAULT 'open'`)이다. 이 가지의 번호는 현재 마지막 다음인 0022다: 로더가 번호에 빈 곳을 허용하지 않아서(`0001, 0002, 0003` 순서) 이 가지에서 0023을 쓰면 시작하지 않는다. 관측성 가지가 0022를 쓰므로 합칠 때 이 파일은 `0023_graph_store_max_sensitivity.sql`로 바꾼다.
13. **Cypher를 읽는 길을 둘 연다**(REQ-524~526). REST `POST /v1/kgs/{kg}/graph-store:query`(본문 `query`, `params`, `max_rows`, `timeout_ms`)와 MCP 툴 `kg_cypher`다. 둘은 같은 한 곳(`kgread.CypherReader`를 구현한 `cypherDesk`)을 지난다. `GRAPH.RO_QUERY`만 보내므로 쓰는 질의는 서버가 거절하고, FalkorDB에 `TIMEOUT`을 주고 서버도 그에 조금 더한 때까지만 기다린다. 행은 기본 200에 최대 1000(MCP는 200), 시간은 기본 5초에 최대 30초(MCP는 10초), 질의는 8192바이트까지, 답은 4MiB까지(넘으면 연결을 닫고 `result_too_large`)다. 값은 `params`로만 보내고 `CYPHER` 머리를 질의에 쓰지 못한다. 수는 소수점이나 지수가 없으면 정수, 있으면 실수로 보내 결정 2와 같게 쓴다. 답의 노드, 관계, 경로, 점은 `_type`이 있는 JSON 객체로 풀고 이름은 서버의 목록(`db.labels()` 등)으로 찾는다. 응답의 meta에 메타 노드의 `kg_version_id`, `applied_seq`, `loaded_at`이 있어 호출자가 사본이 얼마나 오래됐는지 안다. 시간 초과인지는 오류 글이 아니라 시계로 가린다(서버가 오류로 답했고 준 시간의 9할 넘게 걸렸으면 시간 초과).
14. **그래프에는 KG의 접근 통제가 없으므로 이 길이 더 많은 것을 요구한다**(REQ-525). (a) 호출자가 그 KG를 통째로 읽을 수 있어야 한다: 타입으로 잘린 권한이면 `permission.not_in_scope`(`no_whole_read`)이다. 객체 조건 권한(행 범위 권한, ADR-0204, 예정)이 걸린 호출자도 거절한다: 그래프에는 숨겨진 객체를 걸러 낼 방법이 없어서 그 호출자가 Cypher를 보내면 숨겨진 객체가 그대로 보인다. 거절의 근거는 `ReadAccess.Grade()`가 조건이 없는 트리플(`Unrestricted`: 타입도 조건도 없는 것)만 센다는 점이라서, 조건만 가진 호출자는 `no_whole_read`가 된다. 조건이 없는 전체 읽기 권한이 하나라도 있는 호출자는 숨겨진 객체가 없으므로 읽을 수 있다(합집합). 이 판단은 `kgread.Service.CypherGrade` 한 곳에만 둔다. ADR-0204를 구현한 PR(#200)이 합쳐지면 이 가지에 "조건만 가진 호출자는 Cypher를 거절당한다"는 시험을 더한다(이 가지에는 아직 조건 필드가 없어 지금은 쓸 수 없다). (b) 호출자의 등급이 그래프가 가진 가장 높은 민감도 이상이어야 한다: 저장소의 `max_sensitivity`와 메타 노드의 `max_sensitivity` 가운데 높은 쪽이다. 저장소의 값은 연결하기 전에 보고, 메타 노드의 값은 읽고 나서 본다. 저장소를 낮춘 뒤 다시 적재하기 전에도 그래프가 여전히 높은 등급을 가졌으면 막는다. 어긋나면 `permission.not_in_scope`(`graph_sensitivity`)이고 질의는 그래프에 보내지 않는다. (c) REST 호출에도 계정별 한도(ADR-0184, ADR-0190의 동시, 분당, 시간당 읽은 행 수. `-mcp-*` 플래그와 같은 숫자)를 걸고 MCP와는 따로 센다. MCP는 자기 한도가 모든 툴 호출을 이미 감싼다. (d) 모든 호출을 감사 기록(`graph_query`)에 남긴다: 계정, KG, 질의의 해시, 행 수, 결과(`ok`, `refused`, `denied`, `failed`), 이유, 걸린 시간, 등급, 그래프의 민감도, 변경 번호, 채널. **질의 글과 `params`의 값은 감사 기록에도 로그에도 남기지 않는다.** 거절한 호출도 남긴다. 기록을 못 써도 이미 한 답은 거두지 않고 오류를 로그에 남긴다(SQL 질의의 감사와 같다).
15. **REQ-599와의 관계.** REQ-599는 "MCP에는 임의의 SQL을 받는 툴이 없다"이고 그 이유는 임의 SQL이 PostgreSQL의 모든 것을 읽을 수 있기 때문이다. `kg_cypher`는 SQL이 아니다. 질의는 **KG의 사본**인 FalkorDB 그래프에서 읽기 전용으로 돌고, 그 그래프에는 결정 12의 등급까지의 속성만 있다. 그러니 이 툴은 "등급으로 걸러 낸 사본에 읽기 전용 질의를 하는 툴"이지 PostgreSQL의 질의 실행기와 등급별 스키마를 우회하는 길이 아니다. 계약 시험(`TestMCPToolContractTakesNoSQLAndNoToken`)이 보는 것(`sql`, `statement`, `token` 같은 이름의 입력이 없다)은 그대로 통과한다. REQ-596은 툴이 여섯에서 일곱이 되고, REQ-599에는 이 관계를 적는다. 툴은 목록에 언제나 있고(목록은 서버 설정이 아니라 정의로만 바뀐다, REQ-598), 그래프 저장소가 없는 서버는 `server.unavailable`로 답한다.
16. **직접 연결도 안내하되 무엇을 우회하는지 적는다.** 안내서에 Cypher 예시, 읽기 전용 FalkorDB 계정(`GRAPH.RO_QUERY`, `GRAPH.LIST`, `PING`만, 키 패턴 `%R~praxium_*`)의 만드는 법, 그리고 "직접 연결은 프락시움의 권한과 감사를 거치지 않는다"는 경고를 둔다. ACL 예시가 서버 버전에서 어떻게 먹는지는 확인하지 못했고(이 환경에서는 진짜 서버를 못 돌린다) 안내서가 만든 뒤에 시험하라고 적는다.
17. **진짜 서버로만 알 수 있는 것을 `praxium falkordb check`에 더한다**: 조상 레이블(`SET n:`A`:`B``)이 되는지, `GRAPH.RO_QUERY ... TIMEOUT ... --compact`로 노드가 그 레이블과 속성과 함께 풀리는지, 같은 명령이 쓰는 질의를 거절하는지. 가짜 서버가 `GRAPH.RO_QUERY`, 압축 응답, 이름 목록, 메타 노드의 읽기를 알고 판독기를 시험이 정할 수 있다(`SetReader`). 압축 응답의 노드, 관계, 경로의 형식은 문서에서 읽은 것이고 진짜 서버로 확인한 것이 아니다.

18. **복사하는 속성의 집합이 바뀌면 그래프를 처음부터 다시 만든다**(REQ-527). 내보내기는 변경 번호 뒤의 변경만 보내는데, 모델이나 오버레이가 속성의 민감도를 `open`에서 위로 올리는 일(`classifyOverlay`의 위험 등급 R1)은 객체를 바꾸지 않고 다시 만들기도 부르지 않아서, 이미 복사된 값이 그래프에 남는다. 저장소의 `max_sensitivity`를 내리는 것도 같고, 올리거나 속성을 낮추는 쪽은 값이 영영 들어오지 않는다. 고치는 길로 둘을 견줬다: (1) 복사 대상 속성 집합의 해시를 두고 바뀌면 다시 만든다, (2) 빠진 속성만 `REMOVE`한다. (1)을 골랐다. (2)는 속성의 이름과 타입과 상속을 모두 따라가야 하고 낮춘 쪽의 채움이 따로 필요하며 틀리면 값이 남는데, (1)은 한 규칙이다. 집합은 객체 타입과 링크 타입마다 속성 가운데 상한 이하인 것의 이름과 스키마 버전이고, 해시(`copied_hash`)는 PostgreSQL의 적재 기록이 아니라 그래프의 메타 노드가 가진다(마이그레이션이 없고, 그래프가 실제로 담은 것과 어긋날 수 없다). 증분 적재는 시작할 때 메타 노드를 한 번 읽어 해시를 견주고, 다르거나 메타 노드가 없거나 해시가 없으면(이 변경 전의 그래프) 한 번 다시 만든다. 값: 속성을 더하거나 빼는 모델 변경도 집합이 바뀌므로 다시 만들어진다. 큰 KG에서 이 비용은 모델이 바뀔 때만 든다(변경분 적재의 평소 비용은 그대로다). `reload_required`는 이제 "다음 적재가 다시 만든다"는 알림이다.

## 결과

- 서버가 글을 바꿔도 첫 적재와 다시 적재는 같게 동작한다. 글을 읽는 코드가 다시 들어오면 말이 없는 가짜 서버 스타일의 시험이 실패한다.
- 실수 `2.0`이 정수로 저장되지 않는다. 가짜 서버가 그 차이를 알아보므로 회귀는 시험에서 걸린다.
- 진짜 서버로만 알 수 있는 것은 `praxium falkordb check`의 결과로 확인하고, 그 결과를 안내서에 남긴다.
- 그래프의 모양이 계약이라 모양을 바꾸는 변경은 문서, 시험, 버전을 함께 고쳐야 통과한다.
- 그래프를 Cypher로 읽는 세 길(REST, MCP, 직접 연결)의 보장이 안내서의 표로 갈라져 있다. 직접 연결만 프락시움의 통제와 감사가 없다.
- 진짜 서버로 확인하지 못한 것: 6.x 스타일의 오류 글(지어 둔 것), `SET n:`A`:`B`` 문법, `GRAPH.RO_QUERY`의 `TIMEOUT`과 `--compact`를 같이 받는지, 압축 응답에서 노드와 관계의 풀기, 읽기 전용 ACL 예시. 모두 `praxium falkordb check`(마지막 둘은 안내서의 시험 절차)로 사내에서 확인한다.
- 모델이나 오버레이가 속성의 민감도를 올리면 다음 적재 때 그 값이 그래프에서 사라진다(시험이 확인한다). 해시가 없는 옛 그래프는 업그레이드 뒤 첫 적재에 한 번 다시 만들어진다.
- 이 변경이 바꾼 기존 시험은 MCP의 툴 목록을 여섯으로 못 박은 것들이다(`mcpapi`의 표 시험과 목록 시험, `contract`의 계약 파일 시험, `cmd/praxium`의 MCP 연결 시험). 단언을 지우거나 약하게 한 것은 없고 목록에 `kg_cypher`를 더했다. 시험 잠금은 ADR-0169 이후 꺼져 있어 `amends_tests`는 비어 있다.
