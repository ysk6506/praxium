---
title: ADR-0252 REST 검토에서 찾은 결함 일곱 가지를 고친다 - 중복 결정의 승인, 모자란 승인을 말하기, 준비 상태가 DB를 따르기, 카탈로그 허용 목록, 첫 실행의 이유, 안내 문서, 서버가 있을 때 명령줄도 제안으로
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/dupflow_test.go
  - backend/internal/httpapi/fpc_requirements_test.go
  - backend/internal/httpapi/rdy_store_test.go
  - backend/internal/pgstore/rdy_ready_test.go
  - backend/internal/queryexec/screen_system_test.go
  - backend/internal/queryexec/catalog_test.go
  - backend/internal/httpapi/rsn_reason_test.go
  - backend/internal/ingestsvc/fap_reason_test.go
  - backend/cmd/praxium/defserver_test.go
  - backend/cmd/praxium/defserver_model_test.go
  - backend/cmd/praxium/servingguard_test.go
  - backend/cmd/praxium/servingwatch_test.go
  - backend/internal/httpapi/fpc_rule_test.go
  - backend/internal/queryexec/screen_allow_test.go
  - backend/cmd/praxium/screendoc_test.go
  - backend/internal/httpapi/fpc_scope_test.go
  - backend/internal/httpapi/fpc_message_test.go
  - backend/internal/httpapi/fpc_repeat_test.go
  - backend/internal/cli/cause_test.go
  - apps/web/src/data/runs.test.ts
touches_protected:
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-ingestion.md
updates_docs:
  - docs/guides/operate-the-server.md
  - docs/design-docs/access-control.md
  - docs/design-docs/query-execution.md
  - docs/design-docs/query-schema.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/guides/org-model.md
  - docs/guides/install-on-kubernetes.md
  - docs/guides/definitions-and-upgrades.md
  - docs/design-docs/rest-api.md
decision_hash: 80c7af5e951f8592
amended_by:
  - adr: "0254"
    what: "`model apply`가 서버로 갈 때 오버레이마다 제안 하나가 아니라 파일 전체가 제안 하나(묶음)이다. 지우기와 만들기가 한 제안에 있어 위험 등급은 가장 높은 것이고 승인은 한 번이다"
---
# ADR-0252 REST 검토에서 찾은 결함 일곱 가지를 고친다

## 맥락

REST를 처음부터 끝까지 따라가며 사람이 쓰는 대로 부른 검토에서 일곱 가지 결함이 나왔다. 모두 시험이 없던 곳에서 나왔고, 하나는 흐름이 한 번도 끝까지 가지 못했다.

1. 중복 후보의 "같다" 결정 제안을 `POST /v1/proposals/{id}:approve`로 승인하면 언제나 404 `not_found.resource`(kg)였다. 승인 관문이 경로에서 `kg`를 읽는데 이 경로에는 `kg`가 없다. 이 길을 HTTP로 끝까지 따라간 시험이 없었다.
2. 새 소스의 제안(R3)은 승인이 둘이고 그 가운데 하나는 `admin`이어야 한다. 그런데 `admin`만으로는 승인할 수 없다(승인 능력이 없다). 거절은 "이 제안은 당신이 승인할 것이 아니다"뿐이었고, 두 번 승인한 뒤에도 제안은 `in_review`로 남아 무엇이 모자란지 응답이 말하지 않았다.
3. `GET /v1/health/ready`는 DB가 내려가 있어도 200이었다.
4. 질의 화면이 서버 카탈로그(`pg_database`, `pg_user`, `pg_settings`, `version()` 같은 것)를 막지 못했다. 거부 목록이었고 DB 로그인이 슈퍼유저면 그대로 읽혔다.
5. 위험이 높은 소스의 첫 실행은 `apply: auto`로 시작해도 조용히 `after_review`가 됐고 이유가 없었다.
6. `docs/guides/operate-the-server.md`와 `praxium api serve --help`가 지금과 달랐다: 파일 소스는 서버가 읽지 않는다, 시크릿은 서버를 멈추고 명령줄로만 넣는다, REST에 확인과 버리기가 없다. 셋 모두 틀렸다.
7. `praxium ingest import`와 `praxium model apply`는 서버가 있어도 정의 폴더에 바로 쓰고 제안을 한 번에 승인해 병합한다(`solo`). 위험 등급도 다른 사람의 승인도 건너뛴다. 첫 수정은 서버를 지정하면 제안으로 보내게 했지만 두 가지가 남았다: `model apply`는 파일에서 빠진 오버레이를 지우지 않아 직접 쓸 때와 결과가 달랐고, `-data-dir`을 주면 서버가 도는 폴더에도 그대로 쓸 수 있었다.

## 결정

1. **승인 관문은 경로가 아니라 행에서 KG를 찾는다.** 제안은 KG를 기록하지 않는다. 결정 행의 근거 후보(`EvidenceRef`)를 가진 KG를 찾고(`kgread.Service.DecisionKG`), 없으면 `main`을 쓴다. ADR-0242가 "승인 관문은 `main` KG로 판단한다"고 한 것과 같다. 승인자가 두 객체를 읽을 수 있어야 한다는 규칙은 그대로다. 같은 변경에서 후보부터 분리까지 HTTP 호출만으로 가는 시험(`dupflow_test.go`)을 더했다. 옛 코드로 돌리면 이 시험이 같은 404에서 멈춘다.
2. **승인 규칙은 그대로 두고 드러낸다.** 선택지는 둘이었다. (가) `admin`에게 승인 능력을 준다. (나) 규칙을 두고 무엇이 모자란지 말한다. 접근 제어 문서는 역할이 서로를 포함하지 않는다고 하고, 승인 능력은 `approver`(조직 표준 타입은 `model_steward`)에게만 있다. `admin`에게 능력을 주면 설정을 바꾸는 사람이 승인도 하게 되어 직무 분리가 무너지므로 (나)를 택했다. 제안의 응답 `risk.approval_requirements`는 `complete`, 요건 `required[]`(`id`, `count`, `capability`, `any_of_roles`, `satisfied`, `satisfied_by[]`), 모자란 것 `missing[]`(`requirement`, `count`, `message`)를 말한다. 승인할 수 없는 호출자의 403 `permission.role_missing`은 가진 역할 `held_roles`, 필요한 능력 `ability`와 역할 `required`, 할 일 `message`를 더한다. `admin`이면 "`admin`만으로는 승인하지 못한다. `approver`를 `POST /v1/grants`로 준다"고 말한다. 이 안내는 한 곳(`deniedParams`)에서 만들고, 승인과 거절 경로에서 라우트가 거절하는 403도 같은 값을 준다. 조직 표준(오버레이) 제안은 `model_steward`만 승인하는데, 응답에 보이는 요건(`role_sets`, `capability`)과 실제로 강제하는 규칙은 같은 규칙표(`approverRolesFor`, 소속 판단이 주는 `org_standard`)에서 나온다. 종류(일반, 조직 표준) × 등급(R1~R3) × 역할을 모두 돌아 보이는 요건과 승인 결과가 같음을 시험이 본다(`fpc_rule_test.go`). `permission.not_in_scope`와 `permission.self_approval`도 필요한 역할, 가진 역할, 할 일을 말한다. 읽을 수 없는 KG의 404는 KG의 id를, 읽을 수 없는 타입의 409는 타입의 이름을 말하지 않는다. **병합은 승인의 범위를 다시 보지 않는다(이 결정의 규칙).** 병합은 승인받은 것을 그대로 실행할 뿐이고, 범위는 승인에서 이미 판단했다. 그래서 범위를 가진 `approver`(예: 타입 `Rack`)는 다른 사람이 낸 다른 타입(`PhysicalServer`)의 제안이 이미 승인되었다면 병합할 수 있고, `editor`도 병합할 수 있다. 승인이 없으면 병합은 거절된다. 읽을 수 없는 타입이나 KG의 중복 결정 제안은 이와 달리 병합도 404로 숨긴다(결정 1). 이 규칙은 시험이 고정한다(`TestFpsAMergeCarriesOutWhatWasApprovedWhoeverMergesIt`). 접근 제어 문서에는 "R3의 `admin` 승인은 `admin`과 `approver`를 함께 가진 사람이 한다"를 글로 적었다. 모자란 것의 문장도 같은 규칙표에서 만든다. R3의 역할 요건은 "승인 가운데 어느 하나가(뒤에 낸 것이나 추가로 낸 것도 된다) `admin`과 `approver`를 함께 가진 사람의 것이어야 한다"로 말하고, "둘 중 하나가 `admin`이어야 한다"처럼 `admin`이 세 번째로 승인해도 규칙을 채운다는 사실과 어긋나는 문장은 쓰지 않는다(`TestFpcTheMissingApprovalsAreSaidInTheAnswerAndInTheRefusal`). 호출자가 누구인지 때문에 거절하는 제안 경로의 403과 409는 모두 같은 도우미로 같은 모양(`held_roles`, `required`, `ability`, `message`)을 준다: 정의 항목 일괄 변경이 `run_sources`와 `operator`를 요구할 때(`items:batch`, `POST /v1/proposals`), 남의 제안 닫기, 검토 요청, 병합, 그리고 중복 결정 승인의 409 `approver_cannot_read_both`와 다른 차단 사유(`blocked.proposal`의 `message`)다. 명령줄은 `params.message`를 먼저 말하므로 `ability=run_sources; item=0` 대신 문장을 낸다(`cause_test.go`). `ingest import`가 서버로 가면 제안의 `risk` 안에 모자란 승인이 실려 오는데, 명령은 그것도 읽어 `model apply`처럼 `still needed:` 줄을 낸다.
   읽을 수 없는 KG나 타입의 중복 결정을 담은 제안과 브랜치는 그것을 읽지 못하는 호출자에게 목록(제안, 브랜치, 병합 큐)에 나오지 않고, 하나를 읽거나 어떤 단계(승인, 거절, 병합, 사전 실행, 충돌 조회)를 해도 없는 제안과 같은 404를 받는다. 승인은 이미 이 범위를 봤는데 병합과 목록은 보지 않아서, 범위가 다른 KG(`other`)의 승인자가 `main`의 승인된 제안을 병합할 수 있었고 제목에서 타입 이름이 새 있었다(`fpc_scope_test.go`).
3. **준비 상태는 DB를 따른다.** `ready`는 종료 중이 아니면 KG 저장소에 읽기 역할로 `SELECT 1`을 묻는다. 답이 없으면 503 `server.unavailable`, `params.reason`은 `store_unreachable`이다. 이 경로는 인증이 없어서 호출이 몰리면 DB에 그대로 번지므로, 물음은 한 번에 2초 안에 끝나고 결과는 1초 동안 재사용한다. 저장소가 이 물음을 갖지 않는 구현(메모리)은 준비된 것으로 본다. 2초는 연결 라이브러리(`lib/pq`)가 소켓 읽기에서 컨텍스트의 시한을 지키지 않고(취소 요청도 멈춘 서버에 연결을 건다) 지켜지지 않는다는 것을 검증이 보였으므로, 물음을 따로 도는 고루틴에 두고 부르는 쪽이 2초만 기다리게 해서 지킨다. 같은 물음이 아직 나가 있으면 다음 호출은 기다리지 않고 바로 503을 받는다. 연결은 받고 답하지 않는 서버로 시험한다(`rdy_store_test.go`). 호출마다 경고를 남기면 DB가 멈춘 동안 394번처럼 로그가 넘쳐서, 경고는 처음 답하지 않은 호출에서 한 줄, 계속 그러면 30초마다 한 줄(그 사이 호출 수 `calls_since_last_line`), 다시 답하면 한 줄을 남긴다.
4. **질의 화면은 허용 목록이다.** 처음 고친 방식(접두어 `pg_`와 알려진 함수를 거절하는 목록)은 검증에서 뚫렸다. `"session_user"()`나 `Session_User()`처럼 따옴표와 대소문자를 바꿔 쓰면 지나갔고, `10::oid::regrole`을 `generate_series`로 훑어 모든 역할 이름을, `1259::oid::regclass`를 훑어 모든 KG의 스키마와 테이블 이름을 읽었다. 거절 목록은 낱말 하나가 빠지면 뚫리므로 방향을 바꿨다. 화면은 먼저 모든 이름을 한 모양으로 읽는다(따옴표 안은 그대로, 따옴표 없는 낱말은 영어 대문자만 소문자로 바꾼다. 유니코드 이스케이프 이름 `U&"…"`는 거절한다). 그다음 다섯 가지를 본다. (가) 함수 호출은 허용한 함수(`query-execution.md` 2.3절의 표)와 질의 스키마의 그래프 함수만 된다. (나) 캐스트의 타입(`::T`, `CAST(x AS T)`, `T '글자'`, 함수 꼴 `T(x)`, 열 정의 목록)은 허용한 타입만 된다. 함수 꼴(`date(x)`, `text(x)`, `int8(x)` 등)은 `x::T`와 같은 일이라 같은 목록으로 본다. 별칭이나 CTE의 이름이 함수나 타입과 같아도 그 열의 타입을 먼저 판단해서 `AS text(a regclass)` 같은 쓰임이 목록을 지나가지 못한다. `oid`와 `reg*`는 어느 꼴로도 허용하지 않는다. (다) `current_user`, `session_user`, `current_role`, `user`, `current_catalog`, `current_schema`, `system_user`는 괄호 없이 써도 거절한다(날짜와 시간 낱말은 허용한다). (라) 테이블 이름 자리는 지금 질의 스키마(호출자 등급의 `q_<번호>_<등급>`)만 된다. (마) 접두어 `pg_`의 이름과 `information_schema`는 따옴표와 스키마 한정을 어떻게 쓰든 거절한다(`pg_typeof`, `pg_size_pretty`, `pg_column_size`만 함수 호출로 허용한다). 목록에 없는 함수나 타입은 이름과 문서 위치(2.3절)를 말하며 거절한다. 이름을 알려 주는 함수(`has_*`, `to_reg*`, `pg_input_is_valid`), 서버 정보를 주는 함수(`version`, `current_database`, `inet_server_*`)도 목록에 없다. `current_setting`은 질의 실행 자신의 설정 여섯 개를 글자 그대로 이름으로 읽을 때만 허용한다(저장한 질의의 계획 설정을 확인하는 시험이 쓴다). 정당한 질의를 거절하는 일을 줄이려고 다음도 허용한다: 전문 검색 함수와 `@@`와 타입 `tsvector`, `tsquery`, `jsonb_exists*`, `convert_from`, `to_ascii`, 스키마 없는 정렬 규칙 이름의 `COLLATE`. 허용한 함수가 서버의 사실을 알려 주지 않는지 하나씩 보았다. 설정(regconfig)을 받는 전문 검색 함수는 글자를 설정 이름으로 풀어서 DB의 설정 이름을 하나씩 물어볼 수 있는 `reg*`와 같은 길이므로, 설정 자리는 인자의 개수로 정한다. 인자가 하나뿐이면(`ts_headline`은 둘뿐이면) 설정이 없는 꼴이라서 문서 자리의 글자 상수(`ts_headline('글', to_tsquery('english','x'))`)는 허용한다. 설정이 있는 꼴의 첫 인자가 글자 상수이면 DB가 가진 내장 설정 이름(`simple`, `english` …)일 때만 허용하고, `E'…'`, `$$…$$`, `$태그$…$태그$` 상수도 같은 검사를 한다. 첫 인자가 `'글'::text`처럼 캐스트한 값이면 설정이 아니다. 파라미터와 괄호로 감싼 값은 거절한다. 반대로 `TABLESAMPLE`과 `OPERATOR(+)` 꼴은 거절한다. 질의 스키마의 관계는 뷰라서 표본을 뽑을 수 없어, 처음에 허용했던 `TABLESAMPLE SYSTEM`과 `BERNOULLI`는 화면만 지나고 DB에서 실패하는 거짓 허락이었다(검증이 보았다). 행의 일부는 `WHERE random() < 0.1`이나 `ORDER BY random() LIMIT n`으로 가져온다. `OPERATOR(…)`는 연산자 이름으로 스키마를 앞에 쓰는 길이라 연산자를 그대로 쓰게 하고 거절 메시지가 그렇게 말한다. 스키마를 붙인 정렬 규칙 이름은 다른 스키마의 이름을 읽는 길이라 거절한다. DB 층은 그대로다. 이 화면은 낱말을 읽는 검사이고 SQL 파서가 아니라서 마지막 방어선이 아니다. 마지막 방어선은 등급마다 `SET LOCAL ROLE`로 낮춘 DB 역할과 읽기 전용 트랜잭션이다. 시험은 문서의 표와 코드의 목록이 같은지(`TestScreenThePageListsWhatTheCodeAllows`), 허용한 함수가 `oid`, `name`, `reg*` 인자를 받지 않는지를 시험 서버의 카탈로그로(`TestAllowListsAgreeWithTheCatalogOfTheServer`), 알려진 공격을 따옴표 없이, 따옴표로, 대소문자를 섞어, 스키마를 붙여 쓴 것과 `generate_series`로 번호를 훑는 것과 모든 캐스트 문법으로 보내도 거절되고 정당한 질의는 지나가는지 본다(`screen_allow_test.go`, 슈퍼유저 로그인 DB의 `screen_system_test.go`).
5. **자동 적용이 확인 대기가 된 이유를 말한다.** 실행의 `apply_mode_reason`은 `null`이거나 `{code, message}`이다. 코드는 `first_run_high_risk`(위험이 높은 정의가 닿는 소스의 첫 실행)와 `schedule_after_review`(일정이 `after_review`로 시작)다. 이유는 실행 기록의 `counts`(이미 `||`로만 합치는 jsonb)에 한 키로 두므로 마이그레이션이 없다. 이 변경 앞의 실행은 `null`이다. 웹의 실행 화면은 서버의 영어 `message`가 아니라 `code`에서 만든 한국어 문장을 보여 주고, 화면이 모르는 코드는 `message`를 그대로 보여 준다(`runs.test.ts`).
6. **안내를 고친다.** 서버 운영 안내서와 `api serve --help`가 서버는 입력 폴더(`-source-inbox`)에서 파일 소스를 읽고, 시크릿은 REST로도 다루고, 확인과 버리기 경로가 있음을 말한다. `ready`, `approval_requirements`, `apply_mode_reason`과 카탈로그 허용 목록도 적었다. `api serve --help`가 옛 문장을 더는 말하지 않음을 시험이 본다.
7. **서버가 있으면 명령줄도 제안으로 간다.** `ingest import`와 `model apply`는 서버를 지정하고(`-endpoint`, `PRAXIUM_ENDPOINT`, `-config`) `-data-dir`을 주지 않으면 REST로 보낸다. `ingest import`는 소스와 매핑을 **한 제안**(`POST /v1/branches` → `items:batch` → `:request-review`)으로 보낸다. 출력은 제안, 위험 등급, 모자란 승인을 말하고, 승인과 병합 전에는 아무것도 저장되지 않는다. 단계가 하나라도 틀리면 제안을 닫아 열린 채로 두지 않는다. **같은 변경을 다시 보내도 제안이 늘지 않는다.** 같은 사람이 같은 변경(같은 항목 종류와 이름, 같은 내용, 같은 기준 위; 새 항목은 보낼 때마다 번호가 달라서 번호는 비교하지 않는다)을 이미 검토 중이거나 승인된 제안으로 열어 두었다면(`definitions.Service.OpenTwin`), 제안을 만드는 경로가 새 초안을 닫고 그 제안을 `already_proposed: true`로 돌려준다. 단일 호출 경로(`POST /v1/proposals`, 항목별 쓰기, 저장된 질의, 조직 속성, 중복 결정)는 초안을 만든 뒤, 브랜치 경로는 `:request-review`에서 같은 일을 한다. 그래서 REST를 부르는 쪽도 같은 보호를 받는다. 다른 사람이거나 기준이 달라졌거나 이전 제안이 닫힌 뒤이면 새 제안이 열린다. 명령은 `already proposed: <번호>`와 아직 모자란 승인을 말한다. 시험은 REST 두 경로(`fpc_repeat_test.go`)와 두 명령(`defserver_test.go`)을 본다. 내용을 해시로 묶는 대신 항목마다 비교한 것은, 승인이 붙은 내용 해시에는 새 항목의 번호가 들어 있어 같은 변경이 같은 해시를 갖지 않기 때문이다.
8. **`model apply`가 서버로 가도 결과는 직접 쓸 때와 같다.** 파일의 오버레이마다 `POST`나 `PUT /v1/type-overlays`(번호는 서버가 준다)를 보내고, **파일에서 빠진 오버레이는 `DELETE /v1/type-overlays/{target_id}`로 지우는 제안**을 보낸다. 지우는 제안은 서버의 등급(오버레이 지우기는 R3: 승인 둘, 하나는 `admin`이면서 `approver`)과 승인을 그대로 거친다. 어느 매핑도 쓴 적이 없는 속성은 지우고, 쓴 적이 있는 속성을 빼는 것은 호환성을 깨는 변경이라 거절하는 판단도 직접 쓸 때와 같은 함수(`planOverlays`)가 서버 안에서 한다. 보내기 전에 서버가 파일의 모든 오버레이를 `:validate`로 검사하고 하나라도 거절하면 아무것도 보내지 않는다. 순서는 지우기가 먼저이고 그 뒤에 대상 id 순으로 만들거나 바꾼다. 대상 id 순은 직접 쓸 때 새 속성이 번호를 받는 순서라서, 같은 파일이 같은 번호를 받는다(번호가 파일의 순서를 따라 달라지는 것을 시험이 먼저 잡았다). 변경은 하나의 원자적 세트가 아니라 제안 여럿이므로 중간에 멈추면 일부가 저장돼 있을 수 있고, 같은 명령을 다시 하면 이미 저장된 것은 "바뀐 것이 없다"로 지나가고 나머지만 보낸다. 시험(`defserver_model_test.go`)은 **같은 파일을 다시 보내도 제안이 늘지 않는다(검증이 보았다).** 처음에는 오버레이 제안이 7의 보호를 받지 못했다. 보낼 때마다 새 속성이 새 번호를 받아 같은 변경이 서로 다른 내용으로 보였고, 세 번 보내면 제안이 셋 열리고 번호가 셋 몫 쓰였으며(`org.owner`가 100002가 아니라 100020), 먼저 연 제안이 병합 큐를 막았다. 번호는 승인하는 내용(문서와 해시)에 들어 있으므로 병합할 때 받게 하면 승인한 것과 다른 것이 저장된다. 그래서 병합 때로 미루지 않고 번호를 받는 곳에서 막았다. `planOverlays`가 새 속성의 번호를 정하기 전에 열린 브랜치가 이미 가진 같은 이름의 속성(같은 대상)을 찾아 그 번호를 다시 쓴다(`reuseOpenNumbers`). 같은 파일이면 내용이 열린 제안과 같아져서 7의 비교가 그것을 찾아 `already_proposed: true`로 돌려주고, 번호는 새로 쓰이지 않는다(원장은 열린 브랜치의 가장 큰 번호 위에서 이어 가므로 ADR-0232의 번호 규칙은 그대로다). 번호를 한 번 쓰고 다시 쓰지 않는 규칙과 부딪치지 않는 것은, 열린 제안의 번호를 쓰는 것이 같은 제안을 다시 말하는 것이기 때문이다. 시험은 명령(`TestDseApplyRunThreeTimesOverAServerLeavesOneProposal`)과 경로(`TestDseTheSameOverlaySentThreeTimesToTheRouteIsOneProposal`)가 세 번 보내도 열린 제안이 하나이고, 승인·병합한 뒤의 번호와 다음 번호가 폴더에 바로 쓸 때와 같음을 본다. 같은 두 파일(셋을 더하는 파일, 하나를 바꾸고 하나를 더하고 하나를 빼는 파일)을 폴더에 바로 쓴 결과와 서버로 보내 승인·병합한 결과가 저장된 조직 속성과 다음 번호까지 같음을 본다.
9. **서버가 맡은 폴더는 명령이 쓰지 않는다.** `-data-dir`로 폴더에 바로 쓰는 길은 처음 설치와 서버가 없는 기계를 위한 예외로만 남긴다. 서버(`api serve`, `local`)는 `-store-data-dir`의 폴더에 `SERVING` 파일을 열어 운영체제의 **공유** 잠금(`flock`)을 걸고 끝날 때까지 쥔다. 서로 다른 데이터베이스의 서버 둘이 한 폴더를 맡을 수 있어서(시험이 그렇게 시작한다) 서버끼리는 잠금을 나눠 쥔다. `SERVING`은 잠금만 있는 파일이고 서버는 아무것도 적지 않는다. 서버마다 자기 항목 파일 `SERVING.<프로세스 번호>.<순번>`을 만들어 프로세스 번호, 듣는 주소, 시작 시각을 JSON으로 적고 그 파일에 배타 잠금을 쥔다. 항목의 잠금이 잡혀 있으면 그 서버는 살아 있다. 서버가 끝나면 자기 항목만 지운다. 처음 방식은 파일 하나에 마지막에 쓴 서버의 기록을 두어서, 서버 둘이 한 폴더를 맡다가 나중 서버가 SIGTERM으로 끝나면 아직 사는 서버의 기록까지 비웠고 명령의 거절이 살아 있는 서버의 주소를 말하지 못했다. 정의를 폴더에 바로 쓰는 명령은 쓰기 전에 같은 파일에 **배타** 잠금을 걸어 본다. 서버가 하나라도 공유 잠금을 쥐고 있으면 명령은 잠금을 얻지 못한다.
   - 서버가 쥐고 있으면 쓰지 않고 거절한다. 거절은 폴더를 맡은 살아 있는 서버를 모두(프로세스 번호, 주소, 시작 시각) 말하고 할 일을 말한다: 서버를 지정하고 `-data-dir`을 빼라(`definitions revert`는 `POST /v1/definition-sets/{N}/restores`).
   - 서버가 없으면(잠금이 잡힌다) 쓰고, "폴더에 바로 썼다. 서버가 하는 위험 등급과 승인을 건너뛴다"고 말하고, 정의 감사자가 쓴 사람과 변경을 기록한다. 쓰는 동안 명령이 같은 잠금을 쥐어서 그 사이에 서버가 시작하지 못한다(서버는 몇 초 기다린 뒤 누가 쓰고 있는지 말하고 시작하지 않는다).
   - 서버가 죽거나 강제로 끝났으면 운영체제가 잠금을 이미 풀었다. 죽은 서버의 항목 파일이 남을 수 있지만 잠금이 없으니 안내일 뿐이다. 명령은 그런 항목을 지우고 "끝난 서버의 기록이 있지만 아무것도 쥐고 있지 않아 계속한다"고 알리고 쓴다. 영구히 막히는 일이 없다. 실제 프로세스를 죽여 시험했다(`servingguard_test.go`).
   - 잠금을 프로세스 종료와 함께 풀어 주지 않는 시스템(리눅스와 macOS가 아닌 곳)에서는 기록이 곧 주장이라, 서버가 없는 것을 확인한 사람이 파일을 지워야 하고 명령이 그렇게 말한다.
   - 서버는 한 폴더를 나눠 맡을 수 있고(공유 잠금), 서버가 하나라도 살아 있으면 명령은 쓰지 못한다. 명령이 쓰는 동안(배타 잠금)에 시작하는 서버는 10초쯤 기다린 뒤 누가 쓰고 있는지 말하고 시작하지 않는다. 같은 서버를 다시 시작할 때 끝나는 서버는 데이터베이스 잠금(ADR-0212)보다 먼저 이 표시를 놓는다.
   - **서버는 자기 파일을 지켜 본다.** 서버는 0.5초마다(파일 상태를 두 번 읽는 일이라 부담이 없다) `SERVING`과 자기 항목이 아직 처음 연 그 파일인지 본다. 사람이나 청소 도구가 지웠거나 다른 파일로 바꿔 놓았으면 서버는 파일을 다시 만들고 다시 잠그고 경고를 로그에 남긴다. 이 틈에도 명령은 서버의 항목이 잠겨 있어서 폴더를 얻지 못한다(명령은 `SERVING`의 잠금과 항목의 잠금을 둘 다 본다). 시험은 지움, 바꿔치기, 항목 지움을 모두 한다(`servingwatch_test.go`).
   - **시작하는 서버도 끝난 서버의 항목을 지운다.** 서버는 시작할 때 잠금을 쥔 프로세스가 없는 항목 파일을 지우고 로그에 남긴다(명령만 지우면 명령이 오래 돌지 않는 폴더에 항목이 쌓인다). 항목은 그 잠금을 쥔 쪽만 지우므로 살아 있는 서버의 항목은 지워지지 않는다. 동시에 시작한 서버가 막 만든 항목(만들었지만 잠그기 전)을 지울 수 있으므로, 서버는 잠근 뒤에 그 파일이 아직 제 이름의 파일인지 보고 아니면 다른 이름으로 다시 만든다(`TestSvwServersThatStartTogetherKeepTheirEntries`).
   - 직접 쓴 것이 없으면(`model apply`가 바뀐 것이 없다고 말하는 경우, `definitions revert -dry-run`) "폴더에 바로 썼다"고 말하지 않는다.
   - **왜 파일 잠금인가.** (가) 프로세스 번호 파일은 서버가 죽으면 남아 영구히 막거나, 번호가 다른 프로세스에 재사용되어 틀린다. (나) 기한이 있는 임대 파일은 서버가 죽은 뒤 기한까지 막고, 시계에 기대고, 산 서버가 갱신을 놓치면 풀린 것처럼 보인다. (다) 데이터베이스 어드바이저리 잠금은 이미 한 서버를 한 데이터베이스에 묶는 데 쓰지만(ADR-0212), 명령은 서버의 연결 문자열도 데이터베이스에 닿을 길도 없고, 막으려는 것은 데이터베이스가 아니라 폴더에 쓰는 일이다. 운영체제의 파일 잠금은 쓰려는 바로 그 폴더에 있고, 프로세스가 어떻게 끝나든 운영체제가 풀고, 시계도 번호 재사용도 필요 없다.
   - 같은 프로세스 안의 서버와 명령(시험이 서버와 명령을 한 프로세스에서 돌린다)은 두 번째 쓰는 사람이 아니므로 서로를 막지 않는다. 프로세스 번호가 기록과 같을 때만 그렇고, 다른 프로세스는 이 길로 지나가지 못한다.

10. **질의 실행기 시험의 변경을 이유와 함께 적는다.** `queryexec`의 기존 시험 몇 개(`exec_test.go`, `graph_test.go`)는 DB 자체의 사실(DB 역할, 읽기 전용 트랜잭션, 서버 설정, 연결 번호)을 묻는 질의를 보냈다. 이 질의들은 4의 허용 목록이 화면에서 거절하는 이름(`current_user`, `current_setting`, `pg_*`)을 쓰므로 화면 앞에서 멈춘다. 이 시험들의 목적은 **DB 층**이 읽기 전용, 역할, 시간 제한을 지키는지 보는 것이다. 그래서 화면을 거치지 않고 실행기에 바로 묻는 경로(`w.raw`)로 바꿨다. 화면은 따로 시험한다(`screen_system_test.go`, `catalog_test.go`: 거절하는 열여섯 가지 카탈로그 질의와 허용하는 질의). 바꾼 시험에서 **화면 수준의 단언은 하나도 없어지지 않았다**: 질의 문장, 기대하는 값, 거절 코드를 확인하는 `Equal`과 `Contains`를 하나도 지우거나 느슨하게 하지 않았다. 바뀐 것은 질의가 지나가는 경로뿐이며, 화면이 거절하는 질의를 화면에 보내 거절당하는 것을 보는 단언은 화면 시험에 새로 있다. 저장한 질의의 계획 설정을 확인하는 시험(`savedquery`)은 화면을 그대로 거친다. `current_setting('work_mem')` 같은 설정 읽기를 이 시험이 쓰므로, 4가 질의 실행 자신의 설정 여섯 개를 글자 그대로 이름으로 읽을 때만 허용한다.

### 질의 화면(`Screen`)을 거치는 길

| 길 | 화면을 부르는 곳 |
|---|---|
| 임의 질의, 저장한 질의의 실행(REST, MCP) | 실행기 `queryexec`의 `Execute`(실행마다 `CheckSchemas`가 질의 스키마의 등급과 세트도 본다) |
| 저장한 질의를 저장할 때의 검사 | `savedquery`의 `document.go`(이름 있는 문장마다) |
| 간선 정의의 문장 | `savedquery`의 `edges.go`(저장할 때의 검사, 그리고 뷰를 만들 때. 거절되면 그 간선은 쓸 수 없음으로 표시된다) |

세 길 모두 같은 `Screen`이라 허용 목록이 하나다. 화면을 지나지 않는 SQL이 이 길들 밖에 새로 생기면 이 표에 더해야 한다.

### 정의를 폴더에 바로 쓰는 명령의 목록

`openDefinitionsDisk(…, false)`와 정의 서비스의 쓰기(`proposeOnce`, `Restore`)를 부르는 곳을 모두 찾아 아래에 적었다. 정의나 모델을 폴더에 바로 쓰는 명령은 이 넷뿐이다.

| 명령 | 쓰는 것 | 서버가 맡은 폴더에서 | 서버로 가는 길 |
|---|---|---|---|
| `ingest import -data-dir` | 소스와 매핑 | 거절(이 결정) | `ingest import -endpoint`: 한 제안 |
| `ingest run -data-dir -source -mapping` | 두 문서를 실행 전에 저장(`ingest import`와 같은 함수) | 거절(같은 함수) | 서버의 `POST /v1/source-definitions`와 `/v1/mapping-definitions` |
| `model apply -data-dir` | 조직 속성 | 거절 | `model apply -endpoint`: 오버레이마다 제안, 빠진 것은 지우는 제안 |
| `definitions revert -data-dir` | 이전 세트의 내용으로 새 세트 | 거절 | `POST /v1/definition-sets/{N}/restores` |

쓰지 않아 막지 않는 것은 다음과 같다. 읽기: `model check`, `show`, `export`, `history`, `definitions history`, `definitions status`, `definitions revert -dry-run`, `ingest inspect`. 서버 안의 쓰기: 저장한 질의, 정의 항목의 REST 경로(이미 제안을 거친다). 정의가 아닌 것: `secret put`, `rotate`, `retire`, `delete`, `set-scope`, `set-hosts`, `webhook-*`는 시크릿 저장소를 바꾼다. 시크릿은 값이지 정의가 아니고 제안으로 승인하는 길이 없으며(`POST /v1/secrets`가 따로 있다), 서버는 실행마다 새로 읽으므로 서버가 도는 동안의 쓰기가 뜻이 있다. `admin bootstrap`과 `issue-token`은 사용자와 토큰을, `ingest init`은 안내용 파일을 쓴다. 이 셋도 정의가 아니라서 이 결정의 범위 밖이다.

## 이유

- 1과 2는 사람이 REST만으로 일을 끝낼 수 있어야 한다는 원칙의 일이다. 막힌 사람이 무엇을 해야 하는지 응답이 말하지 못하면 규칙이 옳아도 쓸 수 없다.
- 3은 쿠버네티스가 준비 상태로 트래픽을 보내므로, DB가 내려간 서버가 200을 말하면 사용자가 오류를 받는다. 살아 있음(`live`)과 준비됨(`ready`)을 나눈 까닭이 이것이다.
- 4는 거부 목록이 낱말이 하나 빠지면 뚫리기 때문이다. 이름의 영역(접두어)을 막고 되는 것만 열면 새 PostgreSQL이 카탈로그 함수를 더해도 막힌 채다.
- 5는 사람이 "자동"으로 시작했는데 확인을 기다리는 것을 이유 없이 보면 고장으로 읽기 때문이다.
- 7은 승인이 있는 흐름을 하나로 두려는 ADR-0245의 연장이다. 서버가 있는데 명령줄이 우회로가 되면 위험 등급과 승인이 있는 의미가 줄어든다.

## 하지 않은 일과 기각한 대안

- **`admin`에게 승인 능력을 주기**(2): 직무 분리가 무너진다. R3의 두 번째 승인이 `admin`이어야 하는 규칙도 `admin`이 혼자 승인할 수 있게 되면 뜻이 없어진다.
- **R3의 요건을 낮추기**(2): 규칙을 바꾸는 것이고 이 결정의 범위가 아니다.
- **제안에 KG를 기록하기**(1): 제안 표를 바꾸고 마이그레이션이 필요하며, 한 제안이 한 KG에만 속한다는 새 뜻이 생긴다. 후보가 있는 KG를 찾는 것으로 충분하다.
- **호출마다 DB에 묻기**(3): 인증 없는 경로가 DB 부하를 키운다. **`live`에 합치기**: 재시작 폭풍을 만든다.
- **DB에서 카탈로그 권한을 회수하기**(4): 이미 강화된 DB를 올릴 때 강화 검사(`CheckHardened`)가 깨지고, 뷰가 호출자의 권한으로 함수를 부른다. 서버의 로그인을 비슈퍼유저로 강제하는 것은 운영 변경이라 따로 다룬다. 카탈로그 질의는 공유 공격 목록(`attacks()`, "DB만으로 모든 공격을 막는다")에 넣지 않았다. 이 목록은 DB가 혼자 막는 것을 확인하는 시험이고 카탈로그는 DB가 막지 않기 때문이다. 화면 시험과 실행기 시험으로 따로 본다.
- **새 열이나 표로 `apply_mode_reason`을 두기**(5): 마이그레이션이 필요하고 값이 둘뿐이다.
- **직접 쓰기를 없애기**(7, 9): 처음 설치가 불가능해진다. 서버가 쓸 정의를 처음 만드는 것이 이 명령이다. 그래서 서버가 없을 때만 직접 쓰기를 열어 둔다. **`-endpoint`를 주면 언제나 REST**: `-data-dir`과 `-endpoint`를 함께 주는 흐름은 서버가 그 폴더를 맡지 않았을 때(서버가 다른 기계에서 같은 폴더를 읽을 때)는 그대로 쓴다. 서버가 맡은 폴더이면 9가 거절한다.
- **`model apply`의 변경을 한 제안으로 묶기**(8): 제안은 항목 단위의 변경 묶음이고 새 속성의 번호와 폐기 판단은 서버가 항목마다 한다(`planOverlays`). 클라이언트가 한 제안으로 묶으려면 번호와 판단을 클라이언트가 해야 하는데, 그러면 직접 쓰기와 서버 쓰기에 판단이 두 벌이 된다. 원자성보다 판단이 한 곳에 있는 것을 택했다.
- **프로세스 번호 파일, 기한이 있는 임대, 데이터베이스 잠금으로 서버를 알아보기**(9): 위 근거를 본다. **서버끼리도 배타 잠금으로 막기**: 서로 다른 데이터베이스의 서버가 한 폴더를 나눠 맡는 기존 사용(시험이 그렇게 시작한다)이 깨진다. 명령을 막는 데는 공유 잠금으로 충분하다.
- **서버 없이 폴더만 쓰는 사람을 막기**(9): 서버가 없는 기계에서 폴더에 쓰는 것을 막을 방법이 없다. 폴더에 쓸 수 있다는 것이 곧 서버를 시작할 수 있다는 것이다. 막으려는 것은 서버가 도는 폴더를 서버 몰래 바꾸는 일이다.

## 한계

- 9의 막이 알아보는 것은 **이 기계의 폴더를 맡은 서버**다. 서버가 복사본이나 다른 기계의 공유 디스크 위의 폴더를 읽으면 표시를 볼 수 없다. 폴더에 쓸 수 있는 사람이 서버를 멈춘 사이에 쓰는 일, 명령이 아닌 도구로 정의 파일을 고치는 일은 막지 않는다. `SERVING`이나 서버의 항목을 지우거나 바꾸는 일은 서버가 0.5초 안에 알아채 다시 만든다. **남는 틈은 그 0.5초다.** 파일을 지운 뒤 서버가 다시 만들기 전에 시작한 명령은 폴더를 얻는다. 폴더에는 방금까지 서버가 돌았다는 것을 믿을 만하게 알려 주는 표시가 없고(표시를 남겨도 같은 도구가 지운다), 명령이 서버의 주소로 물어볼 수도 없어서(명령은 그 서버를 모른다) 이 경우를 서버가 없는 폴더와 구별하지 못한다. 그래서 막지 않고 한계로 적는다. 이런 일은 폴더의 쓰기 권한을 운영자가 다루는 것으로 막는다. 이 결정은 길을 숨기지 않고 출력과 감사 기록으로 남긴다. 서버가 쥔 `SERVING`이 잠기는 동안 서버를 시작하려는 명령은 몇 초 기다린다.
- 8은 원자적이지 않다. 지우기가 R3라서 승인을 기다리는 동안 다른 변경이 이미 병합돼 있을 수 있다. 파일이 그리는 최종 상태는 모든 제안이 병합되어야 이뤄진다.
- 쓰기 중인 명령과 시작하는 서버가 겹치면 서버가 10초쯤 기다리다 시작하지 않는다.
- 4의 화면은 낱말을 읽는 검사라서 SQL 문법을 모두 아는 것이 아니다. 목록은 허용 쪽이라 모르는 문법은 거절로 기울지만, 그래서 정당한 질의가 거절되는 일은 있을 수 있고 그때 이름과 문서 위치를 말한다. DB 역할이 마지막 방어선이고 화면은 보이는 것을 줄이는 한 겹이다.
- 3의 물음은 한 번에 한 번이라 DB가 느리면 2초까지 `ready`가 늦다.

## 결과

- 계약: 응답의 `approval_requirements`(제안과 변경의 응답, 필수, `null` 가능)와 실행의 `apply_mode_reason`(필수, `null` 가능)을 더했다. 응답에 필드를 더하는 것이라 호출하는 쪽을 깨지 않는다. `permission.role_missing`의 `params`에 `held_roles`를 더했다. 변경의 응답과 검토 요청의 응답에 `already_proposed`(참일 때만 있는 필드)를 더했다. 웹 클라이언트를 다시 만들었다.
- 마이그레이션은 없다.
- 요구사항 REQ-1840~1859를 더했다(1840~1841, 1846~1848, 1850, 1852, 1854~1857 정의, 1842, 1845, 1851, 1858 운영, 1843, 1849, 1853 질의, 1844, 1859 수집). 1853은 질의 화면의 거짓 거절을 줄이는 것, 1854는 읽을 수 없는 KG의 제안을 숨기는 것, 1855는 거절의 모양, 1856은 같은 변경을 다시 보내도 제안이 늘지 않는 것, 1857은 시작하는 서버가 끝난 서버의 항목을 지우는 것, 1858은 준비 상태 로그, 1859는 웹의 한국어 이유다. 1847은 `model apply`의 서버 경로가 직접 쓰기와 같은 결과를 내는 것, 1848은 서버가 맡은 폴더를 명령이 쓰지 않는 것, 1849는 질의 화면의 허용 목록, 1850은 승인 요건과 강제가 한 규칙표에서 나오는 것, 1851은 준비 상태의 2초, 1852는 서버의 항목과 다시 만들기다.
- 데이터 폴더에 `SERVING` 파일과 서버마다 `SERVING.<프로세스 번호>.<순번>` 항목이 생긴다(항목은 서버가 도는 동안만 있다). 계약에는 제안의 `approval_requirements`에 `role_sets`를 더했다(필드를 더하는 것이라 호출하는 쪽을 깨지 않는다).
- 서버 운영 안내서, 설치 안내서, 조직 속성 안내서, 정의의 이력과 업그레이드 안내서의 `kubectl exec ... -data-dir` 예를 서버에 제안으로 보내는 명령으로 고쳤다. `api serve --help`와 각 명령의 도움말도 같다.
