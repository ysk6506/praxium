---
title: 소스와 어댑터 — DB와 API 소스의 정의, 어댑터의 포트, 읽기 전용, 바깥 요청의 통제
kind: guide
status: active
follows:
  - docs/design-docs/adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md
  - docs/design-docs/adr/0008-ingestion.md
---
# 소스와 어댑터

## 1. 목적과 범위

로컬 PC에서 PostgreSQL과 HTTP REST API(JSON)와 파일을 소스로 연결하는 데 필요한 소스 정의, 어댑터의 포트, 읽기 전용의 강제, 바깥으로 나가는 요청의 통제를 정해요.

- 정하는 것: 소스 정의의 모양(2절), 변수와 경로의 문법(3절), 이름만 정해 둔 필드와 지원 기능(4절, 5절), 어댑터의 포트와 레코드의 전달 형식(6절), 읽기 전용(7절), 바깥 요청의 통제(8절), 한도(9절), HTTP의 선언만으로 되는 것과 안 되는 것(10절), 샘플 소스(11절).
- 정하지 않는 것(플레이스홀더와 이름만 둬요): 스트림과 증분 수집, 키로 단건 읽기, 스케줄, 파일 올리기, PostgreSQL이 아닌 DB, 원격 수집기, 매핑 제안, 조건 고르기, 앞 요청에 의존하는 요청, 값의 시각.

소스 정의는 지금의 두 JSON 문서(소스와 매핑)를 확장한 것이에요. [수집 설계](ingestion.md) 3.1의 필드 스케치와 달리 소스의 접속 정보를 데이터셋의 요청과 함께 한 문서에 적어요. 프리셋은 이번에 쓰지 않아요. 요구사항에서도 뺐어요([ADR-0206](adr/0206-drop-source-presets-and-relation-map-table-requirements.md)).

## 2. 소스 정의의 모양

### 2.1 공통 필드
| 필드 | 뜻 |
|---|---|
| `version` | 문서의 스키마 버전이에요(구현됨, [ADR-0075](adr/0075-definition-id-grammar-and-schema-version.md)). 지금은 `1`이고 없으면 1로 읽어요. 모르는 필드는 지금처럼 거절해요. 정의 저장소의 리비전이 가진 `schema_version`과의 관계는 미결이에요(12절) |
| `id`, `name` | 소스의 id(아래 문법)와 사람이 읽는 이름이에요 |
| `adapter` | `file`, `http`, `postgres` |
| `connection` | 어댑터마다 달라요(2.2부터 2.4. 구현됨, ADR-0090). 파일 소스는 `files`(데이터셋 id와 입력 폴더의 파일 이름)만 적어요(ADR-0200). HTTP는 `max_dataset_bytes`와 `max_run_seconds`도 가져요 |
| `datasets` | 데이터셋의 목록. 데이터셋의 `id`는 소스 안에서 하나뿐이에요 |
| `disabled`, `rank` | `disabled`(구현됨, ADR-0090)가 `true`이면 이 소스의 실행을 막아요. 소스의 삭제는 이번에 없어요. 삭제의 뜻(객체를 닫는 마지막 실행, 상태의 정리)은 뒤에 정해요. `rank`(구현됨, [ADR-0150](adr/0150-source-rank-order-of-sources-and-computation-rules.md))는 한 KG에 소스가 여럿일 때 이 소스의 순위예요. 0 이상의 정수이고 낮을수록 먼저이고 생략하면 0이에요. 규칙은 [수집 서비스](ingestion-service.md) 3.4와 [안내서](../guides/ingest-definitions.md) 3.2예요 |

**id의 문법**(구현됨, [ADR-0075](adr/0075-definition-id-grammar-and-schema-version.md)). 영문 소문자로 시작하고 영문 소문자, 숫자, `_`, `-`만 쓰고 64자까지예요. 소스, 데이터셋, 매핑, 정제, 피드, 링크 정의의 id에 모두 적용해요. 비어 있거나 어긋나면 정의 오류예요. 손으로 쓴 id에 흔한 하이픈(`src-cmdb`)은 허용해요. 도구가 만드는 id(`-emit-source`)는 이미 이 형식이에요. 어긋나는 옛 id를 고치면 상태는 소스 id와 데이터셋 id를 키로 하므로 옛 상태와 이어지지 않아요(객체가 다시 만들어지고 옛 객체는 아무도 닫지 않아요). 안내서에 적었어요.

**스키마 버전.** 소스와 매핑 문서에 `"version": 1`을 둬요. 버전이 오르면 읽는 코드가 옛 버전을 읽는 처리와 새 버전을 읽는 처리를 구분해요. 스키마 버전이 없는 옛 문서는 버전 1이에요.

데이터셋의 필드는 지금 코드의 것(`kind`, `receive_mode`, `parser`, `natural_key`, `deletion`, `columns` 등)을 그대로 두고 아래를 더해요.

| 필드 | 뜻 |
|---|---|
| `receive_mode` | 데이터셋의 수집 방식이에요. 지금 값은 `snapshot`(전체 수집)뿐이에요 |
| `parser` | 파일 소스에만 적어요(`csv`, `json_lines`, `xlsx`, `lines`. `lines`는 `line_template`으로 줄마다 같은 모양인 텍스트를 읽어요. ADR-0200). DB와 API의 데이터셋이 적으면 정의 오류예요(레코드가 이미 JSON 객체라서 파싱을 건너뛰어요) |
| `columns[].paths` | 레코드 안의 경로(3.2). 지금처럼 `name`이 기본 경로예요 `columns[].value`는 HTTP와 PostgreSQL의 컬럼만 쓰고 모든 행에서 같은 값(상수)이에요. 레코드를 읽지 않고 `paths`와 함께 쓸 수 없어요(ADR-0171) |
| `table`, `sql`, `key_collation` | PostgreSQL의 데이터셋만. `table`과 `sql`은 둘 중 하나예요(2.3). `key_collation`은 자연 키를 정렬할 때 컬럼의 정렬 규칙 대신 쓸 이름이에요(선택) |
| `request`, `records_path`, `pagination` | HTTP의 데이터셋만(2.2). `records_path`는 응답 안의 레코드 배열의 경로이고 비우면 응답 자체가 배열이에요 |
| `post_reads` | HTTP의 데이터셋만. `true`이면 `request.method`로 `POST`를 쓸 수 있어요(7.1). 기본은 `false`예요 |

### 2.2 HTTP 소스
```json
{
  "version": 1, "id": "src_inventory_api", "name": "자산 관리 API", "adapter": "http",
  "connection": {
    "base_url": "https://inventory.example.test/api/v2",
    "ca_pem": "-----BEGIN CERTIFICATE-----…", "timeout_seconds": 30, "requests_per_second": 5,
    "headers": {"Accept": "application/json"},
    "auth": {"kind": "token_request", "credential": {"secret_id": "sec_inventory"},
             "request": {"path": "/auth/token", "format": "json",
                         "body": {"username": "{{credential.username}}", "password": "{{credential.password}}"}},
             "token_path": "token", "send_header": "Authorization", "send_prefix": "Bearer "}
  },
  "datasets": [{
    "id": "ds_servers",
    "request": {"method": "GET", "path": "/servers", "query": {"status": "active"}},
    "records_path": "items",
    "pagination": {"kind": "page", "page_param": "page", "size_param": "pageSize", "size": 500, "first_page": 0, "total_path": "pageInfo.totalCount"},
    "natural_key": ["serial"],
    "columns": [{"name": "serial"}, {"name": "rack", "paths": ["location.rack"]}]
  }]
}
```
- `auth.kind`는 `none`, `bearer`, `basic`, `header`, `token_request`예요. 종류마다 읽는 필드가 달라요(구현됨, [ADR-0090](adr/0090-http-postgres-source-definitions-and-ingest-adapter-parts.md)). 종류가 읽지 않는 필드를 적으면 정의 오류예요.

| `auth.kind` | 필드 | 시크릿의 종류 |
|---|---|---|
| `none` | 없음 | 없음 |
| `bearer` | `credential` | `token` |
| `basic` | `credential` | `password` |
| `header` | `credential`, `header`(헤더 이름), `prefix`(토큰 앞의 문자열. 선택) | `token` |
| `token_request` | `credential`, `request`(`path`이나 `url`, `ca_pem`, `headers`, `format`, `credentials_in`, `body`), `token_path`나 `token_from`, `expires_in_path`, `send`, `send_header`(기본 `Authorization`), `send_prefix`(기본 `Bearer `. 빈 문자열도 돼요), `headers` | 본문이 쓰는 필드가 정해요(`username`과 `password`, 또는 `token`). 아무것도 안 쓰면 `password` |
| `custom` | `credential`, `headers` | 쓰는 필드가 정해요(`token` 하나, 또는 `username`과 `password`. 둘을 섞으면 정의 오류) |

  `token_request`는 토큰을 받아 와요. 받은 토큰은 값을 래핑한 타입에 넣어 한 실행 안에서만 기억하고, 401이면 한 번 다시 받아요(한 읽기에서 최대 3번까지이고, 넘으면 `auth_failed`예요. 옛 토큰은 토큰 서버로 보내지 않아요).
  - **토큰 주소(ADR-0106).** `request.path`(`base_url` 아래 경로)나 `request.url`(절대 주소) 가운데 하나만 적어요. `url`이 `base_url`과 다른 출처(스킴, 호스트, 포트)이면 다른 호스트의 인증 서버예요(OAuth2의 `client_credentials` 같은 것). 이때 자격 증명(시크릿)은 토큰 서버로만, 받은 토큰은 API(`base_url`의 출처)로만 가요. API 쪽 요청에는 `{{credential.<필드>}}`와 `credential.*`를 읽는 `auth.headers`를 쓸 수 없고(정의 오류, 실행 때도 토큰 요청을 보내기 전에 한 번 더 막아요), `connection.headers`는 토큰 서버로 가지 않아요. 토큰 요청만의 헤더는 `request.headers`(문자열 값)에 적어요. 토큰 서버의 인증 기관은 `request.ca_pem`에 적고(다른 출처의 `url`에서만), API의 `connection.ca_pem`은 토큰 서버에 쓰지 않아요. 같은 출처의 `url`은 `path`와 같게 다뤄요(`ca_pem`은 정의 오류). 토큰 서버는 다른 요청과 같은 egress 검사(정책, 실제 IP, 리디렉션 거절)를 모두 지나요. 시크릿의 `allowed_hosts`에 토큰 서버의 호스트와 포트가 없으면 요청을 하나도 보내지 않아요(`secret_unusable`). 토큰 요청도 `max_pages`가 세는 읽기의 요청에 들어가요. 불완전하게 끝나면 이유 문장에 그중 토큰 요청 수를 적어요. `url`의 호스트와 포트는 정규형으로 적어야 하고(이름 끝의 점, 앞에 0이 붙은 포트 같은 것은 정의 오류), `expires_in_path`가 적혀 있는데 수명을 읽지 못하면 읽기마다 이벤트 하나로 알려요.
  - **수명.** `expires_in_path`에 응답 안의 수명(초, 숫자나 숫자만 있는 문자열) 경로를 적으면 만료 전에 다시 받아요. 수명은 30초와 24시간 사이로 맞추고, 끝나기 10분의 1(최대 30초) 전에 새로 받아요. 값이 없거나 숫자가 아니면 소스가 거절할 때까지 써요(`token_from: body`와 함께는 정의 오류). 토큰은 16 KiB까지예요.
  - **자격 증명의 위치.** `request.credentials_in`은 `body`(기본. 본문의 `{{credential.<필드>}}`)나 `basic`(시크릿의 `username`과 `password`로 `Authorization: Basic`을 만들어요. 본문은 선택이고 없으면 본문 없는 POST예요. 본문에 `{{credential.…}}`를 쓰면 정의 오류예요. 사용자 이름에 `:`가 있으면 보내지 않고 `secret_unusable`이에요). 본문은 `json`이면 JSON 트리(중첩된 객체와 배열, 숫자와 불리언)이고 `form`이면 문자열 값의 평면 맵이에요.
  - **토큰의 위치.** `token_from`은 `path`(기본. `token_path`가 가리키는 곳)나 `body`(응답 본문 전체가 JSON 문자열 하나. 객체, 숫자, 빈 문자열, null은 `response_format`이에요. `token_path`와 함께 쓰면 정의 오류예요). `token_path`도 `token_from`도 없으면 지금처럼 정의 오류예요.
  - **토큰을 보내는 법.** `send`는 `header`(기본. `send_header`와 `send_prefix`로)나 `template`(자동으로 붙이지 않고 `headers`의 `from: "token"`이나 본문의 `{{auth.token}}`이 쓰인 곳에서만. 쓰이는 곳이 없으면 정의 오류)예요.
  - **`headers`(`custom`과 `token_request`).** `[{"name", "from", "prefix"}]`로 시크릿이나 토큰이 가는 헤더를 적어요. `from`은 `credential.<필드>`나 `token`(`token_request`만)이고 `prefix`는 값 앞의 문자열이에요(선택). 이름은 `connection.headers`와 같은 금지 목록을 지나고(`Authorization`은 써도 돼요), 서버와 프록시의 접근 로그에 남는 헤더(`User-Agent`, `Referer`, `Forwarded`, `Via`, `X-Request-Id`, `traceparent`, `X-Amzn-Trace-Id`, `Baggage`, `X-Forwarded-*`, `X-Real-IP`, `True-Client-IP`, `CF-Connecting-IP`, `From`, `Origin` 같은 것)와 서로 다른 철자의 같은 이름은 정의 오류예요. 같은 접근 로그 목록은 `header` 종류의 `header`와 `send_header`에도 걸려요. 열여섯 개까지예요. 이 헤더들은 종류가 보내는 헤더 뒤에 붙어서 같은 이름이면 이 헤더가 쓰여요.
  - **`custom`.** 자동으로 붙이는 헤더가 없어요. `headers`나 본문의 `{{credential.<필드>}}`가 없으면 아무것도 보내지 않으므로 정의 오류예요.
  - **보내기 전의 검사.** 헤더로 가는 시크릿과 받은 토큰의 값에 줄바꿈이나 제어 문자(탭은 빼고)가 있으면 요청을 보내지 않고 다시 보내지도 않아요. 시크릿의 값은 `secret_unusable`, 받은 토큰은 `response_format`이에요(새 오류 종류는 없어요). 본문으로 가는 값은 JSON으로 인코딩되어 따옴표, 역슬래시, `<`, 줄바꿈이 있어도 구조가 깨지지 않아요.
- `connection`의 다른 필드는 `base_url`(필수. `http`나 `https`, 사용자 정보와 질의와 프래그먼트가 없는 주소), `ca_pem`, `tls`(인증서 고정. 아래), `timeout_seconds`(기본 30), `requests_per_second`(기본 5), `headers`, `max_response_bytes`(압축을 푼 뒤 응답 하나의 상한. 기본 16 MiB, 정의에서 256 MiB까지), `max_retry_wait_seconds`(한 번의 재시도를 기다리는 시간의 상한. 기본 60)예요. 모두 시작 값이고 정의에서 바꿀 수 있어요.
- `ca_pem`은 **그 인증서만 신뢰해요**(시스템의 신뢰 목록을 대신해요). 인증서가 아닌 블록(개인 키 같은 것)이 있으면 정의 오류예요.
- `tls.pins`는 인증서를 검증할 수 없는 서버(자체 서명 인증서, 이름이 맞지 않는 인증서)를 위한 **인증서 고정**이에요([ADR-0105](adr/0105-http-source-extension-plaintext-ranges-and-certificate-pins.md)). 서버 인증서 공개 키(SubjectPublicKeyInfo)의 SHA-256을 `sha256/<base64>`로 한 개에서 여덟 개까지 적어요(키를 교체할 때 새 키를 미리 넣어 두려고 여럿을 받아요. 같은 지문을 두 번 쓰면 한 번으로 세요). 고정이 있으면 체인, 이름, 만료는 보지 않고 서버가 보낸 인증서의 공개 키 지문이 목록에 있는지만 봐요. 서버는 핸드셰이크에서 그 키를 가졌음을 증명해야 하므로 인증서 사본으로는 통과할 수 없어요. **`ca_pem`과 함께 쓸 수 없고**, `http://`나 `sslmode=disable`에는 쓸 수 없어요(정의 오류). 같은 키로 인증서를 갱신하면 고정은 그대로 유지돼요. 고정한 인증서는 만료돼도 연결되므로 점검이 그 사실을 알려요(아래). 고정은 정의 편집자가 정하고(`ca_pem`과 같은 등급), 바꾸는 저장은 접속 변경이에요. 어느 지문을 고정할지는 **서버 관리자에게 받은 값과 맞춰 보고** 정해야 해요. 점검이 보여 주는 지문을 맞춰 보지 않고 고정하면 그 순간 중간자의 인증서를 고정하게 돼요.
- 플레이스홀더 `{{credential.<필드>}}`와 `{{auth.token}}`은 요청 본문의 값 전체로만 쓸 수 있어요(3.3). 주소(경로, 질의)에는 둘 수 없어요([정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 3절).
- `pagination.kind`는 `none`, `page`, `offset`, `cursor`(커서 값을 싣는 위치를 `query`나 `body`로 적어요), `next_url`(본문의 다음 주소. 같은 출처만), `link_header`예요. 종류마다 읽는 필드가 달라요(구현됨, ADR-0090). 모든 종류에 `max_pages`(기본 1,000)가 있어요.

| `pagination.kind` | 필드 | 멈추는 조건 |
|---|---|---|
| `none` | 없음 | 응답 하나 |
| `page` | `page_param`, `size_param`, `size`, `first_page`(0이나 1. 꼭 적어요), `total_path`(선택), `params_in`(선택) | 레코드가 `size`보다 적거나 비면, 또는 `total_path`의 수에 도달하면 |
| `offset` | `offset_param`, `size_param`, `size`, `total_path`(선택), `params_in`(선택) | 같아요 |
| `cursor` | `cursor_param`, `cursor_in`(`query`나 `body`)이나 `params_in`, `next_cursor_path`, `size_param`과 `size`(선택. 함께) | `next_cursor_path`의 값이 없거나 비면 |
| `next_url` | `next_path`, `size_param`과 `size`(선택) | 값이 없거나 비면. 같은 출처만 따라요 |
| `link_header` | `rel`(기본 `next`), `size_param`과 `size`(선택) | 그 `rel`의 `Link`가 없으면. 같은 출처만 따라요 |

  **페이지 값을 싣는 위치(`params_in`, ADR-0171).** `page`, `offset`, `cursor`의 인자(페이지 번호, 오프셋, 크기, 커서)는 기본으로 질의에 실려요. `params_in`을 `body`로 적으면 POST의 JSON 본문에 실리고(검색 API, JSON-RPC), 이때 `page_param`처럼 이름을 적는 필드는 본문 안의 경로예요(`params.page`는 객체 `params`의 `page`이고, 본문에 없는 객체는 만들어요). 번호와 크기는 JSON의 숫자로, 소스가 준 커서는 글자로 보내요. 정의가 쓴 본문의 값 위에 쓰거나, 객체가 아닌 값을 지나거나, 서로 안팎이 되는 경로는 정의 오류이고 `body`는 POST에만 쓸 수 있어요. `cursor_in: body`는 그대로 돌아요(이름 하나가 본문의 키 하나예요. `params_in`과 다르게 적으면 오류예요). `first_page`를 꼭 적게 한 것은 0부터 시작하는 소스를 1부터 읽으면 첫 페이지가 조용히 빠지기 때문이에요. 페이지네이션이 더하는 인자의 이름이 `request.query`의 이름과 겹치면 정의 오류예요.
- 소스가 전체 개수를 주면(`total_path`) 수집한 수와 비교해요. 다르면 불완전한 수집이에요. 페이지를 넘기는 사이에 소스가 바뀌어 겹치거나 빠진 것을 잡으려는 거예요. 상태가 성공(2xx)인데 본문이 JSON-RPC의 오류(`{"error": {"code": …, "message": …}}`이고 `records_path`에 레코드가 없음)이면 오류의 종류로 읽어요(ADR-0171). 코드가 401이나 403이거나 메시지에 `unauthorized`, `unauthenticated`, `authentication`, `forbidden`, `permission denied`, `access denied`, `invalid token`, `token expired` 같은 말(영문 대소문자 구분 없이)이 있으면 인증 실패(`auth_failed`)이고, 그 밖은 `request_rejected`예요. 실행 기록에는 고정된 글과 코드의 숫자만 남고 소스의 메시지는 남기지 않아요.
- 응답은 JSON을 읽어요. `response_format`(데이터셋의 필드)이 `json`(기본)이면 본문은 JSON 값 하나이고, `json_lines`이면 JSON 값이 줄바꿈이나 공백으로 이어진 본문이에요(스트리밍으로 내보내는 API의 모양. [ADR-0109](adr/0109-http-source-json-lines-and-arrays-inside-records.md)). `connection.headers`에는 쓸 수 없는 헤더가 있어요(8절).
  - **`json_lines`.** 값 하나가 레코드 하나예요. `records_path`가 있으면 그 값 안의 위치(`result` 같은 것)가 레코드이고, 비면 값 전체가 레코드예요. `pagination`은 `none`만 쓸 수 있고(응답 하나를 읽어요), 응답의 `Content-Type`은 보지 않아요. 한도는 `json`과 같아요(응답 바이트, 레코드 하나 2 MiB). 본문은 끝 표시(길이를 다 받음, 마지막 청크, HTTP/2의 끝)로 끝나야 완전해요. 전송 계층이 풀어 준 압축 본문은 끝 표시가 아니라서(연결이 닫혀도 깨끗이 끝난 것처럼 읽혀요) 어댑터는 압축하지 말라고 요청하고, 그래도 압축된 응답이 오면 보인 것만이에요. 값이 하나도 없는 본문(내용 없음 204 포함)도 끝 표시가 있어도 보인 것만이에요(안 보낸 것과 레코드가 없는 것을 구분할 수 없어요). 끝 표시 없이 끝나거나 중간에 끊기면 끝까지 받은 줄만 레코드이고 끊긴 줄은 버리며, 그 데이터셋은 **보인 것만**(읽은 레코드는 반영하되 안 보인 레코드를 지워진 것으로 세지 않아요)으로 끝나요. 같은 요청을 다시 보내 건너뛰지 않고 이어 읽기 토큰도 없어요. JSON이 아닌 값, `records_path`에 아무것도 없는 줄, 한도 초과는 데이터셋을 실패로 끝내요. 읽을 수 없는 레코드(객체가 아니거나 자연 키가 없는 것)가 하나라도 있으면 불완전해요. 점검은 앞의 100개만 읽어요.
  - **레코드 안의 배열(`[*]`).** `records_path`에 `[*]`를 한 번 쓰면 레코드 안의 배열의 원소가 레코드가 돼요(3.2). `missing_array`와 `max_elements`가 이것에 적용돼요.
- TLS 확인을 끄거나 낮추는 길은 없어요(8절, [ADR-0091](adr/0091-egress-defence-in-one-unit-adapter-egress.md)). 정의에 `tls_verify` 같은 필드를 적으면 모르는 필드와 같은 정의 오류예요. 사설 인증 기관의 서버는 `ca_pem`으로 받고, 그러면 그 인증서만 믿어요. 검증할 수 없는 인증서의 서버는 확인을 끄는 대신 `tls.pins`로 **그 키만** 받아요(위. ADR-0105). 고정은 `adapter.egress`의 한 곳(`pin.go`)에서만 만들어요.
- 데이터셋의 `request.method`는 `GET`이 기본이에요. `POST`로 읽는 데이터셋은 `"post_reads": true`로 밝혀야 해요(7.1).

**구현(`adapter.httpsource`, [ADR-0092](adr/0092-http-source-adapter-adapter-httpsource.md)).** 위의 인증 다섯과 페이지 넘김 여섯, `post_reads`, `total_path`의 비교, 한도와 재시도를 이 유닛이 구현했어요(구현됨). `core.ingest`의 `PageReader`(`ReadPages`, `Check`)와 선택 인터페이스 `Observer`, `Previewer`를 가져요. 시크릿은 값을 여는 포트(`secrets.Opener`)만 받아 인증을 붙이는 한 곳에서 꺼내요. 설계와 다르게 한 곳은 셋이에요. (1) 응답 하나가 `max_response_bytes`를 넘으면 불완전한 수집이 아니라 **설정 오류**(`response_format`)예요(같은 요청은 같은 크기로 다시 오므로 일부만 받아 완전하다고 하면 안 되고, 정의를 고쳐야 해요). (2) `next_url`과 `link_header`는 이어 읽기 토큰을 내지 않아요(서버가 준 주소에 서명된 질의가 포함될 수 있어서 처음부터 다시 읽어요). (3) 데이터셋 전체의 바이트와 실행 전체의 시간은 아직 한도가 없어요(정의에 그 필드가 없어요).

  응답은 JSON 토큰 단위로 스트리밍해서 읽어요([ADR-0097](adr/0097-http-source-review-secrets-everywhere-streaming-and-limits.md)). `records_path`의 레코드를 하나씩 풀어 페이지에 넘기고, 페이지 넘김이 읽는 값(`total_path`, `next_cursor_path`, `next_path`)은 레코드 배열의 앞에 있든 뒤에 있든 잡아 둬요. 그래서 읽는 동안 사용하는 메모리는 레코드 하나와 채우는 페이지이고 응답 크기에 따르지 않아요. 레코드 하나는 쓴 그대로 2 MiB까지이고(고정 값) 넘으면 `response_format`이에요. 응답에서 가져오는 페이지 넘김 값(커서, 다음 주소, `Link`의 대상)은 8 KiB까지예요. 시크릿 값은 어댑터가 내보내는 모든 것(이벤트, 미리 보기의 교환 기록, 오류, 이어 읽기 토큰, 실행과 미리 보기의 행)에서 마스킹해요. 마스킹하는 문자열은 시크릿 값, 보낸 인증 값, 받은 토큰의 원래 형태, 이스케이프한 형태, base64 형태이고, 4바이트보다 짧은 값은 마스킹하지 않아요.

### 2.3 PostgreSQL 소스
```json
{
  "version": 1, "id": "src_cmdb", "adapter": "postgres",
  "connection": {"host": "cmdb.example.test", "port": 5432, "database": "cmdb",
                 "credential": {"secret_id": "sec_cmdb"}, "sslmode": "verify-full", "ca_pem": "…",
                 "statement_timeout_seconds": 60},
  "datasets": [
    {"id": "ds_servers", "table": "inventory.servers", "natural_key": ["serial"], "columns": [{"name": "serial"}, {"name": "rack_name"}]},
    {"id": "ds_vm_hosts", "sql": "SELECT vm_id, host_id FROM placement WHERE retired_at IS NULL", "natural_key": ["vm_id"], "columns": [{"name": "vm_id"}, {"name": "host_id"}]}
  ]
}
```
- 계정 이름과 비밀번호는 시크릿(`password` 종류)에서 와요. 비밀번호 없는 접속은 정의 오류예요. `host`는 이름이나 IP 하나이고 쉼표, `/`, `@`가 들어 있는 값은 거절해요. 클라이언트 인증서와 키는 받지 않아요(개인 키가 정의에 들어가기 때문이에요). `ca_pem`은 정의에 직접 적을 수 있고 그 인증서만 신뢰해요(인증서가 아닌 블록은 정의 오류예요. TLS 설정은 `adapter.egress`가 만들어 드라이버에 등록하고, 어댑터는 설정을 직접 다루지 않아요(`egress.RegisterPostgresTLS`에 드라이버의 등록 함수를 넘겨요). 드라이버의 `sslmode` 값은 `disable`과 그것 둘만 써요). `tls.pins`가 있으면 `ca_pem` 대신 서버 인증서의 키 지문으로 확인해요(ADR-0105).
- 필드는 `host`, `port`(기본 5432), `database`, `credential`(필수), `sslmode`(`verify-full`, `disable`. 기본 `verify-full`), `ca_pem`, `tls`(HTTP와 같은 인증서 고정), `connect_timeout_seconds`(기본 10), `statement_timeout_seconds`(기본 60), `lock_timeout_seconds`(기본 5)예요.
- `sslmode`는 `verify-full`과 `disable` 둘뿐이고 확인을 낮추는 값(`require`, `verify-ca`)은 없어요. `disable`은 정의로는 받지만 실제 허용은 연결할 때 정해요. 풀린 주소가 모두 루프백이거나 운영자가 정한 평문 허용 범위(`-source-plaintext-ranges`) 안에 있을 때만이에요(8절. 이름이 아니라 풀린 주소로 다이얼러가 정하고, 어댑터는 연결 컨텍스트에 `egress.WithPlaintext`를 달아요. [ADR-0064](adr/0064-security-basics-report-channel-pinned-actions-and-database-tls.md)의 데이터베이스 TLS 규칙과 같은 방식이에요). 이 값을 바꾸는 저장은 접속 변경이에요.
- `table`이면 서버가 컬럼 목록으로 `SELECT`를 만들어요(그 데이터셋은 뒤에 `keyed_read` 지원 기능을 자동으로 가져요). `sql`이면 사용자가 쓴 문장 하나예요(7.2).
- **값을 문자열로 바꾸는 규칙.** 모든 값은 문자열이에요.

| 컬럼의 타입 | 문자열로 |
|---|---|
| NULL | 값 없음 |
| 불리언 | `true`, `false` |
| 정수와 `numeric` | 십진 표기(자릿수를 잃지 않아요. 2의 53제곱을 넘는 정수도 그대로) |
| `timestamptz` | RFC 3339(UTC) |
| 시간대 없는 `timestamp` | 시간대 없이 |
| 날짜 | `YYYY-MM-DD` |
| `json`, `jsonb`, 배열 | JSON 그대로(컬럼 경로가 그 안쪽을 따라가요) |
| 문자열 계열 | 그대로 |
| 이진(`bytea` 등) | 선언하면 정의 오류 |

### 2.4 파일 소스와 입력 폴더
정의에는 경로가 아니라 **파일 이름**만 적어요: `"connection": {"files": {"ds_servers": "servers.csv"}}`. 서버는 **입력 폴더** 하나를 가져요(`-source-inbox`, [정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 5절).

- 이름에 경로 구분자를 받지 않아요. 여는 순간 보통 파일인지와 실제 위치가 입력 폴더 안인지를 확인해요(표준 라이브러리의 폴더에 묶인 열기를 써요).
- 입력 폴더는 데이터 폴더와도, 마스터 키가 있는 폴더와도 겹칠 수 없어요. 위치는 서버가 시작할 때 출력하고 화면에 보여요.
- 소스 탐색이 입력 폴더의 파일 목록을 줘요. 명령줄의 `-input 데이터셋=파일`은 그대로이고, 정의의 `files`와 둘 다 있으면 `-input`이 우선해요.
- 읽는 동안 파일이 바뀌었으면(크기나 고친 때) 불완전한 수집이에요.
- 이유: 정의에 임의의 경로를 적게 하면 서버가 읽을 수 있는 모든 파일을 소스로 읽을 수 있어요.

### 2.5 매핑 문서의 쓰임
매핑은 소스에 속하지 않아요. 문서 하나가 `refinements`, `feeds`, `links`를 가져요. 새로 생기는 것은 문서의 `version`과 `id`(문법은 2.1과 같아요), 그리고 데이터셋을 `<소스 id>.<데이터셋 id>`로 가리키는 `input`(정제)과 `dataset`(피드)이에요. 정제의 결과는 정제 id로 가리켜요. 링크 정의는 어느 매핑 문서의 피드든 id로 가리켜요.

```json
{
  "version": 1, "id": "map_compute",
  "refinements": [{"id": "rf_active_servers", "input": "src_cmdb.ds_servers", "ops": […]}],
  "feeds": [
    {"id": "fd_servers", "dataset": "rf_active_servers", "object_type": "PhysicalServer", …},
    {"id": "fd_racks", "dataset": "src_inventory_api.ds_racks", "object_type": "Rack", …}
  ],
  "links": [{"id": "ld_server_rack", "link_type": "MOUNTED_IN", "from": {"feed": "fd_servers", "columns": ["rack_name"]}, "to": {"feed": "fd_racks", "columns": ["name"]}, "condition": "same_key"}]
}
```

그 밖의 필드는 지금과 같아요. 한 소스만 읽는 옛 매핑 파일(id가 없는 것)은 명령줄이 `-source`의 id를 데이터셋 앞에 붙여 읽고, 저장소에 적용할 때의 매핑 id는 그 소스 id와 같게 해요([정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 1.5). 자세한 것은 [수집 서비스와 실행](ingestion-service.md) 3절이에요.

### 2.6 받는 웹훅 `webhooks[]` (ADR-0107)
소스는 다른 제품이 부르는 **받는 웹훅**을 둘 수 있어요(파일 소스는 못 둬요). 정의는 웹훅이 무엇이고 호출을 어떻게 증명하는지만 말하고, **시크릿은 정의에 없어요**(값도, 참조도 없어요). 서버가 웹훅마다 하나를 만들어 한 번만 보여 줘요([시크릿과 암호화](secrets-and-encryption.md) 6.1). 소스의 접속 시크릿을 웹훅 증명에 쓰는 경로도 없어요.

```json
"webhooks": [
  {"id": "changed", "kind": "signal",
   "auth": {"type": "hmac", "profile": "standard_webhooks"},
   "allow_ips": ["192.0.2.0/24", "2001:db8::1"],
   "limits": {"rate_per_second": 20, "burst": 100, "body_bytes": 65536}}
]
```

| 필드 | 값 |
|---|---|
| `id` | 소스 안에서 하나뿐인 이름(소문자, 숫자, `_`, `-`, 64자까지) |
| `kind` | `signal`과 `records`를 처리해요. `records`의 본문은 수집 엔벨로프(`POST /v1/ingest/envelopes`와 같은 모양)이고 소스의 `source_id`가 경로의 소스와 같아야 해요. 메시지 ID(`Webhook-Id`)가 이벤트 ID라서 같은 메시지는 한 번만 반영되고(없으면 `capture_id`), 같은 실행기와 안전장치를 거쳐요. 웹훅이 그 소스의 푸시를 여는 정의예요. `url_token`과 `body_only`는 `signal`만 써요. `alarms`는 설계에 있지만 아직 처리하는 길이 없어서 정의 오류예요(`source.webhook.kind_not_handled_yet`) |
| `auth.type` | `hmac`(서명), `header_token`(`X-Webhook-Token` 헤더), `basic`(사용자 이름은 웹훅 id, 비밀번호는 서버가 만든 값), `url_token`(`?token=`, 질의에만) |
| `auth.profile` | `hmac`일 때만. `standard_webhooks`(권장)와 `body_only`(약함) |
| `allow_ips` | 선택. 주소나 CIDR 네트워크(256개까지). IPv4 주소는 IPv4 형식으로 써요(`::ffff:`로 매핑한 형식은 정의 오류예요). 없으면 어디서든 받아요 |
| `limits` | 선택. 초당 호출 수(기본 50, 위쪽 한도 10,000), 버스트(500, 5,000), 본문 바이트(256 KiB, 4 MiB). 위쪽 한도는 올릴 수 없어요 |

규칙: 소스당 32개까지(기본값 8은 설정 기능이 생길 때 연결해요). `url_token`과 `body_only`는 `signal`에만 써요. 서명이 있는 웹훅(`hmac`)에서 이벤트 id를 서명 밖의 헤더로 고르는 정의는 거절해요(`CheckWebhookEventID`. 이벤트 id를 적는 위치는 이후 변경이 정해요). 위반은 `source.webhook.*` 오류예요.

**권한 등급.** 정의를 바꿀 때 `webhooks[]`의 추가, 삭제, `kind`, `auth`, `allow_ips`, `id`의 변경은 접속 등급이에요(소스의 접속과 같은 권한을 요구해요). `limits`는 **올릴 때만** 접속 등급이고, 낮추거나 같으면 매핑 등급이에요. 브랜치와 제안의 정의는 받는 주소를 열지 않아요. 적용된 정의만 열어요.

**엔드포인트의 동작.** 부르는 쪽의 처리 순서와 한도는 `adapter.hookin`이 정해요: 출발지 주소 허용 목록, 주소마다의 동시 처리(IPv6는 /64, 기본 4, 넘으면 429), 엔드포인트 전체의 동시 처리와 본문 메모리 합(넘으면 503), 웹훅마다의 동시 처리(429), 헤더로 끝나는 증명을 본문 전에, 본문은 한도와 첫 바이트 기한(기본 2초)과 읽기 기한(기본 10초, 30초까지)으로(읽기 기한을 걸 수 없는 서버에서는 받지 않아요), 서명 확인, JSON 스트리밍 검사(깊이 32, 토큰 100,000), 소스 상태, 웹훅의 빈도 한도(429와 `Retry-After`), 신호 표시, 202. **인증이 끝나기 전에는 PostgreSQL에 접근하지 않아요.** 모르는 웹훅과 틀린 시크릿은 같은 401(`auth.webhook_invalid`)이고 같은 본문이에요. 모르는 웹훅은 가장 작은 한도(1 KiB)까지 읽고 더미 비교를 해서 처리량을 비슷하게 맞춰요. 그래도 웹훅 id의 존재가 드러날 수 있어요. 걸린 시간, 큰 본문에 대한 답(모르는 웹훅은 1 KiB가 넘으면 413이고 아는 서명 웹훅은 401이며 자기 한도를 넘으면 `limit_bytes`와 함께 413이에요), 모르는 경로가 나눠 쓰는 실패 버킷, `Expect: 100-continue`에 대한 답이 그 경로예요. 웹훅 id는 시크릿이 아니고 알아도 시크릿 없이는 할 수 있는 것이 없어서 감수하는 위험이에요. 인증 실패는 (웹훅, 주소) 토큰 버킷으로 세고(IPv6 주소는 /64로 묶어요) 잠그지 않아서 맞는 증명은 실패 수와 무관하게 통과해요. 시크릿, 질의 문자열, 본문은 어디에도 적지 않고 로그는 (웹훅, 주소, 종류)로 묶어 분당 한 줄이에요.

| 증명 | 막는 것 | 못 막는 것 |
|---|---|---|
| `hmac` + `standard_webhooks` | 위조, 재생(시각 ±300초), 본문 바꿔치기 | 키를 가진 쪽의 오용 |
| `hmac` + `body_only` | 위조, 본문 바꿔치기 | **재생**(시각이 없어요) |
| `header_token`, `basic` | 추측(서버가 만든 높은 엔트로피 값) | 가로채면 재생과 위조 |
| `url_token` | 추측 | 주소의 질의가 프록시와 보낸 쪽 설정에 남아요. 새어도 가장 나쁜 결과는 신호 한 번이라 `signal`에만 써요 |

신호(`signal`)는 정보를 담지 않아요. 본문은 JSON인지만 보고 버려요. 인증된 신호는 그 소스의 `source_state.signal_pending_at`이 비었을 때만 채워요(반복해도 비용이 거의 없어요). 실행을 여는 일은 상태 머신이 생기는 뒤의 변경이에요. 수신함(`webhook_inbox`)과 요청 계층 필터링, 서버 배선도 그렇고 이번에는 없어요.

### 2.7 바깥에서 보내는 레코드 `push` (ADR-0188)

```json
"push": {"enabled": true, "dedupe_window": "168h"}
```

`enabled`가 참이면 서비스 계정(역할 `ingester`)이 `POST /v1/ingest/envelopes`로 이 소스의 데이터셋 레코드를 엔벨로프로 보낼 수 있어요. 엔벨로프는 데이터셋의 페이지로 읽혀 다른 실행과 같은 실행기와 안전장치를 거쳐요(트리거 `push`. 안전장치가 멈추면 검토를 기다려요). 같은 이벤트 ID(`Webhook-Id`, 없으면 `capture_id`)는 `dedupe_window`(기본 7일, 1시간~90일) 안에 한 번만 반영돼요. 중복 방지의 기억은 서버마다 따로예요. `push`를 열고 닫는 것은 접속 등급의 변경이에요. `records` 웹훅은 이 필드 없이도 그 웹훅으로 오는 엔벨로프를 받아요.

### 2.8 기대 조건 `expectations[]` (ADR-0188, ADR-0196)

```json
"expectations": [
  {"kind": "not_empty", "column": "rack_name", "on_violation": "fail"},
  {"kind": "one_of", "column": "power_state", "values": ["on", "off"]},
  {"kind": "min_records", "min": 100},
  {"kind": "unique", "column": "serial"},
  {"kind": "references", "column": "rack_id", "references": {"dataset": "ds_racks", "column": "asset_id"}}
]
```

피드(`mapping.json`의 `feeds[]`)에도 같은 모양의 `expectations[]`를 붙일 수 있어요(`shape`는 빼고요).

데이터셋에 붙이는 고정된 아홉 종류예요. 한 데이터셋과 한 피드에 16개까지예요.

| 종류 | 필드 | 위반 |
|---|---|---|
| `not_empty` | `column` | 그 열에 값이 없는 레코드 |
| `one_of` | `column`, `values` | 값이 있는데 `values` 중 하나가 아닌 레코드(빈 값은 `not_empty`의 몫이에요) |
| `min_records` | `min` | 실행이 받은 레코드가 `min`개에 모자란 수 |
| `max_records` | `max` | `max`개를 넘은 수 |
| `in_range` | `column`, `from`, `to` | 값이 있는데 숫자가 아니거나 범위 밖인 레코드. 한쪽만 적어도 돼요 |
| `matches_value_type` | `column`, `value_type` | 값이 있는데 모델의 값 타입(이름)에 맞지 않는 레코드. 이름 있는 값 타입(IPv4 주소, MAC 주소 같은 것)은 그 규칙으로, `integer`·`number`·`boolean`은 그렇게 읽히는지로 봐요 |
| `unique` | `column` | 같은 값을 되풀이한 레코드(값마다 처음 하나는 세지 않아요) |
| `references` | `column`, `references`(`dataset`, `column`) | 그 값이 같은 소스의 다른 데이터셋의 컬럼에 없는 레코드. 그 데이터셋이 이번 실행에서 끝까지 받아지지 않았으면 판정하지 못하고 `expectation_unjudged`를 1로 올려요 |
| `shape` | `values` | 파일에 없는 컬럼의 수(데이터셋만) |

받는 단계에서 한 번에 한 페이지씩 세요. `unique`와 `references`는 값을 외부 정렬 스풀에 넣고 끝에 한 번 훑어서 메모리가 행 수에 비례하지 않아요(바이트는 `limits.max_stage_bytes`에 세요). 피드의 `expectations[]`는 그 피드가 읽는 행을 세요: 정제를 거친 뒤의 행이고 규칙이 걸러낸 행은 세지 않아요. 정제 결과나 행 수를 바꾸는 정제의 결과를 읽는 피드는 그 행을 세요. `on_violation`은 `warn`(기본)과 `fail`이에요. `warn`은 실행 보고서의 `problems`에 `expectation_<종류>`로 위반한 레코드 수를 올리고(피드의 것도 그 피드가 읽는 데이터셋 몫이에요) 실행은 계속돼요. `fail`은 그 데이터셋을 다 받은 뒤(`references`는 모든 데이터셋을 받은 뒤) 실행을 계산 전에 멈춰요: 실행은 `canceled`(`ingest_guard_stop`)로 끝나고 이유는 `expectation_failed`(데이터셋, 피드, 종류, 위반 수)이며 올려 둔 것은 비워져요. 새 흐름에는 피드 단위의 적용이 없어서 멈추는 단위는 피드가 아니라 실행이에요. 이 이유는 `accept`로 넘길 수 없어요. 값은 어디에도 남기지 않고 수와 정의의 이름만 남겨요. 값 타입의 이름과 `references`의 대상은 컴파일이 모델과 소스에 견주어 검사해요(`mapping.expectation.argument`). 바꾸는 것은 매핑 등급의 변경이에요(ADR-0196).

### 2.9 Kafka 소스 `adapter: kafka` (ADR-0231)
서버가 브로커의 토픽을 컨슈머 그룹으로 계속 읽어서, 메시지(JSON 객체) 하나를 레코드 하나의 변경 이벤트로 스트림 버퍼에 넣어요. 그다음은 HTTP 이벤트 입구와 같아요(적용, 열린 스트림 실행, 변경 알림). 실행(run)이 없는 소스예요.

```json
{ "id": "src_bus", "adapter": "kafka",
  "kafka": { "brokers": ["kafka-1.example.test:9093", "kafka-2.example.test:9093"],
             "group": "praxium-bus", "start": "earliest",
             "tls":  { "ca": { "secret_id": "sec_bus_ca" } },
             "sasl": { "mechanism": "scram-sha-256", "credential": { "secret_id": "sec_bus_login" } } },
  "datasets": [ { "id": "ds_power", "topic": "infra.power", "natural_key": ["id"],
                  "columns": [ { "name": "id" }, { "name": "watts" } ] } ] }
```

- **`kafka.brokers`**: `host:port` 1~16개. 연결은 이 주소로만 열려요(브로커가 알려 주는 다른 주소는 거절). **`group`**: 비우면 `praxium-<소스 id>`. **`start`**: 그룹에 커밋한 위치가 없을 때만 쓰는 시작 위치예요. `earliest`(처음부터, 기본), `latest`(지금부터).
- **TLS는 끌 수 없어요.** 늘 TLS 1.2 이상이고 인증서와 이름을 검증해요. `tls.ca`는 사설 CA의 시크릿(종류 `certificate`, 필드 `ca_pem`)이고, 없으면 시스템의 CA를 써요. **`sasl.mechanism`**: `plain`, `scram-sha-256`, `scram-sha-512`. `credential`은 `password` 종류의 시크릿(`username`, `password`)이에요. SASL을 쓰지 않으면 로그인 없이 TLS만 해요.
- **데이터셋**은 `topic`(데이터셋마다 하나, 겹치지 않음)과 `natural_key`, `columns`를 가져요. 받는 방식은 `kafka`, 삭제는 `none`이고 파서는 없어요(값이 JSON 객체 하나). 칼럼은 `paths`로 중첩 값을 가리킬 수 있어요.
- **없는 것.** `connection`, `push`, `schedule`, `windows`, `webhooks`, `limits`는 쓰면 거절해요. 실행 시작은 `ingest_source_stream_only`, HTTP 이벤트 입구는 `push_closed`예요.
- **이벤트 ID**는 `kafka:<토픽>:<파티션>:<오프셋>`이에요. 저장한 뒤에만 그룹의 위치를 커밋하고, 버퍼가 차면 읽기를 멈춰요. 건너뛴 나쁜 메시지(`empty`, `too_large`, `not_json`, `not_object`)는 문제 기록으로 세요. 자세한 동작은 [수집 서비스](ingestion-service.md)와 [ADR-0231](adr/0231-kafka-source-the-server-reads-topics-with-a-consumer-group-and-hands-messages-to-the-stream-buffer.md)에 있어요.

## 3. 변수와 경로의 문법

### 3.1 변수
요청 템플릿(`path`, `query`, `body`)과 SQL에서 `{이름}`은 변수 위치예요. **HTTP의 요청 템플릿에서 정해진 변수는 `{parent.<이름>}`(3.4) 하나이고, 그 밖의 `{`나 `}`가 들어 있는 값은 정의 오류예요(SQL에는 변수가 없어요).** 문자 그대로의 중괄호는 `{{`와 `}}`로 적어요. 증분의 표시(marker)와 키로 단건 읽기는 나중에 이 문법으로 들어와요. 문법을 먼저 정해 두었기 때문에 변수를 더해도 옛 정의의 뜻이 바뀌지 않아요. (시크릿의 플레이스홀더 `{{credential.…}}`와 `{{auth.token}}`는 이 변수와 별개이고 3.3이 정해요.)

### 3.2 컬럼 경로
컬럼의 `paths`는 **대안의 목록**이라서 앞에서부터 처음 값이 있는 경로를 써요. 경로 하나는 점으로 내려가고(`location.rack`) 배열은 순번으로 가리켜요. 이름에 점이 들어 있는 키는 JSON에서 `"paths": ["labels[\"app.name\"]"]`처럼 경로 안에서 따옴표로 적어요.

| 표기 | 뜻 | 지금 |
|---|---|---|
| `a.b` | `a` 아래의 `b` | 지원 |
| `labels["app.name"]` | `labels` 아래의 이름에 점이 들어 있는 키 `app.name` | 지원 |
| `a.0` | 배열의 첫째(지금 코드와 안내서의 표기 그대로예요) | 지원 |
| `[*]` | 레코드 안의 배열을 행으로 펼치기 | `records_path`에만, 한 번. 컬럼 경로에서는 아직 "지원하지 않음"의 정의 오류 |
| `^.a` | (펼친 원소의 컬럼 경로) 원소가 들어 있는 레코드의 `a` | `records_path`에 `[*]`가 있을 때. 첫 단계로만, 한 단계만 |
| `[?이름=값]` | 배열에서 키 `이름`의 값이 `값`인 원소 하나 고르기(`property[?name=a.b].value`) | 컬럼 경로만(ADR-0171). 값은 글자 그대로 맞추고 따옴표 `"…"`로도 적을 수 있어요. 맞는 원소가 없으면 값 없음, 둘 이상이면 레코드가 `ambiguous_path`로 읽을 수 없는 줄. 응답을 읽는 도중에 꺼내는 자리(`records_path`, `total_path`, `next_cursor_path`, `next_path`, 토큰의 경로)에서는 아직 "지원하지 않음" |

한 문법을 `core.ingest`의 `ParsePath`가 읽고, 컬럼 경로, `records_path`, `total_path`, `next_cursor_path`, `next_path`가 모두 그것을 써요(구현됨, ADR-0090). HTTP와 PostgreSQL의 정의에서 경로가 문법에 맞지 않으면 정의 오류이고, 컬럼 경로의 `[*]`는 `source.path.unsupported`예요(`[?…]`는 응답을 읽는 도중에 꺼내는 자리에서만 그래요). `records_path`의 `[*]`와 `^.`는 `ParsePath`를 바꾸지 않고 따로 읽어요(`ParseRecordsPath`, `ParseColumnPath`). 파일의 JSON Lines 컬럼은 대괄호가 없는 경로를 지금처럼 점으로 나눠 읽고, 대괄호가 있는 경로는 이 문법으로 읽되 문법에 맞지 않으면 옛 방식 그대로 점으로 나눠 읽어요(옛 정의가 그대로 돌아요).

**`records_path`의 `[*]`(ADR-0109).** `result[*].interfaces`는 `result`의 레코드마다(바깥 레코드) 그 안의 `interfaces` 배열이 있고, 그 배열의 원소가 이 데이터셋의 레코드라는 뜻이에요. `[*]`는 한 번만 쓸 수 있고 뒤에 경로가 있어야 해요. `json`에서 `[*]` 앞은 바깥 레코드의 배열 위치이고(비면 응답이 그 배열), `json_lines`에서는 줄 안의 바깥 레코드 위치예요(비면 줄이 바깥 레코드). 원소의 컬럼 경로가 `^.`로 시작하면 바깥 레코드의 값을 읽어요(`^.hostid`). `^`는 첫 단계에서만 바깥 참조이고(`^.^.x`, 가운데의 `^`, `^` 하나는 정의 오류), 이름이 `^`인 키는 `["^"]`로 적어요. `[*]`가 없는 데이터셋에서는 `^`가 그냥 키 이름이에요(옛 정의가 그대로 돌아요). 자연 키는 원소의 필드를 하나는 써야 하고(바깥 필드만이면 정의 오류), 배열 안의 위치(숫자 단계)는 키에 쓸 수 없어요. 순서가 바뀌면 키가 다른 원소를 가리키기 때문이에요. id가 없는 원소의 배열은 레코드가 아니라 값으로 매핑해요.
  - **세는 방법.** 페이지 넘김, 짧은 페이지, `total_path`와의 비교, 이어 읽기 토큰의 수는 **바깥 레코드**로 세요. 원소로 세면 offset이 건너뛰어 바깥 레코드가 빠져요. 원소는 바깥 레코드의 배열 순서대로 하나씩 페이지에 넣으므로 레코드 하나가 크더라도 페이지는 한 페이지의 행 수를 넘지 않아요. 바깥 레코드 하나의 원소는 `max_elements`(기본 100,000, 1부터 1,000,000)까지이고 넘으면 `response_format`이에요. 페이지가 바깥 레코드의 가운데에서 잘렸으면 이어 읽기는 그 바깥 레코드의 처음부터 해요(다시 받은 응답에서 안쪽 순서가 달라도 빠지는 원소가 없고, 다시 준 원소는 같은 키의 행이 겹칠 뿐이에요).
  - **배열이 없을 때.** 바깥 레코드에 그 배열이 없거나 null이면 원소는 0개이고, 그런 레코드가 하나라도 있으면 그 데이터셋은 **보인 것만**이에요(없는 배열이 비어서인지 보이지 않아서인지 모르기 때문이에요). 소스가 빈 배열을 생략한다고 아는 정의만 `missing_array: "empty"`를 적고, 그러면 원소 0개이고 완전성은 그대로예요. 다만 바깥 레코드가 하나 이상인데 모두에 배열이 없으면(경로가 틀린 것일 수 있어요) `empty`여도 **보인 것만**으로 끝나고, 이벤트에 "records_path를 확인"이라는 이유가 남아요. `missing_array`의 값은 `seen_only`(기본)와 `empty`예요. 배열이 아닌 값(객체, 문자열, 숫자), 객체가 아닌 바깥 레코드와 원소, 배열까지 가는 중간 단계가 객체가 아닌 값은 `response_format`이에요(없는 키와 null은 배열이 없는 것이에요). 레코드를 읽었는데 행이 하나도 안 나오면(모두 건너뜀) 보인 것만이에요.
  - **파일.** 어댑터 흐름의 파일의 JSON Lines(`parser: json_lines`)도 `records_path`, `missing_array`, `max_elements`를 받아요. 옛 파일 흐름(명령줄의 `ingest run`)은 지금처럼 이 필드를 정의 오류로 거절해요.

값이 스칼라가 아니거나 null이면 값 없음이에요(지금 코드와 같아요). 순번은 소스가 순서를 보장하지 않으면 틀려요. 그 경우를 `[?이름=값]`이 풀어요.

### 3.3 시크릿과 토큰의 플레이스홀더
시크릿의 값과 받은 토큰이 요청에 들어가는 위치는 정해져 있고 `core.ingest`의 한 문법(`ParsePlaceholder`)이 읽어요(ADR-0100).

| 위치 | 쓰는 법 |
|---|---|
| 요청 본문(데이터 요청과 토큰 요청. 같은 JSON 트리 규칙) | 값 하나가 **전체로** `{{credential.<필드>}}`(필드는 `a`부터 `z`와 `_`)나 `{{auth.token}}`인 문자열. 값의 일부로는 안 돼요. 어느 깊이든 되고 값은 JSON으로 인코딩돼요 |
| 헤더 | `auth.headers`의 구조(2.2). `connection.headers`의 값은 지금처럼 시크릿이 아닌 문자열이고, 플레이스홀더가 있으면 정의 오류예요 |
| 주소(경로, 질의), SQL, 이름(키) | 둘 수 없어요(정의 오류). 주소는 접근 로그에 남아요 |

`{{auth.token}}`은 `token_request`에서만, `{{credential.<필드>}}`는 시크릿이 있는 인증에서만 쓸 수 있고, 토큰 요청 안에서는 토큰이 아직 없으므로 `{{auth.token}}`을 쓸 수 없어요. 문자열 안에 이 문자열이 들어 있으면(`Bearer {{auth.token}}`, `{{{{credential.x}}}}`) 정의 오류예요. 소스가 준 값(커서 등)은 플레이스홀더로 읽지 않고 그대로 보내요.

### 3.4 부모의 값을 쓰는 요청(자식 데이터셋, ADR-0111)
앞 요청의 결과(id 목록 같은 것)로 다음 요청을 만드는 API를 위해 HTTP 데이터셋은 다른 데이터셋의 값을 쓸 수 있어요. 값을 주는 쪽이 **부모**, 쓰는 쪽이 **자식**이에요.

```json
{"id": "ds_vm_ids", "collect": false, "request": {"method": "GET", "path": "/v1/vm"}, "records_path": "items",
 "pagination": {"kind": "none"}, "columns": [{"name": "id"}]}
{"id": "ds_vm", "request": {"method": "GET", "path": "/v1/vm/{parent.id}"}, "on_not_found": "skip",
 "parent": {"dataset": "ds_vm_ids", "values": {"id": "id"}, "max_requests": 5000},
 "natural_key": ["id"], "columns": [{"name": "id"}, {"name": "name"}]}
```
- 부모는 `collect: false`(보조)로 두면 행으로 받지 않고 값만 줘요(컬럼, 자연 키, 삭제 규칙을 적으면 정의 오류예요). 자식의 `parent.values`는 `{이름: 부모 레코드의 컬럼 경로}`이고 `{parent.<이름>}`을 경로 세그먼트 안, 질의 값, 본문 값 전체에 써요. 헤더, 이름과 키, 문자열의 일부인 본문 값은 정의 오류예요. 부모는 하나이고 깊이는 하나예요(부모의 부모와 순환은 정의 오류).
- **묶음 조회.** `parent.batch`(`size`, `separator`, `match`)는 값 여럿을 질의나 본문의 변수 하나에 묶어 보내요(`ids=1,2,3`). `match`(응답 레코드에서 그 값을 가리키는 컬럼 경로)는 필수이고, 응답에 레코드가 없는 값을 세서 보인 것만으로 끝내요. **가능하면 묶음 조회 엔드포인트를 쓰세요.** 값마다 요청하는 것보다 요청 수와 시간이 훨씬 적어요.
- **두 단계로 읽어요.** 부모를 끝까지 읽어 값만 모으고(중복 없이, 처음 본 순서) 그다음 자식을 값 하나(묶음 하나)씩 읽어요. 부모의 본문이 열려 있는 동안 자식 요청을 보내지 않아요. 경로의 값은 한 번만 이스케이프하고 본문의 값은 값으로만 넣어요. 쓸 수 없는 값(비었거나 256바이트 초과, 제어 문자, `/`, `.`, `..`, 앞뒤 공백, `;` 앞이 `.`나 `..`인 것 같은 것)은 보내지 않고 `source.parent_value_invalid`로 세요. 상세 응답이 객체 하나이면 레코드 하나예요.
- **완전성.** 404는 불완전이에요(`on_not_found: "skip"`이면 그 값만 건너뛰어요. 묶음은 안 돼요). 읽지 못한 값(404를 건너뛴 값, 보내지 않은 값, 응답이 객체 하나인데 자연 키가 없어 행이 못 된 값)이 서로 다른 부모 값의 5%와 3건을 모두 넘으면 불완전이고, 그보다 적으면 **보인 것만**이에요(지우지 않아요). 부모가 불완전하거나 한도에 걸리면 자식 요청은 0건이고 불완전이에요. 부모가 보인 것만이면 자식도 보인 것만이에요. 값이 셋을 넘는데 어느 응답에도 레코드가 하나도 없으면(모든 값에 `null`, 204, `[]`가 온 것) 권한이나 경로가 잘못된 것일 수 있어 보인 것만이에요. 일부 값만 비었으면 정상이에요. 불완전한 자식은 수신에서 전체가 빠져요.
- **한도(9절).** 자식 요청 수(기본 2,000, 상한 50,000), 자식 시간(기본 30분, 상한 4시간), 묶음 크기(기본 100, 최대 1,000), 부모 값 50만 개와 64 MiB(값마다 고정 오버헤드를 더해 센 바이트예요), 값 하나 256바이트, 주소 8 KiB와 본문 1 MiB예요. `max_requests`에는 부모와 토큰 요청도 들어가요(값이 `max_requests`개이면 부모 요청 때문에 불완전이니 여유를 두세요). 실행 시간 한도는 자식을 읽을 때만 걸어요(자식이 없는 읽기는 요청 수, 페이지 수, 요청 시간이 이미 제한해요). 한도는 읽기 도구의 `Ceilings`이고 서버 플래그는 서버를 조립하는 PR에서 연결해요. 읽기 도구(`Reader`)는 실행마다 새로 만들어요(실행 예산을 하나씩 가져요).
- 점검은 부모의 첫 값만 읽어 자식 요청 한 건을, 미리 보기는 자식 요청 열 건까지 보내고 결과에 "첫 값만 읽음"을 적어요. 이 요청들도 한도에 세요. 미리 보기와 점검이 부모를 읽는 요청은 스무 건까지예요.

### 3.5 HTTP 소스 정의 언어의 더해진 것(ADR-0239)
ADR-0239의 구현 순서 1에서 8이 구현돼 있어요. 계약 스키마의 `oneOf`, `incremental.step`, 나눠 쓰는 읽기의 `since` 합치기는 아직이에요(아래 끝에 적어요).

- **폼 본문.** 데이터셋의 `request.format`이 `json`(기본)이나 `form`이에요. `form`은 POST에서만 쓰고, 본문의 값은 글자, 숫자, 불리언, 또는 그것들의 목록이에요. 목록은 같은 이름을 되풀이해서 보내요(이름 하나에 100개까지). 중첩한 객체나 목록 안의 목록은 정의 오류(`source.request.format_invalid`)예요. 폼에서 페이지 매개변수는 점이 든 이름을 쓸 수 없어요.
- **경로.** 필터의 키는 원소 안의 경로예요: `Members[?Status.State=Enabled]`처럼 맨이름이면 점으로 내려가고, 따옴표로 묶으면 점이 든 키 하나예요. 경로는 32마디까지, 필터의 키는 8마디까지예요.
- **원소 자신 `.`.** `records_path`가 `[*]`를 가질 때 컬럼의 경로 `.`는 원소 자체(글자인 원소)를 읽어요. 그때는 원소가 객체가 아니어도 돼요.
- **값 변환.** 컬럼의 `transform`은 `trim`, `lower`, `upper`, `last_segment`, `prefix`, `suffix`, `match`, `map`, `epoch_seconds`, `epoch_millis` 가운데 세 개까지를 차례로 써요. 인자가 없는 연산은 이름만 글자로 쓰고(`"last_segment"`), 있는 연산은 객체로 써요. 결과가 없으면 값 없음이에요. 상수 컬럼에는 쓸 수 없고, 잘못된 변환은 `source.transform_invalid`예요.
- **연결.** `connection.max_concurrent_requests`(1에서 8, 기본 1)와 `connection.follow_scope`(`base_path`나 `origin`)가 있어요. `follow_scope`의 기본 `base_path`는 링크를 `base_url`의 경로 아래에서만 따라가고, `origin`은 같은 서버 전체로 넓혀요. 다른 서버의 주소는 어떤 설정으로도 읽지 않아요(`follow`가 링크를 따라갈 때도 같아요).
- **상대 장비 보호.** 같은 호스트와 포트를 읽는 모든 소스와 읽기는 서버 안의 한도기 하나를 지나요. 한도는 지금 읽고 있는 읽기들의 설정 가운데 가장 작은 값이에요. 429나 503을 받으면 그 읽기가 끝날 때까지 초당 요청 수를 절반으로(최대 5초에 한 번까지) 줄이고 동시 요청을 1로 내려요. 이때 이벤트 `rate_reduced`가 서버 로그에 한 줄 남고, 그 데이터셋은 읽기를 끝까지 마쳐요(불완전이 되지 않아요). 줄인 일은 실행 결과(ADR-0250)의 경고 `rate_reduced`와 보고서의 `report.datasets[].rate_reduced`(처음 받은 상태, 429나 503의 횟수, 소스가 기다리라고 해서 기다린 초, 호스트의 초당 요청 수와 동시 요청 수의 앞뒤)로도 읽을 수 있어요. 오래 걸린 실행이 왜 느렸는지는 여기서 봐요([ADR-0261](adr/0261-the-rate-a-source-asked-a-read-to-reduce-is-a-warning-of-the-run-and-the-views-of-the-standard-model-are-there-for-every-grade.md)). 서버가 여럿이면 서버마다 따로 세요.
- **리디렉션.** 3xx는 따르지 않고 읽기를 끝내요. 오류에는 상태 코드와 `Location`의 출처와 경로만 남고 질의와 사용자 정보는 지워져요.
- **나가는 연결.** 소스의 연결마다 호스트와 포트의 쌍 목록(API 주소, 다른 곳이면 토큰 주소)이 클라이언트에 걸려, 목록에 없는 쌍으로는 요청이 나가지 않아요.
- **단계의 줄.** 읽기는 단계(`steps`)의 줄이고 다섯 단계까지예요. 데이터셋이 자기 `steps`를 갖거나, 소스의 `reads[]`의 이름을 `read`로 대고 `step`으로 어느 단계의 레코드를 읽을지 정해요(`expand`는 그 레코드의 배열을 펼쳐요). 첫 단계가 아닌 단계는 앞 단계의 레코드마다 한 번씩 읽어요. 앞 단계의 값은 `from.values`(이름에서 앞 단계 레코드 안의 경로)로 받고, 요청에서는 `{from.이름}`(`{parent.이름}`과 같은 말)으로 써요. 서버는 이 정의를 지금의 부모 엔진이 읽는 숨은 데이터셋의 사슬(`<데이터셋>.<단계>`)로 풀어서 읽어요. 그래서 부모 사슬의 깊이가 다섯까지 넓어졌고, 한 레코드에서 나오는 값, 중복 제거, 한도, 완결 판정이 단계마다 같은 규칙으로 돌아요.
- **링크 따라가기.** 요청의 `follow: "{from.이름}"`은 값 하나를 주소 전체로 써요. 같은 출처(`connection`의 호스트와 포트)만 읽고, `%2f` 같은 인코딩된 구분자나 점 마디가 든 값은 읽지 않으며, 기본은 `base_url`의 경로 아래만이에요(`follow_scope: origin`이면 같은 출처 전체). 다른 서버의 링크는 값이 있어도 요청하지 않고 "읽지 않은 값"으로 세요. 응답이 404인 값은 `on_not_found: skip`이면 건너뛰어요.
- **여러 값과 위 단계.** `from.values`의 경로에 `[*]`가 하나 있으면 배열의 원소마다 값 하나가 나와요(한 레코드에서 1000개까지). 경로 앞의 `^.`는 앞 단계의 요청이 받았던 값을, `^.^.`는 그 앞 단계의 값을 읽어요(`^`는 다섯 단계 안에서만, `MaxContextDepth` 단언 시험이 이 깊이를 지켜요). 리프 데이터셋의 컬럼 경로는 `^.`(한 단계)만 읽어요.
- **값 변환(`from.transform`, [ADR-0251](adr/0251-http-source-language-completed-post-in-a-step-transform-of-the-values-taken-fingerprint-with-the-transforms-and-the-deep-read-held-by-tests.md)).** `from.transform`은 `values`의 이름마다 컬럼의 `transform`과 같은 연산 목록(세 개까지)을 줘서, 앞 단계의 값을 다음 요청의 경로, 질의, 본문에 넣기 전에 다듬어요(링크에서 `last_segment`로 id만 뽑는 것이 대표예요). 결과는 글자예요. 값을 만들지 못하면 그 값은 보내지 않고 읽지 못한 값으로 세요. 부모 블록(`parent.transform`)도 같아요. 정의 오류는 `source.from_values_invalid`(단계)와 `source.parent_invalid`(부모 블록)예요. 경로의 한 마디가 될 수 없는 값(슬래시나 역슬래시)은 전과 같이 보내지 않고, 그 까닭(값 없이)과 `last_segment`를 쓰라는 안내는 실행의 경고 `values_not_sent`와 보고서의 `not_sent` 개수로 나와요(이벤트에는 붙지 않아요).
- **단계 안의 POST.** 단계의 요청은 `POST`일 수 있고 본문은 JSON이나 폼이에요. POST는 단계를 가진 데이터셋이나 소스의 `read`에 `post_reads`가 있을 때만 받아요(숨은 단계 데이터셋도 같은 검사를 받아요). 본문의 `{from.이름}`은 값 전체일 때 그 값(글자나 정수)으로 바뀌어요.
- **한도와 완결 판정.** 단계가 가진 값이 `parent.max_requests`의 한도나 바이트 한도를 넘으면 읽기는 `source.step_values_limit` 오류로 끝나요. 앞 단계에서 읽지 못한 값(잘못된 값, 다른 서버의 링크, 404로 건너뜀)은 5%를 넘고 3개를 넘으면 불완전한 수집이고, 그보다 적으면 "본 만큼"이라는 알림만 남아요. 점검과 미리 보기는 단계마다 첫 값 하나만 읽어서 요청이 단계 수를 넘지 않아요.
- **읽기 나눠 쓰기.** 같은 `read`를 읽는 데이터셋은 같은 단계의 요청을 한 번만 보내요. 한 실행의 Reader가 완전히 읽은 JSON 200 응답을 (방법, 주소, 본문)으로 기억하고(전체 32MiB, 응답 하나 4MiB까지) 다른 데이터셋의 같은 요청에는 그것을 써요. 넘치는 응답은 다시 요청하고 레코드는 달라지지 않아요.
- **아직 없는 것.** 계약 스키마(정의 본문)에 경로와 `follow`, 데이터셋 형태를 가르는 `oneOf`가 없어요(생성기가 아직 못 내요. 서버의 검사가 같은 것을 거절해요). `incremental.step`과 나눠 쓰는 읽기의 증분 `since` 합치기도 없어서, 증분 데이터셋은 자기 마지막 요청에만 `since`를 더해요. `from.values`는 경로 하나만 받고 대안 목록이 없어요(값을 다듬는 것은 `from.transform`이에요). 여러 단계의 POST는 데이터셋(자기 `steps`일 때)이나 `read`에 `post_reads`가 있어야 해요.

## 4. 이름만 정해 둔 필드
지금은 받지 않고(적으면 모르는 필드로 거절) 뒤에 같은 이름으로 들어와요.

| 위치 | 이름 |
|---|---|
| 데이터셋 | `keyed_read`, `marker`, `event_time`, `follow`, `row_select`(지금의 `records_path`가 그 일부), `redact` |
| 컬럼 | `sensitivity` |
| 소스 | `endpoints`(토큰 주소처럼 호스트가 둘 이상일 때), `protection`, `expected_interval`, `preset` |

`status`도 소스의 필드로 뒤에 와요. 지금 소스의 읽기 응답에는 마지막 실행의 참조(`last_sync_run`)만 있어요.

## 5. 지원 기능
소스의 **지원 기능**(`capabilities`)은 역할의 권한(`edit_definitions` 등)과 다른 말이에요. **사용자가 적지 않아요.** 서버가 어댑터와 데이터셋의 설정에서 계산해서 소스의 읽기 응답에 데이터셋마다 `capabilities`로 내요. 지금 값은 `full_read`뿐이에요. PostgreSQL의 `table` 데이터셋은 뒤에 `keyed_read`를 자동으로 가져요. 사용자가 적게 하면 소스가 못 하는 일을 한다고 선언할 수 있어서예요. 어댑터와 설정에서 낼 수 있는 지원 기능의 목록은 `GET /v1/adapters`가 줘요.

## 6. 어댑터의 포트

### 6.1 이번에 구현하는 셋과 뒤에 추가할 셋
포트의 이름은 [ADR-0008](adr/0008-ingestion.md)의 것을 써요(결정 2의 메서드 6개와 [수집 설계](ingestion.md) 3.2의 `keyed_read`). 어댑터는 **구현한 인터페이스만** 가져요. 쓰기 메서드는 없어요.

| 포트 | 하는 일 | 이번 |
|---|---|---|
| 전체 수집(`fetch_all`) | 지금의 `Fetcher`를 확장한 것이에요. 레코드의 순서와 완전성을 내요(**예정(ADR-0086)에서** 페이지의 흐름과 이어 읽기 토큰이에요) | 구현 |
| 점검(`check`) | 접속, 인증, 권한을 확인해요. 항목별로 결과를 내요(**예정(ADR-0086)에서** 첫 페이지를 실제로 읽어요) | 구현 |
| 소스 탐색(`inspect`) | 구조(테이블, 컬럼, 기본 키)와 샘플을 읽기 전용으로 내요. 양에 상한이 있어요. "미리 보기"는 이 포트가 아니라 서버가 가진 레코드로 하는 정의 미리 보기예요([정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 8절) | 구현 |
| 증분 수집(`fetch_since`) | `marker` 뒤로 바뀐 것 | 뒤에 |
| 이어서 수집(`follow`) | 소스 커서부터 이벤트 | 뒤에(Kafka 소스는 이 포트가 아니라 서버의 소비자가 읽어요, 2.9) |
| 키로 단건 읽기(`keyed_read`) | 객체 하나의 키로 그 레코드만 | 뒤에 |

점검과 소스 탐색은 시간 한도가 있는 동기 요청이에요. 점검이 PostgreSQL에서 하는 일은 7.2에 있어요.

### 6.2 레코드의 전달 형식
전체 수집의 출력은 바이트가 아니라 **레코드의 순서와 완전성**이에요(**예정(ADR-0086)에서 바뀌어요**: 페이지의 흐름이에요. 페이지마다 이어 읽기 토큰과 끝까지 읽었는지를 알려요. [수집의 규모 설계](ingestion-at-scale-identity.md) 6절). 레코드는 JSON 객체 하나와 선택 필드(소스의 위치와 소스의 시각)예요. 이번에는 위치만 채워요.

- 지금의 `Capture`(데이터셋, 바이트, 해시, 완전성, 이유)에 이 전달 형식을 더해요. 이 모양이면 파싱을 건너뛰고 컬럼 경로만 적용해요. 파일 어댑터는 바이트를 그대로 내고 파서를 거쳐요.
- 완전성은 "끝까지 갔는지"와 이유예요. 페이지 수, 바이트, 시간, 요청 수의 한도를 넘거나 전체 개수와 다르면 불완전해요. 불완전한 수집은 지금처럼 쓰이지 않고(원본 레코드를 닫지 않아요) 이유가 실행 기록에 남아요.
- 문제 목록의 위치는 파일에서는 "몇째 줄"이고, DB와 API에서는 "몇째 페이지의 몇째 레코드"와 자연 키예요.
- 값은 모두 문자열이에요(2.3의 규칙).
- 레코드를 읽는 어댑터가 쓸 부품은 `core.ingest`에 있어요(구현됨, ADR-0090). `RowBuilder`는 레코드 하나를 행으로 바꾸고(파일의 JSON Lines와 같은 규칙), `PageWriter`는 행을 페이지로 잘라요(파일 어댑터와 같은 규칙이라 페이지의 크기를 바꿔도 결과가 같아요). `SourceError`는 소스를 읽지 못한 일을 설정, 일시적인 문제, 제품의 세 갈래로 나누고, 마스킹 함수는 8절과 12절의 규칙으로 값을 마스킹해요. 어댑터는 로그를 직접 남기지 않고 선택 인터페이스 `Observer`에 일어난 일을 알려요. 앞의 몇 페이지를 사람에게 보여 주는 `Previewer`도 선택 인터페이스예요.

### 6.3 조립
어댑터는 조립 지점(`cmd.praxium`)에서 "종류 이름 → 여는 함수"로 등록해요. 수집 서비스는 어댑터를 가져오지 않고 등록된 것을 이름으로 불러요. 어댑터끼리도 가져오지 않아요. REST 어댑터의 조립에는 시크릿을 복호화하는 포트가 없어요([정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 3절).

## 7. 읽기 전용: 강제하는 것과 못 하는 것
"읽기 전용"은 이 코드가 강제하는 것과 소스 쪽 계정이 지키는 것을 구분해서 써요. 둘을 섞어 말하지 않아요.

### 7.1 HTTP
| | 내용 | 확인 |
|---|---|---|
| 강제해요 | 기본은 GET이에요. POST는 데이터셋이 `post_reads`로 밝혔을 때와 토큰 발급 요청에만 써요. 정의는 `GET`과 `POST`만 받고(다른 메서드는 정의 오류) 요청을 만드는 코드는 한 곳이며 그곳이 두 메서드만 써요 | 테스트(정의 오류와 요청 조립) |
| 강제해요 | POST 데이터셋은 재시도하지 않아요. 실행 기록과 화면에 매번 "POST로 읽는다"를 보여요 | 테스트 |
| 못 해요 | 소스가 GET에 부작용을 두었는지, `post_reads`가 정말 읽기인지 | 소스 쪽 계정의 권한이 경계예요 |
| 약해져요 | [ADR-0008](adr/0008-ingestion.md) 결정 1과 15의 첫째 방어선(프리셋의 요청 허용 목록)이 없어요. 사용자가 요청을 직접 적어요 | 그래서 소스의 등록과 접속 변경은 `edit_definitions`와 `run_sources`를 둘 다 가진 주체의 일이에요(8절) |

### 7.2 PostgreSQL
**실행마다** 새 연결을 맺고(연결은 1개), 데이터셋을 자연 키의 순서로 **페이지마다 짧은 읽기 전용 트랜잭션 하나**(반복 가능한 읽기, `BeginTx(ReadOnly)`)에서 읽어요. 페이지마다 **같은 모양의 준비한 문장 하나**만 실행하고(`table`이든 `sql`이든 키 뒤의 조건과 `LIMIT`만 달라지는 문장이에요. 준비하지 않고 보내는 방법이 없어서 여러 문장은 문법 오류예요), 페이지 사이에는 원본에 아무것도 잡아 두지 않아요. 문장 시간(`statement_timeout`), 잠금 시간(`lock_timeout`), 트랜잭션 안의 대기 시간(`idle_in_transaction_session_timeout`)은 세션이 아니라 그 트랜잭션에만 걸어요(`set_config(…, true)`). 큰 결과를 한꺼번에 메모리에 올리지 않아요. 트랜잭션 하나는 시간(문장 시간의 5배와 10초)과 읽는 바이트(페이지 바이트 한도의 4배와 1MiB)에 한도가 있어, 넘으면 그 읽기의 모든 연결을 닫고 조용해진 소스에서도 시간 안에 돌아와요. 악의적인 서버가 보낸 모양이 틀린 바이트는 드라이버가 패닉해도 그 읽기 하나만 `response_format`으로 끝내요. 이어 읽기 토큰은 마지막 키의 문자열과 데이터셋의 지문이고, 한 키의 행은 한 페이지에 모두 실어요(한 페이지보다 많으면 불완전한 수집이에요). 키로 쓰는 타입과 값을 문자열로 바꾸는 규칙, 토큰의 모양은 [ADR-0093](adr/0093-postgres-source-adapter-keyset-pages-and-driver-containment.md)에 있어요. 사용자의 `sql`은 준비 단계의 결과 설명으로 걸러요. **예정(ADR-0093)에서** 첫 단어(`SELECT`, `WITH`, `TABLE`, `VALUES`) 필터도 더해요.

문서와 화면에 이 문장을 그대로 써요. **"프락시움은 읽기 전용 트랜잭션에서 문장 하나만 실행한다. 보통의 쓰기 문장은 막히지만 함수 호출과 `COPY TO`는 막지 못한다. 경계는 소스 쪽의 읽기 전용 계정이다."**

- 점검은 첫 페이지를 실제로 읽고 단계별로(시크릿, 이름과 연결, TLS, 인증, 문장, 키 컬럼, 첫 페이지) 알려요. 결과에는 단계 말고도 **알림**(`source.plaintext_transport`: 자격 증명과 데이터가 암호화 없이 간다, `source.pin_expiry_ignored`: 고정한 인증서는 만료돼도 받는다)이 붙고, 점검이 인증서 때문에(검증 실패나 고정 불일치) 실패하면 서버가 보낸 인증서의 요약(주체, 발급자, SAN(스무 개까지), 유효 기간, 고정에 쓸 지문 `sha256/…`)도 붙어요. 요약은 같은 주소로 핸드셰이크만 한 번 더 해서 얻고(요청이나 비밀번호는 보내지 않고, 연결 정책은 그대로 걸려요), 서버가 보낸 문자열이므로 제어 문자와 서식 문자를 빼고 길이를 자른 것이고(잘렸으면 `Truncated`로 알려요), 서버가 쓴 문자열이라 화면은 반드시 이스케이프해서 텍스트로만 보여요. 서버가 인증서를 바꾸면 새 지문을 보이며 실패해요. 이 요약은 서버의 내부 이름을 드러내므로, 점검을 부르는 쪽(점검 API)이 그 소스의 접속을 바꿀 권한이 있는 사람에게만 보여야 해요. **예정(ADR-0093)에서** 그 계정이 쓰기 권한을 가졌는지도 조사해 경고해요. 조사하지 못하면 "확인했다"가 아니라 "확인하지 못함"이라고 써요.
- 연결을 맺는 순간의 실제 IP 검사와 거절 목록(8절)을 HTTP와 같은 다이얼러로 PostgreSQL 접속에도 걸어요.
- 접속 설정을 서버의 환경에서 읽지 않아요. 접속 설정을 손으로 채워서 환경 변수, 서비스 파일, `.pgpass`, 홈 폴더의 인증서를 보지 않아요(어댑터가 구현했고 테스트가 적대적인 환경으로 확인해요). `PQGO_DEBUG`가 설정된 채로는 서버가 시작하지 않고 어댑터도 읽지 않아요. 사용자 이름, 비밀번호, 호스트, 데이터베이스 이름에 NUL이나 제어 문자가 있으면 연결하지 않아요.
- 오류는 8절의 분류로 바꿔요. 예외 하나: 사용자가 쓴 SQL의 문법 오류와 없는 테이블과 컬럼(SQLSTATE 42류)은 요청한 사람에게 그 응답에서만 서버의 문장과 위치를 보여요. 실행 기록과 로그에는 분류만 남겨요. 서버의 문장에서는 열어 둔 시크릿의 비밀번호와 사용자 이름을 마스킹해요(4바이트 이상, [ADR-0157](adr/0157-postgres-source-takes-the-values-of-its-secret-out-like-http.md)). **읽은 행의 시크릿**: HTTP 어댑터와 같은 규칙으로 행을 만들기 전에 레코드에서 비밀번호를 마스킹해요(8바이트 이상. HTTP와 같은 형태에 접속 문자열 안의 형태를 더해요). 사용자 이름은 행에서 마스킹하지 않아요. 마지막 키에 비밀번호나 사용자 이름이 들어 있는 페이지는 이어 읽기 토큰 없이 내고 이벤트 `token_left`로 알려요. 마스킹한 뒤 같아진 키는 두 행 그대로 넘기고 2단계가 중복으로 다뤄요. 형태와 길이 기준과 마스킹 함수는 `core.ingest`의 것 하나를 두 어댑터가 함께 써요(ADR-0157).

## 8. 바깥으로 나가는 요청의 통제
소스를 등록할 수 있는 사람은 서버가 접속할 수 있는 모든 내부 주소에 GET을 보낼 수 있고 응답의 일부를 볼 수 있어요. 그래서 **소스의 등록과 접속 변경은 `edit_definitions`와 `run_sources`를 둘 다 가진 주체(지금의 역할 표로는 `editor`와 `operator`를 함께 가진 주체)의 일이고 감사에 남아요.** 이 문장을 문서와 화면에 둬요. 아래는 그 위험을 줄이는 장치들이에요.

통제 코드는 HTTP 어댑터 안이 아니라 별도의 한 곳에 두고 정책(거절 목록, 허용하는 스킴, 시간 한도)을 인자로 받아요. PostgreSQL 접속이 같은 코드를 쓰고, 뒤에 서버가 바깥으로 요청을 보내는 다른 기능이 생겨도 같은 코드를 지나요.

| 구분 | 내용 |
|---|---|
| 경로 | `/`로 시작해요. `//`, `\`, `?`, `#`, 스킴이 없어요. 조립한 주소의 스킴, 호스트, 포트가 `base_url`과 같은지 다시 확인해요 |
| 리디렉션 | 따르지 않아요(3xx는 오류). 다음 페이지의 주소(본문, `Link` 헤더)는 같은 출처일 때만 따라요 |
| 실제 IP | **이름을 스스로 한 번 풀고, 풀린 모든 주소를 검사하고, 검사한 IP 주소로 직접 연결해요**(다시 풀지 않아요. 이름 풀이가 연결마다 다른 IP를 주는 공격을 막아요). 하나라도 거절 목록에 있으면 전체를 거절해요. 거절 목록: 링크 로컬, 메타데이터 주소, `0.0.0.0`과 `0.0.0.0/8`, 멀티캐스트, 예약 대역과 브로드캐스트, IPv4를 담은 IPv6(매핑, 호환, 번역, NAT64, 6to4)의 내부 주소, 터널 주소(Teredo), 서버 자신의 API 주소. 서버 플래그(`-source-deny-ranges`. IP와 CIDR만)로 더해요. 사설 주소와 루프백은 기본으로 허용해요. 사설과 루프백을 막고 예외만 여는 엄격한 정책(`DenyPrivate`)도 있어요 |
| 프록시 | 쓰지 않아요. 환경 변수를 읽지 않는 전송 계층을 새로 만들어요 |
| 헤더 | `connection.headers`에 `Host`, `Authorization`, `Cookie`, `Proxy-*`, `Accept-Encoding`, `Content-Length`, `Transfer-Encoding`, `Connection`과 메서드를 바꾸는 `X-HTTP-Method-Override`, `X-HTTP-Method`, `X-Method-Override`와 연결을 바꾸거나 끝내는 `Upgrade`, `TE`, `Keep-Alive`, `Trailer`, `Expect`를 쓸 수 없어요(`Content-Type`은 본문 형식을 요구하는 API가 있어 써도 돼요). 인증은 `auth`로만 해요. `auth.headers`의 이름도 같은 목록을 지나고(`Authorization`은 써도 돼요) 접근 로그에 남는 헤더(2.2)는 쓸 수 없어요 |
| 전송 계층 | `https`가 기본이에요. `http`(와 PostgreSQL의 `sslmode=disable`)는 풀린 주소가 모두 루프백이거나 `-source-plaintext-ranges`(IP와 CIDR 목록. 빈 목록은 루프백만)의 범위 안에 있을 때만이에요. TLS는 1.2 이상이고 인증서와 이름을 언제나 확인해요. **확인을 끄는 길은 없어요**(ADR-0091이 ADR-0058의 `tls_verify: false`와 `-allow-unverified-source-tls`를 철회했어요). 검증할 수 없는 인증서는 정의의 `tls.pins`가 키 지문으로 확인을 대신해요(ADR-0105) |
| 오류 | 표준 라이브러리와 드라이버의 문장을 그대로 쓰지 않아요. 이름 풀이, 연결, TLS, 인증, 권한, 시간 초과, 응답 형식으로 분류해요. 토큰 발급 응답의 본문을 오류에 넣지 않아요 |
| 로그 | 값을 래핑한 타입에서 꺼내는 위치는 어댑터의 요청 조립 한 곳이에요(테스트로 고정). 요청과 응답을 로그에 찍는 코드가 없어요 |

`-source-plaintext-ranges=10.1.0.0/16,192.0.2.7`은 암호화 없는 접속(`http`, PostgreSQL의 `sslmode=disable`)을 루프백 말고 허락할 주소 범위예요(기본은 빈 목록, 곧 루프백만이고 [ADR-0064](adr/0064-security-basics-report-channel-pinned-actions-and-database-tls.md)의 데이터베이스 TLS 플래그와 같은 방식으로 꺼져 있어요). IP와 CIDR만 받고 호스트 이름은 받지 않아요(이름은 풀리는 주소가 바뀔 수 있어서 풀린 주소로 판정하는 규칙과 맞지 않아요). 풀린 주소가 하나라도 범위 밖이면 거절해요. 모든 주소를 허락하려면 `0.0.0.0/0,::/0`을 적어야 하고, 거절 목록(링크 로컬, 메타데이터 주소, 거절 범위 플래그, 서버 자신의 API)은 이 범위와 상관없이 거절해요. 넓은 대역보다 소스 주소 하나(`/32`)를 권해요. 옛 이름 `-allow-insecure-sources`는 없애요(남기면 "모두 허락"의 뜻이 조용히 바뀌어요). `-source-deny-ranges`는 거절 목록에 더하는 플래그예요(IP와 CIDR). 이것은 ADR-0018 결정 9의 "소스별 예외, 승인, 기한"이 아니라 정의의 명시와 서버 플래그로 여는 방식이고 기한이 없어요.

**구현(`adapter.egress`, [ADR-0091](adr/0091-egress-defence-in-one-unit-adapter-egress.md)).** 위 표의 실제 IP, 프록시, 전송 계층, 오류, 리디렉션, 같은 출처의 규칙은 이 유닛이 해요. 어댑터는 `Dialer`와 `Client`(PostgreSQL은 `RegisterPostgresTLS`)를 여기서 받고, TLS 설정(`*tls.Config`)은 이 유닛 밖에서 다룰 수 없어요(설정을 만드는 함수는 모두 비공개예요). 그리고 자기 연결을 따로 만들지 않아요. 조립부가 아직 없어서 `-source-plaintext-ranges`와 `-source-deny-ranges` 플래그는 예정이에요(목록을 읽는 `egress.ParseRanges`와 `Policy`의 `PlaintextRanges`와 `Deny`는 있어요). 이 유닛이 정한 것 가운데 위 표와 다른 곳은 둘이에요. (1) 확인을 끄는 길이 없어요. 확인을 대신하는 것은 고정 하나이고 `pin.go`의 `pinnedTLSConfig` 한 곳에만 있어요(핀 없이는 그 경로를 탈 수 없고, 어댑터는 TLS 설정을 직접 다루지 않아요). (2) 리디렉션은 기본으로 따르지 않고(3xx는 오류), 켜도 같은 출처의 것만 따라요. 다른 출처로의 리디렉션은 다시 검사하는 대신 거절해요(자격 증명이 들어 있는 헤더가 다른 곳으로 가지 않게요). HTTP 어댑터는 `net/http`를 import하지 않고 이 유닛의 `Request`와 `Response`(`Client.Do(ctx, Request)`)만 써요. 속도 제한과 재시도는 이 유닛이 아니라 HTTP 어댑터의 일이고 `adapter.httpsource`가 해요(구현됨). 조립부에서 이 어댑터를 등록하는 일과 `-source-plaintext-ranges`, `-source-deny-ranges` 플래그는 아직 예정이에요.

## 9. 한도
숫자는 [기본값 표](defaults.md)에 "예정"으로 있어요. 넘으면 불완전한 수집이에요(HTTP의 응답 하나가 `max_response_bytes`를 넘는 것만 설정 오류예요. 구현됨, ADR-0092. 페이지 수, 요청 속도, 재시도, 요청 시간도 HTTP 쪽은 구현됨).

- 페이지 수(기본 1,000), 압축을 푼 뒤의 바이트(한 페이지의 바이트와 데이터셋 전체의 바이트), 실행 전체의 시간과 요청 수.
- 요청의 속도(초당 5회)와 재시도(GET의 429와 5xx에서 `Retry-After`를 지켜 세 번까지, 401과 403은 곧바로 멈춰요).
- 데이터셋마다 5천만 행이고 한 페이지는 1만 행이나 8 MiB 가운데 먼저 도달하는 쪽이에요([ADR-0086](adr/0086-redesign-ingestion-for-tens-of-millions-of-objects.md)의 새 흐름의 시작 값이에요. 옛 파일 흐름의 20만 행 한도는 그 흐름에만 남아요). 응답 하나에서 만든 행의 바이트 합(키와 셀)은 `max_response_bytes`의 4배까지이고 넘으면 `response_format`이에요(`^.`로 읽은 바깥 값이 원소마다 행에 실리기 때문이에요. 고정 비율이에요). HTTP 응답 하나는 압축을 푼 뒤 16 MiB(정의에서 256 MiB까지), 한 번의 재시도를 기다리는 시간은 60초가 시작 값이고 `connection`에서 바꿀 수 있어요. 레코드 하나는 2 MiB까지이고 정의에서 바꿀 수 없어요. PostgreSQL의 문장 시간은 60초예요. 한 번의 실행이 받는 동안 준비 테이블에 넣는 바이트는 소스 정의의 `limits.max_stage_bytes`(기본 8 GiB)까지예요(ADR-0171). 한도를 넘게 하는 페이지는 넣지 않고 실행이 `canceled`(`ingest_guard_stop`)로 끝나요. 이유 `stage_limit`(`bytes`, `limit`)이 안전장치의 이유처럼 실행 기록에 남고, 준비 테이블은 비워요. 이 이유는 `accept`로 넘길 수 없어요.
- 부모의 값을 쓰는 데이터셋(3.4)은 자식 요청 수 2,000(상한 5만), 자식 시간 30분(상한 4시간), 실행의 요청 수 20만과 시간 2시간(최대 6시간), 부모 값 50만 개와 64 MiB(센 바이트), 값 256바이트, 묶음 1,000, 주소 8 KiB, 본문 1 MiB예요. 넘으면 불완전이에요. 부모와 자식과 토큰 요청을 모두 세요. 미리 보기와 점검은 자식 요청을 열 건(점검은 한 건)까지, 부모를 읽는 요청을 스무 건까지만 보내요(ADR-0117). 실행 시간 한도는 자식을 읽을 때만 걸려요. (ADR-0111)
- 동시에 도는 수집은 4개이고, 소스 하나의 수집은 겹치지 않아요([수집 서비스와 실행](ingestion-service.md) 5절).

## 10. HTTP의 선언만으로 되는 것과 안 되는 것
선언만으로 되는 것은 **평면 목록까지**예요. 소스를 연결하기 전에 이 표로 판단해요.

| 경우 | 되나요 |
|---|---|
| 토큰을 헤더로 보내는 평면 목록(페이지 번호, 오프셋, 전체 개수) | 돼요 |
| 로그인 요청으로 토큰을 받는 API(본문이 JSON이나 폼. 본문이 중첩된 JSON-RPC도) | 돼요 |
| 다른 호스트의 인증 서버에서 토큰을 받는 API(OAuth2 `client_credentials`의 폼, `client_secret_post`와 `client_secret_basic`) | 돼요(`request.url`. 시크릿이 두 호스트를 허용해야 해요) |
| Basic 인증으로 로그인하고 응답 본문이 토큰 문자열 하나인 API(세션 생성 형태) | 돼요(`credentials_in: basic`, `token_from: body`) |
| 키를 헤더의 이름을 골라 보내거나(`auth.headers`) 요청 본문의 값으로 보내는 API | 돼요(`custom`, 본문의 `{{credential.<필드>}}`) |
| 다음 페이지의 주소를 본문이나 `Link` 헤더로 주는 API(같은 출처) | 돼요 |
| 삭제를 상태 값으로 알리는 소스 | 정제의 `filter`로 걸러서 닫아요(ADR-0052). 돼요 |
| OAuth2 클라이언트 자격 증명(토큰 주소가 다른 호스트) | 안 돼요 |
| 키를 질의 인자로 받는 API | 안 돼요(시크릿을 주소에 둘 수 없어요. 의도한 제한이에요) |
| POST 본문에 페이지 번호, 오프셋, 커서를 넣는 검색 API와 JSON-RPC | `params_in: body`와 본문 안의 경로(`params.page`)를 적으면 돼요. 200으로 오는 JSON-RPC의 `error`도 읽어요(2.2) |
| 레코드가 배열이 아니라 "키 → 객체"의 맵 | 안 돼요 |
| 레코드 안의 배열을 행으로 펼치기(호스트 안의 인터페이스, VM 안의 디스크) | 돼요(`records_path`의 `[*]`와 `^.`. 3.2) |
| 줄마다 JSON으로 답하는 내보내기 API | 돼요(`response_format: json_lines`. 2.2) |
| 조건으로 요소 고르기 | 컬럼 경로에서는 돼요(`[?이름=값]`. 3.2) |
| 앞 요청의 결과가 필요한 요청(id 목록으로 상세 조회, id 목록을 질의나 본문에 넣는 일괄 조회) | 돼요(`collect: false`인 부모와 `parent`. 3.4. 묶음 조회 엔드포인트가 있으면 그것을 쓰세요) |
| 관계가 별도 호출로만 나오는 경우 | 호출이 평면 (부모, 자식) 행을 주면 값만 붙이는 피드와 링크 정의로 될 수 있어요(실행해 보지 않았어요) |
| 값이 배열이나 객체인 컬럼 | 값 없음이 돼요 |
| 값의 시각 | 받지 않아요. 모든 값의 시각은 수집한 때예요 |
| PostgreSQL | `sql`이 조인, 펼치기, 피벗을 대신하므로 위의 대부분이 돼요 |

[수집 설계](ingestion.md) 12절의 "선언만으로 되는 것은 단순한 요청까지"를 이 표가 구체적으로 적은 거예요. 까다로운 소스는 어댑터가 따로 필요해요.

## 11. 샘플 소스
DB와 API는 연결할 곳이 있어야 해 볼 수 있어요. 합성 세계(작은 세계)를 읽기 전용 HTTP API로 내는 명령과 PostgreSQL에 넣는 SQL을 내는 명령을 둬요(`praxium sample-source serve|sql|definitions`, [ADR-0200](adr/0200-source-extras-input-folder-statistics-line-template-sample-source-limits-credential-flag-and-checks.md)).

- API는 토큰 발급, 페이지 번호와 전체 개수, 본문의 다음 주소를 가진 경로를 함께 내요. 안내서, 독립 검증, E2E 테스트가 모두 이것을 써요.
- 그 소스에 맞는 소스 정의와 매핑 정의의 예시를 함께 내요. PostgreSQL용 SQL에는 읽기 전용 역할을 만드는 문장을 넣어요.
- API를 내는 코드는 조립부(`cmd/praxium`)에 둬요. 네트워크 표준 라이브러리는 조립부에만 허용되고 코드가 작아서 새 유닛을 만들지 않았어요(ADR-0200).
- 테스트의 주소는 문서용으로 예약된 `example.test` 같은 이름만 써요. 특정 제품의 경로나 헤더 접두어를 쓰지 않고, 지어낸 이름으로 같은 모양을 만들어요.

## 12. 알려진 한계와 미결
- 값의 시각은 수집한 때이고, 증분과 스트림이 없어서 소스가 바뀐 것을 받는 길은 전체 읽기뿐이에요.
- 수집한 값에 섞인 시크릿은 열어 둔 시크릿의 값만 지워요(HTTP와 PostgreSQL 어댑터, ADR-0097, ADR-0100, ADR-0157). 다른 시크릿은 지우지 않아요(`redact`는 이름만 정했어요). 소스 탐색의 샘플은 필드 이름이 `password`, `passwd`, `secret`, `token`, `api_key`, `apikey`, `authorization`, `credential`을 포함하면(대소문자 무시) 값을 마스킹하고 마스킹했다고 적어요. `key` 한 단어로는 마스킹하지 않아요. 마스킹한 샘플로 정의 미리 보기를 하면 마스킹한 값이 그대로 쓰여요.
- PostgreSQL이 아닌 DB는 없어요. 드라이버는 저장소가 이미 쓰는 것 하나예요.
- `edit_definitions`와 `inspect_sources`를 가진 주체는 저장된 소스의 시크릿으로, 허용된 호스트의 아무 경로에나 `GET`을 보낼 수 있어요(데이터셋을 정의하는 일이 곧 그 일이에요). `post_reads`를 켜거나 `POST` 요청을 바꾸는 저장과 `connection.auth`의 변경은 `run_sources`가 필요해요([정의의 쓰기, 시크릿, 경로, 화면](source-editing.md) 1.3).
- 미결: 문서의 `version`과 정의 저장소의 `schema_version`의 관계(8a 단계의 결정 기록). 인증과 페이지네이션의 종류별 필드 이름은 ADR-0090이 정했어요.

## 13. 관련 결정과 요구사항
[ADR-0231](adr/0231-kafka-source-the-server-reads-topics-with-a-consumer-group-and-hands-messages-to-the-stream-buffer.md)(Kafka 소스, 2.9), [ADR-0107](adr/0107-receiving-webhooks-entrance-receive-only-keys-and-limits.md)(받는 웹훅, 2.6), [ADR-0058](adr/0058-sources-from-db-and-api-worker-ingestion-and-editing-screens.md), [ADR-0008](adr/0008-ingestion.md), [ADR-0064](adr/0064-security-basics-report-channel-pinned-actions-and-database-tls.md), [ADR-0093](adr/0093-postgres-source-adapter-keyset-pages-and-driver-containment.md), [ADR-0157](adr/0157-postgres-source-takes-the-values-of-its-secret-out-like-http.md), [ADR-0111](adr/0111-http-source-child-datasets-values-of-a-parent-in-the-request.md). 요구사항: REQ-110, REQ-111, REQ-174(예정, 문장을 이 설계에 맞춰 두었어요), REQ-401, REQ-411, REQ-412, REQ-419, REQ-441, REQ-484, REQ-486부터 REQ-491까지, REQ-655, REQ-670, REQ-671, REQ-746, REQ-910부터 REQ-919까지. 앞 문서: [수집 설계](ingestion.md), [파이프라인 설계](pipeline.md).
