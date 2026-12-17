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
  - backend/cmd/praxium/wfb_receive_test.go
  - backend/cmd/praxium/wfb_signal_test.go
  - backend/internal/ingestsvc/sgn_signal_test.go
  - backend/internal/cli/wfb_cli_test.go
touches_protected:
  - harness/config/api-contract.yaml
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
    what: 받는 웹훅의 키를 명령줄 말고 REST로도 발급하고 읽고 교체하고 폐기하며, 결정 10이 나중으로 미룬 신호의 실행을 열어 신호가 오면 소스의 실행이 시작된다
decision_hash: 02539183d446e658
---
# ADR-0256 REST로 사용자 읽기와 역할 변경과 다시 켜기, 서비스 계정 토큰 교체, 받는 웹훅 키, 호환 읽기, 원본 레코드 읽기를 하고 남은 계획 경로를 나눈다

> 제품이 지원하는 기능은 REST로 끝까지 된다. 이 결정은 그 원칙의 둘째 묶음(W5b)이다. 첫째 묶음(KG 만들기와 지우기, 해시 키 옮기기 작업, 파일 올리기, 실행 다시 하기와 소스 일시 정지, 변경 묶음 제안)은 W5a(ADR-0254)가 한다. 이 결정은 W5a가 하는 일을 하지 않고, 같은 처리기를 건드리지 않는다. 계약은 더하기만 한다(깨는 변경이 없다).

## 맥락

운영자가 REST만으로 설치를 끝까지 운영할 수 없는 곳이 남아 있다.

1. **접근 제어.** 사용자를 만들고 끌 수는 있지만 한 사람을 읽을 수 없고, 역할을 바꾸려면 사용자를 다시 만들 수 없어 방법이 없고, 끈 사용자를 다시 켤 수 없다(ADR-0044는 "API로는 되돌릴 수 없다"고 했다). 서비스 계정의 토큰은 새로 발급하고 옛것을 폐기하는 두 걸음뿐이라, 보내는 쪽을 바꾸는 동안 끊긴다. 계획 목록에 `POST /v1/system-accounts/{account_id}:rotate-token`만 올라 있다.
2. **받는 웹훅 키와 받는 웹훅의 입구.** 키의 발급, 교체, 폐기는 서버 기계의 `praxium secret webhook-*` 명령(데이터 폴더의 파일)으로만 된다(ADR-0107). REST로는 목록도 없다. 키를 확인해 호출을 받는 입구(`hookin` 패키지)는 만들어져 시험까지 있는데 서버에 이어져 있지 않아, 키가 있어도 소스가 웹훅을 보낼 수 없다.
3. **호환 읽기.** 이 빌드를 앞 릴리스로 되돌릴 수 있는지는 `praxium version --compat`(빌드만 읽는다)로만 알 수 있고, 돌고 있는 서버에게 물을 수 없다.
4. **원본 레코드.** 수집해 둔 원본 레코드(소스가 준 줄)를 읽는 길이 없다. 안에 든 값은 소스의 값이라 민감 등급과 마스킹과 범위를 그대로 지켜야 한다. 마스킹으로 내용을 지우는 `POST /v1/kgs/{kg}/raw-record-masks`는 있지만, 무엇이 가려지고 왜 가려지는지를 읽는 길이 없다.
5. **계획 경로 88개.** 계획 목록(`planned/routes.json`)에 이름만 있는 경로가 88개(이 결정이 하나를 구현해 빠지기 전에는 89개) 남아 있고, 어느 것이 이번 릴리스에 들어오고 어느 것이 알려진 한계인지 어디에도 적혀 있지 않다. 알려진 한계는 **제품에 그 기능이 아예 없을 때만** 맞는 말이다. 기능이 있는데 명령줄이나 서버 기계에서만 되는 것은 한계가 아니라 REST로 하거나 이유를 적은 예외이다.
6. **정의 묶음의 이력.** `praxium definitions history`는 데이터 폴더에서 정의 묶음의 이력을 읽는데 돌고 있는 서버에게 물을 길이 없다.

## 결정

### 결정 1. 접근 제어: 사용자 한 건 읽기, 역할 변경, 다시 켜기, 서비스 계정 토큰 교체

모두 `admin`이 하고(access-control 4절: "권한을 부여하고 회수한다, 서비스 계정을 설정한다"), 모두 감사 기록에 남긴다. 새 경로는 W4의 규칙을 따른다(`data`와 `meta`, 오류 본문, 429, 단건과 목록의 ETag, 변경은 `Idempotency-Key`나 `If-Match`).

1. `GET /v1/users/{user_id}`: 사용자 한 건(`id`, `display_name`, `description`, `roles`, `state`, `created_at`, `created_by`, `disabled_at`, `external`(로그인 제공자가 관리하는 사람인가), `etag`)과 `ETag` 머리글, `meta.allowed_actions`.
2. `PATCH /v1/users/{user_id}`: 본문 `{roles, reason}`로 역할을 통째로 바꾼다. `If-Match`가 필요하다(없으면 428, 다르면 412 `current_etag`). **등급과 승인**: 위험 등급 R0~R3와 둘째 승인은 정의 항목의 후보 차이에 붙는 값이라(definitions-at-agent-scale 6절, access-control 9절) 역할 변경에는 없다. 접근 제어 문서는 역할을 주고 거두는 일을 `admin` 한 사람의 일로 정했다: 4절 표의 "권한을 부여하고 회수한다, 기본 부여와 서비스 계정을 설정한다" 줄은 `admin`만 표시하고, 6-1절은 "부여하고 회수하는 작업은 `admin`만 해요 … 변경은 모두 감사 로그에 남아요", 12-1절은 부여의 발급과 회수를 감사에 남기는 것으로 적었다. 둘째 승인은 어느 절에도 없다(이미 있는 `POST /v1/grants`와 `:revoke`도 `admin` 한 사람이 하고 제안을 거치지 않는다). 그래서 이 변경은 제안을 만들지 않고 `admin` 한 사람이 하며, `admin`과 `approver`를 주고 거두는 경우도 같다. 그 위에 승인 규칙의 정신을 넣는다. 자기가 수정한 것을 자기가 승인할 수 없는 규칙(`admin`에게도 같고 `solo_approval`을 켠 배포만 다르다)에 맞춰 **자기 역할은 자기가 바꾸지 못한다**(`solo_approval`이 켜진 배포만 허용하고 감사에 `solo_approval`을 표시한다). 마지막 관리자에게서 `admin`을 빼는 변경은 거절한다(끄기와 같은 규칙). 로그인 제공자(SSO)가 역할을 정하는 사람은 거절한다(다음 로그인이 덮어쓰기 때문이다). 서비스 계정의 `ingester`는 사람에게 주지 못하고 사람의 `admin`은 서비스 계정에 주지 못하는 기존 검사를 그대로 쓴다. 이 사용자의 토큰은 역할이 줄면 그 순간 같이 준다(토큰의 역할은 소유자의 현재 역할과의 교집합이다, 변경 없음). `reason`은 필수이고 감사 기록에 변경 전과 후의 역할과 같이 남는다.
3. `POST /v1/users/{user_id}:enable`: 끈 사용자를 다시 켠다. 이미 켜져 있으면 그대로 200이다. **다시 켜면서 그 사용자가 가졌던 모든 토큰을 폐기한다**: 끌 때 막았던 토큰이 켜는 순간 되살아나지 않게 한다(잃어버린 토큰의 부활을 막는다). 되살린 사람은 `POST /v1/tokens`로 새 토큰을 받는다. 감사에 폐기한 토큰 수를 남긴다.
4. `POST /v1/system-accounts/{account_id}:rotate-token`: 본문 `{token_id, grace_seconds, expires_in_days, description}`. 계정이 가진 쓸 수 있는 토큰 하나를 새 토큰으로 바꾼다. 새 토큰은 옛 토큰의 역할과 설명을 이어받고 이 응답에 **한 번만** 값이 보인다(201). 옛 토큰은 **유예 기간**(`grace_seconds`, 기본 86400, 0부터 604800까지)만 더 쓸 수 있고, 그 뒤에는 기존의 만료와 같은 길로 거절된다(`access_token_expired`). 유예가 0이면 바로 멈춘다. 옛 토큰의 만료가 이미 그보다 이르면 그 만료를 지킨다(유예가 만료를 늘리지 않는다). 옛 토큰에 `replaced_by`와 `rotated_at`이 남아 목록에서 보이고, 이미 교체했거나 폐기했거나 만료한 토큰은 409이다. 없는 계정은 404이고 `params.id`가 그 계정 이름이다. 없는 토큰과 **다른 계정의 토큰**은 같은 404이고 `params.resource`가 `token`, `params.id`가 요청한 토큰 id이다(경로가 아니라 찾지 못한 것을 말한다. 다른 계정의 토큰이 있다는 것을 알리지 않으려고 둘을 가르지 않는다). 값은 로그, 오류, 감사, 응답 어디에도 다시 나오지 않는다(감사는 토큰 id와 유예 끝나는 시각만 쓴다).

### 결정 2. 받는 웹훅 키를 REST로 한다

키는 소스의 정의에 선언한 웹훅(`webhooks[]`)마다 하나이고(ADR-0107), 서버가 만들고 값은 만들 때 한 번만 보인다. 경로는 소스 밑에 둔다(키의 id는 소스와 웹훅의 해시라 사람이 읽을 수 없고 웹훅 id를 되찾을 수 없기 때문이다).

- `GET /v1/sources/{source_id}/webhook-keys`: 그 소스의 선언된 웹훅마다 한 줄(`webhook_id`, `proof`(선언의 증명 방식), `state`(`not_issued`, `active`), `version`(쓰는 버전), `versions[]`(번호, 만든 때, 폐기한 때)). 값은 없다. 선언은 있는데 키가 없는 웹훅도 나온다.
- `POST /v1/sources/{source_id}/webhook-keys`: 본문 `{webhook_id}`. 증명 방식은 선언을 따르므로 본문에 없다. 201이고 `secret`(값)이 한 번 보인다. 이미 키가 있으면 409(교체하라는 안내).
- `GET /v1/sources/{source_id}/webhook-keys/{webhook_id}`: 한 건.
- `POST /v1/sources/{source_id}/webhook-keys/{webhook_id}:rotate`: 새 버전을 더하고 값을 한 번 보인다. 옛 버전은 폐기할 때까지 확인되어 보내는 쪽을 바꾸는 동안 끊기지 않는다(ADR-0107 그대로).
- `POST /v1/sources/{source_id}/webhook-keys/{webhook_id}/versions/{version}:retire`: 한 버전을 폐기한다.
- `DELETE /v1/sources/{source_id}/webhook-keys/{webhook_id}`: 키를 모든 버전과 함께 없앤다(폐기). `If-Match`가 필요하다.

- `POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive`: **받는 웹훅의 입구**. 소스가 위 키로 서명한 호출을 보내는 경로이다. 로그인이 없고 호출하는 쪽이 웹훅의 키로 스스로 증명한다(서명이나 토큰, 증명하지 못한 호출은 이유와 상관없이 같은 401 `auth.webhook_invalid`). 입구는 ADR-0107이 정한 `hookin` 패키지이고, 서버는 이 경로를 `Config.Mounts`로 그 패키지에 넘겨 이 서버의 본문 한도와 호출 수 한도보다 먼저 입구 자신의 한도가 적용되게 한다(증명하지 못한 호출이 서버의 자리를 잡지 못한다). 계약과 경로 표에는 보통 경로로 올라 있고 입구가 없는 서버(`-source-ingestion`이 없는 서버)는 `server.feature_disabled`로 답한다. 키는 REST나 명령줄이 만든 것을 입구가 호출마다 키 파일에서 새로 읽어 확인하므로 한쪽에서 발급, 교체, 폐기한 것이 다음 호출부터 곧바로 반영된다(폐기한 버전은 곧바로 거절된다). 웹훅의 목록(어느 소스의 어느 웹훅이 어떤 증명을 쓰는지)은 정의의 머리(head)에서 읽어 메모리에 두고 5초가 지나면 다음 호출이 뒤에서 다시 읽는다(증명 전의 호출이 데이터베이스를 읽지 않는다는 ADR-0107의 순서를 지킨다. 새로 정의한 웹훅은 몇 초 뒤에 받는다). `records` 종류는 본문의 수집 엔벨로프를 `POST /v1/ingest/envelopes`와 같은 길로 받아 실행을 만들고(`Webhook-Id` 또는 `capture_id`로 한 번만 받는다), `signal` 종류는 소스가 바뀌었다는 표시를 하고 서버가 그 표시로 소스의 실행을 연다(ADR-0107 결정 10이 "나중"으로 미룬 일이고 결정 8이 정한다). 같은 `Webhook-Id`를 다시 보내면 두 종류 모두 202 `duplicate: true`로 답한다(`signal`은 서버가 하루 동안 기억하고, 서버를 다시 시작하면 잊는다. 신호가 두 번 받히는 것은 하나가 기다리는 것과 같아서 잊어도 실행이 더 열리지 않는다). `records`는 소스에 끝나지 않은 실행이 있으면(레코드를 읽는 중이거나 사람의 확인을 기다리는 중) 아무것도 받지 않고 503 `stale.run_open`과 `Retry-After: 30`으로 답한다(같은 메시지를 다시 보내면 된다. 전에는 이름 없는 `server.unavailable`이었다).
  - **예외 목록에 두 줄이 는다.** 이 경로는 `Idempotency-Key`를 받지 않는다(메시지의 `Webhook-Id`를 서명하는 보내는 쪽이 키를 정하고 같은 메시지는 한 번만 받는다). 그래서 `own_id_posts`에 한 줄을 더했다(`POST /v1/ingest/envelopes`와 같은 이유, REQ-224). 그리고 로그인이 없는 경로라서 `anonymous_operations`에 한 줄을 더했다. 이 둘은 시험을 통과시키려고 넓힌 것이 아니라 이 경로가 정말 그런 경로라서 더한 것이고(호출하는 쪽은 제품이 아닌 다른 제품이고, 증명은 키가 한다), `harness/config/api-contract.yaml`은 보호 경로라 이 결정이 `touches_protected`에 적는다. 서버 쪽 목록(`safe_posts.go`의 `ownIDPosts`)과 계약이 같은 말을 하는지는 API053이 지킨다.

권한은 소스 접속 시크릿과 같다(access-control 10-3): 바꾸는 일은 `operator`와 `admin`, 메타 정보는 `auditor`도 읽는다. 서버는 웹훅 키 파일(마스터 키와 다른 파일)이 있어야 하고, 없으면 처음 발급할 때 서버가 만든다(`key_file_created: true`로 알려 백업하게 한다. 파일의 위치는 응답에 싣지 않는다). 웹훅 키는 서버를 시작하는 플래그가 가리키는 데이터 폴더에 있다.

### 결정 3. 호환 읽기는 `GET /v1/server-info`의 구역이다

`GET /v1/server-info/compat` 경로를 새로 만들지 않고 `server-info` 답에 `compat` 구역(`formats`, `standard_model_hash`, `releases[]`(`version`, `back`(`can_go_back`, `needs_backup`), `raised[]`, `changed[]`))을 더한다. 이유 셋. (1) `server-info`의 존재 이유가 이미 "업그레이드와 되돌림에 드는 값을 말한다"(ADR-0214)이고 읽는 사람(운영자)과 권한(`operator`, `admin`)이 같다. (2) 한 번 읽어 "이 서버의 숫자(빌드와 데이터베이스)와 이 빌드를 어느 릴리스로 되돌릴 수 있는가"를 같이 본다. (3) 계약의 경로 이름 규칙(API002)은 복수 명사를 요구하고 `compat`은 그것이 아니라서 새 경로는 이름 규칙의 예외 목록을 늘리거나 어색한 복수형을 만들어야 한다. 계산은 명령줄 `version --compat`이 쓰는 함수 그대로이고(`compatOf`), 명령줄의 `--json` 출력과 REST의 `compat` 구역은 같아야 한다.

### 결정 4. 원본 레코드 읽기와 마스킹 목록

- `GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records`: 수집해 둔 원본 레코드의 쪽(키 순서, `cursor`). 줄마다 `key`, `fate`(`used`, `problem`, `filtered`, `unused`), `declaration`(`current`: 지금 선언으로 읽는 줄, `earlier`: 선언이 바뀌기 전에 받은 줄이라 값을 칸에 맞추지 않는다), `content`(`present`, `removed`(관리자가 `raw-record-masks`로 내용을 지웠다)), `fields[]`(`name`, `masked`, `value`, `reason`).
- `GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks`: 데이터셋의 칸마다 지금 호출자에게 가려지는지와 이유(`name`, `sensitivity`, `masked`, `reason`).
- **마스킹은 호출자의 등급을 따른다. 소스 샘플은 가장 낮은 등급에 고정이다.** 원본 레코드는 KG의 다른 모든 읽기와 같이 호출자의 부여 한도(`max_grade`)까지 정의가 선언한 칸의 값을 보여 준다(`ingest.Dataset.ColumnMask`가 읽는 사람의 한도를 받는다). 한도가 `open`인 호출자(부여가 없는 역할 포함)는 `open`으로 선언한 칸만, `confidential`까지 부여받은 호출자는 `restricted`와 `confidential`로 선언한 칸도 본다. 한도와 상관없이 늘 가려지는 칸은 이름이 비밀 모양인 칸(`password`, `token` 같은 낱말)과 받을 때 지운 내용이다. 선언이 없는 칸은 그 데이터셋의 다른 칸이 선언돼 있으면 한도와 상관없이 가려지고(누구도 등급을 판단하지 않은 칸이다), 어느 칸도 선언하지 않은 데이터셋(초안)에서만 보인다. 소스 샘플(`POST /v1/sources/{id}:introspect`)은 소스를 탐색하는 동안의 미리 보기여서 호출자의 부여와 상관없이 가장 낮은 등급(`open`으로 선언한 칸)에 고정이고, 같은 소스에서 같은 호출자에게 샘플은 `***`인 칸이 원본 레코드에서는 값으로 보일 수 있다(`TestWfbTheRawRecordsAreReadOverRestWithTheMasksOfTheCaller`가 이 차이를 지킨다). 이유는 닫힌 목록이다: `sensitivity_above_limit`(선언한 등급이 호출자의 한도보다 높다), `undeclared_column`(다른 칸이 선언돼 있는데 이 칸은 선언이 없다), `secret_name`(이름이 비밀 모양), `redacted_at_intake`(정의의 `redact` 규칙이 받을 때 지운다). 내용이 지워진 줄은 칸 값을 주지 않고 `content: removed`이다. `field-masks`의 `sensitivity`는 정의가 그 칸에 적은 등급이고, 적지 않은 칸은 `null`이다(`open`이라고 말하지 않는다. 선언이 없다는 뜻이다).
- **`field-masks`는 `inspect_sources` 없이도 읽는다.** 이 목록은 칸의 이름, 자리, 선언한 등급, 가려지는지와 이유만 주고 값은 주지 않기 때문이다. 호출자는 그 소스와 KG가 자기 범위에 있기만 하면 된다(`viewer`도 읽는다. 값을 못 읽는 사람도 어느 칸이 왜 가려지는지는 알 수 있어야 한다). 이때 호출자의 등급은 `open`으로 본다. 원본 줄(`raw-records`)은 `inspect_sources`가 있어야 한다. 시험이 이 차이를 지킨다(`wfb_hooks_test.go`: `viewer`는 `raw-records`는 403이고 `field-masks`는 200이며 어느 값도 없다).
- **권한과 행 범위는 읽기 입구와 같은 판정(access-control 7-6, 7-8)이다.** 호출자는 그 소스의 범위(`inspect_sources`: `editor`, `operator`, `admin`)에 있어야 하고, KG를 통째로 읽을 수 있어야 한다(`record-problems`와 같은 검사: 타입이나 행 조건으로 좁은 부여는 `permission.not_in_scope` `no_whole_read`). 원본 줄을 객체 하나하나로 되짚어 행 조건을 가를 수 없어서, 좁은 호출자에게는 **일부 줄이 아니라 아무 줄도 주지 않는다**(숨겨진 줄이 새는 일이 없다). 범위 밖 소스나 부여가 닿지 않는 KG는 없는 것과 같은 404이다. 읽을 때마다 감사 기록에 `read_raw_data`(어느 소스와 데이터셋, 몇 줄, 값은 없음)를 남긴다. **캐시에 남기지 않는다**: 원본 레코드와 마스킹 목록의 응답은 거절을 포함해 모두 `Cache-Control: no-store`로 보내고 `ETag`와 304가 없다. W4가 정한 "GET 목록은 `ETag`와 `private, no-cache`를 가진다"(ADR-0253 결정 6)의 **유일한 예외**이다. 소스가 준 값은 호출자가 지금 가진 부여로만 읽을 수 있어서 어느 캐시에도(공유 캐시와 사용자 기기의 캐시 모두) 남아서는 안 되고, 태그는 캐시가 남기는 것을 돕기만 한다. 시험이 이것을 지킨다(`TestTheRawRecordsAndTheMasksAreSentWithNoStoreAndNoTag`, 실제 서버에서는 `wfb_hooks_test.go`). 알려진 한계: 행 조건이 있는 부여로는 원본을 읽지 못한다(줄을 객체와 이어 가르는 일은 나중).

### 결정 5. 명령줄과 REST는 같은 코드를 부른다

- 웹훅 키: 서버의 REST 처리와 `praxium secret webhook-*` 명령이 같은 함수(`hookOps`: 발급, 교체, 폐기, 삭제, 목록)를 부른다. 두 길은 같은 데이터 폴더의 같은 파일과 같은 잠금을 쓴다. 명령줄은 서버가 없는 첫 설치와 서버 기계에서 쓰고, 서버가 도는 동안에도 같은 결과이다. 클라이언트 명령 `praxium admin webhook-key list|issue|rotate|retire|revoke`가 REST를 부른다.
- 접근 제어: `praxium admin user show|set-roles|enable`과 `praxium admin account rotate-token`이 새 경로를 부른다(`admin user list|create|disable`처럼).
- 호환: `praxium version --compat`과 REST의 `compat` 구역이 같은 함수를 쓴다.
- 원본 읽기: 명령줄 `praxium kg raw-records <소스> <데이터셋> [--kg] [--masks] [--limit] [--all]`이 REST를 부른다(`ingest`는 서버를 묻지 않는 로컬 명령이라 서버를 부르는 `kg` 밑에 둔다).

### 결정 6. 남은 계획 경로를 나눈다

계획 목록의 남은 86줄(88줄에서 이 결정이 구현해 뺀 `GET /v1/definition-sets`와 `:receive`와 `rotate-token`을 뺀 값. 시작할 때는 89줄이었다)을 넷으로 나눈다. 기준은 하나이다. **알려진 한계는 제품에 그 기능이 아예 없을 때만이다.** 기능이 있으면 한계가 아니다.

| 분류 | 뜻 | 줄 |
|---|---|---|
| REST로 이미 된다(다른 경로) | 기능이 있고 지금 이 가지에서 이미 다른 이름의 REST 경로가 한다. 계획의 이름은 필요 없다 | 23 |
| W5a가 낸다(W5a를 합치기 전에는 아직 없다) | W5a(ADR-0254)가 REST로 낼 일이다. 이 가지에는 아직 없고 W5a가 합쳐지면 REST가 된다 | 3 |
| 예외 | 기능이 있는데 REST로 하지 않는다. 이유를 결정 7이 적는다 | 3 |
| 알려진 한계 | 제품에 기능이 없다. 릴리스 노트에 묶음으로 싣는다 | 57 |

이 결정이 계획 목록에서 뺀 경로: `POST /v1/system-accounts/{account_id}:rotate-token`, `POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive`, `GET /v1/definition-sets`(`definitions history`가 하던 일). 표가 원본이고 계획 목록(`planned/routes.json`)은 구현한 것만 뺀다. W5a 항목은 W5a 계획을 따른 것이고 경로 이름이 다르면 W5a의 것이 맞다.

### 결정 7. 완료의 모양과 REST 밖의 예외

- 기능마다 "REST만으로, 아무것도 없는 데서, 끝에서 끝까지" 시험이 있다(아래 표). 시험은 실제 서버를 PostgreSQL 위에 세우고 HTTP로만 부르며, 역할을 달리한 부정 시험(403의 `held_roles`, `required`, `missing`)을 넣는다.
- **REST 밖의 예외**는 아래 다섯이다. 모두 REST로 하면 안 되거나(보안) 할 수 없는(서버가 아직 없거나 서버가 가질 수 없는 권한) 이유가 있다.
  1. **첫 관리자**: 서버가 시작하기 전에 서버 기계에서 `praxium admin bootstrap`으로 만든다. 사용자가 하나도 없는 서버를 REST로 부를 방법이 없기 때문이다.
  2. **토큰 복구(ADR-0044)**: 모든 관리자의 토큰을 잃었을 때 서버 기계에서 `praxium admin issue-token`으로 다시 낸다. 서버가 열려 있어도 데이터베이스 저장소는 잠금이 없어 된다. 토큰을 잃은 사람이 REST로 토큰을 받을 수는 없다.
  3. **서버를 시작하는 플래그와 설정**: 저장소, 주소, 인증 방식, 데이터 폴더, 마스터 키 파일(`-secrets-key-file`)과 웹훅 키 파일(`-webhook-key-file`)의 위치, `-source-ingestion` 같은 기능 켜기, `-solo-approval`처럼 승인을 줄이는 설정이다. `GET /v1/settings`, `PATCH /v1/settings`, `GET /v1/settings/{name}/revisions`가 이것이다. 서버가 시작하기 전에 정해야 하는 것이고, 승인을 줄이는 설정과 인증 방식은 그것으로 지키려는 서버를 그 서버의 API로 바꿀 수 있으면 훔친 관리자 토큰 하나가 제어를 푸는 길이 되므로 REST로 열지 않는다. 공개해도 되는 값은 `GET /v1/capabilities`와 `GET /v1/server-info`가 준다.
  4. **마스터 키 파일과 해시 키 파일을 만드는 `praxium secret keygen`**: 비밀을 지키는 뿌리 키를 만드는 일이다. 서버는 이 파일이 있어야 시작해 비밀을 열 수 있으므로 서버가 아직 없는 첫 설치에서 먼저 있어야 하고, 서버의 API가 만들거나 내보내면 이 키를 지키려는 보호가 그 API를 부르는 토큰 하나와 같은 힘이 된다. 파일은 서버 기계에서 소유자만 읽게(0600) 만들고 데이터 폴더 밖에 둔다. 웹훅 키 파일은 받는 웹훅의 키만 지키고 처음 발급할 때 서버가 만들며(`key_file_created`) 이 예외가 아니다. 마스터 키를 목록으로 보고 다시 감싸고 물리는 기능은 제품에 없다(코드를 확인했다. 이 결정의 앞 초안이 "서버 기계의 명령줄이 한다"고 쓴 것은 틀렸다). 만들어지면 새 기능으로 다시 정한다.
  5. **서버나 서버 기계의 파일을 직접 다루는 도구**: `praxium api harden`(데이터베이스 슈퍼유저 권한이 필요하다. 서버가 그 권한을 가지지 않게 하려는 것이 이 명령의 이유이다), `praxium falkordb check`(서버가 없는 설치 전과 올린 뒤의 시험이라 서버를 부를 수 없다. 서버가 있으면 `POST /v1/graph-stores/{store_id}:test`가 같은 연결을 시험한다), `praxium ingest init`과 `ingest inspect`(호출하는 사람 컴퓨터의 파일을 읽거나 예제를 쓰는 일이라 서버로 보낼 것이 없다), `praxium ingest rekey`(서버 기계에서 데이터베이스를 직접 여는 도구이다. 같은 일의 REST 길 `POST /v1/kgs/{kg}/rekeys`는 W5a(ADR-0254)가 내므로 W5a를 합친 뒤에는 REST로도 된다. 이 가지에는 아직 그 경로가 없어서 명령만 있다), `worldgen`, `bench`, `sample-source`, `contract`, `version`(개발과 측정과 계약을 만드는 도구이지 서비스의 기능이 아니다). 같은 일을 하는 REST 길이 있는 명령은 표에 REST 길을 적었다.

  웹훅 키 파일과 마스터 키 파일을 서버 기계에 두는 일(파일을 백업하고 지키는 일)은 운영자의 일이고, 웹훅 키의 값을 발급하고 바꾸는 일은 REST로 된다.

**명령줄이 있던 기능의 REST 길**(계획 목록에 없는 것도 모두 적는다):

| 명령줄 | REST |
|---|---|
| `definitions history` | `GET /v1/definition-sets`(이번에 더함) |
| `definitions revert` | `POST /v1/definition-sets/{set_no}/restores` |
| `definitions status` | `GET /v1/definitions-status`(이 명령이 이미 REST를 부른다) |
| `ingest import`, `model apply` | `POST /v1/source-definitions`, `/v1/mapping-definitions`, `/v1/type-overlays` 같은 항목별 쓰기 |
| `model show`, `model export`, `model history` | `GET /v1/type-overlays`, `GET /v1/definition-items/{item_id}`와 `/revisions` |
| `ingest run`(파일 입력) | `POST /v1/ingest/envelopes`, `POST /v1/sync-runs`, 파일 올리기는 W5a |
| `kg export falkordb` | `POST /v1/kgs/{kg}/graph-store:rebuild` |
| `secret put/rotate/list/show/retire/delete/set-scope/set-hosts` | `/v1/secrets` 아래 경로 |
| `secret webhook-issue/rotate/retire/delete` | `/v1/sources/{source_id}/webhook-keys` 아래 경로(이번에 더함) |
| `admin user/account/token` | `/v1/users`, `/v1/system-accounts`, `/v1/tokens` |

### 결정 8. 신호 웹훅은 소스의 실행을 연다

ADR-0107 결정 10은 신호를 표시만 하고 "실행을 여는 일은 뒤의 변경"이라고 했다. 표시만 받고 아무 일도 없는 입구는 보내는 쪽에게 잘못 알리는 것이어서 이 결정이 그 뒤의 변경이다(결정 10은 `amends`로 고친다).

1. **시작은 `POST /v1/sync-runs`와 같다.** 서버가 표시를 읽어 실행을 열 때 사람의 시작과 같은 함수(`startRun`)를 부른다. 그래서 실행이 받는 모든 거절이 그대로 걸린다: 서버가 정의에서 끈 소스(`ingest_source_disabled`), 사람이 보류한 소스(보류, 비밀이 샌 보류와 W5a의 `:pause`가 같은 보류이다. `ingest_source_held`), 창 밖(`ingest_source_outside_window`), 차단기가 열림(`ingest_source_breaker_open`), 열린 실행(`conflict.ingest_run_open`), 첫 실행의 검토(`first_run_high_risk`, 실행이 확인 대기로 선다), 열린 KG 삭제와 반쯤 적용된 키 바꾸기(저장소가 실행을 여는 자리의 같은 검사이고 W5a가 합쳐진 뒤 같은 길로 걸린다). 신호의 실행은 사람이 지켜보지 않는 실행이어서(스케줄과 같다) 안전장치가 세우면 끝내지 않고 검토를 기다린다. 적용 방식은 소스의 스케줄(`schedule.apply`)이 `after_review`이면 검토 뒤 적용이고 아니면 바로 적용한다.
2. **합치기.** 표시는 소스마다(KG마다 한 행) 하나이고 이미 있으면 새 신호는 아무것도 바꾸지 않는다. 서버는 1초마다, 그리고 신호가 올 때, 표시를 살핀다. 그 소스의 열린 실행이 있거나 마지막 실행이 시작된 지 10초(창)가 지나지 않았으면 표시를 그대로 두고 기다린다. 실행이 끝나고 창이 지나면 표시를 떼어 실행을 하나 연다. 그래서 신호가 몇 번 오든 열린 실행이 있는 동안 온 신호는 실행 하나가 되고 실행이 쌓이지 않는다. 표시를 먼저 떼고 시작한다(시작하는 동안 온 신호는 새 표시가 되어 다음 실행이 맡는다). 시작이 거절되면 표시를 원래 시각 그대로 되돌린다. 서버가 여러 대이면 표시를 먼저 떼는 한 대가 실행을 연다.
   - **기다리는 동안 `signal.pending`은 계속 true이다.** 실행이 열릴 때까지(표시가 있는 동안, 그리고 표시를 떼고 실행을 만드는 짧은 순간에도 서버가 "시도 중"으로 기억해서) 읽는 쪽에는 신호가 기다리는 것으로 보인다. 표시를 뗀 순간에 읽어도 false로 보이지 않는다(`TestSgnASignalIsSeenWaitingWhileItsRunIsMade`).
   - **같은 거절을 되풀이해서 시도하지 않는다.** 시작하기 전에 모든 시작이 먼저 묻는 것(정의에서 끔, 보류, 창, 차단기)을 열지 않고 확인해서 막혀 있으면 표시를 떼지도 시작을 부르지도 않는다(그래서 시작이 남기는 로그 줄도 1초마다 쌓이지 않는다). 거절된 소스는 2초, 4초로 두 배씩 늘려 30초까지 기다린 뒤에 다시 보고, 실행이 하나 끝나면(막혀 있던 이유가 바뀔 수 있다) 기다림을 지우고 바로 다시 본다. 첫 실행이든 이미 실행한 적이 있는 소스든 같다(`TestSgnASignalOfAHeldSourceWaitsAndTakesEffectWhenItIsLetGo`는 둘 다 시험하고, 여러 번 살펴도 보류를 한 번만 묻고 "시작하지 못했다" 줄이 한 번만 남는 것을 본다). 거절 원인은 원인이 바뀔 때만 로그와 감사에 한 줄을 남긴다.
3. **응답은 그대로 수신 확인이다.** 202 `{accepted, duplicate}`이고(같은 `Webhook-Id`를 다시 보내면 데이터 웹훅과 같게 `duplicate: true`이다. 서버가 하루 동안 기억하고 서버를 다시 시작하면 잊는다) 실행이 열렸는지 합쳐졌는지는 말하지 않는다(보내는 쪽은 그것을 알 필요가 없고 입구가 데이터베이스를 기다리지 않는다). 보려면 소스 읽기 `GET /v1/sources/{source_id}`의 `signal`(`pending`, `pending_since`, `pending_ref`, `last_refusal{code, message, at}`)과 실행의 `trigger`(`webhook_signal`), `trigger_ref`를 본다. 열린 실행 때문에 기다리는 것과 창 때문에 기다리는 것은 거절이 아니라 기다림이어서 `last_refusal`에 올리지 않는다.
4. **일시 정지(보류)한 소스의 신호는 입구가 받지 않는다.** 보류한 소스와 정의에서 끈 소스는 입구가 503 `stale.source_not_receiving`과 `Retry-After: 60`으로 답한다(ADR-0107의 입구 순서 그대로이다). 보내는 쪽이 받지 않았다는 것을 알고 다시 보내게 하려는 것이고 서버 안에 보이지 않는 대기열을 쌓지 않으려는 것이다. 보류 전에 이미 받아 둔 표시는 남고 보류가 풀리면 실행이 열린다(`TestSgnASignalOfAHeldSourceWaitsAndTakesEffectWhenItIsLetGo`). 창 밖과 차단기가 열린 소스는 보류가 아니어서 신호를 받고 표시로 기다리다가 거절 원인이 사라지면 실행이 열린다.
5. **실행과 감사에 남긴다.** 실행의 `trigger`는 `webhook_signal`(계약의 열린 목록에 더한다)이고 `trigger_ref`는 첫 신호의 `<웹훅 id>/<Webhook-Id>`이다(보낸 쪽이 `Webhook-Id`를 안 보냈으면 웹훅 id만). 실행 기록의 `counts`에 `apply_reason`과 같은 방식으로 담아 저장소의 틀은 바꾸지 않는다. 감사에는 `webhook_signal_run`(실행이 열릴 때마다, `run_id`와 `trigger_ref`)과 `webhook_signal_refused`(거절 원인이 소스마다 새로 바뀔 때만 한 줄이어서 보류한 소스가 1초마다 줄을 쓰지 않는다)를 시스템 행위자로 쓴다. 호출의 본문과 키의 값은 어느 줄에도 없다.
6. **알려진 한계(임시).** 실행의 `trigger_ref`는 실행 기록의 `counts`에 있어 저장되고 서버를 다시 시작해도 남는다. 저장되지 않는 것은 아직 실행이 되지 않은 표시의 출처(`signal.pending_ref`)와 거절 원인(`signal.last_refusal`)이다. 이것들은 신호를 받은 서버의 메모리에만 있어서 서버를 다시 시작하면 사라지고(표시의 시각은 데이터베이스에 있어 잃지 않는다) 다른 서버가 연 실행은 `trigger_ref`가 비어 있을 수 있다. 저장하려면 `source_state`에 열을 더하는 마이그레이션이 필요한데 이 가지에는 W5a의 마이그레이션 0036이 없어서 0037을 더하면 번호에 틈이 생겨 시험 데이터베이스가 만들어지지 않는다. 그래서 **W5a(PR #250)가 main에 들어간 뒤 main을 합치고 마이그레이션 0037로 저장하는 것이 이 결정의 남은 일이다.** 그때 이 항목은 지운다. 창(10초)은 고정값이고 플래그는 없다.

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
| 받는 웹훅 호출 | `POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive` | 없음(소스가 부르는 쪽이다) | 없음 | 없음 | 키로 증명한 호출을 받는다: `records`는 엔벨로프를 받아 실행을 만들고 `signal`은 소스가 바뀌었다고 표시하고 서버가 소스의 실행을 연다(결정 8) |
| 정의 묶음의 이력 | `GET /v1/definition-sets` | `definitions history` | 없음 | 없음 | 정의 묶음을 새것부터(번호, 해시, 어디서 왔는지, 만든 사람) |
| 호환 읽기 | `GET /v1/server-info`의 `compat` | `version --compat [--json]` | 없음 | 없음 | 앞 릴리스로 되돌릴 수 있는가 |
| 원본 레코드 읽기 | `GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records` | `kg raw-records` | 없음 | 없음 | 가려진 칸과 함께 원본 줄 |
| 마스킹 목록 | `GET .../datasets/{dataset_id}/field-masks` | `kg raw-records --masks` | 없음 | 없음 | 칸마다 가려지는지와 이유 |

## 완료 시험

접근 제어와 호환은 `backend/cmd/praxium/wfb_e2e_test.go`와 `wfb_compat_test.go`에, 웹훅 키와 원본 레코드는 `backend/cmd/praxium/wfb_hooks_test.go`에, 받는 웹훅과 정의 묶음의 이력은 `wfb_receive_test.go`에 있고(실제 서버, PostgreSQL, HTTP만, 첫 관리자만 `admin bootstrap`) 각 기능에서 부정 시험 하나 이상을 같이 둔다.

| 기능 | "REST만으로, 아무것도 없는 데서, 끝에서 끝까지" |
|---|---|
| 읽기, 역할 변경, 다시 켜기 | 관리자 토큰으로 사용자를 만들고 토큰을 내고(`POST /v1/users`, `POST /v1/tokens`) → 그 사용자는 `GET /v1/users`에서 403(`held_roles`, `required`, `missing`) → 관리자가 `GET /v1/users/{id}`로 읽고 → `PATCH`로 역할을 바꾸고(`If-Match` 없으면 428, 옛 값이면 412, 자기 자신이면 409, 마지막 관리자는 409) → 바뀐 역할로 사용자의 토큰이 새 일을 하고 → `:disable` 뒤 토큰이 401 → `:enable` 뒤 옛 토큰은 폐기되어 401이고 새 토큰은 통한다. 감사 기록에 변경 줄이 있고 값이 없다 |
| 토큰 교체 | 서비스 계정을 만들고 토큰을 내고 → `:rotate-token`(유예 3600) → 새 토큰과 옛 토큰이 둘 다 통하고 → 유예 0으로 다시 교체하면 옛 토큰은 바로 401 → 같은 토큰을 또 교체하면 409 → 감사에 토큰의 값이 없다. 유예 끝(시각 이동)은 신원 단위 시험이 가짜 시계로 본다 |
| 웹훅 키 | 소스 정의에 웹훅을 선언하고(`POST /v1/source-definitions`) → 목록에 `not_issued` → 발급(값 한 번) → 목록과 한 건에 값이 없다 → 교체 → 옛 버전 폐기 → 없애기 → 다시 `not_issued`. `viewer`는 403, 다른 소스의 `operator`는 읽지 못한다 |
| 받는 웹훅 | 소스 정의에 `records`와 `signal` 웹훅을 선언하고 → 키를 REST로 발급한다 → 로그인 없이 서명한 이벤트(`Webhook-Id`, `Webhook-Timestamp`, `Webhook-Signature`)를 보내면 202와 실행이 오고 그 실행이 끝나 레코드를 읽을 수 있다 → 같은 메시지를 다시 보내면 `duplicate: true`와 같은 실행이다 → 다른 키의 서명, 바뀐 본문, 창 밖의 시각, 증명 없음, 선언하지 않은 웹훅, 시각이 창 밖인 재전송은 모두 같은 401이다 → 키를 교체하면 옛 버전과 새 버전이 함께 통하고 옛 버전을 폐기하면 그 호출부터 401이며 키를 없애면 401이다 → `signal` 웹훅은 토큰으로 202이다(실행은 아래 줄). 서버 로그에 키의 값이 없다 |
| 신호가 여는 실행 | `signal` 웹훅의 토큰을 REST로 발급하고 → 신호를 보내면 202이고 `GET /v1/sync-runs`에 `trigger: webhook_signal`과 `trigger_ref: <웹훅 id>/<Webhook-Id>`인 실행이 생긴다(첫 실행은 검토 대기) → 그 실행이 열려 있는 동안 신호를 세 번 보내면 실행이 늘지 않고 `GET /v1/sources/{id}`의 `signal`이 `pending: true`와 첫 신호의 `pending_ref`를 말한다 → 실행을 확인하면 창이 지난 뒤 실행이 하나만 더 생기고 신호 네 번이 실행 둘이다 → 감사에 `webhook_signal_run` 두 줄 → 창(`windows`) 밖의 소스는 신호를 받고 실행을 열지 않으며 `signal.last_refusal.code`가 `ingest_source_outside_window`이고 감사에 `webhook_signal_refused`가 있다. 보류한 소스와 정의에서 끈 소스와 창과 합치기의 단위 시험은 `sgn_signal_test.go`이다 |
| 정의 묶음의 이력 | 소스와 매핑을 정의한 뒤 `GET /v1/definition-sets`가 두 묶음 이상을 새것부터 준다 |
| 호환 읽기 | `GET /v1/server-info`의 `compat`이 `version --compat --json`과 같다. `viewer`는 403 |
| 원본 레코드와 마스킹 목록 | 소스와 매핑을 REST로 만들고(`POST /v1/source-definitions`, `POST /v1/mapping-definitions`) → 실행(`POST /v1/sync-runs`)이 끝나기를 기다린 뒤 → 부여가 없는 `operator`는 열린 칸만 읽고 `restricted`와 `confidential` 칸은 `sensitivity_above_limit`, 비밀 모양 이름의 칸은 `secret_name`, 선언이 없는 칸은 `undeclared_column`으로 가려진다 → `confidential`까지 부여받은 `operator`는 선언한 칸을 읽되 비밀 모양 이름의 칸과 선언 없는 칸은 계속 가려진다 → 마스킹 목록이 같은 칸을 같은 이유로 말한다 → 행 조건이 있는 부여는 `no_whole_read`, `viewer`는 403, 없는 소스와 KG와 데이터셋은 404, 쪽 나누기의 커서, 감사에 `read_raw_data`가 있고 값은 없다. 내용을 지운 줄(`removed`)과 이전 선언의 줄은 저장소 시험(`pgingest`)이 본다 |

## 남은 계획 경로의 분류 (릴리스 노트용)

아래 86줄이 계획 목록에 남은 경로의 전부이다(분류별 줄 수는 결정 6의 표). **알려진 한계**는 제품에 그 기능이 아예 없는 것이고, 마지막 칸에 지금 쓸 수 있는 길을 적었다. 이번 릴리스의 알려진 한계 가운데 이 결정이 새로 만든 것은 하나이다: 행 조건이 있는 부여로는 원본 레코드를 읽지 못한다.

| 경로 | 분류 | 설명과 지금 쓸 수 있는 길 |
|---|---|---|
| `POST /v1/agent-runs/{agent_run_id}/reverts` | 알려진 한계 | 에이전트 실행 하나가 만든 병합을 한꺼번에 되돌리는 기능은 없다. 정의 세트로 되돌리는 `POST /v1/definition-sets/{set_no}/restores`는 있다 |
| `POST /v1/alerts/{alert_id}:hand-over` | 알려진 한계 | 알림을 다른 사람에게 넘기는 기능은 없다. 확인과 묵음은 있다 |
| `POST /v1/blocked-items/{id}:resolve` | 알려진 한계 | 막힌 일을 풀어 주는 기능은 없다. 막힌 이유는 각 경로의 오류가 말하고 풀이는 그 경로에서 한다 |
| `POST /v1/branches/{branch_id}/conflicts/{conflict_id}:resolve` | 알려진 한계 | 충돌 풀기, 브랜치를 최신으로 맞추기, 타입 합치기와 승격 기능은 없다. 브랜치를 만들고 항목을 넣고 제안하며 충돌은 읽는다(`GET /v1/branches/{branch_id}/conflicts`) |
| `POST /v1/branches/{branch_id}/type-merges` | 알려진 한계 | 충돌 풀기, 브랜치를 최신으로 맞추기, 타입 합치기와 승격 기능은 없다 |
| `POST /v1/branches/{branch_id}/type-promotions` | 알려진 한계 | 충돌 풀기, 브랜치를 최신으로 맞추기, 타입 합치기와 승격 기능은 없다 |
| `POST /v1/branches/{branch_id}:align` | 알려진 한계 | 충돌 풀기, 브랜치를 최신으로 맞추기, 타입 합치기와 승격 기능은 없다 |
| `GET /v1/catalog/defaults` | 알려진 한계 | 기본값의 목록은 제품에 없다. 서버가 쓰는 값 가운데 공개해도 되는 것은 `GET /v1/capabilities`가 준다 |
| `GET /v1/catalog/event-codes/{code}` | REST로 된다(다른 경로) | 한 건을 따로 읽는 길은 없어도 목록 `GET /v1/catalog/event-codes`가 모든 이벤트 코드와 뜻을 준다 |
| `GET /v1/catalog/queries` | 알려진 한계 | 사전 정의 질의의 카탈로그는 제품에 없다(사전 정의 질의 자체가 넷은 없다) |
| `GET /v1/collectors` | REST로 된다(다른 경로) | 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 데이터셋, 피드, 정제, 기대 조건, 일정을 모두 담는다. 조각을 따로 읽는 경로는 없다 |
| `GET /v1/competency-questions` | 알려진 한계 | 역량 질문과 충족률 기능은 없다 |
| `GET /v1/datasets` | REST로 된다(다른 경로) | 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 데이터셋, 피드, 정제, 기대 조건, 일정을 모두 담는다. 조각을 따로 읽는 경로는 없다 |
| `POST /v1/datasets/{dataset_id}:preview` | REST로 된다(다른 경로) | 칸 샘플은 `POST /v1/definition-items:preview`와 소스 탐색(`POST /v1/sources/{source_id}:introspect`)이 준다 |
| `POST /v1/definition-imports` | REST로 된다(다른 경로) | 정의 들이기는 `ingest import`와 `model apply`가 하는 일이고 REST로는 항목마다 `POST /v1/source-definitions`, `/v1/mapping-definitions`, `/v1/type-overlays` 같은 쓰기 경로가 한다(제안과 승인을 거친다) |
| `GET /v1/definition-sets/{from}/diff/{to}` | 알려진 한계 | 두 정의 묶음의 차이를 보는 기능은 없다. 항목 하나의 차이는 `GET /v1/definition-items/{item_id}/diff`가 준다 |
| `POST /v1/definition-sets/{set_no}/exports` | REST로 된다(다른 경로) | 정의 내보내기는 `model export`가 하는 일이고 REST로는 항목마다 `GET /v1/definition-items/{item_id}`가 문서를 준다. 묶음의 이력은 이 결정이 더한 `GET /v1/definition-sets`가 준다 |
| `GET /v1/definitions-overview` | 알려진 한계 | 정의 개요 기능은 없다. 상태는 `GET /v1/definitions-status`, 이어짐은 `GET /v1/definitions-lineage`가 준다 |
| `GET /v1/directory/subjects` | 알려진 한계 | 사람과 그룹 찾기 기능은 없다 |
| `GET /v1/expectations` | REST로 된다(다른 경로) | 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 데이터셋, 피드, 정제, 기대 조건, 일정을 모두 담는다. 조각을 따로 읽는 경로는 없다 |
| `GET /v1/feed-flows` | REST로 된다(다른 경로) | 제품이 붙잡아 두는 것은 둘이다. 안전장치가 멈춘 실행과 비밀 유출로 보류된 소스다. 앞의 것은 `GET /v1/sync-runs`(`filter[stage][equals]=awaiting_confirmation`)로 보고 `POST /v1/sync-runs/{run_id}:confirm`과 `:discard`로 풀고 버리며, 뒤의 것은 `POST /v1/secrets/{secret_id}:hold-sources`와 `:release-sources`로 하고 소스의 `kafka` 상태가 보류를 말한다. 소스를 잠시 막는 차단기는 시간이 지나면 저절로 풀리고 `breaker_open_until`로 보이며 사람이 푸는 기능은 제품에 없다 |
| `POST /v1/feed-flows/{id}:discard` | REST로 된다(다른 경로) | 제품이 붙잡아 두는 것은 둘이다. 안전장치가 멈춘 실행과 비밀 유출로 보류된 소스다. 앞의 것은 `GET /v1/sync-runs`(`filter[stage][equals]=awaiting_confirmation`)로 보고 `POST /v1/sync-runs/{run_id}:confirm`과 `:discard`로 풀고 버리며, 뒤의 것은 `POST /v1/secrets/{secret_id}:hold-sources`와 `:release-sources`로 하고 소스의 `kafka` 상태가 보류를 말한다. 소스를 잠시 막는 차단기는 시간이 지나면 저절로 풀리고 `breaker_open_until`로 보이며 사람이 푸는 기능은 제품에 없다 |
| `POST /v1/feed-flows/{id}:release` | REST로 된다(다른 경로) | 제품이 붙잡아 두는 것은 둘이다. 안전장치가 멈춘 실행과 비밀 유출로 보류된 소스다. 앞의 것은 `GET /v1/sync-runs`(`filter[stage][equals]=awaiting_confirmation`)로 보고 `POST /v1/sync-runs/{run_id}:confirm`과 `:discard`로 풀고 버리며, 뒤의 것은 `POST /v1/secrets/{secret_id}:hold-sources`와 `:release-sources`로 하고 소스의 `kafka` 상태가 보류를 말한다. 소스를 잠시 막는 차단기는 시간이 지나면 저절로 풀리고 `breaker_open_until`로 보이며 사람이 푸는 기능은 제품에 없다 |
| `GET /v1/feeds` | REST로 된다(다른 경로) | 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 데이터셋, 피드, 정제, 기대 조건, 일정을 모두 담는다. 조각을 따로 읽는 경로는 없다 |
| `GET /v1/kgs/{kg}/changes` | 알려진 한계 | 변경 순번으로 변경을 가져가는 기능은 없다. 이벤트(`GET /v1/events`)가 변동을 알린다 |
| `GET /v1/kgs/{kg}/completeness-declarations` | 알려진 한계 | 완전성 선언과 대기 중인 값 기능은 없다 |
| `GET /v1/kgs/{kg}/graph-versions/{kg_version_id}` | REST로 된다(다른 경로) | 한 건을 따로 읽는 길은 없어도 `GET /v1/kgs/{kg}/graph-versions`가 모든 확정 버전을 주고 두 버전의 차이도 있다 |
| `GET /v1/kgs/{kg}/issues` | 알려진 한계 | 문제 목록과 "KG가 틀렸다" 알리기 기능은 없다 |
| `POST /v1/kgs/{kg}/issues/{issue_id}:open-proposal` | 알려진 한계 | 문제 목록과 "KG가 틀렸다" 알리기 기능은 없다 |
| `GET /v1/kgs/{kg}/links` | 알려진 한계 | 링크를 KG 단위로 찾고 한 건을 읽는 기능은 없다. 객체의 링크(`GET /v1/kgs/{kg}/objects/{object_id}/links`)는 있다 |
| `GET /v1/kgs/{kg}/links/{link_id}` | 알려진 한계 | 링크를 KG 단위로 찾고 한 건을 읽는 기능은 없다. 객체의 링크는 있다 |
| `POST /v1/kgs/{kg}/objects/{object_id}/issue-reports` | 알려진 한계 | 문제 목록과 "KG가 틀렸다" 알리기 기능은 없다 |
| `GET /v1/kgs/{kg}/pending-values` | 알려진 한계 | 완전성 선언과 대기 중인 값 기능은 없다 |
| `POST /v1/kgs/{kg}/queries:changes` | 알려진 한계 | 변경 순번으로 변경을 가져가는 기능은 없다. 이벤트(`GET /v1/events`)가 변동을 알린다 |
| `POST /v1/kgs/{kg}/queries:competency` | 알려진 한계 | 역량 질문과 충족률 기능은 없다 |
| `POST /v1/kgs/{kg}/queries:containment` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `POST /v1/kgs/{kg}/queries:exposure` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `POST /v1/kgs/{kg}/queries:paths` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`, `queries:reach`가 대신한다 |
| `POST /v1/kgs/{kg}/queries:versions` | 알려진 한계 | 사전 정의 질의 넷(포함, 노출, 경로, 버전)은 없다. 저장한 질의와 `queries:run`이 대신한다 |
| `GET /v1/kgs/{kg}/scopes` | 알려진 한계 | 저장해 둔 범위와 대량 읽기 기능은 없다 |
| `POST /v1/kgs/{kg}/scopes` | 알려진 한계 | 저장해 둔 범위와 대량 읽기 기능은 없다 |
| `DELETE /v1/kgs/{kg}/scopes/{scope_id}` | 알려진 한계 | 저장해 둔 범위와 대량 읽기 기능은 없다 |
| `POST /v1/kgs/{kg}/scopes/{scope_id}/bulk-reads` | 알려진 한계 | 저장해 둔 범위와 대량 읽기 기능은 없다 |
| `POST /v1/kgs/{kg}/serving-pins` | 알려진 한계 | 질의가 읽는 버전을 고정하는 기능은 없다 |
| `DELETE /v1/kgs/{kg}/serving-pins/{pin_id}` | 알려진 한계 | 질의가 읽는 버전을 고정하는 기능은 없다 |
| `GET /v1/master-keys` | 알려진 한계 | 마스터 키를 목록으로 보고 다시 감싸고 물리는 기능은 제품에 없다(코드를 확인했다). 있는 것은 키 파일을 만드는 `praxium secret keygen`과 비밀이 어느 키로 봉해졌는지 보이는 `key_id`뿐이고, 앞의 것은 예외다(아래 예외 4) |
| `POST /v1/master-keys/{key_id}:retire` | 알려진 한계 | 마스터 키를 목록으로 보고 다시 감싸고 물리는 기능은 제품에 없다(아래 예외 4 참고) |
| `POST /v1/master-keys/{key_id}:rewrap` | 알려진 한계 | 마스터 키를 목록으로 보고 다시 감싸고 물리는 기능은 제품에 없다(아래 예외 4 참고) |
| `GET /v1/object-types/{type_id}/feed-candidates` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기 기능은 없다 |
| `GET /v1/object-types/{type_id}/feed-table` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기 기능은 없다 |
| `GET /v1/object-types/{type_id}/usage` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기 기능은 없다 |
| `GET /v1/ops/action-runs` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `GET /v1/ops/action-runs/{run_id}` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `POST /v1/ops/action-runs/{run_id}:approve` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `POST /v1/ops/action-runs/{run_id}:cancel` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `POST /v1/ops/action-runs/{run_id}:reject` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `GET /v1/ops/actions` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `POST /v1/ops/actions/{action}/runs` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `POST /v1/ops/actions/{action}:dry-run` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `POST /v1/ops/diagnose` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `GET /v1/ops/rollout` | 알려진 한계 | 제품 자신의 운영 액션(요청, 승인, 진단, 올리는 중의 상태) 기능은 없다. 그 가운데 제품에 있는 일은 각자의 경로가 한다(비밀로 소스 붙들기 `:hold-sources`, 원본 내용 지우기 `POST /v1/kgs/{kg}/raw-record-masks`) |
| `GET /v1/owners` | 알려진 한계 | 담당자 모아 보기 기능은 없다 |
| `POST /v1/parsers:probe` | 알려진 한계 | 샘플 문서로 파서를 시험하는 기능은 없다. 소스 탐색(`POST /v1/sources/{source_id}:introspect`)이 대신한다 |
| `GET /v1/proposals/{proposal_id}/checks` | REST로 된다(다른 경로) | 검사는 `POST /v1/proposals/{proposal_id}:dry-run`과 `POST /v1/proposals:validate`가 준다 |
| `GET /v1/proposals/{proposal_id}/revert-preview` | REST로 된다(다른 경로) | 되돌림은 앞으로 나아가는 새 변경이고(ADR-0014) `POST /v1/definition-sets/{set_no}/restores`가 미리 보기(`dry_run`)와 함께 한다 |
| `POST /v1/proposals/{proposal_id}/reverts` | REST로 된다(다른 경로) | 되돌림은 앞으로 나아가는 새 변경이고(ADR-0014) `POST /v1/definition-sets/{set_no}/restores`가 미리 보기(`dry_run`)와 함께 한다 |
| `POST /v1/proposals/{proposal_id}:enqueue` | REST로 된다(다른 경로) | 승인된 제안은 병합 줄에 저절로 들어가고 `GET /v1/merge-queue`가 보여 준다. 줄 세우는 따로 된 걸음이 제품에 없다 |
| `GET /v1/refinements` | REST로 된다(다른 경로) | 소스 정의 한 건(`GET /v1/source-definitions/{source_id}`)이 데이터셋, 피드, 정제, 기대 조건, 일정을 모두 담는다. 조각을 따로 읽는 경로는 없다 |
| `GET /v1/schedules` | REST로 된다(다른 경로) | 일정과 다음 실행 시각은 `GET /v1/sources/{source_id}`의 `schedule`(`every_seconds`, `next_at`, `paused`)이 준다 |
| `POST /v1/schedules/{id}:run-now` | REST로 된다(다른 경로) | 지금 한 번 돌리기는 `POST /v1/sync-runs`가 한다(일정과 무관하게 실행을 시작한다) |
| `GET /v1/secrets/{secret_id}/versions` | REST로 된다(다른 경로) | 비밀 한 건(`GET /v1/secrets/{secret_id}`)이 버전 목록(번호, 만든 때, 폐기한 때)을 담는다 |
| `POST /v1/secrets/{secret_id}/versions/{version}:check` | 알려진 한계 | 비밀 한 버전만 따로 점검하는 기능은 없다. 비밀을 쓰는 소스의 연결 점검은 `POST /v1/sources/{source_id}:check`가 한다 |
| `GET /v1/settings` | 예외 | 설정은 서버를 시작하는 플래그다(예외 3). 승인을 줄이는 설정(`-solo-approval`), 인증 방식, 저장소와 주소는 그것으로 지키려는 서버를 그 서버의 API로 바꿀 수 있으면 훔친 관리자 토큰 하나가 제어를 푸는 길이 되고, 소켓과 저장소 연결은 다시 시작해야 바뀐다. 공개해도 되는 값은 `GET /v1/capabilities`와 `GET /v1/server-info`가 준다. 설정의 이력은 없다(플래그에는 이력이 없다) |
| `PATCH /v1/settings` | 예외 | 설정은 서버를 시작하는 플래그다(예외 3). 승인을 줄이는 설정(`-solo-approval`), 인증 방식, 저장소와 주소는 그것으로 지키려는 서버를 그 서버의 API로 바꿀 수 있으면 훔친 관리자 토큰 하나가 제어를 푸는 길이 되고, 소켓과 저장소 연결은 다시 시작해야 바뀐다. 공개해도 되는 값은 `GET /v1/capabilities`와 `GET /v1/server-info`가 준다. 설정의 이력은 없다(플래그에는 이력이 없다) |
| `GET /v1/settings/{name}/revisions` | 예외 | 설정은 서버를 시작하는 플래그다(예외 3). 승인을 줄이는 설정(`-solo-approval`), 인증 방식, 저장소와 주소는 그것으로 지키려는 서버를 그 서버의 API로 바꿀 수 있으면 훔친 관리자 토큰 하나가 제어를 푸는 길이 되고, 소켓과 저장소 연결은 다시 시작해야 바뀐다. 공개해도 되는 값은 `GET /v1/capabilities`와 `GET /v1/server-info`가 준다. 설정의 이력은 없다(플래그에는 이력이 없다) |
| `GET /v1/similar-type-pairs` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기 기능은 없다 |
| `GET /v1/sources/{source_id}/upload-template` | 알려진 한계 | 엑셀과 CSV 칸 견본을 내려받는 기능은 없다 |
| `POST /v1/sources/{source_id}/uploads` | W5a | 파일 소스 올리기와 소스 일시 정지와 재개는 W5a(ADR-0254)가 낸다. 경로 이름이 W5a와 다르면 W5a의 것이 맞다 |
| `POST /v1/sources/{source_id}:pause` | W5a | 파일 소스 올리기와 소스 일시 정지와 재개는 W5a(ADR-0254)가 낸다. 경로 이름이 W5a와 다르면 W5a의 것이 맞다 |
| `POST /v1/sources/{source_id}:push` | REST로 된다(다른 경로) | 푸시는 묶음은 `POST /v1/ingest/envelopes`, 변경 이벤트는 `POST /v1/sources/{source_id}/datasets/{dataset_id}/change-events`가 하고, 받는 웹훅은 이번에 더한 `:receive`가 한다 |
| `POST /v1/sources/{source_id}:resume` | W5a | 파일 소스 올리기와 소스 일시 정지와 재개는 W5a(ADR-0254)가 낸다. 경로 이름이 W5a와 다르면 W5a의 것이 맞다 |
| `POST /v1/sync-runs/{run_id}/replays` | 알려진 한계 | 저장해 둔 원본으로 뒤 단계만 다시 돌리는 기능(리플레이)은 없다. 실행을 처음부터 다시 하는 것은 `POST /v1/sync-runs`가 한다 |
| `GET /v1/sync-runs/{run_id}/samples` | REST로 된다(다른 경로) | 단계별 건수와 샘플은 실행 보고 `GET /v1/sync-runs/{run_id}`가 담는다 |
| `GET /v1/sync-runs/{run_id}/stages` | REST로 된다(다른 경로) | 단계별 건수와 샘플은 실행 보고 `GET /v1/sync-runs/{run_id}`가 담는다 |
| `POST /v1/type-similarity-checks` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기 기능은 없다 |
| `GET /v1/type-usage` | 알려진 한계 | 비슷한 타입 찾기, 타입의 쓰임, 타입 쪽 피드 보기 기능은 없다 |

## 이유

- **역할 변경에 승인 흐름을 새로 만들지 않는다.** 접근 제어 문서는 부여와 회수를 `admin`의 일로 정하고 제안과 승인은 정의의 변경에만 있다. 둘째 승인 경로를 사용자와 부여에 더하면 두 가지 승인 모델이 생긴다. 그 대신 승인 규칙의 정신(자기가 자기를 바꾸지 못한다, 마지막 관리자를 지킨다, 이유와 변경 전후를 감사에 남긴다)을 변경 자체에 넣었다. 더 강한 통제(`admin` 부여는 둘째 관리자의 승인)가 필요해지면 별도의 결정으로 한다.
- **다시 켜는 순간 옛 토큰을 폐기한다.** 끈 사용자의 토큰이 만료 전이면 켜는 순간 되살아난다. 끈 이유가 토큰의 유출일 수 있어서 안전한 쪽을 기본으로 했다.
- **토큰 교체의 유예는 만료를 줄이는 것으로 한다.** 옛 토큰의 만료 시각을 `min(만료, 지금 + 유예)`로 당긴다. 새 상태나 새 검사 길을 만들지 않고 이미 시험된 만료 길을 쓴다.
- **웹훅 키는 소스 밑에 둔다.** 키 id가 해시라 사람과 웹훅 id로 거꾸로 읽을 수 없고, 선언된 웹훅 목록과 합쳐야 "아직 발급하지 않은 웹훅"을 보일 수 있다.
- **호환을 `server-info`의 구역으로 한다**(결정 3).
- **원본 레코드와 마스킹 목록은 캐시에 남기지 않는다.** 소스의 값은 호출자의 부여로만 읽을 수 있고 부여는 바뀐다. 태그를 주면 캐시가 값을 오래 남기는 것을 돕는다. 그래서 W4의 목록 규칙에서 이 둘만 `no-store`와 태그 없음으로 둔다.
- **받는 웹훅의 입구는 서버의 보통 경로 처리에 넣지 않고 입구의 자리(`Mounts`)로 넘긴다.** 증명 전의 호출이 서버의 본문 한도, 계정별 호출 수, 멱등 키 검사 어디에도 자리를 잡지 않고 입구 자신의 한도(동시 호출, 본문 메모리, 웹훅마다의 속도)만 받는다. 계약에는 보통 경로로 올라 일치 시험이 지킨다.
- **원본을 읽을 때 새 마스킹 규칙을 만들지 않는다.** 샘플과 같은 한 함수(`ColumnMask`)에 읽는 사람의 한도만 달리 준다. 한 함수라 두 길의 가려짐이 어긋나지 않고, 차이는 한도 하나뿐이다(샘플은 가장 낮은 등급).

## 대안과 기각 사유

- 역할 변경을 제안과 승인으로 한다: 위 이유. 기각.
- `GET /v1/server-info/compat`: 경로 이름 규칙에 맞지 않고 읽는 사람과 목적이 `server-info`와 같다. 기각.
- 원본 레코드를 타입 읽기 권한으로 행마다 거른다: 줄에서 객체를 되짚는 계산이 필요해 이번에 없다. 일부 줄을 가리는 것보다 아무 줄도 안 주는 쪽이 새는 것이 없다. 기각.
- 웹훅 키를 `POST /v1/webhook-keys`처럼 평평한 자원으로 둔다: 키 id에서 웹훅 id를 되찾을 수 없다. 기각.
- 계획 경로를 전부 구현한다: 제품에 없는 기능까지 만들게 된다. 기능이 있는 것만 REST로 하고 없는 것은 알려진 한계로 둔다. 기각.
- 입구를 서버의 보통 경로 처리에 넣는다: 증명 전의 호출이 서버의 한도를 쓰고 멱등 키 규칙과 맞지 않는다. 기각.
- 마스터 키 관리를 REST로 한다: 기능이 아직 없고, 뿌리 키를 API 하나로 다루게 된다. 기각.

## 결과

- 계약에 경로 열네 개(`users/{id}` 읽기와 `PATCH`, `:enable`, `:rotate-token`, 웹훅 키 여섯, 받는 웹훅 호출, 정의 묶음의 이력, 원본 레코드와 마스킹 목록 둘)와 `server-info`의 `compat` 구역이 더해진다. 깨는 변경은 없다(더하기만). `:disable`의 설명이 "되돌릴 수 없다"에서 "`:enable`로 되돌린다"로 바뀐다.
- 서비스 계정의 토큰에 `replaced_by`, `rotated_at`이 더해진다(저장 형식은 같은 버전의 선택 필드이고 옛 빌드는 무시한다).
- 신원 저장소 레코드와 마이그레이션은 바뀌지 않는다(마이그레이션 0037은 쓰지 않는다). 신호의 실행은 기존 표시 열(`signal_pending_at`)과 실행 기록의 `counts`를 쓴다.
- 요구사항 REQ-1910부터 REQ-1929까지가 이 결정의 것이다.
