---
title: ADR-0194 범위를 가진 권한 부여와 오래 남는 감사 기록
kind: decision
status: active
enforced_by:
  - backend/internal/access/grants_test.go
  - backend/internal/access/audit_test.go
  - backend/internal/identity/grants_test.go
  - backend/internal/httpapi/grants_rest_test.go
  - backend/internal/httpapi/audit_rest_test.go
  - backend/internal/kgread/grants_read_test.go
  - backend/internal/pgstore/audit_test.go
  - backend/internal/mcpapi/readaudit_test.go
  - backend/internal/queryexec/switches_test.go
  - backend/internal/ingestsvc/svc_hold_test.go
  - backend/cmd/praxium/grants_audit_test.go
touches_protected:
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-query-api.md
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/guides/operate-the-server.md
amends_tests: []
decision_hash: f429b8b8a845c7f4
amended_by:
  - adr: "0201"
    what: 결정 9의 "일반 읽기는 쓰지 않는다"를 고쳐 KG를 읽는 호출의 성공마다 한 줄(`rest_read`, `mcp_read`)을 쓴다
  - adr: "0204"
    what: 범위에 객체 조건(`object_conditions`)을 더한다
  - adr: "0207"
    what: 감사 기록에 작업 `graph_query`가 더해진다(질의의 해시와 행 수만, 값은 없다)
  - adr: "0208"
    what: 저장한 질의와 간선 정의의 승인 범위를 질의가 읽는 타입으로 정한다. 읽는 타입을 알 수 없으면 전체 범위의 승인자만 승인한다
  - adr: "0209"
    what: 결정 9의 질의 줄에서 내장 읽기의 문장을 감사 기록 표에서 뺀다
  - adr: "0212"
    what: 질의 끄기 목록이 여러 대에는 재시작해야 퍼진다는 결과(5초마다 다시 읽는다)
---
# ADR-0194 범위를 가진 권한 부여와 오래 남는 감사 기록

## 맥락

권한은 역할 8종만 판정했다(ADR-0044). 범위(어느 KG, 어느 항목)와 민감 등급의 상한이 없어서 승인자는 늘 전체 범위로 보였고(ADR-0175), 질의와 MCP는 모두 `open` 등급으로만 읽었고(ADR-0181, ADR-0190), 시크릿을 연 기록과 질의 감사는 구조화 로그 줄로만 남았다. 이 결정은 권한 장치를 하나 더 만들지 않고 **권한 부여 하나**로 이 셋을 풀고, 감사를 **추가만 되는 표 하나**에 남긴다(계획의 공통 기반 결정 1, 2).

## 결정

**1. 부여의 모양.** 부여 하나는 주체 × 역할 × 범위 × 등급 상한이다. 주체는 사용자나 서비스 계정 하나(이름)이고, 역할은 고정 8종 중 하나이며, 범위는 `kgs`(KG 이름이나 ID의 목록)와 `members`(정의 항목의 소속: `source`, `type`, `layer`, `mapping`과 그 ID의 목록)이고, 등급 상한 `max_grade`는 `open`(기본), `restricted`, `confidential` 중 하나다. 그 밖에 사유, 부여한 사람과 시각, 만료 시각(선택), 회수한 사람과 시각, 범위 한정 위임을 위한 필드 `delegate`(`grantable_roles`)를 가진다. `delegate`는 저장만 하고 효력이 없다(REQ-235: 필드는 지금 두고 구현은 클로즈드 베타). 그룹과 "로그인한 모든 사용자"는 SSO(REQ-160)와 함께 온다. 이 결정에 없다.

**2. 범위의 종류.** 세 가지다. 배포 전체는 `kgs`와 `members`가 둘 다 비어 있는 것이다. KG 범위는 `kgs`에 이름을 적는 것이고 읽기에만 효력이 있다(정의, 소스, 권한 부여는 배포에 하나라서 KG를 보지 않는다). 정의 항목의 소속 범위는 `members`다: 읽기는 `type`과 `layer` 항목을 쓰고(객체 타입 선택자, 하위 타입 포함), 정의 작업(수정, 승인, 실행, 점검)은 `source`, `type`, `mapping` 항목을 쓴다. `admin`과 `auditor`는 `members`를 가질 수 없고(언제나 전체), `ingester`는 `source` 항목만 가지며 읽기와 등급이 없다.

**3. 겹칠 때 규칙: 허용만 있고 합집합이다.** 한 주체의 한 역할에서 효력이 있는 부여(회수하지 않았고 만료하지 않은 것)가 여럿이면 범위는 그 합집합이고, 한 객체의 등급 상한은 그 객체를 덮는 부여들의 상한 중 가장 높은 것이다. 거절하는 부여는 없다. 객체 조건(`scope_keys`)은 없다: 행 단위 범위의 방법은 정해지지 않았고(ADR-0080), 부여는 객체 조건을 가질 수 없다(REQ-165는 그대로 예정이다).

**4. 부여가 없으면 지금처럼 동작한다.** 기준은 주체와 역할마다다. 그 주체의 그 역할에 대한 부여 기록이 **하나도 없으면** 그 역할은 지금처럼 배포 전체이고 등급은 `open`이다. 기록이 하나라도 있으면(회수했거나 만료한 것도 센다) 그 역할의 범위는 효력 있는 부여의 합집합뿐이다. 회수가 범위를 도로 넓히지 못하게 하려는 것이다. 부여는 역할을 새로 주지 못하고 주체가 가진 역할의 범위와 등급만 정한다(부여를 만들 때 주체가 그 역할을 가졌는지 본다). 토큰이 가진 역할은 그대로 토큰의 역할과 소유자의 역할의 교집합이다(ADR-0044).

**5. 판정은 서버의 한 곳이다.** `access.Standing`(주체의 부여 목록, 역할, 시각에서 계산하는 순수한 값)이 읽기 접근(KG마다 `(타입 선택자, 상한)` 목록), 질의가 쓰는 등급, 승인자의 범위, 소속 하나가 역할의 범위에 드는가를 답한다. 역할 판정(`Authorizer`)은 `GrantAuthorizer`가 감싸서, 대상(`Target`)이 `source`, `type`, `mapping`과 ID를 가지면 범위를 본다. 거절은 `forbidden.scope`다. 부여 저장소가 응답하지 못하면 거절하고 `unavailable.degraded`다(닫힌 쪽). 판정에 클라이언트가 보낸 값은 쓰지 않는다.

**6. 쓰는 곳.**

| 곳 | 하는 일 |
|---|---|
| 정의 승인(REQ-163, 221) | `Policy.ApproverScopes`를 승인자의 `approver` 부여에서 만든다. 부여가 없으면 nil(전체), 있으면 그 `members`의 합집합이다(빈 범위의 부여가 하나라도 있으면 전체). 범위 밖 항목이 있으면 지금의 `out_of_scope` 거절이다 |
| 읽기(REQ-162, 502) | `kgread.Service`가 요청의 KG로 `Standing`을 풀어 읽기 필터를 만든다. 일치하는 부여가 없는 타입의 객체는 찾기와 이웃에 나오지 않고(읽기), 상한을 넘는 속성은 마스킹된다. REST와 MCP가 같은 서비스를 쓴다. MCP는 그 위에 설정의 상한(`-mcp-max-sensitivity`, 기본 `open`)을 한 번 더 씌운다: 호출자의 등급은 둘 중 낮은 쪽이다 |
| 질의 실행기(ADR-0181) | 호출자의 등급은 그 KG에서 모든 타입을 읽을 수 있는 부여의 가장 높은 상한이다(`Config.QueryGrade`는 KG를 받는다). 타입으로 좁혀진 읽기 부여만 가진 주체는 SQL 질의를 못 하고 `permission.not_in_scope`이다(질의 스키마는 타입으로 거르지 않는다) |
| 시크릿(REQ-212) | 복호화는 소스에 접속하는 쪽(`auditedOpener`)만 하고 모든 열기(허용과 거절)를 감사 기록에 남긴다. 기록을 쓰지 못하면 연 값을 닫고 거절한다 |
| 소스 푸시(REQ-234) | `ingester`의 `source` 범위 밖의 소스에는 푸시하지 못한다 |

**7. 부여와 회수 REST.** `GET /v1/grants`(`admin`, `auditor`), `POST /v1/grants`(`admin`), `POST /v1/grants/{grant_id}:revoke`(`admin`). 부여하고 회수할 수 있는 사람은 `admin`뿐이다(`delegate` 구현 전까지). 만들 때는 `Idempotency-Key`가 필요하다. 회수한 부여는 지우지 않는다. 사용자와 서비스 계정을 비활성화해도 부여는 남는다. 감사 기록에 `grant_created`, `grant_revoked`가 남는다.

**8. 감사 기록.** 추가만 되는 표 `audit_record`(마이그레이션 `0019`)다. 줄마다 순번, 시각, 행위자와 종류, 작업(`action`), 대상 종류와 ID, KG, 결과(`allowed`, `denied`, `ok`, `refused`, `failed`), 추적 ID, 상세(JSON, 값이 아닌 ID와 건수)를 가진다. 데이터베이스가 고치기와 지우기를 거절한다(트리거). 보존 기간이 지난 줄만 서버의 보존 작업이 지우고(`-audit-retention-days`, 기본 1095일), 그 일은 기록에 남는다. 읽기는 `GET /v1/audit-records`(`admin`, `auditor`)이고 `action`, `actor`, `target_id`, `outcome`으로 거른다. 시크릿 값, 토큰, 비밀번호는 어떤 줄에도 쓰지 않는다: 상세의 키 이름과 토큰 모양의 글자를 걸러 내는 마지막 방어선이 있다(호출하는 쪽도 값을 넘기지 않는다). 기존 구조화 로그 줄은 그대로 두고 같은 일을 표에도 쓴다. 메모리와 파일 저장소는 개발용이어서(ADR-0080) 프로세스 안에 100000줄까지만 두고, 서버는 시작할 때 그렇다고 알린다.

**9. 쓰는 사건.** 부여와 회수, 사용자·서비스 계정·토큰의 변경(`principal_created`, `principal_disabled`, `token_issued`, `token_revoked`), 정의의 변경·승인·병합·리버트(REST가 `c.audit`로 쓰던 모든 줄), 시크릿의 등록·새 버전·폐기·변경·삭제와 복호화(`secret_opened`), 질의(`query_audit`: 호출자, 경로, 문장의 해시, 행 수, 걸린 시간, 결과, 등급), 운영자가 질의를 끄고 켜는 일(`query_switched`, `query_restored`), MCP의 읽기(`mcp_read`: 토큰 ID, 추적 ID, KG, 툴, 건드린 객체 타입, 호출자가 이름으로 댄 객체 ID, 결과 수, 잘림 여부, 버전, `clientInfo`, 걸린 시간, 마스킹된 속성 수. 필터 조건의 값과 속성 값은 쓰지 않는다), 시크릿으로 소스를 멈추고 푸는 일(`secret_sources_held`, `secret_sources_released`), 시크릿 교체 알림(`secret_rotation_due`). 일반 읽기와 로그인 실패는 쓰지 않는다(양이 많다. 로그 줄만).

**10. 운영 REST.** 질의 끄기: `GET, POST /v1/query-switches`와 `POST /v1/query-switches/{switch_id}:restore`(`operator`, `admin`). 저장한 질의의 ID나 문장의 해시로 끄고, 실행기가 다음 호출부터 거절하며(거절도 감사에 남는다), 실행 중인 호출은 취소한다. 시크릿 유출 의심: `POST /v1/secrets/{secret_id}:hold-sources`와 `:release-sources`(`operator`, `admin`). 그 시크릿을 쓰는 소스를 한 번에 멈추고(새 실행은 `ingest_source_held`, 도는 실행은 취소), 푸는 일은 따로다. 멈춤은 다시 시작해도 남도록 저장소에 둔다. 이전 버전으로 되돌리는 일은 새 버전을 폐기하는 기존 경로다(`versions/{n}:retire`). 값은 어떤 응답에도 없다.

**11. 시크릿의 교체 알림(REQ-213).** 시크릿에는 버전이 있고 교체는 새 버전을 넣는 것이다. 만료는 현재 버전의 나이로 센다: 설정(`-secret-rotation-days`, 기본 90일, 0은 끔)을 넘으면 `overdue`, 14일 안에 닿으면 `due_soon`이다. 시크릿의 보기에 `rotation`(상태, 기한)이 들어가고, 서버가 하루에 한 번 살펴 `secret_rotation_due` 줄을 감사 기록에 쓴다(이벤트 스트림이 main에 없으므로 감사 기록과 시크릿 목록이 문제 목록의 자리다. 스트림이 들어오면 같은 사건을 이벤트로도 낸다).

**12. REST 호출 한도(REQ-513).** 계정별 한도(`kgread.AccountLimits`)는 MCP에 쓰이고, REST에 거는 일은 feat/events-rest(ADR-0184)에 있다. 이 결정은 건드리지 않는다.

## 이유

- 승인 범위, 등급 상한, 시크릿 권한이 각자 장치를 가지면 같은 사람에 대한 답이 곳마다 달라진다. 부여 하나에서 계산하는 순수한 값(`Standing`)이면 한 시험으로 모든 곳의 답을 고정한다.
- "기록이 없으면 지금처럼"으로 역할만 쓰는 설치는 아무것도 바뀌지 않고, "기록이 있으면 부여만"으로 한 번 좁힌 범위가 회수로 넓어지지 않는다.
- 감사 기록은 로그 줄과 달리 질문(누가 이 시크릿을 열었나)에 답해야 하므로 표이고, 데이터베이스가 고치기를 거절해야 "추가만"이 약속이 아니라 성질이 된다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 부여가 역할도 준다 | 역할을 바꾸는 길이 없는 지금(ADR-0044)의 구조를 둘로 가른다. 부여는 범위만 정한다 |
| 부여 저장을 새 표로 | 신원 저장소(ADR-0044)가 이미 세 구현과 적합성 시험을 가진다. 종류만 하나 더하면 파일과 PostgreSQL이 같은 규칙을 갖는다 |
| 요청마다 부여를 캐시 | 회수가 늦게 반영된다. ADR-0044와 같이 요청마다 읽는다(주체 하나의 기록 하나) |
| 감사를 KG의 변경 시퀀스에 넣기 | KG의 되돌리기와 버전 규칙에 섞인다. 감사는 되돌려지면 안 된다 |
| 타입으로 좁힌 부여를 SQL에도 적용 | 질의 스키마는 (KG, 등급)이다(ADR-0080). 타입별 뷰 집합은 없다. 못 지키는 것을 지키는 척하지 않고 거절한다 |

## 결과

- REQ-161, 162, 163, 165(객체 조건은 예정으로 둔다), 234, 235, 212, 502, 514, 586, 210, 213, 217을 이 결정으로 닫거나 줄이고 요구사항 문서에 남은 것을 적는다.
- 마이그레이션 `0019_audit_record.sql`을 더한다. 마이그레이션 번호는 빈틈이 없어야 해서(`pgconn`의 적재기가 확인한다) 지금 마지막 번호 `0018` 다음인 `0019`를 쓴다. 다른 작업이 먼저 합쳐지면 그 뒤 번호로 바꾼다.
- 못 한 것: 객체 조건(REQ-165), 그룹과 "모든 사용자" 주체, `delegate`의 효력, `model_steward`의 층 범위 판정, `layer` 항목으로 승인 범위를 좁히는 일, 부여의 캐시.
- 또 못 한 것: 푸시 수집 경로가 없어서 `ingester`의 범위 판정을 거기에 거는 일(REQ-234), REST의 계정별 한도(REQ-513, ADR-0184가 합쳐지기 전이라 건드리지 않았다), REST 읽기의 대량 사용 기록(REQ-164), 끈 질의 목록을 서버 여러 대에 바로 퍼뜨리는 일(재시작하면 반영된다. 소스 중단은 몇 초 안에 퍼진다), 파일과 메모리 저장소의 오래 남는 감사 기록.
