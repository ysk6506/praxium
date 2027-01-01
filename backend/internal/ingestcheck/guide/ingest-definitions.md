---
title: 수집 정의 형식 — 내 엑셀과 CSV를 소스 정의와 매핑 정의로 설명하는 법
kind: guide
status: active
follows:
  - docs/design-docs/ingestion.md
covers:
  - backend/internal/ingest/definition.go
  - backend/internal/ingest/deferror.go
  - backend/internal/ingest/errcodes.go
  - backend/internal/ingest/mapping.go
  - backend/internal/ingest/sheetopts.go
  - backend/internal/ingest/refine.go
  - backend/internal/ingest/report.go
  - backend/internal/ingest/workbook.go
  - backend/cmd/praxium/ingestout.go
---
# 수집 정의 형식

내 파일(CSV, JSON Lines)로 PostgreSQL에 KG를 만들려면 JSON 파일 두 개를 쓴다. 엑셀은 1차 클로즈드 베타에서 수집하지 않는다. 시트를 "CSV UTF-8"로 저장해 CSV로 읽는다(`ingest inspect`는 워크북도 보여 준다). 이 문서는 두 파일의 모든 필드, 실행 결과로 나오는 문제 코드, 처음부터 끝까지 따라 하는 예를 적는다. 적힌 내용은 이 버전의 실행 파일로 직접 돌려 확인했다. 설계의 이유는 [현실 데이터 수집 설계](../design-docs/ingestion.md)에 있다.

## 1. 전체 흐름

파일은 **소스 정의**(`source.json`)가 읽는 방법을 정하고, **매핑 정의**(`mapping.json`)가 읽은 행으로 만들 객체와 링크를 정한다. 소스 정의는 파일마다 데이터셋(행과 컬럼으로 본 표)을 선언한다. 매핑 정의는 데이터셋을 정제하고(`refinements`), 데이터셋마다 객체 타입 하나에 연결하고(`feeds`), 객체 사이의 링크를 만든다(`links`). 마지막에 `praxium ingest run`이 두 정의와 파일을 받아 KG를 만든다. 파일은 읽기만 한다. 예제는 `praxium ingest init -out ex`가 쓴다. 이 문서의 사본(`ingest-definitions.md`)도 같은 폴더에 쓴다. 아래 명령의 `db.dsn`은 PostgreSQL 18 이상의 데이터베이스의 연결 문자열 한 줄을 담은 파일이다(예: `host=127.0.0.1 dbname=praxium user=praxium`. 비밀번호는 `~/.pgpass`에 둔다). 결과(KG `main`)와 다음 실행이 이어 갈 수집 상태가 그 데이터베이스에 남는다. 조직 속성이 들어 있는 정의(`-data-dir`)로도 수집한다([조직 속성](org-model.md)).

```
praxium ingest inspect -input 파일          # 파일에 무엇이 있는지 본다(쓰기 전)
praxium ingest inspect -input 파일 -emit-source   # 소스 정의 초안을 표준 출력으로 낸다(2.6)
praxium ingest run -store-dsn-file db.dsn -source source.json -mapping mapping.json -input 데이터셋=파일 ...
praxium local -store-dsn-file db.dsn        # 결과를 웹 UI와 API로 본다
```

정의 파일에 모르는 필드를 쓰면 `unknown field "…"`로 거절한다(철자 오류를 조용히 넘기지 않는다). 거절할 때 그 위치에서 허용되는 필드를 함께 알려 준다. 값의 종류가 틀려도(`"ignore_undeclared_columns": "yes"`) 거절하며, 필드 경로와 받아야 하는 값의 종류, 줄 번호를 말한다(`the field "datasets[0].ignore_undeclared_columns" must be true or false (no quotes), but the value given is text (line 5)`). 대괄호 안의 수는 목록의 몇 번째인지이고 첫째가 0이다.

**id의 규칙과 `version`.** 소스, 데이터셋, 매핑, 정제, 피드, 링크 정의의 `id`는 모두 같은 규칙을 따른다. 영문 소문자로 시작하고, 영문 소문자, 숫자, `_`, `-`만 쓰며, 64자까지다(`[a-z][a-z0-9_-]{0,63}`). 대문자, 점, 공백, 한글, `/`는 쓸 수 없다. 어긋나면 `source.id.invalid`처럼 `….id_invalid` 계열의 코드로 거절하고 허용하는 글자와 길이를 알려 준다. 비어 있으면 `….id_missing`이다. 두 문서의 맨 위에는 `"version": 1`을 쓴다. 없으면 1로 읽고, 1이 아닌 정수는 `definition.unsupported_version`으로 거절한다(이 버전의 실행 파일은 1만 읽는다). 정수가 아닌 값은 값의 종류가 틀렸다는 오류다. `ingest init`의 예제와 `ingest inspect -emit-source`의 초안에는 `version`이 들어 있다. 규칙에 어긋나는 이전 id를 고치면 수집 상태가 소스 `id`와 데이터셋 `id`를 키로 하므로 이전 상태와 이어지지 않는다(객체가 다시 만들어지고 이전 객체는 아무도 닫지 않는다). 새 폴더에서 다시 시작하는 것이 안전하다.

**정의의 오류는 여럿이면 모두 나온다.** `ingest run`은 소스 정의와 매핑 정의를 검사해 서로 무관한 오류를 한 번에 모두 줄마다 하나씩 출력하고(소스 정의가 먼저), 마지막 줄에 개수를 적는다. 하나이면 개수 줄 없이 그 한 줄만 나온다. 앞의 오류 때문에 생기는 오류는 출력하지 않는다(피드가 읽는 데이터셋이 없으면 그 피드의 컬럼 검사는 건너뛴다). 목록은 100개까지이고 넘으면 몇 개를 뺐는지 알린다. 오류마다 문서 안의 위치(JSON 포인터, 예 `/feeds/0/object_type`), 안정된 코드(예 `mapping.feed.unknown_object_type`), 메시지에 들어간 값, 메시지가 있고, 코드의 목록은 코드(`ingest.ErrorCodes`)에 표로 있다. 출력 줄에는 메시지만 나온다. JSON이 깨졌거나 모르는 필드가 있는 문서는 그 하나만 알리고 그 문서의 나머지 검사는 하지 않는다.

## 2. 소스 정의 (source.json)

### 2.1 최상위

| 필드 | 필수 | 기본값 | 뜻 |
|---|---|---|---|
| `version` | 아니오 | `1` | 문서 형식의 버전. 지금은 1만 읽는다 |
| `id` | 예 | | 소스의 이름. 데이터가 어디서 왔는지 보여 줄 때 쓴다. id의 규칙은 1절 |
| `adapter` | 예 | | `file`, `http`, `postgres`. 이 문서는 파일 소스(`file`)를 다루고 `praxium ingest run`은 파일 소스만 읽는다. 서버가 읽는 소스는 `http`와 `postgres`이고 정의의 모양은 [소스와 어댑터](../design-docs/sources-and-adapters.md) 2절에 있다 |
| `datasets` | 예 | | 데이터셋 목록(1개 이상) |
| `name` | 아니오 | | 사람이 읽는 설명. 동작에 영향이 없다 |
| `collector` | 아니오 | `in_product` | 지금은 값을 검사하지도 쓰지도 않는다 |
| `rank` | 아니오 | `0` | 한 KG에 소스가 여럿일 때 이 소스의 순위. 0 이상의 정수이고 낮을수록 먼저다(음수는 `source.rank.negative`). 같은 속성을 여러 소스가 주면 쓰인다(3.2) |
| `windows` | 아니오 | 없음(언제나) | 서버가 이 소스를 읽어도 되는 시간대 목록. 각 항목은 `from`과 `to`(UTC, `HH:MM`, 끝 시각은 포함하지 않는다. `to`가 `from`보다 이르면 자정을 넘으며 시작한 날의 시간대다)와 선택 `days`(`mon`~`sun`, 없으면 매일). 시간대 밖의 시작은 거절하고 주기적 연결 점검도 건너뛴다. 모양이 틀리면 `source.window.invalid` |
| `limits` | 아니오 | 2.7의 기본값 | 파일의 안전 한도(엑셀의 크기와 시트 한도, CSV와 JSON Lines의 행 수) |
| `webhooks` | 아니오 | | 다른 제품이 부르는 받는 웹훅(`id`, `kind`, `auth`, `allow_ips`, `limits`). 파일 어댑터의 소스는 둘 수 없다(`source.webhook.not_for_adapter`). 모양과 규칙은 [소스와 어댑터](../design-docs/sources-and-adapters.md) 2.6 |
| `schedule` | 아니오 | | 서버가 이 소스를 주기로 실행하는 설정(`every`: `15m`, `6h`처럼 1분 이상 31일 이하, `apply`: `auto` 또는 `after_review`). 서버가 읽는 소스(`http`, `postgres`)에만 쓰고 `ingest run`은 읽지 않는다. 스케줄이 시작한 실행을 안전장치가 멈추면 취소하지 않고 확인을 기다리며, 실행 화면에서 ‘적용’이나 ‘버리기’를 누른다. 스케줄이 시작한 실행이 3번 연속 취소나 실패로 끝나면 스케줄이 멈춘다 |

### 2.2 데이터셋

| 필드 | 필수 | 기본값 | 허용 값과 뜻 |
|---|---|---|---|
| `id` | 예 | | 데이터셋 이름. id의 규칙을 따르고 소스 안에서 겹치면 안 된다. `-input <id>=<파일>`이 쓴다 |
| `parser` | 예 | | `csv`, `json_lines`, `xlsx`, `lines`(줄마다 같은 모양인 텍스트 파일. 2.4) |
| `natural_key` | 예 | | 행을 구분하는 컬럼 이름의 목록(비어 있으면 안 된다). 이 컬럼들의 값(앞뒤 공백 제거)이 이어져 행의 이름이 된다 |
| `columns` | 예 | | 컬럼 선언(2.3). 1개 이상, 이름이 겹치면 안 된다 |
| `sheet` | 아니오 | 첫 시트 | 엑셀의 읽기 옵션(2.5). `xlsx`가 아닌 파서에 쓰면 거절한다 |
| `deletion` | 아니오 | `absent_in_full` | `absent_in_full`: 파일에서 계속 사라진 행은 원본 레코드에서 닫는다(6절). `none`: 사라져도 닫지 않는다 |
| `name` | 아니오 | | 설명. 동작에 영향이 없다 |
| `delimiter` | 아니오 | 쉼표 | CSV의 구분자. 쉼표(`comma`), 탭(`tab`), 세미콜론(`semicolon`), 세로선(`pipe`)만 되고, 이름 대신 글자(`,` `\t` `;` `\|`)도 된다. `csv`가 아닌 파서에 쓰면 거절한다 |
| `line_template` | `lines`일 때 | | 한 줄의 모양. 글자 그대로의 글에 값 자리 `{이름}`, `{이름:word}`, `{이름:number}`를 둔다(2.4). `lines`가 아닌 파서에 쓰면 거절한다 |
| `ignore_undeclared_columns` | 아니오 | `false` | `true`면 선언하지 않은 컬럼을 무시하고 `undeclared_column`을 보고하지 않는다 |
| `ignore_rows_without_key` | 아니오 | `false` | `true`면 자연 키 컬럼이 모두 빈 행(표 아래의 소계·합계 줄)을 문제로 알리지 않고 건너뛴다. 건너뛴 행 수는 데이터셋 줄의 `skipped`에 나오고(이전 버전의 `skipped_no_key`) 레코드에 들어가지 않는다. 키 컬럼 일부만 빈 행은 계속 `unreadable_line`이다 |
| `kind` | 아니오 | `raw` | 지금은 이 값만 된다. 다른 값은 거절한다 |
| `receive_mode` | 아니오 | `snapshot` | `snapshot`(매번 전부 읽는다) 또는 `incremental`(HTTP와 PostgreSQL 소스. 마지막 실행 뒤에 바뀐 행만 읽는다). `incremental`이면 `incremental` 블록이 있어야 한다(아래) |
| `incremental` | `incremental`일 때 | | `cursor`(바뀔 때 커지는 컬럼. 필수), `kind`(`time` 기본, 또는 `number`), `param`(HTTP 소스가 커서를 실어 보내는 매개변수), `in`(`query` 기본, POST 요청이면 `body`), `overlap`(시간 커서에서 그만큼 앞에서 읽는다. 늦게 보이는 행을 위한 값), `full_every`(마지막 전체 읽기가 이보다 오래되면 전체를 다시 읽는다. 기본 168시간) |

커서 뒤만 읽은 실행은 사라진 행을 알 수 없어서 원본 레코드를 닫지 않는다. 사라진 행은 전체 읽기가 찾는다. 전체 읽기는 `full_every`마다 저절로 하고, 시작할 때 `read: "full"`을 주면 바로 한다. 실행 보고의 데이터셋 줄(`read`)이 이번에 전체(`full`)를 읽었는지 커서 뒤(`since`)를 읽었는지 말해 준다. 취소되거나 실패한 실행은 커서를 올리지 않는다.

자연 키가 비어 있는 행은 읽을 수 없는 줄(`unreadable_line`, `missing_natural_key`)이다. 키 컬럼이 모두 빈 행이 소계·합계 줄이면 `ignore_rows_without_key`를 쓴다(그런 행의 첫 문제 줄이 옵션 이름을 알려 준다). 자연 키가 같은 행이 둘이면 나중 행을 쓰고 앞의 행은 `duplicate_key` 문제로 남는다.

### 2.3 컬럼 선언

| 필드 | 필수 | 기본값 | 뜻 |
|---|---|---|---|
| `name` | 예 | | 매핑 정의가 쓰는 이름. 파일의 머리글과 같지 않아도 된다 |
| `paths` | 아니오 | `[name]` | 파일에서 이 컬럼을 찾는 이름의 목록. 앞에서부터 처음 있는 것을 쓴다. 머리글 이름이 바뀐 파일도 이전 이름을 뒤에 두면 읽는다 |
| `value` | 아니오 | | 모든 행에서 같은 값(상수)이다. 응답에 없는 고정 값(예: 행이 어느 업체에서 왔는지 적는 `{"name": "vendor", "value": "acme"}`)에 쓴다. `paths`와 함께 쓸 수 없고, 서버가 읽는 소스(`http`, `postgres`)의 컬럼에만 쓸 수 있다. 매핑에서는 다른 컬럼처럼 쓴다 |
| `optional` | 아니오 | `false` | `true`면 파일에 없어도 된다(값은 빈 칸). 아니면 없을 때 데이터셋 전체를 쓰지 않는다(`shape_changed`). 메시지에 실제로 읽은 머리글 컬럼이 나온다 |
| `sensitivity` | 아니오 | `open` | 컬럼 값의 민감 등급. `open`, `restricted`, `confidential` 가운데 하나다. 정제가 새로 만든 컬럼은 읽은 컬럼 가운데 가장 높은 등급을 갖고, 이름이 바뀌어도 등급이 따라간다. 이 컬럼을 읽는 속성의 등급이 컬럼보다 낮으면 매핑을 거절한다(`mapping.attribute.sensitivity_below_column`). 낮추려면 매핑의 그 속성에 `lower_sensitivity`로 이유를 적고, 그 정의 변경은 admin만 승인한다 |
| `note` | 아니오 | | 정의를 읽는 사람을 위한 메모. 동작에 영향이 없다 |

선언하지 않은 컬럼이 파일 머리글에 있으면 `undeclared_column` 문제로 센다. 이 문제는 줄로 보이지 않고 수만 나온다("N undeclared_column problems are counted and not listed" 줄이 `ignore_undeclared_columns` 옵션을 알려 준다. 이전 버전은 "N more undeclared_column problems are not listed (M in all)"였다). 쓰지 않을 컬럼도 선언해 두면 문제가 나오지 않는다. 컬럼이 많은 대장에서 일부만 쓸 때는 데이터셋에 `ignore_undeclared_columns: true`를 쓴다. 선언한 컬럼이 파일에서 사라진 것은 이 옵션과 상관없이 `shape_changed`로 계속 보고한다.

### 2.3-1 HTTP 소스에서 값을 다듬기 (ADR-0239)
HTTP나 PostgreSQL 데이터셋의 컬럼은 읽은 글자를 `transform`으로 다듬을 수 있어요. 인자가 없는 연산은 이름만 쓰고, 있는 연산은 객체로 써요. 세 개까지 차례로 적용해요.

```json
{"name": "id", "paths": ["[\"@odata.id\"]"], "transform": ["last_segment", "lower"]}
{"name": "state", "paths": ["status"], "transform": [{"op": "map", "table": {"1": "up", "2": "down"}, "default": "unknown"}]}
```

연산은 `trim`, `lower`, `upper`, `last_segment`, `prefix`(`text`), `suffix`(`text`), `match`(`pattern`, 첫 묶음), `map`(`table`, 선택으로 `default`), `epoch_seconds`, `epoch_millis`예요. 결과가 없으면 그 컬럼은 값이 없어요(키 컬럼이면 그 줄은 읽을 수 없는 줄이 돼요). 폼 본문을 받는 API는 `request.format: "form"`을 쓰고, 값에 목록을 쓰면 같은 이름이 되풀이돼요. 글자 배열을 행으로 펼칠 때는 컬럼 경로 `.`로 원소 자신을 읽어요.

### 2.3-2 HTTP 소스에서 링크를 따라 여러 단계 읽기 (ADR-0239)
서버 관리 API처럼 컬렉션에서 링크를 따라 자원으로, 그 자원의 하위 컬렉션으로 내려가야 하는 응답은 소스의 `reads[]`에 단계(`steps`)의 줄(다섯 단계까지)로 쓰고, 데이터셋이 `read`와 `step`으로 그중 한 단계의 레코드를 읽는다. 첫 단계가 아닌 단계는 앞 단계의 레코드마다 한 번씩 읽고, 앞 단계의 값은 `from.values`(이름에서 경로)로 받아 `{from.이름}`으로 쓴다. `follow`는 그 값 하나를 주소로 쓴다.

```json
{"reads": [{"id": "rd_storage", "steps": [
  {"id": "systems", "request": {"path": "/Systems"}, "items": "Members"},
  {"id": "system", "from": {"values": {"href": "[\"@odata.id\"]"}}, "request": {"follow": "{from.href}"}},
  {"id": "storage", "from": {"values": {"href": "Storage[\"@odata.id\"]"}}, "request": {"follow": "{from.href}"}, "items": "Members"}]}],
 "datasets": [{"id": "ds_system", "read": "rd_storage", "step": "system", "natural_key": ["id"],
   "columns": [{"name": "id", "paths": ["Id"]}]}]}
```

- 링크는 같은 서버(호스트와 포트)의 것만 읽는다. 기본은 `base_url`의 경로 아래이고, `connection.follow_scope: origin`이면 그 서버 전체이다. 다른 서버의 링크는 어떤 설정으로도 읽지 않는다.
- `from.values`의 경로 끝에 `[*]`를 하나 쓰면 배열의 원소마다 값이 하나씩 나온다(레코드마다 1000개까지). 경로 앞의 `^.`는 앞 단계의 요청이 받은 값, `^.^.`는 그 앞 단계의 값이다. 컬럼의 경로는 `^.`(한 단계)만 읽는다.
- 단계의 값이 한도를 넘으면 읽기는 `source.step_values_limit`로 끝난다. 앞 단계에서 읽지 못한 값이 5%를 넘고 3개를 넘으면 불완전한 수집이다. `on_not_found: skip`이면 404인 값은 건너뛴다.
- 같은 `read`를 읽는 데이터셋이 여럿이어도 같은 요청은 한 번만 보낸다.

**링크에서 id만 뽑아 다음 요청에 넣기 (`from.transform`, ADR-0251).** 값이 `/Systems/S1/` 같은 링크인데 다음 요청의 경로나 질의나 본문에는 `S1`만 넣어야 하면, `from`에 `transform`을 써요. `values`의 이름마다 컬럼의 `transform`과 같은 연산 목록(세 개까지, 2.3-1)을 적어요. 변환한 결과는 글자예요(JSON 본문에도 글자로 들어가요). 변환이 값을 못 만들면 그 값은 보내지 않고 "읽지 못한 값"으로 세요.

```json
{"id": "drive", "from": {"values": {"drive": "Drives[*][\"@odata.id\"]"}, "transform": {"drive": ["last_segment"]}},
 "request": {"method": "POST", "path": "/Drives:query", "body": {"drive": "{from.drive}"}}, "items": "items"}
```

- 경로에 넣는 값은 슬래시나 역슬래시를 가질 수 없어요(경로의 한 마디여야 해서요). 링크를 그대로 경로에 넣으면 값을 보내지 않고, 그 데이터셋은 불완전한 수집이 돼요. 실행 결과(REST의 실행과 목록과 시험 수집, 명령줄의 글과 `-json`, 웹의 실행 화면)의 경고(`warnings`)에 데이터셋 이름과 함께 `values_not_sent`가 붙고, 보내지 못한 값이 몇 개인지와 이유가 적혀요. 이유는 "슬래시가 든 값이다"와 `last_segment`를 쓰라는 안내(인코딩된 구분자라면 `last_segment`나 `match`로 필요한 부분만 뽑거나 인코딩하지 않은 값을 받으라는 안내)예요. 값 자체는 어디에도 적지 않아요. 이유의 글은 소스를 살펴볼 수 있는 역할만 읽어요. 다른 역할은 경고와 개수만 봐요. 실행 보고서의 데이터셋 줄(`report.datasets[].not_sent`)에도 이유별 개수가 있어요. 링크 전체를 주소로 쓰려면 `follow`를 써요.
- 단계의 요청은 `POST`일 수 있고 본문은 JSON이거나 폼(`format: "form"`)이에요. 본문에서 `{from.이름}`은 값 전체일 때만 쓰고, 값에 다른 글자를 붙일 수 없어요. POST는 단계를 가진 데이터셋이나 소스의 `read`가 `post_reads: true`를 가져야 해요(없으면 `source.request.post_not_declared`, 오류 위치는 그 단계예요).
- 선언을 고칠 때: 컬럼의 `transform`, 데이터셋이 읽는 단계의 `items`, 그리고 컬럼이 `^.`로 값을 읽거나 `from.transform`이 있을 때의 `from.values`와 `from.transform`은 보관한 레코드의 칸을 정해요. 이 가운데 하나라도 바뀌면 그 데이터셋은 다음 실행에서 증분이어도 전체를 읽어요(ADR-0237, ADR-0251). 요청의 경로나 이름이나 메모를 고치는 것은 전체 읽기를 일으키지 않아요.
- 단계는 다섯까지이고 마지막 단계도 POST일 수 있어요. 깊이 5의 읽기가 서버와 트라이얼에서 끝까지 도는지 시험이 지켜요.

### 2.4 파일 종류별 읽는 규칙

- **CSV**: UTF-8만 읽고, 구분자는 `delimiter`로 정한다(기본 쉼표). 앞의 BOM은 있어도 된다. 첫 줄이 머리글이다. 머리글 이름은 글자 그대로(대소문자, 공백 포함) 맞아야 한다. 빈 줄은 건너뛴다. 필드 수가 머리글과 다른 줄은 `wrong_field_count`, 따옴표가 깨진 줄은 `malformed_csv`로 읽을 수 없는 줄이 된다.
- **JSON Lines**: 한 줄에 JSON 객체 하나. 빈 줄은 건너뛰고, 객체가 아니거나 한 줄에 둘 이상이면 `invalid_json`이다. `paths`는 점으로 이은 경로이고(`hardware.serial`) 숫자는 배열의 위치다(`tags.0`). 값은 비어 있지 않은 문자열, 숫자, 불리언만 된다. `null`, 객체, 배열, 빈 문자열은 값이 없는 것으로 본다. 이름에 점이 들어 있는 키는 경로 안에서 따옴표로 적는다(정의 파일 안에서는 `"paths": ["labels[\"app.name\"]"]`). 대괄호가 있는 경로는 이 문법으로 읽고, 문법에 맞지 않으면 이전 방식 그대로 점으로 나눠 읽는다. 배열에서 이름이 같은 원소를 골라 읽을 수 있다: `property[?name=summary.guest.ipAddress].value`는 배열 `property`의 원소 가운데 `name`이 `summary.guest.ipAddress`인 하나의 `value`이다. 값은 글자 그대로 맞춘다(`|`나 `.`도 그냥 글자이고, `]`가 들어 있으면 `[?name="a]b"]`처럼 따옴표로 적는다). 맞는 원소가 없으면 값이 없고, 둘 이상이면 어느 것인지 알 수 없으므로 그 줄은 `unreadable_line`(이유 `ambiguous_path`)이다.
- **텍스트 줄(`lines`)**: 로그처럼 표가 아니어도 줄마다 모양이 같은 UTF-8 파일은 `line_template`으로 읽는다. 템플릿은 한 줄의 모양이다: 글자 그대로의 글 사이에 값 자리를 둔다. `{이름}`은 아무 글(짧게 맞춘다), `{이름:word}`는 공백이 없는 글, `{이름:number}`는 부호와 소수점이 있는 수이다. 템플릿의 공백은 공백 문자 한 번 이상에 맞고, `{{`와 `}}`는 글자 `{`와 `}`이다. 자리 이름은 영문자나 `_`로 시작하고 영문자, 숫자, `_`만 쓰며 같은 이름을 두 번 쓸 수 없고 사이에 글이 없는 두 자리는 붙여 쓸 수 없다(어디서 끝나는지 알 수 없다). 컬럼의 `paths`는 자리 이름이고 비우면 컬럼 이름을 자리 이름으로 읽는다. 빈 줄은 건너뛰고, 모양이 맞지 않는 줄은 버리지 않고 읽을 수 없는 줄(`line_not_matching`)로 센다. 예: 템플릿 `{at:word} [{level}] {host:word} {ms:number}ms {msg}`는 `2030-01-02T03:04:05Z [WARN] host-1.example.test 12.5ms disk is almost full`을 시각, 수준, 호스트, 지연, 메시지로 읽는다. 여러 줄에 걸친 모양은 읽지 못한다.
- **엑셀(`.xlsx`)**: 1차 클로즈드 베타의 `ingest run`은 `parser: xlsx` 데이터셋이 있는 소스를 아무것도 읽기 전에 거절한다(`ingest_workbook_not_read`). 시트를 "CSV UTF-8"로 저장해 CSV로 읽는다. 아래와 2.5는 워크북을 다시 수집할 때와 `ingest inspect`가 워크북을 읽는 규칙이다. 머리글 이름은 앞뒤 공백을 없애고 연속한 공백을 하나로 줄여 맞춘다(대소문자는 구분한다). 수식은 파일에 저장된 계산 값을 읽는다. 날짜 칸은 `2026-03-14`, 날짜와 시각 칸은 `2026-03-14T09:30:00Z`, 정수는 `16`(`16.0` 아님), 불리언은 `true`와 `false` 글자로 바뀐다. 숫자 칸을 서식으로 `00123`처럼 보이게 한 경우 값은 `123`으로 읽으므로, 앞자리 0이 필요한 값은 칸을 텍스트로 저장한다.
- **한도**: `ingest run`은 파일을 페이지(1만 행) 단위로 스트리밍해 읽으므로 파일 크기의 한도는 없고, 데이터셋 하나는 5천만 데이터 행까지다(2.7). 넘으면 그 데이터셋은 완전하지 않은 것(`coverage=incomplete`)이고 이유에 한도가 나온다.
- **읽지 못하는 것**: 실행 전에 `-input`의 파일마다 첫 페이지를 읽어 본다. 정의의 컬럼이 머리글에 없으면 그 데이터셋은 이번 실행에서 읽지 않는다고 알리고(`shape_changed`), 읽을 수 없는 파일은 데이터베이스에 접속하기 전에 데이터셋 이름과 이유를 말하고 멈춘다. UTF-8이 아닌 CSV(EUC-KR, UTF-16)는 `ingest inspect`와 `ingest run` 모두 원인과 해결 방법을 말하고 멈춘다. 바이트 순서 표시(BOM)가 없는 UTF-16도 NUL 바이트가 한 바이트 걸러 나타나는 패턴으로 알아보고 UTF-16이라고 말한다(EUC-KR로 추정하지 않는다). 글자를 바꿔 읽지는 않는다(ADR-0046). 구분자가 다른 파일은 `delimiter`를 쓰고, `inspect`에는 `-delimiter`를 준다. 쉼표로 읽었더니 컬럼이 하나뿐이고 탭이나 세미콜론이 반복되면 `inspect`와 `run`이 구분자를 확인하라고 알려 준다. 엑셀에서 "CSV UTF-8"로 저장한다.

### 2.5 엑셀 시트 옵션 (`sheet`)

모두 선택이고, 아무것도 쓰지 않으면 첫 시트의 1행을 머리글로 보고 그 아래를 끝까지 읽는다.

| 필드 | 기본값 | 뜻 |
|---|---|---|
| `name` | | 시트 이름. 없는 이름이면 `shape_changed`로 보고하고 파일에 있는 시트 이름을 알려 준다 |
| `index` | | 시트 번호(1부터). `name`과 함께 쓸 수 없다 |
| `header_row` | `1` | 머리글이 있는 행 |
| `header_rows` | `1` | 머리글의 행 수. 둘 이상이면 위에서 아래로 공백으로 이어 컬럼 이름을 만든다(`속성`과 `이름` → `속성 이름`) |
| `range` | 머리글 아래 끝까지 | 데이터 범위 `A5:F200`. 범위의 컬럼만 읽고, 머리글 행 아래에서 시작해야 한다 |
| `merged_cells` | `first_only` | 병합한 칸의 값을 `first_only`는 첫 칸에만, `fill`은 병합 범위의 모든 칸에 준다 |
| `stop_after_blank_rows` | `0`(끝까지) | 빈 행이 이만큼 이어지면 데이터가 끝난 것으로 보고 그 뒤는 읽지 않는다 |
| `skip_hidden_rows` | `false` | `true`면 숨긴 행을 읽지 않는다. 아니면 읽고, 읽은 수를 결과에 알려 준다(`hidden_rows_read`) |

- 읽는 컬럼이 모두 비어 있는 행은 항상 건너뛴다(빈 행). 숨긴 시트와 숨긴 컬럼도 읽는다. 차트 시트는 읽지 않는다.
- 선언한 컬럼의 칸이 `#N/A` 같은 오류이면 `cell_error`, 계산한 적 없는 수식(프로그램이 만든 파일에 흔하다)이면 `formula_without_value`가 나오고 그 칸은 빈 값이다. 행은 그대로 읽는다. 정제로 걸러지는 행(소계, 합계)의 칸도 문제로 나온다.
- 같은 엑셀 파일의 여러 시트는 데이터셋마다 `-input`으로 같은 파일을 지정한다.
- 머리글 칸을 병합했으면 그 칸의 글이 병합 범위가 끝나는 열까지 모든 컬럼의 이름이다. 아래 행에 값이 없는 열도 이름이 있으므로, 선언하지 않았으면 그만큼 `undeclared_column`이 나온다. 이름은 칸이 가질 수 있는 마지막 열(1,024열)까지만 받는다.
- 같은 번호의 행이 둘인 시트는 읽지 않고(`shape_changed`) 이유를 알려 준다. 엑셀이 저장한 파일에는 없다.

### 2.6 소스 정의 초안 (`inspect -emit-source`)

`praxium ingest inspect -input 파일 -emit-source`는 살펴본 파일에 맞는 소스 정의 초안을 표준 출력에 쓴다(시트, 머리글 행, 컬럼, 추측한 값 종류는 `note`). 자연 키는 추측하지 않고 `FILL IN:`으로 시작하는 플레이스홀더를 둔다. 이대로 `ingest run`을 하면 멈추고, 그 데이터셋에 `-input`으로 준 파일에서 모든 행에 값이 있고 서로 다른 컬럼(초안을 만들 때 표준 오류로 알려 준 후보와 같다)을 먼저 말한 뒤 컬럼 전체를 나열하므로 하나를 골라 바꾼다. CSV에는 `-delimiter`를 줄 수 있다.

### 2.7 한도 (`limits`)

엑셀 파일이 이 한도를 넘으면 실행이 오류로 멈추고 어느 한도인지 알려 준다. 필드 이름과 기본값은 `max_uncompressed_bytes`(268435456), `max_rows_per_sheet`(200000), `max_columns_per_sheet`(1024), `max_cell_chars`(32767), `max_shared_strings`(2000000)이다. 0보다 작으면 거절한다. 이 밖에 `max_stage_bytes`(기본 8589934592, 8 GiB)는 모든 어댑터의 소스에 쓴다. 한 번의 실행이 받는 동안 데이터베이스의 준비 테이블에 넣는 바이트(행의 글자 길이와 행마다 64바이트)의 한도이고, 이 한도를 넘게 하는 페이지는 넣지 않고 실행을 멈춘다. 실행은 `canceled`로 끝나고 준비 테이블은 비워지며 `guard stage_limit stop=true bytes=… limit=…` 줄이 이유를 말한다. `-accept`로는 넘길 수 없고 한도를 올리거나 소스가 주는 양을 줄여야 한다. 이 밖에 소스 정의로 바꿀 수 없는 고정 한도가 있다. 파트 안의 XML 태그, 글, 주석, CDATA 하나는 1 MiB, 중첩은 64단계까지이고, 시트는 4,096개, 관계는 10,000개, 숫자 서식은 4,096개, 셀 스타일은 65,536개, 시트의 열 항목은 16,384개, 병합 범위는 100,000개까지이다. 넘으면 한도 이름을 말하는 오류가 난다. 행 번호나 한 행 안의 열 순서가 어긋난 시트는 어느 행인지 밝히고 오류로 멈춘다.

CSV와 JSON Lines의 `max_rows_per_dataset`(기본 200000)은 이전 `ingest run`의 한도이고, 1차 클로즈드 베타의 `ingest run`(새 흐름, ADR-0139)은 이 값을 쓰지 않는다. 새 흐름은 파일을 페이지 단위로 스트리밍해 읽어 데이터베이스에 넣으므로 메모리가 행 수에 비례해 늘지 않게 설계했고(ADR-0086. 큰 파일의 측정값은 아직 없다), 데이터셋 하나는 기본 5천만 데이터 행(읽은 행과 읽을 수 없는 줄)까지다. `limits.max_dataset_rows`로 바꾸며(20억까지) 올리면 한도를 바꾼 것이라 다음 실행이 정의가 바뀐 것으로 본다. 넘으면 그 데이터셋은 완전하지 않은 것(`coverage=incomplete`)이고, 이전 실행의 데이터는 그대로 두며 사라진 행으로 세지도 않는다. 이전 `ingest run`이 메모리에서 읽을 때 잰 표(ADR-0052. 컬럼 10개의 CSV에서 행 5만 개에 586MB, 20만 개에 2,637MB)는 새 흐름에 맞지 않는다.

### 2.8 입력 폴더, `-credential`, 샘플 소스

- **서버의 입력 폴더(`-source-inbox`).** 서버가 읽는 파일 소스는 정의에 경로가 아니라 파일 이름만 적는다: `connection.files`에 `{"데이터셋 id": "파일 이름"}`을 둔다. 이름에는 `/`, `\`, `..`, 제어 문자가 없어야 하고(`source.connection.file_name`) 이 소스의 데이터셋을 가리켜야 한다(`source.connection.file_dataset`). 서버는 `api serve -source-ingestion -source-inbox <폴더>`로 받은 폴더 안에서만 열고(폴더 밖으로 가는 링크는 따르지 않고 보통 파일만 연다), 읽는 동안 파일이 바뀌면 불완전한 수집으로 센다. 이 폴더는 데이터 폴더와 마스터 키 폴더와 겹치면 안 되고 시작할 때 위치를 로그에 남긴다. `ingest run`도 같은 이름 규칙을 쓰고 `-input`을 주면 `-input`이 우선한다.
- **`-credential`.** `ingest run`으로 서버가 읽는 소스(`http`, `postgres`)를 돌릴 때는 시크릿 저장소가 없으므로 `-credential <시크릿 id>.<필드>=<파일>`로 값을 준다(`token`, `username`, `password`. 여러 번 쓸 수 있다). 값은 파일에서만 받고(명령줄에 값을 쓰면 거절한다), 소스가 이름 짓지 않은 시크릿이나 모르는 필드는 읽기 전에 거절하며, 값은 그 실행에서만 쓰고 어떤 출력에도 나오지 않는다.
- **샘플 소스.** `praxium sample-source`는 연결해 볼 곳이 없을 때 쓰는 지어낸 소스를 낸다. `serve`는 읽기만 되는 HTTP API(루프백 주소. 토큰 발급, 페이지 번호와 전체 개수, 본문의 다음 주소), `sql`은 같은 데이터를 PostgreSQL에 넣는 문장(읽기만 되는 역할을 만드는 문장 포함. 비밀번호는 쓰지 않는다), `definitions http-source|postgres-source|mapping`은 그 소스를 읽는 소스 정의와 매핑 정의의 예시이다. API의 비밀은 `-secret-file`에 무작위로 만들어 두고 출력하지 않는다.

## 3. 매핑 정의 (mapping.json)

최상위는 `version`(선택, 기본 1), `id`(선택, 매핑의 이름. 있으면 id의 규칙을 따른다), `refinements`(선택), `feeds`(필수, 1개 이상), `links`(선택)이다.

### 3.1 정제 (`refinements`)

정제는 데이터셋의 행을 다듬어 새 이름을 붙인다. 연산이 컬럼을 만들거나 바꾸면 그 정제의 컬럼도 따라 바뀐다. 피드와 다음 정제가 정제의 `id`를 데이터셋처럼 쓴다.

| 필드 | 뜻 |
|---|---|
| `id` | 정제의 이름. id의 규칙을 따르고, 비어 있거나 다른 데이터셋·정제와 겹치면 안 된다 |
| `input` | 입력. 데이터셋이나 앞에 나온 정제의 `id` |
| `ops` | 연산의 목록. 적은 순서대로 하나씩 적용한다 |

연산은 모두 `op`(연산 이름)를 가지고, 대부분 `column`(입력에 있는 컬럼)을 가진다. 연산은 열네 가지이다. 아래 표의 아홉 가지는 한 행을 보고 한 행을 낸다. 나머지 다섯 가지(행으로 펼치기, 컬럼으로 모으기, 조인, 유니언, 중복 행 제거)는 행의 개수를 바꾸거나 입력이 둘 이상이라서 따로 있다(아래).

| `op` | 추가 필드 | 하는 일 |
|---|---|---|
| `filter` | `not_empty`, `in`, `not_in` 중 하나 이상 | 조건을 모두 통과한 행만 남긴다. `in`은 목록 안의 값, `not_in`은 목록 밖의 값이다(칸과 목록의 값은 앞뒤 공백을 없애고 비교하며, 대소문자와 가운데 공백은 그대로 비교한다). `not_empty`는 비었거나 공백뿐인 칸을 거른다 |
| `fill_empty` | `value`(비어 있으면 안 된다) | 비었거나 공백뿐인 칸에 `value`를 넣는다 |
| `replace` | `function`: `trim`, `lower`, `upper`, `map` | `trim`은 앞뒤 공백, `lower`와 `upper`는 대소문자. `map`은 `map` 필드(`{"운영": "on"}`)의 왼쪽 값을 오른쪽 값으로 바꾸고 목록에 없는 값은 그대로 둔다 |
| `split_column` | `separator`, `into`(컬럼 이름 둘 이상) | 칸을 `separator`에서 잘라 `into`의 새 컬럼에 차례로 넣는다. 마지막 컬럼이 나머지를 모두 받는다. 조각이 모자라면 그 컬럼은 비고, 조각의 앞뒤 공백은 없앤다 |
| `select_rename` | `columns`(남길 컬럼. 없으면 모두), `rename`(`{"이전 이름": "새 이름"}`). `column`은 쓰지 않는다 | 컬럼을 고르고 이름을 바꾼다. 남기지 않은 컬럼은 뒤의 연산과 피드가 읽지 못한다 |
| `cast` | `to`: `integer`, `number`, `boolean`, `time`, `ipv4_address`, `mac_address`, `serial_number`, `fqdn` | 칸을 그 값 종류의 깔끔한 글자로 고쳐 쓴다(`12.0`은 `12`, `Yes`는 `true`, `2031-03-14 09:30:00`은 UTC 시각). 그 종류가 아닌 칸은 그대로 두므로 그 칸을 읽는 속성이 틀린 칸으로 알린다 |
| `regex_extract` | `pattern`(그룹 `( )`가 하나 이상), `into`(그룹마다 컬럼 하나) | 정규식에 맞는 부분의 그룹을 `into`의 새 컬럼에 넣는다. 맞지 않으면 모두 빈 칸이다. 정규식은 RE2이다 |
| `concat` | `columns`(둘 이상), `separator`(선택), `into`(컬럼 하나) | 컬럼의 값(앞뒤 공백 제거)을 `separator`로 이어 새 컬럼에 넣는다. 하나라도 비면 이은 값도 빈 칸이다 |
| `lookup_replace` | `table`(`{"키": "값"}`), `default`(선택), `into`(선택, 컬럼 하나) | 칸을 `table`에서 찾아 바꾼다. `into`가 있으면 새 컬럼에 넣고(못 찾으면 `default`, 없으면 빈 칸), 없으면 그 칸을 바꾼다(못 찾으면 `default`, 없으면 그대로). 빈 칸은 그대로 둔다 |

새로 만드는 컬럼(`into`)의 이름은 입력에 이미 있는 컬럼과 겹치면 안 된다(`mapping.refinement.op.column_exists`). 연산이 읽지 않는 필드를 적으면 거절한다(`mapping.refinement.op.invalid_argument`).

**행의 개수를 바꾸는 연산.** 이 다섯 연산은 정제의 **첫 연산**이어야 하고, 그 뒤에 다른 연산을 이어 적을 수 있다. 수집은 이 연산을 하는 정제마다 **파생 데이터셋**(`<정제 id>-d`)을 하나 만든다. 파생 데이터셋은 소스의 데이터셋과 똑같이 비교하고, 식별하고, 계산한다. 입력 행이 바뀌면 파생 행도 그에 맞게 새로 생기거나 바뀌거나 사라지고, 사라진 행은 다른 데이터셋의 행처럼 정해진 횟수와 기간을 기다린 뒤에 닫힌다(6절). 정제의 `id`로 피드가 읽는 것은 그대로이다. 파생 행의 키는 입력 행의 키로 정해져서 같은 입력은 언제나 같은 키를 낸다. 행을 읽은 순서와 쪽 크기는 결과를 바꾸지 않는다.

| `op` | 추가 필드 | 하는 일 |
|---|---|---|
| `expand_rows` | `column`, `separator`, `into`(선택, 컬럼 하나) | 칸을 `separator`에서 잘라 값마다 한 행을 만든다(값의 앞뒤 공백은 없애고, 빈 값과 같은 값은 한 번만). 키는 `원래 키`와 값을 이은 것이다. `into`가 있으면 새 컬럼에, 없으면 그 칸에 값을 둔다. 값이 하나도 없는 행은 행을 만들지 않는다 |
| `pivot` | `group_by`(컬럼 목록), `pivot_column`, `value_column`, `pivot_values`(값 목록), `into`(선택, `pivot_values`와 같은 수) | `group_by`가 같은 행을 한 행으로 모으고, `pivot_column`의 값이 `pivot_values`에 있으면 `value_column`의 값을 그 값의 컬럼(`into`가 있으면 그 이름, 없으면 값 그대로)에 둔다. `pivot_values`에 없는 값은 쓰지 않고 읽을 수 없는 줄로 알린다(100개까지 하나씩, 나머지는 센다). 같은 그룹에 같은 값이 둘이면 키가 나중인 행을 쓴다. 키는 `group_by` 값을 이은 것이다 |
| `join` | `with`(다른 입력), `on`(`{"left": 컬럼, "right": 컬럼}`의 목록), `kind`(`inner`가 기본, `left`), `columns`(오른쪽에서 가져올 컬럼. 없으면 모두), `rename` | `on`의 컬럼 값이 같은 행끼리 이어 오른쪽의 컬럼을 왼쪽 행 뒤에 붙인다. `inner`는 짝이 없는 행을 버리고, `left`는 왼쪽 행을 남기고 오른쪽 칸을 비운다. 키는 왼쪽 키와 오른쪽 키를 이은 것이다 |
| `union` | `inputs`(이어 붙일 입력들) | 정제의 입력 뒤에 `inputs`의 행을 이어 붙인다. 컬럼의 이름이 같아야 한다(순서는 달라도 된다). 키는 입력 번호와 원래 키를 이은 것이다 |
| `dedupe` | `columns`(같은 행을 가르는 컬럼), `order_by`(선택), `keep`(`last`가 기본, `first`) | `columns` 값이 같은 행 가운데 `order_by`가 가장 큰 행(`first`이면 가장 작은 행) 하나를 남긴다. 숫자는 값으로, 시각은 시점으로, 그 밖은 글자로 견준다. 같으면 키가 나중인 행이다. 키는 `columns` 값을 이은 것이다 |

- 입력이 둘 이상인 연산(`join`, `union`)의 입력은 모두 이 소스의 데이터셋이나 앞의 정제여야 한다. 입력이 마지막 변경 뒤의 행만 읽는 데이터셋(`receive_mode: incremental`)에서 오면 정의를 거절한다. 어떤 입력이 한 실행에서 끝까지 읽히지 않았으면(`coverage`가 `incomplete`) 그 실행의 파생 데이터셋도 완전하지 않은 것으로 남아 사라진 행으로 세지 않는다.
- 같은 키의 행이 너무 많아 한 번에 담을 수 없으면(`limits`의 한도가 아니라 한 키에 10만 행, 기본값) 그 파생 데이터셋은 완전하지 않은 것으로 끝난다. 메모리는 입력의 행 수가 아니라 한 키의 행 수에 따라 커진다. 중간 파일은 `limits.max_stage_bytes`에 센다.
- 행이 어디로 갔는지는 실행 결과의 `derive`가 입력마다 센다: 들어온 행(`in`)은 행을 만든 행(`through`)과 만들지 못한 행(`dropped`, 이유별)의 합이다.
- 이벤트로 받는 소스(스트림)의 실행은 입력 전체를 보지 못하므로 파생 데이터셋을 만들지 않는다. 전체를 읽는 실행이 만든다.

걸러진 행은 결과의 `filtered`로 센다. 걸러진 행은 객체도 링크도 만들지 않고 값도 쓰지 않는다. 전에 객체를 만든 행이 이번에 걸러지면, 그 행만으로 있던 객체는 이번 실행에서 바로 닫힌다(그 피드가 `retires_objects`일 때, 링크도 함께). 파일에서 사라진 행과 달리 기다리지 않는다. 사라진 행은 소스가 잠깐 빠뜨린 것일 수 있지만, 걸러진 행은 행이 있는데 규칙이 뺀 것이다. 필터를 잘못 써서 객체가 많이 닫히게 되는 실행은 안전장치(`mass_loss`, 6절)가 적용하기 전에 멈춘다. 필터를 고치고 다시 실행하면 객체가 다시 만들어진다.

### 3.2 피드 (`feeds`)

피드 하나는 데이터셋(또는 정제) 하나를 객체 타입 하나에 연결한다.

| 필드 | 필수 | 기본값 | 뜻 |
|---|---|---|---|
| `id` | 예 | | 피드 이름. id의 규칙을 따르고 겹치면 안 된다 |
| `dataset` | 예 | | 읽을 데이터셋이나 정제의 `id` |
| `object_type` | 예 | | 객체 타입 이름(`Rack`, `PhysicalServer`). 목록은 4.3. 이름이 틀리면 비슷한 이름을 제안하고, 비슷한 것이 없으면 목록을 보는 명령(`praxium types list --all`)을 알려 준다. 링크 타입 이름(`--kind link`)도 같다 |
| `basis` | 예 | | 값의 근거 종류. `configured`(설정, 설정에서 읽음), `observed`(관측, 수집한 순간에 그렇게 보임), `declared`(기재, 사람이나 문서가 적음), `derived`(파생, 규칙이 만듦). 엑셀 대장은 보통 `declared`이다 |
| `attributes` | 예 | | 컬럼을 속성에 연결하는 목록. `attribute`(속성 이름), `column`, 선택 `rank` |
| `identity` | 예 | | 행이 어느 객체인지 알아보는 규칙(4절) |
| `identifiers` | 아니오 | | 객체에 붙일 식별자: `scheme`, `column`(4절) |
| `creates_objects` | 아니오 | `false` | `true`인 피드가 객체를 만든다. `false`인 피드는 다른 피드가 만든 객체에 값만 더한다. 대상 객체가 없는 행은 `value_without_object` |
| `retires_objects` | 아니오 | `false` | `true`면 이 피드가 만든 객체가 원본에서 사라졌을 때 닫는다. `creates_objects`와 함께만 쓴다 |
| `approximate` | 아니오 | `false` | `true`면 값의 근거 등급이 `assumed`(가정)이고 아니면 `fact`(사실)이다 |

- 만드는 피드를 먼저 처리하므로 피드의 순서는 상관없다.
- 빈 칸은 값이 없다는 뜻이다. 그 피드는 그 속성을 갖지 않고, 다른 피드의 값이 있으면 그것이 남는다.
- 같은 속성을 여러 피드가 주면 속성의 `rank`가 낮은 피드의 값이 선택된다(기본 `0`, 음수도 된다). 같으면 소스의 순서(소스 정의의 `rank`가 낮은 소스, 같으면 소스 id가 앞인 소스)를 따르고, 같은 소스 안에서는 더 최근에 들어온 레코드, 그다음은 매핑에서 앞선 피드다. 선택되지 않은 피드의 값이 다르면 `source_conflict`로 알린다. 메시지 끝에 무엇으로 결정됐는지 적는다. 예: 자산 대장 소스(`rank` 1)와 모니터링 소스(`rank` 2)에서 `power_state`만 모니터링을 따르게 하려면 모니터링 매핑의 그 속성에 `"rank": -1`을 적거나, 자산 대장 매핑의 그 속성에 `"rank": 1`을 적는다. 순위가 같은 두 소스가 같은 속성을 같은 속성 `rank`로 주면 `ingest import`가 `warning: the sources …` 줄로 알린다(저장은 한다. 값은 소스 id의 순서로 정해진다).
- 속성 `name`은 객체의 표시 이름이 된다. 값이 없으면 식별 키의 값이 표시 이름이다.
- 값 종류는 문자열, 열거(타입이 허용하는 값 그대로), 정수, 숫자, 불리언(`true`와 `false`만), 시각, 수량만 된다. 시각은 `2026-03-14T09:30:00Z` 형식이고 날짜만 있으면(`2026-03-14`) 그날 0시(UTC)로 본다. 목록과 맵 같은 속성은 매핑을 읽는 단계에서 거절한다.
- **칸 하나가 틀려도 행은 버리지 않는다.** 식별 키의 일부가 아닌 칸의 값이 속성 타입에 맞지 않으면(열거에 없는 상태 등) 객체는 만들고 그 속성만 비운다. 빈 칸과 같게 다루므로 전에 맞던 값이 틀린 값으로 바뀌면 이전 값을 유지하지 않고 비운다. 그 칸은 `invalid_value`(행의 칸 범위 포함)로 알리고 행은 `used`로 센다(`used_with_problem`, `cells_left_out`). 그 객체를 가리키는 링크는 정상으로 만들어진다. 식별 키의 일부(`components`의 속성, `scheme`의 값)가 틀리거나 비면 그 행에서는 객체를 만들 수 없고 `missing_identity`이다(`problem`으로 센다). 필수 속성의 칸이 비었을 때와 틀렸을 때의 처리는 같다. 객체는 만들고 그 속성은 비어 있다.
- 값이 자주 바뀌는 속성(`power_state` 같은 휘발성)은 이력 없이 마지막 값만 남고 결과의 `volatile`로 센다.
- **조직 속성.** 표준에 없는 컬럼은 `praxium model apply`로 타입에 속성을 더하고(안내서 `docs/guides/org-model.md`), `attribute`에 `org.management_department`처럼 `org.`을 붙인 이름을 쓴다. 이름을 바꾼 속성의 이전 이름도 통한다. 폐기된(`deprecated`) 속성에 연결하는 매핑은 거절한다. 조직 속성은 식별 키(`identity`)에 쓸 수 없다. `ingest run -data-dir`은 폴더에 저장된 속성을 읽는다. 서버가 도는 폴더에는 `apply`를 `-data-dir`로 바로 쓰지 않고 서버에 제안으로 보낸다(서버를 지정하고 `-data-dir`을 빼요).
- **기대 조건.** 피드에 `expectations[]`를 붙이면 그 피드가 읽는 행(정제를 거치고 규칙이 걸러내지 않은 행)을 센다. 종류와 `warn`·`fail`은 데이터셋의 기대 조건과 같고(`shape`만 뺀다), 위반은 실행 결과의 `problems`에 `expectation_<종류>`로 올라가며 `fail`이면 그 실행이 계산 전에 멈추고 이유에 피드 id가 붙는다.

### 3.3 링크 (`links`)

링크 정의는 한 피드의 행에서 다른 피드의 행으로 간다. 객체가 된 행끼리만 연결한다.

| 필드 | 필수 | 기본값 | 뜻 |
|---|---|---|---|
| `id` | 예 | | 이름. id의 규칙을 따른다 |
| `link_type` | 예 | | 링크 타입 이름(`MOUNTED_IN`). 두 객체 타입 사이에 허용되는 링크여야 한다(4.3) |
| `from`, `to` | 예 | | `{"feed": "피드 id", "columns": ["컬럼", ...]}`. 양쪽 컬럼 수가 같아야 하고, 컬럼은 그 피드의 데이터셋에 있어야 한다 |
| `condition` | 예 | | `same_key`, `slot_matches`, `in_list`, `in_range`, `same_parent`, `follow_link`(아래) |
| `range`, `via` | 조건에 따라 | | `in_range`의 `range`(`cidr`, `span`), `follow_link`의 `via`(따라갈 링크 정의의 id). 다른 조건에 적으면 거절한다 |
| `key_type` | 아니오 | 공백만 제거한 글자 | 키를 맞추기 전에 값을 정규화하는 값 타입 이름(`praxium catalog value-types`). `serial_number`가 예이다 |
| `basis` | 아니오 | `derived` | 링크의 근거 종류. 근거 등급은 읽은 두 피드 가운데 낮은 쪽이다. 한쪽이라도 `approximate`면 `assumed`, 아니면 `fact`이다 |
| `attributes` | 아니오 | 없음 | 링크 타입의 속성을 채우는 목록. 항목은 `{"attribute": "속성 이름", "column": "컬럼"}` 또는 `{"attribute": "속성 이름", "value": "고정값"}`이다(아래) |

조건마다 `from` 행이 찾는 `to` 행의 키가 다르다.

- `same_key`: `from` 행의 키(컬럼 값들)와 같은 키를 가진 `to` 행.
- `slot_matches`: 양쪽 컬럼은 둘씩이고 앞이 컨테이너(랙), 뒤가 칸 위치이다. 컨테이너는 `same_key`처럼 맞추고 위치는 숫자로 맞춘다(`U42`, `u42`, `042`, `42`는 같다).
- `in_list`: `from`의 컬럼은 하나이고 그 값이 `values`(목록)에 있는 행만 링크를 만든다. 링크는 `to` 컬럼(하나)의 값이 `target`인 행의 객체로 간다(예: 점검 대상 목록에 든 장비를 점검 그룹 객체에 잇는다). `values`와 `target`은 이 조건에만 쓴다.

- `in_range`: `from`의 컬럼은 하나이고 그 값(`key_type`이 `ipv4_address`, `integer`, `number` 가운데 하나)이 속한 범위를 가진 `to` 행의 객체로 간다. 범위는 `range`로 적는다. `cidr`은 `to` 컬럼 하나에 `10.1.2.0/24`처럼 적은 범위(`key_type`은 `ipv4_address`), `span`은 `to` 컬럼 둘(처음 값과 끝 값, 끝 값을 포함한다)이다. 값이 속한 범위가 없으면 `link_target_missing`, 둘 이상이면(범위가 겹침) `link_target_ambiguous`이고, 값이 빈 행은 링크를 만들지 않으며 문제도 아니다. 범위로 읽을 수 없는 `to` 행은 쓰지 않는다.
- `same_parent`: `from`과 `to`의 컬럼 수가 같고 그 값이 같은 두 행을 잇는다(같은 부모를 가진 행끼리). `from`과 `to`가 같은 피드이면 행은 자기 자신과 잇지 않는다. 키 칸이 비면 잇지 않는다.
- `follow_link`: `via`에 같은 `from` 피드에서 떠나는 `same_key` 링크 정의의 id를 적는다. `from` 행은 그 링크로 닿은 행(저쪽 피드의 행)의 `from.columns`의 값을, `to.columns`와 같은 키를 가진 `to` 행에서 찾는다(예: 가상 머신이 속한 호스트 행이 가진 데이터스토어 이름으로 데이터스토어 객체에 잇는다). 링크로 닿은 행이 없으면 링크를 만들지 않는다. 그 행이 둘 이상이거나 칸이 비어도 마찬가지이다.

이 세 조건은 두 행을 함께 보므로 수집이 **쌍의 파생 데이터셋**(`<링크 id>-d`)과 그것을 읽는 값만 더하는 피드(`<링크 id>-f`)와 같은 키 링크로 풀어서 한다. 그래서 링크 문제의 데이터셋은 `<링크 id>-d`로 나오고, 키는 `from` 행의 키(`follow_link`와 `same_parent`는 거기에 상대 행의 키를 이은 것)이다. 이 이름은 다른 데이터셋과 피드, 정제의 id와 겹치면 안 된다.

아래는 같은 키(`same_key`)로 설명한다. `from` 행의 키(컬럼 값들)와 같은 키를 가진 `to` 행의 객체로 링크를 만든다. 키 칸이 비어 있으면 링크를 만들지 않고 문제도 아니다. 같은 키의 행이 없으면 `link_target_missing`, 같은 키가 서로 다른 객체 둘 이상이면 `link_target_ambiguous`이다. 객체 한쪽에 하나만 허용하는 링크(`N:1`, `1:1`)가 둘 생기면 하나만 남기고 나머지를 `cardinality`로 알린다. 남는 것은 그 링크를 만든 행의 소스가 소스의 순서에서 앞인 것(소스 정의의 `rank`가 낮은 것, 같으면 소스 id가 앞인 것)이고, 같은 소스 안에서는 KG에 이미 있던 링크, 없으면 링크 id가 작은 것이다. 수집한 순서는 결과를 바꾸지 않는다. 문제 메시지 끝에 남은 링크와 무엇으로 결정됐는지가 나온다.

**링크의 속성.** 링크 타입이 가진 속성(`position_u`, `face`처럼 `praxium types get MOUNTED_IN --kind link`가 보여 준다)은 `attributes`로 채운다.

```json
"attributes": [ { "attribute": "position_u", "column": "u" }, { "attribute": "face", "value": "front" } ]
```

- `column`은 **`from` 피드의 행**에서 읽는다. 컬럼은 그 피드의 데이터셋에 있어야 한다. 관계 표가 따로 있으면 그 표를 시작 타입의 객체를 만들지 않는 피드(`creates_objects`를 쓰지 않음)로 적고 `from`으로 쓴다.
- 값은 객체의 속성과 같은 규칙으로 읽는다(3.2). 빈 칸은 값 없음이고, 틀린 칸은 그 값만 비우고 링크는 만든다. 틀린 칸은 `invalid_value`로 알리고 `cells_left_out`에 센다.
- 컬럼에서 읽은 값은 링크와 같은 근거 종류와 등급이다. 고정값은 어떤 소스도 말하지 않은 값이므로 근거 등급이 `assumed`(가정)이고 근거 종류는 링크의 것이다. 등급을 직접 적는 필드는 없다. 소스가 값을 본 시각은 적지 않는다.
- 매핑을 읽을 때 거절하는 것: 링크 타입에 없는 속성 이름(폐기된 속성 포함), `column`과 `value`를 둘 다 쓰거나 둘 다 안 씀, 같은 속성을 두 번 적음, `from` 피드의 데이터셋에 없는 컬럼, 파일의 칸이 줄 수 없는 값 종류, 속성에 맞지 않는 고정값.
- 링크 타입의 속성이 링크마다 쓰는 인자(`strength` 같은)를 정하도록 선언되어 있으면(`sets_param`) 그 속성의 값은 두 객체 타입 사이의 바인딩이 허용하는 값만 쓸 수 있다. 칸의 값이 허용 밖이면 그 값만 비우고 링크는 만들며(`invalid_value`, 이유에 허용하는 값이 나온다) 인자는 기본값으로 계산된다. 고정값이 허용 밖이면 매핑을 읽을 때 거절한다(`mapping.link.attribute.param_outside_binding`). 지금의 표준 모델에는 그런 속성이 없다(표준 모델은 1차 클로즈드 베타 동안 고치지 않는다).
- 다시 수집할 때 속성이 빠지면(칸이 비었거나 틀림) 링크의 속성 전체가 바뀌므로 전에 저장된 값도 사라진다. 객체와 같다.
- 같은 링크(링크 타입, 시작, 끝이 같음)를 다시 만들면 한 정의 안에서는 자연 키 순으로 뒤의 행이, 정의 사이에서는 매핑에 뒤에 적힌 정의가 쓰인다. 속성은 합치지 않는다. 속성이 서로 다르면 `link_conflict`로 알린다.
- 한계. (1) 값이 끝(`to`) 쪽 행에 있는 소스는 읽을 수 없다. (2) 같은 두 객체 사이의 같은 타입 링크는 하나이고 속성도 하나다. 판별자(discriminator)를 매핑에서 정하는 방법은 아직 없다. (3) 서로 다른 소스가 같은 링크를 만들면 나중에 실행한 쪽의 것이 된다. (4) 정제의 `fill_empty`로 빈 칸에 값을 채우면 그 값도 컬럼에서 읽은 것이라 링크의 등급(사실)이 된다. 고정값을 사실로 만드는 방법이 열려 있는 셈이다. 가정으로 남기려면 `fill_empty` 대신 `value`를 쓴다.

### 3.4 한 매핑이 여러 소스를 읽기

관리 도구와 모니터링 도구처럼 소스가 둘 이상일 때 매핑 하나로 합칠 수 있다. 다른 소스의 데이터셋은 `<소스 id>.<데이터셋 id>`로 가리킨다. 소스 id에는 점을 쓸 수 없어서 어느 소스인지 틀리지 않는다.

```json
{
  "id": "m_servers_and_racks",
  "feeds": [
    { "id": "f_sv", "dataset": "src_inventory.ds_servers", "object_type": "PhysicalServer", "creates_objects": true, "basis": "observed", "...": "..." },
    { "id": "f_rack", "dataset": "src_assets.ds_racks", "object_type": "Rack", "creates_objects": true, "basis": "declared", "...": "..." }
  ]
}
```

- **어디에 쓰나.** 피드의 `dataset`, 정제의 `input`, 합치기(`join`)의 `with`, 이어붙이기(`union`)의 `inputs`에 쓴다. 점이 없는 이름은 그 매핑이 짝을 이루는 자기 소스의 데이터셋이나 같은 매핑의 정제이다. 읽는 소스가 하나뿐인 매핑은 지금처럼 점 없이 쓴다.
- **실행은 소스마다 한다.** 매핑은 소스마다 조각으로 잘리고, 소스 A의 실행은 A의 원본 레코드만 읽고 A의 일정, 자격 증명, 안전장치를 따른다. 다른 소스의 객체는 키로 찾아서 값만 붙이는 피드(`creates_objects`가 `false`)가 닿는다. 두 소스를 한꺼번에 읽는 실행은 없다.
- **기다림.** 소스 B가 만들 객체를 A의 행이 가리키는데 B의 실행이 KG에 적용된 적이 아직 없으면, 그 행은 문제가 아니라 기다림이다(`waiting`). 시작만 해 본 것은 수집이 아니다. B의 첫 실행이 실패했거나 거절됐으면 B는 아직 수집하지 않은 소스이다. B의 실행이 적용되면 A의 기다림은 그 실행에서 풀리고, 풀리지 않고 남은 행은 그때부터 문제가 된다. 기다림은 실행 결과에 이유와 함께 나온다.

  ```
  waiting value_without_object=2 link_target_missing=2
    note: the waiting rows are not problems: they wait for the sources src_assets, which this KG has not collected yet (no run of them has been applied)
    waiting source=src_assets reason=not_yet_ingested rows=4
  ```

  | 이유(`reason`) | 뜻 | 풀리려면 |
  |---|---|---|
  | `not_yet_ingested` | 막는 것은 없고 아직 적용된 실행이 없다 | 그 소스를 실행한다(일정을 기다리거나 `ingest run`) |
  | `source_disabled` | 소스 정의에 `"disabled": true`이다 | 정의에서 `disabled`를 뺀다 |
  | `source_held` | 운영자가 중단했거나, 계속 실패해서 차단됐다 | 중단을 풀거나 실패의 원인을 고친다 |

  한 행이 소스 둘을 기다리면 둘에 모두 센다(`waiting_for`의 합이 `waiting`보다 클 수 있다). 기다림이 소스 주기의 두 배보다 오래 가면(일정이 없으면 7일) 기다리는 소스의 헬스가 `degraded`가 되고 이유는 `waiting_too_long:<소스 id>`이다. 기다림 때문에 문제 수와 안전장치는 바뀌지 않는다. 같은 타입의 행이 오타로 객체를 못 찾는 경우도 B를 수집하기 전에는 기다림으로 센다. B의 실행이 적용된 뒤에야 문제로 나오므로, 기다림이 오래 가면 `waiting_too_long`을 보고 소스를 확인한다.
- **다른 소스의 실행이 기다림을 다시 읽지는 않는다.** 기다리는 행은 B가 그 객체 타입을 만드는 실행에서만 다시 읽는다. 그 밖의 실행은 기다리는 행을 다시 읽지 않고 개수만 센다.
- **승인.** 이런 매핑을 승인하려면 매핑이 읽는 모든 소스의 범위를 가져야 한다. 소스 A의 범위만 가진 승인자는 소스 B의 데이터셋을 읽는 매핑을 승인할 수 없다.
- **지원하지 않는 것.** 거절하는 것은 아래의 오류 코드로 나온다. 링크 정의의 양쪽 피드가 서로 다른 소스를 읽는 것, 합치기와 이어붙이기의 입력이 서로 다른 소스인 것, 여러 소스를 읽는 매핑에 매핑 자신의 시험(`tests`)을 두는 것, 링크 정의가 다른 매핑 문서의 피드를 id로 가리키는 것은 아직 안 된다. 소스가 다른 객체를 잇는 링크는 값만 붙이는 피드로 대상 객체를 찾아 같은 소스 안의 링크로 만든다(위의 예). 매핑 하나의 미리보기는 한 소스의 샘플이 필요해서, 여러 소스를 읽는 매핑은 어느 소스의 샘플인지 말해야 한다.

| 코드 | 뜻 |
|---|---|
| `mapping.dataset.reference_invalid` | `<소스 id>.<데이터셋 id>`의 모양이 틀렸다 |
| `mapping.dataset.source_unknown` | 정의에 없는 소스를 가리켰다 |
| `mapping.dataset.not_in_source` | 그 소스에 없는 데이터셋을 가리켰다 |
| `mapping.dataset.source_needed` | 자기 소스가 없는 매핑이 점 없는 이름을 썼다 |
| `mapping.refinement.across_sources` | 합치기나 이어붙이기의 입력이 서로 다른 소스이다 |
| `mapping.link.across_sources` | 링크 정의의 양쪽 피드가 서로 다른 소스를 읽는다 |
| `mapping.tests.across_sources` | 여러 소스를 읽는 매핑에 `tests`가 있다 |

## 4. 식별 키와 식별자

- **식별 키**는 객체가 "같은 것"임을 알아보는 값의 조합이다. 매핑의 `identity`가 정한다. 같은 키를 가진 행은 같은 객체이고, 다른 실행에서도 같은 객체이다.
- **식별자**는 객체에 붙는 외부 번호(BMC MAC, 호스트 ID)이다. 웹 UI 상세의 "식별자"와 `praxium query get --include identifiers`가 보여 준다. 식별 키 가운데 `scheme` 방식인 것과 `identifiers`로 준 것만 식별자가 된다.

예제 Rack의 식별 키는 `asset_tag` 속성이라서 식별자는 비어 보인다. 비어 있는 것이 정상이다. 식별자를 채우려면 `identifiers`를 쓴다.

### 4.1 identity

`identity`는 규칙의 목록이다. 규칙마다 아래 둘 중 하나로 쓴다.

```json
{ "components": [ { "property": "manufacturer", "column": "mfr" },
                  { "property": "serial_number", "column": "serial" } ] }
{ "scheme": "host_id", "column": "host_id" }
```

`components`는 속성으로 된 식별 키이고 속성의 순서까지 타입의 키와 같아야 한다. `scheme`은 식별자 방식 하나로 된 키이다. 둘 다 빼면 거절하고, 둘을 함께 쓰는 것은 아래의 스킴과 속성을 함께 가진 키뿐이다. 선택 필드는 `priority`(기본 0, 작은 것을 먼저 쓴다)와 `key_name`(라벨)이다.

- 행은 칸이 모두 찬 규칙의 키를 만든다. 만들 수 있는 키가 없으면 `missing_identity`이다. 이미 아는 키가 있으면 그 객체이고, 없고 피드가 객체를 만들면 첫 키로 새 객체를 만든다.
- **`key_name`은 라벨일 뿐이다.** 메시지에 키를 가리킬 때만 쓰고 어느 객체인지 알아보는 데는 끼지 않는다. 객체가 같은지는 타입과 키를 이룬 속성(또는 식별자 방식)의 순서와 값으로만 정해진다. 같은 객체를 가리키는 두 피드 가운데 한쪽에만 `key_name`을 주거나 서로 다른 이름을 줘도 같은 객체이다.
- **키를 하나라도 함께 가진 행은 한 객체이다(ADR-0266).** 한 행의 키가 이미 있는 객체 둘을 가리키면 두 객체를 하나로 합친다. 합친 것은 식별 이력에 남고 사람이 되돌릴 수 있다. 다음 두 경우에는 합치지 않는다.
  - 두 객체가 같은 방식의 강한 키(제조사와 일련번호처럼)를 서로 다른 값으로 가진다. 둘이 함께 주장하는 키는 어느 쪽에도 주지 않고 `identity_conflict`로 알린다. 모든 키가 그런 행은 객체를 얻지 못한다. 그 두 객체는 중복 후보로도 올라온다. 다만 한 값을 20개(중복 검사 설정 `max_block`의 기본값)보다 많은 객체가 주장하면 후보는 만들지 않고 `identity_conflict`만 알린다. 그만큼 여럿이 가진 값은 자리표시 값(모두 0인 UUID 등)이라 어느 둘이 같다는 근거가 되지 않기 때문이다.
  - 사람이 두 객체를 다르다(`different`)고 정했다. 양쪽의 키를 함께 가진 행은 뒤쪽 키를 쓰지 않고 `identity_conflict`로 알린다. 두 객체가 함께 주는 약한 키(UUID, MAC처럼)는 어느 쪽에도 주지 않고, 그 키만 가진 행은 객체를 얻지 못한다.
- 식별 키가 아닌 식별자(`identifiers`)가 이미 다른 객체의 것이면 `identity_conflict`이다.
- **문맥 구성 요소(새 수집 흐름 전용).** `components`는 `{ "context": "LOCATED_IN", "parent": { "object_type": "Building", "identity": { ... } } }`처럼 부모를 가리키는 문맥으로 시작할 수 있다. 문맥은 부모 객체가 같은 것을 키의 일부로 삼는다(예: 같은 이름의 방도 다른 층에 있으면 다른 객체). `parent.identity`는 부모 타입의 키를 같은 규칙으로 쓴다(키 하나를 담은 객체이고 목록이 아니다). 부모의 키에 다시 문맥이 있으면 깊이 4단계까지 중첩하고, 부모의 키에는 문맥을 하나만 쓴다. **문맥은 한 키에 세 개까지** 쓴다. 모델이 그 키에 적은 순서대로 속성보다 앞에 놓는다(`UsageLimit`의 키는 `MANAGED_BY`의 스케줄러, `APPLIES_TO`의 대상, `limit_kind` 순이다). 링크 타입은 자식과 부모 타입을 연결해야 하고, 집합 키(`MlagDomain`, `Tunnel`, `OverlaySegment`, `OnCallSchedule`, `Contract`의 유일한 키)는 쓸 수 없으며, 같은 피드에 같은 링크 타입의 링크 정의를 함께 적을 수 없다(문맥이 그 링크도 만든다). 지금의 `ingest` 명령은 문맥 구성 요소를 받지 않고 거절한다. 새 흐름의 컴파일(`CompileScale`)만 받으며 그 오류 코드는 `mapping.identity.context_*`, `mapping.identity.set_key_unsupported`, `mapping.link.duplicates_context`이다. 새 흐름은 문맥이 부모를 찾은 행마다 그 객체에서 그 부모로 그 링크 타입의 링크를 만든다(근거는 피드의 것). 부모가 없는 행은 객체를 만들지 않고 `context_parent_missing`이다.
- **부모의 타입이 여럿인 문맥은 타입마다 피드를 쓴다.** `UsageSummary`의 `APPLIES_TO`는 `Queue`, `Person`, `Team`, `Project`, `ApplicationService`를 가리킬 수 있다. 피드 하나의 부모 타입은 하나이므로 대상 타입마다 피드를 하나씩 쓰고, 행이 대상의 키 칸(`project_code`나 `service_code`)을 직접 가지면 한 행으로 된다. 대상이 어느 타입인지 모르는 하나의 데이터셋은 타입별로 나눈 데이터셋(정제)으로 읽는다. 대상 객체는 다른 데이터셋이나 다른 소스가 만들어도 된다. 아직 없으면 그 행은 `context_parent_missing`이거나 그 소스를 기다린다(3.4).
- **스킴과 속성을 함께 가진 키(새 수집 흐름 전용).** 모델의 키가 속성이면서 스킴도 이름 지으면(`Bmc`의 `mac_address`와 `bmc_mac`) `{ "scheme": "bmc_mac", "components": [ { "property": "mac_address", "column": "mac" } ] }`처럼 함께 쓴다. 자기 `column`은 없고, 키는 속성으로 만들며, 식별자는 `identifiers`로 따로 준다. 지금의 `ingest` 명령은 거절한다.

### 4.2 identifiers

```json
"identifiers": [ { "scheme": "bmc_mac", "column": "mac" } ]
```

`scheme`은 식별자 방식 이름이고 칸의 값은 방식의 규칙으로 정규화해 저장한다. `bmc_mac`은 구분자를 없애고 소문자로 만든다(`02:00:5E:00:00:01`이 `02005e000001`이 된다). 조회할 때도 정규화한 값으로 찾는다. 그 타입에 맞지 않는 방식도 수집이 거절하지 않으므로(`PhysicalServer`에 `host_id`를 써도 오류가 없다) 타입에 맞는 방식은 4.3으로 확인한다.

### 4.3 타입에 허용되는 것 찾기

모델을 묻는 명령은 서버가 필요하다. `praxium local -store-dsn-file db.dsn`을 띄우고 출력된 주소와 토큰을 `--endpoint`, `--token`으로 준다(데이터베이스에 KG가 한 번은 만들어져 있어야 서버가 시작된다. 처음이면 예제를 한 번 수집한다).

```
praxium types list --kind object            # 객체 타입(--kind link, scheme, trait)
praxium types get Rack --include effective_properties --json
praxium types get MOUNTED_IN --kind link --json
praxium types get bmc_mac --kind scheme
praxium catalog value-types                 # 값 타입과 다듬는 규칙
```

- `attribute`로 쓸 수 있는 속성은 (`--include effective_properties`를 준 `--json`의) `effective_properties`에 이름, 값 타입(`value_type`), 열거 값(`enum_values`), 필수 여부와 함께 있다. 표 출력은 `--include` 없이도 공통 속성(`name`, `lifecycle_state` 등)까지 모두 보인다. `--json`은 `--include effective_properties`를 줘야 공통 속성이 들어 있고, 주지 않으면 `properties`에 타입이 직접 가진 속성만 나온다.
- `identity_keys`가 쓸 수 있는 식별 키이다. `ref`는 `pr.rack.asset_tag`처럼 `pr.<그룹>.<속성 이름>`이고 마지막 마디가 속성 이름이다. `scheme`이 있는 키가 `scheme` 방식이다. 구성 요소의 `kind`가 `context`인 키(Rack의 위치와 이름)는 파일 수집에서 쓸 수 없다. 이 키를 쓰려고 하면 `has no identity key made of the properties [name], in that order`가 나온다.
- 링크 타입의 `bindings`가 허용하는 쪽(`from`)과 받는 쪽(`to`)을 `trait`이나 `type`으로 알려 준다. 표 출력(`--json`이 아닌 것)은 `PhysicalServer -> Rack  cardinality N:1`처럼 양쪽 타입의 이름과 허용하는 수를 줄마다 보인다. 객체 타입의 `traits`에 그 `trait`이 있으면 허용된다(`PhysicalServer`는 `tr.rack_mountable`이 있어서 `MOUNTED_IN`으로 `Rack`에 연결될 수 있다).

## 5. 실행 결과와 문제 코드

7절의 첫 실행이 낸 출력이다(시각은 생략했다).

```
ingest run=R-000001 source=src_my_servers kg=main end=succeeded at=…
  dataset ds_servers coverage=complete pages=1 records=4 unreadable=0 skipped=1 added=4 modified=0 unchanged=0 deleted=0 unseen=0 returned=0 duplicates=0 released=0
  identify bound=4 new_objects=4 new_keys=4 dropped=0 unresolved=0 lost_claims=0 left=0 unsettled=0
  … (expand, recompute, links, isolate의 줄)
  diff rows=12 chunks=3 fingerprint=97d7c499893a retired_objects=0
  diff object PhysicalServer added=4
  diff key PhysicalServer added=4
  diff identifier PhysicalServer added=4
  problems invalid_value=1
  problem invalid_value dataset=ds_servers key=S-0004 field=status: attribute power_state: "점검" is none of the values [on off powering_on powering_off unknown] of power_state; the object is made without this value (the attribute is empty)
completed with 1 problem (see "problem" lines above)
The result is in the KG main of the PostgreSQL database. Look at it with: praxium local -store-dsn-file db.dsn
```

- 첫 줄은 실행 번호와 종료 상태다(`succeeded`, 안전장치가 멈춘 `canceled`, `failed`. Ctrl-C로 멈추면 `left (shutdown)`). `-json`을 주면 같은 내용이 실행마다 JSON 하나로 나온다.
- `dataset` 줄: `records`는 읽은 레코드(자연 키가 있는 행), `unreadable`은 읽을 수 없는 줄, `skipped`는 문제가 아니라 건너뛴 행(`ignore_rows_without_key`의 키 없는 행)이다. `coverage`는 데이터셋을 끝까지 읽었는지(`complete`, `incomplete`)다. 그 뒤는 지난 실행과 비교한 수다: `added`(처음 본 레코드), `modified`(내용이 바뀜), `unchanged`, `deleted`(닫힘), `unseen`(이번 파일에 없고 아직 닫지 않음, 6절), `returned`(다시 나타남), `duplicates`(같은 자연 키가 또 나옴), `released`.
- `identify`부터 `isolate`까지는 계산이 객체와 키와 링크를 어떻게 만들었는지의 수이고(`recompute`의 `multi_source_attributes`는 두 소스 이상이 값을 준 속성, `decided_by_source_id`는 그 가운데 소스의 `rank`가 같아 소스 id로 정한 속성의 수다), `diff` 줄은 KG에 적용한 차이다. `diff rows`는 차이의 줄 수, `retired_objects`는 이번에 닫은 객체 수이고, 아래의 `diff` 줄들이 종류(객체, 링크, 키, 식별자)와 타입과 변경(added, changed, retired)별로 나눈다. `power_state`처럼 자주 바뀌는 값은 차이의 줄에 들어가지 않는다.
- **`identify`부터 `isolate`까지의 수는 KG 전체의 합이 아니라 이 실행이 다시 본 범위의 수다.** 이 실행이 새로 읽은 레코드와 그 레코드가 닿는 객체, 풀리지 않은 참조를 센다. 데이터가 있는 KG에 새 소스를 붙여 처음 돌린 실행은 자기 레코드만 다시 보므로 `links`, `missing`, `waiting` 같은 수가 같은 KG를 전체 계산한 실행보다 작다(전체 계산은 KG의 모든 열린 레코드를 다시 봐서 KG 전체가 이 수에 들어온다). 실행이 끝난 뒤의 KG는 같고 보고의 수만 다르다. 전체를 계산한 실행은 `expand`의 `everything`이 0보다 크다. KG 전체의 수는 보고를 더해서 만들지 않고 KG에서 읽는다. 소스의 레코드가 지금 가진 문제는 `GET /v1/kgs/{kg}/sources/{source_id}/record-problems`(응답의 `meta.total`, 위 출력의 `problem` 줄과 `-json`의 `problems_total`도 같은 것이다), 타입마다 객체 수와 고아 객체와 속성이 채워진 비율은 `POST /v1/kgs/{kg}/queries:quality`(MCP의 `kg_quality`)가 지금 KG에서 세고, 상태는 `GET /v1/kgs/{kg}/health`(MCP의 `kg_health`)가 말한다.
- **`identify`의 `unresolved`는 실행이 끝났을 때 이 소스의 레코드 중 객체가 아직 없는 수다(ADR-0264).** 객체가 없는 이유는 부모를 찾지 못한 것(`context_parent_missing`), 객체에 이름이 없는 것(`missing_name`), 객체를 하나로 가르지 못한 것(`identity_conflict`), 묶음이 다 모이지 않아 다음 실행으로 미룬 것(`unsettled`)이다. 같은 실행이 부모를 만들어 준 레코드와 여러 번 돌리는 사이에 풀린 레코드는 세지 않는다. 그 부모를 찾느라 다시 읽은 다른 소스의 레코드도 세지 않고, 그 소스의 문제는 `other_sources`에 따로 센다. 바로 적용한 실행과 확인을 기다렸다가 적용한 실행의 수는 같다.
  - **`context_parent_missing`만 있을 때의 식은 경우마다 다르다.** 부모를 만들 수 있는 소스가 모두 수집된 KG에서는 `unresolved`가 이 소스의 `problems`의 `context_parent_missing` 건수와 같다. 부모를 만들 수 있는데 아직 수집하지 않은 소스가 있으면 그 줄은 문제가 아니라 `waiting`의 `context_parent_missing`에 들어간다(`problems`에서는 빠진다). 이때는 `unresolved` = `problems`의 `context_parent_missing`(이 소스) + 이 실행이 읽은 이 소스의 줄 가운데 `waiting`으로 간 수다.
  - **`waiting`은 이 실행의 소스의 줄만 센다(ADR-0265).** 전체를 계산한 실행이든 아니든 같다. 같은 소스를 기다리는 다른 소스의 줄은 그 소스의 실행 보고에 있다. 예: 두 소스가 같은 미수집 소스를 기다리는 줄을 하나씩 가지면 어느 소스의 실행도 `waiting`의 `context_parent_missing` 1을 보고한다. 같은 줄은 한 번만 센다. KG 전체에서 무엇을 기다리는지는 `GET /v1/kgs/{kg}/health`(MCP의 `kg_health`) 응답의 `meta.summary.waiting`에 기다리는 소스와 이유별 줄 수(`source_id`, `reason`, `rows`)로 나온다(KG 전체를 볼 수 있는 호출자에게만).
- `time read=…ms prepare=…ms … settle=…ms` 줄(위 출력에서는 줄여 적었다)은 단계마다 걸린 시간이다(밀리초, 읽기부터 정리까지 단계의 순서대로). 같은 입력이어도 실행마다 달라서 보고의 건수 줄에는 넣지 않았고, 느린 단계를 찾을 때 본다(`-json`에서는 `times`). 큰 입력의 측정은 [수집의 규모 설계](../design-docs/ingestion-at-scale.md) 8절에 있다.
- `problems kind=N`은 이번 실행에서 생긴 문제를 종류별로 센 것이다. `problem` 줄은 그 소스의 레코드가 지금 가진 문제의 앞 20개(종류, 데이터셋, 키, 필드, 이유)이고, 더 있으면 "... N more problems the records of the source have (M in all)" 한 줄이 남은 수를 말한다. `undeclared_column`은 세기만 하고 줄로 보이지 않는다(2.3). 서버에서는 `GET /v1/kgs/{kg}/sources/{source_id}/record-problems`가 같은 목록을 페이지마다 준다(KG를 읽는 역할).
- **읽지 못한 줄과 그 이유.** `unreadable`이 0보다 크면 `dataset` 줄 아래에 `unreadable <데이터셋> line=N where=… column=… code=…: <이유>` 줄이 데이터셋마다 앞의 3개까지 나오고, 나머지는 "... N more lines of … that could not be read (M in all; …)" 한 줄로 센다. 줄의 이유는 `record-problems`에 없다. 읽을 수 없는 줄에는 레코드가 없어서 문제 기록에 붙지 못하기 때문이다. 이유는 실행 보고의 `report.datasets[].samples`(`-json`, 서버의 `GET /v1/sync-runs/{id}`, 웹 실행 화면의 "읽지 못한 줄")에 데이터셋마다 앞의 10개(`items`: 줄, 위치, 칼럼, 코드, 이유)가 있고, `count`가 실린 수, `shown`이 읽을 수 있는지다. 10개를 넘는 줄은 건수(`unreadable`)만 있다.
- **실패의 원인.** 실행이 `failed`로 끝나면 첫 줄 아래에 `  cause: <원인>` 한 줄이 나오고, 명령이 멈추는 오류 메시지에도 `(cause: …)`가 붙는다. `-json`에는 `end`(`class`, `code`, `reason`, `cause`)와 `warnings`가 있다. 원인은 `메시지 (세부 코드, 호스트:포트, status N, 이유)` 모양이고 세부 코드는 다음과 같다. 질의 문자열, 본문, 시크릿의 값은 나오지 않는다.

  | 세부 코드 | 뜻 | 고칠 곳 |
  |---|---|---|
  | `connect_refused` | 그 주소와 포트에서 받는 곳이 없다 | 소스가 떠 있는지, 주소와 포트가 맞는지 |
  | `connect_failed` | 연결을 못 만들었거나 도중에 끊겼다 | 네트워크 경로, 방화벽 |
  | `dns` | 호스트 이름을 풀지 못했다 | 이름과 DNS |
  | `tls` | 인증서나 TLS 협상이 거부됐다 | 인증서와 신뢰할 인증 기관 |
  | `timeout` | 제한 시간 안에 답이 없다 | 소스의 상태와 제한 시간 |
  | `http_status` | 성공이 아닌 상태 번호가 왔다(`status N`) | 경로와 요청, 소스의 오류 |
  | `auth_rejected` | 401이나 403이다 | 자격 증명과 소스의 권한 |
  | `response_format` | 답이 정의가 기대하는 모양이 아니다(JSON이 아니거나 `records_path`가 없음) | 응답 형식과 `records_path` |
  | `too_large` | 답이나 레코드가 한도보다 크다 | `max_response_bytes`나 요청의 범위 |
  | `policy_denied` | 서버의 정책이 그 연결을 허용하지 않는다 | 허용 대상 설정 |
  | `secret_not_found` | 소스가 이름 붙인 시크릿을 아직 넣지 않았다. 실행은 `source_secret_unavailable`로 실패한다 | `praxium secret put` |
  | `secret_retired` | 시크릿의 그 버전이 폐기됐다. 같은 코드로 실패한다 | 새 버전을 넣는다 |
  | `secret_denied` | 시크릿을 이 소스나 이 주소에 쓸 수 없다(`source_secret_unusable`) | 시크릿의 범위 |
- **임시 폴더에 쓸 수 없다.** 파생 데이터셋(걸러서 행 수가 달라지는 정제나 두 행을 보는 링크 조건)이 있는 소스는 정렬한 조각을 서버의 임시 폴더에 둔다. 서버가 뜬 뒤에 그 폴더에 쓸 수 없게 되면 실행과 시험 실행은 `class: config`, `code: temp_dir_unwritable`로 실패하고 `reason`이 고칠 방법을 말한다(쓸 수 있는 임시 폴더를 주고, Kubernetes에서는 `/tmp`에 `emptyDir`를 붙인다). 제품의 결함(`internal`)이 아니다. 원인 글에 폴더 이름이 있다.
- **JSON 줄을 읽지 못한 이유.** `invalid_json: <문장>`이고 문장이 줄의 몇 번째 바이트에서 깨졌는지(`at byte N`), 값이 끝나기 전에 줄이 끝났는지, 값이 둘 이상인지(`after byte N`), 객체가 아닌지를 말한다. 줄의 글은 문장에 들어가지 않는다.
- **PostgreSQL 소스의 원인.** 연결 실패의 원인(`connect_refused`, `connect_failed`, `dns`, `tls`, `timeout`, `auth_rejected`, `policy_denied`)에도 정의의 `호스트:포트`가 붙는다. 사용자, 비밀번호, 데이터베이스 이름은 붙지 않는다.
- **FalkorDB 복사의 경고.** 실행은 성공했는데 FalkorDB로 복사하지 못했으면 `  warning graph_copy_failed: <원인>` 줄이 나오고 `-json`의 `warnings`에 같은 원인이 있다. 이 경고는 실행의 기록에 남아서 서버가 REST로 주는 실행 하나와 실행 목록의 `warnings`에도 같은 원인이 있다(시험 실행은 복사하지 않으므로 `warnings`가 늘 빈 목록이다). 경고는 복사의 결과가 나온 뒤에 쓰이므로, 실행이 끝난 바로 뒤 아주 짧은 동안은 성공한 실행의 `warnings`가 비어 보일 수 있다. 파생 데이터셋이 있는 소스는 읽기 전에 임시 폴더(`TMPDIR`)에 쓸 수 있는지 보고, 쓸 수 없으면 읽기 전에 멈춘다.
- **소스가 속도를 줄이라고 한 경고.** HTTP 소스의 API가 429나 503으로 답하면 그 읽기의 나머지는 초당 요청 수를 절반으로(5초에 한 번까지) 줄이고 동시 요청을 1로 내린다(ADR-0239). 읽기는 끝까지 마치므로 실행은 성공하고 데이터셋도 불완전해지지 않지만, 그만큼 느려진다. 이 일은 실행 결과의 경고 `rate_reduced`(데이터셋 이름과 함께)로 알린다. REST의 실행과 목록과 시험 수집, 명령줄의 `  warning rate_reduced: <글>`과 `-json`, 웹의 실행 화면이 같은 경고를 보여 준다. 글은 처음 받은 상태, 429나 503의 횟수, 소스가 기다리라고 해서 기다린 초, 호스트의 초당 요청 수와 동시 요청 수가 얼마에서 얼마로 줄었는지를 말한다. 같은 숫자가 보고서의 `report.datasets[].rate_reduced`에 있다(`status`, `answers`, `waited_seconds`, `requests_per_second_from`과 `_to`, `concurrent_from`과 `_to`). 소스를 살펴볼 수 없는 역할은 경고와 `status`, `answers`만 보고 글과 나머지 숫자는 보지 못한다. 서버의 로그에도 `rate_reduced` 한 줄(소스, 데이터셋, 호스트, 포트, 상태)이 남는다. 자주 나오면 `connection.requests_per_second`와 `connection.max_concurrent_requests`를 상대 장비가 받을 수 있는 값으로 낮춰 둔다.
- **레코드의 끝과 행 수의 대조.** 실행 결과(`-json`의 `datasets[].fates`)는 데이터셋마다 이번에 받은 행이 어떻게 끝났는지를 `used`(객체나 링크에 쓰임), `filtered`(규칙으로 걸러짐), `problem`(문제가 있음), `unused`(쓰이지 않음)로 센다. 넷의 합은 `records`와 같아야 하고, 다르면 `warnings`에 `reconcile_mismatch`가 있다(제품의 결함이다). 읽은 줄은 `records`와 `unreadable`을 더한 것이다. 파생 데이터셋의 줄에는 `derive`가 입력마다 들어온 행(`in`), 행을 만든 행(`through`), 만들지 못한 행(`dropped`, 이유별)을 센다. 들어온 행은 만든 행과 만들지 못한 행의 합이다.
- **실행의 문제와 KG의 문제.** `problems`는 이번에 받은 행의 문제(샘플의 한도도 여기에만 쓴다)이고, `other_sources`는 이번 적용으로 다른 소스의 행에 새로 생긴 문제를 건수로 따로 센 것이다. KG에 지금 열려 있는 문제는 모두 `record-problems`가 보여 주며 실행의 문제에 섞지 않는다.
- **수집이 고정한 소스 정의.** `source_revision`은 실행이 수집하기 시작할 때 고정한 소스 정의의 해시이다. 수집이 끝났을 때 정의에 있는 소스가 그것과 다르면(수집하는 동안 소스 정의를 바꿈) 수집한 것을 버리고 `ingest_source_changed`로 실패한다. 다음 실행은 새 정의로 수집한다. 적용은 실행이 시작할 때 잡은 정의 세트로 하고, `definition_set`과는 따로 적는다.
- **행이 빠진 문제와 속성만 빠진 문제는 다르다.** `missing_identity`처럼 그 행에서 객체를 만들지 못한 문제와, `invalid_value`처럼 객체는 만들고 그 칸의 속성만 비운 문제가 있다. 문장이 어느 쪽인지 말한다("the object is made without this value").
- 안전장치가 멈춘 실행에는 `guard mass_loss stop=true type=… closed=… live=…` 같은 줄이 있다(6절). 멈추지 않은 이유는 `guard first_apply stop=false` 줄 아래 `note:` 줄이 무엇을 했는지(전체를 다시 계산함 등) 말한다. 문제가 있어도 실행은 끝나고 종료 코드는 0이다. 코드로 막으려면 `-fail-on-problem`(종료 코드 20)을 쓴다. 안전장치의 멈춤, 실패, Ctrl-C는 종료 코드 1이다.

| 코드 | 뜻 | 해결 |
|---|---|---|
| `shape_changed` | 파일에 선언한 컬럼이나 시트가 없어서 데이터셋 전체를 쓰지 않았다. 이전 실행의 데이터는 그대로다 | 메시지의 컬럼 이름(선언한 `name`)과 `paths`, `header_row`, 시트 이름을 맞춘다 |
| `undeclared_column` | 머리글에 있는데 선언하지 않은 컬럼 | 쓰지 않아도 `columns`에 선언하거나 `ignore_undeclared_columns`를 쓴다(첫 줄이 안내한다) |
| `unreadable_line` | 행으로 읽지 못한 줄. 이유는 `missing_natural_key`(자연 키 칸이 빔, 메시지가 빈 컬럼 이름을 준다), `wrong_field_count`, `malformed_csv`, `invalid_json`, `unreadable_header` | 이유대로 파일을 고치거나 자연 키를 바꾼다. `where`가 칸 주소를 준다. 키 컬럼이 모두 빈 줄이면 `ignore_rows_without_key`(2.2) |
| `duplicate_key` | 같은 자연 키가 앞에도 있다. 나중 행을 썼다 | 키가 정말 유일한 컬럼을 `natural_key`로 쓴다 |
| `incomplete_capture` | 데이터셋이 행 수 한도(5천만 행)를 넘거나 끝까지 읽지 못했다. 그 데이터셋은 완전하지 않은 것(`coverage=incomplete`)이고 사라진 행으로 세지 않는다 | 파일을 나눈다(2.7) |
| `invalid_value` | 칸의 값이 속성 타입에 맞지 않아 그 속성만 비웠다(객체나 링크는 만들었다). 메시지에 허용 값이 있다 | 값을 `replace`의 `map`으로 바꾸거나 파일을 고친다 |
| `missing_identity` | 어떤 식별 키도 만들 수 없다. 키의 일부인 칸이 비었거나 값이 틀려서 이 행의 객체를 만들지 못했다 | 칸을 고치거나 채우거나 `identity`에 다른 키를 더한다 |
| `value_without_object` | 값만 더하는 피드의 행인데 같은 식별 키의 객체가 없다 | 만드는 피드의 키(속성과 순서)와 값을 맞춘다 |
| `source_conflict` | 같은 속성의 값이 피드마다 다르다. 선택되지 않은 값이 있던 데이터셋과 행(엑셀이면 셀 범위), 객체의 이름과 ID, 선택된 값의 행을 말하고, 끝에 무엇으로 결정됐는지(`decided by the rank of the attribute`, `the rank of the source`, `the ids of the sources, whose ranks are the same`, `the later record of the same source`)를 말한다 | 믿을 피드의 속성 `rank`나 소스 `rank`를 낮춘다(3.2) |
| `identity_conflict` | 한 행의 키가 합치면 안 되는 객체들을 가리키거나(4.1), 식별자가 이미 다른 객체의 것이다. 메시지는 식별자 방식을 매핑에 쓰는 이름(`bmc_mac`)으로 말한다 | 원본의 중복이나 오타를 고친다. 실제로 같은 객체인데 사람의 결정 때문이면 그 결정을 바꾼다 |
| `link_target_missing` | 링크의 키와 같은 행이 `to`에 없다(소스가 어긋남). 메시지가 찾지 못한 값(`"R-Z99"`)과 이쪽 컬럼, 저쪽 컬럼을 말한다 | 값의 오타인지 저쪽 파일에 행이 없는지 보고, 원본의 값을 고치거나 링크 정의의 컬럼을 확인한다 |
| `link_target_ambiguous` | 같은 키의 행이 서로 다른 객체 둘 이상이다 | `to` 컬럼을 유일한 값으로 바꾼다 |
| `link_conflict` | 같은 링크를 다른 행이나 다른 정의가 속성을 달리해 다시 만들었다. 뒤의 것을 썼고 속성은 합치지 않았다. 앞의 것과 뒤의 것의 정의, 행, 속성을 말한다 | 같은 두 객체를 연결하는 행을 하나로 하거나 속성을 맞춘다 |
| `cardinality` | 링크 타입이 허용하는 수보다 많아 이 링크를 버렸다(위의 순서로 다른 링크가 남았다). 링크가 나온 데이터셋과 행, 링크 타입과 객체의 이름, 남은 링크와 무엇으로 결정됐는지(소스의 순위, 순위가 같아 소스 id, KG에 먼저 있던 링크, 링크 id)를 말한다 | 원본에서 한쪽에 하나만 남기거나, 다른 소스를 따르려면 소스 정의의 `rank`를 고친다 |
| `cell_error` | 엑셀 칸이 `#N/A` 같은 오류다 | 엑셀에서 고친다 |
| `formula_without_value` | 수식에 저장된 값이 없다(계산한 적 없음) | 엑셀에서 열어 저장한다 |

## 6. 다시 실행하면

같은 `-store-dsn-file`로 다시 실행하면 데이터베이스에 남은 상태에서 이어서 실행한다. 행은 자연 키로 알아보고 내용이 같으면 `unchanged`, 다르면 `modified`로 세며, 달라진 객체의 속성만 바뀐다. 바뀐 것이 없으면 `diff rows=0`이다. `-input`을 주지 않은 데이터셋은 이전 그대로 둔다. `local`이 실행 중일 때도 `ingest run`을 할 수 있다. 한 KG에 소스를 여럿(다른 `id`) 넣으려면 `-data-dir <정의 폴더>`를 준다. 두 문서가 그 폴더의 정의 저장소에 저장되고, 실행은 저장된 모든 소스로 계산한다. 폴더 없이는 다른 소스가 붙은 KG를 거절한다(그 소스의 정의가 없어 계산이 틀린다). Ctrl-C로 멈춘 실행은 끝나지 않고 남고, 같은 컴퓨터에서 같은 명령을 다시 하면 이어서 한다. **안전장치.** 한 타입의 객체를 많이 닫게 되는 실행(`mass_loss`: 현재 있는(live) 객체의 10%이면서 5개 이상, 또는 500개 이상)과 어느 데이터셋도 읽지 못한 실행(`incomplete`)은 적용하기 전에 멈추고(`guard … stop=true` 줄, 종료 코드 1) 이유와 수를 보인다. 확인한 뒤 `-accept mass_loss`(또는 `incomplete`)를 붙여 다시 실행하면 적용한다. **정의를 바꾸면.** 매핑이나 소스 정의를 바꾼 뒤의 첫 실행은 모든 레코드를 지금 정의로 다시 계산한다. 정의에 따라 정해지는 문제(`missing_identity`, `invalid_value`, 식별과 링크의 문제)는 그 소스의 모든 레코드에서 새로 정해져 이전 정의의 문제가 남지 않고, 원본에만 따라 정해지는 문제(`duplicate_key`, 읽을 수 없는 줄)는 그 행이 바뀔 때만 바뀐다. 그래서 이 실행의 `problems`에는 이번에 `-input`을 주지 않은 데이터셋이나 파일에서 빠진 행의 문제도 들어간다. 소스나 속성의 `rank`를 바꾼 것도 정의를 바꾼 것이라 다음 실행이 모두 다시 계산하고, 값만 바뀌며 객체의 ID는 그대로다.

파일에서 사라진 행은 바로 닫지 않는다. `unseen`으로 세다가 **3번의 실행 연속으로, 처음 사라진 때부터 24시간이 지나서도** 없으면 원본 레코드를 닫는다(`deletion: none`이면 세지도 않는다). 닫힌 뒤에 그 행의 객체는 그 피드가 `retires_objects`일 때만 같이 닫힌다. 정제가 거른 행에는 이 기다림이 없다. 걸러진 행의 객체는 그 실행에서 바로 닫힌다(5절). 닫힌 객체 수는 `diff` 줄의 `retired_objects`에 나온다. 위 시간 조건은 테스트에서 시계를 움직여 확인했다.

## 7. 따라 하기: 엑셀 한 시트에서 정의 두 파일까지

지어낸 `servers.xlsx`가 있다고 하자. 시트 이름은 `서버 현황`이다. 먼저 `praxium ingest inspect -input servers.xlsx`로 시트와 머리글을 본다. 1차 클로즈드 베타는 워크북을 수집하지 않으므로, 머리글 위의 제목 줄을 지우고 시트를 "CSV UTF-8"로 저장해 `servers.csv`를 만든다. 첫 줄이 머리글이고 마지막 줄은 관리번호가 빈 합계 줄이다.

```
관리번호,서버명,제조사,시리얼,상태,BMC MAC,랙
S-0001,web-01,Zorvane,SN-A100,운영,02:00:5e:00:00:01,R-01
S-0002,web-02,Zorvane,SN-A200,유휴,02:00:5e:00:00:02,R-01
S-0003,db-01,Kelmar,SN-B100,운영,02:00:5e:00:00:03,R-02
S-0004,db-02,Kelmar,SN-B200,점검,02:00:5e:00:00:04,R-02
,합계 4대,,,,,
```

**1단계, 소스 정의.** `praxium ingest inspect -input servers.csv`로 컬럼과 값의 모양을 다시 본다. 컬럼 이름은 영어로 붙이고 `paths`에 머리글을 둔다. 관리번호가 빈 합계 줄을 문제로 세지 않게 `ignore_rows_without_key`를 쓴다.

```json
{
  "id": "src_my_servers",
  "adapter": "file",
  "datasets": [{
    "id": "ds_servers",
    "parser": "csv",
    "natural_key": ["asset_no"],
    "ignore_rows_without_key": true,
    "columns": [
      { "name": "asset_no", "paths": ["관리번호"] },
      { "name": "name", "paths": ["서버명"] },
      { "name": "manufacturer", "paths": ["제조사"] },
      { "name": "serial", "paths": ["시리얼"] },
      { "name": "status", "paths": ["상태"] },
      { "name": "bmc_mac", "paths": ["BMC MAC"] },
      { "name": "rack", "paths": ["랙"] }
    ]
  }]
}
```

**2단계, 매핑 정의.** 서버의 식별 키는 제조사와 시리얼이다(4.3으로 확인한다). 상태는 `power_state`의 허용 값(`on`, `off`, `unknown` …)으로 바꾼다. 처음에는 `map`에 `운영`과 `유휴`만 적는다.

```json
{
  "refinements": [{
    "id": "rf_servers", "input": "ds_servers",
    "ops": [{ "op": "replace", "column": "status", "function": "map",
              "map": { "운영": "on", "유휴": "off" } }]
  }],
  "feeds": [{
    "id": "f_server", "dataset": "rf_servers", "object_type": "PhysicalServer",
    "creates_objects": true, "basis": "observed",
    "attributes": [
      { "attribute": "name", "column": "name" },
      { "attribute": "manufacturer", "column": "manufacturer" },
      { "attribute": "serial_number", "column": "serial" },
      { "attribute": "power_state", "column": "status" }
    ],
    "identity": [{ "components": [
      { "property": "manufacturer", "column": "manufacturer" },
      { "property": "serial_number", "column": "serial" } ] }],
    "identifiers": [{ "scheme": "bmc_mac", "column": "bmc_mac" }]
  }]
}
```

**3단계, 실행.** 결과는 `db.dsn`의 데이터베이스에 남는다(1절).

```
praxium ingest run -store-dsn-file db.dsn -source source.json -mapping mapping.json -input ds_servers=servers.csv
```

출력은 5절의 것이다. `S-0004`의 상태 `점검`이 허용 값에 없다. 상태는 식별 키가 아니므로 서버 `db-02`는 만들어지고(`diff object PhysicalServer added=4`) `power_state`만 비었다. `skipped=1`은 합계 줄이다. `map`에 `"점검": "unknown"`을 더하고 같은 명령을 다시 실행하면 레코드는 그대로(`unchanged=4`)이고 `db-02`의 `power_state`가 `unknown`이 되며, `problem` 줄 없이 `completed without problems`로 끝난다. 매핑을 바꾼 뒤의 첫 실행은 바뀌지 않은 행의 문제도 지금 매핑으로 다시 계산하기 때문이다(6절).

```
ingest run=R-000002 source=src_my_servers kg=main end=succeeded at=…
  dataset ds_servers coverage=complete pages=1 records=4 unreadable=0 skipped=1 added=0 modified=0 unchanged=4 deleted=0 unseen=0 returned=0 duplicates=0 released=0
  …
  diff rows=0 chunks=0 fingerprint=000000000000 retired_objects=0
completed without problems
```

서버 4대가 보이는지, 식별자가 붙었는지는 `local`을 띄워 본다.

```
praxium local -store-dsn-file db.dsn
praxium --endpoint <주소> --token <토큰> query find --type PhysicalServer
praxium --endpoint <주소> --token <토큰> query get --include identifiers --identifier bmc_mac:02005e000001
```

두 번째 명령은 서버 4대를, 세 번째는 `web-01`과 식별자 `bmc_mac 02005e000001`을 보여 준다. 식별자는 정규화한 값(구분자 없는 소문자)으로 찾는다.

## 7-1. 따라 하기: GPU 수요에서 사용량까지 수집만으로 (ADR-0262)

수요 신청에서 사용 요약까지를 소스 둘(CSV와 HTTP)로 수집하고 `allotment_status`로 확인한다. 값은 모두 만든 것이다. 같은 흐름을 지키는 시험은 `backend/cmd/praxium/gpu_flow_pg_test.go`다.

**1. 계획과 입고, 한도는 CSV 소스(`src_plan`)로 준다.** 데이터셋마다 파일 하나다.

```
demand.csv   demand_id,case_id,purpose,kind,qty,state          D-1,C-1,training,gpu,4,approved
case.csv     case_id,review                                    C-1,approved
allot.csv    allot_id,case_id,kind,qty,state,project,service   A-1,C-1,gpu,4,active,proj-alpha,
order.csv    po_id,allot_id,ordered,received,state             PO-1,A-1,4,4,received
server.csv   asset,mfr,serial,po_id                            srv-1,Acme,SN-100,PO-1
gpu.csv      serial,mfr,server_mfr,server_serial               G-1,Acme,Acme,SN-100
sched.csv    sid,fam,cluster                                   sched-1,hpc_batch,c1
project.csv  code                                              proj-alpha
limit_p.csv  limit_id,fam,cluster,project,kind,resource,amount,allot_id   L-1,hpc_batch,c1,proj-alpha,quota,gpu,8,A-1
```

식별자 방식이 `planning_record_id`인 타입(`DemandRequest`, `InvestmentCase`, `CapacityAllotment`, `PurchaseOrder`)은 `{ "scheme": "planning_record_id", "column": "demand_id" }`로 알아본다. 서로 이어 주는 링크는 링크 정의(3.3)가 만든다.

```json
"links": [
  { "id": "l_cover",  "link_type": "COVERED_BY",  "from": { "feed": "f_demand", "columns": ["case_id"] },  "to": { "feed": "f_case",  "columns": ["case_id"] },  "condition": "same_key", "basis": "declared" },
  { "id": "l_fund",   "link_type": "FUNDED_BY",   "from": { "feed": "f_allot",  "columns": ["case_id"] },  "to": { "feed": "f_case",  "columns": ["case_id"] },  "condition": "same_key", "basis": "declared" },
  { "id": "l_order",  "link_type": "FULFILLS",    "from": { "feed": "f_order",  "columns": ["allot_id"] }, "to": { "feed": "f_allot", "columns": ["allot_id"] }, "condition": "same_key", "basis": "declared" },
  { "id": "l_arrive", "link_type": "FULFILLS",    "from": { "feed": "f_server", "columns": ["po_id"] },    "to": { "feed": "f_order", "columns": ["po_id"] },    "condition": "same_key", "basis": "declared" },
  { "id": "l_part",   "link_type": "PART_OF",     "from": { "feed": "f_gpu", "columns": ["server_mfr", "server_serial"] }, "to": { "feed": "f_server", "columns": ["mfr", "serial"] }, "condition": "same_key", "basis": "declared" },
  { "id": "l_apply",  "link_type": "APPLIES_TO",  "from": { "feed": "f_allot",  "columns": ["project"] },  "to": { "feed": "f_project", "columns": ["code"] }, "condition": "same_key", "basis": "declared" },
  { "id": "l_enforce","link_type": "ENFORCES",    "from": { "feed": "f_limit_p","columns": ["allot_id"] }, "to": { "feed": "f_allot", "columns": ["allot_id"] }, "condition": "same_key", "basis": "declared" }
]
```

**2. 사용 한도(`UsageLimit`)의 키는 문맥이 둘이다.** 스케줄러와 한도가 걸리는 대상이다. 두 부모의 키 칸이 한 행에 있으면 된다. 같은 피드에서 `MANAGED_BY`와 `APPLIES_TO`의 링크 정의는 쓰지 않는다(문맥이 두 링크를 만든다). 대상이 서비스인 한도는 부모 타입이 `ApplicationService`인 피드를 하나 더 쓴다.

```json
{ "id": "f_limit_p", "dataset": "ds_limit_p", "object_type": "UsageLimit", "creates_objects": true, "basis": "declared",
  "attributes": [ { "attribute": "name", "column": "limit_id" }, { "attribute": "limit_kind", "column": "kind" },
                  { "attribute": "resource_kind", "column": "resource" }, { "attribute": "amount", "column": "amount" } ],
  "identity": [ { "components": [
    { "context": "MANAGED_BY", "parent": { "object_type": "Scheduler", "identity": { "components": [
        { "property": "scheduler_family", "column": "fam" }, { "property": "cluster_name", "column": "cluster" } ] } } },
    { "context": "APPLIES_TO", "parent": { "object_type": "Project", "identity": { "components": [
        { "property": "project_code", "column": "project" } ] } } },
    { "property": "limit_kind", "column": "kind" } ] } ] }
```

**3. 스케줄러가 주는 작업, 할당, 사용 요약은 HTTP 소스(`src_sched`)로 준다.** `UsageSummary`의 키는 대상, 기간 시작, 자원 종류, 목적이다. 대상이 프로젝트인 행과 서비스인 행은 피드를 따로 쓴다(4.1).

```json
{ "id": "f_use_p", "dataset": "ds_use_p", "object_type": "UsageSummary", "creates_objects": true, "basis": "declared",
  "attributes": [ { "attribute": "name", "column": "row_id" }, { "attribute": "period_start", "column": "period" },
                  { "attribute": "resource_kind", "column": "resource" }, { "attribute": "workload_purpose", "column": "purpose" },
                  { "attribute": "amount_used", "column": "hours" } ],
  "identity": [ { "components": [
    { "context": "APPLIES_TO", "parent": { "object_type": "Project", "identity": { "components": [ { "property": "project_code", "column": "project" } ] } } },
    { "property": "period_start", "column": "period" }, { "property": "resource_kind", "column": "resource" },
    { "property": "workload_purpose", "column": "purpose" } ] } ] }
```

작업(`Job`)은 `MANAGED_BY`의 스케줄러와 `job_number`, `submitted_at`으로, 할당(`Allocation`)은 `PART_OF`의 작업(그 키를 중첩해 쓴다)과 `resource_set`으로 알아본다.

**4. 순서와 확인.** 프로젝트와 스케줄러를 만드는 `src_plan`을 먼저 읽고 `src_sched`를 읽는다(거꾸로 읽으면 사용 요약 행이 프로젝트를 기다린다). 그다음 질의로 읽는다.

```
POST /v1/kgs/main/queries:run   {"sql": "SELECT * FROM allotment_status ORDER BY name"}
```

배분마다 `ordered`, `received`, `installed_gpus`(입고한 서버의 GPU와 GPU 자체), `limit_total`(그 배분을 `ENFORCES`하는 같은 자원 종류의 한도의 합), `status`(`not_ordered`, `awaiting_receipt`, `awaiting_install`, `ready`)가 나온다. `used_gpu_hours`(배분의 대상에 걸린 `gpu_hour` 사용 요약의 합)는 `amount_used`가 제한 값이라서 제한 값을 읽을 수 있는 등급의 호출자에게만 있다. 사용 요약은 스트림 이벤트(8)로도 받을 수 있고 같은 키로 같은 대상에 이어진다.

## 8. 스트림 입구: 객체의 상태를 몇 초 단위로 받기 (ADR-0227)

전원 상태처럼 자주 바뀌는 값(`volatile` 속성)은 파일을 다시 읽지 않고 변경 이벤트로 보낼 수 있다. 소스 정의에 푸시를 열고(`"push": {"enabled": true}`) 서비스 계정(`ingester` 역할, 그 소스의 푸시 권한)으로 보낸다. 서버는 PostgreSQL 저장소(`-store postgres`)에서 `-source-ingestion`으로 떠 있어야 한다.

```
# events.ndjson: 줄마다 이벤트 하나
# {"event_id":"ev-0001","observed_at":"2030-01-01T10:00:00Z","record":{"asset_id":"a-1","power":"on"}}
# {"event_id":"ev-0002","record":{"asset_id":"a-2","power":"off"}}
curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/x-ndjson" \
  --data-binary @events.ndjson \
  https://praxium.example.test/v1/sources/src_inventory/datasets/ds_power/change-events
```

- 본문은 JSON 배열이나 줄마다 이벤트 하나인 NDJSON이다. 한 번에 1000개, 4 MiB까지이다. `record`는 그 데이터셋의 한 행이고, 읽는 방법은 배치와 같은 소스 정의와 매핑이다(같은 값을 한 번에 넣은 결과와 나눠 보낸 결과가 같다).
- `event_id`는 반드시 있어야 하고 보내는 쪽이 정한다. 이 길은 `Idempotency-Key`를 받지 않는다(`event_id`가 그 일을 한다). 같은 `event_id`를 다시 보내도(재시도) 한 번만 반영하고 답의 `duplicate`로 센다. 적용한 뒤에도 1시간은 기억한다.
- `observed_at`은 값을 본 때(RFC 3339)이다. 없으면 서버가 받은 때이다. 이벤트는 관측 시각, 받은 순으로 적용한다.
- 답 202는 이벤트가 데이터베이스에 쓰였다는 뜻이다. 서버가 죽어도 잃지 않는다. 적용은 몇 초 뒤에 한다(기본 2초). 적용한 작은 실행은 소스의 열린 스트림 실행에 쌓이고, 열린 실행이 닫힐 때(10분, 또는 1000번의 적용)에만 실행 목록에 실행 하나가 생긴다(`volatile` 값만 바뀐 스트림은 하나도 남기지 않는다). 입구의 감사는 요청마다가 아니라 호출자, 소스, 데이터셋마다 1분에 한 줄이다. `accepted`는 새로 받은 수, `duplicate`는 이미 있던 수이다.
- 받아 둘 수 있는 양에 한도가 있다(적용 안 된 이벤트가 전체 20만 개, 소스마다 5만 개). 넘으면 그 요청은 통째로 받지 않고 429 `rate_limited.ingest_stream_full`과 `Retry-After`(초)로 답한다. 기다렸다가 같은 요청을 다시 보내면 된다.
- 소스에 푸시를 열지 않았으면 409(`push_closed`), 소스에 없는 데이터셋이면 404이다.
- `volatile` 속성만 바꾸는 이벤트는 새 버전을 만들지 않고 마지막 값만 쓴다(같은 값은 쓰지 않는다). 이력이 있는 속성이나 새 객체가 섞이면 보통의 수집처럼 적용한다. 삭제는 이벤트로 알리지 않는다. 전체 읽기가 사라진 행을 찾는다.
- 안전장치나 첫 적용 보류가 걸리면 적용이 확인을 기다리고, 그동안 이벤트는 한도 안에서 계속 쌓인다. 운영자가 소스를 멈춰도 받아 두기만 한다.
- 화면과 에이전트는 이벤트 `objects_changed`(타입, `volatile`이나 `versioned`, 바뀐 객체의 id 최대 200개, `truncated`)로 바뀐 객체를 알고 그 id를 다시 읽는다. 값은 이벤트에 없다. 읽을 수 없는 객체의 id는 빠지고 하나도 남지 않으면 이벤트를 받지 못한다. `GET /v1/events?kinds=objects_changed&type=Rack&object_id=...`처럼 타입과 객체로 거를 수 있다. `truncated`가 `true`이면 그 타입을 다시 읽는다.

## 8-1. Kafka 소스: 서버가 토픽을 직접 읽기 (ADR-0231)

이벤트를 보내는 쪽이 이미 Kafka에 쓰고 있으면, HTTP로 다시 보내는 중계기 없이 서버가 토픽을 읽게 할 수 있다. 소스의 어댑터를 `kafka`로 하고 `kafka` 블록과 데이터셋의 `topic`을 쓴다. 데이터셋의 `natural_key`, `columns`와 매핑은 스트림 입구와 같다.

```json
{ "id": "src_bus", "adapter": "kafka",
  "kafka": { "brokers": ["kafka-1.example.test:9093"], "group": "praxium-bus", "start": "earliest",
             "tls": { "ca": { "secret_id": "sec_bus_ca" } },
             "sasl": { "mechanism": "scram-sha-256", "credential": { "secret_id": "sec_bus_login" } } },
  "datasets": [ { "id": "ds_power", "topic": "infra.power", "natural_key": ["asset_id"],
                  "columns": [ { "name": "asset_id" }, { "name": "power" } ] } ] }
```

- 메시지 값은 JSON 객체 하나이고, 그 필드가 칼럼이다. 이벤트 ID는 `kafka:<토픽>:<파티션>:<오프셋>`이라서 같은 메시지를 다시 읽어도 한 번만 반영한다. 관측 시각은 브로커가 메시지를 받은 시각이다.
- TLS는 끌 수 없다. 사설 CA는 시크릿(종류 `certificate`, 필드 `ca_pem`, 여러 줄 PEM)으로 넣고 `tls.ca`로 가리킨다. 비우면 시스템의 CA를 쓴다. SASL의 `mechanism`은 `plain`, `scram-sha-256`, `scram-sha-512`이고 사용자와 비밀번호는 `password` 종류의 시크릿이다. 두 시크릿은 브로커 주소를 허용 주소로 가져야 한다(`praxium secret`의 허용 호스트).
- `connection`, `push`, `schedule`, `windows`, `webhooks`, `limits`는 쓰지 않는다. 실행 시작은 `ingest_source_stream_only`, HTTP 이벤트 입구는 `push_closed`로 거절한다.
- 그룹의 위치는 이벤트가 데이터베이스에 저장된 뒤에만 커밋한다. 서버를 다시 시작하면 그 위치부터 읽는다. 버퍼가 차면 읽기를 멈추고 자리가 나면 이어 읽는다. 비어 있거나 JSON 객체가 아닌 메시지는 건너뛰고 문제로 센다.
- 소스를 읽으면(`GET /v1/sources/{id}`) `kafka`에 상태(`connecting`, `reading`, `buffer_full`, `failed`, `stopped`), 이유(`auth_failed`, `tls_failed`, `unreachable` 등), 파티션마다 위치와 밀림, 받은 수, 문제 수, 최근 문제 메시지의 위치가 있다. 메시지 내용과 주소는 나오지 않는다.

## 9. 지금의 한계

- 명령줄의 소스는 파일(CSV, JSON Lines)뿐이다. CSV는 UTF-8만(구분자는 `delimiter`). 워크북(`.xlsx`)은 1차 클로즈드 베타에서 수집하지 않고(살펴보기만), `.xls`는 읽지 못한다.
- 조직 속성(`org.` 이름)을 매핑에 쓰려면 `-data-dir`로 그 속성이 들어 있는 정의 폴더를 준다. `ingest run`은 시작할 때 그 폴더의 최신 정의를 반영하고 그 정의 세트로 수집한다([조직 속성](org-model.md)).
- 행의 개수를 바꾸는 정제 연산(3.1)과 두 행을 보는 링크 조건(3.3)은 파생 데이터셋으로 풀어서 하므로, 마지막 변경 뒤의 행만 읽는 데이터셋(`receive_mode: incremental`)을 입력으로 쓸 수 없고 이벤트로 받는 실행은 이를 만들지 않는다. 한 키의 행이 10만 개를 넘으면 그 파생 데이터셋은 완전하지 않은 것으로 끝난다.
- 데이터셋 하나는 기본 5천만 행까지이고 `limits.max_dataset_rows`로 바꾼다(2.7).
- 파일 수집에서 쓸 수 있는 식별 키는 속성이나 식별자 방식으로만 된 것이다.
- 한 매핑이 여러 소스를 읽는 것은 서버(`-data-dir`의 정의 폴더)에서 쓴다(3.4). 명령 하나(`ingest run`)에 소스와 매핑을 한 쌍씩 주는 쓰임에서는 읽는 소스가 하나이다.
- 정의를 편집하는 화면은 없다. JSON을 직접 쓴다.
