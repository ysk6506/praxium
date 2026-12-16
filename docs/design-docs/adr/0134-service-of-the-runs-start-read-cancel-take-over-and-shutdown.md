---
title: ADR-0134 서버의 수집 실행 서비스 — 시작·읽기·취소, 서버가 뜰 때의 인계, 종료 때 남기기
kind: decision
status: active
enforced_by:
  - GOARCH010
  - backend/internal/ingestsvc/svc_start_test.go
  - backend/internal/ingestsvc/svc_takeover_test.go
  - backend/internal/ingestsvc/svc_limit_test.go
  - backend/internal/ingestsvc/svc_faults_test.go
  - backend/internal/ingestsvc/svc_rules_test.go
  - backend/internal/pgingest/rrq_test.go
  - backend/cmd/praxium/isv_test.go
touches_protected:
  - harness/config/architecture.yaml
  - harness/config/coverage-floor.json
  - harness/config/test-lock.json
  - ARCHITECTURE.md
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/adr/0133-server-reads-definitions-and-secrets-and-assembles-source-readers.md
updates_docs:
  - ARCHITECTURE.md
  - docs/design-docs/ingestion-service.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-operations.md
amends:
  - adr: "0133"
    what: 결정 6의 조립한 것이 테스트 자리로만 나간다는 부분 — 수집 실행 서비스가 받는다
decision_hash: 922a8e8230c76c3b
amended_by:
  - adr: "0135"
    what: 결정 1의 서비스 API에 소스를 읽는 둘(Sources, Source)과 거절한 accept를 가리는 AcceptRefused를 더하고, 결정 10의 서버 배선이 서비스를 경로에도 넘긴다
  - adr: "0139"
    what: 결정 2의 시작 순서 — KG를 고르거나 만들기 전에 조직 속성이 든 모델을 거절한다(1차 클로즈드 베타)
  - adr: "0142"
    what: 결과의 조직 속성이 든 모델은 main을 만들지 못한다는 한계(만들고 따라간다)
  - adr: "0244"
    what: 결정 10 뒤의 알려진 한계 가운데 "KG 내용 해시의 키는 고정 키다"가 바뀜(새 KG는 설치의 키를 쓴다)
  - adr: "0238"
    what: 끝내지 못하고 남은 실행을 서버가 시작할 때만이 아니라 5분마다 다시 이어받는다(결정 8)
---
# ADR-0134 서버의 수집 실행 서비스

## 맥락

실행기(`Flow.Run`, [ADR-0129](0129-runner-of-the-new-ingestion-flow-ends-leases-and-the-run-report.md))와 서버의 정의·시크릿 읽기와 소스 읽기기의 조립([ADR-0133](0133-server-reads-definitions-and-secrets-and-assembles-source-readers.md))은 들어와 있었다. 서버가 실행을 시작하고, 읽고, 취소하고, 다시 뜰 때 이어받는 서비스는 없었고 조립한 것(`sourceKit`)은 테스트의 자리로만 나갔다. REST(I-8d)가 가져다 쓸 유닛이 필요하다(`adapter.http`는 `core.ingest`를 가져오지 못한다). 설계 책임자 결정은 I-8의 D3(계획 묶음은 KG에 붙은 모든 소스·매핑), D5(시작 요청의 `accept`), D6(`main`이 없으면 만듦), D7(취소 요청을 기록에), D9(서버 전체 동시 4, 상수), D10(종료 때 끝내지 않음), D11(이어받을 때 정의가 바뀌었으면 `failed(config)`)이다. 이 변경은 나눔의 I-8c다.

## 결정

1. **새 코어 유닛 `core.ingestsvc`.** `core.kernel`, `core.model`, `core.graph`, `core.ingest`만 가져오고 테스트 파일만 PostgreSQL 어댑터 셋을 가져온다. API는 `New(ctx, Config)`, `Start(ctx, kg, source, accept) (RunID, error)`, `Get`, `List(Filter) (Page)`, `Cancel`, `Resume`, `TakeOver`, `Close(wait)`이다. 포트는 셋이다: 실행 기록(`Store` — 실행기의 포트와 `OpenRunAsked`, `AskCancel`, `CancelAsked`, `RunsToTakeOver`, `ReadRun`, `ListRuns`, `PutSource`, `SourcesOf`), KG 저장소(`KGs` — `graph.Store`와 `graph.StagedApplier`), 실행 하나가 읽는 것(`Sources.Begin` → `Setup`: 계획들, 모델, 소스마다의 읽기기, 닫기). 읽는 쪽의 타입(`Run`, `End`, `Filter`, `Page`)은 이 유닛의 것이고 보고는 실행 보고에 이 유닛의 이름(`Report = ingest.RunReport`)만 붙여 그대로 준다. 그래서 `adapter.http`는 이 유닛만 가져오면 된다. 읽기 포트의 타입(`RunRecord`, `RunFilter`)은 `core.ingest`의 새 파일에 두어 `adapter.pgingest`의 가져오기를 넓히지 않는다.
2. **시작의 순서.** 안전장치 이름 검사 → 정의 읽기(`Begin`) → 소스의 계획과 읽기기(정의에 없으면 `not_found`, 파일 소스는 `ingest_source_not_on_server`) → KG(`main`이고 없으면 정의의 모델로 만든다. 한 서버 안에서는 잠금으로 한 번. 다른 이름의 없는 KG는 `graph_kg_not_found`) → `AttachSource` → 묶음 → `OpenRunAsked`. 앞의 어느 것이 거절하면 실행을 열지 않는다. 같은 소스에 끝나지 않은 실행이 있으면 `ingest_run_open`이고 그 실행 번호를 함께 준다(`ExistingRun`). 그 사이에 실행이 끝났으면 번호 없이 같은 코드다.
3. **계획 묶음(D3).** 묶음은 "KG에 붙은 소스"와 "정의에 있는 소스"의 교집합이다(소스 번호는 `SourcesOf`). 시작하는 소스만 붙인다. 정의 세트 해시는 실행기의 `PlanBundle.DefinitionSet`(모델, 소스 번호, 소스 정의, 매핑)이고 실행 기록에 그대로 남는다. 그래서 진행 중인 실행이 있는 KG에 새 소스를 처음 붙이거나 정의를 바꾸면, 그 실행을 이어받을 때 실행기가 `failed(config, ingest_definitions_changed)`로 끝낸다(D11). 서비스는 그때의 묶음을 넘기기만 한다.
4. **`accept`(D5).** 꼴은 소문자로 시작하는 소문자·숫자·`_` 64자, 16개까지이고 정렬해 한 번씩 남긴다. 실행을 여는 트랜잭션에서 옆 표(아래 5)에 남기고, 실행을 돌릴 때(이어받을 때도) `Config.Guards(accept)`가 준 안전장치를 실행기의 `Guard`로 넘긴다. I-7c(안전장치의 정책과 이유 코드)가 아직 main에 없어 이름의 목록을 검사하지 않고 `Guards`의 기본은 없음(멈추지 않음)이다. 이음은 I-7c의 병합 또는 I-8d가 한다.
5. **취소 기록(D7)과 확인 시점.** 마이그레이션 0011이 공용 표 `sync_run_request(run_no PK → sync_run ON DELETE CASCADE, accept text[], cancel_requested_at)`를 더한다. `sync_run`을 고치지 않고 옆에 두는 더하기만의 단계다(D7의 "열 추가" 대신. 마이그레이션은 더하기만). `AskCancel`은 처음 요청한 시각을 한 번 남기고(행이 없는 실행이면 행을 만든다), 끝난 실행은 `ingest_run_stage`, 없는 실행은 `not_found`다. 실행을 쥔 서버는 실행마다 감시 고루틴이 **곧바로 한 번, 그 뒤 5초마다**(`DefaultPoll`) 읽고 요청이 있으면 실행기의 `cancel` 채널을 닫는다. 같은 서버에서 요청하면 곧바로 닫는다. 실행기의 임대 갱신에 얹지 않은 이유: 갱신은 실행기의 단계 포트 안에 있어 서비스가 끼어들 자리가 없고, 관문·KG 리스를 기다리는 동안에도 같은 주기로 읽어야 하기 때문이다. 어디서 취소를 받는지는 실행기의 규칙(ADR-0129 결정 8)이다.
6. **실행 돌리기와 동시 4(D9).** 실행 하나에 고루틴 하나이고 서버의 문맥(종료 신호)과 사람의 취소를 실행기에 넘긴다. 실행 임대는 60초(`RunTerm`, [수집의 규모 설계](../ingestion-at-scale.md) 4절)이고 실행기가 단계마다 늘린다. 서버 전체에서 실행 4개(`MaxRunning`, 플래그 없음)를 함께 돌리고, 셀 단위는 수신만이 아니라 실행 전체다(관문을 기다리는 실행도 자리를 쥔다). 넘친 시작은 **거절하지 않고 실행을 연 채 기다린다**: 바깥 스케줄러(D4)가 여러 소스를 한꺼번에 시작해도 다시 시도할 필요가 없게 하려는 것이다. 기다리는 실행은 감시 고루틴이 임대를 늘리고, 기다리는 동안 취소되면 수신·계산 단계일 때 준비 표를 비우고 `canceled`로 끝낸다(그 밖이면 자리를 얻은 뒤 실행기가 받는다). 자리의 순서는 정하지 않는다.
7. **인계와 서버 이름.** 서버는 실행을 `-instance-name`의 이름으로 쥔다(`AcquireRun`의 같은 소유자 규칙, ADR-0098). 기본은 이 기계의 호스트 이름과 듣는 포트다: 쿠버네티스 파드의 호스트 이름은 파드 이름이고, 한 기계에서 같은 포트로 다시 뜬 서버는 같은 이름이 되며, 한 기계의 두 서버는 포트가 달라 이름이 겹치지 않는다. 쿠버네티스에서는 파드 이름을 플래그로 넘긴다. 환경 변수는 직접 읽지 않는다(`GOARCH052`). 서버가 듣기 시작한 뒤 `Resume`이 뒤에서(준비 상태를 막지 않고) `RunsToTakeOver`(끝나지 않았고 자기 이름이거나 임대가 끝났거나 쥔 서버가 없는 실행)를 번호 순으로 이어받는다. 그 사이 다른 서버가 가져갔거나 끝난 실행은 지나간다. 지금의 정의로 몰 수 없는 실행(소스가 정의에 없음 → `ingest_definitions_changed`, 읽기기를 못 만듦, 정의가 열리지 않음 → 그 분류)은 수신·계산 단계면 `failed`로 끝내고 적용한 뒤의 단계면 남긴다(적용한 것은 되돌리지 않는다, ADR-0129 결정 9). 기록에 남는 문장은 분류의 뜻이다(오류의 글에 파일 경로나 값이 들 수 있다).
8. **종료(D10).** 서버의 종료 신호가 서비스의 문맥을 끝내면 실행기가 실행을 끝내지 않고 남긴다. `Close`는 새 시작을 막고(`ingest_service_closed`) 고루틴이 돌아오기를 서버의 종료 대기 시간(`httpapi.DefaultGrace`, 15초)까지 기다린다. 닫는 순서는 서비스 → 실행 기록의 풀 → 인증 → KG 저장소다.
9. **읽기 포트(`adapter.pgingest`).** `ReadRun`과 `ListRuns`(최신순, KG·소스·단계로 필터링, `Before`로 다음 쪽, 한 쪽 100개까지)는 쓰기 풀의 읽기 전용 트랜잭션으로 읽어 방금 시작한 실행도 보인다. 소유자와 임대는 내지 않는다. 카운트는 실행 보고와 같은 해석(`totalsOf`)을 지난다.
10. **서버 배선.** `-source-ingestion`일 때만 서비스를 만든다(ADR-0133의 조립 → `Sources`, `openIngestStore`의 풀 → `Store`, KG 저장소 → `KGs`). 조립한 것을 받는 테스트 자리 `sourcesReady`는 그대로 두고(잠긴 테스트가 그 자리로 조립을 받는다) 서비스는 새 테스트 자리 `ingestReady`로도 나간다. KG 내용 해시의 키는 명령줄의 수집(`ingest.Runner`)이 써 온 고정 키다.

## 이유

- 서비스가 정의를 실행마다 새로 읽으면(ADR-0133) 실행 하나는 시작할 때의 묶음으로 끝까지 가고, 이어받는 서버는 지금의 묶음과 기록의 해시를 비교하는 것만으로 D11을 지킨다.
- 기다림이 거절보다 바깥 스케줄러에 쉽고, 실행 기록이 이미 열려 있으므로 읽는 쪽은 그 실행이 아직 `receiving`인 것을 본다.
- 이름에 포트를 붙이면 한 기계의 두 서버가 서로의 살아 있는 실행을 가져가지 않는다. 같은 이름의 두 서버는 서로의 실행을 가져가지만, 시도 번호가 늦은 쪽의 쓰기를 막으므로 기록이 어긋나지는 않는다.

## 대안과 기각 사유

- **`sync_run`에 `cancel_requested_at` 열을 더한다(D7의 첫 안).** 0007이 열을 더한 예가 있지만 실행 기록의 열은 실행기가 쓰는 자리이고, 사람의 요청(받아들인 안전장치, 취소)은 함께 옆 표에 두면 한 행에 모인다. 지시대로 옆 표로 했다.
- **동시 4를 넘는 시작을 429로 거절한다.** 스케줄러가 다시 시도해야 하고 실패가 기록에 남지 않는다. 기각.
- **묶음을 정의에 있는 모든 소스로 하고 시작 때 모두 붙인다.** 한 번도 돌지 않은 소스의 파티션이 모든 KG에 생기고, 정의가 바뀔 때마다 묶음이 바뀌는 것은 같다. D3의 문장("KG에 붙은")을 따른다.
- **`os.Getenv`로 파드 이름을 읽는다.** 금지(`GOARCH052`)이고 플래그가 배포의 매니페스트에 드러난다.

## 알려진 한계

- 실행기가 남긴 실행(`kg_gate_taken`, `kg_lease_held`, 정리의 실패 `stuck`)은 다시 시도하지 않는다. 다음 서버 시작 때까지 그 소스의 새 시작은 `ingest_run_open`이고, 아무도 돌리지 않는 실행에 남긴 취소 요청은 이어받는 서버가 처음 읽을 때 받는다.
- `main`을 서버 둘이 동시에 처음 만들면 둘 다 만들 수 있다(서버 안에서만 잠근다). 조회는 먼저 만든 것을 준다.
- KG 내용 해시의 키는 고정 키다([수집 서비스와 실행](../ingestion-service.md) 9절의 KG별 키는 아직이다).
- 조직 속성이 든 모델은 PostgreSQL 저장소가 표준 모델만 아는 동안 `main`을 만들지 못한다(`CreateKG`가 거절한다).
- KG 리스는 실행기의 `graph.Applier`가 무작위 이름으로 잡으므로 같은 이름의 서버도 죽은 서버의 KG 리스는 TTL(30초)이 지나야 얻는다(ADR-0129의 한계 그대로).
- `awaiting_confirmation`의 실행도 인계 목록에 들지만 실행기가 그대로 남긴다(확인 대기는 베타 뒤).

## 결과

- 요구사항 REQ-712~715. 고친 문서: [수집 서비스와 실행](../ingestion-service.md) 5.1·5.2·9·12절, [서버 운영하기](../../guides/operate-the-server.md) 7절, `api serve --help`, ARCHITECTURE.md(새 유닛, `adapter.pgingest`, 시작점).
- 계산·적용·정리 도중에 서버를 내리고 같은 이름의 서버가 이어받으면 멈추지 않은 실행과 같은 KG 해시와 같은 보고로 끝난다(`TestSvcARunLeftInTheMiddleIsTakenOverToTheSameEnd`). 보고의 변경 지문만은 견주지 않는다: 지문은 새 객체와 링크가 시퀀스에서 받은 번호에 매여 같은 행의 두 실행에서도 다를 수 있다(ADR-0127의 알려진 한계. 이 테스트를 여러 번 돌려 멈추지 않은 실행끼리도 지문이 갈리는 것을 확인했다).
- 잠긴 테스트는 바뀌지 않았다. 마이그레이션 0011은 테스트 DB의 템플릿 키를 바꾸므로 템플릿이 새로 만들어진다.
