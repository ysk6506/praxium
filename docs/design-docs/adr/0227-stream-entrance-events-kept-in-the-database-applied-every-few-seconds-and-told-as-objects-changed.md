---
title: ADR-0227 스트림 입구 - 이벤트는 DB에 쓴 뒤 202를 주고, 몇 초마다 같은 정의로 적용하며, 바뀐 객체의 id를 이벤트로 알린다
kind: decision
status: active
enforced_by:
  - backend/internal/ingestsvc/stm_buffer_test.go
  - backend/internal/ingestsvc/stm_stream_test.go
  - backend/internal/ingest/stream_order_test.go
  - backend/internal/httpapi/stream_rest_test.go
  - backend/internal/httpapi/events_objects_test.go
  - backend/internal/events/log_test.go
  - backend/internal/query/visible_test.go
  - backend/internal/observe/observe_test.go
  - backend/cmd/praxium/eventobjects_test.go
touches_protected:
  - docs/design-docs/adr/0189-incremental-collection-minimal-stream-and-scale-measurement-tool.md
  - docs/design-docs/adr/0212-one-server-in-the-closed-beta-server-lock-and-state-kept-across-restarts.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/data-observability.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-query-api.md
amends:
  - adr: "0189"
    what: 결정 5의 스트림 버퍼를 메모리에서 DB 표 `stream_event`로 옮기고, 서버가 다시 시작해도 이벤트가 남게 한다. 입구(REST)와 적용 주기와 바뀐 객체의 이벤트를 더한다
  - adr: "0212"
    what: 표의 "스트림 버퍼 - 사라짐, 입구가 없어 운영에 닿지 않는다" 줄을 "DB에 있고 다시 시작을 넘는다"로 바꾼다
amends_tests: []
decision_hash: cf7755d269c16a24
amended_by:
  - adr: "0228"
    what: 결정 4의 실행마다 기록, 결정 7의 지연 신호 단위, 결정 11의 빠른 길 문장
  - adr: "0231"
    what: 결정 11의 "Kafka 같은 메시지 브로커에서 읽는 일은 이번에 하지 않는다" 문장
---
# ADR-0227 스트림 입구 - 이벤트는 DB에 쓴 뒤 202를 주고, 몇 초마다 같은 정의로 적용하며, 바뀐 객체의 id를 이벤트로 알린다

## 맥락

ADR-0189의 스트림은 이벤트를 메모리 버퍼에 모으고 입구가 없어서, 객체의 상태(전원처럼 자주 바뀌는 `volatile` 속성)를 초 단위로 KG에 반영하고 화면이 바로 받아 보는 일에 쓸 수 없었다. 이 결정은 스트림에 REST 입구를 열고, 버퍼를 DB로 옮기고, 적용 주기와 안전장치와의 관계를 정하고, 바뀐 객체를 이벤트로 알린다.

## 결정

1. **입구.** `POST /v1/sources/{source_id}/datasets/{dataset_id}/change-events`는 JSON 배열이나 NDJSON(`application/x-ndjson`)으로 이벤트(`event_id`, `observed_at`, `record`)를 받는다. 한 번에 1000개, 본문 4 MiB까지이고 같은 `event_id`는 한 번만 반영한다. 역할은 ingester이고 소스 범위의 `push_data` 권한이 있어야 한다. 소스 정의에 `push.enabled`가 있어야 하고 없으면 `conflict.state_not_allowed`(`push_closed`)다. 계정의 한도는 기존 요청 한도에 소스마다의 버퍼 한도를 더한 것이다.
2. **202 전에 DB.** 이벤트는 표 `stream_event`(마이그레이션 0027)에 쓴 다음에 202를 준다. 쓰지 못하면 받지 않는다(`ingest_rows_not_kept`). 이벤트 ID는 (KG, 소스, 이벤트 ID)에서 하나이고, 적용한 이벤트는 레코드를 지우고 ID만 중복 판정 기간(기본 1시간) 동안 둔다.
3. **한도.** 전체(기본 20만 개)와 소스마다(기본 5만 개)의 적용 안 된 이벤트 수를 센다. 넘으면 그 푸시는 통째로 받지 않고 `rate_limited.ingest_stream_full`(429)과 `Retry-After`로 답한다.
4. **적용.** 서버가 1초마다 소스별 버퍼를 보고, 가장 오래된 이벤트가 기다린 시간이 적용 주기(기본 2초)를 넘었거나 한 번의 몫(1만 개)이 차면 `kind: stream` 실행을 시작한다. 실행은 이벤트를 번호로 가져가고(같은 트랜잭션에서 `sync_run_input`에 `stream`으로 적는다), 배치와 같은 정의(RowBuilder)로 읽는다. 이벤트는 관측 시각, 도착 순으로 읽는다.
5. **`volatile`만 바꾸는 이벤트는 버전을 만들지 않는다.** 그 실행은 기존의 가벼운 쓰기 길(ADR-0099)로 값을 쓴다. `IngestSeq`가 오르지 않고 이력이 없으며 청크 범위(`FromSeq`, `ToSeq`)가 0이다. 같은 값은 쓰지 않는다. "변경 번호 없이"는 이 뜻으로 읽었다: 버전과 청크 범위가 없다는 것이다. 경량 변경 레코드(`light_change`)는 알림과 이벤트가 따라야 하므로 `change_seq`를 하나 쓴다. 버전이 있는 속성이나 새 객체가 섞이면 같은 실행이 보통의 증분 적용을 거친다.
6. **안전장치와 보류.** 스트림 실행은 소스에 "닿지" 않으므로 창과 차단기에 걸리지 않고 실패가 소스의 실패로 세지 않는다. 첫 적용 보류(ADR-0195)나 안전장치가 걸리면 실행이 `awaiting_confirmation`에 서고(ADR-0183), 이벤트는 한도 안에서 계속 쌓인다. 운영자가 소스를 멈춘 동안에도 받아 모으되 적용하지 않는다. 실행이 실패하면 이벤트는 버퍼로 돌아가 최대 5번 다시 시도하고 그 뒤엔 버린다. 취소나 폐기는 이벤트를 버리고 ID를 비운다(다시 보낼 수 있다). 다른 서버가 이어받은 실행은 이벤트를 번호로 다시 읽어 이어 간다. 이벤트를 아직 가져가지 못한 실행은 `ingest_rows_lost`로 닫히고 이벤트는 버퍼에 남는다.
7. **지연 신호.** 성공한 스트림 실행은 이벤트가 받은 때부터 실행이 끝난 때까지의 가장 긴 시간을 신호 `stream_lag_s`(파이프라인, 초)로 낸다. 평균과 건수는 변경 통지(`RunChange.Stream`)에 있다.
8. **바뀐 객체 이벤트.** 종류 `objects_changed`는 `kg`, `type`, `change`(`volatile`, `versioned`), `object_ids`(최대 200개), `truncated`, `run_id`, `generation`을 가진다. 값은 싣지 않는다. 한 실행의 객체를 타입과 변경 종류마다 하나로 낸다. 폐기된 객체는 id로 알리지 않는다(`kg_changed`의 개수가 말한다). 200개를 넘거나 한 번에 살피는 1000개를 넘으면 `truncated: true`이고, 받는 쪽은 그 타입을 다시 읽는다.
9. **권한.** 이벤트를 읽을 때 모든 읽기와 같은 판정(ADR-0213, ADR-0204)으로 보이지 않는 객체의 id를 뺀다. 남은 id가 없으면 보내지 않는다. KG 전체를 읽는 호출자는 그대로 받는다. 읽기 엔진이 없는 서버는 아무것도 보내지 않는다(닫는 쪽으로 실패). `truncated` 이벤트는 id가 모두 빠져도 `truncated`는 남으므로 제한된 호출자에게 "더 있다"는 한 비트가 샐 수 있다. 이는 받아들이고 가이드에 적는다.
10. **이벤트 조회의 거름.** `GET /v1/events`와 `/v1/events/stream`에 `type`(타입 이름)과 `object_id`(최대 100개)를 더한다. 둘 중 하나를 쓰면 `objects_changed`만 나오고 `object_ids`는 요청한 것만 남는다.
11. **범위 밖과 다음 단계.** Kafka 같은 메시지 브로커에서 읽는 일은 이번에 하지 않는다. 다음 단계로 둔다. 실행마다 실행 행을 만드는 지금 방식 대신, `volatile`만 오는 이벤트를 실행 없이 바로 쓰는 빠른 길도 다음 단계다. 개발용 메모리 저장소에는 버퍼를 두지 않아 입구가 `server.feature_disabled`(`source_stream`)로 답한다.

## 이유

- 202 전에 DB에 쓰면 서버가 죽어도 받은 이벤트를 잃지 않는다(ADR-0212). 메모리 버퍼는 입구를 열 수 없는 이유였다.
- 같은 정의와 같은 실행기를 쓰면 배치와 같은 결과(REQ-125)와 안전장치(REQ-127)를 새로 만들지 않고 지킨다.
- 이벤트에 값을 싣지 않고 id만 싣고 읽을 때 같은 판정을 거치면, 새 권한 규칙 없이 화면이 바뀐 객체를 다시 읽을 수 있다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 메모리 버퍼를 두고 입구만 연다 | 서버가 죽으면 202를 준 이벤트가 사라진다 |
| 실행 없이 `volatile`과 버전 있는 값을 한 길에서 섞어 쓴다 | 안전장치와 보류가 걸릴 곳이 없다. 실행 하나를 거치는 편이 단순하다 |
| 이벤트에 새 값을 싣는다 | 등급이 높은 값이 이벤트로 샌다. 받는 쪽이 id로 다시 읽으면 읽기와 같은 판정을 받는다 |
| 소스마다 한도를 두지 않는다 | 한 소스가 전체 버퍼를 채워 다른 소스의 입구를 막는다 |
