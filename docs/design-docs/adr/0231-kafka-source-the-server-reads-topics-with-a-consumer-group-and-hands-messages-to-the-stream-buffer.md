---
title: ADR-0231 Kafka 소스 - 서버가 컨슈머 그룹으로 토픽을 읽어 메시지를 스트림 버퍼로 넘긴다
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/kfk_def_test.go
  - backend/internal/sourcecheck/kafka_test.go
  - backend/internal/kafkasource/eventof_test.go
  - backend/internal/egress/brokerdial_test.go
  - backend/internal/ingestsvc/kfk_entrance_test.go
  - backend/internal/observe/fromkafka_test.go
touches_protected:
  - harness/config/architecture.yaml
  - docs/design-docs/adr/0227-stream-entrance-events-kept-in-the-database-applied-every-few-seconds-and-told-as-objects-changed.md
updates_docs:
  - docs/design-docs/sources-and-adapters.md
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/data-observability.md
  - docs/design-docs/secrets-and-encryption.md
  - docs/design-docs/defaults.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0227"
    what: 결정 11의 "Kafka 같은 메시지 브로커에서 읽는 일은 이번에 하지 않는다" 문장
amends_tests: []
decision_hash: 94955a951d97674a
---
# ADR-0231 Kafka 소스 - 서버가 컨슈머 그룹으로 토픽을 읽어 메시지를 스트림 버퍼로 넘긴다

## 맥락

ADR-0227은 이벤트를 받는 입구(HTTP)를 만들고 Kafka 같은 메시지 브로커에서 직접 읽는 일을 다음 단계로 남겼다. 이벤트를 보내는 쪽이 이미 Kafka에 쓰고 있는 조직은, 토픽을 읽어서 HTTP로 다시 보내 주는 중계기를 따로 만들고 지켜야 한다. 서버가 토픽을 직접 읽으면 중계기가 필요 없고, 읽은 위치(오프셋)와 재시도를 브로커의 컨슈머 그룹이 맡는다.

## 결정

1. **소스의 형태.** 어댑터 `kafka`, 받는 방식 `kafka`. 소스에 `kafka` 블록(`brokers` 1~16개 `host:port`, `group`, `start`, `tls.ca`, `sasl`)을 두고, 데이터셋마다 `topic` 하나를 둔다. 같은 소스의 데이터셋이 같은 토픽을 둘 수 없다. `group`을 쓰지 않으면 `praxium-<소스 id>`, `start`는 `earliest`(처음 읽을 때 처음부터)이고 `latest`(지금부터)도 된다. 데이터셋은 파서가 없다(메시지 값이 JSON 객체 하나이고 그 필드가 칼럼이다). 삭제는 `none`이다.
2. **실행이 없는 소스.** Kafka 소스에는 연결(`connection`), 푸시, 일정, 읽기 시간대, 웹훅, 한도가 없고 정의에 쓰면 거절한다. 실행(run)을 시작하면 `ingest_source_stream_only`로 거절하고, HTTP 이벤트 입구는 `push_closed`로 거절한다. 이벤트의 길은 소비자뿐이다.
3. **TLS는 끌 수 없다.** 브로커와는 늘 TLS 1.2 이상으로 이어지고 인증서와 이름을 늘 검증한다. 끄는 필드가 없고, 모르는 필드로 거절한다. 사설 CA는 시크릿(종류 `certificate`, 필드 `ca_pem`)으로 두고 `tls.ca`가 이름으로 가리킨다. 비우면 시스템의 CA를 쓴다. SASL은 `plain`, `scram-sha-256`, `scram-sha-512`이고 사용자와 비밀번호는 `password` 종류의 시크릿이다. 시크릿 값은 정의, 로그, 오류, 상태 어디에도 나오지 않는다.
4. **연결은 egress를 거친다.** 모든 연결은 `egress.Dialer`(ADR-0161 정책)를 거치고, 정의에 나열한 브로커 주소만 연다. 브로커가 알려 주는 다른 주소는 나열하지 않았으면 거절한다(시크릿이 나열한 주소에만 열리기 때문이다). 시크릿은 나열한 브로커 주소마다 열어 허용 주소(AllowedHosts)를 확인한다.
5. **메시지는 이벤트다.** 메시지 하나가 레코드 하나의 변경 이벤트가 되어 `PushBrokerEvents`로 `stream_event` 버퍼(ADR-0227)에 들어가고, 이후 적용, 열린 스트림 실행(ADR-0228), 객체 변경 알림은 HTTP 입구의 이벤트와 같다. 이벤트 ID는 `kafka:<토픽>:<파티션>:<오프셋>`이라 같은 메시지는 몇 번 읽어도 같은 이벤트이고 버퍼가 걸러 낸다. 관측 시각은 브로커가 메시지를 받은 시각이다.
6. **저장한 뒤에만 커밋한다.** 그룹의 위치는 이벤트가 버퍼 트랜잭션에 저장된 뒤에만 커밋한다. 저장이 안 되면 커밋하지 않고 같은 묶음을 늘어나는 간격으로 다시 보낸다. 위치는 브로커의 컨슈머 그룹에 있어서 DB 마이그레이션이 없고, 서버를 다시 시작하면 마지막 커밋 위치부터 읽는다. 커밋이 실패하면 묶음을 다시 읽을 수 있고 이벤트 ID가 같아 중복은 걸러진다(버퍼의 중복 판정 창 1시간 안에서. 더 오래 끊겼다가 되읽으면 같은 값의 적용이 한 번 더 일어날 수 있고 객체 값은 같다).
7. **버퍼가 차면 멈춘다.** `ingest_stream_full`이면 토픽의 읽기를 멈추고(그룹에는 남는다) 알려 준 시간 뒤 같은 묶음을 다시 보낸다. 그동안 상태는 `buffer_full`이고 지연은 쌓인다.
8. **나쁜 메시지는 문제 기록으로 센다.** 비어 있거나(`empty`), 1MiB를 넘거나(`too_large`), JSON이 아니거나(`not_json`), JSON이 객체가 아닌(`not_object`) 메시지는 건너뛰고 세며, 상태에 최근 20개의 위치(토픽, 파티션, 오프셋)와 이유만 둔다. 메시지 내용은 어디에도 두지 않는다. 위치는 건너뛴 메시지를 지나 커밋한다.
9. **소스 보류, 비활성, 서버 하나.** 비활성 소스와 보류(hold) 중인 소스는 소비자를 두지 않는다. 보류는 소스의 시크릿 사용을 멈추는 장치라서 소비자가 브로커에서 나간다(그룹을 떠난다). 풀리면 마지막 커밋 위치부터 다시 읽는다. 차단기와 읽기 시간대는 읽는 실행이 없으니 적용하지 않는다. 첫 적용 보류와 안전장치는 스트림 실행이 그대로 받는다. 서버가 하나인 구조(ADR-0212)라서 소스마다 소비자 하나이고, DB 연결은 HTTP 입구와 같은 풀과 소스당 한 번에 한 묶음의 밀어 넣기를 쓴다(ADR-0212의 연결 예산을 늘리지 않는다).
10. **연결이 계속 실패하면 세션을 새로 연다.** 연속 3번 연결에 실패하면 세션을 닫고 늘어나는 간격(1초부터 1분까지)으로 다시 연다. 새 세션이 시크릿을 다시 열기 때문에 바뀐 시크릿을 읽는다.
11. **보이는 것.** 소스 읽기(`GET /v1/sources/{id}`, 목록)의 `kafka`에 상태(`connecting`, `reading`, `buffer_full`, `failed`, `stopped`), 이유 코드(`auth_failed`, `tls_failed`, `unreachable`, `secret_unusable`, `egress_refused`, `broker_not_listed`, `topic_missing`, `not_authorized`, `buffer_unavailable`, `held`), 받은 수, 문제 수, 연결 실패 수, 읽기 지연, 파티션마다 위치와 끝과 밀림(lag), 최근 문제 메시지의 위치를 둔다. 신호는 1분마다 데이터셋의 밀림(`kafka_consumer_lag`), 문제 메시지(`kafka_problem_messages`), 소스의 읽기 지연(`kafka_read_delay_s`), 연결 실패(`kafka_connect_failures`)이다. 받은 이벤트의 수와 적용은 스트림의 신호(ADR-0228)가 센다. 상태 점검은 `kafka_unreachable`, `kafka_auth_failed`, `kafka_tls_failed`, `kafka_misconfigured`(고장, 다시 연결 중이면 주의), `kafka_buffer_full`, `kafka_lag_high`(밀림 5만 건 넘음, 가정)이다.
12. **새 모듈과 새 유닛.** `harness/config/architecture.yaml`에 유닛 `adapter.kafkasource`(import는 `core.kernel`, `core.ingest`, `core.secrets`, `adapter.egress`)와 third_party 항목(franz-go와 kmsg는 `adapter.kafkasource`, franz-go는 `adapter.sourcecheck`의 시험, `pkg/kfake`는 `adapter.sourcecheck`의 시험)을 더하고, 시험 파일 `sourcecheck/kafka_test.go`를 `net`과 `crypto/tls`를 쓸 수 있는 목록에 넣는다. 규칙을 느슨하게 하지 않고 새 유닛을 등록할 뿐이다. `egress/tls.go`에는 연결마다 인증서를 검증할 이름을 넣는 `brokerTLS`를 더하고(`tlsConfig`와 같은 설정에 `ServerName`만 더한다), 설정을 만드는 곳을 지키는 시험(`hxb_scan_test.go`)의 허용 목록에 그 함수와 호출처(`BrokerDial`)를 올렸다. 제품은 `github.com/twmb/franz-go`(BSD-3-Clause)와 그 하위 의존성(`kmsg`, `klauspost/compress`, `pierrec/lz4/v4`)만 더한다. `pkg/kfake`(BSD-3-Clause)는 `adapter.sourcecheck`의 `_test` 파일에서만 쓴다. franz-go를 import하는 유닛은 `adapter.kafkasource`뿐이고 `net`과 `crypto/tls`는 import하지 않는다(연결은 `egress.BrokerDial`이 만든다).
13. **범위 밖.** 메시지 값이 Avro나 Protobuf인 경우(스키마 레지스트리), 헤더와 키를 칼럼으로 쓰는 일, 여러 서버에서 같은 소스를 나누어 읽는 일, 브로커 쪽 ACL을 만드는 일, 토픽 패턴(정규식)으로 읽는 일은 하지 않는다. 메시지 값은 JSON 객체 하나다.

## 이유

- 위치를 브로커에 두고 저장 뒤에 커밋하면 DB 표나 마이그레이션이 없고, 어디서 끊겨도 잃는 메시지가 없다. 중복은 이벤트 ID로 걸러진다.
- 이벤트 ID를 메시지의 자리로 정하면 따로 키를 만들 필요가 없고, 다시 읽어도 같은 이벤트다.
- 입구를 HTTP와 같은 `stream_event` 버퍼로 하면 적용, 안전장치, 열린 스트림 실행, 알림을 다시 만들지 않는다.
- 보류가 소비자를 닫는 것이 보류의 뜻(시크릿 사용을 멈춘다)에 맞다. 소비자가 있으면서 읽기만 멈추면 연결과 시크릿이 계속 열려 있다.
- TLS와 검증을 끌 수 없게 하면 "테스트용으로 끈 것"이 운영에 남는 일이 없다. 브로커가 알려 주는 주소를 나열한 것으로 막으면 시크릿이 엉뚱한 주소로 가지 않는다.
- 오류에는 코드만 쓰면 주소, 사용자, 비밀번호, 메시지 내용이 로그에 새지 않는다.

## 대안과 기각 사유

| 대안 | 기각 사유 |
|---|---|
| 읽은 위치를 DB 표에 둔다 | 브로커의 그룹이 이미 하고, 마이그레이션과 두 곳의 위치가 어긋나는 일이 생긴다 |
| 자동 커밋을 쓴다 | 저장 전에 커밋되어 서버가 죽으면 메시지를 잃는다 |
| 소스마다 실행(run)으로 주기적으로 읽는다 | 스트림의 지연이 실행 주기가 되고, 실행 기록이 쌓인다(ADR-0228이 푼 문제) |
| TLS를 끄는 옵션을 둔다 | 한 번 두면 운영에 남는다. 개발은 CA를 시크릿으로 두면 된다 |
| 자체 가짜 브로커로 시험한다 | 프로토콜을 흉내 내는 코드를 따로 지켜야 한다. `kfake`가 TLS, SASL, 그룹을 말한다 |
| 보류 중에도 소비자를 두고 읽기만 멈춘다 | 보류의 뜻(시크릿 사용 중단)과 어긋나고 그룹의 자리와 연결이 계속 남는다 |
