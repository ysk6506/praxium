---
title: 질의 스키마 — 사용자가 SQL로 KG를 묻는 뷰와 함수, 모델 설명, 민감 등급
kind: guide
status: active
follows:
  - docs/design-docs/adr/0080-redesign-storage-and-queries-on-one-postgresql.md
---
# 질의 스키마

사용자가 KG를 SQL로 물을 때 보는 것의 설계예요. 타입 이름의 뷰와 링크 뷰, 객체를 타입 없이 읽는 뷰, 과거 시점 함수, 모델을 설명하는 테이블과 주석, 민감 등급이 숨기는 것, 예시 질의를 정해요. 결정은 ADR-0080에 있어요. **2~8절의 스키마(뷰, 과거 시점 함수, `object_detail`, 모델 설명, 등급마다의 스키마와 역할)는 ADR-0113이 구현했어요.** 그래프 함수(`reachable`, `shortest_path`), 질의 실행기(역할로 바꾸기와 `search_path`를 거는 것), 위험한 내장 함수의 실행 권한을 회수하는 설치 단계(`Harden`)는 ADR-0181이 구현했어요. REST와 MCP의 경로는 아직 구현하지 않은 설계(예정)예요. 제품은 영향 범위나 이중화 같은 도메인의 의미를 계산하지 않아요(ADR-0077, ADR-0078). 사용자가 이 스키마 위에서 질의를 써서 직접 구해요. 예시의 이름과 값은 지어낸 것이에요. 뷰 밑의 테이블은 [새 저장의 모양](storage-shape.md)에, 질의를 돌리는 방어는 [질의 실행기와 읽기의 세 경로](query-execution.md)에 있어요.

## 1. 목적과 다루는 질문

- 사용자와 LLM이 SQL을 처음 쓰면서도 틀리지 않으려면 스키마가 어떤 모양이어야 하나.
- 같은 질의를 호출자의 KG와 민감 등급에 따라 다른 데이터에 어떻게 안전하게 돌리나.
- 모델이 바뀌면(타입, 속성, 링크 타입) 사용자가 보는 것에 어떻게 반영하나.
- 여러 단계를 따라가는 질의와 폭발적으로 느는 범위는 어떻게 감당하나(그래프 함수, 4절).

## 2. 스키마의 구성

- **KG마다, 민감 등급마다 질의 스키마**를 둬요. 이름은 `q_<kg_no>_<등급>`(`open`, `restricted`, `confidential`)이에요. 서버가 호출자의 KG와 등급에 맞춰 검색 경로(`search_path`)를 정하므로 사용자는 스키마 이름을 쓰지 않고 `SELECT name FROM physical_server WHERE …`처럼 써요.
- **높은 등급의 스키마에는 낮은 등급과 달라지는 뷰만** 둬요. 표준 속성은 모두 `open`이라, 달라지는 것은 조직의 커스텀 속성을 가진 타입의 뷰와 그것을 쓰는 뷰뿐이에요. 검색 경로를 높은 것부터 겹쳐요(`q_1_confidential, q_1_restricted, q_1_open`). 낮은 등급의 호출자는 `q_1_open`만 쓸 수 있어요. 전체를 등급마다 두면 3배가 되는 것을 줄여 KG마다 뷰가 약 230개예요(프로토타입에서는 타입 뷰 168, 링크 타입 뷰 55, 공통 뷰 몇 개).
- **큰 적용 중용 스키마**를 따로 한 세트 더 둬요. 지금 테이블에서 읽기 워터마크 이하인 행과 이력에서 그 번호를 덮는 행을 합친 뷰예요([새 저장의 모양](storage-shape.md) 9절). 어느 쪽을 쓸지는 질의 실행기가 질의마다 KG의 헤드 행을 보고 골라요. 이름은 `q_<kg_no>_<등급>_w`이고, 높은 등급이 다른 것만 두는 위 규칙과 달리 등급 3개 모두 완전한 한 세트예요(큰 적용 중에만 쓰는 것이라 단순한 쪽을 골랐어요). 뷰의 행은 읽기 워터마크(`readable_through`) 이하의 현재 행과, 그 번호를 덮는 이력 행이에요. `kg_version`은 이 세트에서도 같아요.
- **역할은 (KG, 민감 등급)마다 하나**예요. 이름은 `pq_<설치 토큰>_<kg_no>_<등급>`이고, 설치 토큰은 DB마다 한 번 정해지는 12자리 16진수예요(마이그레이션 `0008`의 `install_token`). 역할은 DB가 아니라 클러스터에 속하므로 한 클러스터의 DB 2개가 같은 이름을 만들지 않게 해요. 역할은 `NOLOGIN NOINHERIT`이고, 질의 실행기가 질의마다 트랜잭션 안에서 그 역할로 바꿔요(`SET LOCAL ROLE`). 그 역할은 자기 등급과 낮은 등급의 질의 스키마(일반과 `_w` 둘 다)의 `USAGE`, 뷰의 `SELECT`, 제품 함수의 `EXECUTE`만 가져요. 저장 스키마와 다른 KG의 스키마에는 아무 권한이 없어요. PostgreSQL 18에서는 `CREATEROLE`로 만든 역할이라도 만든 계정이 `SET ROLE` 하려면 `GRANT <역할> TO CURRENT_USER WITH SET TRUE, INHERIT FALSE`가 따로 필요해서 실행기가 그렇게 해요. **그 결과 실행 계정은 모든 등급 역할의 멤버라서, 등급 역할로 도는 문장이 `SET ROLE`이나 `RESET ROLE`로 다른 등급의 역할이나 실행 계정으로 오갈 수 있어요(독립 검토가 재현했어요).** 그래서 등급의 분리는 역할만으로 성립하지 않고, 질의 실행기가 `SET`, `RESET`, `SET ROLE`, 여러 문장, `DO`, `CREATE`를 통과시키지 않아야 성립해요(REQ-666, 아직 구현하지 않았어요). 스키마 이름을 적은 질의가 큰 적용 중에 일반 세트를 고르는 경로도 같은 실행기가 막아야 해요. 설치 계정은 슈퍼유저일 필요가 없고 `CREATEROLE`이 있으면 돼요([PostgreSQL 운영](postgres-operations.md)). KG의 격리는 행 조건(`WHERE kg_no = …`)이 아니라 **KG마다의 저장 스키마와 역할**로 해요. 행 조건은 값이 새지 않는다는 보장이 아니라 비용 순서의 결과일 뿐이라서예요(프로토타입에서 확인). 같은 이유로 등급의 값도 행 조건이 아니라 문서를 펼치기 전에 숨길 키를 빼서 지켜요(8절).
- 뷰는 모두 `SELECT`만이에요. 등급 역할은 스키마에 `CREATE`가 없어서 질의 스키마에 객체를 만들 수 없어요. **임시 객체는 막지 않았어요**: DB의 `TEMP` 권한이 `PUBLIC`에게 있어 등급 역할도 임시 표와 임시 함수를 만들 수 있어요. 질의 실행기가 `CREATE`를 거절하는 것(REQ-666)으로 막고, 설치 단계에서 `TEMP` 권한을 회수할지는 그때 정해요(12절).

## 3. 타입 뷰

타입마다 뷰 하나예요. 이름은 타입 이름이고(`physical_server`) 사용자는 이것을 일반 테이블처럼 써요.

| 컬럼 | 설명 |
|---|---|
| `id` | 조인 키(`obj_no`). DB 전체에서 하나뿐이고 다시 쓰지 않는 번호예요 |
| `ref` | 밖에서 기억하는 참조(해시 id). 에이전트는 이 값을 메모리에 둬요 |
| `name` | 객체의 이름 |
| 표준 속성의 컬럼 | 모델의 속성 이름. 형은 [새 저장의 모양](storage-shape.md) 6절의 표를 따라요 |
| 상태의 컬럼 | `lifecycle_state`, `oper_state`와 그 시각, 그 타입의 변동 속성 |
| 커스텀 속성의 컬럼 | 조직이 더한 속성. 이름은 아래 규칙을 따라요 |
| `min_grade` | 그 객체의 속성들 가운데 가장 약한 근거 등급 |
| `provenance` | 속성마다의 출처(근거 등급, 근거 종류, 시각, 소스 참조)를 담은 `jsonb`. 속성 번호가 아니라 이름이 키예요. 안의 키는 `g`(근거 등급), `b`(근거 종류), `t`(시각), `r`(소스 참조)이고 값은 넣지 않아요(값은 컬럼에 있어요) |

- **부모 타입의 뷰는 자식 뷰의 합집합**(`UNION ALL`)이에요. 부모의 속성을 자식이 모두 물려받으므로 부모 뷰의 컬럼은 부모의 속성이고 자식 뷰에는 그것이 모두 있어요. 이 규칙은 [모델](kg-model.md)에도 적어요.
- **컬럼 이름의 규칙(커스텀 속성)**: 조직 속성의 이름은 `org.snake_case`처럼 점이 있어요(ADR-0050, ADR-0053). 뷰의 컬럼 이름은 **속성의 이름 그대로**이고 점이 있어서 큰따옴표로 감싸요(`"org.rack_owner"`). 표준 속성은 점이 없어서 겹치지 않아요. `SELECT s.name, s."org.rack_owner" FROM physical_server s`처럼 써요. 구현이 이 규칙대로예요. 속성의 이름이 `name`이면 컬럼을 따로 두지 않고(객체의 `name`이 그것이에요) `provenance`와 `attribute`에만 나와요. 객체의 `name`은 모든 등급이 보므로 모델 검사가 속성 `name`의 민감 등급이 `open`이 아닌 것을 거절해요. 변동 속성은 `<이름>`과 `<이름>_at`(소스가 값을 본 시각) 두 컬럼이에요. 컬럼 이름이 겹치거나 PostgreSQL의 이름 길이(63바이트)를 넘거나 예약된 이름(`object`, `link` 같은 공통 뷰의 이름)과 같으면 계획 단계에서 거절해요. 근거 등급은 문자열(`fact`, `assumed`, `unknown`)로 보여요.
- **이름을 바꾼 속성**: 질의 스키마에는 옛 이름의 별칭을 두지 않아요. 스키마 관리기가 일을 할 때(속성이나 타입이 더해질 때 등)는 뷰와 함수와 설명이 바뀐 질의 스키마를 새 이름으로 통째로 다시 만들고 테이블은 건드리지 않아요. 이름만 바뀐 모델은 모델의 해시가 같아서(이름은 해시에 들어가지 않아요) 저장 스키마에는 할 일이 없지만, 질의 스키마의 단계는 새 이름을 담아 그 표시가 달라지므로 서버가 시작할 때 다시 만들어요([ADR-0126](adr/0126-make-and-adjust-a-kg-in-steps-one-query-schema-to-a-transaction.md)). 옛 이름을 쓰던 저장한 질의는 업그레이드할 때의 재검사에서 깨진 것으로 드러나요([저장한 질의와 간선 정의](saved-queries.md) 3절). 별칭을 둘지는 정하지 않았어요.
- 값의 형이 모델과 다르게 들어가는 일은 쓰기 전의 모델 검사가 막아서, 뷰는 읽을 때 형 오류를 내지 않아요.

## 4. 링크 뷰

- **`link(type, src, dst, grade, basis, props)`**: 링크 전체. `type`은 링크 타입 이름, `src`와 `dst`는 `id`, `grade`는 근거 등급(`fact`, `assumed`, `unknown`), `basis`는 근거 종류, `props`는 링크 속성(`jsonb`)이에요.
- **링크 타입마다의 뷰**(`mounted_in`, `runs_on` 같은 이름): `src`, `dst`, `grade`, `basis`와 그 링크 타입의 속성 컬럼(링크 타입 55개 가운데 속성을 가진 것은 11개)이에요. 방향이 있고, 반대 방향은 `src`와 `dst`를 바꿔 쓰거나 `direction`을 받는 함수로 해요.
- 간선에 속성 조건이 필요하면(예: "주 경로만") **간선 정의**를 써서 사용자가 만든 뷰를 이 스키마에 더해요([저장한 질의와 간선 정의](saved-queries.md) 5절). 제품은 무엇이 의존이고 무엇이 이중화인지 전제하지 않아요.

## 5. 타입을 구분하지 않는 뷰

| 뷰 | 컬럼 | 쓰임 |
|---|---|---|
| `object` | `id`, `ref`, `type`(타입 이름), `name`, 상태 2개 | 타입 없이 이름이나 참조로 찾기, 이웃의 이름 읽기 |
| `object_detail(id)` | 함수. `id`, `ref`, `type`, `name`, `min_grade`, `attributes`(속성을 이름 키로 펼친 `jsonb`, 값은 `v`, 출처는 `g` `b` `t` `r`)를 담은 `jsonb` 하나. 없는 번호는 `null` | 한 객체를 모든 속성과 함께 읽기. 문서의 번호 키를 이름으로 바꾼 것이에요 |
| `attribute` | `id`, `name`, `value`, `grade`, `basis`, `seen_at` | 속성을 한 행씩 펼친 것. **느린 경로**예요(스캔에 쓰지 않아요) |
| `identifier` | `id`, `scheme`, `value`, `scope` | 객체가 다른 시스템에서 가진 식별자(일련번호, 관리 시스템의 id) |
| `redundancy_status` | `id`, `name`, `type`, `members`, `alive`, `down`, `unknown`, `min_alive`, `min_alive_source`, `min_alive_grade`, `spare`, `status`, `status_facts_only` | 이중화 그룹마다의 평가. `status`는 `ok`, `failed`, `unknown`이고, 임계를 소스가 주지 않으면 종류별 기본값(`min_alive_source` = `default`, 등급 `assumed`)을 써요. `status_facts_only`는 가정을 쓰지 않아요. `status = 'ok' AND spare = 0`이 여유 0인 그룹이에요. 그룹, `MEMBER_OF`, `oper_state`가 있는 모델에서만 있어요(ADR-0199). 모델이 정하는 일이고 등급이 정하지 않아요 |
| `allotment_status` | `id`, `name`, `resource_kind`, `allotted`, `ordered`, `received`, `installed_gpus`, `limit_total`, `used_gpu_hours`, `status` | 용량 배분마다 주문, 입고, 설치된 GPU, 한도, 쓴 시간을 견줘요(ADR-0243). 모든 등급에 있고 데이터가 없으면 빈 결과예요. 더 높은 등급의 속성에서 계산하는 컬럼은 그 등급에서 빠져요(`open`에서는 `used_gpu_hours`). 뷰가 없어지는 일은 없어요(ADR-0261) |
| `identity_event` | `change_seq`, `ord`, `applied_at`, `kind`, `retired`, `survivor`, `link_map` | 객체 식별의 병합, 분리, 되살림 이력(ADR-0199) |
| `kg_version` | `version_id`, `version_no`, `change_seq`, `sealed_at`, `kind` | 확정한 KG의 버전. 변경 번호이므로 `<타입>_at`에 그대로 써요 |
| `change`, `value_change` | `change`는 `change_seq`, `applied_at`, `kind`, `entity`, `entity_id`, `change`. `value_change`는 `change_seq`, `applied_at`, `id`, `name` | 변경 기록과, 변동 값이 바뀐 때(값은 없어요: KG는 현재 값만 가져요). `value_change`는 등급이 보는 속성만 보여요 |

- `object`의 `type` 컬럼은 `model_type`을 조인해서 얻어요. 행마다 부분 질의로 이름을 찾으면 규모에 비례해 느려요(프로토타입: 116만 객체에서 타입별 개수가 6.8초, 3천만에서 100~170초로 추정).
- **함수의 권한**: `object_detail`과 `<타입>_at`은 등급마다 하나씩 만들어서 등급이 함수 안에 들어 있고(호출자가 올릴 수 있는 인자가 아니에요), `SECURITY DEFINER`에 `search_path`를 고정(`pg_catalog, pg_temp`)하고 `PUBLIC`의 실행 권한을 회수해요. 질의 역할이 저장 스키마의 테이블을 못 읽으므로 함수는 소유자의 권한으로 읽어요. 뷰 안에서 부르는 함수는 호출자의 `EXECUTE`가 필요해서 시각 변환 함수 `public.praxium_ts`만 `PUBLIC`이 실행해요.

## 6. 과거 시점

타입마다 **`<타입 이름>_at(시점)`** 함수가 있어요(예: `physical_server_at(1200)`). 시점은 변경 번호이고, 지금 테이블과 이력 테이블을 합쳐 그 번호의 모습을 줘요. 변동 속성은 이력이 없으므로 이 결과에 없어요(현재 상태 뷰에서 변동 속성과 그 시각 컬럼을 뺀 같은 컬럼이에요). 읽을 수 없는 번호(이력의 하한보다 작거나 읽기 워터마크보다 큰 번호, `NULL`)는 빈 결과가 아니라 오류(SQLSTATE `PXNRD`)예요. 온전해 보이지만 온전하지 않은 답을 막으려는 것이에요. 이 경로는 **느려요**: 프로토타입에서 가상 머신 12.7만 행의 개수를 구하는 데 약 0.39초였어요. 한 객체의 이력만 읽는 것은 이력 테이블에서 직접 읽어 0.1ms였어요. 과거 시점과 변경 기록도 민감 등급이 같은 집합으로 걸러요(8절).

## 7. 모델 설명

LLM이 타입 뷰 168개에서 맞는 질의를 쓰려면 스키마가 스스로를 설명해야 해요(프로토타입의 테스트용 스키마는 컬럼 이름과 형만으로 3,361줄, 70kB예요).

- **모든 뷰와 컬럼에 `COMMENT`**를 달아요. 열거 값과 단위는 컬럼 설명에 실어요.
- **모델 설명 테이블 4개**: 저장 스키마의 테이블이고, 질의 스키마에는 그 읽기 전용 뷰가 있어요(사용자는 뷰를 읽어요):

| 테이블 | 내용 |
|---|---|
| `model_type` | 타입 이름, 부모, 설명, 계층 |
| `model_attribute` | 타입, 속성 이름, 값 형, 단위, 열거 값, "검색에 쓴다" 표시, 설명 |
| `model_link_type` | 링크 타입 이름, 속성, 설명 |
| `model_link_rule` | **어느 타입을 어느 링크 타입이 연결하는가**(출발 타입, 링크 타입, 도착 타입, 개수 제약) |

- **스키마 설명은 걸러서 나눠 줘요.** `kg_schema`(MCP 툴)와 스키마 설명 REST 경로는 통째로 주지 않고 키워드로 찾기와 타입 하나 보기를 줘요. 호출자의 민감 등급으로 거르고, 링크 규칙에서 **조인 예시 문장**을 함께 줘요(`physical_server.id = mounted_in.src AND mounted_in.dst = rack.id`). 그래프를 SQL로 쓸 때 틀리는 곳이 조인의 방향이라서예요(추측).
- 완전성 선언("모른다"와 "없다"의 구분)은 모델 설명에 싣고 안내서에 적어요. 반조인("가상 머신이 없는 호스트")은 SQL에서 "없다"로 답하는데, 소스가 그 데이터를 다 주었는지는 피드의 완전성 선언에 있어요([모델](kg-model.md) 9.3절).
- 표준 모델에 남기는 의미는 구조(타입, 속성, 링크 타입, 연결 규칙, 개수 제약)예요. 계산을 위한 의미(전파, 채널, 인자)는 모델에서 빼요(ADR-0080의 순서에서 두 번째 제거 단계).

## 8. 민감 등급이 숨기는 것

- **숨기는 것은 값이에요.** 낮은 등급의 스키마에는 그 속성의 컬럼이 없어요. `provenance`, `attribute`, `object_detail`, 과거 시점 함수, 변경 기록도 같은 속성 번호의 집합으로 걸러요. 뷰와 함수를 만드는 코드 한 곳이 "이 등급에서 보이는 속성 번호의 집합"으로 전부를 거르고, 테스트가 그것을 잠가요(한 곳에서 필터링). 그 한 곳은 `pgschema`의 `qgrade.go`(`attrGrades`와 `VisibleAttrNos`)이고, 속성의 민감도를 읽는 코드가 이 파일 밖에 없음을 소스를 검사하는 테스트가 확인해요. 모델 설명 뷰(`model_attribute`)와 `value_change`도 같은 집합으로 걸러요.
- **값을 지키는 것은 펼치기 전에 숨길 키를 빼는 것이고, 행 조건은 보장이 아니에요.** 문서를 통째로 펼치는 `attribute` 뷰(일반 세트와 `_w` 세트)와 `object_detail`은 `doc - ARRAY['11', '12']::text[]`를 펼쳐요(`qgrade.go`의 `withoutHidden`). 먼저 펼쳐 놓고 행 조건(`attr_no <> ALL (…)`)으로 거르면, 뷰가 `security_barrier`가 아니라서 계획기가 호출자의 `WHERE`에 적은 조건(형 변환 오류, 0 나누기, 비용이 아주 낮은 함수)을 행 조건보다 먼저 숨은 값에 돌릴 수 있어요. 오류 메시지에 값이 나오거나 "오류가 났다/안 났다"로 값의 길이를 알아내거나 호출자의 함수가 값을 봐요(독립 검토가 비슈퍼유저 역할의 `SELECT` 한 줄로 재현했어요). 번호 하나를 정해 읽는 곳(타입 뷰, `<타입>_at`, `provenance`, `link`)은 보이는 번호만 식에 적어서 숨은 키를 열지 않아요. 행 조건은 두 번째 방어선으로 남겨요. `security_barrier`는 쓰지 않아요(아래 "행 단위의 범위 제한" 항목). 테스트가 슈퍼유저가 만들어 `EXECUTE`를 준 비용 낮은 함수와 오류 오라클(값을 오류나 0 나누기로 알아내는 조건)로 모든 면을 확인해요(REQ-626).
- **등급 밖의 면**: 객체의 이름(`name` 열)과 참조(`ref`), `min_grade`, `change`의 변경 표시, 모델 설명(`model_attribute`의 이름, 설명, 열거값과 `value_change`의 속성 이름)은 속성 번호로 거르지 않아요. 값이 아니라 메타데이터이고, **모델 설명은 등급 밖의 메타데이터**예요(숨은 속성의 이름과 설명이 호출자의 함수에 보일 수 있어요). 값이 새는 경로 2가지는 모델 검사가 막아요: 속성 `name`은 `open`이어야 하고, 식별 키의 속성은 `open`이어야 해요(키의 값이 등급 없는 `identifier` 뷰에 나와서예요).
- **카탈로그로 보이는 것은 허용해요**(제품 책임자가 승인했어요). 높은 등급 속성의 이름이 DB의 카탈로그로 보일 수 있어요. 프로토타입에서 낮은 등급의 역할이 볼 수 있었던 것: 역할 이름 22개, 함수의 본문, 다른 KG의 테이블 개수(`pg_class`의 추정), 통계 객체 정의, `version()`, `pg_settings`예요. 프로토타입의 테스트는 높은 등급 뷰의 이름을 스키마로 풀어서 거절됐지만(스키마 `USAGE`가 없어요), 카탈로그(`pg_class`, `pg_attribute`, `pg_views`)를 직접 조인하면 높은 등급의 열 이름과 뷰의 정의가 보여요. 그래서 이름은 비밀이 아니에요. **카탈로그에 비밀을 두지 않아요**(함수 본문, 주석, 뷰의 정의, 속성 설명에 값이나 키를 넣지 않아요). 다만 질의 화면(`Screen`)은 ADR-0252부터 이 카탈로그를 읽는 질의(`pg_*`, `information_schema`, 서버 정보 함수, `oid`와 `reg*` 캐스트)를 허용 목록으로 거절해요([질의 실행기](query-execution.md) 2.3절). DB 역할의 권한은 그대로이고 화면은 보이는 것을 줄이는 한 겹이에요.
- **행 단위의 범위 제한(객체 조건)은 범위가 있는 호출자의 짝 스키마에서만 해요(ADR-0204).** 범위용 속성(`scope_key`)이 있는 모델의 (KG, 등급)마다 짝 스키마 `q_<kg>_<등급>_r`(시점 고정용 `_r_w`)가 더 있고, 그 뷰와 함수는 `security_barrier`이고 행을 `praxium.row_scope`(트랜잭션 설정, 실행기가 거는 JSON)로 자른 뒤에야 호출자의 조건을 실행해요 판정은 함수 `row_scope_ok`(STABLE) 하나이고 설정은 같은 규칙을 한 번만 적어서, 타입이 많아도 계획과 설정이 커지지 않아요. 범위 없는 호출자는 지금의 스키마를 그대로 읽으므로 비용이 같아요. 값이 비교(`=`)와 `ANY`처럼 누출 방지 표시가 있는 연산인 범위 조건은 범위용 속성의 식 인덱스로 내려가요. 호출자 문장의 `LIKE`, 정규식, `numeric` 비교, `jsonb` 연산 같은 누출 방지 표시가 없는 조건은 뷰 안으로 내려가지 않아서, 프로토타입이 잰 대로(7단계 패턴이 수십 배) 범위 있는 호출자의 다단계 조인은 느릴 수 있어요. 그 비용은 범위 있는 호출자만 내요. 조인 순서 한도를 올리는 것은 하지 않아요. 호출자가 짝 스키마의 이름을 부르거나 설정을 바꾸는 것은 질의 실행기의 방어(`CheckSchemas`, 화면)가 막아요.
- **조인 순서 탐색의 한도**는 PostgreSQL의 기본값을 유지해요. 올리면 계획 시간이 87~125ms로 늘어요(프로토타입의 7단계 패턴).

## 9. 예시 질의

이름과 값은 지어낸 것이에요(`example.test`). 안내서와 `kg_schema`의 예시 질의로 같이 줘요.

```sql
-- 1) 속성 검색: 메모리가 64GiB를 넘는 리눅스 가상 머신
SELECT id, name, oper_state FROM virtual_machine
WHERE guest_os_family = 'linux' AND memory_gib > 64 ORDER BY name LIMIT 100;

-- 2) 조인: 랙 rack-a-01에 장착된 서버 (링크 규칙의 본보기 문장대로)
SELECT s.name FROM physical_server s
JOIN mounted_in m ON m.src = s.id JOIN rack r ON r.id = m.dst
WHERE r.name = 'rack-a-01';

-- 3) 이웃: 참조로 찾은 객체에 이어진 모든 객체(방향 무관)
WITH me AS (SELECT id FROM object WHERE ref = $1)
SELECT l.type, o.name FROM link l JOIN me ON l.src = me.id JOIN object o ON o.id = l.dst
UNION ALL
SELECT l.type, o.name FROM link l JOIN me ON l.dst = me.id JOIN object o ON o.id = l.src;

-- 4) 집계: 랙마다 서버 수
SELECT r.name, count(*) AS servers FROM rack r
JOIN mounted_in m ON m.dst = r.id GROUP BY r.name ORDER BY servers DESC LIMIT 20;

-- 5) 도달 집합: 호스트 하나가 멈추면 영향받는 객체를 사용자가 정의한 간선으로 구한다
SELECT o.name, r.depth
FROM reachable(start => (SELECT id FROM object WHERE ref = $1),
               edges => ARRAY['runs_on', 'mounted_in'], direction => 'in',
               max_depth => 6, max_nodes => 50000) r
JOIN object o ON o.id = r.id;

-- 6) 과거 시점: 변경 번호 1200 때 코어가 64개 이상이던 물리 서버(변동 속성과 상태는 이력이 없어 쓸 수 없어요)
SELECT name FROM physical_server_at(1200) WHERE total_cores >= 64;

-- 7) 반조인: 가상 머신이 하나도 없는 하이퍼바이저 호스트(가상 머신은 hypervisor_host 위에서 돌아요)
SELECT h.name FROM hypervisor_host h
WHERE NOT EXISTS (SELECT 1 FROM runs_on e WHERE e.dst = h.id);
```

- 5번의 "영향받는 객체"가 무엇인지(`runs_on`만 볼지, 전원 의존도 볼지)는 사용자가 정해요. 제품은 의미를 전제하지 않아요. 함수의 인자와 돌려주는 열은 [질의 실행기와 읽기의 세 경로](query-execution.md) 3절에 있어요.
- 이웃 펼치기나 도달 집합의 결과를 사람이 읽는 이름으로 바꾸는 것은 `object`와의 조인이에요.
- 예시의 `$1`은 값 플레이스홀더예요. 화면과 REST의 임의 질의에서 값을 주는 방식은 구현할 때 정해요(저장한 질의는 `:이름`이에요, [저장한 질의와 간선 정의](saved-queries.md) 2절).
- 6번과 7번의 이름(`total_cores`, `hypervisor_host`, `runs_on`)은 표준 모델의 것이에요. 7번은 "없다"가 "모른다"일 수 있어요. 소스의 완전성 선언을 모델 설명에서 확인해요(7절).

## 10. 재귀 SQL의 올바른 형태와 폭주하는 형태

그래프 함수 대신 재귀 SQL을 직접 쓰는 것을 막지 않아요. 재귀 SQL은 함수보다 빠를 때가 많아요(프로토타입: 사이트 아래 전체 0.44초 대 함수 1.29초). 대신 예산이 없어요. 안내서에 올바른 형태와 폭주하는 형태를 적어요.

```sql
-- 올바른 꼴: id만 UNION으로 모아 방문 집합을 만든다. 순환과 중복에 안전하다
WITH RECURSIVE reach(id) AS (
  SELECT dst FROM runs_on WHERE src = $1
  UNION
  SELECT e.dst FROM reach r JOIN runs_on e ON e.src = r.id
)
SELECT id FROM reach LIMIT 10000;
```

```sql
-- 터지는 꼴: 깊이 열이 있어 UNION의 중복 제거가 듣지 않고, 양방향이라 되돌아간다
WITH RECURSIVE walk(id, depth) AS (
  SELECT $1::bigint, 0
  UNION
  SELECT CASE WHEN l.src = w.id THEN l.dst ELSE l.src END, w.depth + 1
  FROM walk w JOIN link l ON l.src = w.id OR l.dst = w.id
)
SELECT * FROM walk;
```

- 규칙: (가) 재귀 안에서는 id만 모으고 깊이는 열로 넣지 않아요(깊이가 필요하면 그래프 함수). (나) 방향을 하나로 해요. (다) 바깥에 `LIMIT`을 걸어요(재귀 질의는 바깥이 100행만 받으면 몇 번 돌고 멈춰요). (라) 경로를 세거나 나열하는 재귀는 쓰지 않아요(모든 규모에서 한도에 걸려요).
- **폭주하는 형태는 한도가 끊어요.** 프로토타입에서 위와 같은 재귀 SQL 8개를 30초 동안 함께 돌렸을 때 서버 프로세스의 개인 메모리가 최고 1.86GB(기계 8GB의 23%)였고 서버는 정상이었으며 끝나자 곧 평소로 돌아왔어요. 세션당 초당 약 20MB로 자라요. 시한과 임시 파일 한도와 풀 크기가 이 값을 정해요([질의 실행기와 읽기의 세 경로](query-execution.md) 2절).

## 11. 알려진 한계와 가정

- 카탈로그로 보이는 이름이 있어요(8절). 범위가 있는 호출자는 다단계 조인이 느릴 수 있어요(8절). 모델 설명과 변경 기록에서 숨은 속성의 이름이 보일 수 있어요(8절의 등급 밖의 면).
- 질의 스키마는 이름마다 한 트랜잭션으로 만들고 지워요. 질의 스키마마다 만든 단계의 해시를 스키마의 주석으로 남기고(`praxium query plan <해시>`), 서버가 시작할 때(`AdjustOldSchemas`)와 스키마 관리기가 일을 할 때 주석이 없거나 계획과 다른 질의 스키마만 지우고 다시 만들어요. 그래서 뷰의 SQL만 바꾸는 변경도 생성기 버전을 올리지 않고 다음 시작에 반영돼요([ADR-0126](adr/0126-make-and-adjust-a-kg-in-steps-one-query-schema-to-a-transaction.md)). 표준 모델에서는 가장 낮은 등급의 두 스키마(일반과 `_w`)가 뷰와 함수를 거의 다 가져서 무겁고(만드는 트랜잭션 하나가 잠금 약 1,300개, 측정), 나머지 4개는 가벼워요.
- 뷰의 수가 많아서(표준 모델의 한 KG에 6개 스키마를 합쳐 뷰 468개와 함수 338개, 836문장을 만드는 데 약 1.7초, 이미 있는 위에 다시 만들면 약 1.4초) 질의를 처음 돌리는 연결이 카탈로그를 읽는 데 메모리를 써요(프로토타입: 뷰 232개를 읽은 뒤 연결 메모리 14MB).
- 이름 변경의 별칭이 없어요. 사용자 질의가 모델 변경에 깨질 수 있어요. 저장한 질의는 업그레이드할 때와 정의 변경 때 다시 검사해요.

## 12. 미결 사항

- 행 단위의 범위 제한의 방법.
- 이름을 바꾼 속성의 옛 이름 별칭.
- 질의 실행기의 필수 조건(REQ-666): 등급 역할의 `SET ROLE`과 `RESET ROLE`, `TEMP` 권한의 임시 객체, 스키마 이름을 적은 질의가 큰 적용 중에 일반 세트를 고르는 경로를 실행기가 막아야 해요. 등급마다 `LOGIN` 역할로 따로 연결하는 대안(멤버십 자체를 없애요)은 이번에는 고르지 않았어요([ADR-0113](adr/0113-query-schema-roles-views-functions-and-the-one-place-grades-are-cut.md)).
- 같은 클러스터에 복사한 DB는 설치 토큰이 같아 역할을 공유하고 한쪽의 KG 삭제가 실패해요. 베타 전에 고쳐요.
- 위험한 내장 함수(`pg_sleep` 같은 것)의 실행 권한을 회수하는 설치 단계. 비슈퍼유저의 `REVOKE`는 내장 함수에 효과가 없어서(PostgreSQL 18에서 확인) 단계의 모양은 질의 실행기의 변경이 정해요.
- 도달 집합의 시작점이 여럿일 때의 형태, 한도가 있는 경로 함수(`paths`)를 세 번째 그래프 함수로 둘지(프로토타입 뒤에 정해요).

## 13. 관련

ADR-0080(결정), ADR-0077과 ADR-0078(영향 범위를 제품이 계산하지 않는다). 설계 문서: [새 저장의 모양](storage-shape.md), [질의 실행기와 읽기의 세 경로](query-execution.md), [저장한 질의와 간선 정의](saved-queries.md), [접근 제어](access-control.md). 요구사항: REQ-233, REQ-572~576, REQ-626, REQ-627, REQ-666.
