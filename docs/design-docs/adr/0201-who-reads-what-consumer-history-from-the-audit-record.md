---
title: ADR-0201 누가 무엇을 읽나 - 감사 기록의 읽기 줄에서 소비 이력을 합산하고 영향 분석, 읽히지 않는 것, 깜빡임, MCP 버전 표에 쓴다
kind: decision
status: active
enforced_by:
  - backend/internal/access/audit_reads_test.go
  - backend/internal/consumers/consumers_test.go
  - backend/internal/kgread/reads_test.go
  - backend/internal/mcpapi/readaudit_test.go
  - backend/internal/mcpapi/wire_test.go
  - backend/internal/httpapi/usage_rest_test.go
  - backend/internal/pgstore/audit_test.go
touches_protected:
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - harness/config/architecture.yaml
  - backend/internal/contract/planned/routes.json
  - docs/design-docs/adr/0177-definitions-lineage-rest-trace-and-what-depends.md
  - docs/design-docs/adr/0194-scoped-grants-and-the-durable-audit-record.md
updates_docs:
  - docs/design-docs/definitions-lineage.md
  - docs/design-docs/data-observability.md
  - docs/design-docs/access-control.md
  - docs/design-docs/kg-mcp.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/guides/operate-the-server.md
amends:
  - adr: "0194"
    what: 결정 9의 "일반 읽기는 쓰지 않는다"를 고쳐 KG를 읽는 호출의 성공마다 한 줄(`rest_read`, `mcp_read`)을 쓴다
  - adr: "0177"
    what: 결정 5가 미룬 `readers`를 영향 분석에 더한다
amends_tests: []
decision_hash: 23ce5913f6d4bee4
amended_by:
  - adr: "0209"
    what: 결정 1의 20만 줄 한도를 기록 종류마다 두고, 결정 2의 REST 읽기 줄을 모든 읽기로 넓힌다
---
# ADR-0201 누가 무엇을 읽나 - 감사 기록의 읽기 줄에서 소비 이력을 합산하고 영향 분석, 읽히지 않는 것, 깜빡임, MCP 버전 표에 쓴다

## 맥락

정의를 고치거나 소스가 망가지면 "누가 그것을 읽고 있나"에 답해야 한다(REQ-186). 지금은 `what-depends`가 영향받는 타입과 속성만 답하고, 읽는 쪽은 기록이 없었다. 계획의 공통 기반 결정 2는 읽는 쪽의 기록을 따로 만들지 않고 감사 기록(ADR-0194) 하나를 쓰라고 한다. REQ-189는 아무도 읽지 않는 것과 상태가 자주 바뀌는 것을, REQ-503은 MCP 버전 처리 표의 미확인 칸과 HTTP 수준의 시험을 요구한다.

## 결정

1. **새 표 없이 감사 기록을 읽는다.** 소비 이력은 요청 때 기간(`days`, 기본 30, 또는 `since`와 `until`)의 감사 기록 줄을 합산해서 만든다. `audit_record`는 `(action, seq)`와 `(at)` 인덱스가 있어서 한 종류의 줄을 기간으로 거르고 번호 아래로 한 쪽씩 읽는다(`AuditQuery.BeforeSeq`, 한 쪽 만 줄). 한 번에 읽는 줄은 20만이 한도이고, 넘으면 오래된 쪽을 자르고 응답이 `truncated`로 말한다. 읽기 줄은 모두 보존 기간(`-audit-retention-days`)에 묶이므로 이력은 그보다 멀리 가지 못한다. 요약 표(ADR-0013의 `usage_record`)는 두지 않는다: 줄이 작고 기간이 한정되며, 별도의 표는 보존·되돌리기·권한을 하나 더 만든다. 20만 줄을 넘는 규모에서 일 단위 집계 표를 더하고 읽는 쪽(`consumers.History`)은 그대로 둔다.
2. **읽기 줄의 모양.** 줄의 `detail.reads`는 `[{type, attributes}]`다(`access.ReadsDetail`: 이름은 모델의 이름이고, 정리하고 중복을 없애고 정렬하며, 타입 50개와 타입마다 속성 100개로 자른다). 값, 조건의 값, 객체 ID는 싣지 않는다. 쓰는 곳은 `mcp_read`(성공한 호출에만 `reads`가 있다), 새로 쓰는 `rest_read`(REST의 찾기·객체·이웃. 성공한 호출마다 한 줄, 거절은 쓰지 않는다), 저장한 질의 호출(`query_audit`의 `target_kind = saved_query`)이다. 자유 형식 문장은 문장을 저장하지 않으므로 타입을 모르고 소비 이력에는 개수(`ad_hoc_statements`)로만 잡힌다.
3. **읽었다는 것의 뜻.** 찾기는 이름을 준 타입과 결과의 타입과, 조건에 이름을 준 속성(그 타입에 있는 것만)이다. 객체 읽기는 객체의 타입과 값이 돌아온 속성이다(마스킹된 값은 읽지 않은 것이다). 이웃은 객체와 이웃의 타입이다. 이 계산은 `kgread.Result.Reads`이고 REST와 MCP가 같은 것을 쓴다.
4. **저장한 질의가 읽는 것은 문장에서 읽는다.** 타입 뷰의 이름(`PhysicalServer`는 `physical_server`)이 문장의 단어이면 그 타입을, 그 타입의 속성 이름이 단어이면 그 속성을 읽는다고 본다(문자열과 주석은 읽지 않는다). 다른 표의 같은 이름 컬럼까지 읽는다고 보는 쪽으로 틀린다. 이 틀림은 "영향받는다"를 더 넓게 말하는 쪽이고 "읽히지 않는다"를 덜 말하는 쪽이라 안전하다. 뷰 이름 규칙은 질의 스키마의 것과 같고 시험이 둘을 묶는다.
5. **계산은 `core.consumers`가 한다**(`core.kernel`, `core.model`, `core.access`만 읽는다). `Collect`가 기간을 읽어 `History`를 만들고, `ReadersOf`는 영향받는 타입과 속성 목록에서 소비 주체, 저장한 질의(불렸든 아니든), 그룹을 낸다. `UnreadOf`는 정의가 만드는 것(`lineage.Graph.Produced`)에서 읽히지 않은 것을 뺀다. 타입의 변경은 그 타입과 속성의 모든 읽기에, 속성의 변경은 그 속성의 읽기에만 닿는다.
6. **REST.** `GET /v1/usage-records`(소비 이력: 누가, 어느 경로로, 무엇을, 몇 번, 언제 처음과 마지막으로. 설계 문서가 이미 정한 이름), `GET /v1/unread-items`(읽히지 않은 타입·속성·피드. 속성은 읽힌 타입에서만 나온다. 피드는 그 타입과 채우는 속성이 모두 읽히지 않았을 때다), `GET /v1/kgs/{kg}/flapping-states`(깜빡임), `POST /v1/definitions-lineage/what-depends`에 `readers`(소비 주체, 저장한 질의와 그 질의가 기대는 그룹, 영향받는 이중화 그룹 타입과 읽는 쪽)와 요청의 `usage_days`. "그룹"은 `RedundancyGroup`의 하위 타입이다. 도출한 그룹이 정의 항목이 되면(ADR-0013) 그 규칙의 영향을 더한다.
7. **권한.** 소비 이력과 읽히지 않는 것은 `admin`과 `auditor`다(ADR-0194의 감사 기록과 같다. 이력은 계정마다 무엇을 봤는지를 말한다). `what-depends`는 읽는 역할이면 되고 `readers`는 `admin`과 `auditor`에게만 싣는다(`meta.readers_included`가 말한다). 감사 기록이 없는 서버(개발용)는 소비 이력 라우트가 `not_found`이고 `what-depends`는 `readers` 없이 답한다.
8. **깜빡임.** 변동 속성(상태)의 새 값마다 KG에는 짧은 표시(`value_mark`, 값의 해시)가 남는다(경량 변경 줄). 한 객체의 한 속성에서 표시가 둘 전의 표시와 같고 바로 전과 다르면 한 번 뒤집힌 것이다(A→B→A). 창 안에서 뒤집힘이 `min_flips`(기본 2) 이상이면 깜빡이는 상태다. 창은 최근 변경 `changes`개(기본 1000)나 봉인한 버전 `versions`개이고 한 번에 20만 줄까지 읽는다. 응답은 타입·속성별로 객체 수와 뒤집힘 수와 예시 객체 ID 몇 개를 주고 값은 주지 않는다(표시는 해시라 주지 않는다). 경량 변경 줄이 없는 저장소는 `server.unavailable`이다. 읽는 역할은 `operator`, `admin`, `auditor`다.
9. **MCP 버전 표(REQ-503).** 미확인 4행(N11, N12, N13, O5)은 실제 클라이언트로도 적합성 도구로도 확인하지 못했고 곧 그럴 길도 없다(도구의 안정판은 2026-07-28을 시험하지 않는다). 그래서 권고 값을 프락시움의 선택으로 정해 닫고, 도구가 나오면 다시 본다. 모든 행의 시험은 실제 HTTP 서버에 실제 클라이언트로 보내고(`newWireRig`), 응답은 바이트가 아니라 뜻(JSON 값)으로 비교한다. 표를 읽어 행 번호가 시험에서 빠졌는지 보는 시험이 표와 시험이 벌어지지 않게 한다.
10. **하네스.** 새 단위 `core.consumers`를 `architecture.yaml`에 등록하고 `adapter.http`가 읽을 수 있게 한다. 계획된 경로에서 `/v1/usage-records`를 뺀다. 마이그레이션은 없다.

## 이유

- 읽는 쪽의 기록이 둘이면 "누가 읽었나"의 답이 곳마다 다르다. 감사 기록 하나를 읽으면 보존, 권한, 변경 불가가 같이 온다.
- 읽는 곳마다 따로 세지 않고 읽기의 뜻(결정 3)을 `kgread`에 한 번만 두면 REST와 MCP가 같은 이력을 만든다.
- 문장을 읽어 저장한 질의의 읽는 것을 어림하는 것은 틀릴 수 있어도 틀림의 방향이 안전하고, 질의 계획에서 얻는 정확한 목록은 모델이 바뀔 때마다 다시 준비해야 해서 값이 크다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 읽기마다 일 단위 집계 표를 갱신(`usage_record`) | 읽기 경로마다 쓰기가 하나 더 들고, 보존·권한·되돌리기를 따로 정해야 한다. 규모가 한도에 닿을 때 더한다 |
| 질의 실행기가 읽은 뷰를 계획에서 받는다 | 실행기는 문장을 저장하지 않고 모델에 닿지 않는다. 정확하지만 큰 변경이다 |
| 읽기 줄을 쓰지 않고 호출 수만 센다 | 어느 타입과 속성인지가 없으면 영향 분석과 읽히지 않는 것에 답하지 못한다 |

## 결과

- REQ-186, 189(여유 0 그룹은 ADR-0199가 했다), 503을 닫는다.
- 못 한 것: 도출한 그룹 항목의 영향(항목이 없다), 자유 형식 문장의 읽는 타입, 사용자별 시계열, REST 읽기에 `kg_version`을 싣는 것(W3), 20만 줄을 넘는 창의 집계 표.
- 읽기가 많은 서버는 읽기 줄만큼 `audit_record`가 늘어난다. 보존 기간을 줄이면 소비 이력도 짧아진다(운영 안내에 적었다).
