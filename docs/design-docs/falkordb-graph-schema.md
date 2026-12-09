---
title: FalkorDB 그래프의 모양 — 레이블, 관계, 속성, 값, 메타 노드, 인덱스 (스키마 버전 1)
kind: guide
status: active
follows:
  - docs/design-docs/adr/0172-copying-the-kgs-into-falkordb-graphs.md
  - docs/design-docs/adr/0207-falkordb-on-both-lines-without-reading-error-words.md
covers:
  - backend/internal/falkorsink/shape.go
  - backend/internal/falkorsink/export.go
---
# FalkorDB 그래프의 모양

KG를 FalkorDB로 복사하면(ADR-0172) 그래프가 생기고, 그래프에 직접 Cypher를 쓰는 사람과 도구는 이 모양에 기대요. 그래서 이 모양은 **공개 계약**이에요. 모양이 바뀌면 아래의 스키마 버전을 올리고 이 문서를 고쳐요. 모양을 바꾸는 코드는 `falkorsink.SchemaVersion`과 이 문서의 아래 줄이 같지 않으면 시험에서 걸려요(`TestTheShapeOfTheGraphIsFixed`).

스키마 버전: 1

버전을 올리는 때는 쿼리 하나가 달라진 결과를 받을 수 있는 변경이에요: 레이블, 관계 타입, 속성 이름, 값의 형식, 메타 노드의 속성이 바뀌거나 없어질 때. 속성이나 인덱스를 **더하는** 것은 올리지 않아요(기존 쿼리가 그대로 돼요). 그래프의 `PraxiumGraph` 메타 노드가 `schema_version`을 가지고 있어서, 쿼리를 쓰는 쪽이 자기가 기대한 버전인지 확인할 수 있어요.

## 1. 그래프 하나는 KG 하나예요

- 이름은 기본 `praxium_{kg}`이에요(그래프 저장소에서 KG마다 바꿀 수 있어요).
- 그래프는 KG의 **사본**이에요. 진실은 PostgreSQL이고, 그래프를 고쳐도 KG는 바뀌지 않아요. 다음 전체 적재가 그래프를 지우고 다시 만들어요.
- 그래프에는 KG의 읽기 통제가 없어요. 그래서 민감 등급이 그래프 저장소의 `max_sensitivity`보다 높은 속성은 **복사하지 않아요**(7절).

## 2. 노드: 객체 하나가 노드 하나예요

| 무엇 | 규칙 |
|---|---|
| 레이블 | 객체 타입의 이름 그대로예요(`PhysicalServer`, `Rack`). 영문자로 시작하고 영문자, 숫자, 밑줄만, 128자까지예요 |
| 상위 타입의 레이블 | 타입에 상위 타입이 있으면 그 이름들도 레이블로 달아요(가까운 쪽부터). 그래서 `MATCH (n:NetworkDevice)`가 그 아래의 `Switch`, `Router`도 찾아요. 노드를 만든 레이블(자기 타입)은 `MERGE`로, 상위 타입 레이블은 `SET n:`로 달아요 |
| `praxium_id` | 객체 ID(`obj_...`). 노드마다 하나이고 같은 레이블 안에서 유일해요 |
| `praxium_name` | 표시 이름. 없으면 속성을 두지 않아요 |
| 그 밖의 속성 | KG의 현재 값이에요(3절). 속성 이름은 모델의 속성 이름 그대로(snake_case, `org.`나 `ext.`로 시작하는 이름은 점이 들어요) |
| 예약 | `praxium_`로 시작하는 속성 이름은 프락시움이 써요. 모델의 속성은 이 접두사를 쓰지 않아요. 레이블 `PraxiumGraph`는 메타 노드의 것이라서 같은 이름의 타입은 적재를 거절해요 |

휘발성 값(전원 상태 같은)도 속성으로 들어가요(마지막 적재 때의 값). 닫힌(퇴역한) 객체의 노드는 관계와 함께 지워요.

## 3. 값의 형식

| KG의 값 | 속성의 값 |
|---|---|
| 글, 열거 | 글 |
| 참거짓 | 불 |
| 정수 | 정수 |
| 소수가 있는 수 | 실수. `2.0`을 보내서 정수로 저장되지 않아요 |
| 수량(`quantity`) | `<이름>`에 수, `<이름>_unit`에 단위 글. 정수로 떨어지는 값은 정수, 아니면 실수예요 |
| 시각, 날짜 | ISO 8601 글(`2030-01-01T00:00:00Z`). 글이라서 같은 형식끼리는 글 비교로 순서가 맞아요 |
| 여러 값 | 글만, 참거짓만, 정수만 든 목록은 목록이에요. 종류가 섞인 목록, 맵, 중첩 목록은 JSON 글이에요 |
| 64비트 정수를 넘는 십진수 | 실수 |
| NaN, 무한대 | 속성을 두지 않고 글로 둬요(그래프에는 리터럴이 없어요) |
| 없는 값(`null`) | 속성이 없어요. `n.x IS NULL`로 찾아요 |

## 4. 관계: 링크 하나가 관계 하나예요

| 무엇 | 규칙 |
|---|---|
| 타입 | 링크 타입의 이름 그대로예요(`MOUNTED_IN`, `LOCATED_IN`) |
| 방향 | KG의 링크 방향(출발 객체에서 도착 객체로)이에요 |
| `praxium_id` | 링크 ID(`lnk_...`) |
| 그 밖의 속성 | 링크의 속성이에요(`position_u` 같은). 값은 3절과 같아요 |

양 끝 노드 중 하나가 그래프에 없는 링크는 쓰지 않아요.

## 5. 메타 노드: 이 그래프가 무엇인지

그래프마다 레이블 `PraxiumGraph` 노드가 하나 있어요. 모든 적재가 **끝나면서 마지막에** 갱신해요. 그래서 이 노드가 말하는 변경 번호까지는 데이터가 다 들어 있다고 믿어도 돼요. 노드를 세는 쿼리는 `MATCH (n:PhysicalServer)`처럼 레이블을 붙이거나 메타 노드를 빼야 해요.

| 속성 | 뜻 |
|---|---|
| `praxium_id` | KG의 ID |
| `kg` | KG의 이름 |
| `kg_version_id` | 적재한 변경 번호 이하에서 가장 최근에 봉인한 KG 버전의 ID. 아직 봉인한 버전이 없으면 빈 글 |
| `applied_seq` | 이 그래프가 반영한 KG의 변경 번호(정수) |
| `generation` | KG의 세대(복원하면 바뀌어요) |
| `schema_version` | 이 문서의 스키마 버전(정수) |
| `max_sensitivity` | 이 그래프에 넣은 가장 높은 민감 등급(`open`, `restricted`, `confidential`) |
| `loaded_at` | 마지막으로 쓴 때(UTC, ISO 8601) |

바뀐 것이 없는 적재는 아무것도 쓰지 않아서 `loaded_at`도 그대로예요.

## 6. 인덱스

적재가 만들고(서버가 목록으로 돌려주는 `CALL db.indexes()`를 보고 없는 것만 만들어요), 쿼리가 값으로 찾을 때 써요.

- 모든 레이블(타입과 상위 타입)의 `praxium_id`, `praxium_name`.
- 타입의 식별 키를 이루는 속성(`serial_number` 같은). 그 타입의 레이블에만 있어요.

## 7. 민감 등급

KG의 속성은 `open`, `restricted`, `confidential` 등급을 가져요. 그래프 저장소의 `max_sensitivity`(기본 `open`)보다 높은 등급의 속성은 노드와 관계에 **들어가지 않아요**. 값을 바꾸면(예: `open`에서 `restricted`로) 그래프를 다시 적재해야 해요. 낮추면 이미 들어간 값이 그래프에 남아 있어서 다시 적재해야 지워져요. 그래프 저장소를 바꾸는 응답이 이 사실을 알려요(`reload_required`). 낮춘 뒤 다시 적재하기 전에는 메타 노드의 `max_sensitivity`가 그대로 높아서, REST와 MCP의 Cypher 질의는 그 높은 등급을 요구해요(저장소의 값과 메타 노드의 값 가운데 높은 쪽이에요).

## 8. 읽기

REST `POST /v1/kgs/{kg}/graph-store:query`와 MCP 툴 `kg_cypher`가 이 그래프를 읽기 전용(`GRAPH.RO_QUERY`)으로 물어요. 한도, 자격, 감사는 ADR-0207에 있어요. FalkorDB에 직접 접속해도 되지만, 그 접속은 프락시움의 권한과 감사를 거치지 않아요([안내서](../guides/operate-the-server.md)의 8절).
