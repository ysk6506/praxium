---
title: ADR-0189 증분 수집, 스트림의 최소 형태, 규모 측정 도구
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/inc_read_test.go
  - backend/internal/pgingest/inc_flow_test.go
  - backend/internal/ingestsvc/stm_stream_test.go
  - backend/cmd/praxium/bench_test.go
touches_protected:
  - docs/design-docs/adr/**
  - harness/config/api-contract.yaml
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/guides/ingest-definitions.md
decision_hash: 0d1b66ca175d3f9d
amended_by:
  - adr: "0227"
    what: 결정 5의 스트림 버퍼를 메모리에서 DB 표 `stream_event`로 옮기고, 서버가 다시 시작해도 이벤트가 남게 한다. 입구(REST)와 적용 주기와 바뀐 객체의 이벤트를 더한다
  - adr: "0239"
    what: 읽기를 나눠 쓸 때의 증분 규칙을 정한다(결정 2)
---
# ADR-0189 증분 수집, 스트림의 최소 형태, 규모 측정 도구

## 맥락

수집은 소스를 매번 전부 읽었다(REQ-124). 몇 천만 개를 담는 KG에서는 바뀐 것만 읽는 길이 필요하다. 스트림으로 들어오는 변경이 배치와 같은 정의로 같은 결과를 내는지 보여 주는 길도 없었다(REQ-125, REQ-126, REQ-127). 규모를 재는 도구도 없었다(REQ-134, REQ-618, REQ-619, REQ-633).

## 결정

1. **데이터셋의 `receive_mode: incremental`과 `incremental` 블록.** `cursor`(데이터셋의 컬럼. 바뀔 때 커지는 값), `kind`(`time`이 기본, `number`), `param`(HTTP 소스에 커서를 싣는 매개변수), `in`(`query`가 기본, POST면 `body`), `overlap`(시간 커서에서 그만큼 앞에서 읽는다), `full_every`(마지막 전체 읽기가 이보다 오래되면 다시 전체를 읽는다. 기본 168시간). 정의 검사가 이 값을 거절한다(`source.dataset.incremental_invalid`). HTTP와 PostgreSQL 소스가 쓴다.
2. **커서는 새 저장소 없이 `source_dataset.cursor`와 `captured_at`에 둔다.** `captured_at`은 마지막 전체 읽기의 시각이다. 커서는 실행이 `succeeded`로 끝나는 같은 트랜잭션에서만 올라간다. 취소되거나 실패하거나 폐기된 실행은 커서를 남기지 않는다. 그래서 마이그레이션이 없다.
3. **읽는 방식은 실행이 정한다(`PlanRead`).** 전체 읽기는 이럴 때다: 실행이 전체를 시켰다(REST 시작 본문 `read: "full"`), 커서가 없다, 전체 읽기가 한 번도 없다, 마지막 전체 읽기가 `full_every`보다 오래됐다, 커서를 읽지 못한다. 아니면 커서 뒤만 읽는다. 읽은 방식(`full` 또는 `since`)은 실행 보고서의 데이터셋 줄(`read`)에 나온다.
4. **커서 뒤만 읽은 데이터셋은 `seen_only`다(ADR-0102).** 읽지 않은 행은 사라진 것이 아니라서 원본 레코드를 닫지 않는다. 사라진 행은 전체 읽기(`full_every`나 `read: "full"`)가 찾는다. 안전장치는 이 읽기를 `incomplete`의 이유로 세지 않는다.
5. **스트림의 최소 형태.** 변경 이벤트(`ChangeEvent`: 이벤트 ID, 데이터셋, 레코드)를 서비스가 메모리 버퍼에 모은다(이벤트 ID로 중복을 버린다. 한도를 넘으면 `ingest_stream_full`로 거절해 보내는 쪽이 늦추게 한다). 모인 이벤트는 작은 실행(`kind: stream`, 트리거 `stream`)으로 적용한다. 이벤트를 레코드로 바꾸는 `RowBuilder`는 배치와 같은 데이터셋 정의에서 나온다. 그래서 정의 하나가 배치와 스트림에 똑같이 적용되고(REQ-125), 같은 원본을 한 번에 넣은 결과와 나눠서 넣은 결과가 같다(테스트로 고정). 값은 피드의 순위와 속성 단위 규칙을 그대로 따라 배치와 스트림이 서로 덮어쓰지 않는다(REQ-126).
6. **스트림의 안전장치.** 스트림 실행은 사람이 보고 있지 않은 실행이라서 안전장치가 걸리면 취소하지 않고 `awaiting_confirmation`에 보류한다(ADR-0183). 모으는 일은 멈추지 않고 운영 역할이 `:confirm`이나 `:discard`를 한다(REQ-127). 이벤트를 받는 실행이 서버가 바뀔 때 `receiving`으로 남아 있으면 `ingest_stream_lost`로 취소한다(버퍼는 서버 메모리라서 이어받을 것이 없다).
7. **스트림은 삭제를 알리지 않는다.** 이벤트는 만들거나 바꾼 것만 말한다. 사라진 것은 전체 읽기(스트림과 정합성 대조)가 찾는다.
8. **규모 측정 도구 `praxium bench ingest`.** 합성 소스(랙과 그 안에 꽂은 서버, `MOUNTED_IN` 링크)를 정한 객체 수로 만들어 측정용 데이터베이스에 세 번 읽는다: 처음 읽기, 일부가 바뀐 뒤의 증분 읽기, 전체를 다시 읽는 대조. 실행마다 단계별 시간, 이 프로그램의 힙과 상주 메모리의 최댓값, 데이터베이스 크기와 WAL 양을 재고, 측정 조건(프로그램과 Go 버전, CPU 수, 서버 버전과 설정, 객체와 링크 수)을 함께 낸다. 이미 실행이 있는 데이터베이스는 거절한다. 측정하지 않은 것(게이트 질의의 지연, 데이터베이스 서버의 메모리)은 "측정하지 않음"으로 적는다. `-estimate-objects`의 줄은 처음 읽기의 시간을 선형으로 늘린 값이고 "추정"으로 표시한다. 결과 숫자는 코드나 문서에 고정하지 않는다.
9. **이 환경에서는 20만 객체까지만 잰다.** 3천만 객체의 검증은 내부 환경에서 이 도구로 한다(`docs/guides/scale-measurement.md`). REQ-134와 REQ-619의 요구는 그 검증이 끝날 때까지 남긴다.

## 대안

- **커서를 새 테이블에 둔다**: 이미 데이터셋마다 `cursor`와 `captured_at`이 있어서 마이그레이션 없이 된다.
- **증분 읽기가 사라진 행도 닫는다**: 읽지 않은 행과 사라진 행을 구분할 수 없어 객체를 잘못 닫는다. 전체 읽기에만 맡긴다.
- **스트림용 정의를 따로 둔다**: 같은 소스를 두 정의로 쓰면 결과가 갈라진다(REQ-125). 같은 정의의 `RowBuilder`를 쓴다.
- **스트림 버퍼를 데이터베이스에 둔다**: 이벤트 입구(REST, 봉투)와 같이 설계해야 해서 남겼다.

## 결과

- 이벤트 입구(REST와 수집 봉투, 전용 역할), 이벤트 버퍼의 내구성, 삭제 이벤트, 분리망 수집기와 커서 인수(REQ-175)는 하지 않았다. 웹훅 쪽은 다른 작업의 영역이다.
- 게이트 질의의 지연과 합성 세계 생성기와의 연결은 측정 도구에 없다(REQ-619).
- 3천만 객체 측정은 내부에서 한다.
