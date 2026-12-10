---
title: ADR-0212 클로즈드 베타는 서버 한 대 — 서버 잠금으로 두 번째 서버를 막고, 재시작에 잃으면 안 되는 상태를 PostgreSQL에 둔다
kind: decision
status: active
enforced_by:
  - backend/internal/pgconn/serverlock_test.go
  - backend/cmd/praxium/serverlock_pg_test.go
  - backend/internal/ingestsvc/psh_push_test.go
  - backend/internal/events/log_test.go
  - backend/internal/httpapi/events_test.go
  - backend/cmd/praxium/switchsync_test.go
  - backend/internal/falkorsink/export_test.go
touches_protected:
  - docs/design-docs/adr/0006-go-backend-clean-architecture-backend-first.md
  - docs/design-docs/adr/0081-postgresql-ha-tools-failover-product-rules-and-easy-setup.md
  - docs/design-docs/adr/0172-copying-the-kgs-into-falkordb-graphs.md
  - docs/design-docs/adr/0184-event-stream-by-since-and-sse-with-run-and-kg-change-events.md
  - docs/design-docs/adr/0188-envelope-push-targeted-refresh-and-raw-record-mask.md
  - docs/design-docs/adr/0194-scoped-grants-and-the-durable-audit-record.md
updates_docs:
  - docs/design-docs/postgres-ha.md
  - docs/design-docs/ingestion-at-scale.md
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/agent-integration.md
  - docs/design-docs/defaults.md
  - docs/design-docs/rest-api.md
  - docs/guides/operate-the-server.md
  - docs/guides/install-on-kubernetes.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0006"
    what: 결정 6의 "API는 상태를 보유하지 않고 복수 인스턴스"는 클로즈드 베타에서 서버 한 대다
  - adr: "0081"
    what: 규칙 6의 세션 advisory lock 금지에 서버 잠금 하나를 예외로 둔다
  - adr: "0184"
    what: 결정 3의 이벤트 id를 서버 시작마다 새 키로 만드는 것과 410의 이유
  - adr: "0188"
    what: 결정 1·2의 행이 서버 메모리에만 있다는 것(202 전에 DB에 쓴다)
  - adr: "0194"
    what: 질의 끄기 목록이 여러 대에는 재시작해야 퍼진다는 결과(5초마다 다시 읽는다)
  - adr: "0172"
    what: 결정 4의 전체 적재가 중간에 실패해도 커서가 이전 값으로 남는 것
amends_tests: []
decision_hash: 51081c641fc8523a
amended_by:
  - adr: "0220"
    what: 결정 8의 풀 최소와 예산의 최소 합(전부 켜면 30)
---
# ADR-0212 클로즈드 베타는 서버 한 대

## 맥락

문서에는 서버 여러 대(ADR-0006 결정 6, postgres-ha.md)와 서버 한 대(ADR-0136, 설치 안내서)가 함께 적혀 있었다. 그런데 새로 만든 기능 열댓 가지는 서버 메모리에 상태를 두고, 같은 PostgreSQL을 보는 두 번째 서버를 막는 장치도 없었다.

## 결정

1. **클로즈드 베타는 서버 한 대(StatefulSet `replicas: 1`)만 지원한다.** 여러 대 운영(고가용성)은 나중에 따로 다룬다. 그때까지 "서버가 여럿이어도 된다"는 문장은 목표이지 지금의 약속이 아니다. 기능 ADR 곳곳의 "한 대 전제" 한 줄은 이 ADR을 가리킨다.

2. **서버 메모리에만 있는 상태의 표.** 재시작하면 어떻게 되는지, 여러 대로 늘리기 전에 PostgreSQL로 옮겨야 하는 것이 무엇인지를 적는다. 이 표가 "여러 대로 늘리기 전에 할 일"의 목록이다.

| 상태 | 재시작하면 | 여러 대로 늘리기 전에 |
|---|---|---|
| 멱등 캐시(10분, 1만 개) | 모두 잊음. 같은 서버로 재시도하면 키가 없어 한 번 더 실행됨 | 오래 걸리는 POST(실행 시작, 확인 대기 처리, 권한 부여)의 멱등 기록을 PostgreSQL로 |
| REST·MCP 계정별 한도, 거절된 토큰 한도, 웹훅 한도 장부 | 통이 다시 참, 잠금이 풀림 | 메모리로 두고 "대수 배"만 문서에 적는다 |
| 새 연결 속도 제한 | 초기화. 풀 묶음마다 따로 있다 | 메모리로 둔다 |
| 이벤트 로그(하루, 1만 개) | 이벤트는 사라지지만 `event_id`의 키와 시작 번호는 DB에 남아 이전 id는 410(`server_restarted`)이 된다(결정 5) | 이벤트를 테이블에 두고 순서 번호를 DB에서 받는다 |
| 푸시 중복 방지 장부(소스별 기간, 기본 7일) | 잊음. 기간 안에 같은 이벤트를 다시 보내면 실행이 하나 더 생긴다(KG의 내용은 같아서 바뀌지 않는다) | PostgreSQL로 |
| 푸시·재수집 실행의 행 | **DB에 있다(결정 4)**. 재시작한 서버가 이어서 처리한다 | 이미 DB에 있음 |
| 스트림 버퍼(변경 이벤트 최대 20만 개) | 사라짐. 입구가 없어 지금은 운영에 닿지 않는다 | 입구를 만들 때 DB에 |
| 소스 서킷 브레이커 | 모두 닫힘 | 메모리로 둔다(서버마다 따로 센다) |
| 소스 탐색 샘플 핸들(호출자당 5개, 10분) | 사라짐 | 핸들을 DB에 두거나 한 서버로 고정 |
| 드라이 런 캐시와 하루 예산(주체별 500회) | 초기화(예산도 새로 시작) | 예산을 DB로 |
| 질의 끄기 목록, 소스 중단(holds) | 저장소에서 다시 읽음. 5초마다 다시 읽어 저장소에 쓴 것이 재시작 없이 반영된다(결정 6) | 이미 저장소에 있음 |
| FalkorDB 복사의 `running`과 실행별 마지막 결과 | `running`이 꺼진다. 커서는 "다시 적재 필요"로 남는다(결정 7) | 두 서버가 같은 KG를 동시에 복사하지 않게 잠금을 DB에 |
| 재구축 진행 표시, 비밀 교체 알림의 하루 한 줄 중복 방지 | 사라짐. 알림은 재시작마다 한 줄 더 써진다 | 메모리로 둔다 |

3. **두 번째 서버는 시작하지 못한다.** PostgreSQL 저장소의 `api serve`는 시작하면서 세션 잠금 `pg_try_advisory_lock(0x7072617869756d53)`을 잡는다. 키는 제품이 정한 값 하나이고 잠금은 데이터베이스 안에서만 보이므로 설치마다 따로다.
   - 잠금은 풀에서 빌리지 않은 연결 하나(주 서버로 가는 쓰기용 연결기로 연 것)가 서버가 사는 동안 쥔다. 풀에서 빌린 연결에 두면 다른 문장이 그 연결을 쓰고 풀이 연결을 바꾸므로 잠금이 어디에 있는지 알 수 없다. 서버가 죽으면 PostgreSQL이 연결과 함께 잠금을 놓으므로 지울 것이 남지 않는다.
   - 못 잡으면 시작을 거부한다. 로그에 이유("같은 데이터베이스에서 다른 프락시움 서버가 돌고 있다")와 해결 방법(다른 서버를 멈추거나 `replicas: 1`로 둔다)을 쓰고 종료 코드는 1이다.
   - **롤링 재시작**: 새 서버가 옛 서버가 끝나기 전에 뜨면 잠금이 잠깐 잡혀 있다. 그래서 시작할 때 1초마다 다시 시도하며 **최대 60초** 기다린다(파드의 종료 유예는 45초). 넘으면 위처럼 거부한다.
   - **연결이 끊기면**(장애 조치, 네트워크 끊김): 5초마다 그 연결이 잠금을 아직 쥐고 있는지(`pg_locks`) 묻는다. 끊기면 경고를 남기고 1초마다 다시 잡으려 한다. **다시 잡으면** 이어서 돈다. **다른 서버가 이미 잡았으면** 이 서버는 멈춘다(오류를 남기고 종료 코드 1). **데이터베이스에 닿지 않으면** 계속 시도하며 서버는 돈다. 서버도 쓸 수 없는 상태이기 때문이다.
   - 한계: 끊긴 사이에 두 번째 서버가 떠서 잠금을 잡으면, 첫 서버는 다음 확인(최대 5초)까지 둘이 함께 쓸 수 있다. 그 창을 0으로 만들려면 모든 쓰기 문장에서 잠금을 확인해야 하는데 비용에 비해 클로즈드 베타의 위험이 작아 하지 않는다.
   - 파일 저장소는 폴더 잠금이 이미 있고 메모리 저장소는 나눌 것이 없어서 이 잠금은 PostgreSQL 저장소에만 있다. 명령줄(`ingest run`, `admin` 등)은 이 잠금을 잡지 않는다.
   - 세션 잠금은 postgres-ha.md 규칙 6이 금지하던 것이다. 이 잠금 하나만 예외로 두고 그 파일(`pgconn/serverlock.go`)만 세션 검사(`SessionStateViolations`)에서 뺀다.

4. **푸시 수집(봉투, `records` 웹훅)과 재수집은 202를 주기 전에 행을 PostgreSQL에 쓴다.** 새 표 `sync_run_input`(마이그레이션 0024)에 실행 번호별로 봉투 본문이나 재수집 대상을 두고, 실행이 끝나면(성공, 실패, 취소 모두) 지운다. 실행이 삭제되면 외래 키로 같이 지워진다.
   - 쓰기가 실패하면 푸시를 받지 않고(`ingest_rows_not_kept`) 열었던 실행도 실패로 닫아 다음 푸시를 막지 않는다. 보낸 쪽은 오류를 받아 다시 보낸다.
   - 재시작한 서버는 이어받은 실행의 행을 이 표에서 읽어 계속 처리한다.
   - 행이 없으면(실행을 연 뒤 쓰기 전에 죽은 경우) 이어받은 서버가 그 실행을 `failed`(일시적 실패), 코드 `ingest_rows_lost`, 이유 "다시 보내라"로 닫는다. 조용히 실패하지 않고 실행 상태 조회(`GET /v1/sync-runs/{id}`)로 보낸 쪽이 알 수 있다.
   - **ADR-0086의 준비 테이블에 바로 쓰지 않는다.** 준비 테이블(원본 레코드 파티션)은 실행의 받기 단계가 만들고 비운다(`Receive`는 항상 처음부터 TRUNCATE하고 읽는다). 요청 안에서 실행 없이 거기에 쓰면 받기 단계가 지워 버리고 요청이 느려진다. 그래서 받기 전의 입력을 두는 작은 표를 따로 두고, 받기 단계가 준비 테이블에 쓰는 흐름은 그대로 둔다.

5. **이벤트의 `event_id`는 재시작을 넘는다.** `event_id`를 만드는 키(16바이트)와 서버의 시작 번호를 표 `event_log_state`(마이그레이션 0024, 한 줄)에 둔다. 시작마다 번호를 하나 올리고 모든 `event_id`에 담는다. 이전 시작의 id는 410 `stale.since_too_old`이고 `params.reason`이 `server_restarted`(서버가 다시 시작해서 그 사이 이벤트를 모른다)이다. 로그에 없는 것이거나 이미 지운 것은 `not_kept`이다. 이벤트 자체는 여전히 서버 메모리에 있다. 파일과 메모리 저장소는 시작마다 새 키를 만든다.
   - `-source-ingestion` 없이 뜬 서버는 이벤트를 만들지 않는다. `GET /v1/events`는 빈 목록을 주되 `meta.events`에 `{"served": false, "reason": "no_event_source"}`를 담는다. 이벤트를 만드는 서버는 이 필드를 내지 않는다.
   - 가이드의 "KG가 바뀌면 서버가 이벤트를 만들어요"는 "이 서버가 돌린 실행이 끝나면"으로 좁힌다. 명령줄 `ingest run`, `definitions:accept`, 되돌리기는 이벤트를 내지 않는다.

6. **질의 끄기 목록도 소스 중단처럼 5초마다 저장소에서 다시 읽는다.** 저장소에 있는 끄기 기록과 실행기의 상태를 맞춰, 저장소에 쓴 것이 재시작 없이 반영된다(끄기와 켜기 모두). 읽기가 실패하면 실행기는 그대로다(끈 것은 계속 꺼져 있다). 서버 한 대에서는 서버 자신의 경로로 끈 것이 바로 적용되고, 이 읽기는 명령줄이나 다른 쓰기가 저장소에 남긴 것을 따라온다. 개발 모드(`-mode development`)는 끄기·중단 목록이 메모리라서 재시작에 남지 않는다.

7. **FalkorDB 전체 다시 적재는 이름을 바꿔 끼우지 않고, 시작할 때 커서를 "다시 적재 필요"로 바꾼다.** 제품이 FalkorDB 서버에 쓰는 명령은 `GRAPH.QUERY`, `GRAPH.DELETE`, `GRAPH.LIST`뿐이고(ACL 예시도 이것만 준다), 시험용 가짜 서버도 `GRAPH.COPY`와 이름 바꾸기를 모른다. 두 계열(4.22, 6.2)에서 확인되지 않은 명령을 새 권한과 함께 요구하지 않는다. 대신 그래프를 지우기 **전에** 커서를 `Loaded=false`로 쓰고, 적재가 끝나야 제 값으로 쓴다. 중간에 오류가 나거나 서버가 내려가도 다음 적재는 처음부터 한다(증분 복사가 반쪽 그래프 위에 메타 노드를 덮지 않는다). 적재하는 동안 그래프에는 메타 노드(마지막에 쓴다)가 없어서 읽기는 `graph_not_loaded`로 거절된다.

8. **DB 연결은 서버 전체의 예산 하나로 묶는다.** 서버는 풀 묶음(쓰기, 읽기, 질의)을 부분마다 따로 연다: KG 저장소, 그래프 저장소 데스크, 관측성(ADR-0203)의 기록(이 셋은 PostgreSQL이면 항상), 수집 실행 기록(`-source-ingestion`), 저장한 질의와 실행기(`-queries`). 예전에는 묶음마다 8 + 8 + 4가 열려 `-queries`까지 켜면 101이 되어 PostgreSQL 기본 `max_connections`(100)를 넘었다. 문서만 맞추면 기본 설정 그대로 켠 운영자의 연결이 바닥나 서버와 백업·관리 연결이 실패하므로 설계를 고친다. 서버에는 예산 하나(`-db-max-connections`, 기본 40: 기본 100에서 복제·백업·명령줄·사람의 몫을 뺀 값)가 있고, 서버 잠금 연결 하나를 먼저 뺀 나머지를 켜진 부분들이 비중(KG 저장소 4, 수집 기록 3, 질의 2, 그래프 저장소 1, 관측성 1)대로 나눈다. 부분마다 최소를 먼저 준다(쓰기·읽기·질의가 KG 저장소와 수집 기록은 4·2·1, 나머지는 2·2·1. 쓰기 4는 서버가 한꺼번에 도는 실행의 수 `MaxRunning`이라, 실행이 서로의 연결을 기다리지 않는다). 남는 몫은 가장 큰 나머지 순으로 나눠 합이 예산과 같고, 한 부분 안에서는 쓰기:읽기:질의를 2:2:1로 나눈다. 그래서 켜는 기능이 늘어도 합계는 예산을 넘지 않는다. 예산이 켜진 부분들의 최소의 합(전부 켜면 30)보다 작으면 서버는 필요한 수를 밝히고 시작하지 않는다. `-store-write-conns` 등으로 준 크기는 모든 묶음의 그 풀 크기이고, 합이 예산을 넘으면 마찬가지로 시작하지 않는다. 연결이 줄어 느려질 수 있는 곳은 실행의 병렬도(`MaxRunning` 4)뿐인데 그만큼의 쓰기 연결이 보장된다. 새 연결 속도 제한은 묶음마다 따로 있다. 서버는 시작할 때 실제로 연 묶음 수(`db_pool_sets`), 최대 연결 수(`db_connections_max`), 예산(`db_connections_budget`), 부분별 나눔(`db_connections_by_part`)을 로그에 남기고, 가이드는 `max_connections`를 이 예산에 명령줄이 쓰는 몫을 더해 잡으라고 안내한다.
9. **문서를 바로잡는다.** ADR-0006 결정 6, ADR-0081 규칙 6, ADR-0184 결정 3, ADR-0188 결정 1·2, ADR-0194 결과, ADR-0172 결정 4는 봉인되어 본문을 고치지 않고 위 `amends`로 바로잡는다. 살아 있는 문서(postgres-ha.md, ingestion-at-scale.md 19줄, 운영 안내서, 설치 안내서, 기본값 표, agent-integration.md)는 이 ADR을 가리키며 고친다.

## 이유

여러 대를 약속하면서 서버 메모리에 상태를 두는 것은 서로 맞지 않는다. 클로즈드 베타가 확인하려는 것은 한 대의 동작이라서 한 대를 분명히 하고, 그것을 코드로 지키는 편이 문서의 약속을 늘리는 것보다 싸고 안전하다. 재시작에서 잃어도 되는 것(한도, 브레이커)은 메모리에 두고, 잃으면 조용히 틀리는 것(푸시한 행, 이벤트 id, 반쪽 그래프)만 PostgreSQL이나 커서로 옮겼다.

## 대안과 기각 사유

- **서버 등록 표(ADR-0164 "남는 한계")**: 서버가 행을 쓰고 하트비트를 갱신한다. 죽은 서버의 행을 정리하는 규칙이 더 필요하다. 세션 잠금은 연결이 끝나면 PostgreSQL이 놓는다.
- **풀에서 빌린 연결에 세션 잠금**: 풀이 연결을 돌려 쓰고 갈아 끼워서 잠금의 주인을 알 수 없다.
- **푸시 행을 ADR-0086의 준비 테이블에 쓰기**: 위 결정 4.
- **FalkorDB `GRAPH.COPY`나 `RENAME`으로 바꿔 끼우기**: 위 결정 7. 진짜 서버에서 확인하고 ACL 안내를 늘릴 때 다시 본다.
- **연결 풀 합치기**: 위 결정 8.

## 결과

- 두 번째 서버는 PostgreSQL 저장소에서 시작하지 못한다. 롤링 재시작은 최대 60초 기다린다.
- 푸시를 받은 뒤 서버가 내려가도 행이 남아 처리된다. 행을 못 쓰면 푸시를 받지 않는다.
- 이벤트의 `since`가 재시작으로 끊기는 것은 그대로지만 이유를 알려 준다. 이벤트 로그 자체의 내구성은 여러 대를 다룰 때 다룬다.
- 마이그레이션 0024가 표 둘을 더한다(더하기만 한다).
- 요구사항: REQ-1190(서버 잠금), REQ-1191(푸시 행), REQ-1192(이벤트 id와 이벤트 없는 서버), REQ-1193(질의 끄기의 반영), REQ-1194(FalkorDB 전체 적재), REQ-1195(연결 수).
