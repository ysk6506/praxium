---
title: ADR-0219 관측성의 규모와 수명 - 품질은 데이터베이스가 세고, 헬스 상태는 품질과 따로 돌고, 목표와 알림 규칙은 계보에 들어가며, 기록은 KG와 함께 지우고 기한이 지나면 지운다
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/observeworkers_test.go
  - backend/cmd/praxium/observequality_pg_test.go
  - backend/cmd/praxium/observemonitors_test.go
  - backend/internal/pgobserve/keep_test.go
  - backend/internal/pgalert/keep_test.go
  - backend/internal/pgstore/kgdelete_hook_test.go
  - backend/internal/lineage/lineage_test.go
  - backend/internal/proposalcheck/proposalcheck_test.go
touches_protected:
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/adr/0203-data-observability-base-signals-health-quality-objectives-and-one-scope.md
  - docs/design-docs/adr/0216-alerts-from-health-transitions-one-issue-per-root-cause-webhook-and-heartbeat.md
updates_docs:
  - docs/design-docs/data-observability.md
  - docs/design-docs/definitions-lineage.md
  - docs/guides/operate-the-server.md
amends:
  - adr: "0203"
    what: 품질 측정의 읽는 방식과 판정 일꾼의 나눔, 기록의 보존을 정한다
  - adr: "0216"
    what: 알림 규칙을 계보와 정의 묶음 검사에 넣고, 알림 기록을 KG 삭제와 보존에 묶는다
amends_tests: []
decision_hash: a12e6e8b19b6d04b
amended_by:
  - adr: "0238"
    what: 결정 7에서 하지 않았던 헬스의 "측정하지 못함" 이유 표시를 한다(결정 9)
---
# ADR-0219 관측성의 규모와 수명

## 맥락

관측 판정 일꾼은 KG마다 품질 측정과 헬스 판정을 한 1분 컨텍스트에서 차례로 했고, 품질은 모든 객체와 링크를 메모리 맵에 올렸다(리뷰 R3-03). 명령줄 `ingest run`은 신호를 만들지 않았고(R3-11), 목표와 알림 규칙은 계보와 정의 묶음 검사 밖에 있었으며(R3-13), 관측 테이블(0023)과 알림 테이블(0025)은 KG를 지워도 남고 보존 기한이 없었다(R3-14).
서버는 한 대이고(ADR-0212) 연결은 예산 안에서 쓴다.

## 결정

1. **품질은 데이터베이스가 센다.** 스냅숏이 `graph.QualityCounter`를 가지면 타입마다 집계 문장(개수, 이름 중복, 링크가 없는 객체, 속성별 값과 등급)으로 구하고 메모리는 타입 수와 속성 수에 비례한다. 범위와 등급 규칙은 그대로다. 머리가 쓰이는 중이면(`ErrHeadBusy`) 그 회차는 건너뛴다. 읽는 역할은 `RoleBulk`(문장 한도 10분)다. 이 기능이 없는 저장소(메모리)는 링크를 먼저 훑고 객체를 쪽 단위로 훑어 센다(맵에 모든 객체를 올리지 않는다). 점진 집계(변경 번호로 더하기)는 지운 행의 옛 값이 필요하고 복잡해서 하지 않는다.
2. **헬스 판정은 품질과 따로 돈다.** 일꾼 셋이다: 헬스(KG마다 차례, 1분 예산), 품질(KG마다 5분 이상 간격, 30분 예산, 동시에 `max(1, min(4, 읽기 연결 - 1))`개), 지우기(1시간마다). 품질이 느리거나 실패해도 헬스와 알림은 돈다. 품질이 점을 만들면 헬스를 다시 청한다(`fill_rate` 목표).
3. **헬스는 KG 사이에 차례로 판정한다(R3-19).** 알림은 `health_transition.seq`를 한 커서(`alert_cursor`)로 읽어서, KG를 동시에 판정하면 번호가 어긋난 순서로 읽힐 수 있다. 헬스 판정은 짧아서 동시성을 얻는 것이 작다. 품질만 연결 예산 안에서 동시에 한다.
4. **서버 밖에서 끝난 실행의 신호를 따라잡는다(R3-11).** 서버는 시작할 때와 5분마다 실행 기록을 최신부터 읽어, 서버가 알려 주지 않은 끝난 실행(성공, 실패, 취소)과 확인 대기 실행의 신호를 만든다. 열린 실행이 바닥을 붙잡는다. 신호는 같은 키를 덮어써서 두 번 만들어도 하나다. 이벤트는 만들지 않는다(ADR-0212).
5. **목표와 알림 규칙은 계보의 노드다(R3-13).** 노드 `objective`, `alert_rule`, 간선은 대상(피드, 타입, 속성)에서 목표로, 목표에서 그것을 부르는 규칙으로 이어진다. 정의 묶음 검사는 대상이나 부르는 목표가 묶음에 없으면 `invalid_value`로 막는다. 대상을 지우거나 퇴역시키면 `will_break`이고 위험 판정은 삭제 변경에 이유 `monitor_target_gone`을 더하며 R2 아래이면 R2로 올린다. 목표와 규칙은 넓은 영향(wide reach) 수에 세지 않는다. `will_break`는 넓게 잡아서, 같은 타입을 다른 매핑도 만들어도 센다.
6. **기록은 KG와 함께 지우고 기한이 지나면 지운다(R3-14).** 외래 키 연쇄는 한 트랜잭션이 너무 커서 쓰지 않는다(마이그레이션 0027은 시간 인덱스만 더한다). KG 삭제가 끝나면 `AfterDelete` 훅이 알려 일꾼이 1만 행씩 트랜잭션 하나로 지우고(ADR-0209), 1시간마다 목록에 없는 KG의 행을 찾아 지운다. 기한(가정): 신호 90일, 품질 신호 400일, 목표 판정 400일, 헬스 변화 180일(알림이 읽지 않은 변화는 남긴다), 해결된 알림 180일. 열린 알림은 지우지 않는다.
7. **하지 않은 것.** 헬스의 "측정하지 못함" 이유 표시는 하지 않았다. 이름 중복은 PostgreSQL `lower()`로 세어 C 로케일의 비ASCII 문자는 Go와 다를 수 있다.

## 이유

- 집계는 데이터베이스가 가장 가깝고 메모리가 객체 수에 묶이지 않는다.
- 판정을 나누면 느린 일이 빠른 일과 알림을 붙잡지 않는다.
- 계보에 넣으면 지우기 전에 "이 목표가 멈춘다"가 위험 판정에 보이고, 대상 없는 목표가 영원히 `unknown`으로 남지 않는다.

## 대안과 기각 사유

- 변경 번호로 품질을 점진 집계: 옛 값이 필요하고 복잡하다. 기각.
- KG 삭제에 외래 키 연쇄: 한 트랜잭션이 커진다. 기각.
- 헬스를 KG마다 동시에 판정: 알림 커서가 어긋난다. 기각.

## 결과

- REQ-1280~1284를 더한다. 마이그레이션 0027.
- 큰 합성 세계에서 품질 한 번을 잰 값(`go test ./cmd/praxium -bench QualityMeasureScale`, 2코어, 같은 PostgreSQL):

| 세계 | 방식 | 시간 | 최대 메모리 |
|---|---|---|---|
| 객체 35,533개, 링크 63,410개 | 전에: 모든 객체와 링크를 맵에 올림 | 1.71초 | 21.8 MB |
| 같음 | 쪽 단위로 훑음(저장소가 세지 못할 때) | 1.65초 | 18.0 MB |
| 같음 | 데이터베이스가 셈(이 결정) | 0.42초 | 2.6 MB |
| 객체 107,074개, 링크 191,226개 | 전에 | 4.31초 | 48.3 MB |
| 같음 | 쪽 단위로 훑음 | 4.52초 | 34.5 MB |
| 같음 | 데이터베이스가 셈 | 0.99초 | 3.7 MB |

  전에는 메모리가 객체 수에 비례해 늘었고(객체 약 3배에 약 2.2배), 이제는 타입과 속성 수에 비례해 거의 그대로다. 점의 수는 쪽 단위 훑기와 셈이 같다(4,146개). 시간은 약 4배 짧다. 디스크와 적재 시간(객체 10만 개에 7분 반) 때문에 100만 개까지는 재지 않았다. 100만 개는 메모리가 선형이라는 추정이고 잰 값이 아니다.
