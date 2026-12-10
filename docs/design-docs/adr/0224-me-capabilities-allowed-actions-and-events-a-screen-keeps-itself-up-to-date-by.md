---
title: ADR-0224 화면이 할 수 있는 일을 알고 바뀐 것을 받는 길 - `/v1/me`, `/v1/capabilities`, 하나의 `allowed_actions`, 이벤트 종류 확대, 지표 변화 알림
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/me_test.go
  - backend/internal/httpapi/actions_test.go
  - backend/internal/httpapi/events_more_test.go
  - backend/internal/events/kinds_more_test.go
  - backend/internal/observe/watch_test.go
  - backend/internal/definitions/notify_test.go
  - backend/cmd/praxium/eventnotes_test.go
touches_protected:
  - harness/config/api-contract.yaml
  - docs/design-docs/adr/0212-one-server-in-the-closed-beta-server-lock-and-state-kept-across-restarts.md
  - docs/design-docs/adr/0213-one-judgement-of-scope-for-every-read-and-the-counts-it-hides.md
updates_docs:
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-query-api.md
amends: []
amends_tests: []
decision_hash: d95cc65e263f0089
---
# ADR-0224 화면이 할 수 있는 일을 알고 바뀐 것을 받는 길 - `/v1/me`, `/v1/capabilities`, 하나의 `allowed_actions`, 이벤트 종류 확대, 지표 변화 알림

## 맥락

화면은 호출자가 무엇을 할 수 있는지 몰라서 눌러 보고 오류를 읽었고, 제안, 실행 진행, 헬스처럼 자주 바뀌는 것은 계속 다시 불러야 했다. 이 결정은 화면이 (1) 버튼을 미리 감추고 (2) 바뀐 것을 실시간으로 받게 한다. 새 규칙은 만들지 않고 범위 판정 한곳(ADR-0213)과 객체 조건(ADR-0204)을 이벤트와 새 경로에 그대로 쓴다.

## 결정

1. **`GET /v1/me`.** 로그인한 호출자의 주체(`id`, 종류, 표시 이름, 역할), 역할이 주는 `abilities`, 범위(`scope.whole`, 부여가 한정하지 않는 `unrestricted_roles`, 지금 유효한 호출자 자신의 부여: KG, 소스, 타입, 계층, 매핑, 객체 조건, 최대 등급), 읽는 최대 등급 `grade_ceiling`, 켜진 기능 ID, 서버 버전을 준다. 토큰, 비밀, 다른 사람의 부여는 담지 않는다. 힌트일 뿐이고 모든 호출은 다시 판정한다.
2. **`GET /v1/capabilities`.** 서버가 켠 기능(접근 관리, 알림, 기본 읽기, 정의 변경, CORS, 이벤트, 그래프 질의, 그래프 저장소, 신원, KG, 관측, OIDC, 질의, 비밀, 수집, 스트림, 웹 화면)과 한도, 설정, 꺼진 기능을 켜는 플래그와 저장소, 서버 공통 한도를 준다. 로그인한 누구나 읽는다.
3. **하나의 `allowed_actions`.** 바꿀 수 있는 자원 하나를 돌려주는 응답은 `meta.allowed_actions`를 `{action, allowed, reason_code}` 한 모양으로 싣는다(계약 `ActionsMeta`). 정의 항목, 소스, 실행에 있던 것을 같은 도우미(`hint`)로 모으고, 브랜치와 제안(`edit`, `request_review`, `approve`, `merge`, `close`, `record_rationale`), 알림(`acknowledge`, `silence`, `unsilence`), 비밀(`edit`, `add_version`, `delete`), 부여(`revoke`)에 더한다. 이유는 역할이나 능력이 없으면 `forbidden.role`이나 `forbidden.scope`, 상태가 안 맞으면 `conflict.state`다. `approve`는 역할과 상태만 보고, 승인자의 범위와 위험 등급은 승인 호출이 판정해 이유를 말한다.
4. **이벤트 종류.** `sync_run_started`, `sync_run_stage_changed`, `sync_run_progress`, `kg_version_sealed`, `proposal_state_changed`, `definition_merged`, `health_changed`, `metrics_changed`를 더한다. 필드는 닫힌 형식이고 값은 싣지 않는다. 지표 계열은 새 필드 형식 `metric_refs`(지표, 자원 종류, 자원 ID, 최대 100개)로 싣는다.
5. **누구에게 나가는가.** 모든 새 종류는 KG와 소스를 먼저 판정한다(ADR-0213 결정 2). 이어서 `sync_run_progress`와 `kg_version_sealed`는 KG 전체를 읽는 호출자에게만, `proposal_state_changed`와 `definition_merged`는 정의를 전체로 읽는 호출자에게만(정의는 KG에 속하지 않는다), `health_changed`는 관측의 `Sight`로 호출자가 그 자원을 볼 때만, `metrics_changed`는 `Sight`로 계열을 잘라 남은 것이 없으면 보내지 않는다. 행 조건이 있는 호출자는 전체를 읽는 호출자가 아니므로 수나 진행으로 숨은 객체가 드러나지 않는다.
6. **정의 이벤트의 출처.** 제안과 정의 집합은 `definitions.Service`가 쓰기를 마친 뒤 알림(`Observe`)으로 알린다. CLI나 따라 읽기로 만든 정의 집합은 이 서버의 호출을 거치지 않으므로 알리지 않는다(아는 한계).
7. **실행 이벤트의 출처.** 수집 흐름이 단계를 지날 때와 받는 행 수를 셀 때 `Note`를 부르고, 수집 서비스가 시작을 알린다. 예상 행 수는 같은 소스의 마지막 성공한 실행에서 읽는다(없으면 생략). 스트림 실행(몇 초마다 도는 짧은 실행)은 시작, 단계, 진행을 알리지 않고 끝과 `objects_changed`만 알린다(ADR-0227).
8. **지표는 밀어 주지 않는다.** 화면이 지표를 다시 읽는 것이 기본이다. 관측이 신호를 저장할 때 `Watch`가 같은 계열의 마지막으로 알린 값과 비교해 `|새 값 - 알린 값| / max(|알린 값|, 1)`이 문턱(`-metrics-change-threshold`, 기본 0.2)을 넘으면 그 계열을 모아, KG마다 `-metrics-change-every`(기본 15초)에 한 번 `metrics_changed`로 낸다. 계열의 첫 값은 기준으로만 삼는다. 이벤트는 "다시 읽어라"일 뿐 값이 없다.
9. **단일 서버의 부하(ADR-0212).** 이벤트 로그는 한 서버의 메모리(기본 1만 개, 24시간)다. 그래서 새 종류의 양을 제한한다: 진행은 실행마다 `-event-progress-every`(기본 2초, 0.5초에서 1분)에 한 번, 지표 변화는 KG마다 15초(1초에서 1시간)에 한 번에 계열 최대 100개, 스트림 실행은 새 종류를 내지 않는다. 동시에 도는 실행 수가 한도(`ingestsvc.MaxRunning`)이므로 진행 이벤트는 초당 그 절반을 넘지 않는다. 새 판정 비용은 읽을 때만 든다(전체 읽기 호출자는 부여를 읽지 않는다). 모든 값은 `/v1/capabilities`의 `events` 기능에 한도로 나온다.
10. **알림 종류를 문서에 쓴다.** 종류와 필드는 `GET /v1/catalog/event-codes`(코드에서 만든다)와 계약의 `EventField`와 `/v1/events`의 설명에 쓴다.

## 이유

- 힌트를 서버가 주면 화면이 역할 규칙을 따로 구현하지 않아도 되고, 정책이 바뀌어도 화면은 그대로다. 호출마다 다시 판정하므로 힌트가 낡아도 권한이 늘지 않는다.
- 이벤트에 값을 싣지 않고 읽을 때 같은 판정을 거치면 새 권한 규칙이 필요 없다(ADR-0213, ADR-0227).
- 지표를 문턱 위에서만 알리면 한 서버의 메모리 로그를 지표 값으로 채우지 않고도 대시보드가 필요할 때 다시 읽는다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 지표 값을 모두 이벤트로 민다 | 신호 수만큼 이벤트가 나와 1만 개 로그가 금방 차고 값이 등급을 넘어 샌다 |
| 진행을 행마다 알린다 | 큰 실행이 로그를 밀어낸다. 몇 초에 한 번이면 진행 막대에 충분하다 |
| 정의 이벤트를 KG 판정에 태운다 | 정의는 KG에 속하지 않아 판정할 KG가 없다. 정의를 전체로 읽는 호출자에게만 보낸다 |
| `approve`의 승인자 범위까지 힌트에서 판정한다 | 위험 평가와 마이그레이션 확인이 같이 돌아 읽기 호출이 무거워진다. 승인 호출이 이유를 말한다 |
| `/v1/me`에 다른 사람의 부여를 담는다 | 부여 목록은 관리자와 감사자의 경로(`/v1/grants`)가 한다 |

## 결과

- 요구사항 REQ-1310~1318. 계약 조각 `20-schemas-common`(`ActionsMeta`), `39-schemas-me`, `59-paths-me`, `37-schemas-events`, `58-paths-events`와 병합본, 웹 생성 코드, 기능별 경로 표를 함께 고쳤다. 예정 경로 목록에서 `/v1/me`와 `/v1/capabilities`를 뺐다. 하네스 설정 `harness/config/api-contract.yaml`의 단수 경로 이름 목록(`singular_segments`)에 `me`를 더했다. `me`는 복수형이 아닌 이름이고 API002 검사가 막기 때문이다.
- 다음 단계: CLI와 따라 읽기가 만든 정의 집합을 알리기, 승인자 범위를 힌트에서 판정하기, 여러 서버(ADR-0212 이후)에서 이벤트 로그를 DB로 옮기기.
