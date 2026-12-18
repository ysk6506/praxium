---
title: ADR-0183 확인 후 적용, 서버의 소스별 스케줄, 자원별 타임라인
kind: decision
status: active
enforced_by:
  - backend/internal/ingestsvc/rvw_review_test.go
  - backend/internal/ingestsvc/rvw_schedule_test.go
  - backend/internal/httpapi/rvw_routes_test.go
touches_protected:
  - docs/design-docs/adr/**
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/ingestion-service.md
amends: []
decision_hash: 85ec6c4dd19e5cd5
amended_by:
  - adr: "0260"
    what: 결정 2의 확인(`:confirm`)이 실행을 계산으로 되돌리는 때와 그때 실행이 잡는 정의 세트
---
# ADR-0183 확인 후 적용, 서버의 소스별 스케줄, 자원별 타임라인

## 맥락

실행은 계산한 차이를 바로 KG에 적용했다. 사람이 차이를 먼저 보고 적용할지 정하는 길이 없었고(REQ-416, REQ-492), 서버가 소스를 주기로 읽는 길도 없었다(REQ-121). 자원 하나의 이력을 보는 길도 없었다(소스부터)(REQ-185).

## 결정

1. **`apply: after_review`로 시작한 실행은 계산을 마치면 `awaiting_confirmation`에서 멈춘다.** 멈춘 실행은 KG의 동시 실행 자리(KG마다 하나)를 놓는다. 그래서 확인을 기다리는 동안 다른 실행이 KG에 적용될 수 있다. 기다리는 상태는 DB에 있어서 서버가 다시 떠도 남는다(`ReviewsOlderThan`이 1시간(`ReviewLimit`)을 넘긴 것을 `ingest_review_expired`로 버린다).
2. **`POST /v1/sync-runs/{id}:confirm`과 `:discard`.** `:discard`는 실행을 `discarded`로 끝낸다. `:confirm`은 실행을 `computing`으로 되돌려 같은 계산을 다시 하고, 차이의 지문(건수와 줄 내용의 해시 합. 객체 번호와 무관)이 사용자가 본 것과 같을 때만 `applying`으로 간다. 다르면 새 차이를 보여 주며 다시 기다린다(`review.changed`). 그래서 사용자가 본 차이와 적용되는 차이가 다를 수 없다(REQ-482의 정확한 미리 보기). 적용이 끝나면 다른 실행과 같이 FalkorDB 복사가 돈다(ADR-0172). KG에 다른 실행이 있으면 409(`conflict.state_not_allowed`, `reason: kg_busy`)다.
3. **안전장치가 멈춘 실행의 처리.** 자동 적용 실행을 안전장치가 멈추면 그대로 `canceled`(`ingest_guard_stop`)다. 사람이 보고 있지 않은 실행(스케줄)은 취소 대신 같은 확인 대기로 들어가 이유를 남긴다. 사람이 시작한 자동 실행을 대기로 바꾸는 것은 하지 않는다(사용자가 이유를 받아들여 다시 시작하는 기존 흐름이 있다).
4. **소스의 스케줄은 소스 정의의 `schedule`(`every`, `apply`)이다.** 서버가 1분마다 소스를 보고, 그 소스의 가장 최근 실행이 `every`보다 오래전에 시작했고 열린 실행이 없으면 시작한다. 실행 기록이 기준이라서 서버가 여럿이거나 다시 떠도 두 번 시작하지 않는다(소스의 열린 실행은 하나뿐이다). 스케줄이 시작한 실행이 3번 연속 취소나 실패면 스케줄을 멈추고(`paused`) 사람이 시작한 실행이 있으면 다시 시작한다. 스케줄의 KG는 서버 설정(`ScheduleKG`, 기본 main)이다.
5. **`GET /v1/resources/{kind}/{id}/timeline`.** 지금은 소스(`source`)의 타임라인만 있다. 소스의 실행마다 사건 하나를 최신순으로 주고, 실행 기록의 코드와 숫자만으로 만든다(소스의 값은 담지 않는다). 다른 자원의 종류는 404다. 경로의 `timeline`은 자원이 아니라 자원의 이력이라서 복수형 규칙의 예외(`singular_segments`)에 넣는다.

## 대안

- **확인 대기 중에도 KG 자리를 쥔다**: 사람이 오래 두면 KG의 모든 실행이 막힌다. 기각했다.
- **`:confirm`이 미리 계산해 둔 차이를 그대로 적용한다**: 그 사이 다른 실행이 KG를 바꾸면 보여 준 차이와 적용되는 차이가 달라진다. 다시 계산하고 지문을 비교한다.
- **스케줄을 서버 설정 파일에 둔다**: 정의의 변경 이력과 검사(`ingest check`)를 받지 못한다. 소스 정의에 둔다.

## 결과

- 증분 수집과 스트림(REQ-124의 나머지)은 하지 않았다.
- 정의를 저장할 때 보이는 미리 보기(REQ-482의 나머지)는 하지 않았다. 지금은 `after_review` 실행의 차이가 그 미리 보기다.
- 서버가 다시 뜰 때 확인 대기 실행은 이전처럼 닫히지 않고 남는다.
