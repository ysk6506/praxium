---
title: "ADR-0178 소스 점검·탐색·시크릿 REST와 소스 보호(서킷 브레이커, 시간대, 주기적 점검)"
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/sourceops_test.go
  - backend/cmd/praxium/sourceops_test.go
  - backend/internal/ingest/breaker_test.go
  - backend/internal/ingestsvc/svc_protect_test.go
touches_protected:
  - docs/design-docs/adr/**
updates_docs:
  - docs/guides/ingest-definitions.md
amends:
  - adr: "0174"
    what: 소스 탐색의 샘플 핸들을 미리 보기에 잇고, 소스 목록에 능력과 보호 상태를 더함
---
# ADR-0178 소스 점검·탐색·시크릿 REST와 소스 보호(서킷 브레이커, 시간대, 주기적 점검)

## 맥락

소스 편집 화면이 저장된 소스(또는 아직 저장하지 않은 정의)의 연결을 점검하고, 구조와 샘플을 보고, 시크릿을 등록할 수 있어야 한다(REQ-483, REQ-491, REQ-495). 서버가 외부 소스를 읽으므로 무너진 소스를 계속 두드리지 않는 장치도 필요하다(REQ-112, REQ-174).

## 결정

1. **점검과 탐색.** `POST /v1/sources/{source_id}:check`, `:introspect`와 저장하지 않은 정의를 받는 `POST /v1/sources:check`, `:introspect`. 저장된 소스는 `inspect_sources`, 저장하지 않은 정의는 `edit_definitions`와 `run_sources`가 모두 필요하다. 호출마다 감사 줄을 남긴다(`source_checked`, `source_introspected`).
2. **샘플 핸들.** 탐색이 준 샘플은 서버 메모리에 호출자별로 10분, 최대 5개까지 두고(오래된 것부터 밀어낸다) 핸들로만 가리킨다. `POST /v1/definition-items:preview`가 `sample_handle`로 받는다. 재시작하면 사라진다.
3. **능력.** 데이터셋의 `capabilities`는 서버가 계산해 응답에만 싣는다(지금은 `full_read`). 정의에 쓰면 거절한다.
4. **시크릿 REST.** 등록·버전 추가·버전 폐기·연결 바꾸기·삭제는 운영자와 관리자만, 읽기는 읽는 권한이다. 값은 요청 본문으로만 들어오고 응답·로그·오류·`Idempotency-Key` 저장에 남지 않는다(시크릿 REST 본문은 멱등 키로 보관하지 않는다). 시크릿을 쓸 때마다 `secret_opened` 감사 줄을 남긴다(누가, 어느 소스에, 무슨 목적, 결과).
5. **쓰기 권한 점검(REQ-111).** PostgreSQL 점검은 계정에 쓰기 권한이 있으면 `source.write_privilege`, 알 수 없으면 `source.write_privilege_unknown` 알림을 준다. 거절하지 않고 알린다. SQL 데이터셋은 첫 낱말이 `SELECT`, `WITH`, `TABLE`, `VALUES`가 아니면 거절한다.
6. **서킷 브레이커(REQ-112).** 한 소스의 연속 실패 5번이면 10분 동안 시작을 거절하고(`conflict.state_not_allowed`, 이유 `breaker_open`) 그 뒤 한 번을 시험으로 통과시킨다. 성공하면 닫힌다. 서버 메모리에만 두며 재시작하면 모두 닫힌다.
7. **허용 시간대(REQ-112).** 소스 정의의 `windows`(UTC)에 없는 시각의 시작은 거절한다(이유 `outside_window`).
8. **주기적 연결 점검(REQ-174).** `-source-check-every`(기본 끔, 1분 이상)마다 모든 소스의 연결을 점검해 결과를 소스 응답의 `connection`에 싣고 브레이커에 알린다. 시간대 밖이거나 브레이커가 막은 소스는 건드리지 않는다.

## 결과

- 새 오류 코드는 `source.window.invalid` 하나이고 REST의 문제 코드는 늘지 않는다.
- 남은 것: 편집 화면, 시크릿 값이 오가는 CLI의 `-credential` 흐름(REQ-441, REQ-442), 브레이커 상태의 서버 간 공유.
