---
title: REST API 설계 — 계약이 먼저, 일관된 형식, 로그인, 계약을 지키는 장치, CLI
kind: guide
status: active
follows:
  - docs/design-docs/adr/0016-frontend-separate-rest-api-contract.md
---
# REST API 설계

화면은 이 리포지토리의 `apps/web`에 있지만 화면만 다시 만들기 쉽게 지켜요(ADR-0069). 그래서 백엔드와 화면은 **REST API의 계약(OpenAPI 문서) 하나로만** 만나요. 이 문서는 계약 전체에 적용되는 규칙을 적어요. 자원과 경로의 목록은 [모델·수집·실행·정의](rest-api-resources-data.md), [KG·관측·역량 질문·권한·기반](rest-api-resources-graph.md), [추가 기능의 경로](rest-api-resources-additions.md)에, 기능마다 경로가 있는지를 확인하는 표는 [기능별 경로](rest-api-feature-routes.md)에, 처음부터 끝까지 살펴보는 예시 3개는 [예시 3개](rest-api-walkthroughs.md)에 있어요. 결정은 ADR-0016에 있어요. **예정(ADR-0080)에서 질의 경로가 바뀌어요**: 지금 경로(KG 목록과 단건, 객체 목록, 객체 상세, 이웃)는 남고 내부만 내장 읽기(찾기, 객체 읽기, 이웃)로 바뀌어요. 새로 생기는 경로(도달 집합, 스키마 설명, 저장한 질의의 실행, 임의 질의)의 이름만 구현할 때 정해요([질의 실행기와 읽기의 세 경로](query-execution.md) 4절).

> **계약은 이제 `backend/internal/contract/openapi/parts`의 조각으로 있고 병합한 `openapi.json`이 서버에 내장돼요(ADR-0024). 경로와 필드가 이 문서와 다르면 계약이 맞아요. 이 문서의 경로 중 알파에 있는 것은 24개이고 나머지는 `planned/routes.json`에 단계와 함께 있어요.** 이 문서는 OpenAPI 문서를 작성하는 사람이 규칙과 자원 목록을 혼동하지 않게 하려는 설계예요. 경로는 `/v1/...`로 적어요.

백엔드는 제품 수준으로 설계하고 구현하고, 화면은 알파에서 기능을 확인할 수 있는 만큼(웹 화면)만 만들며 UX와 UI는 클로즈드 베타에서 제대로 해요.

## 1. 목적과 다루는 질문
- 화면 개발자가 이 문서만 보고 어떤 경로를 어떤 형식으로 호출하고, 무엇이 반환되고, 잘못 호출하면 무엇이 오는지 알 수 있어야 해요.
- 백엔드 구현자가 이 문서만 보고 OpenAPI 문서를 쓸 수 있어야 해요. 모든 경로가 같은 규칙을 따라야 하니까 규칙이 먼저예요.
- 인계 문서(from-terrarium) 6절의 쟁점 '사'에는 직접 답하지 않아요. 화면과 백엔드 사이의 경계를 정해요.

## 2. 개요

```
 화면(apps/web)        CLI 클라이언트        다른 시스템       에이전트
 계약에서 생성한 클라이언트  (API를 그대로 호출)  (서비스 계정)     (읽기 전용 MCP)
        │                     │                  │               │
        └──────── REST API: /v1/... (OpenAPI 계약) ──────────────┤ MCP 서버
                              │                                   │
                 ┌────────────┴───── 같은 유스케이스(use case) ─────┘
                 │  권한 판단 한 곳 · 응답 엔벨로프 · 사전 정의 질의 12종 · 정의 쓰기
                 └── 코어 ── 스토리지(PostgreSQL) · 질의 엔진 · 워커 · 수집기
```

| 항목 | 요약 |
|---|---|
| 계약 | OpenAPI 문서. 이 리포지토리에 있고 서버가 계약과 일치하는지 검사해요 |
| 버전 | 경로 맨 앞의 메이저 버전(`/v1`). 같은 메이저 버전 안에서는 추가만 해요 |
| 경로 구조 | KG에 속한 것은 `/v1/kgs/{kg}/...`(`main`은 운영 KG). 정의, 권한 부여, 시크릿, 운영은 `/v1/...` 바로 아래 |
| 형식 | 복수형 자원, JSON, `snake_case`, 페이지네이션은 `limit`과 `cursor`. 액션은 `POST /v1/.../{id}:액션` |
| 응답 | `data`와 `meta`. 엔벨로프는 사전 정의 질의의 엔벨로프와 같아요 |
| 쓰기 | 정의는 브랜치 안에서만. `Idempotency-Key`와 `ETag`/`If-Match` |
| 오래 걸리는 작업 | 202와 작업 자원 |
| 오류 | 표준 형식의 문제 상세 본문(JSON). 안정된 `code`. 메시지 문구는 화면이 만들어요 |
| 로그인 | 토큰을 검증만 해요. 세션이 없어요 |
| 자원 | 9개 그룹 |

## 3. 형식 규칙
각 규칙에 규칙, 이유, 짧은 예시를 적어요. 예시는 가상의 값이에요.

### 3-1. 이름과 값
**규칙.** 경로는 복수형 자원 이름이고 여러 단어는 하이픈으로 이어요(`/v1/object-types`). 필드 이름과 열거형 값은 `snake_case`예요. ID는 내부 구조를 해석하지 않는 불투명한 문자열이에요. 사람이 만들고 번호가 붙는 것은 접두사가 붙은 글자예요: 제안 `P-000001`, 브랜치 `B-000001`, 수집 실행 `R-000007`, 트라이얼 `T-000003`(저장은 정수 그대로이고 표면만 글자예요. 번호만 쓰면 404 `not_found.resource`. ADR-0253). 요청의 `kg`는 별칭, 이름, 번호를 모두 받고, 응답은 KG 자원에 `id`와 `alias`를, KG를 가리키는 다른 응답에 `kg`(번호)와 `kg_alias`를 줘요. 시각은 UTC 표준 표기(RFC 3339, `Z`로 끝남)예요. 경로의 하이픈 표기는 계약 품질 검사(5-3)가 확인해요. KG에 속한 것(객체, 링크, 질의, 변경, 버전, 충족률, 헬스 상태, 재수집)의 경로는 `/v1/kgs/{kg}/...`이고(3-15), 액션은 자원 뒤에 콜론으로 적어요(3-8).
**이유.** 이름이 경로마다 다르면 화면이 경로마다 예외 처리를 해야 해요. ID를 해석해서 쓰면 ID의 구조가 계약이 돼 버려요. 예: `{"object_id": "obj_7f3a", "created_at": "2031-04-02T09:30:00Z", "result": "degraded"}`

### 3-2. 응답 엔벨로프
**규칙.** 모든 성공 응답은 `data`와 `meta`를 가져요. `meta`의 필드는 사전 정의 질의의 엔벨로프(ADR-0010, [KG 질의](kg-queries.md))를 그대로 써요. 목록이 아닌 단순한 자원은 `meta`가 작아도 되지만 필드 이름은 같아요.
**이유.** KG에서 온 응답은 어느 시점까지 반영했는지, 얼마나 오래됐는지, 근거가 무엇인지, 잘렸는지를 항상 알려야 해요. REST와 MCP가 같아야 하고요(3-12).

| `meta`의 필드 | 의미 |
|---|---|
| `as_of` | `kg`(KG의 ID), `kg_alias`(KG의 별칭이거나 null), `generation`(세대. 3-15), `change_seq`, `sealed_version`(있으면), 고정돼 있으면 `pinned`(고정한 버전과 이유), `volatile_as_of`(`current` 또는 `omitted`) |
| `served_by` | 응답한 역할(`api_sql`, `engine`) |
| `freshness` | 응답에 사용된 소스 중 가장 나쁜 값: `worst_source_id`, `oldest_age_seconds`, `state` |
| `evidence` | `min_grade`, `counts`(`fact`, `assumed`, `unknown`), `kinds`, `observation_age_seconds` |
| `result_complete` | `total`, `total_relation`, `returned`, `truncated`, `reason`, `next_cursor`, `has_more` |
| `hidden` | 숨겨진 객체가 있는지 여부. 범위가 전체인 주체에게는 `hidden_passed_count`(경유한 수)와 `hidden_reached_count`(도달한 수)를 주고, 그 밖의 주체에게는 있음/없음만 줘요(설정으로 수를 공개할 수 있어요). 내용은 없어요 |
| `health_hint`, `model_limits`, `warnings` | 사용된 것 중 헬스 상태가 나쁜 것(ADR-0013), 이 응답이 알 수 없는 것, 경고 |
| `allowed_actions` | 자원 응답에서만. 지금 이 주체가 이 자원에 할 수 있는 액션(4절) |
| `trace_id` | 트레이스 ID(3-14). 헤더에도 실려요 |

```json
{"data": [{"object_id": "obj_7f3a", "object_type": "Server", "display_name": "srv-0417"}],
 "meta": {"as_of": {"kg": "kg_main_01", "kg_alias": "main", "generation": 1, "change_seq": 88231, "sealed_version": "kv_0192", "pinned": null, "volatile_as_of": "current"},
          "served_by": {"role": "api_sql"}, "freshness": {"worst_source_id": "src_inventory", "oldest_age_seconds": 5400, "state": "fresh"},
          "evidence": {"min_grade": "assumed", "counts": {"fact": 11, "assumed": 1, "unknown": 0}},
          "result_complete": {"total": 12, "returned": 12, "truncated": false, "next_cursor": null, "has_more": false},
          "hidden": {"has_hidden": false}, "trace_id": "tr_5c1e"}}
```

KG와 무관한 자원(예: 작업)의 `meta`에는 `as_of`와 `freshness` 같은 KG 필드가 없어요. 필드가 없는 것과 값이 비어 있는 것은 달라요. **수를 반환하는 모든 필드**(`total`, `counts_by_*`, `groups_touched`, `would_die_count`, `subtree_size`, `link_counts`, 충족률의 분모, `kg_changed`의 타입별 수 등)은 "숨겨진 것을 뺀 수"예요. 그래서 범위가 좁은 주체가 수의 차이로 다른 객체의 존재를 알아낼 수 없어요(ADR-0012).

### 3-3. 페이지네이션
**규칙.** 목록은 키 기반이에요. 요청에 `limit`(기본 100, 상한 1,000은 기본값(설정))과 `cursor`, 응답의 `meta.result_complete.next_cursor`가 다음 페이지의 키예요. 페이지 번호와 건너뛰기(offset)는 없어요. `cursor`는 불투명한 문자열이고 `kg`, `generation`, `change_seq`, 정렬 키(객체는 객체 ID이고 엔진의 내부 번호가 아니에요)를 포함해서, 페이지를 넘기는 도중에 변경이 들어와도 같은 위치에서 이어져요. 세대가 달라진 `cursor`는 `conflict.generation_changed`(409)로 거절해요(3-15). 큰 응답은 건수와 그룹별 요약을 먼저 주고(`shape=summary`가 기본) 개별 항목은 `shape=items`로 받아요.

**목록은 `data` 배열 하나이고 목록 말고 있던 것은 `meta`로 가요(ADR-0253).** 객체 찾기의 `counts_by_type`, 이웃의 `object`와 `groups`, 일괄 읽기의 `not_found`, 질의 실행의 `columns`와 `elapsed_ms`처럼 행이 아닌 것은 `data`에 섞지 않고 `meta`에 둬요. 모든 목록은 `ETag`를 주고 `If-None-Match`가 맞으면 `304`예요. 병합 대기열, 흔들림 목록, 데이터셋 후보도 같은 쪽 넘기기를 해요.

**모든 목록이 같은 메타를 줘요(ADR-0223).** `meta`는 `trace_id`, `result_complete`, 그리고 범위 때문에 가려진 것이 있을 때의 `hidden`이에요. `has_more`는 다음 페이지가 있을 때만 true이고 `next_cursor`가 있을 때와 같아요. 개수를 세는 데 비용이 드는 목록(동기화 실행, 레코드 문제, 이벤트, 지표 점, 타임라인)은 `total`이 null일 수 있고, `total=true`로 요청한 목록에서만 세어 줘요(계약의 `PageComplete`). 그 밖의 목록은 `total`이 항상 숫자예요(`ResultComplete`). **`total`은 `total_cap`(서버 설정, 기본 10,000)까지만 정확해요(ADR-0241).** `total_relation`이 `eq`이면 정확한 개수이고, `gte`이면 그 이상이에요(상한까지만 세고 멈춘 값이라서 `total`은 상한과 같아요). 검색 엔진의 "10,000+"와 같은 약속이에요. 상한은 `GET /v1/capabilities`의 `limits.total_cap`으로 알아요. `find`의 `counts_by_type`은 요청할 때만 와요(`shape=summary`이거나 `counts_by_type=true`). 타입별 개수도 각각 상한까지만 세고 `count_relation`이 붙어요. 객체 목록의 `limit`는 목록마다 같은 상한을 쓰고, 한 번에 여러 객체를 읽을 때는 `objects:batch-get`(최대 100개)을 써요.
**이유.** 변경이 계속 들어오는 KG에서 offset은 항목을 빠뜨리거나 겹쳐요.
```
GET /v1/kgs/main/issues?limit=2&filter[status][in]=open,in_progress
→ {"data": [{"issue_id": "iss_01"}, {"issue_id": "iss_02"}], "meta": {"result_complete": {"returned": 2, "next_cursor": "c_9aF2"}}}
GET /v1/kgs/main/issues?limit=2&cursor=c_9aF2&filter[status][in]=open,in_progress   (같은 필터링과 정렬을 다시 보내요)
```

### 3-4. 필터링, 정렬, 필드 선택 (고정 문법)
**규칙.** 필터링은 `filter[<필드>][<연산>]=<값>`이고, 연산은 `equals`, `in`, `prefix`, `range` 4가지뿐이에요(`find`의 연산과 같아요). `in`의 값은 쉼표로 구분하고, `range`는 `from..to`(한쪽을 비워도 돼요)예요. 정렬은 `sort=<필드>,-<필드>`(마이너스가 내림차순)이고 마지막에 ID가 붙어 순서가 확정돼요. 응답에 포함할 필드는 `fields=<필드>,<필드>`로 골라요. **자원마다 필터링할 수 있는 필드와 정렬할 수 있는 필드의 목록이 계약에 고정돼 있어요.** 목록 밖의 필드, 모르는 연산, 식(`and`/`or`)은 거절해요(`invalid_input.filter_field_unknown`, `invalid_input.filter_op_unknown`). 같은 필드에 필터를 둘 지정하면 AND로 적용해요. 숨겨진 속성으로 필터링하면 거절해요(ADR-0012).

**모든 목록은 필터, 정렬, 필드 선택, 총 개수를 계약에 선언해요(ADR-0223).** 하나를 지원하지 못하는 목록(작게 닫힌 카탈로그, 시간 순서로만 나오는 이벤트 같은 것)은 그 경로의 `x-list-exempt`에 이유를 적어요. 하네스 린트(`API019`)가 선언도 이유도 없는 목록을 거절하고, 선언한 것을 이유로 다시 면제하는 것도 거절해요. 찾기(`POST /v1/kgs/{kg}/objects:search`)는 `sort`로 객체 ID, 표시 이름, 객체 유형, 또는 후보 유형이 모두 갖는 속성으로 정렬하고(`invalid_input.sort_field_unknown`, 가려진 속성이면 `permission.hidden_attribute`), `fields`로 고른 속성을 항목에 `attributes`로 붙여 줘요. 값은 객체 하나 읽기와 똑같이 등급 한도 위에서는 가려져요. 객체 하나씩 읽는 N+1 호출은 `POST /v1/kgs/{kg}/objects:batch-get`으로 바꿔요.
**이유.** 열린 질의 언어로는 비용과 권한을 통제할 수 없어요. 고정 문법이면 계약이 모든 경우를 적을 수 있어요.

```
GET /v1/kgs/main/issues?filter[kind][equals]=duplicate_key&filter[status][in]=open,in_progress&filter[last_seen_version][prefix]=kv_01&sort=-last_seen_version&fields=issue_id,kind,status
```

### 3-5. 사전 정의 질의는 POST의 "질의" 자원
**규칙.** 입력이 커서(객체 목록, 필터링, 범위) URL에 담을 수 없는 읽기는 POST로 받아요: 객체 찾기는 `POST /v1/kgs/{kg}/objects:search`, 나머지 사전 정의 질의는 `POST /v1/kgs/{kg}/queries:<질의 이름>`이에요. 객체 하나는 `GET .../objects/{id}`, 이웃은 `GET .../objects/{id}/links`, 건강은 `GET /v1/kgs/{kg}/health`가 해요. 같은 일을 하는 경로는 하나뿐이에요(ADR-0253). 이 POST는 상태를 바꾸지 않아요. 계약에 "안전함(`x-safe: true`)"이라고 표시하고(OpenAPI에는 이 표시가 없어 확장 필드로 둬요), `Idempotency-Key`를 받지 않아요. 부작용이 없어 다시 보내도 돼요. 간단한 `get`과 `find`는 GET도 제공해요. 응답은 3-2의 엔벨로프예요.
**이유.** URL은 길이 제한이 있고 로그에 남아요. 상태를 바꾸지 않는다는 것을 표시해야 클라이언트와 중간 장치가 재전송해도 안전한지 알 수 있어요.

```
POST /v1/kgs/main/objects:search
{"object_type": "Server", "text": "srv-04", "limit": 50}
→ 200 {"data": [{"object_id": "obj_7f3a", ...}], "meta": {"counts_by_type": [...], "result_complete": {...}}}

GET /v1/kgs/main/objects/obj_7f3a?include=attributes,link_counts       (한 객체)
GET /v1/kgs/main/objects/obj_7f3a/links?max_steps=1&filter[direction][equals]=out   (이웃: `data[]`와 `meta.groups`)
```

### 3-6. 쓰기: 브랜치 안에서만, 멱등성 보장, 낙관적 동시성 제어
**규칙.**
- 정의를 수정하는 모든 작업은 브랜치 안에서 해요. 메인 브랜치를 직접 수정하는 경로는 없어요(ADR-0245: 소스와 매핑도 다른 정의와 같은 흐름으로 써요. 종류마다 `POST|PUT|DELETE /v1/<모음>`이고 여러 개는 `POST /v1/proposals`예요. 검토를 줄이는 길은 서버 정책 `solo_approval`뿐이에요. [정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 1절). 생성은 POST, 부분 수정은 PATCH(`application/merge-patch+json`, 보낸 필드만 바꿔요), 삭제는 DELETE예요. 여러 항목을 한 번에 쓰는 경로는 `POST /v1/branches/{branch_id}/items:batch`예요(한 `Idempotency-Key`, 항목마다 `If-Match`. 전부 성공하거나 전부 실패해요. 가정).
- **멱등성 보장.** 생성과 액션의 POST는 `Idempotency-Key`를 받아요. 클라이언트가 만든 고유한 문자열이에요. 같은 키와 같은 본문이면 처음 응답을 그대로 다시 줘요(`Idempotent-Replayed: true`). 같은 키에 다른 본문이면 거절해요(`conflict.idempotency_key_reused`). 같은 키의 요청이 아직 처리 중이면 `conflict.request_in_progress`예요(이 코드는 이때만 쓰고, 다른 본문은 `conflict.idempotency_key_reused`예요). 키는 정해진 기간(가정) 보관해요. 예정(ADR-0058): 점검, 소스 탐색, 미리 보기의 응답은 소스의 값이 들어 있어 이 저장소에 보관하지 않아요. **키는 안전하지 않은 모든 POST에서 필수예요**(계약에서 `required: true`). 서버는 한 곳에서 인증과 능력 확인 뒤, 본문을 읽기 전에 확인하고 키 없는 호출을 거절해요(`invalid_input.idempotency_key_required`, ADR-0241). 안전한 POST는 계약의 허용 목록(`safe_posts`)에 있는 것뿐이에요. 본문의 id로 중복을 거르는 수집 입구 둘(봉투 받기는 `capture_id`, 변경 이벤트 받기는 변경마다 `event_id`가 필수)과, 머리글의 `Webhook-Id`로 중복을 거르는 받는 웹훅의 입구(`:receive`, ADR-0256)는 키를 받지 않아요(`own_id_posts`). `x-safe`는 연산이 스스로 선언하지 않고 이 목록에서 정해져요. 알려진 한계: 키 저장소는 프로세스마다 따로라 서버가 여러 대이면 재생이 공유되지 않아요.
- **낙관적 동시성 제어.** 항목을 읽으면 `ETag`(그 버전의 식별자, 항목의 버전 해시에서 만들어요)가 와요. PATCH, DELETE, 항목을 바꾸는 액션은 `If-Match`를 보내야 해요. 없으면 428(`invalid_input.precondition_required`), 일치하지 않으면 412(`conflict.version_mismatch`)예요. 412의 본문에 `current_etag`와 바뀐 필드가 있어 화면이 다시 읽고 병합한 결과를 보여 줄 수 있어요.
동시 수정을 막는 값은 네 가지이고 각각 맡은 자리가 달라요(ADR-0245).

| 값 | 어디에 | 무엇을 지키나 |
|---|---|---|
| `If-Match` 머리글 | 항목 하나를 바꾸는 `PUT`, `PATCH`, `DELETE`와 항목의 액션 | 읽은 항목의 `ETag`와 같을 때만 바꿔요. 다르면 412 |
| 본문의 `if_match` | `POST /v1/proposals`와 `items:batch`의 항목마다 | 한 요청의 여러 항목을 각각 읽은 리비전에 묶어요. 다르면 412 |
| `expect_version` | `POST /v1/branches/{id}/items:batch`의 본문 | 브랜치 전체가 읽은 버전 그대로일 때만 고쳐요 |
| `content_hash` | 제안의 승인과 병합 | 승인한 내용과 병합하는 내용이 같음을 지켜요. 내용이 바뀌면 승인이 무효예요 |

**이유.** 네트워크 때문에 같은 요청이 두 번 갈 수 있고, 두 사람이 같은 항목을 동시에 수정할 수 있어요. 조용히 덮어쓰면 "한 일은 모두 기록되고 되돌릴 수 있다"(ADR-0014)가 깨져요.

```
PATCH /v1/branches/br_12/items/itm_88        Idempotency-Key: 6e1f...   If-Match: "rev-17"
Content-Type: application/merge-patch+json
{"body": {"expected_interval": "PT6H"}}
→ 200 ETag: "rev-18"  {"data": {...}}
(이전 버전으로 다시 보내면) → 412 {"code": "conflict.version_mismatch", "current_etag": "rev-18", ...}
```

`ETag`가 일치하지 않으면 412, 없으면 428로 정했어요(AIP는 409를 쓰지만 이 설계는 HTTP의 일반 규칙을 따라요).

### 3-7. 오래 걸리는 작업: 202와 자기 자원
**규칙.** 오래 걸리는 일은 일을 나타내는 **자기 자원**을 하나 만들고, 접수했다고 응답해요(`202`, `Location: <그 자원의 경로>`). 모든 일을 담는 공통 작업 자원(`/v1/jobs`)은 두지 않아요. 연산에는 `x-long-running`을 달아요. 자원은 상태, 진행, 결과, 취소를 자기 모양으로 가져요.

| 일 | 자원 |
|---|---|
| 소스의 수집, 지정 재수집 | 실행 `/v1/sync-runs/{run_id}` (진행, 확인 `:confirm`, 폐기 `:discard`, 취소 `:cancel`) |
| 트라이얼 수집(저장하지 않고 해 보기) | `/v1/trial-ingests/{trial_id}` (ADR-0245) |
| KG의 해시 키 옮기기 | `/v1/kgs/{kg}/rekeys/{rekey_id}` (ADR-0254) |
| KG 지우기(승인을 기다리는 요청이고, 승인되면 곧바로 지워요) | `/v1/kg-deletions/{deletion_id}` (ADR-0254) |
| 제안의 드라이 런 | `POST /v1/proposals/{proposal_id}:dry-run`의 응답 |
| 대량 읽기, 내보내기 | 그 기능을 설계할 때 자기 자원과 결과를 받는 경로를 함께 정해요 |

점검, 소스 탐색, 미리 보기는 시간 한도가 있는 동기 요청이라 자원을 열지 않아요. `sync-runs/{id}:cancel|confirm|discard`의 `202`에도 `Location`이 있어요.

예: `POST /v1/trial-ingests`가 `202`와 `Location: /v1/trial-ingests/T-000003`을 주고, `GET /v1/trial-ingests/T-000003`이 `stage: receiving`과 `used`를 줘요.

### 3-8. 상태를 바꾸는 액션
**규칙.** 상태를 바꾸는 액션은 자원 뒤에 콜론과 액션 이름을 붙여 POST해요(`POST /v1/proposals/{proposal_id}:approve`). **표기는 이것 하나예요.** 슬래시 뒤의 동사(`/approve`)는 쓰지 않아요. 새로 만들어지는 것이 자원이면 슬래시와 복수형 이름이에요(`/reverts`, `/candidate-runs`, `/exports`). 액션은 상태 전이가 허용하는 경우에만 할 수 있어요. 허용하지 않으면 `blocked.*`나 `conflict.state_not_allowed`로 거절하고 차단 사유 목록을 줘요.
**이유.** "제안을 승인한다"는 필드 하나를 PATCH하는 일이 아니에요. 승인 규칙, 검사, 감사 로그가 따라와요. 이름이 있어야 계약이 그 액션의 입력과 오류를 적을 수 있어요.

| 액션 | 경로 | 동작 |
|---|---|---|
| 검토 요청 | `POST /v1/proposals/{id}:request-review` | `draft` → `in_review`. 같은 사람이 같은 변경(같은 항목, 같은 기준 위의 같은 내용)으로 이미 열어 둔 제안(검토 중이거나 승인됨)이 있으면 새로 열지 않고 그 초안을 닫은 뒤 그 제안을 `already_proposed: true`로 답해요(ADR-0252) |
| 승인 / 거부 | `:approve`, `:reject` | 승인 규칙의 범위 안에서. 자기가 수정한 것은 승인할 수 없어요. 사람만 해요 |
| 병합 큐에 넣기 / 닫기 | `:enqueue`, `:close` | `approved` → `queued` / `close_reason`을 받아요 |
| 메인 브랜치 최신화 | `POST /v1/branches/{id}:align` | 충돌이 없으면 자동으로 돼요 |
| 리버트 | `POST /v1/proposals/{id}/reverts`, `POST /v1/definition-sets/{set_no}/restores`, `POST /v1/kgs/{kg}/identity-events/{id}:revert` | 새 브랜치와 제안을 만들어요 |
| 보류 해제 / 폐기 | `POST /v1/feed-flows/{id}:release`, `:discard` | `held`인 스트림. `operator` |
| 즉시 실행 | `POST /v1/schedules/{id}:run-now` | 작업을 만들어요 |
| 고정 | `POST /v1/kgs/{kg}/serving-pins`, `DELETE .../{pin_id}` | 질의 대상을 이전 KG 버전에 고정(전체 범위의 `operator`나 `admin`) |

저장하지 않고 미리 실행해 보는 액션(`:validate`, `:preview`, `:suggest`)은 안전해서 `Idempotency-Key`가 없어요. 목록은 [추가 기능의 경로](rest-api-resources-additions.md)에 있어요.

### 3-9. 오류
**규칙.** 모든 오류는 `application/problem+json`으로 오고 본문은 문제 상세 본문(RFC 9457) 하나예요(ADR-0253). 멤버는 모두 본문의 맨 위에 있어요: `type`(코드를 설명하는 주소 `/v1/problems/<code>`), `title`(짧은 영어 제목), `status`, `detail`(무슨 일이 일어났는지 영어 한 문장), `instance`(요청한 경로, 요청이 없는 MCP 도구 오류에는 없어요)와 확장 멤버 `code`(안정된 이름), `fix`(무엇을 하면 되는지 한 문장), `params`(값이 필요한 코드의 값), `errors`(어느 필드가 잘못됐는지: `pointer`, `code`, `message`), `trace_id`. 말은 `detail` 하나이고 `message`라는 멤버는 따로 없어요. 서버가 `detail`과 `fix`를 모두 주므로 명령줄과 에이전트는 코드를 따로 풀지 않아도 돼요. 화면은 아는 코드의 한국어 문구를 쓰고 모르는 코드는 `detail`과 `fix`를 그대로 보여요. 권한이 없어 안 보이는 것과 없는 것을 구분하지 않아요. 둘 다 404 `not_found.resource`예요.
412는 `current_etag`(지금 태그)를 더 주고, 서버가 호출자가 읽은 때의 내용을 알 때만 `changed_fields`(읽은 뒤 바뀐 값의 JSON 포인터 배열)도 줘요. 정의 항목(원본, 매핑, 개체 유형 덧입힘, 목표 등 정의 저장소의 모든 종류)은 개정을 모두 보관하므로 `If-Match`의 태그(`"r3"`)가 가리키는 개정과 지금 개정을 견줘 실제 차이를 줘요. 빈 배열은 "바뀐 값이 없다"는 뜻이에요(되돌려서 내용이 같아진 경우). 이전 모양을 보관하지 않는 자원(시크릿, 권한 부여, 저장한 질의, 그래프 저장소, 알림)과 태그가 항목의 어느 개정도 가리키지 않을 때는 `changed_fields`가 아예 없어요. 없다는 말은 "서버가 모른다"예요. 다시 읽고 견주세요. 403은 가진 역할과 필요한 것, 모자란 것을 `params`(`held_roles`, `required`, `missing`)와 `detail`로 말해요.
`code`는 `<그룹>.<세부>`예요. 한번 발행한 `code`의 의미는 바꾸지 않고, 새 `code`를 추가하는 것은 같은 메이저 버전 안에서 할 수 있어요. 목록은 계약에 고정돼 있어요.

| 그룹 | 상태 | 의미 | 예 |
|---|---|---|---|
| `auth` | 401 | 신원을 신뢰할 수 없어요 | `auth.token_missing`, `auth.token_expired`, `auth.token_invalid`, `auth.webhook_invalid` |
| `permission` | 403 | 보이는 대상이지만 그 작업은 할 수 없어요 | `permission.role_missing`, `permission.not_in_scope`, `permission.self_approval` |
| `not_found` | 404 | 없거나 보이지 않아요 | `not_found.resource` |
| `invalid_input` | 400, 422, 428 | 입력이 틀려요 | `invalid_input.field`, `invalid_input.filter_field_unknown`, `invalid_input.precondition_required`, `invalid_input.webhook_body`, `invalid_input.accept_invalid` |
| `conflict` | 409, 412 | 현재 상태와 일치하지 않아요 | `conflict.version_mismatch`, `conflict.state_not_allowed`, `conflict.request_in_progress`, `conflict.generation_changed`, `conflict.ingest_run_open`, `conflict.ingest_config_error`, `conflict.kg_schema_mismatch` |
| `rate_limited` | 429 | 한도를 초과했어요 | `rate_limited.requests`, `rate_limited.concurrency`, `rate_limited.compute_budget`, `rate_limited.webhook_rate`, `rate_limited.ingest_stream_full` |
| `blocked` | 409 | 차단 사유가 있어요(`blockers`에 사유 목록) | `blocked.proposal` |
| `stale` | 409, 410, 503 | 기준 데이터가 오래됐거나 아직 준비되지 않았어요 | `stale.branch_behind_trunk`, `stale.since_too_old`, `stale.history_expired`, `stale.projection_not_ready`, `stale.min_seq_not_reached`, `stale.source_not_receiving`, `stale.run_open` |
| `server` | 500, 503 | 서버 내부 문제 | `server.internal`, `server.unavailable`, `server.feature_disabled`, `server.ingest_service_closed` |

**켜지 않은 기능.** 이 서버의 구성에 없는 기능(플래그를 주지 않았거나 저장소가 맞지 않음)은 어느 경로든 503 `server.feature_disabled`로 답해요(ADR-0214). `params.feature`가 기능, `params.flag`가 켜는 플래그, `params.store`가 필요한 저장소예요. 서버를 다시 띄워야 바뀌니 다시 시도하지 않아요.

**필드별 오류.** 입력이 잘못되면 `errors`에 필드마다 하나씩 줘요. `pointer`는 JSON 포인터(표준)예요.

예 1. 잘못된 입력.
```json
{"type": "/v1/problems/invalid_input.field", "title": "Invalid input", "status": 422, "detail": "One or more fields of the input are wrong.",
 "instance": "/v1/branches/br_12/items:batch", "code": "invalid_input.field", "trace_id": "tr_a1",
 "fix": "Read errors for the fields, correct each one and send the request again.",
 "errors": [{"pointer": "/body/expected_interval", "code": "invalid_input.field_format", "message": "Use an ISO 8601 duration such as PT6H."},
            {"pointer": "/name", "code": "invalid_input.field_required", "message": "This field is required."}]}
```
예 2. 보이지 않는 대상(없는 대상과 같아요). `params.resource`는 무엇의 종류인지, `params.id`는 요청이 가리킨 값(KG 이름, 객체 ID, 타입 이름, 경로)이에요. 명령줄과 화면이 "무엇을 못 찾았는지" 말하는 데 써요(ADR-0041).
```json
{"type": "/v1/problems/not_found.resource", "title": "Not found", "status": 404, "detail": "The object obj_x does not exist, or you may not read it.", "instance": "/v1/kgs/main/objects/obj_x",
 "code": "not_found.resource", "trace_id": "tr_a2", "fix": "Check the id and the KG in the request. A resource you may not read looks the same as one that does not exist.", "params": {"resource": "object", "id": "obj_x"}}
```
예 2-1. 질문의 값이 거절되면(`invalid_input.field`) `params.message`(사람이 읽는 영어 한 문장, 항상 있어요)와 `params.field`(거절된 요청 필드 이름, 알 때만)가 와요. `params.detail`은 같은 말에 내부 코드를 붙인 이전 값이에요.
예 3. 차단 사유.
```json
{"type": "/v1/problems/blocked.proposal", "title": "Blocked", "status": 409, "detail": "The proposal is blocked.", "code": "blocked.proposal", "trace_id": "tr_a3",
 "fix": "Read blockers in the problem and clear each one (an approval that is missing, a check that failed), then try again.",
 "params": {"blockers": [{"blocker": "approvals_missing", "params": {"item_id": "itm_88", "scope": "source:src_inventory"}},
                         {"blocker": "check_failed", "params": {"check_kind": "merged_valid", "item_id": "itm_91"}}]}}
```

### 3-10. 이벤트 구독: 이벤트 스트림과 `since`
**규칙.** 화면과 상시 가동 에이전트가 진행 상황과 변경을 알 수 있도록 경로를 두 가지 제공해요. 같은 이벤트를 다른 방식으로 수신하는 거예요.
- `GET /v1/events/stream`: 서버가 보내는 이벤트 스트림(`text/event-stream`, SSE). 이벤트마다 `id`(`event_id`)가 붙고 KG 이벤트의 `event_id`는 세대를 포함해요. 연결이 끊겼다가 다시 붙을 때 마지막 `event_id`를 `Last-Event-ID` 헤더로 보내면 그 이후부터 수신해요.
- `GET /v1/events?since=<event_id>`: 같은 이벤트를 번호로 조회하는 경로예요(페이지네이션). 놓친 이벤트를 보충해요. `since`와 `Last-Event-ID`는 `event_id`를 받아요. 가진 `event_id`가 너무 오래됐거나 서버가 다시 시작하기 전의 것이면 `stale.since_too_old`(`params.reason`이 `not_kept`나 `server_restarted`)이고, 시점 복구로 세대가 바뀐 뒤의 `event_id`이면 `conflict.generation_changed`예요. 둘 다 읽는 쪽은 상태를 다시 읽어야 해요(KG의 현재 값은 질의의 설계가 정한 읽기로 읽어요). 이벤트를 보관하는 기간은 가정이에요(하루와 1만 개까지, 서버 한 대의 메모리에 둬요. ADR-0184). 세대가 바뀐 뒤의 `event_id`를 `conflict.generation_changed`로 거절하는 것은 아직 없어요(`event_id`에 세대가 들어 있지 않아 이전 서버의 `event_id`처럼 `stale.since_too_old`로 답해요).

둘 다 `kinds`, `resource`(자원 종류와 ID), `kg`(KG 이벤트만)로 필터링해요. **읽기 권한이 이벤트에도 적용돼요.** 이벤트는 내용이 아니라 알림이에요. 화면이 알림을 받고 자원을 다시 읽어요. 같은 사건은 어느 경로로 받아도 같은 `event_id`이고, 읽는 쪽에게 `event_id`는 불투명한 값이에요. 서버는 커밋된 순서까지만 제공해서 `since` 뒤를 이어 읽으면 뒤늦게 커밋된 앞의 이벤트가 빠지지 않아요. 이벤트는 목록에 정한 필드만 싣고 소스에서 온 값과 자유 서식 텍스트를 싣지 않아요(테스트가 보장해요). 진실은 자원이고 이벤트 로그는 놓친 것을 다시 읽게 해 주는, 보존 기한이 있는 기록이에요. 동기화 실행의 상태 변화 종류가 추가돼요. 계정이 읽을 수 있는 것에 관한 이벤트만 보내요(필터링해서 받는 계정에게는 숨겨진 이벤트의 수가 드러나지 않아요). 이벤트 스트림의 연결은 계정마다 따로 세요. 자세한 계약은 [상시 가동 에이전트와 프락시움](agent-integration.md) 4절에 있어요.

| 이벤트의 `kind` | 그룹 | 담는 내용 |
|---|---|---|
| `job_progress`, `job_finished` | 기반 | `job_id`, `state`, `progress` |
| `proposal_state_changed` | 정의 | `proposal_id`, `branch_id`, 앞뒤 상태(`from`, `to`), 승인 수, 닫은 이유, 병합한 `set_no`. 정의를 전체로 읽는 호출자에게만(구현한 것, ADR-0224) |
| `definition_merged` | 정의 | `set_no`, 출처(`change`, `import`, `bootstrap`, `restore`), `proposal_id`. 정의를 전체로 읽는 호출자에게만(구현한 것, ADR-0224). 이 서버의 호출이 만든 집합만 알린다 |
| `definition_reverted` | 정의 | `set_no` (예정) |
| `kg_version_sealed` | KG | `version_id`, `version_no`, 닫은 종류, `generation`. KG 전체를 읽는 호출자에게만(구현한 것, ADR-0224) |
| `kg_changed` | KG | `generation`, `from_seq`와 `to_seq`(변경 번호의 구간), 타입별 수(`counts`, 읽을 수 없는 타입은 뺀 수), 쓴 경량 변경(`volatile`)의 수 `volatile_written`, 만든 실행 `run_id`. 내용은 없어요(구현한 것, ADR-0184). 내용은 읽기로 다시 읽어요 |
| `objects_changed` | KG | `type`, `change`(`volatile`, `versioned`), 바뀐 객체의 `object_ids`(최대 200개, 읽을 수 없는 객체는 뺌), 더 있으면 `truncated`, `run_id`, `generation`. 값은 없어요(구현한 것, ADR-0227). `GET /v1/events`와 `/v1/events/stream`은 `type`과 `object_id`로 걸러요 |
| `sync_run_awaiting_confirmation`, `sync_run_succeeded`, `sync_run_failed`, `sync_run_canceled` | 수집 | `run_id`, `source_id`, `state`, `kg`와 끝난 이유의 `end_class`, `end_code`(구현한 것, ADR-0184) |
| `health_changed` | 관측 | `resource_kind`, `resource_id`, 앞뒤 상태. 호출자가 그 자원을 볼 때만(구현한 것, ADR-0224) |
| `metrics_changed` | 관측 | 문턱보다 많이 바뀐 계열 `series`(지표, 자원 종류, 자원 ID)와 `truncated`. 값은 없고 지표를 다시 읽으라는 알림이다. 호출자가 보는 계열만(구현한 것, ADR-0224) |
| `sync_run_started`, `sync_run_stage_changed`, `sync_run_progress` | 수집 | `run_id`, `source_id`, `kg`, 시작의 `trigger`, 단계의 `from`과 `to`, 진행의 `stage`, `done`, `total`(구현한 것, ADR-0224). 진행은 KG 전체를 읽는 호출자에게만, 스트림 실행은 알리지 않는다 |
| `alert_opened`, `alert_resolved` | 관측 | 자원, 상태 |
| `guard_blocked`, `stream_held` | 실행 | 소스, 데이터셋 |
| `serving_pin_changed` | KG | `pin_id`, 고정 또는 해제 |

```
id: ev_000812
event: proposal_state_changed
data: {"proposal_id": "prop_31", "from": "in_review", "to": "approved", "blocker_count": 0}
```

서버는 연결 유지를 위해 주기적으로 빈 줄을 보내요. 토큰은 요청 헤더(`Authorization`)에 넣고 URL에는 넣지 않아요. 표준 `EventSource`는 요청 헤더를 설정할 수 없어서, 클라이언트는 헤더를 설정할 수 있는 방식(예: fetch로 스트림 읽기)을 써요.

### 3-11. 한도와 헤더
**규칙.** 호출자(계정)별 한도(초당 요청 수, 동시 요청 수, 계산 예산. ADR-0010)와 남은 양을 모든 응답에 포함해요. `RateLimit-Policy`와 `RateLimit` 헤더(IETF 초안의 형식)를 써요. 초과하면 429와 `Retry-After`(초)로 응답하고 본문에 `rate_limited.*`와 `retry_after_seconds`, 요청 범위를 줄이는 방법을 줘요. 한도 수치는 측정해서 정해요. MCP 호출은 HTTP 429가 아니라 툴 결과(`isError`)로 같은 `rate_limited.*`를 줘요(ADR-0062).
**이유.** 사전 정의 질의에는 비용 등급이 있어요. 한도를 숨기면 화면이 무엇을 줄여야 하는지 알 수 없어요. 이 헤더는 아직 초안이라 이름이 바뀔 수 있어요(6절). `Idempotent-Replayed`(같은 `Idempotency-Key`로 다시 보낸 요청의 응답에 `true`), `Retry-After`, `RateLimit`은 계약의 429/503 응답과 2xx 응답에 선언돼 있어요(ADR-0245).

### 3-12. REST와 MCP는 같은 유스케이스 위의 두 어댑터
권한 판단과 오류 `code`가 같고, 응답 엔벨로프는 MCP가 줄인 엔벨로프(`{meta, next, data}`)를 써요(ADR-0062). 대응표는 5-6이에요.

### 3-13. 대량 읽기와 내보내기
**규칙.** 범위 하나를 한 KG 버전에서 통째로 읽는 `bulk_read`와 정의 세트의 내보내기는 작업(3-7)이에요. 성공하면 `result.href`에서 페이지 단위로 내려받아요. 한 줄에 JSON 하나인 스트림(`application/x-ndjson`)이고 첫 줄이 엔벨로프(`meta`)예요. 중간에 끊겨도 `cursor`로 이어서 받아요. 숨김 규칙이 적용돼요. `bulk_read`는 `viewer`에게 별도 허가가 있어야 하고 사용한 사람이 감사 로그에 남아요(ADR-0012).

```
POST /v1/kgs/main/scopes/scp_servers/bulk-reads   {"kg_version_id": "kv_0192"}   → 202 job_9a
GET  /v1/jobs/job_9a/result?cursor=...   → {"meta": {...}}\n{"object_id": ...}\n{"object_id": ...}\n
```

### 3-14. 트레이스 ID
**규칙.** 모든 응답은 `X-Trace-Id` 헤더와 `meta.trace_id`(오류는 `trace_id`)를 포함해요. 요청에 W3C의 `traceparent`가 있으면 이어받아요(가정). 작업과 동기화 실행 이력의 `trace_id`와 같은 ID예요(ADR-0013).

### 3-15. KG는 계약의 자원이고 세대가 따라다녀요
**규칙.**
- KG는 자원이에요(`GET /v1/kgs`, `GET /v1/kgs/{kg}`). `{kg}`는 KG의 ID이고 운영 KG는 고정된 이름 `main`으로도 가리켜요. KG에 속한 것을 다루는 모든 경로는 `/v1/kgs/{kg}/...` 아래예요: 객체, 링크, 사전 정의 질의 12종, 변경, 버전, 충족률, 헬스 상태, 문제 목록, 재수집, 기대와 대조, 식별 이벤트, 저장해 둔 범위, 고정. 후보 KG, 테스트 KG, 시스템 KG도 같은 경로로 질의해요.
- 정의(타입, 소스, 데이터셋, 피드, 브랜치, 제안), 권한 부여, 시크릿, 운영은 배포에 하나만 있어서 `/v1/...` 바로 아래예요. 정의의 메인 브랜치는 배포에 하나이고 KG는 그 메인 브랜치의 어느 정의 세트를 쓰는지 가리켜요(시스템 KG는 `sys` 네임스페이스의 항목만 써요).
- 권한 부여의 범위에 KG를 지정하는 필드가 있어요(기본은 `main`).
- **세대**(`generation`)는 시점 복구를 할 때마다 오르는 번호예요. `as_of`, `cursor`, 이벤트의 `event_id`, `min_seq`에 포함돼요. 세대가 다르면 `conflict.generation_changed`로 거절하고, 화면은 상태를 다시 읽어요.
- **`min_seq`와 `wait_timeout`.** 질의하는 쪽이 `min_seq`(적어도 이 변경 번호까지 반영한 응답)와 `wait_timeout`을 줄 수 있어요. 복제본이 해당 번호에 도달하지 못했으면 주 스토리지로 질의하거나 `wait_timeout`까지 기다리고, 그래도 도달하지 못하면 `stale.min_seq_not_reached`로 거절해요. **`max_staleness`는 이것과 무관해요.** `max_staleness`는 소스에서 읽은 값이 얼마나 오래돼도 되는지만 뜻해요.
- **지운 과거를 읽으려 할 때.** 서버는 `-history-retention-days`(기본 365)보다 오래된 이력을 지워요. 그보다 이른 `change_seq`나 그 시점 이전에 봉인한 `kg_version_id`로 읽으면 410 `stale.history_expired`예요. 다시 시도해도 소용없고 더 새로운 시점을 요청해야 해요(아직 못 읽는 `stale.min_seq_not_reached`와 달라요). `params.requested`는 요청한 번호나 버전 id, `params.oldest_readable_at`은 읽을 수 있는 가장 오래된 시점의 시각이고, KG를 통째로 읽는 호출자에게는 `params.oldest_readable_seq`(그 변경 번호)도 담아요. KG를 일부만 읽는 호출자는 번호가 숨은 변경까지 세므로 시각만 받고, 버전 목록(`graph-versions`의 `created_at`)에서 시각으로 버전을 골라 읽으면 돼요. 같은 값을 `GET /v1/kgs/{kg}`의 `history_floor`(통째로 읽는 호출자만)와 `history_floor_at`이 미리 알려 줘요(ADR-0240).
- 큰 배치는 `change_seq` 여러 개로 나뉘어 적용되지만, 읽는 쪽은 배치가 끝날 때만 오르는 읽기 워터마크(`readable_through`)까지만 봐요. `min_seq`와 고정이 이 워터마크를 따라요.
- "그 버전 시점"의 응답에는 `volatile` 값을 주지 않아요(현재 값을 섞지 않아요). 엔벨로프의 `volatile_as_of: omitted`가 그것을 알려요.
**이유.** `/v1`은 같은 메이저 버전 안에서 추가만 해요. KG를 지정하는 부분을 나중에 경로에 넣으면 호환성을 깨는 변경이라 처음부터 경로에 둬요. "KG 분리"는 쓰기 한계를 해소하는 수단이 아니에요. 질의가 KG 하나 안에서만 이뤄져서, 서로 의존하지 않는 자산 그룹만 다른 KG가 돼요(ADR-0009).

## 4. 로그인과 권한

백엔드는 **토큰을 검증하는 쪽**이에요. 세션을 보유하지 않아요.

```
화면            SSO(OIDC)                 프락시움 API
 │ 1 인증 요청(인가 코드 플로우 + PKCE의 challenge) │
 ├──────────────▶│                            │
 │ 2 사용자가 SSO에서 로그인                   │
 │◀──────────────┤ 3 인증 코드                 │
 │ 4 코드 + PKCE의 verifier로 토큰 교환        │
 ├──────────────▶│                            │
 │◀──────────────┤ 5 토큰(access token)        │
 │ 6 Authorization: Bearer <토큰>              │
 ├───────────────────────────────────────────▶│ 7 서명·발급자·대상·만료 검증
 │◀───────────────────────────────────────────┤ 8 권한 판단(한 곳) 후 응답
```

- **내장 접근 토큰(ADR-0044).** `pxm_`로 시작하는 토큰을 `Authorization: Bearer`로 보내요. 서버는 해시를 상수 시간으로 비교하고 만료, 폐기, 비활성화를 확인해요. 인증 저장소가 중단되면 401이 아니라 503이고, 같은 주소에서 거절된 토큰이 쌓이면 그 주소의 거절된 토큰만 429예요(유효한 토큰은 통과해요).
- **토큰 검증(OIDC, ADR-0221).** 프락시움은 리소스 서버로만 동작해요. 화면이 제공자와 인가 코드 + PKCE로 로그인해 받은 JWT 액세스 토큰을 `Authorization: Bearer`로 보내면 서명(RS256, ES256만. `none`과 공유 비밀 방식은 거절), 발급자, 대상(이 API), `exp`, `nbf`를 검증해요. 키는 발급자의 discovery 문서가 가리키는 키 목록을 바깥 연결 규칙(egress) 위에서 읽고 캐시하며, 모르는 `kid`가 오면 1분에 한 번만 다시 읽어요. 사용자와 그룹 정보는 제공자가 갖고 있고 프락시움은 운영자의 규칙 파일(그룹 → 역할, KG, 등급 상한)로 역할과 권한 부여를 만들어요. 만료되면 `auth.token_expired`이고 제공자에 닿지 못하면 401이 아니라 503이에요. 토큰 재발급은 화면과 제공자 사이의 일이에요. 켜는 법은 [운영 안내서](../guides/operate-the-server.md) 6-1절에 있어요.
- **서비스 계정.** 프락시움이 발급한 토큰을 `Authorization: Bearer`로 보내요. 토큰은 생성할 때 한 번만 보이고 해시만 저장돼요(ADR-0012). 수집에 쓰는 계정은 `ingester` 역할이에요(푸시 수집과 수집 엔벨로프만 할 수 있고, 읽기 권한도 없어요).
- **CLI의 사용자 로그인.** 디바이스 인가 플로우(OAuth 표준)를 써요. 사용자는 다른 기기의 브라우저에서 SSO로 로그인하고 CLI는 토큰을 받아요. 서비스 계정은 위의 토큰을 써요.
- **허용 출처(CORS, ADR-0221).** 화면이 다른 출처에서 제공되면 허용할 출처 목록(`-api-allowed-origins`)을 받아요. 기본은 빈 목록이고 비어 있으면 CORS가 꺼져 있어요. 목록에 있는 출처의 사전 요청(`OPTIONS`)에는 토큰 없이 메서드, 헤더(`Authorization`, `Idempotency-Key`, `If-Match`, `Last-Event-ID` 등), 보관 시간으로 답하고 답에는 `ETag`, `Location`, `Retry-After`, `RateLimit`, `X-Trace-Id` 같은 헤더를 읽게 열어요. 목록에 없는 출처는 허용 헤더를 받지 못해요. `*`와 자격 증명 허용은 없어요. 화면과 API를 같은 출처의 프록시 뒤에 두면 필요 없어요.
- **"나" 경로.** `GET /v1/tokens/current`(경로 변수 `{token_id}`의 값 `current`)가 호출자가 누구인지를 줘요(구현됨). 할 수 있는 작업까지 주는 `GET /v1/me`는 예정이에요.

```json
{"data": {"subject": {"kind": "person", "subject_id": "sub_21", "display_name": "아무개"},
          "grants": [{"grant_id": "gr_5", "role": "editor", "scope": {"kg": "main", "object_types": ["Server"], "sources": ["src_inventory"]}, "expires_at": null}],
          "bulk_read": false,
          "allowed_actions": [{"action": "propose", "allowed": true, "reason_code": null}, {"action": "grant", "allowed": false, "reason_code": "forbidden.role"}],
          "capabilities": {"api_version": "v1", "features": ["competency", "events_stream"]}}}
```

- **자원별 가능한 액션 안내.** 자원을 읽는 응답의 `meta.allowed_actions`는 `[{action, allowed, reason_code}]`예요. `action`은 액션 이름(3-8의 `:` 뒤의 이름이나 `edit` 같은 것)이고, 차단됐으면 `allowed: false`와 `reason_code`가 와요. `reason_code`는 고정 목록이고 `/v1/catalog/reason-codes`가 줘요.

| `reason_code` | 의미 |
|---|---|
| `forbidden.role` | 필요한 역할이 없어요 |
| `forbidden.scope` | 역할은 있지만 이 자원이 범위 밖이에요 |
| `conflict.state` | 자원의 현재 상태가 그 액션을 허용하지 않아요 |
| `blocked.approval_required` | 승인이 먼저 필요해요 |
| `blocked.limit` | 한도(주체별 열린 건수나 예산)에 도달했어요 |
| `unavailable.degraded` | 시스템이 이상 상태라서 지금은 할 수 없어요 |

  화면이 버튼을 활성화하거나 비활성화하고 이유를 보여 주는 데 써요. **참고용일 뿐이에요.** 판단은 언제나 서버가 하고, 버튼이 활성화돼 있어도 서버는 요청마다 다시 판단해 `permission.*`로 거절할 수 있어요.
- **역할.** 경로마다 필요한 역할은 자원 목록 표에 적어요. 역할 이름은 [권한 설계](access-control.md)의 8종(`viewer`, `editor`, `approver`, `operator`, `model_steward`, `auditor`, `admin`, `ingester`)이에요.

## 5. 계약을 지키는 장치

### 5-1. OpenAPI가 진실이다
계약은 OpenAPI 문서이고 이 리포지토리에 있어요(위치는 다음 변경에서 정해요). **계약을 먼저 쓰고** 서버가 거기에 맞춰요. 코드에서 계약을 추출하지 않아요. 문서 버전은 OpenAPI 3.1로 시작해요(3.2가 나왔어요. 올릴 때는 6절). 계약을 쓰기 전에 [기능별 경로](rest-api-feature-routes.md)의 표에 빈 항목이 없어야 하고, 이 표를 계약 검사와 연결해요(5-3).

### 5-2. 서버와 계약의 일치, 호환성을 깨는 변경
| 검사 | 보는 것 | 실패하는 때 |
|---|---|---|
| 서버와 계약의 일치 | 계약에 있는 경로가 서버에 있고 그 반대도 성립하는지, 응답이 계약의 형식인지 | 계약에 없는 경로가 서버에 있거나 그 반대 |
| 호환성을 깨는 변경 | 이전 메이저 버전의 계약과 비교해요: 경로나 필드 삭제, 필드의 이름이나 형식 변경, 선택 필드를 필수로 변경, 열거형 값 삭제, 응답의 오류 `code` 의미 변경 | 같은 메이저 버전 안에서 호환성을 깨는 변경 |
| 계약의 품질 | 5-3 | 규칙 위반 |

검사 도구는 다음 변경에서 선정해요.

### 5-3. 계약의 품질 검사
- 이름 규칙(경로는 복수형과 하이픈, 필드와 열거형 값은 `snake_case`).
- **모든 응답에 예시**가 있어요. 오류 응답도 마찬가지예요.
- **모든 오류 `code`의 목록**이 계약에 있고 응답이 그 안의 것만 써요.
- 페이지네이션 형식(`limit`, `cursor`, `meta.result_complete`)과 오류 형식(문제 상세 본문)이 모든 경로에서 같아요.
- 사전 정의 질의에 "안전함" 표시가 있고 생성과 액션의 POST에 `Idempotency-Key`가, 수정 경로에 `If-Match`가 있어요.
- 모든 경로에 필요한 역할(`x-required-role`), 상태를 바꾸지 않는 경로의 표시(`x-safe`), 오래 걸리는 작업의 표시(`x-long-running`)가 있어요. 목록의 `meta.result_complete`는 `total`, `returned`, `truncated`, `reason`, `next_cursor`, `has_more`를 모두 줘요. 커서는 모델 해시(세대)를 담고 있어서 잘못되면 `invalid_input.cursor_invalid`, 세대가 달라지면 `conflict.generation_changed`예요.
- **문서의 모든 기능에 `/v1` 경로가 있어요.** [기능별 경로](rest-api-feature-routes.md)의 표가 그 검사의 기준이에요. 액션은 콜론 표기만 써요.
- KG에 속한 경로는 모두 `/v1/kgs/{kg}/...` 아래에 있어요.

### 5-4. 버전, 지원 중단, 화면이 계약을 사용하는 방법
- 메이저 버전은 경로 맨 앞(`/v1`)이에요. 같은 메이저 버전 안에서는 추가만 해요: 새 경로, 새 선택 필드, 새 응답 필드, 새 오류 `code`. 화면은 모르는 응답 필드를 무시해야 해요(수신 측의 규칙).
- 호환성을 깨는 변경은 새 메이저 버전(`/v2`)으로 배포해요. 이전 버전은 지원 중단을 공지한 뒤 정해진 기간 동안 함께 제공해요. 지원 중단은 계약의 `deprecated` 표시와 응답의 `Deprecation`, `Sunset` 헤더(둘 다 IETF 표준)로 알려요. 기간은 정하지 않았어요(7절).
- **화면은 계약에서 클라이언트를 생성해 써요.** 계약이 바뀌면 생성기를 다시 돌리고(`pnpm web:gen-api`) 생성한 코드가 계약과 같은지 검사가 확인해요(`WEB010`~`WEB013`). 모르는 메이저 버전은 쓰지 않아요.
- `GET /v1/contract`가 계약 문서를, `GET /v1/capabilities`가 서버의 버전과 활성화된 기능을 줘요.

### 5-5. CLI
- **API를 그대로 호출해요.** 서버 안의 코드에 직접 접근하지 않아요. 그래서 화면 없이도 모든 기능을 테스트하고 운영할 수 있어요. 알파의 기준은 "모든 기능이 API와 CLI로 된다"(REQ-147)예요.
- **명령 형식은 자원과 액션을 따라요**: `<그룹> <자원> <액션> [인자]`. 도구 이름은 `praxium`이고 서버와 같은 바이너리에 있어요. 서버는 `praxium api serve`로 기동하고(스토리지는 `-store memory|postgres`로 고르고, PostgreSQL이면 연결 문자열을 담은 파일을 `-store-dsn-file`로 줘요. 시크릿이 인자와 로그에 남지 않게 파일로만 받아요), 클라이언트 플래그(`--endpoint`, `--token`, `--config`, `--json`)는 명령 앞과 뒤 어디에 놓아도 받아요(ADR-0041). `praxium --help`가 모든 명령을, `praxium <명령> --help`가 명령의 플래그와 예시를 보여 줘요. 종료 코드는 오류 그룹을 따라요(ADR-0024).

```
praxium query find --kg main --type PhysicalServer --limit 3
praxium proposal approve prop_31
praxium job get job_4d2 --wait            # 끝날 때까지 기다려요
```

- 출력은 기본이 JSON이고 `--output table`도 있어요. 종료 코드는 오류 그룹을 따라요. 로그인은 사용자면 디바이스 인가 플로우(4절), 시스템이면 서비스 계정의 토큰이에요.

### 5-6. MCP와의 대응
MCP 서버는 같은 유스케이스 위의 얇은 계층이에요. **KG의 MCP 인터페이스(`/mcp`)는 영구히 읽기 전용이에요.** 현실을 바꾸는 툴을 호출하는 MCP 게이트웨이는 프락시움의 범위 밖이에요(ADR-0141). KG를 수정하는 경로가 없고 툴 이름은 `kg_`에 사전 정의 질의의 이름을 붙여요. 툴은 `kg`(기본 `main`)를 받아요. 첫 릴리스는 툴 여섯 개이고, 재수집과 소스를 다시 읽는 값 확인은 `/mcp`에 넣지 않아요(ADR-0062, [KG의 읽기 전용 MCP 인터페이스](kg-mcp.md)). 운영 MCP 인터페이스는 `/mcp`와 다른 것이고 액션이 있어요([프락시움 자신의 관측성](self-observability.md)).

| 사전 정의 질의 | REST | MCP 툴 | 차이점 |
|---|---|---|---|
| `find` | `POST /v1/kgs/{kg}/objects:search` | `kg_find` | |
| `get` | `GET /v1/kgs/{kg}/objects/{object_id}` | `kg_get` | |
| `neighbors` | `GET /v1/kgs/{kg}/objects/{object_id}/links` | `kg_neighbors` | |
| `containment`, `paths`, `exposure` | `POST /v1/kgs/{kg}/queries:<이름>` | 구현되는 대로 `kg_<이름>` | |
| `changes`, `versions` | `POST /v1/kgs/{kg}/queries:<이름>` | `kg_<이름>` | REST는 `GET /v1/kgs/{kg}/changes`도 줘요 |
| `quality` | `POST /v1/kgs/{kg}/queries:quality` | `kg_quality` | |
| `health` | `GET /v1/kgs/{kg}/health` | `kg_health` | |
| `scopes` | `GET /v1/kgs/{kg}/scopes` | `kg_scopes` | 범위를 만드는 경로는 REST만 |
| `competency` | `POST /v1/kgs/{kg}/queries:competency` | `kg_competency` | |
| 재수집 | `POST /v1/kgs/{kg}/refreshes` | 없음 | 작업을 만들고 소스를 다시 읽어서 `/mcp`에 두지 않아요. 요청 경로는 따로 정해요 |
| 기대와 대조 | `POST /v1/kgs/{kg}/value-checks` | 없음 | 소스를 다시 읽는 확인은 `/mcp`에 두지 않아요 |
| `bulk_read` | `POST /v1/kgs/{kg}/scopes/{scope_id}/bulk-reads` | 없음 | 에이전트에게 제공하지 않아요 |
| 정의의 읽기 | `GET /v1/definitions-overview` 등 | 이름과 접두어는 구현 때 정해요(ADR-0062) | 쓰기는 REST만 |

- 입력의 `shape`는 REST에서 `summary`/`items`이고 MCP에서는 `detail`로 `brief`/`full`을 고르고 둘 다 `items`예요(ADR-0010, kg-queries.md). 오류는 둘 다 같은 `code`를 주고 MCP는 `isError` 결과로 다음에 할 일을 추가로 알려 줘요.

## 6. 표준과의 비교
설계를 표준 용어에 맞추고, 빠졌거나 어긋나는 곳을 적어요. 결정을 바꾸지는 않아요. 확인한 것과 가정을 구분해 적어요.

| 주제 | 표준 현황 | 이 설계 |
|---|---|---|
| 오류 형식 | RFC 9457(문제 상세)이 이전 표준을 대체했어요 | 따라요(3-9) |
| 지원 중단 헤더 | `Deprecation`과 `Sunset`은 IETF 표준이에요 | 따라요(5-4) |
| `Idempotency-Key` | IETF 초안이에요(draft-ietf-httpapi-idempotency-key-header-08, 표준이 아님). 재전송 규칙과 오류 상태가 초안에 있어요 | 초안의 의미를 따라요. 이름이 바뀔 수 있어요 |
| 한도 헤더 | `RateLimit`와 `RateLimit-Policy`도 IETF 초안이에요(draft-ietf-httpapi-ratelimit-headers-11) | 초안을 따라요. 바뀔 수 있어요 |
| 상태를 바꾸지 않는 큰 요청 | 본문을 가진 안전한 메서드(HTTP QUERY 메서드)가 제안돼 있고 OpenAPI 3.2에 `query` 작업이 있어요. 번호와 상태는 확인하지 못했어요 | 결정은 POST의 질의 자원이에요. `QUERY`가 널리 쓰이면 같은 자원에 `QUERY`를 추가하는 것은 호환되는 변경이에요. 7절 |
| 페이지네이션과 오래 걸리는 작업 | Google의 API 개선 제안(AIP-158은 불투명한 페이지 토큰, AIP-151은 장기 실행 작업)과 Zalando 지침(#160은 키 기반 페이지네이션 권장)이 권해요. Microsoft의 지침은 확인하지 못함 | 따라요 |
| 보이지 않는 대상 | AIP-193은 권한을 먼저 확인하고 있든 없든 403을 주라고 해요 | 결정은 보이지 않는 대상은 404(있음과 없음을 구분하지 않음). 같은 목적이고 상태 코드만 달라요. 7절 |
| 경로의 버전 | Zalando 지침(#115)은 경로에 버전을 넣지 말라고 해요. Azure는 `api-version` 쿼리 파라미터를 써요 | 결정은 경로의 메이저 버전이에요 |
| 브라우저 앱의 토큰 | 브라우저 앱의 OAuth 모범 사례는 업무용 앱에 BFF를 강하게 권해요(번호는 확인하지 못했어요). 인가 코드 플로우와 PKCE, 디바이스 인가 플로우는 OAuth 표준이에요 | 결정은 화면이 토큰을 보유하고 BFF를 두지 않아요. 7절 |
| 서버 전송 이벤트(SSE) | WHATWG 표준. `EventSource`는 요청 헤더를 설정할 수 없어요 | 헤더를 설정할 수 있는 방식을 써요(3-10) |
| OpenAPI | 3.1이 널리 쓰이고 3.2(최신 3.2.1)가 나왔어요 | 3.1로 시작해요(가정). 도구가 3.2를 지원하면 올려요 |

`If-Match` 실패는 HTTP의 일반 규칙대로 412예요(AIP는 409). 결정이에요.

## 7. 알려진 한계와 미결 사항
**한계(가정).**
- **계획 목록의 남은 경로는 모두 분류했어요(ADR-0256).** 이번 릴리스에 들어오는 것(파일 올리기와 소스 일시 정지·재개는 W5a)과 알려진 한계가 그 결정의 표에 하나씩 있고, 알려진 한계마다 지금 쓸 수 있는 길을 적었어요. 받는 웹훅의 입구(`:receive`)는 이번에 열었어요. 알려진 한계는 제품에 아직 없는 기능만 남겨요. REST 밖에 남는 것은 첫 관리자(`praxium admin bootstrap`), 관리자 토큰을 모두 잃었을 때의 복구(ADR-0044), 서버를 시작하는 플래그와 설정, 마스터 키와 해시 키 파일을 만드는 `secret keygen`, 서버 머신에서 쓰는 도구뿐이에요(ADR-0256 결정 7).
- 페이지 크기(기본 100, 상한 1,000은 기본값 표의 값), 멱등성 보장 키를 보관하는 기간, 작업과 이벤트를 보관하는 기간, 한도 수치는 가정이고 측정해서 정해요. 푸시 수집의 중복 제거 기간은 계약에 적고 기본이 7일이에요.
- 이 문서의 경로와 필드는 OpenAPI 문서에서 확정돼요. 그때까지는 경로 이름과 필드 수가 바뀔 수 있어요.
- 추가만 하는 규칙은 검사가 지켜요. 검사가 모든 호환성을 깨는 변경을 잡는다는 보장은 없어요.

**미결 사항.**
- 경로에 메이저 버전을 두는 것과 별개로, 호환성을 깨지 않는 선택 기능(활성화된 기능)을 알리는 방법의 세부(`capabilities`의 필드).
- 지원이 중단된 메이저 버전을 함께 제공하는 기간은 설정이고 기본값은 12개월이에요([기본값 표](defaults.md)).
- 보이지 않는 대상과 없는 대상을 404로 같게 처리하는 규칙, 그리고 쓰기 권한 부족(`permission.*`)이 존재 여부를 알려 주는 정도. 읽을 수 있는 자원에만 `permission.*`를 주는 것으로 시작해요.
- `QUERY` 메서드와 OpenAPI 3.2로 갈지, 화면의 `BFF`가 필요한지(백엔드에 화면 전용 경로를 두지 않아요. ADR-0016, ADR-0069).

## 8. 관련 결정과 요구사항
- ADR-0016(이 문서의 결정), ADR-0006(구조), ADR-0009(KG, 세대), ADR-0010(사전 정의 질의, 엔벨로프), ADR-0012(권한), ADR-0013(관측), ADR-0014(정의), ADR-0015(역량 질문), ADR-0017(운영), ADR-0018(시크릿), ADR-0062(읽기 전용 MCP 인터페이스), ADR-0058(소스와 매핑의 직접 적용과 수집의 실행 경로. 예정).
- REQ-143(버전이 있는 계약, 계약이 먼저), REQ-147(API와 CLI), REQ-148(형식 규칙), REQ-149(두 어댑터), REQ-500부터 REQ-517까지(MCP 인터페이스, 예정).
