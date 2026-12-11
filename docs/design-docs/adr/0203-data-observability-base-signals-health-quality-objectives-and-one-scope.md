---
title: ADR-0203 데이터 관측성의 기반 - 실행 보고서의 신호, 계보를 따르는 헬스 상태, KG 버전마다 남기는 품질, 정의 항목인 목표, 한 곳에서 정하는 읽기 범위
kind: decision
status: active
enforced_by:
  - backend/internal/observe/observe_test.go
  - backend/internal/observe/scope_test.go
  - backend/internal/observe/quality_test.go
  - backend/internal/observe/objectives_test.go
  - backend/internal/pgobserve/store_test.go
  - backend/internal/kgread/observe_test.go
  - backend/internal/httpapi/observe_rest_test.go
  - backend/cmd/praxium/observedesk_test.go
touches_protected:
  - docs/product-specs/requirements-operations.md
  - harness/config/architecture.yaml
  - backend/internal/contract/planned/routes.json
updates_docs:
  - docs/design-docs/data-observability.md
amends: []
amends_tests: []
decision_hash: b8634e08ff143e43
amended_by:
  - adr: "0220"
    what: 결정 12의 개수를 읽을 수 있는 호출자(타입으로만 좁은 호출자 포함)
  - adr: "0219"
    what: 품질 측정의 읽는 방식과 판정 일꾼의 나눔, 기록의 보존을 정한다
  - adr: "0232"
    what: 결정 10이 미룬 MCP 툴 `kg_health`, `kg_quality`를 만든다
---
# ADR-0203 데이터 관측성의 기반 - 실행 보고서의 신호, 계보를 따르는 헬스 상태, KG 버전마다 남기는 품질, 정의 항목인 목표, 한 곳에서 정하는 읽기 범위

## 맥락

ADR-0013은 관측성의 전체 설계(8개 영역의 신호, 헬스 상태, 목표, 이상 탐지, 알림)를 정했고 구현은 없었다. 실행 보고서(ADR-0129, ADR-0183), 정의의 계보(ADR-0177), 소비 이력(ADR-0201)은 이미 있다. 이 결정은 알림 묶음이 그 위에 앉을 수 있는 기반만 만든다: REQ-180(신호), REQ-181(헬스 상태), REQ-150(품질), REQ-182(목표), REQ-187(`health`와 `quality` 질의, 응답의 힌트). 읽기는 권한을 거쳐야 하고, 행 단위 범위(ADR-0204)가 같은 때에 만들어진다.

## 결정

1. **신호는 있는 기록에서 만든다.** 실행이 끝났다고 알리는 훅(`ingestsvc.Config.Changed`)이 이제 시작과 끝의 시각, 정의 세트 번호, 안전장치의 이유, 단계별 시간을 함께 준다. `observe.FromRun`이 그 기록의 숫자를 닫힌 이름 목록(지표 26개와 차원)의 신호로 옮길 뿐 다시 세지 않는다. 신호에는 정의의 ID, 숫자, 코드만 있고 소스가 준 값은 없다. 같은 실행을 두 번 알려도 신호는 한 벌이다(키에 실행 번호가 있다).
2. **열린 형식의 내보내기(REQ-188)는 하지 않는다.** 지표의 이름과 차원이 닫힌 목록이어서 내보낼 때 쓸 이름은 이미 정해졌다. 자리만 두었다.
3. **헬스 상태는 가장 새 신호와 정의에서 판정한다.** 판정은 `Evaluate`가 하고, 실행이 끝난 뒤와 5분마다(가정) 돈다. 소스, 데이터셋, 파이프라인(소스의 실행), 피드, 타입, 속성, 링크 타입마다 자기 검사로 `own_state`(healthy, degraded, failing, paused, unknown)를 정하고, 계보의 아래쪽으로 전파한 `health_state`는 위쪽에 나쁜 자원이 있으면 `affected_upstream`이다. 근본 원인은 위로 끝까지 올라간 자원(`cause_refs`)이다. 일시 정지(소스가 꺼졌거나 보류)는 나쁜 상태가 아니다.
4. **품질은 KG의 머리에서 한 번 재서 점으로 남긴다.** 속성의 채워진 비율, 사실·가정·알 수 없음의 비율, 어떤 링크도 닿지 않는 객체의 비율, 중복, 소스 간 충돌, 타입의 객체 수, 신선도다. 점은 창이 `version`인 `metric_point`이고 변경 번호(`change_seq`)가 키이며 머리가 확정 버전이면 버전 ID를 함께 남긴다. 머리가 그대로이면 다시 재지 않는다. 두 점의 비교(`compare`)로 두 버전을 맞대어 본다. 중복은 같은 이름의 객체로 어림한다(가정).
5. **목표는 정의 항목이다**(종류 `objective`, 항목 ID는 `ob.`와 목표의 ID, ADR-0195와 같은 틀). 변경 제안의 흐름 그대로 들어오고 병합 때 문서를 검사한다. 피드, 타입, 속성에 신선도, 온전함, 유효성, 수집량을 선언한다. 판정은 헬스 상태를 구할 때 한 번 하고 `objective_judgement`에 남기며, 기간(기본 28일) 안의 미달 비율이 허용치(기본 5%)를 넘으면 그 목표의 대상은 `degraded`다. 위험 등급은 새 목표 R1, 바꾸거나 지우면 R2다.
6. **저장은 포트 뒤에 둔다.** `observe.Store`의 메모리 구현(`Mem`)과 PostgreSQL 구현(`adapter.pgobserve`, 마이그레이션 0023: `metric_point`, `health_state`, `health_transition`, `objective_judgement`)이 같은 시험을 통과한다. PostgreSQL 서버는 PostgreSQL에, 나머지는 메모리에 둔다.
7. **헬스 상태는 행 하나가 상태, 이유, 이력이다.** 행은 `since`(그 상태가 된 때)를 갖고, 상태가 바뀔 때마다 `health_transition`에 번호 순서대로 한 줄을 더한다.
8. **읽기는 한 곳이 정한 범위를 거친다.** 헬스, 품질, 신호, 목표, 힌트는 모두 `core.kgread.Service.ObserveScope`가 KG를 읽는 읽기 필터(부여와 등급 상한)에서 만든 `observe.Scope`로 걸러진다. 보이는 타입이면 그 타입, 그 속성, 그 타입을 만드는 피드, 데이터셋, 소스가 보이고 아닌 것은 없는 것과 같다(자원 하나를 지목해도 not found). 숨겨진 수는 범위 전체를 읽는 사람에게만 센다. 행 단위 범위가 읽기 필터를 바꾸면 이 한 곳만 바뀐다.
9. **알림이 앉을 자리.** 알림 묶음은 `Store.Transitions(kg, after, limit)`로 상태 전이를 번호 순서로 읽고, 서버 안에서는 `observe.Config.OnTransition`이 판정마다 전이 목록을 준다. 알림은 이 기반의 행을 바꾸지 않고 읽기만 한다.
10. **API.** `GET /v1/metrics`(닫힌 지표 목록), `POST /v1/metrics:query`, `GET /v1/objectives`, `GET /v1/kgs/{kg}/health`, `GET /v1/kgs/{kg}/health/{resource_kind}/{resource_id}`, `POST /v1/kgs/{kg}/queries:health`, `POST /v1/kgs/{kg}/queries:quality`(모두 `read`). 찾기, 객체 읽기, 이웃의 응답(REST와 MCP)의 `meta.health_hint`(`has_unhealthy_inputs`, `worst_state`, `total`, `items`)는 읽은 타입과 속성의 상태에서 만들고 에이전트(MCP)에는 앞의 3개만 준다. 관측성이 없는 서버는 `server.unavailable`이고 힌트가 없다.
11. **하네스.** 새 단위 `core.observe`와 `adapter.pgobserve`를 등록하고 `core.kgread`, `adapter.http`가 `core.observe`를 읽게 한다. 계획된 경로에서 일곱 경로를 뺀다.
12. **행 조건이 있는 호출자(ADR-0204).** 부여가 객체 조건으로 타입의 행을 가르는 호출자는 `observe.Scope`의 `WithRows`로 만든 범위를 받는다(`kgread.ObserveScope`가 읽기 권한의 조건 여부와 타입별 행 범위로 만든다). 행 전체를 읽는 타입만 그 타입과 그 타입으로 이어지는 소스, 데이터셋, 피드의 개수와 비율을 읽는다. 행이 갈린 타입은 개수나 비율이 숨겨진 객체의 존재와 수를 드러내므로, 아래 표처럼 거르거나 거부한다. 범위가 없는 호출자는 이 규칙을 타지 않는다.

    | 길 | 행이 갈린 자원에 대해 |
    | --- | --- |
    | 헬스 상태, 원인 자원, `since` | 그대로 준다(실행이 어떻게 끝났는지로 정해지고 행으로 정해지지 않는다) |
    | 헬스의 `checks`와 원인의 `check` 이름 | 행이나 레코드 수로 정해지는 것(`no_data`, `unbalanced`, `expectation_violated`, `objective:*`)은 뺀다. 상태는 남는다 |
    | 숨겨진 수(`hidden_count`) | 범위 전체를 읽는 호출자에게만 센다(변함없음) |
    | 품질 질의, 목록 | 개수·비율 지표는 빼고 `some_hidden`을 참으로 한다 |
    | 품질 질의, 자원과 개수·비율 지표를 지목 | 거부한다: `permission.not_in_scope`, `reason: row_scope_aggregate` |
    | `POST /v1/metrics:query` | 목록은 같은 규칙으로 거르고, 개수·비율 지표를 자원과 함께 지목하면 같은 코드로 거부한다. 실행 시간, 단계 시간, 신선도, 에러, 보류 지표는 준다 |
    | 목표(`GET /v1/objectives`) | 행이나 레코드로 판정하는 종류(`fill_rate`, `validity`, `volume`)는 빼고, `freshness`는 준다 |
    | `meta.health_hint` | 같은 헬스 행을 쓰므로 원인의 `check` 이름이 같은 규칙으로 빈다 |
    | 링크 타입, KG 전체 지표(`source_conflicts`) | 개수·비율 지표이므로 행이 갈린 호출자에게는 주지 않는다 |

## 이유

- 신호를 다시 세면 실행 보고서와 숫자가 어긋난다. 있는 기록을 옮기면 한 곳의 숫자가 곳곳에서 같다.
- 헬스 상태가 행 하나에 상태, 이유, `since`, 이력을 가지면 알림이 따로 판정하지 않고 읽기만 해도 된다.
- 목표를 정의 항목으로 두면 변경 제안, 검토, 되돌리기를 새로 만들지 않고 그대로 쓴다.
- 범위를 한 곳에서 정하면 KG의 읽기와 관측성이 같은 권한에서 어긋나지 않고, 행 단위 범위 작업이 이 쪽을 건드리지 않는다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 실행기가 신호를 따로 내보낸다 | 보고서와 숫자가 둘이 된다. 실행기를 고치는 일이 크다 |
| 헬스 상태를 읽을 때마다 계산한다 | 읽기마다 계보와 신호를 읽는다. 이력(`since`)과 전이를 남길 수 없다 |
| MCP에 `kg_health`, `kg_quality` 툴을 더한다 | 기본 툴 여섯(ADR-0190, REQ-596)을 늘리는 결정이다. 힌트는 MCP의 읽기 툴 응답에 이미 간다 |
| 품질을 KG의 읽기 때마다 잰다 | 스냅숏을 훑는 일이 읽기마다 든다. 점으로 남겨야 버전끼리 비교한다 |

## 결과

- REQ-150, 180, 181, 182, 187을 닫는다. REQ-187의 MCP 툴 둘, 열린 형식의 내보내기(REQ-188), 이상 탐지(REQ-183), 알림(REQ-184)은 하지 않았다.
- 못 한 것: `as_of`와 `timeline`, 지표의 다운샘플링과 보관 기한, 경쟁 질문의 충족률 목표, 지연과 시차 목표(`latency`, `lag`), 소스 간 충돌의 정확한 수(최근 실행의 문제 수로 어림한다).
- 숫자(5분, 28일, 5%, 중복의 뜻)는 가정이고 클로즈드 베타에서 재서 정한다.
- 판정 간격보다 짧게 변한 상태는 다음 판정까지 보이지 않는다.
