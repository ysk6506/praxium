---
title: ADR-0200 소스 쪽의 남은 요구 — 입력 폴더, 샘플 통계와 후보, 줄 템플릿, 샘플 소스, 한도, -credential, 구조 검사, 소스 읽기 답
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/inb_folder_test.go
  - backend/cmd/praxium/inb_inbox_test.go
  - backend/cmd/praxium/crd_credential_test.go
  - backend/cmd/praxium/sops_secretmissing_test.go
  - backend/cmd/praxium/smp_sample_test.go
  - backend/internal/httpsource/dsb_limits_test.go
  - backend/internal/ingest/rwl_limit_test.go
  - backend/internal/ingest/rdp_postread_test.go
  - backend/internal/ingest/lns_lines_test.go
  - backend/internal/ingest/colstats_test.go
  - backend/internal/ingest/suggest_test.go
  - backend/internal/ingestsvc/dsc_caps_test.go
  - backend/internal/httpapi/srv_view_test.go
  - backend/internal/ingestcheck/boundary_test.go
  - backend/internal/pgingest/ledger_test.go
touches_protected:
  - docs/design-docs/adr/**
  - harness/config/architecture.yaml
  - docs/product-specs/requirements-ingestion.md
updates_docs:
  - docs/guides/ingest-definitions.md
  - docs/design-docs/sources-and-adapters.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-ingestion-usability.md
decision_hash: 0609fdd448a44e6a
amended_by:
  - adr: "0205"
    what: 결정 10이 미룬 REQ-478(한 매핑이 여러 소스를 가리키는 일)을 한다
---
# ADR-0200 소스 쪽의 남은 요구 — 입력 폴더, 샘플 통계와 후보, 줄 템플릿, 샘플 소스, 한도, -credential, 구조 검사, 소스 읽기 답

## 맥락

ADR-0058이 정한 소스 쪽 요구 가운데 새 흐름(ADR-0086)에 아직 없던 것이 남았다. 파일 소스는 경로를 정의에 적고 서버가 여는 경로를 막을 길이 없었고, 샘플을 보고 매핑을 만드는 사람을 돕는 통계와 후보가 없었으며, 표가 아닌 텍스트 파일을 읽을 길과 연결해 볼 샘플 소스가 없었다. 한도와 `-credential`은 일부만 있었고 새 흐름은 데이터셋마다 행 수 한도와 실행 기록 정리가 없었다. 이 결정은 이것들을 한 번에 정한다.

## 결정

1. **입력 폴더(REQ-447, REQ-444).** 서버(`api serve -source-ingestion`)와 `ingest run`이 같은 `-source-inbox <폴더>`를 가진다. 파일 소스의 정의는 `connection.files`에 데이터셋 id와 파일 이름의 짝만 적는다. 이름은 한 글자도 경로가 아니다(구분자, `..`, 제어 문자, 빈 이름, 너무 긴 이름은 정의 오류 `source.connection.file_name`, 이름이 정의에 없는 데이터셋을 가리키면 `source.connection.file_dataset`). 파일은 `os.Root`로 열어 폴더 밖으로 나가는 링크를 따르지 않고, 연 뒤에 보통 파일인지 확인하며, 읽는 동안 크기나 수정 시각이 바뀌면 불완전한 수집이다. 입력 폴더는 데이터 폴더, 마스터 키가 있는 폴더와 겹치지 않아야 하고(실제 위치로 견준다) 시작할 때 위치를 출력한다. `-input`이 있으면 `-input`이 이긴다. 어댑터는 `GET /v1/adapters`에서 `runs_on_server: true`, `connection_fields: [files]`로 보인다. 개발 모드와 `local`의 기본값, `local`의 키 위치, 실행과 정의를 쓰는 경로는 이 결정에서 하지 않는다: 1차 클로즈드 베타의 `local`은 읽기만 하고 소스를 실행하지 않는다(ADR-0139). `-source-ingestion`의 기본은 모든 모드에서 꺼짐으로 둔다.
2. **샘플의 통계와 후보(REQ-227, REQ-440, REQ-654).** 소스 탐색의 샘플 답(`POST /v1/sources/{source_id}:introspect`)에 컬럼마다 통계(`stats`: 채워진 수, 빈 수, 서로 다른 값의 수, 가장 짧고 긴 길이, 숫자와 시각으로 읽히는 비율)와 `key_candidates`(모든 행에 채워져 있고 서로 다른 컬럼)를 더한다. 값은 싣지 않고 수만 싣는다(마스킹한 샘플의 값은 이미 마스킹되어 있다). `GET /v1/sources/{source_id}/dataset-candidates`는 소스 탐색이 알려 준 이름들(테이블, 경로)에서 고정된 이름 규칙으로 데이터셋 후보와 이름 기반의 컬럼 제안만 낸다. 소스의 값은 읽지 않는다. 연결 확인(`:check`)이 첫 페이지를 실제로 읽는다는 것과 미리 읽기가 마스킹된 값만 보인다는 것(REQ-654, REQ-440)은 이미 있던 동작을 시험으로 고정했다. 서버가 저장한 원본 레코드로 하는 정의 미리 보기(REQ-446의 나머지)는 이 결정에서 하지 않는다(8절).
3. **데이터셋의 행 수 한도(REQ-656)와 실행 기록 정리(REQ-494).** `limits.max_dataset_rows`(기본 5천만, 위쪽 한계 20억)를 새 흐름의 받는 단계가 데이터셋마다 센다. 넘으면 그 데이터셋은 불완전한 수집이고 아무것도 쓰지 않으며 사라진 행으로 세지 않는다. 설정을 바꾸면 한도를 바꾸는 변경으로 분류한다(`change.go`의 `classLimit`). 실행을 열 때(`pgingest.openIn`) 소스마다 가장 최근 50개 실행만 남기고 나머지는 실행 기록과 문제 샘플까지 지운다(`ingest.RunsKept`). 지우는 일은 돌고 있는 실행과 그 실행을 가리키는 현재 값에는 닿지 않는다.
4. **HTTP의 한도와 검사(REQ-411, REQ-412, REQ-488).** 메서드는 `GET`과 `POST`만이고, `POST`로 읽은 데이터셋은 실행 보고의 데이터셋 줄에 `post_read: true`(출력은 `read_with=POST`)로 남는다. 경로, 헤더 거절 목록, 같은 출처의 다음 주소, 리디렉션 거절은 이미 있던 것을 시험으로 고정했다. 데이터셋 전체의 바이트(`connection.max_dataset_bytes`)와 실행 전체의 시간(`connection.max_run_seconds`)을 더했다. 둘 다 넘으면 응답 하나가 크기 한도를 넘는 설정 오류와 달리 불완전한 수집이다. 두 값은 `limit`로 분류한다.
5. **명령줄의 `-credential`(REQ-441).** `ingest run -credential <시크릿 id>.<필드>=<파일>`(필드는 `token`, `username`, `password`)는 시크릿 저장소 없이 그 실행에서만 값을 쓴다. 값은 파일에서만 받고(명령줄에 값을 적으면 거절), 소스가 이름 짓지 않은 시크릿이나 모르는 필드는 읽기 전에 거절한다. 어떤 출력과 오류에도 값이 나오지 않고 시크릿 id만 나온다. 저장된 시크릿을 쓰는 서버는 이전과 같다.
6. **구조 검사(REQ-442, REQ-486).** 어댑터는 `cmd/praxium`의 `readerOpeners` 등록표 한 곳에서 이름으로 열린다(`file`, `http`, `postgres`). 조립부 밖의 단위는 다른 어댑터를 가져오지 않고, 핵심은 어댑터를 가져오지 않으며, 시크릿 열기는 `secrets.Opener` 한 길이라는 것을 `ingestcheck/boundary_test.go`가 소스로 확인한다(`harness/config/architecture.yaml`이 이미 가진 경계에 더한 시험이다. 이 시험은 소스 파일을 읽으려고 `os`를 쓰므로 `restricted_stdlib`의 `os`에 이 파일 하나만 더했다. 입력 폴더를 여는 코드(`os.Root`)도 파일 어댑터 단위가 아니라 조립부 `cmd/praxium`에 둔다).
7. **소스 읽기 답(REQ-485, ADR-0135).** `GET /v1/sources`와 `/{source_id}`는 접속 정보를 계속 싣지 않는다. 정의 전체는 정의 항목 읽기(`/v1/definition-items`)의 몫이고, 소스 답에는 정의의 리비전(`revision`, `ingest.SourceRevisionOf`)과 데이터셋별 `capabilities`(`full_read`, `incremental_read`, `post_read`)를 더한다. 요구사항 글의 `last_sync_run`은 코드와 계약에 있는 `last_run`으로 통일한다.
8. **줄 템플릿 파서(REQ-228).** 표가 아닌 텍스트 파일(로그, 고정된 모양의 출력)을 위해 파서 `lines`와 데이터셋 필드 `line_template`를 더한다. 템플릿은 글자 그대로의 글에 값 자리 `{이름}`(아무 글), `{이름:word}`(공백 없는 글), `{이름:number}`(부호와 소수점이 있는 수)를 둔 한 줄의 모양이다. 템플릿의 공백은 공백 문자 한 번 이상, `{{`와 `}}`는 글자 `{`와 `}`이다. 템플릿은 처음과 끝이 붙은 하나의 RE2 정규식으로 컴파일해(길이 1000바이트, 자리 64개까지. 사이에 글이 없는 이웃한 두 자리와 같은 이름은 정의 오류) 줄의 길이에 비례하는 시간에 맞춘다. 컬럼의 `paths`는 자리의 이름이고 비우면 컬럼 이름이다. 빈 줄은 건너뛰고 모양이 안 맞는 줄(너무 긴 줄도)은 버리지 않고 읽을 수 없는 줄(`line_not_matching`)로 센다. "고정된 파서 목록으로 트리를 만든다"는 요구의 첫 걸음이다: 줄 단위가 아닌 트리(여러 줄에 걸친 장비 설정)는 이 결정의 몫이 아니다.
9. **샘플 소스(REQ-419).** `praxium sample-source`가 worldgen의 합성 세계(랙과 서버)를 셋으로 낸다. `serve`는 읽기만 하는 HTTP API(루프백 주소만. `POST /v1/oauth2/token`이 클라이언트 자격으로 토큰을 주고, `/v1/racks`는 페이지 번호와 `total`, `/v1/servers`는 본문의 `next`로 쓴다)이고, 클라이언트의 비밀은 `-secret-file`에 무작위로 만들어(0600) 출력하지 않는다. `sql`은 테이블과 행과 읽기만 되는 역할을 만드는 문장을 내고, 역할의 비밀번호는 쓰지 않는다. `definitions http-source|postgres-source|mapping`은 두 소스가 같은 데이터셋 id와 컬럼을 가져 하나의 매핑으로 읽히는 정의의 예시를 낸다. 코드는 `cmd/praxium`에 둔다: 네트워크 표준 라이브러리는 조립부에만 허용되므로 새 단위를 만들지 않았다.
10. **한 매핑이 여러 소스를 가리키는 일(REQ-478)은 하지 않는다.** 지금 계획은 (소스, 매핑) 쌍마다 만들어지고, 식별, 다시 계산, 링크 단계가 계획의 소스 하나의 원본 레코드를 읽는다. 다른 소스의 데이터셋을 가리키려면 계획이 소스를 여럿 알고, 영향 집합과 다시 계산이 그 소스들의 원본 레코드를 함께 읽고, 한 번도 수집하지 않은 소스의 값을 문제가 아니라 "아직 수집하지 않음"으로 세는 일이 모두 같이 바뀐다. 소스 사이의 부모와 자식은 문맥 키의 미해결로 푼다(REQ-638, REQ-645)는 길이 그대로 있다. 따로 한 결정으로 한다.

## 이유와 대안

- **파일 경로를 정의에 두고 서버가 경로를 검사하는 길**은 정의를 쓰는 사람이 서버의 아무 파일이나 고르는 길이 된다. 이름만 받고 한 폴더에서 `os.Root`로 여는 길이 경계를 한 곳에 둔다.
- **샘플 통계에 값의 예를 싣는 길**은 마스킹이 샘플의 필드 이름에만 걸려 있어서 새는 곳이 늘어난다. 수만 싣는다.
- **줄 템플릿을 정규식 그대로 받는 길**은 정의를 쓰는 사람이 정규식의 모양에 묶이고 되돌려 맞추기의 위험을 정의에 들인다. Go의 정규식은 RE2이라 시간은 줄의 길이에 비례하지만, 쓰는 사람이 읽기 쉬운 `{이름}` 모양이 더 낫다.
- **샘플 소스를 새 어댑터 단위로 두는 길**은 구조 계약(`architecture.yaml`)과 ARCHITECTURE.md의 표를 바꾸어야 하는데 코드가 작고 조립부 밖에서 쓰이지 않는다. 조립부에 둔다.

## 결과

- 파일 소스를 쓰는 서버는 입력 폴더가 있어야 하고, 정의의 파일 이름이 폴더 안의 보통 파일이어야 한다. 기존의 `-input`은 그대로 동작한다.
- `lines` 파서의 데이터셋은 `ingest inspect`가 초안을 만들지 못한다(템플릿은 사람이 쓴다).
- 새 마이그레이션은 없다.
