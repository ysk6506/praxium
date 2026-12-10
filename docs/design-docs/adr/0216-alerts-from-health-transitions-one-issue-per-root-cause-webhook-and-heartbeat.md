---
title: ADR-0216 알림은 헬스 상태 변화에서 근본 원인마다 하나를 만들고, 웹훅과 하트비트로 내보낸다
kind: decision
status: active
enforced_by:
  - backend/internal/alert/engine_test.go
  - backend/internal/alert/state_test.go
  - backend/internal/pgalert/store_test.go
  - backend/internal/httpapi/alerts_rest_test.go
  - backend/internal/events/log_test.go
  - backend/internal/proposalcheck/objective_test.go
  - backend/cmd/praxium/alertdesk_test.go
touches_protected:
  - docs/product-specs/requirements-operations.md
  - harness/config/architecture.yaml
  - harness/config/api-contract.yaml
  - backend/internal/contract/planned/routes.json
  - docs/design-docs/adr/0013-data-observability.md
updates_docs:
  - docs/design-docs/data-observability.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/design-docs/glossary.md
  - docs/guides/operate-the-server.md
  - docs/design-docs/access-control.md
amends:
  - adr: "0013"
    what: 결정 5의 알림 가운데 규칙 5종, 근본 원인 묶기, 확인과 묵음, 웹훅 전달과 결정 11의 하트비트를 구현한다
amends_tests: []
decision_hash: a89310b37436c827
amended_by:
  - adr: "0219"
    what: 알림 규칙을 계보와 정의 묶음 검사에 넣고, 알림 기록을 KG 삭제와 보존에 묶는다
---
# ADR-0216 알림은 헬스 상태 변화에서 근본 원인마다 하나를 만들고, 웹훅과 하트비트로 내보낸다

## 맥락

헬스 상태(ADR-0203)는 이미 변화를 순서대로 남기고 원인 참조(`cause_refs`)를 가진다. 알림(REQ-184, REQ-548)과 알림 경로의 하트비트(ADR-0013 결정 11)는 이 위에 아직 없다.
알림은 서버가 다시 시작해도 잃거나 두 번 보내면 안 되므로 상태를 PostgreSQL에 둔다(ADR-0212). 화면은 만들지 않고 REST, 이벤트, 명령줄 수준으로 구현한다.

## 결정

1. **규칙의 종류는 고정이다.** `health_worsened`(헬스 상태가 나빠짐), `objective_missed`(목표 미달), `no_data`(데이터 미수신과 일정 누락), `expectation_violated`(기대 조건 위반), `run_failed`(실행 실패). 이상 탐지(`anomaly`, REQ-183)는 자리만 두고 규칙으로 받지 않는다. 규칙은 심각도, 라우팅 키(`route`), 좁히는 조건(자원 종류와 id, 목표), 켬과 끔만 가진다. 제품이 기본 규칙(`default-*`)을 포함한다.
2. **규칙은 정의 항목이다**(종류 `alert_rule`, 이름 `al.<id>`, ADR-0014). 같은 `id`의 정의 규칙이 기본 규칙을 바꾼다. 위험 등급은 더하기 R1, 고치기와 지우기 R2, 끄기와 기본 규칙 바꾸기 R2(`alert_rule_off`), 읽을 수 없음 R3이다. 소스나 객체 타입을 이름으로 가진 규칙은 그 범위의 승인자가, 아닌 규칙은 전체 범위의 승인자가 승인한다(REQ-1239).
3. **근본 원인마다 알림 하나다.** 헬스 상태 변화의 `cause_refs`에서 근본 원인(자기 자신이 원인인 자원)을 찾고, 그 아래의 자원은 알림의 구성원이 된다. `issue_id`는 (KG, 근본 원인 종류, 근본 원인 id)의 해시라 서버를 다시 시작해도 같다. 풀린 근본 원인이 다시 나빠지면 같은 `issue_id`가 재발 번호(`recurrence`)를 하나 올려 다시 열린다. 알림을 가리키는 참조는 (`issue_id`, 재발 번호)다(REQ-548, REQ-184).
4. **상태와 읽은 자리는 PostgreSQL에 한 변경으로 쓴다**(테이블 `alert_*`, 마이그레이션 파일 하나). 엔진은 `observe.Store.Transitions`를 `seq` 순서로 읽고, 처리한 변화의 상태 변경과 커서를 한 트랜잭션에 쓴다. 재시작이나 실패 뒤에도 커서부터 다시 읽어 같은 변화를 두 번 처리하지 않고 빠뜨리지 않는다. 처음 켤 때는 지난 변화를 되풀이하지 않고 지금 나쁜 행에서 시작한다(REQ-1240).
5. **내보내기는 이벤트와 웹훅이다.** 이벤트 `issue_opened`, `issue_recurred`, `issue_resolved`는 ID와 코드와 숫자만 싣는다(근본 원인의 id가 이벤트 필드에 쓸 수 없는 모양이면 뺀다). 웹훅은 서버의 `-alert-routes` 파일이 라우팅 키마다 정한 주소로 보낸다. 담당자는 사람 이름이 아니라 규칙의 라우팅 키이고, 메일과 메신저는 보내지 않는다. 주소는 수집과 같은 송신 규칙(`egress`)을 따르고(그래서 `-source-ingestion`이 필요하다), 서명은 시크릿 저장소의 토큰 시크릿(범위에 라우팅 키, 허용 주소에 웹훅 주소)으로 `Webhook-Signature`에 한다. 키 `issue_id#재발#종류#라우트`는 `Idempotency-Key`이고 기록에서도 한 번만 만든다. 받는 쪽이 일시적으로 실패하면 30초, 2분, 10분, 1시간, 6시간 간격으로 최대 6번 다시 보내고 시도와 실패 코드를 남긴다. 라우트에 주소가 없으면 전달하지 않고(`delivery: none`), 묵음이면 기록만 한다(REQ-1241).
6. **하트비트는 웹훅으로 나간다**(ADR-0013 결정 11). 설정한 간격(기본 5분, 최소 1분)마다 라우트마다 한 번, 다시 시도하지 않고 보낸다. 상태 `ok`나 `degraded`(`engine_stalled`, `store_unavailable`)를 실어 받는 쪽이 "알림이 없다"와 "알림 길이 멈췄다"를 가린다. 이벤트 스트림에는 하트비트 이벤트를 두지 않는다(이벤트는 KG에 속하고, 스트림에는 이미 주기적인 유지 신호가 있다). `GET /v1/alert-heartbeat`가 같은 상태를 준다(REQ-1242).
7. **읽기는 헬스 상태와 같은 판정을 거친다**(ADR-0213). 알림을 읽을 수 있는지는 `kgread.ObserveScope`와 `observe.Sight`가 정한다. 범위 밖 KG와 읽을 수 없는 근본 원인의 알림은 목록에 없고 상세는 `not_found`이며, 객체 조건으로 행이 잘린 호출자에게는 숨은 개수와 행으로 만든 검사 이름을 알리지 않는다. 이벤트도 근본 원인을 볼 수 있는 호출자에게만 간다. 확인, 묵음, 묵음 풀기는 `operator`나 `admin`이 `Idempotency-Key`와 함께 하고 바뀐 것마다 감사 기록에 남는다(REQ-1243).
8. **REST 경로**: `GET /v1/alert-rules`, `GET /v1/alerts`, `GET /v1/alerts/{alert_id}`, `POST /v1/alerts/{alert_id}:acknowledge`, `:silence`, `:unsilence`, `GET /v1/alert-heartbeat`. 예정 목록의 `:snooze`는 묵음(silence)으로 대신한다. 스누즈는 확인한 알림이 시간이 지나면 다시 열리는 상태이지만, 이 구현의 묵음은 알림의 상태를 바꾸지 않고 웹훅만 보류한다. 에스컬레이션 `:hand-over`는 예정으로 남는다. `alert-heartbeat`는 자원이 하나뿐이라 `harness/config/api-contract.yaml`의 `singular_segments`에 올린다. 경로는 `rest-api-feature-routes.md`에 적고 계약 조각을 더한다.
9. **MCP의 기본 도구는 늘리지 않는다**(ADR-0190). 에이전트는 이벤트와 REST로 알림을 받는다. 도구를 더하면 기본 목록(7개)과 읽기 판정의 시험을 함께 넓혀야 하므로 필요가 생길 때 따로 정한다.
10. **알려 둔 한계.** 근무 시간대, 지속 시간(`for`), 에스컬레이션은 하지 않는다. 같은 근본 원인 아래 원인 참조만 바뀌고 상태는 그대로이면 변화가 없어 구성원이 늦게 갱신된다(근본 원인이 풀리면 정리한다). 웹훅 본문에는 영향받는 자원의 수가 없다. 알림 이벤트의 `delivery`는 알림을 만든 때의 값이다.

## 이유

- 헬스 상태가 이미 원인을 계산해 두었으므로 알림은 그것을 읽기만 하고 다시 계산하지 않는다. 변화를 순서대로 읽으면 재시작에 안전하다.
- 이벤트 로그는 메모리에 있어 재시작에 잃으므로(ADR-0212) 알림의 상태와 전달 기록은 PostgreSQL에 둔다.
- 사람 이름 대신 라우팅 키를 쓰면 저장소에 개인 정보가 들어가지 않고, 받는 쪽이 키를 담당자로 옮긴다.

## 대안과 기각 사유

- 이벤트 로그를 알림의 원본으로 쓰기: 재시작에 잃는다. 기각.
- 화면에서 보는 문제 목록(`/v1/kgs/{kg}/issues`)에 합치기: 문제 목록은 따로 설계 중이라 경로를 쓰지 않고 `/v1/alerts`로 둔다.
- 메일과 메신저 어댑터: 비밀과 개인 정보를 다룰 곳이 늘어서 하지 않는다. 웹훅 한 가지로 받는 쪽이 옮긴다.

## 결과

- 요구사항 REQ-184, REQ-548이 구현이 되고 REQ-1239~1243을 더한다.
- 새 단위 `core.alert`(규칙, 엔진, 전달), `adapter.pgalert`(저장), 마이그레이션 `alert_*` 테이블, 서버 플래그 `-alert-routes`, `-alert-heartbeat-every`.
