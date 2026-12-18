---
title: ADR-0261 소스가 읽기에 속도를 줄이라고 한 일은 실행 결과의 경고로 알리고, 표준 모델의 질의 뷰는 모든 등급에 둔다
kind: decision
status: active
enforced_by:
  - backend/internal/httpsource/rrv_reduced_test.go
  - backend/internal/ingest/rrv_reduced_test.go
  - backend/internal/httpapi/rrv_reduced_rest_test.go
  - backend/cmd/praxium/rrv_reduced_pg_test.go
  - backend/internal/pgstore/mvw_views_test.go
  - backend/cmd/praxium/mvw_views_pg_test.go
  - apps/web/src/run-outcome-screen.test.tsx
touches_protected:
  - docs/design-docs/adr/0239-http-source-definition-language-as-one-chain-of-steps-form-bodies-paths-links-and-transforms.md
  - docs/design-docs/adr/0243-standard-model-version-2-wide-redesign-with-gpu-scheduler-rack-software-ai-agent-and-capacity-planning.md
  - docs/design-docs/adr/0250-one-outcome-of-a-run-for-every-reader-and-failure-causes-that-say-where-and-what.md
updates_docs:
  - docs/design-docs/sources-and-adapters.md
  - docs/design-docs/standard-model.md
  - docs/design-docs/query-schema.md
  - docs/guides/ingest-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
amends:
  - adr: "0239"
    what: 429나 503으로 속도가 줄었다는 이벤트가 서버 로그와 실행 결과의 경고와 보고서에 닿는다(상대 장비 보호)
  - adr: "0250"
    what: 실행 결과의 경고에 `rate_reduced`가 더해진다(결정 12의 자리를 쓴다)
  - adr: "0243"
    what: 읽기 뷰 `allotment_status`가 모든 민감 등급에 있고, 높은 등급 속성에서 계산하는 컬럼만 낮은 등급에서 빠진다(결정 4)
decision_hash: 126ae2cabd1d9ca9
---
# ADR-0261 소스가 읽기에 속도를 줄이라고 한 일은 실행 결과의 경고로 알리고, 표준 모델의 질의 뷰는 모든 등급에 둔다

## 맥락

실제 API 수집을 검증하던 쪽이 릴리스 노트를 쓰려고 돌려 보다가, 시험으로는 보이지 않던 결함 둘을 찾았다. 둘 다 "약속했고 구현했지만 읽는 사람에게 닿지 않는" 종류다.

### 1. 속도가 줄었다는 일이 어디에도 보이지 않는다

ADR-0239는 상대 장비를 지키는 규칙을 정했다. 소스의 API가 429나 503으로 답하면 그 읽기의 나머지는 초당 요청 수를 절반으로 줄이고 동시 요청을 1로 내리며, 줄인 일을 이벤트 `rate_reduced`로 남긴다. 검증하는 쪽이 429와 `Retry-After`로 답하는 가짜 API에 소스를 연결했을 때 읽기는 실제로 느려졌고 리디렉션도 제대로 처리됐다. 그런데 `rate_reduced`는 REST의 실행, 실행 보고서, 이벤트, 명령줄의 글과 `-json`, 로그 어디에도 없었다.

원인은 이렇다.

- 어댑터는 로그를 직접 쓰지 않고 `Observer`에게 사건(`ingest.Event`)을 알리며, 무엇을 로그에 남길지는 어댑터를 돌리는 쪽이 정한다(`ingest/observe.go`). `rate_reduced`는 `httpsource`가 내는 이 사건 가운데 하나이고 어댑터 단위 시험은 그것이 한 번 나가는 것을 확인한다.
- 그런데 서버와 명령줄이 읽기를 시작하는 자리(`sourceKit.Begin`)는 `Observer`로 `nil`을 넘겼다. 그래서 어댑터가 내는 모든 사건(요청, 응답, 재시도, `rate_reduced`, 불완전)이 아무도 듣지 않는 곳으로 갔다. ADR-0239는 "이벤트로 남긴다"고만 썼고 이벤트를 누가 어디에 쓰는지를 정하지 않았다.
- ADR-0250이 만든 실행 결과 모델(`RunOutcome`)에는 읽을 수 없는 줄, 끝 원인, 경고가 있지만 속도가 줄어든 일을 담을 자리가 쓰이지 않았다.

속도가 줄면 실행이 오래 걸리는데, 운영하는 사람은 그 이유를 알 방법이 없었다. 운영하는 사람은 이것을 알아야 한다: 실행이 느린 이유가 소스의 제한이면 고칠 곳은 우리 쪽 설정(초당 요청 수, 동시 요청 수)이거나 소스를 가진 쪽과의 협의이고, 우리 쪽 병목이면 고칠 곳이 다르다.

### 2. 표준 모델이 문서로 약속한 읽기 뷰가 낮은 등급에서 오류가 난다

표준 모델 2판은 질의 스키마에 읽기 뷰 `allotment_status`(수요에서 배분까지, 배분마다 주문, 입고, 설치된 GPU, 한도, 쓴 시간을 견준다)를 정의하고 문서에 적었다. 새 KG에서 GPU, 한도, 사용 요약 객체가 하나도 없을 때 이 뷰를 읽으면 빈 결과가 아니라 `relation does not exist`가 났다. 저장한 질의와 에이전트가 이 뷰를 쓰면 새 KG에서 깨진다.

다시 만들어 보니 데이터가 없어서가 아니었다. 뷰는 모델이 타입과 링크를 갖는지로 만들어지는 것이 맞는데(질의 스키마는 모델에서 만들고 행이 있는지는 보지 않는다), 만들 때 필요한 속성이 "이 등급의 호출자에게 보이는지"까지 따졌다. `UsageSummary.amount_used`는 제한(`restricted`) 속성이라 가장 낮은 `open` 등급의 스키마에서는 컬럼이 없고, 그래서 그 등급에서는 뷰 자체를 만들지 않았다. 높은 등급이 가진 이름은 검색 경로의 더 높은 스키마에 있어서 낮은 등급의 호출자는 볼 수 없다. 개발용 토큰의 호출자는 `open` 등급이었고, 같은 질의가 `restricted` 이상의 등급에서는 잘 읽혔다.

모든 뷰를 확인했다.

| 뷰 | 속성에 기대는가 | 결과 |
|---|---|---|
| 타입마다의 뷰, 링크 타입마다의 뷰, `object`, `link`, `attribute`, `identifier`, `kg_version`, `change`, `value_change`, `identity_event`, 모델 설명 4개 | 아니다. 등급이 속성의 컬럼만 거르고 뷰는 늘 만든다 | 모든 등급에 있다 |
| `redundancy_status` | `min_alive`와 `oper_state`. 둘 다 `open`이고 조직이 속성을 더해도 표준 속성의 민감도는 못 바꾼다(조직 정의는 속성을 더하기만 한다) | 지금은 모든 등급에 있다. 표준 속성의 민감도를 바꾸면 사라질 수 있는 자리다 |
| `allotment_status` | `amount_used`(제한)와 그 밖의 속성 | `open` 등급에 없었다 |

조직의 정의(속성 더하기)는 뷰를 정의하지 않는다. 간선 정의가 만드는 뷰(ADR-0113 뒤의 저장한 질의)는 사용자가 정하는 것이고 표준 모델이 문서로 약속한 뷰가 아니라서 이 결정의 범위 밖이다.

## 결정

### 속도가 줄어든 일

1. **데이터셋의 끝에 싣는다.** 읽기가 429나 503을 받아 속도를 줄이면 그 읽기의 끝(`ingest.Completeness`)이 `RateReduced`를 가진다: 처음 속도를 줄이게 한 응답의 상태, 429나 503으로 답한 횟수, 소스가 기다리라고 해서(`Retry-After`, 없으면 읽는 쪽의 기다림) 요청을 다시 보내기 전에 기다린 초, 호스트의 초당 요청 수와 동시 요청 수가 줄기 전과 후에 얼마였는지. 숫자는 호스트 한도기가 가진 값이다(ADR-0239: 같은 호스트를 읽는 읽기들의 가장 작은 설정). 소스가 보낸 글은 하나도 싣지 않는다. 데이터셋은 불완전해지지 않고 실행은 실패하지 않는다. 읽기가 끝나기 전에 오류로 멈추면(재시도를 다 쓴 429 등) 끝이 없으므로 이 정보는 없고, 그 실패의 원인(`http_status`, 상태 429)이 이유를 말한다.
2. **실행 보고서의 데이터셋 줄과 경고로 말한다.** `report.datasets[].rate_reduced`(`status`, `answers`, `waited_seconds`, `requests_per_second_from`, `requests_per_second_to`, `concurrent_from`, `concurrent_to`)와, 같은 `OutcomeOf`가 만드는 경고 `rate_reduced`(데이터셋 이름, 원인 `{code, text, shown}`)이다. `values_not_sent`(ADR-0251)와 같은 길이다: 데이터셋의 끝에서 `DatasetIntake`, 실행의 기록(`counts`), `RunReport`로 흘러 `OutcomeOf`가 경고를 만들고, REST의 실행 하나와 목록과 시험 수집, 명령줄의 글(`  warning rate_reduced: <글>`)과 `-json`, 웹 실행 화면이 같은 경고를 그대로 보여 준다. 서버를 다시 띄워도, 오래된 실행이어도 같다(마이그레이션은 없다: 실행의 기록은 이미 JSON이다).
3. **글을 읽을 수 있는 쪽을 가른다.** 경고의 글과 보고서의 숫자(기다린 초, 초당 요청 수, 동시 요청 수)는 연결 설정을 드러내므로, 소스를 살펴볼 수 있는 역할만 읽는다(ADR-0238, ADR-0250 결정 1). 다른 역할은 경고(원인 `shown: false`)와 보고서의 `status`와 `answers`만 본다. `WithoutSamples`가 이 일을 한 곳에서 한다. 숫자가 빠진 것은 `concurrent_from`이 0(진짜 값은 1 이상이다)이라서 알아본다.
4. **서버 로그에 한 줄 남긴다.** 서버와 명령줄은 어댑터에 `Observer`를 넘기되, 로그에 남기는 사건은 `rate_reduced` 하나다(경고 수준: 소스, 데이터셋, 호스트, 포트, 상태). 요청과 응답마다의 사건은 양이 많고 이 결정의 일이 아니라서 그대로 버린다. 사건에는 시크릿도 소스가 보낸 값도 담길 수 없게 만들어져 있다(`ingest.Event`의 규칙).
5. **공개 이벤트 목록(`/v1/events`)에는 새 종류를 더하지 않는다.** ADR-0239가 말한 "이벤트"는 어댑터의 사건이지 이벤트 목록의 종류가 아니다. 이벤트 목록은 실행이 끝났다는 사건(`sync_run_succeeded` 등)이 가리키는 실행 자원을 읽게 하고, 읽는 쪽이 실행에서 경고를 읽는다. 속도가 줄어든 일은 읽기 하나의 사정이라 실행 하나에 데이터셋마다 있을 수 있고, 목록의 종류를 더하면 계약(코드 목록, 구독, 웹훅)과 모든 읽는 쪽이 따라 바뀌어야 하는데 얻는 것이 실행 결과로 이미 닿는 것보다 적다. 나중에 구독하는 쪽이 필요하다고 하면 그때 새 결정으로 더한다.
6. **운영하는 사람이 알아야 하는가: 알아야 한다.** 실행이 느린 이유가 소스의 제한이면 실행은 성공하고 아무도 모른다. 그래서 오류가 아니라 경고로, 실행 결과가 가는 모든 곳에 같은 모양으로 둔다. 읽기를 줄이는 쪽(초당 요청 수, 동시 요청 수의 설정)을 고칠지는 사람이 정한다. 제품은 설정을 바꾸지 않는다.

### 표준 모델의 질의 뷰

7. **뷰가 있는지는 모델이 정하고 등급이 정하지 않는다.** 표준 모델이 정의하고 문서가 이름 붙인 뷰는 모든 등급의 질의 스키마(일반과 큰 적용 중용, 범위가 있는 짝 스키마도)에 있고, 데이터가 없는 KG에서는 오류 없이 빈 결과(200과 0행)를 준다.
8. **높은 등급의 속성에서 계산하는 컬럼만 빠진다.** 타입 뷰에서 제한 속성의 컬럼이 낮은 등급에 없는 것과 같다(ADR-0113). `allotment_status`는 컬럼마다 어느 속성에서 계산하는지를 정해, 그 등급이 모두 볼 수 있는 컬럼만 만든다. `open` 등급에서는 `used_gpu_hours`가 없고 나머지는 위 등급과 같은 값이다. 속성의 값이 숨은 채로 뷰가 이를 드러내는 일은 없다(숨은 속성은 식에 나오지 않는다).
9. **시험이 잠근다.** 표준 모델을 쓴 새 KG에서 모든 등급, 두 세트(일반과 큰 적용 중용)의 뷰와 함수의 이름 집합이 가장 높은 등급과 같고(등급 때문에 뷰가 사라지면 실패), 모델을 설명하는 뷰를 뺀 모든 뷰가 오류 없이 0행을 준다. 서버의 REST 경로(`POST /v1/kgs/{kg}/queries:run`)로도 문서가 이름 붙인 뷰를 새 KG에서 읽어 200과 0행을 확인한다. 표준 속성의 민감도를 올려 어느 등급에서 뷰가 사라지게 되면(`redundancy_status` 포함) 이 시험이 실패하므로, 그때 그 뷰도 컬럼만 빼도록 고친다.

## 이유

- 한 번 만든 모델이 `RunOutcome`이고 경고에 데이터셋 자리가 있다는 것이 ADR-0250 결정 12의 약속이다. 이 결정은 그 약속대로 새 코드와 데이터셋을 더했을 뿐이고 읽는 쪽마다 따로 만들지 않는다.
- 로그 한 줄은 서버를 운영하는 사람이 실행 결과를 열지 않고도 보는 곳이다. 모든 사건을 로그에 내면 요청마다 줄이 생기므로 이유가 분명한 하나만 남긴다.
- 뷰를 등급마다 지우는 것은 "없다"와 "볼 수 없다"를 구분하지 못한다. 컬럼을 빼면 호출자는 그 컬럼이 이 등급에서 없다는 것을 오류 문구에서 알 수 있고 나머지 컬럼은 쓸 수 있다.

## 대안과 기각 사유

- **사건을 모두 로그에 낸다.** 요청과 응답마다 한 줄이 생겨 실행 하나가 수천 줄을 만든다. 기각.
- **이벤트 목록에 `sync_run_rate_reduced` 종류를 더한다.** 결정 5에서 이유를 적었다.
- **속도가 줄면 실행의 끝을 `incomplete`로 한다.** 읽기를 끝까지 마쳤으므로 틀린 말이다. 불완전은 소스의 데이터를 다 읽지 못했다는 뜻이다. 기각.
- **`allotment_status`를 `open` 등급에서 `used_gpu_hours`에 NULL을 넣어 둔다.** NULL은 "모른다"로 읽혀 숨겼다는 사실을 가린다. 타입 뷰의 규칙(컬럼이 없다)과 어긋난다. 기각.
- **`allotment_status`에서 제한 속성을 쓰지 않는다(쓴 시간을 뺀다).** 쓴 시간이 이 뷰의 목적 가운데 하나다. 기각.

## 결과

- 속도가 줄어든 실행은 REST, 명령줄, 웹, 서버 로그 어디서든 이유가 보인다. 오래 걸린 실행이 우리 쪽 병목인지 소스의 제한인지 가를 수 있다.
- 경고가 새로 생겨 성공한 실행의 `warnings`가 비어 있지 않을 수 있다. 읽는 쪽은 알 수 없는 코드는 코드 그대로 보여 주므로 깨지지 않는다(웹은 코드에 문구를 붙였다).
- `OpenAPI`의 `SyncRunReportDataset`에 필드 `rate_reduced`가 더해지고(선택, 값이 있으면만), 경고 코드의 설명에 `rate_reduced`가 더해진다. 생성된 웹 클라이언트가 다시 만들어진다.
- 질의 스키마의 뷰 본문과 주석이 바뀌므로 다음 시작에 질의 스키마가 다시 만들어진다(ADR-0126, 저장 스키마는 건드리지 않는다).
- 한계: 속도가 줄어든 읽기가 오류로 끝나면 이 정보는 없다. 한 데이터셋의 읽기가 다른 데이터셋이 받은 응답을 같이 쓸 때(`read`)는 429를 받은 쪽의 데이터셋에만 붙는다. 호스트를 여럿이 나눠 읽을 때 숫자는 그 순간 호스트의 값이다.

## 들어가는 길 (진입점)

| 일 | 어디서 | 시험 |
|---|---|---|
| 429와 503을 세어 데이터셋의 끝에 싣는다 | `httpsource/send.go`(`noteAnswer`, 기다림), `hostgate.go`(`slow`가 앞뒤 한도를 준다), `run.go`(`limitedRead`), `readloop.go`(`finish`) | `httpsource/rrv_reduced_test.go` |
| 끝에서 실행 기록과 보고서로 | `ingest/intake.go`, `pgingest/receive.go`, `pgingest/flowrec.go`, `ingest/flowreport.go`(`ReportDataset.RateReduced`, `WithoutSamples`) | `pgingest`, `ingestsvc` 시험 |
| 경고를 만든다 | `ingest/outcome.go`(`WarnRateReduced`, `RateReducedWarning`) | `ingest/rrv_reduced_test.go`, `httpapi/rrv_reduced_rest_test.go` |
| 서버 로그 | `cmd/praxium/sourcelog.go`(`rateLog`), `cmd/praxium/sourcerun.go`(`beginRun`) | `cmd/praxium/rrv_reduced_pg_test.go` |
| REST, 명령줄의 글과 `-json`, 웹 | `backend/internal/contract/openapi/parts/34-schemas-ingest.json`, `apps/web/src/data/runCause.ts` | `rrv_reduced_pg_test.go`, `run-outcome-screen.test.tsx` |
| 질의 스키마의 뷰를 등급마다 | `pgschema/qview_plan.go`(`allotmentStatus`) | `pgstore/mvw_views_test.go`, `cmd/praxium/mvw_views_pg_test.go` |
