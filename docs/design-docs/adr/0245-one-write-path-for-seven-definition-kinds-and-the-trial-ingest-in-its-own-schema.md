---
title: ADR-0245 정의 일곱 종류가 같은 쓰기 길을 쓰고, 트라이얼 수집은 시험마다 따로 만든 스키마에서 돈다
kind: decision
status: active
enforced_by:
  - backend/internal/pgingest/trial_test.go
  - backend/cmd/praxium/trial_pg_test.go
  - backend/internal/httpapi/trial_ingest_test.go
  - backend/cmd/praxium/defitems_apply_test.go
  - backend/cmd/praxium/sdf_definitions_test.go
  - backend/internal/contract/validate_test.go
breaks_contract:
  - POST /v1/definition-items:apply
  - POST /v1/definition-items:validate
  - POST /v1/saved-queries:check
contract_break_reason: 정의를 쓰는 길을 하나로 모으려고 `definition-items:apply`와 `definition-items:validate`를 없애고(여러 항목은 `POST /v1/proposals`와 `POST /v1/proposals:validate`가 받는다), `saved-queries:check`를 `saved-queries:validate`로 바꿨다. 계약 버전이 아직 `1.0.0-alpha.1`이라 지금 깨는 것이 가장 싸다. 바꾼 길은 쓰는 쪽(명령줄, 웹 화면)을 같은 변경에서 모두 옮겼다.
touches_protected:
  - harness/config/api-contract.yaml
  - docs/design-docs/adr/0241-rest-api-redesign-bounded-totals-one-write-flow-trial-ingest-required-idempotency-keys-and-oneof.md
updates_docs:
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/glossary.md
  - docs/design-docs/source-editing.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-query-api.md
amends:
  - adr: "0241"
    what: 뒤로 남긴 쓰기 길 통합, 트라이얼 수집(결정 3), 머리글과 호환 규칙의 구현 범위를 정한다
decision_hash: 47d9f94f4592d436
---
# ADR-0245 정의 일곱 종류가 같은 쓰기 길을 쓰고, 트라이얼 수집은 시험마다 따로 만든 스키마에서 돈다

> ADR-0241이 "뒤로 남긴 것"으로 적은 것을 구현한다. 설계의 방향은 ADR-0241을 따르고, 이 ADR은 구현하면서 정한 것과 줄인 것을 그대로 적는다.

## 맥락

ADR-0241은 설계 전체를 정하고 구현은 나눠서 하기로 했다. 첫 변경은 총 개수, 멱등성 키, `oneOf`를 했다. 남은 것은 세 덩어리다.

1. 정의를 쓰는 길이 종류마다 달랐다. 소스와 매핑은 `definition-items:apply`로, 나머지 다섯 종류는 저마다 한 번에 브랜치부터 병합까지 가는 길로 썼다.
2. 소스나 매핑을 저장하기 전에 실제 데이터로 해 볼 길이 없었다. 저장하고 실제 실행을 한 뒤에야 문제가 드러났다.
3. 머리글(`Idempotent-Replayed`, `Retry-After`, `RateLimit`), 한 건 읽기의 `ETag`, 실행 시작의 `Location`, 정의 본문의 호환 규칙이 계약에 덜 적혀 있었다.

## 결정

### 결정 1. 정의 일곱 종류는 같은 길을 쓴다

- 일곱 종류(소스, 매핑, 타입 덧씌움, 저장된 질의, 엣지 정의, 목표, 경보 규칙)는 같은 경로 모양을 쓴다. `source-definitions`와 `mapping-definitions`를 더해 종류마다 `GET, POST /v1/<종류>-definitions`와 항목 길(`GET, PUT, DELETE`)과 `:validate`가 있다.
- 흐름은 초안, 검증, 제안, 승인, 적용으로 하나다. 한 건이든 여러 건이든 `POST /v1/proposals`(와 `POST /v1/proposals:validate`)가 받는다. 항목은 `kind`로 종류를 가린다.
- `POST /v1/definition-items:apply`와 `POST /v1/definition-items:validate`는 없앴다. `saved-queries:check`는 `saved-queries:validate`가 됐다.
- 짧은 길은 서버 정책 `solo_approval`과 `auto_merge`로만 있다. 직접 적용은 더는 없다. 서버를 올리는 쪽은 바로 적용되던 흐름이 제안으로 바뀐 것을 업그레이드 안내(`docs/guides/operate-the-server.md`)에서 읽는다. 혼자 쓰는 서버는 `-solo-approval`을 켜면 제안이 바로 병합된다.
- 명령줄(`praxium defitems`)과 웹 화면은 같은 변경에서 새 길로 옮겼다. 없앤 길을 쓰는 곳은 남기지 않았다.

### 결정 2. 머리글, `ETag`, `Location`, 호환 규칙을 계약에 적는다

- `Idempotent-Replayed`, `Retry-After`, `RateLimit`을 응답 머리글로, `blockers`, `conflicts`, `problems`를 `Problem.params`의 키로 선언한다(`Problem.params`는 선언하지 않은 키도 받는다).
- 한 건 읽기 네 곳에 `ETag`를 준다. 실행 시작의 `202`는 `Location`을 준다.
- 카탈로그에 `schema_version`과 `readable_versions`를 두고, `:validate`는 `notices`(막지는 않는 알림)를 준다. 브랜치 읽기는 `include=before`를 받는다. 브랜치의 `items:batch`는 본문을 종류별로 검사하고, 연결이 바뀌면 `run_sources`를 요구한다.

### 결정 3. 트라이얼 수집 (`trial-ingests`)

저장하지 않은 소스와 매핑 후보로 실제 소스를 읽어 보고, 저장했다면 만들 것을 보여 준다. KG와 소스의 상태는 바꾸지 않는다.

- 길: `POST /v1/trial-ingests`(`202`와 `Location`), `GET /v1/trial-ingests`, `GET /v1/trial-ingests/{trial_id}`(`ETag`), `POST /v1/trial-ingests/{trial_id}:cancel`. 후보는 `items`(머리 위에 얹을 항목) 또는 `branch_id` 가운데 하나다.
- 시험마다 임시 스키마 `trial_<번호>`를 만들고, 읽은 행을 그 안의 `trial_row` 표에 둔다. 실제 실행의 `calc_*`, `stage_*` 표는 쓰지 않는다. 시험이 끝나거나 중단되거나 만료되면 같은 트랜잭션에서 스키마를 지운다. 시험과 실제 실행은 서로 영향을 주지 않는다.
- 읽는 길은 실제 실행과 같다(`sourceOps.open`). 어댑터, 속도 상한, 나가는 연결 규칙, 시크릿 처리가 같다. 값은 응답, 로그, 감사에 남지 않는다. 표본(`samples`)은 위치만 주고 값은 주지 않는다.
- 한도는 서버 설정이고 요청은 상한(cap) 안에서 줄일 수만 있다.

| 한도 | 기본 | 상한 | 서버 플래그 |
|---|---|---|---|
| 요청 수 | 300 | 2000 | `-trial-max-requests`, `-trial-max-requests-cap` |
| 데이터셋마다 레코드 | 1000 | 20000(전체) | `-trial-max-records`, `-trial-max-records-cap` |
| 시간(초) | 120 | 600 | `-trial-max-seconds`, `-trial-max-seconds-cap` |
| 동시에 도는 시험 | 2 | | `-trial-max-concurrent` |

  소스마다 한 번에 하나만 돈다. 한도와 상한은 `GET /v1/capabilities`의 `features`(`trial_ingests`)로 알린다.
- 권한은 `edit_definitions`와 `inspect_sources`이고, 후보가 연결을 바꾸면 `run_sources`다. 길은 `editor`와 `admin`이 쓴다. 목록은 만든 사람의 것이고 관리자는 전체를 본다.
- 오류: 동시 한도는 `rate_limited.concurrency`(429), 같은 소스의 실제 실행이 열려 있으면 `conflict.ingest_run_open`(409). 시험 작업장을 쓸 수 없으면 `server.unavailable`에 `params.reason: trial_workspace`를 준다. 오류 묶음이 닫혀 있어 `unavailable.trial_workspace`라는 새 코드를 만들지 않았다.
- 끝 코드: 실제 실행이 시작되면 시험이 비켜 `ingest_trial_preempted`로 끝난다. 한도에 닿으면 `ingest_trial_limit`로 끝나고 닿은 데이터셋은 `coverage: seen_only`다. 중단은 `ingest_trial_canceled`, 서버가 멈춘 경우는 `ingest_trial_server_stopped`다.
- 사건 `trial_ingest_ended`는 만든 사람에게만 보인다. 감사 줄은 `trial_ingest_started`(후보 해시와 변경 종류 포함)와 `trial_ingest_canceled`다.
- 시험 행은 24시간 뒤(`expires_at`) 만료하고, 서버는 1분마다와 시작할 때 쓸어 낸다. 서버가 시작할 때 이전에 멈춘 자기 시험은 `failed`로 끝내고 스키마를 지운다.
- 마이그레이션 0031이 `trial_ingest` 표를 더한다. 설계에는 0032로 적었으나 이 가지에는 0031이 없고, 마이그레이션은 빈 번호를 허용하지 않아(`pgconn/migrate.go`) 0031로 했다. 다른 가지의 마이그레이션과 합칠 때 번호를 맞춘다.

### 결정 4. 이번 구현에서 줄인 것

ADR-0241의 설계 가운데 아래는 하지 않았고, 결과에 `unchecked`로 드러낸다.

| 설계 | 이번 구현 |
|---|---|
| KG와 비교한 차이와 안전장치 판정, 검토 요약 | 하지 않았다. 결과의 `unchecked`가 `kg_difference`와 `safeguards`를 적는다. 실제 실행 계산이 KG 스키마 이름을 곳곳에 박아 두어, 임시 스키마로 돌리려면 `pgschema.TableRef`부터 바꿔야 한다. 그 크기가 이 변경을 넘어서 따로 한다. |
| 실행 계산을 임시 스키마에서 돌린다 | 읽은 행을 임시 스키마에 두고, 계산은 `ingest.PreviewRows`로 한다. 같은 입력으로 두 번 계산해 결과가 같은지 비교하고, 다르면 내부 오류로 끝낸다. |
| 요청 수 | 읽은 쪽(페이지) 수로 센다. |
| 증분 읽기 | 읽는 방식은 늘 전체다(`reads[].mode: full`, `because`는 `first_read` 또는 `full_requested`). |
| `possible_overlaps` | 늘 빈 목록이다(중복 관리는 ADR-0242 예정). |

## 이유와 대안

- 쓰기 길이 둘이면 권한, 검토, 이력이 둘로 갈라진다. 짧은 길도 정책으로만 두면 같은 기록이 남는다.
- 시험마다 스키마를 따로 두는 것이 실제 표와 섞이지 않는 가장 단순한 길이다. 실제 실행과 같은 표를 쓰고 되돌리는 안은 중간에 멈추면 실제 데이터를 건드릴 위험이 있어 기각했다.
- KG와 비교하는 시험은 가치가 크지만 계산 단계 전체를 손봐야 해서, 지금은 "읽고 계산해서 무엇이 나올지"까지만 정직하게 준다.

## 결과

- 요구사항: REQ-1505~1511, 1513~1520, 1523, 1524, 1526, 1527을 구현으로 바꿨다. 새 요구사항은 REQ-1630~1633이다(차이와 안전장치를 하지 않음, 역할과 목록, 서버 시작 때 정리, 한도 플래그).
- 시험: 마이그레이션과 스키마 수명, 소스와 서버 단위 동시 한도, 쓸어 내기(`pgingest`); 읽기, KG 불변(전체 DB 지문 비교), 실제 실행과 겹침, 중단과 정리, 한도(`cmd/praxium`); 길과 권한과 오류 매핑(`httpapi`).
- 남은 것: KG 비교와 안전장치(결정 4), `possible_overlaps`(ADR-0242), 증분 읽기.
