---
title: ADR-0184 이벤트 스트림과 `since` 조회 — 실행의 상태 변화와 KG의 변경 알림을 서버 한 대의 메모리 로그로 낸다
kind: decision
status: active
enforced_by:
  - backend/internal/events/log_test.go
  - backend/internal/httpapi/events_test.go
  - backend/internal/ingestsvc/svc_events_test.go
  - backend/cmd/praxium/events_test.go
  - backend/internal/contract/version_test.go
touches_protected:
  - harness/config/architecture.yaml
  - harness/config/api-contract.yaml
updates_docs:
  - ARCHITECTURE.md
  - docs/design-docs/rest-api.md
  - docs/design-docs/agent-integration.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-model-storage.md
decision_hash: b73547ae65a0ea19
amended_by:
  - adr: "0212"
    what: 결정 3의 이벤트 id를 서버 시작마다 새 키로 만드는 것과 410의 이유
---
# ADR-0184 이벤트 스트림과 `since` 조회 — 실행의 상태 변화와 KG의 변경 알림을 서버 한 대의 메모리 로그로 낸다

## 맥락

ADR-0074와 rest-api.md 3-10은 이벤트 스트림(SSE)과 `since` 조회를 예정으로 두었다. 상시 가동 에이전트와 화면이 실행이 끝났는지, KG가 바뀌었는지를 폴링 없이 알려면 이 길이 먼저 필요하다. 이 결정은 지금 만들 수 있는 가장 작은 형태와 그 한계를 정한다.

## 결정

1. **새 유닛 `core.events`가 목록과 로그를 쥔다.** 종류마다 실을 수 있는 필드와 형식(숫자, 사람이 정한 id, 코드, 정해진 값 목록, 타입별 건수)을 닫힌 목록으로 두고, 목록에 없는 필드나 형식에 맞지 않는 값은 이벤트에 들어가지 못한다(소스에서 온 값과 자유 서식 텍스트가 나가지 않는다, REQ-535). 같은 목록이 `GET /v1/catalog/event-codes`(종류마다 의미, 심각도, 확인할 것, 운영 액션, 필드, REQ-203)다.
2. **종류.** `sync_run_awaiting_confirmation`, `sync_run_succeeded`, `sync_run_failed`, `sync_run_canceled`(REQ-538)와 `kg_changed`(REQ-144, REQ-232). 버려진 실행(`discarded`)은 이벤트가 없다. 실행이 성공하면 `kg_changed`를 먼저 만들고 실행의 이벤트를 만든다. 실행의 이벤트를 받은 쪽이 KG를 읽으면 실행이 남긴 상태를 본다. 나머지 종류(작업, 제안, 정의, 알림 등)는 그 기능을 만들 때 더한다.
3. **로그는 서버 한 대의 메모리에 있다.** 한 잠금 아래에서 붙이는 순서가 읽는 순서라 `since` 뒤를 이어 읽어도 앞의 이벤트가 빠지지 않는다(REQ-536). 하루와 1만 개까지 두고(가정, 구성으로 바꾼다) 넘으면 오래된 것부터 지운다. 서버가 다시 시작하면 이전 서버의 이벤트는 없고, 그 서버가 준 `event_id`는 `stale.since_too_old`(410)다. 서버가 여러 대일 때의 순서와 저장소(PostgreSQL)에 두는 일은 하지 않았다(agent-integration.md 11절에 남겼다). 확인 대기를 다시 이어받은 실행은 새 이벤트를 만든다(같은 실행의 같은 상태가 한 번 더 나올 수 있다. 받는 쪽은 `run_id`와 `state`로 중복을 건너뛴다).
4. **`event_id`는 불투명하다.** 번호에 서버가 시작할 때 만든 키로 AES를 한 블록 걸고 `ev_`와 16진수 32자로 쓴다. 서버만 푼다. 걸러 받는 계정은 이벤트 사이에 몇 개가 숨었는지 `event_id`로 셀 수 없다(REQ-537). `since`나 `Last-Event-ID`가 이 서버가 만든 것이 아니면(이전 서버의 것 포함) `stale.since_too_old`, 형식이 아니면 `invalid_input.param_invalid`다. 세대를 `event_id`에 넣는 일과 `conflict.generation_changed`는 아직 없다.
5. **읽는 길.** `GET /v1/events?since&kinds&resource&kg&limit`는 `meta.result_complete.next_cursor`(이 읽기가 본 마지막 이벤트 다음 자리)와 `truncated`로 이어 읽는다(`cursor`는 `since`와 같은 값이다. 전체 개수 `total`은 숨겨진 이벤트의 수를 드러내서 주지 않는다). 경로 조각 `stream`은 단수로 쓴다(`api-contract.yaml`의 `singular_segments`). `GET /v1/events/stream`은 `text/event-stream`으로 `id`(`event_id`), `event`(종류), `data`(이벤트의 JSON)를 보낸다. `Last-Event-ID`가 `since`보다 앞서고, 둘 다 없으면 지금부터 보낸다. 15초마다 `: keep-alive` 줄을 보낸다. 토큰은 헤더로만 받는다. 둘 다 읽기 역할이 필요하다.
6. **권한.** 이벤트마다 가리키는 자원(`sync-runs`, `kgs`)을 읽을 능력이 있는 계정에게만 간다. `kg_changed`의 건수는 계정이 읽을 수 있는 타입의 것만 남기고(링크는 범위가 전체인 계정만), 남은 것이 없으면 그 계정에게는 이벤트가 없다. 스트림은 열려 있는 동안 15초마다 토큰과 계정을 다시 확인해 지워졌거나 막히면 끊는다(30초 안). 서버가 내려가면 스트림이 먼저 끝난다.
7. **연결 수 한도.** 계정마다 열린 스트림은 5개까지(가정)고 넘으면 429 `rate_limited.concurrency`다. 동시 요청의 한도와는 따로 센다. 번호로 읽는 길은 세지 않는다.
8. **실행의 알림은 서비스가 준다.** `ingestsvc.Config.Changed`가 실행이 끝났을 때(성공, 실패, 취소)와 확인 대기에 들어갔을 때 실행의 KG, 소스, 끝, 적용으로 변경 번호가 움직인 구간(`ingest.FlowResult.Applied`), 차이의 타입별 건수를 알린다. 조립부의 `eventSink`가 이를 이벤트로 바꾼다. 실행 기록에 상태 전이 순번이 없어(ADR-0058이 설계만 했다) 이벤트의 순번은 로그의 것이다. 적용 도중에 이어받은 실행의 `from_seq`는 처음이 아니라 이어받은 시점의 것이다.
9. **호출 한도(REQ-243).** 로그인한 계정마다 초당 50개가 차는 통(100개까지)과 동시 32개의 한도를 둔다(가정, `Config.Limits`로 바꾸고 음수면 그 한도를 끈다). 넘으면 429와 `Retry-After`, 코드는 `rate_limited.requests`나 `rate_limited.concurrency`다. 로그인한 호출의 모든 응답에 `RateLimit-Policy`와 `RateLimit`(IETF 초안의 형식)를 싣는다. 이벤트 스트림은 동시 요청에 세지 않고 연결 수 한도(7항)로 센다. 시계는 주입한 시계다.
10. **계약의 버전 번호(REQ-262의 일부).** `contract.CurrentVersion`이 계약의 `info.version`을 읽고, 이전 이름은 들어온 메이저 버전 동안만 받고 다음 메이저 버전에서는 거절한다는 규칙을 `AliasEnd`와 `AliasAccepted`로 둔다. 별칭마다 들어온 버전과 끝나는 버전을 모델에 적고 끝난 별칭을 거절하는 일은 하지 않았다.

## 결과

- 에이전트와 화면은 폴링 없이 실행과 KG의 변경을 알고, 놓치면 `since`로 메운다. 서버를 다시 시작하면 `stale.since_too_old`를 받고 실행 목록과 KG를 다시 읽는다.
- 서버가 여러 대이거나 이벤트를 오래 둬야 하면 로그를 저장소로 옮기는 새 결정이 필요하다.
