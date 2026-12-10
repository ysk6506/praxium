---
title: ADR-0188 수집 엔벨로프와 푸시 실행, 지정 재수집, 원본 레코드 마스킹, 적용 트랜잭션 시한
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/env_test.go
  - backend/internal/ingestsvc/psh_push_test.go
  - backend/internal/ingestsvc/psh_refresh_test.go
  - backend/internal/httpapi/psh_rest_test.go
  - backend/internal/hookin/hka_records_test.go
  - backend/internal/ingest/exq_expect_test.go
  - backend/internal/pgconn/pool_test.go
touches_protected:
  - docs/design-docs/adr/**
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/sources-and-adapters.md
  - docs/design-docs/rest-api-feature-routes.md
amends: []
decision_hash: 0ed8cdd807e581b2
amended_by:
  - adr: "0212"
    what: 결정 1·2의 행이 서버 메모리에만 있다는 것(202 전에 DB에 쓴다)
---
# ADR-0188 수집 엔벨로프와 푸시 실행, 지정 재수집, 원본 레코드 마스킹, 적용 트랜잭션 시한

## 맥락

소스를 읽는 길은 서버가 어댑터로 읽는 실행뿐이었다. 제품 밖의 수집기가 레코드를 보내는 길(REQ-123, REQ-224), 알려진 레코드만 다시 읽는 길(REQ-225), 이미 받은 원본 레코드의 내용을 지우는 길(REQ-238)이 없었다. 적용 트랜잭션의 60초 시한(REQ-571)도 DB에 걸려 있지 않았다. 속도가 먼저라서(ADR-0169) 새 실행기나 새 테이블을 만들지 않고 있는 것을 쓰기로 했다.

## 결정

1. **엔벨로프는 실행의 `PageReader`다.** `POST /v1/ingest/envelopes`(`ingester`)와 `records` 웹훅의 본문이 같은 엔벨로프를 받아 같은 `Service.Push`로 간다. 엔벨로프의 레코드를 데이터셋의 페이지로 읽는 실행이 시작되고 실행기와 안전장치는 다른 실행과 같다. 트리거는 `push`이고 지켜보는 사람이 없어서 안전장치가 멈추면 `awaiting_confirmation`에서 검토를 기다린다. `full`이면서 완전하고 개수가 맞는 엔벨로프만 "전체"로 읽혀 없어진 레코드를 닫을 수 있고, `delta`와 `stream`은 본 것만 말한다. `deleted` 레코드는 읽지 않고 레코드 문제로 센다.
2. **같은 이벤트는 한 번만 반영된다.** 이벤트 ID는 웹훅의 `Webhook-Id`이거나 엔벨로프의 `capture_id`다. 소스의 `push.dedupe_window`(기본 7일, 1시간~90일) 안에 같은 ID가 다시 오면 처음 만든 실행을 알리고 아무것도 시작하지 않는다. 실행이 실패하거나 취소돼 아무것도 적용하지 않았으면 같은 ID를 다시 받는다. 푸시는 소스 정의의 `push.enabled`가 열어야 하고(`records` 웹훅은 웹훅이 연다), 열고 닫는 것은 접속 등급의 변경이다. 서비스 계정의 역할 `ingester`와 그 소스에 대한 `push_data` 권한이 인증이다.
3. **지정 재수집은 키로 거른 실행이다.** `POST /v1/kgs/{kg}/refreshes`(`operator`)는 소스와 데이터셋별 레코드 키(합쳐서 1000개까지)를 받고, 소스를 읽어 그 키의 행만 적용하는 실행(트리거 `refresh`)을 시작한다. 이름 붙이지 않은 레코드는 읽지 않아 없어졌다고 말하지 않으므로 삭제를 만들지 않는다. 안전장치와 소스 보호의 한도는 그대로 거친다.
4. **마스킹은 원본 레코드의 `fields`를 비우는 것이다.** `POST /v1/kgs/{kg}/raw-record-masks`(`admin`)는 키가 가리키는 레코드의 내용을 지운다. 위치와 해시는 남아서 같은 행을 다시 읽어도 변경으로 오지 않고 KG의 값은 그대로다. 이유가 필수이고 감사 로그에 남는다. 실행이 열려 있는 소스는 거절한다.
5. **데이터셋의 기대 조건(REQ-170)은 받는 단계가 센다.** `expectations[]`의 세 종류(`not_empty`, `one_of`, `min_records`)를 `Intake`가 페이지마다 세고, `warn`이면 데이터셋의 문제로 올리고 `fail`이면 그 데이터셋을 다 받은 뒤 실행을 `canceled`로 끝낸다(이유 `expectation_failed`, `accept`로 못 넘긴다. `stage_limit`과 같은 길이다).
6. **적용 트랜잭션은 DB가 60초에 끊는다.** `pgconn`의 역할 한도에 `transaction_timeout`을 넣고 적용 역할의 기본을 60초로 했다. 큰 적용(조각이 둘 이상)이 끝나면 KG의 테이블마다 `VACUUM (ANALYZE)`를 한다. 실패해도 적용은 되돌리지 않는다.

## 대안

- **엔벨로프마다 별도의 적용 경로**: 안전장치와 보고서를 두 번 만든다. 기각했다.
- **중복 방지를 DB 테이블에 둔다**: 마이그레이션이 필요하고 이 브랜치의 번호 규칙과 맞지 않았다. 서버 메모리의 원장으로 시작한다.
- **마스킹 표시 열을 둔다**: 열을 더하는 마이그레이션이 필요하다. 빈 `fields`가 곧 마스킹된 레코드다.

## 결과

- 중복 방지의 원장은 서버마다 따로고 다시 뜨면 잊는다. 서버가 여럿이거나 다시 뜬 뒤의 같은 이벤트는 새 이벤트로 읽히지만, 같은 내용이면 해시가 같아 변경이 없다. 서버 사이에 공유하는 원장은 하지 않았다.
- 마스킹의 이유는 감사 로그에만 있고 레코드에는 없다.
- 지정 재수집은 객체 ID가 아니라 레코드 키를 받고, 주체별 한도와 `refresh_id`로 읽는 경로는 없다(결과는 실행으로 읽는다).
- `alarms` 웹훅은 그대로 처리하지 않는다.
- 기대 조건은 데이터셋에만 붙고 세 종류뿐이다. 피드에 붙이는 것, 정규식과 같은 다른 종류, 위반한 레코드를 격리하는 것은 하지 않았다.
- 그림자 스키마 교체(REQ-568)는 하지 않았다.
