---
title: ADR-0256 REST로 사용자 읽기와 역할 변경과 다시 켜기, 서비스 계정 토큰 교체, 받는 웹훅 키, 호환 읽기, 원본 레코드 읽기를 하고 남은 계획 경로를 나눈다
kind: decision
status: active
enforced_by:
  - backend/internal/identity/wfb_access_test.go
  - backend/internal/httpapi/wfb_access_rest_test.go
  - backend/internal/ingest/wfb_masking_test.go
  - backend/internal/pgingest/wfb_raw_test.go
  - backend/cmd/praxium/wfb_e2e_test.go
  - backend/cmd/praxium/wfb_compat_test.go
  - backend/cmd/praxium/wfb_hooks_test.go
  - backend/internal/cli/wfb_cli_test.go
touches_protected:
  - docs/design-docs/adr/0044-built-in-authentication-with-access-tokens.md
  - docs/design-docs/adr/0107-receiving-webhooks-entrance-receive-only-keys-and-limits.md
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/secrets-receive-only-keys.md
  - docs/guides/operate-the-server.md
  - docs/guides/connect-agents.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-operations.md
amends:
  - adr: "0044"
    what: 사용자를 비활성화한 뒤 REST로 다시 켤 수 있고, 서비스 계정의 토큰을 교체하며, 사용자의 역할을 REST로 바꾼다
  - adr: "0107"
    what: 받는 웹훅의 키를 명령줄 말고 REST로도 발급하고 읽고 교체하고 폐기한다
decision_hash: c0ad081682a3576b
---
# ADR-0256 REST로 사용자 읽기와 역할 변경과 다시 켜기, 서비스 계정 토큰 교체, 받는 웹훅 키, 호환 읽기, 원본 레코드 읽기를 하고 남은 계획 경로를 나눈다

> 제품이 지원하는 기능은 REST로 끝까지 된다. 이 결정은 그 원칙의 둘째 묶음(W5b)이다. 첫째 묶음(KG 만들기와 지우기, 해시 키 옮기기 작업, 파일 올리기, 실행 다시 하기와 소스 일시 정지, 변경 묶음 제안)은 W5a(ADR-0254)가 한다. 이 결정은 W5a가 하는 일을 하지 않고, 같은 처리기를 건드리지 않는다. 계약은 더하기만 한다(깨는 변경이 없다).

## 맥락

운영자가 REST만으로 설치를 끝까지 운영할 수 없는 곳이 남아 있다.

1. **접근 제어.** 사용자를 만들고 끌 수는 있지만 한 사람을 읽을 수 없고, 역할을 바꾸려면 사용자를 다시 만들 수 없어 방법이 없고, 끈 사용자를 다시 켤 수 없다(ADR-0044는 "API로는 되돌릴 수 없다"고 했다). 서비스 계정의 토큰은 새로 발급하고 옛것을 폐기하는 두 걸음뿐이라, 보내는 쪽을 바꾸는 동안 끊긴다. 계획 목록에 `POST /v1/system-accounts/{account_id}:rotate-token`만 올라 있다.
2. **받는 웹훅 키.** 키의 발급, 교체, 폐기는 서버 기계의 `praxium secret webhook-*` 명령(데이터 폴더의 파일)으로만 된다(ADR-0107). REST로는 목록도 없다.
3. **호환 읽기.** 이 빌드를 앞 릴리스로 되돌릴 수 있는지는 `praxium version --compat`(빌드만 읽는다)로만 알 수 있고, 돌고 있는 서버에게 물을 수 없다.
4. **원본 레코드.** 수집해 둔 원본 레코드(소스가 준 줄)를 읽는 길이 없다. 안에 든 값은 소스의 값이라 민감 등급과 마스킹과 범위를 그대로 지켜야 한다. 마스킹으로 내용을 지우는 `POST /v1/kgs/{kg}/raw-record-masks`는 있지만, 무엇이 가려지고 왜 가려지는지를 읽는 길이 없다.
5. **계획 경로 88개.** 계획 목록(`planned/routes.json`)에 이름만 있는 경로가 88개(이 결정이 하나를 구현해 빠지기 전에는 89개) 남아 있고, 어느 것이 이번 릴리스에 들어오고 어느 것이 알려진 한계인지 어디에도 적혀 있지 않다.

## 결정

### 결정 1. 접근 제어: 사용자 한 건 읽기, 역할 변경, 다시 켜기, 서비스 계정 토큰 교체

모두 `admin`이 하고(access-control 4절: "권한을 부여하고 회수한다, 서비스 계정을 설정한다"), 모두 감사 기록에 남긴다. 새 경로는 W4의 규칙을 따른다(`data`와 `meta`, 오류 본문, 429, 단건과 목록의 ETag, 변경은 `Idempotency-Key`나 `If-Match`).

1. `GET /v1/users/{user_id}`: 사용자 한 건(`id`, `display_name`, `description`, `roles`, `state`, `created_at`, `created_by`, `disabled_at`, `external`(로그인 제공자가 관리하는 사람인가), `etag`)과 `ETag` 머리글, `meta.allowed_actions`.
2. `PATCH /v1/users/{user_id}`: 본문 `{roles, reason}`로 역할을 통째로 바꾼다. `If-Match`가 필요하다(없으면 428, 다르면 412 `current_etag`). **등급**: 위험 등급 R0~R3는 정의 항목의 후보 차이에서 계산하는 값이라(definitions-at-agent-scale 6절) 역할 변경에는 없다. 접근 제어 문서가 정한 것은 "부여와 회수는 `admin`만 하고 모두 감사에 남는다"이므로 그것이 이 변경의 등급이다. 그 위에 승인 규칙의 정신을 넣는다. 자기가 수정한 것을 자기가 승인할 수 없는 규칙(`admin`에게도 같고 `solo_approval`을 켠 배포만 다르다)에 맞춰 **자기 역할은 자기가 바꾸지 못한다**(`solo_approval`이 켜진 배포만 허용하고 감사에 `solo_approval`을 표시한다). 마지막 관리자에게서 `admin`을 빼는 변경은 거절한다(끄기와 같은 규칙). 로그인 제공자(SSO)가 역할을 정하는 사람은 거절한다(다음 로그인이 덮어쓰기 때문이다). 서비스 계정의 `ingester`는 사람에게 주지 못하고 사람의 `admin`은 서비스 계정에 주지 못하는 기존 검사를 그대로 쓴다. 이 사용자의 토큰은 역할이 줄면 그 순간 같이 준다(토큰의 역할은 소유자의 현재 역할과의 교집합이다, 변경 없음). `reason`은 필수이고 감사 기록에 변경 전과 후의 역할과 같이 남는다.
3. `POST /v1/users/{user_id}:enable`: 끈 사용자를 다시 켠다. 이미 켜져 있으면 그대로 200이다. **다시 켜면서 그 사용자가 가졌던 모든 토큰을 폐기한다**: 끌 때 막았던 토큰이 켜는 순간 되살아나지 않게 한다(잃어버린 토큰의 부활을 막는다). 되살린 사람은 `POST /v1/tokens`로 새 토큰을 받는다. 감사에 폐기한 토큰 수를 남긴다.
4. `POST /v1/system-accounts/{account_id}:rotate-token`: 본문 `{token_id, grace_seconds, expires_in_days, description}`. 계정이 가진 쓸 수 있는 토큰 하나를 새 토큰으로 바꾼다. 새 토큰은 옛 토큰의 역할과 설명을 이어받고 이 응답에 **한 번만** 값이 보인다(201). 옛 토큰은 **유예 기간**(`grace_seconds`, 기본 86400, 0부터 604800까지)만 더 쓸 수 있고, 그 뒤에는 기존의 만료와 같은 길로 거절된다(`access_token_expired`). 유예가 0이면 바로 멈춘다. 옛 토큰의 만료가 이미 그보다 이르면 그 만료를 지킨다(유예가 만료를 늘리지 않는다). 옛 토큰에 `replaced_by`와 `rotated_at`이 남아 목록에서 보이고, 이미 교체했거나 폐기했거나 만료한 토큰은 409이다. 값은 로그, 오류, 감사, 응답 어디에도 다시 나오지 않는다(감사는 토큰 id와 유예 끝나는 시각만 쓴다).

### 결정 2. 받는 웹훅 키를 REST로 한다

키는 소스의 정의에 선언한 웹훅(`webhooks[]`)마다 하나이고(ADR-0107), 서버가 만들고 값은 만들 때 한 번만 보인다. 경로는 소스 밑에 둔다(키의 id는 소스와 웹훅의 해시라 사람이 읽을 수 없고 웹훅 id를 되찾을 수 없기 때문이다).

- `GET /v1/sources/{source_id}/webhook-keys`: 그 소스의 선언된 웹훅마다 한 줄(`webhook_id`, `proof`(선언의 증명 방식), `state`(`not_issued`, `active`), `version`(쓰는 버전), `versions[]`(번호, 만든 때, 폐기한 때)). 값은 없다. 선언은 있는데 키가 없는 웹훅도 나온다.
- `POST /v1/sources/{source_id}/webhook-keys`: 본문 `{webhook_id}`. 증명 방식은 선언을 따르므로 본문에 없다. 201이고 `secret`(값)이 한 번 보인다. 이미 키가 있으면 409(교체하라는 안내).
- `GET /v1/sources/{source_id}/webhook-keys/{webhook_id}`: 한 건.
- `POST /v1/sources/{source_id}/webhook-keys/{webhook_id}:rotate`: 새 버전을 더하고 값을 한 번 보인다. 옛 버전은 폐기할 때까지 확인되어 보내는 쪽을 바꾸는 동안 끊기지 않는다(ADR-0107 그대로).
- `POST /v1/sources/{source_id}/webhook-keys/{webhook_id}/versions/{version}:retire`: 한 버전을 폐기한다.
- `DELETE /v1/sources/{source_id}/webhook-keys/{webhook_id}`: 키를 모든 버전과 함께 없앤다(폐기). `If-Match`가 필요하다.

권한은 소스 접속 시크릿과 같다(access-control 10-3): 바꾸는 일은 `operator`와 `admin`, 메타 정보는 `auditor`도 읽는다. 서버는 웹훅 키 파일(마스터 키와 다른 파일)이 있어야 하고, 없으면 처음 발급할 때 서버가 만든다(`key_file_created: true`로 알려 백업하게 한다. 파일의 위치는 응답에 싣지 않는다). 웹훅 키는 서버를 시작하는 플래그가 가리키는 데이터 폴더에 있다.

### 결정 3. 호환 읽기는 `GET /v1/server-info`의 구역이다

`GET /v1/server-info/compat` 경로를 새로 만들지 않고 `server-info` 답에 `compat` 구역(`formats`, `standard_model_hash`, `releases[]`(`version`, `back`(`can_go_back`, `needs_backup`), `raised[]`, `changed[]`))을 더한다. 이유 셋. (1) `server-info`의 존재 이유가 이미 "업그레이드와 되돌림에 드는 값을 말한다"(ADR-0214)이고 읽는 사람(운영자)과 권한(`operator`, `admin`)이 같다. (2) 한 번 읽어 "이 서버의 숫자(빌드와 데이터베이스)와 이 빌드를 어느 릴리스로 되돌릴 수 있는가"를 같이 본다. (3) 계약의 경로 이름 규칙(API002)은 복수 명사를 요구하고 `compat`은 그것이 아니라서 새 경로는 이름 규칙의 예외 목록을 늘리거나 어색한 복수형을 만들어야 한다. 계산은 명령줄 `version --compat`이 쓰는 함수 그대로이고(`compatOf`), 명령줄의 `--json` 출력과 REST의 `compat` 구역은 같아야 한다.

### 결정 4. 원본 레코드 읽기와 마스킹 목록

- `GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records`: 수집해 둔 원본 레코드의 쪽(키 순서, `cursor`). 줄마다 `key`, `fate`(`used`, `problem`, `filtered`, `unused`), `declaration`(`current`: 지금 선언으로 읽는 줄, `earlier`: 선언이 바뀌기 전에 받은 줄이라 값을 칸에 맞추지 않는다), `content`(`present`, `removed`(관리자가 `raw-record-masks`로 내용을 지웠다)), `fields[]`(`name`, `masked`, `value`, `reason`).
- `GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks`: 데이터셋의 칸마다 지금 호출자에게 가려지는지와 이유(`name`, `sensitivity`, `masked`, `reason`).
- **마스킹 규칙은 새로 만들지 않고 소스 샘플의 규칙(ADR-0213, `ingest.Dataset.ColumnShown`) 하나를 쓴다.** 정의가 `open`으로 선언한 칸만 값이 보이고, 선언이 없는 칸은 그 데이터셋이 어느 칸도 선언하지 않았을 때(초안)만 보이고, 이름이 비밀 모양인 칸(`password`, `token` 같은 낱말)은 늘 가려진다. 이유는 닫힌 목록이다: `sensitivity_above_limit`(선언한 등급이 `open`이 아니다), `undeclared_column`(다른 칸이 선언돼 있는데 이 칸은 선언이 없다), `secret_name`(이름이 비밀 모양), `redacted_at_intake`(정의의 `redact` 규칙이 받을 때 지운다). 내용이 지워진 줄은 칸 값을 주지 않고 `content: removed`이다.
- **권한과 행 범위는 읽기 입구와 같은 판정(access-control 7-6, 7-8)이다.** 호출자는 그 소스의 범위(`inspect_sources`: `editor`, `operator`, `admin`)에 있어야 하고, KG를 통째로 읽을 수 있어야 한다(`record-problems`와 같은 검사: 타입이나 행 조건으로 좁은 부여는 `permission.not_in_scope` `no_whole_read`). 원본 줄을 객체 하나하나로 되짚어 행 조건을 가를 수 없어서, 좁은 호출자에게는 **일부 줄이 아니라 아무 줄도 주지 않는다**(숨겨진 줄이 새는 일이 없다). 범위 밖 소스나 부여가 닿지 않는 KG는 없는 것과 같은 404이다. 읽을 때마다 감사 기록에 `read_raw_data`(어느 소스와 데이터셋, 몇 줄, 값은 없음)를 남긴다. 알려진 한계: 행 조건이 있는 부여로는 원본을 읽지 못한다(줄을 객체와 이어 가르는 일은 나중).

### 결정 5. 명령줄과 REST는 같은 코드를 부른다

- 웹훅 키: 서버의 REST 처리와 `praxium secret webhook-*` 명령이 같은 함수(`hookOps`: 발급, 교체, 폐기, 삭제, 목록)를 부른다. 두 길은 같은 데이터 폴더의 같은 파일과 같은 잠금을 쓴다. 명령줄은 서버가 없는 첫 설치와 서버 기계에서 쓰고, 서버가 도는 동안에도 같은 결과이다. 클라이언트 명령 `praxium admin webhook-key list|issue|rotate|retire|revoke`가 REST를 부른다.
- 접근 제어: `praxium admin user show|set-roles|enable`과 `praxium admin account rotate-token`이 새 경로를 부른다(`admin user list|create|disable`처럼).
- 호환: `praxium version --compat`과 REST의 `compat` 구역이 같은 함수를 쓴다.
- 원본 읽기: 명령줄 `praxium kg raw-records <소스> <데이터셋> [--kg] [--masks] [--limit] [--all]`이 REST를 부른다(`ingest`는 서버를 묻지 않는 로컬 명령이라 서버를 부르는 `kg` 밑에 둔다).

### 결정 6. 남은 계획 경로를 나눈다

계획 목록의 88개(구현해 뺀 `system-accounts/{account_id}:rotate-token` 하나를 뺀 값)를 둘로 나눈다. **이번 릴리스에 들어옴**은 W5a와 W5b가 구현하는 것이고, **알려진 한계**는 이번 릴리스에 없다. 알려진 한계는 릴리스 노트에 묶음으로 싣는다. 아래 표가 원본이다(계획 목록 `planned/routes.json`은 그대로 두고 구현한 것만 뺀다. 이 결정이 구현해서 뺀 것은 `POST /v1/system-accounts/{account_id}:rotate-token`이다). W5a 항목은 W5a 계획(소스 일시 정지·재개, 파일 올리기)을 따른 것이고 경로 이름이 다르면 W5a의 것이 맞다.

### 결정 7. 완료의 모양과 REST 밖의 예외

- 기능마다 "REST만으로, 아무것도 없는 데서, 끝에서 끝까지" 시험이 있다(아래 표). 시험은 실제 서버를 PostgreSQL 위에 세우고 HTTP로만 부르며, 역할을 달리한 부정 시험(403의 `held_roles`, `required`, `missing`)을 넣는다.
- **REST 밖의 예외**는 아래 셋뿐이다.
  1. **첫 관리자**: 서버가 시작하기 전에 서버 기계에서 `praxium admin bootstrap`으로 만든다. 사용자가 하나도 없는 서버를 REST로 부를 방법이 없기 때문이다.
  2. **토큰 복구(ADR-0044)**: 모든 관리자의 토큰을 잃었을 때 서버 기계에서 `praxium admin issue-token`으로 다시 낸다. 서버가 열려 있어도 데이터베이스 저장소는 잠금이 없어 된다.
  3. **서버를 시작하는 플래그**: 저장소, 주소, 인증 방식, 데이터 폴더, 마스터 키 파일(`-secrets-key-file`)과 웹훅 키 파일(`-webhook-key-file`, 이 결정이 더한 플래그)의 위치, `-source-ingestion` 같은 기능 켜기. 서버가 시작하기 전에 정해야 하는 것이라 REST로 바꿀 수 없다.

  웹훅 키 파일과 마스터 키 파일을 서버 기계에 두는 일(파일을 백업하고 지키는 일)은 운영자의 일이고, 키의 값을 발급하고 바꾸는 일은 REST로 된다.

## 진입점 표

읽는 쪽은 REST(계약), 명령줄(`praxium`), 웹 화면(`apps/web`), MCP(`/mcp`, 읽기 전용이라 이 기능들은 해당 없음, ADR-0141)이다. 웹 화면은 이번에 새 화면을 만들지 않는다: 이 기능들을 맡은 화면(사용자, 웹훅 키, 원본 레코드)이 아직 없고, 화면은 기능을 확인하는 수준(AGENTS.md)이라 계약에서 만든 호출 코드(`pnpm web:gen-api`)만 갱신한다.

| 기능 | REST | 명령줄 | 웹 화면 | MCP | 하는 일 |
|---|---|---|---|---|---|
| 사용자 한 건 읽기 | `GET /v1/users/{user_id}` | `admin user show <id>` | 없음 | 없음 | 사용자 한 건과 ETag |
| 역할 변경 | `PATCH /v1/users/{user_id}` | `admin user set-roles <id> --role ... --reason ...` | 없음 | 없음 | 역할을 통째로 바꿈(`If-Match`, 이유 필수, 감사) |
| 다시 켜기 | `POST /v1/users/{user_id}:enable` | `admin user enable <id>` | 없음 | 없음 | 끈 사용자를 켜고 옛 토큰을 모두 폐기 |
| 서비스 계정 토큰 교체 | `POST /v1/system-accounts/{account_id}:rotate-token` | `admin account rotate-token <id> --token-id ... --grace-seconds ...` | 없음 | 없음 | 새 토큰을 한 번 보이고 옛 토큰은 유예 뒤 멈춤 |
| 웹훅 키 발급 | `POST /v1/sources/{source_id}/webhook-keys` | `admin webhook-key issue`, 서버 기계: `secret webhook-issue` | 없음 | 없음 | 키 값을 한 번 보임 |
| 웹훅 키 읽기 | `GET .../webhook-keys`, `GET .../webhook-keys/{webhook_id}` | `admin webhook-key list` | 없음 | 없음 | 값 없는 메타 |
| 웹훅 키 교체 | `POST .../webhook-keys/{webhook_id}:rotate` | `admin webhook-key rotate`, `secret webhook-rotate` | 없음 | 없음 | 새 버전, 옛 버전은 폐기까지 유효 |
| 웹훅 키 버전 폐기 | `POST .../versions/{version}:retire` | `admin webhook-key retire`, `secret webhook-retire` | 없음 | 없음 | 한 버전을 쓰지 못하게 함 |
| 웹훅 키 없애기 | `DELETE .../webhook-keys/{webhook_id}` | `admin webhook-key revoke`, `secret webhook-delete` | 없음 | 없음 | 키 전체를 없앰 |
| 호환 읽기 | `GET /v1/server-info`의 `compat` | `version --compat [--json]` | 없음 | 없음 | 앞 릴리스로 되돌릴 수 있는가 |
| 원본 레코드 읽기 | `GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records` | `kg raw-records` | 없음 | 없음 | 가려진 칸과 함께 원본 줄 |
| 마스킹 목록 | `GET .../datasets/{dataset_id}/field-masks` | `kg raw-records --masks` | 없음 | 없음 | 칸마다 가려지는지와 이유 |

## 완료 시험

접근 제어와 호환은 `backend/cmd/praxium/wfb_e2e_test.go`와 `wfb_compat_test.go`에, 웹훅 키와 원본 레코드는 `backend/cmd/praxium/wfb_hooks_test.go`에 있고(실제 서버, PostgreSQL, HTTP만, 첫 관리자만 `admin bootstrap`) 각 기능에서 부정 시험 하나 이상을 같이 둔다.

| 기능 | "REST만으로, 아무것도 없는 데서, 끝에서 끝까지" |
|---|---|
| 읽기, 역할 변경, 다시 켜기 | 관리자 토큰으로 사용자를 만들고 토큰을 내고(`POST /v1/users`, `POST /v1/tokens`) → 그 사용자는 `GET /v1/users`에서 403(`held_roles`, `required`, `missing`) → 관리자가 `GET /v1/users/{id}`로 읽고 → `PATCH`로 역할을 바꾸고(`If-Match` 없으면 428, 옛 값이면 412, 자기 자신이면 409, 마지막 관리자는 409) → 바뀐 역할로 사용자의 토큰이 새 일을 하고 → `:disable` 뒤 토큰이 401 → `:enable` 뒤 옛 토큰은 폐기되어 401이고 새 토큰은 통한다. 감사 기록에 변경 줄이 있고 값이 없다 |
| 토큰 교체 | 서비스 계정을 만들고 토큰을 내고 → `:rotate-token`(유예 3600) → 새 토큰과 옛 토큰이 둘 다 통하고 → 유예 0으로 다시 교체하면 옛 토큰은 바로 401 → 같은 토큰을 또 교체하면 409 → 감사에 토큰의 값이 없다. 유예 끝(시각 이동)은 신원 단위 시험이 가짜 시계로 본다 |
| 웹훅 키 | 소스 정의에 웹훅을 선언하고(`POST /v1/source-definitions`) → 목록에 `not_issued` → 발급(값 한 번) → 목록과 한 건에 값이 없다 → 교체 → 옛 버전 폐기 → 없애기 → 다시 `not_issued`. `viewer`는 403, 다른 소스의 `operator`는 읽지 못한다 |
| 호환 읽기 | `GET /v1/server-info`의 `compat`이 `version --compat --json`과 같다. `viewer`는 403 |
| 원본 레코드와 마스킹 목록 | 소스와 매핑을 REST로 만들고(`POST /v1/source-definitions`, `POST /v1/mapping-definitions`) → 실행(`POST /v1/sync-runs`)이 끝나기를 기다린 뒤 → 부여가 없는 `operator`는 열린 칸만 읽고 `restricted`와 `confidential` 칸은 `sensitivity_above_limit`, 비밀 모양 이름의 칸은 `secret_name`, 선언이 없는 칸은 `undeclared_column`으로 가려진다 → `confidential`까지 부여받은 `operator`는 선언한 칸을 읽되 비밀 모양 이름의 칸과 선언 없는 칸은 계속 가려진다 → 마스킹 목록이 같은 칸을 같은 이유로 말한다 → 행 조건이 있는 부여는 `no_whole_read`, `viewer`는 403, 없는 소스와 KG와 데이터셋은 404, 쪽 나누기의 커서, 감사에 `read_raw_data`가 있고 값은 없다. 내용을 지운 줄(`removed`)과 이전 선언의 줄은 저장소 시험(`pgingest`)이 본다 |

## 알려진 한계 목록 (릴리스 노트용)

아래 88줄이 계획 목록에 있는 경로의 전부다. **W5a**는 이번 릴리스에 W5a가 넣고, **알려진 한계**는 이번 릴리스에 없다. 알려진 한계마다 지금 쓸 수 있는 길을 적었다. 이번 릴리스의 알려진 한계 가운데 이 결정이 새로 만든 것은 둘이다. (1) 받는 웹훅의 입구(`:receive`)는 서버가 열지 않는다: 키는 REST로 관리하지만 그 키를 확인하는 입구는 다음이다. (2) 행 조건이 있는 부여로는 원본 레코드를 읽지 못한다.

| 경로 | 분류 | 설명과 지금 쓸 수 있는 길 |
|---|---|---|
| `POST /v1/agent-runs/{agent_run_id}/reverts` | 알려진 한계 | 에이전트 실행 하나가 만든 병합을 한꺼번에 되돌리는 일은 없다. 제안 하나의 변경과 정의 세트는 `POST /v1/definition-sets/{set_no}/restores`로 되돌린다 |
| `POST /v1/alerts/{alert_id}:hand-over` | 알려진 한계 | 알림을 다른 사람에게 넘기는 일은 없다. 확인과 묵음은 있다 |
| `POST /v1/blocked-items/{id}:resolve` | 알려진 한계 | 막힌 일을 풀어 주는 경로는 없다. 막힌 이유는 각 경로의 오류가 말하고, 풀이는 그 경로에서 한다 |
| `POST /v1/branches/{branch_id}/conflicts/{conflict_id}:resolve` | 알려진 한계 | 브랜치를 최신으로 맞추기, 충돌 풀기, 타입 합치기와 승격은 없다. 브랜치는 만들고 항목을 넣고 제안한다 |
| `POST /v1/branches/{branch_id}/type-merges` | 알려진 한계 | 브랜치를 최신으로 맞추기, 충돌 풀기, 타입 합치기와 승격은 없다. 브랜치는 만들고 항목을 넣고 제안한다 |
| `POST /v1/branches/{branch_id}/type-promotions` | 알려진 한계 | 브랜치를 최신으로 맞추기, 충돌 풀기, 타입 합치기와 승격은 없다. 브랜치는 만들고 항목을 넣고 제안한다 |
| `POST /v1/branches/{branch_id}:align` | 알려진 한계 | 브랜치를 최신으로 맞추기, 충돌 풀기, 타입 합치기와 승격은 없다. 브랜치는 만들고 항목을 넣고 제안한다 |
| `GET /v1/catalog/defaults` | 알려진 한계 | 카탈로그 일부의 한 건 읽기와 기본값 읽기는 없다. 목록(`/v1/catalog/...`)은 있다 |
| `GET /v1/catalog/event-codes/{code}` | 알려진 한계 | 카탈로그 일부의 한 건 읽기와 기본값 읽기는 없다. 목록(`/v1/catalog/...`)은 있다 |
| `GET /v1/catalog/queries` | 알려진 한계 | 카탈로그 일부의 한 건 읽기와 기본값 읽기는 없다. 목록(`/v1/catalog/...`)은 있다 |
| `GET /v1/collectors` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `GET /v1/competency-questions` | 알려진 한계 | 역량 질문과 충족률 읽기는 없다 |
| `GET /v1/datasets` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `POST /v1/datasets/{dataset_id}:preview` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `POST /v1/definition-imports` | 알려진 한계 | 정의를 내보내고 들이는 경로, 정의 묶음 목록과 차이, 개요는 없다. 항목과 그 이력(`/v1/definition-items/...`)은 있다 |
| `GET /v1/definition-sets` | 알려진 한계 | 정의를 내보내고 들이는 경로, 정의 묶음 목록과 차이, 개요는 없다. 항목과 그 이력(`/v1/definition-items/...`)은 있다 |
| `GET /v1/definition-sets/{from}/diff/{to}` | 알려진 한계 | 정의를 내보내고 들이는 경로, 정의 묶음 목록과 차이, 개요는 없다. 항목과 그 이력(`/v1/definition-items/...`)은 있다 |
| `POST /v1/definition-sets/{set_no}/exports` | 알려진 한계 | 정의를 내보내고 들이는 경로, 정의 묶음 목록과 차이, 개요는 없다. 항목과 그 이력(`/v1/definition-items/...`)은 있다 |
| `GET /v1/definitions-overview` | 알려진 한계 | 정의를 내보내고 들이는 경로, 정의 묶음 목록과 차이, 개요는 없다. 항목과 그 이력(`/v1/definition-items/...`)은 있다 |
| `GET /v1/directory/subjects` | 알려진 한계 | 사람과 그룹 찾기, 담당자 모아 보기는 없다 |
| `GET /v1/expectations` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `GET /v1/feed-flows` | 알려진 한계 | 보류된 스트림을 풀고 버리는 경로는 없다 |
| `POST /v1/feed-flows/{id}:discard` | 알려진 한계 | 보류된 스트림을 풀고 버리는 경로는 없다 |
| `POST /v1/feed-flows/{id}:release` | 알려진 한계 | 보류된 스트림을 풀고 버리는 경로는 없다 |
| `GET /v1/feeds` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `GET /v1/kgs/{kg}/changes` | 알려진 한계 | 변경 순번으로 변경을 가져가는 경로는 없다. 이벤트(`/v1/events`)가 변동을 알린다 |
| `GET /v1/kgs/{kg}/completeness-declarations` | 알려진 한계 | 완전성 선언과 대기 중인 값을 읽는 경로는 없다 |
| `GET /v1/kgs/{kg}/graph-versions/{kg_version_id}` | 알려진 한계 | 확정 버전 한 건 읽기는 없다. 목록(`/v1/kgs/{kg}/graph-versions`)과 차이는 있다 |
| `GET /v1/kgs/{kg}/issues` | 알려진 한계 | 문제 목록과 "KG가 틀렸다" 알리기는 없다 |
| `POST /v1/kgs/{kg}/issues/{issue_id}:open-proposal` | 알려진 한계 | 문제 목록과 "KG가 틀렸다" 알리기는 없다 |
| `GET /v1/kgs/{kg}/links` | 알려진 한계 | 링크를 KG 단위로 찾고 한 건을 읽는 경로는 없다. 객체의 링크(`/objects/{id}/links`)는 있다 |
| `GET /v1/kgs/{kg}/links/{link_id}` | 알려진 한계 | 링크를 KG 단위로 찾고 한 건을 읽는 경로는 없다. 객체의 링크(`/objects/{id}/links`)는 있다 |
| `POST /v1/kgs/{kg}/objects/{object_id}/issue-reports` | 알려진 한계 | 문제 목록과 "KG가 틀렸다" 알리기는 없다 |
| `GET /v1/kgs/{kg}/pending-values` | 알려진 한계 | 완전성 선언과 대기 중인 값을 읽는 경로는 없다 |
| `POST /v1/kgs/{kg}/queries:changes` | 알려진 한계 | 변경 순번으로 변경을 가져가는 경로는 없다. 이벤트(`/v1/events`)가 변동을 알린다 |
| `POST /v1/kgs/{kg}/queries:competency` | 알려진 한계 | 역량 질문과 충족률 읽기는 없다 |
| `POST /v1/kgs/{kg}/queries:containment` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `POST /v1/kgs/{kg}/queries:exposure` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `POST /v1/kgs/{kg}/queries:paths` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `POST /v1/kgs/{kg}/queries:versions` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `GET /v1/kgs/{kg}/scopes` | 알려진 한계 | 저장해 둔 범위와 대량 읽기는 없다 |
| `POST /v1/kgs/{kg}/scopes` | 알려진 한계 | 저장해 둔 범위와 대량 읽기는 없다 |
| `DELETE /v1/kgs/{kg}/scopes/{scope_id}` | 알려진 한계 | 저장해 둔 범위와 대량 읽기는 없다 |
| `POST /v1/kgs/{kg}/scopes/{scope_id}/bulk-reads` | 알려진 한계 | 저장해 둔 범위와 대량 읽기는 없다 |
| `POST /v1/kgs/{kg}/serving-pins` | 알려진 한계 | 질의가 읽는 버전을 고정하는 경로는 없다 |
| `DELETE /v1/kgs/{kg}/serving-pins/{pin_id}` | 알려진 한계 | 질의가 읽는 버전을 고정하는 경로는 없다 |
| `GET /v1/master-keys` | 알려진 한계 | 마스터 키 목록, 다시 감싸기, 물리기는 서버 기계의 명령줄(`praxium secret`)에서 한다 |
| `POST /v1/master-keys/{key_id}:retire` | 알려진 한계 | 마스터 키 목록, 다시 감싸기, 물리기는 서버 기계의 명령줄(`praxium secret`)에서 한다 |
| `POST /v1/master-keys/{key_id}:rewrap` | 알려진 한계 | 마스터 키 목록, 다시 감싸기, 물리기는 서버 기계의 명령줄(`praxium secret`)에서 한다 |
| `GET /v1/object-types/{type_id}/feed-candidates` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기는 없다 |
| `GET /v1/object-types/{type_id}/feed-table` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기는 없다 |
| `GET /v1/object-types/{type_id}/usage` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기는 없다 |
| `GET /v1/ops/action-runs` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `GET /v1/ops/action-runs/{run_id}` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `POST /v1/ops/action-runs/{run_id}:approve` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `POST /v1/ops/action-runs/{run_id}:cancel` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `POST /v1/ops/action-runs/{run_id}:reject` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `GET /v1/ops/actions` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `POST /v1/ops/actions/{action}/runs` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `POST /v1/ops/actions/{action}:dry-run` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `POST /v1/ops/diagnose` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `GET /v1/ops/rollout` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태)은 없다 |
| `GET /v1/owners` | 알려진 한계 | 사람과 그룹 찾기, 담당자 모아 보기는 없다 |
| `POST /v1/parsers:probe` | 알려진 한계 | 샘플 문서로 파서를 시험하는 경로는 없다. 소스 탐색(`:introspect`)이 대신한다 |
| `GET /v1/proposals/{proposal_id}/checks` | 알려진 한계 | 제안의 검사 목록, 리버트 미리 보기, 리버트, 줄 세우기(`:enqueue`)는 없다. 승인과 병합과 닫기는 있다 |
| `GET /v1/proposals/{proposal_id}/revert-preview` | 알려진 한계 | 제안의 검사 목록, 리버트 미리 보기, 리버트, 줄 세우기(`:enqueue`)는 없다. 승인과 병합과 닫기는 있다 |
| `POST /v1/proposals/{proposal_id}/reverts` | 알려진 한계 | 제안의 검사 목록, 리버트 미리 보기, 리버트, 줄 세우기(`:enqueue`)는 없다. 승인과 병합과 닫기는 있다 |
| `POST /v1/proposals/{proposal_id}:enqueue` | 알려진 한계 | 제안의 검사 목록, 리버트 미리 보기, 리버트, 줄 세우기(`:enqueue`)는 없다. 승인과 병합과 닫기는 있다 |
| `GET /v1/refinements` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `GET /v1/schedules` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `POST /v1/schedules/{id}:run-now` | 알려진 한계 | 소스 정의 안의 조각(데이터셋, 피드, 정제, 기대 조건, 일정)을 따로 읽는 경로는 없다. 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 모두 담는다 |
| `GET /v1/secrets/{secret_id}/versions` | 알려진 한계 | 비밀 버전 목록과 버전 점검은 없다. 비밀 한 건(`GET /v1/secrets/{secret_id}`)이 버전을 담는다 |
| `POST /v1/secrets/{secret_id}/versions/{version}:check` | 알려진 한계 | 비밀 버전 목록과 버전 점검은 없다. 비밀 한 건(`GET /v1/secrets/{secret_id}`)이 버전을 담는다 |
| `GET /v1/settings` | 알려진 한계 | 제품 설정 읽기와 바꾸기, 설정의 이력은 없다. 설정은 서버를 시작하는 플래그다 |
| `PATCH /v1/settings` | 알려진 한계 | 제품 설정 읽기와 바꾸기, 설정의 이력은 없다. 설정은 서버를 시작하는 플래그다 |
| `GET /v1/settings/{name}/revisions` | 알려진 한계 | 제품 설정 읽기와 바꾸기, 설정의 이력은 없다. 설정은 서버를 시작하는 플래그다 |
| `GET /v1/similar-type-pairs` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기는 없다 |
| `GET /v1/sources/{source_id}/upload-template` | 알려진 한계 | 엑셀과 CSV 칸 견본 내려받기는 없다 |
| `POST /v1/sources/{source_id}/uploads` | W5a | 파일 소스 올리기와 소스 일시 정지·재개는 W5a(ADR-0254)가 낸다. 경로 이름이 W5a와 다르면 W5a의 것이 맞다 |
| `POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive` | 알려진 한계 | 받는 웹훅의 입구는 이번 릴리스에서 서버가 열지 않는다. 키는 이번에 REST로 만들고 교체하고 폐기할 수 있지만 그 키를 확인하는 입구가 아직 없다 |
| `POST /v1/sources/{source_id}:pause` | W5a | 파일 소스 올리기와 소스 일시 정지·재개는 W5a(ADR-0254)가 낸다. 경로 이름이 W5a와 다르면 W5a의 것이 맞다 |
| `POST /v1/sources/{source_id}:push` | 알려진 한계 | 이벤트 하나씩 푸시하는 경로는 없다. 묶음은 `/v1/ingest/envelopes`, 변경 이벤트는 `/change-events`로 보낸다 |
| `POST /v1/sources/{source_id}:resume` | W5a | 파일 소스 올리기와 소스 일시 정지·재개는 W5a(ADR-0254)가 낸다. 경로 이름이 W5a와 다르면 W5a의 것이 맞다 |
| `POST /v1/sync-runs/{run_id}/replays` | 알려진 한계 | 실행의 단계별 수와 샘플 읽기, 저장해 둔 원본으로 뒤 단계만 다시 돌리기(리플레이)는 없다. 실행 보고(`GET /v1/sync-runs/{run_id}`)가 건수와 샘플을 담는다 |
| `GET /v1/sync-runs/{run_id}/samples` | 알려진 한계 | 실행의 단계별 수와 샘플 읽기, 저장해 둔 원본으로 뒤 단계만 다시 돌리기(리플레이)는 없다. 실행 보고(`GET /v1/sync-runs/{run_id}`)가 건수와 샘플을 담는다 |
| `GET /v1/sync-runs/{run_id}/stages` | 알려진 한계 | 실행의 단계별 수와 샘플 읽기, 저장해 둔 원본으로 뒤 단계만 다시 돌리기(리플레이)는 없다. 실행 보고(`GET /v1/sync-runs/{run_id}`)가 건수와 샘플을 담는다 |
| `POST /v1/type-similarity-checks` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기는 없다 |
| `GET /v1/type-usage` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기는 없다 |

## 이유

- **역할 변경에 승인 흐름을 새로 만들지 않는다.** 접근 제어 문서는 부여와 회수를 `admin`의 일로 정하고 제안과 승인은 정의의 변경에만 있다. 둘째 승인 경로를 사용자와 부여에 더하면 두 가지 승인 모델이 생긴다. 그 대신 승인 규칙의 정신(자기가 자기를 바꾸지 못한다, 마지막 관리자를 지킨다, 이유와 변경 전후를 감사에 남긴다)을 변경 자체에 넣었다. 더 강한 통제(`admin` 부여는 둘째 관리자의 승인)가 필요해지면 별도의 결정으로 한다.
- **다시 켜는 순간 옛 토큰을 폐기한다.** 끈 사용자의 토큰이 만료 전이면 켜는 순간 되살아난다. 끈 이유가 토큰의 유출일 수 있어서 안전한 쪽을 기본으로 했다.
- **토큰 교체의 유예는 만료를 줄이는 것으로 한다.** 옛 토큰의 만료 시각을 `min(만료, 지금 + 유예)`로 당긴다. 새 상태나 새 검사 길을 만들지 않고 이미 시험된 만료 길을 쓴다.
- **웹훅 키는 소스 밑에 둔다.** 키 id가 해시라 사람과 웹훅 id로 거꾸로 읽을 수 없고, 선언된 웹훅 목록과 합쳐야 "아직 발급하지 않은 웹훅"을 보일 수 있다.
- **호환을 `server-info`의 구역으로 한다**(결정 3).
- **원본을 읽을 때 새 마스킹 규칙을 만들지 않는다.** 샘플과 같은 한 규칙이라 두 길의 가려짐이 어긋나지 않는다.

## 대안과 기각 사유

- 역할 변경을 제안과 승인으로 한다: 위 이유. 기각.
- `GET /v1/server-info/compat`: 경로 이름 규칙에 맞지 않고 읽는 사람과 목적이 `server-info`와 같다. 기각.
- 원본 레코드를 타입 읽기 권한으로 행마다 거른다: 줄에서 객체를 되짚는 계산이 필요해 이번에 없다. 일부 줄을 가리는 것보다 아무 줄도 안 주는 쪽이 새는 것이 없다. 기각.
- 웹훅 키를 `POST /v1/webhook-keys`처럼 평평한 자원으로 둔다: 키 id에서 웹훅 id를 되찾을 수 없다. 기각.
- 계획 경로를 전부 구현한다: 범위 밖이다(W5 원칙). 기각.

## 결과

- 계약에 경로 열두 개(`users/{id}` 읽기와 `PATCH`, `:enable`, `:rotate-token`, 웹훅 키 여섯, 원본 레코드와 마스킹 목록 둘)와 `server-info`의 `compat` 구역이 더해진다. 깨는 변경은 없다(더하기만). `:disable`의 설명이 "되돌릴 수 없다"에서 "`:enable`로 되돌린다"로 바뀐다.
- 서비스 계정의 토큰에 `replaced_by`, `rotated_at`이 더해진다(저장 형식은 같은 버전의 선택 필드이고 옛 빌드는 무시한다).
- 신원 저장소 레코드와 마이그레이션은 바뀌지 않는다(마이그레이션 0037은 쓰지 않는다).
- 요구사항 REQ-1910부터 REQ-1929까지가 이 결정의 것이다.
