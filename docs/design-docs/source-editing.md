---
title: 정의의 쓰기, 시크릿, 경로, 화면 — 소스와 매핑을 편집하는 경로
kind: guide
status: active
follows:
  - docs/design-docs/adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md
  - docs/design-docs/adr/0014-definitions-branches-revert.md
---
# 정의의 쓰기, 시크릿, 경로, 화면

[ADR-0058](adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md)의 자세한 내용 가운데 소스와 매핑을 편집하는 경로예요. **이 문서는 아직 구현하지 않은 설계(예정)예요.** 명령줄의 가져오기(1.5)와 그 값 거절(1.4)만 구현됐어요. 소스 정의의 모양은 [소스와 어댑터](sources-and-adapters.md)에, 수집을 돌리는 쪽은 [수집 서비스와 실행](ingestion-service.md)에 있어요. 정의 오류의 구조화는 [ADR-0070](adr/0070-definition-errors-with-place-and-code-many-at-once.md)으로 병합됐고, 시크릿 저장소, 화면의 쓰기 기반, 쓰지 않고 차이를 내는 경로는 별도의 변경이 구현하고 있어요. 화면을 이 저장소에서 만든다는 것은 [ADR-0069](adr/0069-screens-live-in-this-repo-and-stay-replaceable.md)가 정했어요. 예시의 이름과 주소는 지어낸 것이에요.

## 1. 정의 저장소의 종류 둘과 직접 적용

### 1.1 항목의 종류
정의 저장소([정의 설계](definitions.md) 3-1)에 항목의 종류 둘을 더해요.

| 종류 | 문서 | 이름 |
|---|---|---|
| `source` | 소스 정의 문서 하나 | 소스 id |
| `mapping` | 매핑 문서 하나(정제, 피드, 링크 정의) | 매핑 id. 소스 id와 같을 수 있어요(종류가 달라요). 저장소는 항목의 이름이 겹치는 것을 막지 않으므로(코드로 확인했어요) 같은 종류 안의 중복은 직접 적용 단계가 거절해요 |

[정의 설계](definitions.md)는 피드와 링크 정의를 종류별 항목으로 두는 모양이에요. 이 설계는 **문서 하나가 항목 하나**로 시작해요. 문서 안의 모든 것에 겹치지 않는 id가 있어서 나중에 기계적으로 나눌 수 있어요. 나눠도 읽기 계약은 그대로예요(2절).

### 1.2 직접 적용
쓰기는 소스 전용 경로가 아니라 **모든 정의 종류의 같은 경로**예요(ADR-0245). 소스는 `POST|PUT|DELETE /v1/source-definitions`, 매핑은 `/v1/mapping-definitions`, 여러 항목은 `POST /v1/proposals`이고, 검사는 경로 끝에 `:validate`예요. 호출은 [ADR-0014](adr/0014-definitions-branches-revert.md)의 브랜치, 제안, 병합을 거치고, 검토를 줄이는 길은 서버 정책 `solo_approval`(승인 능력이 있는 사람이 쓰면 본인이 승인하고 병합해요)뿐이에요. 호출하는 쪽이 짧은 길을 고르는 경로는 없어요.

**본문**은 계획된 일괄 쓰기(브랜치의 `items:batch`)와 같은 용어로 정하고, 같은 스키마를 브랜치의 일괄 쓰기가 쓰게 해요.

```json
{"message": "소스 추가", "items": [
  {"item_id": "itm_01", "if_match": "<ETag>", "body": {…}},
  {"kind": "source", "name": "src_cmdb", "body": {…}}
]}
```

- 한 요청에 여러 항목이에요. 항목마다 하는 일은 이번에는 쓰기뿐이에요.
- 있던 항목은 `item_id`와 `if_match`(읽기 응답이 준 `ETag`, `If-Match`와 같은 뜻)를 보내고, 새 항목은 `kind`와 `name`을 보내요(`if_match`는 없음이에요). `kind`는 `source`와 `mapping`만 받고 다른 종류(`type_overlay` 등)는 거절해요.
- `body`는 문서 전체예요. 부분 쓰기는 받지 않아요. `message`는 전체의 메시지예요.
- 오류는 [ADR-0070](adr/0070-definition-errors-with-place-and-code-many-at-once.md)의 형식(`document`, `pointer`, `code`, `params`, `message`)에 **어느 항목인지 가리키는 `item` 색인**(요청의 `items` 안의 순번)을 더해 내요.

- 서버는 저장하기 전에 **합친 결과**(KG의 모든 소스와 매핑)를 컴파일하고 깨지면 거절해요. 컬럼을 지운 소스와 그것을 읽던 매핑을 한 번에 고칠 수 있고, 최신 정의 세트는 언제나 컴파일돼요.
- 다른 항목만 바뀌어 최신 정의 세트가 달라진 경우 서버가 최신 정의 세트를 다시 읽고 한 번 더 해요. 항목의 기대값이 어긋나면 412예요.
- `:validate`는 저장하지 않고 합친 결과를 검사해 오류의 목록을 줘요. 아무것도 바꾸지 않고 외부에 접속하지 않으므로 **읽는 권한**으로 돼요.
- 소스에 `"disabled": true`를 둬서 실행을 막아요. 삭제는 이번에 없어요.
- 수집하는 동안에는 그 소스의 정의 리비전이 고정되고 적용은 그때의 최신 정의 세트로 해요. 실행 기록의 세트 번호는 적용한 세트예요([수집 서비스와 실행](ingestion-service.md) 4.1).

### 1.3 내용에 따른 능력
저장하는 사람이 가져야 할 능력이 **항목의 내용**에 따라 달라요. `edit_definitions`와 `run_sources`는 이미 있는 권한이고(`inspect_sources`도 그래요) 이 설계가 쓰임을 정해요.

| 저장의 내용 | 필요한 능력 |
|---|---|
| 소스를 새로 만든다 | `edit_definitions`와 `run_sources` 둘 다 |
| `connection`의 주소, 스킴, 포트, 시크릿 참조, TLS 설정을 바꾼다 | 둘 다 |
| **`connection.auth` 전체**(종류, 토큰 요청의 경로와 본문, `credentials_in`, `token_from`, `send`, 보내는 헤더와 `headers`)를 바꾼다 | 둘 다 |
| `connection.headers`와 `ca_pem`과 `tls.pins`(인증서 고정)를 바꾼다 | 둘 다 |
| 한도를 기본보다 올리는 값(`timeout_seconds`, `requests_per_second`, `max_response_bytes`, `max_retry_wait_seconds`, 페이지의 `max_pages`와 `size`, 레코드 하나의 원소 수 `max_elements`)을 올린다 | 둘 다(낮추는 것은 `edit_definitions`만) |
| `post_reads`를 켠다, 또는 `post_reads`가 켜진 데이터셋의 요청(메서드, 경로, 본문)을 바꾼다 | 둘 다 |
| 요청 본문에 시크릿이나 토큰의 플레이스홀더(`{{credential.<필드>}}`, `{{auth.token}}`)가 들어 있는 값을 추가하거나 바꾼다 | 둘 다 |
| 소스의 `id`, `collector`, `version`을 바꾸거나 멈춘 소스를 다시 켠다, 파일 한도(`limits`)를 올린다, `post_reads` 데이터셋의 페이지(`cursor_param`과 `size_param`이 본문에 쓰여요)를 바꾼다, 페이지 크기를 지우거나(서버가 크기를 정해요) 새 데이터셋에 1,000을 넘는 크기를 쓴다 | 둘 다 |
| 그 밖(`GET` 데이터셋의 경로를 포함한 데이터셋, 컬럼, 매핑, 응답 형식 `response_format`, `records_path`(`[*]` 포함), `missing_array`, 낮추는 한도, 이름) | `edit_definitions`만 |

이 표를 한 곳에서 판정하는 것이 `core.ingest`의 `ClassifyChange(before, after)`예요(ADR-0100). 저장하기 전의 정의와 저장하려는 정의를 비교해 접속 변경(`connection`)인지 매핑만의 변경(`mapping`)인지와 이유의 목록을 돌려주는 순수 함수이고, 정의를 저장하는 쪽이 이 함수를 불러 필요한 능력을 정해요. 이 함수는 두 정의에 기본값을 채워 비교하고, 매핑만의 변경이라고 적어 둔 필드(`changeClasses`)를 뺀 나머지가 하나라도 다르면 접속 변경(이유 `other`)으로 봐서, 정의에 필드가 더해져도 분류를 정할 때까지는 이중 권한이 걸려요. 이 함수를 부르는 정의 저장소의 경로는 아직 없어서 함수와 테스트만 있어요. 새 소스는 언제나 접속 변경이에요. 토큰 요청의 주소(`auth.request.url`, `path`), 그 `ca_pem`, `headers`, `auth.expires_in_path`를 바꾸는 일도 접속 변경이라 `edit_definitions`와 `run_sources`가 모두 필요해요(ADR-0106).

"둘 다 가진 주체"는 지금의 역할 표로는 `editor`와 `operator`를 함께 가진 주체예요(`edit_definitions`는 `editor`에게, `run_sources`는 `operator`에게만 있어서 한 역할로는 안 돼요). `local`의 화면용 토큰은 `admin`까지 있어 둘 다 가져요.

남는 한계: **`edit_definitions`와 `inspect_sources`를 가진 주체는 저장된 소스의 시크릿으로, 허용된 호스트의 아무 경로에나 `GET`을 보낼 수 있어요.** 데이터셋을 정의하는 일이 곧 그 일이에요. 보안 검토 1의 범위에 이 경계를 넣어요(9절).

### 1.4 값처럼 보이는 것의 거절
리비전은 지워지지 않아서 헤더, 질의, SQL에 적은 값이 영원히 남아요. 저장할 때 **확실한 것만** 거절해요.

- 헤더의 거절 목록(`Authorization` 등. [소스와 어댑터](sources-and-adapters.md) 8절)
- `password`, `token`, `api_key`, `secret` 형태의 `이름=값`
- 주소 안의 계정(`https://user:pass@…`)
- 개인 키의 시작 줄

`ca_pem`(인증서)은 통과시켜요. 거절하지 못하는 것(값처럼 안 보이는 값)은 시크릿 참조를 쓰라는 안내와 한계로 적어요.

명령줄의 가져오기(1.5)가 이 거절을 구현했어요(`core.ingest`의 `SecretValues`, ADR-0132). 헤더의 거절 목록은 소스를 읽을 때의 검사가 이미 거절해요. 이름 목록은 `password`, `passwd`, `token`, `access_token`, `refresh_token`, `api_key`, `apikey`, `x_api_key`, `secret`, `client_secret`, `authorization`(대소문자와 `-`·`_`를 구분하지 않는 전체 이름)이고, 문자열 속의 `이름=값`(사이에 빈칸이 없는 것)과 소스 정의에서 그 이름의 필드에 적은 문자열을 거절해요. 값이 플레이스홀더(`{{…}}`)나 SQL의 매개변수(`?`, `$1`, `:이름`, `%s`)이거나 비었으면 거절하지 않아요. 오류는 위치와 이름만 말하고 값을 되풀이하지 않아요.

### 1.5 파일과의 왕복
- 가져오기는 저장 경로 그대로예요(파일의 문서를 항목으로 저장). 내보내기는 읽기 경로예요.
- **명령줄의 가져오기는 구현됐어요**([ADR-0132](adr/0132-import-of-definitions-key-generation-and-a-named-key-link.md)). `praxium ingest import -data-dir -source -mapping [-message]`가 소스와 매핑을 종류 `source`와 `mapping`의 항목으로 저장해요(이름은 문서의 id, 출처는 `import`). 저장은 직접 적용이 아니라 한 번에 끝나는 제안이에요: 브랜치, 제안, 단독 승인, 합친 세트의 검사를 거친 병합([ADR-0143](adr/0143-one-shot-proposals-and-the-check-of-the-merge.md)). 저장하기 전에 저장소의 모든 소스와 매핑에 새 문서를 더해 새 흐름의 컴파일로 함께 컴파일하고, 같은 종류 안에서 이름이 겹치는 항목, 문서의 id와 다른 이름의 항목, 매핑 사이에서 겹치는 피드·정제·링크 정의의 id를 거절하고, 1.4의 값처럼 보이는 것을 거절해요. 여러 소스를 한 계획으로 읽는 처리 경로(`<소스 id>.<데이터셋 id>`)가 생기기 전이라 매핑 하나는 소스 하나(id가 같은 소스, 아니면 읽는 데이터셋을 모두 정의하는 소스 하나)와 짝지어 컴파일해요. 서버의 REST 쓰기(1.2), 소스·매핑의 삭제, 내보내기, `ingest run`이 저장소에 직접 적용하는 일(아래)은 아직 예정이에요.
- 명령줄의 `ingest run -source -mapping`은 데이터 폴더가 있으면 그 문서들을 `ingest import`와 같은 경로(한 번에 끝나는 제안)로 저장소에 저장한 뒤 그 소스를 수집해요. 옛 매핑 파일(id 없음)을 적용할 때의 매핑 id는 `-source`의 id와 같아요(다시 실행하면 같은 항목이 바뀌어요. 종류가 다르면 이름이 같아도 되는 것을 코드로 확인했어요). 피드 id가 다른 문서의 것과 겹치면 어느 문서의 무엇과 겹치는지를 말해요.
- 가져온 정의가 없는 시크릿을 가리켜도 저장은 돼요. 실행과 점검이 "이 시크릿을 넣으라"로 답해요(저장을 막으면 가져오기의 순서가 꼬여요).

## 2. 정의의 읽기와 오류

### 2.1 읽기
문서의 읽기는 정의 항목으로 해요: 종류로 거른 목록(`GET /v1/definition-items?filter[kind][equals]=mapping`. [REST 설계](rest-api.md)의 필터 문법 그대로이고 자원이 늘지 않아요)과 항목 하나와 그 리비전 이력(`GET /v1/definition-items/{item_id}`, 이미 계획된 경로)이에요. **`/v1/mappings`는 열지 않아요.** 문서에서 뽑아 내는 `/v1/feeds`와 `/v1/refinements`(피드와 정제의 id가 KG 안에서 겹치지 않으므로 가능해요)는 뒤에 열어요. 그러면 나중에 문서를 항목으로 나눠도 읽기 계약이 그대로예요. 소스의 읽기 `/v1/sources`는 계획된 자원이라 이번에 열어요.

### 2.2 정의의 오류
[ADR-0070](adr/0070-definition-errors-with-place-and-code-many-at-once.md)이 구조화했어요. 소스와 매핑의 검사는 `document`, `pointer`, `code`, `params`, `message`를 가진 오류의 목록을 내고 서로 무관한 오류는 한 번에 모두 내요. `params`에는 후보 목록을 실어서 문장이 주는 도움을 화면도 줘요. 코드의 목록은 `GET /v1/catalog/error-codes`로 내고, 화면의 한국어 사전이 그 목록을 모두 포함하는지를 `data` 계층의 테스트가 봐요. 모르는 코드는 영어 문장을 보여요. 이 설계가 더하는 것은 한 요청에 항목이 여럿일 때 어느 항목의 오류인지 가리키는 `item` 색인이에요(1.2).

## 3. 시크릿
시크릿의 저장, 키, 권한의 규칙은 [시크릿과 암호화](secrets-and-encryption.md)가 정해요(이 설계가 그 문서를 고쳤어요). 이 절은 소스와 관련된 점만 적어요.

- **참조와 플레이스홀더.** 정의의 참조는 `{"secret_id": "…"}`이에요. 시크릿 id는 사람이 정하고 id의 문법을 따라요. 플레이스홀더 `{{credential.<필드>}}`와 `{{auth.token}}`은 요청 본문의 값 전체로만(토큰 요청과 데이터 요청이 같은 규칙), 문자열 치환이 아니라 값 단위로 바뀌어요. 헤더에는 `auth.headers`의 구조(`name`, `from`, `prefix`)로 보내요. 주소(경로, 질의)에는 둘 수 없어요. 키를 질의 인자로 받는 API는 이번에 연결하지 못해요([소스와 어댑터](sources-and-adapters.md) 3.3).
- 시크릿의 저장, 암호화, 범위와 허용 주소의 지정, 포트 셋, 쓰기 전용은 시크릿 저장소를 만드는 별도의 변경(REQ-403부터 REQ-406까지)이 구현해요. 아래는 그것을 소스와 연결하는 점이에요.
- **종류와 필드.** 시크릿은 종류(지금은 `password`: `username`, `password` / `token`: `token`)와 이름 붙은 필드를 가져요.
- **범위 지정.** 시크릿은 `scope`(소스 id의 목록, 보통 하나)와 `allowed_hosts`(호스트와 포트의 목록)를 가져요. 복호화할 때 한 곳에서 (1) 참조한 소스가 범위 안인가 (2) 접속하려는 주소가 목록 안인가를 확인해요. 소스 화면에서 바로 등록하면 둘이 자동으로 채워져요. 범위와 주소 목록을 바꾸는 일은 등록과 교체와 같은 권한이 필요하고 감사에 남아요.
- **포트 셋.** 쓰기, 복호화, 메타예요. REST 어댑터의 조립에는 복호화가 없는 것만 줘요(구조 테스트). 복호화하는 것은 워커의 수집 부분과 그 부분이 부르는 점검과 소스 탐색뿐이에요.
- **마스터 키.** 대칭 키 파일 하나예요. 위치는 5절의 표에 있어요. 키가 없으면(폴더를 다른 기계로 옮긴 경우) "시크릿을 다시 넣으라"고 답해요. KG의 해시 키는 시크릿 저장소에 두지 않으므로 이 경우에도 수집은 돼요([수집 서비스와 실행](ingestion-service.md) 9절).
- 값은 쓰기 전용이에요. 목록은 이름, 종류, 만든 때, 버전, 연결된 소스와 주소만 보여 줘요. 소스가 참조하는 시크릿은 삭제할 수 없고 폐기의 단위는 버전이에요.
- 명령줄은 저장소 없이 한 번 실행할 때 `ingest run -credential <시크릿 id>.<필드>=<파일>`로 받아요(예정). 값을 인자로 받지 않아요.

## 4. REST 경로
**예정**이에요. 지금 서버에는 이 경로가 없고 `backend/internal/contract/planned/routes.json`에 예정으로 있어요. 자원의 상세는 [자원 (1)](rest-api-resources-data.md) 3절과 4절에 더해요.

| 경로 | 뜻 | 능력 |
|---|---|---|
| `GET /v1/adapters` | 어댑터와 설정의 필드, 인증과 페이지네이션의 종류, 낼 수 있는 지원 기능 | 읽기 |
| `GET /v1/sources`, `GET /v1/sources/{source_id}` | 정의, 리비전, 데이터셋별 `capabilities`, `last_sync_run` | 읽기 |
| `GET /v1/definition-items`, `GET /v1/definition-items/{item_id}` | 종류로 거른 목록(`?filter[kind][equals]=mapping`), 정의 항목 하나와 리비전 이력 | 읽기 |
| `POST /v1/proposals:validate` | 저장하지 않고 합친 결과를 검사 | 읽기 |
| `POST /v1/proposals` | 여러 항목을 한 제안으로 쓴다(1.2) | `edit_definitions`(내용에 따라 `run_sources`) |
| `POST|PUT|DELETE /v1/source-definitions`, `/v1/mapping-definitions` | 항목 하나의 쓰기(검사는 `:validate`) | `edit_definitions`(소스의 접속 변경은 `run_sources`도) |
| `POST /v1/definition-items:preview` | 서버가 가진 레코드로 계산만 하는 미리 보기(8절) | 읽기 |
| `POST /v1/sources/{source_id}:check`, `:introspect` | 저장된 소스의 점검과 소스 탐색 | `inspect_sources` |
| `POST /v1/sources:check`, `POST /v1/sources:introspect` | 저장하지 않은 정의, 또는 주소나 참조가 최신 정의 세트와 다른 정의로 | `edit_definitions`와 `run_sources` 둘 다 |
| `POST /v1/sync-runs`, `GET /v1/sync-runs`, `GET /v1/sync-runs/{run_id}` | 시작(202), 목록, 기록 | `run_sources`, 읽기 |
| `GET /v1/sync-runs/{run_id}/samples` | 실행의 문제 샘플 | `inspect_sources` |
| `POST /v1/sync-runs/{run_id}:cancel`, `:confirm`, `:discard` | 취소, 확인, 버리기 | `run_sources`(확인과 버리기는 `confirm_guards`) |
| `GET /v1/secrets`, `POST /v1/secrets`, `PATCH /v1/secrets/{secret_id}`(범위와 허용 주소 바꾸기), `POST /v1/secrets/{secret_id}/versions`, `POST /v1/secrets/{secret_id}/versions/{version}:retire`, `DELETE /v1/secrets/{secret_id}` | 시크릿. 시크릿 경로는 이 설계가 11단계에서 열기로 하므로 등록부의 `phase`와 `adr`을 그에 맞춰요 | `operator`, `admin` |

- **작업 자원(`/v1/jobs`)은 이번에 열지 않아요.** 실행 자원이 진행과 취소를 겸하고, 점검, 소스 탐색, 미리 보기는 시간 한도가 있는 동기 요청이에요. 시간 한도를 넘기는 경우가 생기면 그때 정해요(미결).
- 저장하지 않은 정의나 주소가 최신 정의 세트와 다른 정의로 접속하는 경로(`sources:check`, `sources:introspect`)는 `edit_definitions`와 `run_sources`를 둘 다 가져야 하고(정의를 쓰는 사람이 시크릿 참조와 주소를 바꿔 확인하는 일이라 위 표의 새 소스와 같아요), 시작과 취소는 `run_sources`예요. 저장된 소스의 점검과 소스 탐색은 `inspect_sources`예요. 소스 탐색의 샘플은 필드 이름이 `password`, `passwd`, `secret`, `token`, `api_key`, `apikey`, `authorization`, `credential`을 포함하면(대소문자 무시) 값을 마스킹해서 보여요. `key` 한 단어로는 마스킹하지 않아요. 마스킹한 샘플로 정의 미리 보기를 하면 마스킹한 값이 그대로 쓰여요.
- 자원마다 `meta.allowed_actions`를 내요. 화면이 "역할이 없으면 보이지 않는다"를 서버의 판단으로 해요.
- 시크릿의 등록 경로는 멱등 키 저장소에 본문 해시를 두지 않아요. 점검, 소스 탐색, 미리 보기의 응답(값의 샘플)은 보관하지 않아요.
- 새 문제 코드: 수집을 쓸 수 없는 서버, 직접 적용이 꺼짐, 시크릿이 쓰이는 중, 값처럼 보이는 것, 수집이 이미 돌고 있음, 확인을 기다리는 실행이 있음(같은 소스만).
- 이 설계가 다루는 경로의 계획된 이름(`:introspect:check`, `:pause:resume`, `:preview:suggest`, `:validate:preview`)은 바로잡았어요. 계약의 경로 이름은 `:액션` 하나예요. 같은 결함이 `feed-flows`, `master-keys`, `ops/action-runs`의 계획된 경로에 남아 있어요. 이 설계가 다루지 않는 경로라서 따로 고쳐요.

## 5. 역할, 토큰, 모드, 플래그, 감사

### 5.1 능력과 역할
| 능력 | 하는 일 |
|---|---|
| `edit_definitions` | 정의의 저장(`:apply`). 내용에 따라 `run_sources`도 필요해요(1.3) |
| `inspect_sources` | 저장된 소스의 점검과 소스 탐색, 문제 샘플 읽기 |
| `run_sources` | 저장하지 않은 정의나 주소와 시크릿 참조가 최신 정의 세트와 다른 정의로 하는 접속(점검, 소스 탐색. `edit_definitions`도 함께 필요해요), 실행과 취소 |
| `confirm_guards` | 확인 대기의 확인과 버리기 |
| 시크릿의 등록과 교체 | `operator`나 `admin` |

앞의 네 능력은 이미 역할 표에 있어요(`edit_definitions`는 `editor`, `run_sources`와 `confirm_guards`는 `operator`, `inspect_sources`는 `editor`, `operator`, `admin`). 새로 더하는 능력은 없어요. **소스를 새로 만들거나 접속을 바꾸는 저장은 `edit_definitions`와 `run_sources`를 둘 다 가진 주체**가 해요. 지금의 역할로는 `editor`와 `operator`를 함께 가진 주체예요. 한 역할만으로는 할 수 없어요.

실행의 목록과 건수는 읽기 역할이면 봐요. 문제 샘플은 `inspect_sources`만 봐요. 시크릿의 등록과 교체는 "그 소스를 범위에 가진 `operator`"여야 하지만 범위를 가진 권한 부여가 아직 없어서 **그 조건은 지키지 못해요.** `operator`나 `admin`이면 모든 소스의 시크릿에 쓸 수 있어요.

### 5.2 토큰
- **`local`의 토큰은 둘이에요.** 화면용(`viewer`, `editor`, `operator`, `admin` 넷을 함께 가진 주체)과 에이전트용(`viewer` 하나. `/mcp`가 받는 것은 이것뿐이에요). 화면용 토큰은 서버가 루프백 주소에 바인딩됐을 때만 내요(다른 주소면 `viewer`로만 떠요). 화면용 토큰은 지금처럼 화면 주소의 `#` 뒤에 실어 전하고, 에이전트용 토큰은 터미널에 따로 한 줄로 내요.

### 5.3 운영 모드에서 기능을 켜기
이 기능 전체(정의의 직접 적용, 시크릿, 접속, 실행)를 `-source-ingestion`으로 켜요. 기본은 꺼짐이고, 꺼져 있으면 읽기 경로만 답해요.

| 플래그 | 뜻 | `local` | 개발 모드 | 운영 모드 |
|---|---|---|---|---|
| `-source-ingestion` | 기능 전체 | 켜짐 | 켜짐 | 꺼짐 |
| `-secrets-key-file` | 마스터 키의 위치 | 설정 폴더 아래 `praxium/keys/<데이터 폴더의 식별자>.key`(자동. [ADR-0076](adr/0076-secret-store-assembly-key-file-and-command-line.md)) | 명시 | 명시 |
| `-source-inbox` | 파일 소스가 읽는 입력 폴더 | 데이터 폴더 밖의 정해진 위치(위치는 미결, 입력 폴더 단계가 정해요) | 명시 | 명시 |
| `-source-plaintext-ranges` | 암호화 없는 접속(`http`, `sslmode=disable`)을 루프백 말고 허락할 IP와 CIDR 목록(ADR-0105) | 빈 목록(루프백만) | 빈 목록 | 빈 목록 |
| `-source-deny-ranges` | 거절 목록에 더할 IP와 CIDR | | | |

`api serve`의 `-source-ingestion`, `-secrets-key-file`, `-source-plaintext-ranges`, `-source-deny-ranges`는 이 이름으로 구현했어요([ADR-0133](adr/0133-server-reads-definitions-and-secrets-and-assembles-source-readers.md)). 지금은 `-store postgres`에서만 켤 수 있고 기본은 모든 모드에서 꺼짐이에요(표의 개발 모드와 `local`의 켜짐은 그 서버들이 PostgreSQL로 뜰 때 정해요). 켜면 `-store-data-dir`(정의와 시크릿의 폴더. 서버는 읽기만 하고 잠그지 않아요)과 `-secrets-key-file`이 있어야 해요. 서버가 듣는 주소와 서버 자신의 PostgreSQL은 어느 소스도 접속할 수 없어요. `-source-inbox`의 이름은 예정이에요. 옛 이름 `-allow-insecure-sources`는 쓰지 않아요(모두 허락의 뜻이 조용히 바뀌지 않게, 범위를 적게 했어요). TLS 확인을 끄는 플래그는 없어요(인증서를 검증할 수 없는 서버는 정의의 `tls.pins`로 받아요. [ADR-0091](adr/0091-egress-defence-in-one-unit-adapter-egress.md)). 운영 모드에서 화면(`-web`)의 기본값은 이 설계가 정하지 않아요([ADR-0069](adr/0069-screens-live-in-this-repo-and-stay-replaceable.md)). 마스터 키의 위치와 만드는 때는 [ADR-0076](adr/0076-secret-store-assembly-key-file-and-command-line.md)이 정했어요(데이터 폴더 밖의 사용자 설정 폴더 아래, 폴더 안의 `FOLDER_ID`가 이름이 되고, 시크릿을 처음 넣을 때 만들고, 설정 폴더를 얻지 못하는 환경에서는 키 파일을 명시하라는 오류로 답해요). `api serve`는 실행마다 시크릿 저장소를 잠금 없이 읽기만 하는 방식으로 새로 열어요(키는 있어야 하고 만들지 않아요, ADR-0133). `local`이 저장소를 여는 것은 `local`이 소스를 읽는 단계가 해요.

표의 `local`과 개발 모드의 켜짐, `local`의 키와 입력 폴더 위치는 하지 않아요([ADR-0202](adr/0202-drop-remaining-web-screen-and-local-collection-default-requirements.md)).


### 5.4 감사 로그
인증 쪽의 `audit: true` 구조화 로그와 같은 방식이에요. 남기는 것: 시크릿의 등록, 새 버전, 폐기, 복호화해 쓴 일(누가 시켰나, 어느 소스, 어느 주소, 목적), 실행의 시작, 취소, 확인, 버리기, 정의의 저장, 소스를 새로 만들거나 접속을 바꾼 저장, 시크릿의 범위와 허용 주소의 변경.

이 로그는 한 줄의 구조화 로그예요. 이 줄과 별개로 감사 기록(REQ-164)에는 정의의 저장마다 `definition_changed`가 남아요(ADR-0247). 이 로그는 조회할 수 없고 `local`에서는 터미널로 나가요. 그래서 "감사에 남는다"는 "로그에 한 줄이 남는다"는 뜻이에요.

## 6. 화면

소스와 매핑을 편집하는 화면은 요구사항에서 뺐어요. 화면은 사내에서 백엔드를 검증한 뒤 따로 만들어요([ADR-0202](adr/0202-drop-remaining-web-screen-and-local-collection-default-requirements.md)). 아래는 이미 있는 화면 코드의 설명이에요.

### 6.1 기반
화면보다 먼저 별도의 변경이 만들어요: 생성기가 헤더 인자를 다룸, 변경용 훅(진행, 성공, 실패, 중복 제출 방지), 다시 읽기(실행 상태의 조회), 폼 부품(필드와 오류 연결, 여러 줄 입력, 목록 편집, 확인 대화상자, 저장 결과 알림, 떠날 때의 경고), 412와 409의 한국어 문구, 한글 조합 중의 Enter. **편집기의 논리(폼과 JSON의 왕복)는 `data` 계층의 순수 함수**로 두고 속성 테스트로 잠가요. 임의의 유효한 문서를 폼 모델로 바꿨다가 되돌리면 같은 문서여야 해요.

폼과 JSON 두 보기의 규칙:
- 폼은 타입이 있는 모델이 아니라 **JSON 문서의 트리를 직접 고쳐요.** 서버가 모르는 필드를 거절하므로 "서버는 알고 폼은 모르는 필드"를 지키려는 거예요.
- 서버가 채우는 기본값(`kind`, `receive_mode`, `collector`)을 폼이 다시 써 넣지 않아요(내용이 같은데 리비전이 늘어요). 비운 칸은 빈 문자열이 아니라 키를 없애요.
- JSON이 깨진 상태에서는 폼으로 넘어가지 못하고 어디가 깨졌는지 보여요. 큰 정수는 문자열로 다뤄요.
- 검사 결과는 검사한 그 문서에만 맞아요. 문서가 바뀌면 지워요.
- 저장하지 않은 편집은 세션 저장소에 두되 **시크릿 값은 빼요.**

번들 예산: 검사가 모든 `.js`를 더하므로 늦게 불러와도 합은 줄지 않아요. 방향은 처음 불러오는 번들의 예산을 그대로 두고 전체의 상한을 따로 두는 거예요. 첫 화면이 빨리 뜬다는 예산의 취지를 지키는 변경이지 수치를 올려 통과시키는 것이 아니에요. 측정한 값과 함께 화면 기반의 결정 기록이 정해요(미결).

### 6.2 화면 일곱
| 화면 | 하는 일 |
|---|---|
| 1. 빈 폴더의 첫 화면 | KG가 비었을 때 "소스 추가"와 샘플 소스의 안내 |
| 2. 소스 목록 | 이름, 종류, 수집 방식, 상태 구역(지금은 "쓰지 않음" 여부. 스트림의 상태가 나중에 들어와요)과 마지막 실행 구역(상태, 때, 문제 수)을 따로 |
| 3. 소스 편집 | 종류별 접속 폼, 접속할 주소를 먼저 보임, 시크릿을 고르거나 바로 등록(값은 정의의 초안과 다른 입력으로 받아 곧바로 보내고 주소와 저장소에 두지 않아요. `type="password"`와 자동 완성 끔), 점검의 결과를 항목별로, 소스 탐색으로 데이터셋의 컬럼과 자연 키를 채움(기본 키를 후보로, 고른 컬럼이 샘플에서 겹치는지 바로 보임), 데이터셋마다 "수집 방식: 전체 수집"과 지원 기능 |
| 4. 매핑 편집 | 피드(데이터셋 → 객체 타입, 이 수집에서 쓸 수 있는 식별 키만, 컬럼 → 속성), 정제, 링크 정의(허용되는 링크 타입만, 다른 소스의 피드도 고를 수 있음, 키 컬럼, 속성). 같은 순위의 값은 피드 id의 순서로 정해지고(피드 id를 바꾸면 우선순위가 바뀌어요) 목록의 순서는 의미가 없다는 것을 보임. "JSON으로 보기"는 같은 문서의 다른 보기 |
| 5. 미리 보기 결과 | 샘플이 어떤 객체와 링크가 되는지, 문제 목록, "샘플 밖일 수 있음"과 "샘플에서는 확인하지 못함"의 구분 |
| 6. 실행과 결과 | "수집 실행"과 "확인 후 적용", 진행 단계, 확인을 기다리는 실행의 차이 요약과 "적용"과 "버리기", 데이터셋별 건수, 문제 목록, "바뀐 것이 없어 새 버전이 없다"와 "닫히기를 기다리는 객체 N개"의 설명, 실행 이력, KG 화면으로 가는 링크 |
| 7. 시크릿 | 목록(메타만), 교체, 쓰는 소스 |

- **예정(ADR-0086)에서 바뀌어요**: 소스 편집 화면에 앞의 몇 페이지만 읽는 **미리 읽기**가 더해지고(요청과 응답의 민감한 값은 마스킹해요), 점검은 첫 페이지를 실제로 읽어요. 실행 화면은 실행이 끝난 이유의 세 분류(설정의 문제, 일시적인 문제, 제품의 문제)를 보이고, 문제 목록은 어느 필드인지를 보여요.
- 소스에서 온 값(샘플, 문제 문장, 컬럼 이름)은 **텍스트로만** 그려요(`WEB041`). 스크립트가 들어와도 저장소의 토큰을 읽지 못하게 하려는 거예요.
- 두 탭에서 같은 정의를 고쳤을 때(412)와 기다리는 실행이 있는 소스(409)에 한국어 문구가 있어요.
- 용어는 [용어집](glossary.md)을 따라요: 소스, 데이터셋, 피드, 매핑, 링크 정의, 정제, 소스 탐색, 점검, 시크릿, 문제 목록, 미리 보기, 확인 후 적용, 입력 폴더, 샘플 소스.
- 화면의 모양(색, 글꼴, 여백)은 임시예요. 오래 남는 것은 동작, 데이터 계산(`src/data`), 부품의 구조, 접근성이에요([웹 UI 규칙](web-ui-rules.md)).

## 7. 접속 경로의 권한
[소스와 어댑터](sources-and-adapters.md) 8절의 위험(소스를 등록할 수 있는 사람은 서버가 접속할 수 있는 내부 주소에 GET을 보낼 수 있다)을 권한으로 줄이는 표예요.

| 일 | 능력 | 이유 |
|---|---|---|
| 소스 생성과 접속 변경(주소, 인증, `post_reads`와 `POST` 요청) | `edit_definitions` + `run_sources`(1.3) | 저장으로 주소나 요청을 바꾸면 저장된 소스의 경로로 접속할 수 있어서요 |
| 저장된 소스의 점검과 소스 탐색 | `inspect_sources` | 최신 정의 세트의 주소로만 가요 |
| 저장하지 않은 정의의 점검과 소스 탐색 | `edit_definitions` + `run_sources` | 주소와 시크릿 참조를 바꿔 확인하는 일이라 새 소스와 같아요(1.3, 4절의 `sources:check`) |
| 시크릿의 쓰임 | 복호화에서 소스와 주소를 한 곳에서 확인 | 시크릿이 다른 소스와 다른 주소로 가지 않아요 |

## 8. 미리 보기의 두 갈래
- **소스에 접속하는 것**(샘플을 받아 오는 일)은 소스 탐색(`sources:introspect`)의 일이에요. 받아 온 샘플은 서버가 잠깐 기억해요(메모리, 샘플의 핸들을 돌려줘요). 핸들은 만든 주체만 쓰고 수명(10분)과 주체마다 개수(5개)의 한도가 있어요(`defaults.md`에 "예정, 가정"으로 있어요).
- **`definition-items:preview`**는 서버가 이미 가진 레코드(저장된 원본 레코드나 방금 받아 온 샘플)로 계산만 해요. 시크릿도 바깥 요청도 없고 읽는 권한으로 돼요. 응답에서 소스의 값이 드러나는 부분(레코드의 키, 문제의 문장)은 `inspect_sources`가 없으면 건수만 줘요. 이미 수집한 소스의 매핑을 고칠 때는 [수집 서비스와 실행](ingestion-service.md) 4절의 재계산에서 적용을 뺀 **정확한 미리 보기**가 돼요.
- 샘플이 일부일 때 결과를 구분해요: 샘플 밖일 수 있는 것("대상 없음", "붙을 대상이 없는 값")은 문제가 아니라 "샘플 밖일 수 있음"으로 세고, 자연 키의 겹침과 차수는 "샘플에서는 확인하지 못함"이라고 써요. 샘플을 어떻게 뽑았는지 적고, 기존 KG와의 합치기는 보여 주지 않는다고 밝혀요. PostgreSQL의 `table` 데이터셋은 시작 쪽 샘플이 가리키는 키로 끝 쪽을 읽어 링크의 샘플을 맞춰요.
- 동기 요청이고 서버 쪽 시간 한도(60초)가 있어요. 샘플은 데이터셋마다 앞의 N개(기본 200, 최대 1,000)예요. 응답은 멱등 키 저장소에 보관하지 않아요.
- 이 미리 보기는 용어집의 "드라이 런"(브랜치의 정의로 후보 KG를 만들어 차이를 보는 일)과 "트라이얼 수집"(브랜치의 새 소스를 읽기 전용으로 수집하는 일)과 달라요. 브랜치와 관계가 없어요.

## 9. 검증
- 단계마다 그 단계가 연 경로의 E2E 테스트를 넣어요(REST는 전체).
- 새 경로의 계약 검사(`API*`), `planned/routes.json`과의 일치, 생성한 호출 코드(`WEB010`~`WEB013`)를 봐요.
- 구조와 수명, HTTP, PostgreSQL, 시크릿의 검증 목록은 구현 단계의 결정 기록이 정해요. 시크릿은 다른 소스의 시크릿을 참조한 정의와 허용 목록 밖의 주소로 가는 점검의 거절, 키 파일이 없을 때와 다른 키일 때의 문장, 헤더와 SQL에 값을 적은 정의의 저장 거절, 멱등 키로 다시 보냈을 때 샘플이 다시 나오지 않는지, 조립에서 복호화에 도달하는 경로가 없는지를 포함해요.
- 화면은 이 환경의 브라우저로 흐름을 따라가며 사람이 확인해요. 저장소의 의존성으로 넣지 않는 손 확인이고 무엇을 볼지의 목록을 적어요. 문서만 받은 독립된 검증자가 빈 폴더에서 `local`을 띄우는 것부터 해 봐요(샘플 소스를 써요).
- 보안 검토 둘: 접속 경로를 REST로 열기 전(어댑터, 시크릿, 정의의 쓰기, 저장으로 주소와 요청을 바꾸는 경로와 `edit_definitions`와 `inspect_sources`만 가진 주체가 시크릿으로 `GET`을 보낼 수 있다는 경계(1.3), 확인 때의 재계산)과 릴리스 전(화면 포함).

## 10. 알려진 한계와 미결
- 시크릿의 등록 권한에 "그 소스를 범위에 가진"을 지키지 못해요(5.1).
- 데이터 폴더에는 소스의 데이터가 평문으로 있어요. 데이터 폴더는 소스의 데이터와 같은 등급으로 다뤄요.
- 감사는 한 줄의 구조화 로그예요(5.4).
- 미결(어느 단계 전에 정하나): 매핑 종류의 소속(범위가 생기는 단계), 작업 자원이 필요해지는 때(뒤), 번들의 전체 상한(화면 기반 단계), 입력 폴더의 기본 위치(15), 플래그와 명령줄 명령의 이름(그 단계의 결정 기록. 명령줄의 `-o json`, 소스 탐색 명령, 시크릿 명령, 정의의 가져오기와 내보내기 명령이 들어 있어요).

## 11. 관련 결정과 요구사항
[ADR-0058](adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md), [ADR-0014](adr/0014-definitions-branches-revert.md), [ADR-0016](adr/0016-frontend-separate-rest-api-contract.md), [ADR-0018](adr/0018-secrets-and-encryption.md), [ADR-0069](adr/0069-screens-live-in-this-repo-and-stay-replaceable.md). 요구사항: REQ-210, REQ-212, REQ-294, REQ-402, REQ-438부터 REQ-446까지, REQ-449, REQ-474, REQ-475, REQ-476, REQ-483, REQ-485, REQ-492, REQ-495부터 REQ-497까지. 앞 문서: [소스와 어댑터](sources-and-adapters.md), [수집 서비스와 실행](ingestion-service.md).
