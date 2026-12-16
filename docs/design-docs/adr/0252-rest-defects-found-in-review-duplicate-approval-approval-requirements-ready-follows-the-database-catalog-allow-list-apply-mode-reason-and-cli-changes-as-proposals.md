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
touches_protected:
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-ingestion.md
updates_docs:
  - docs/guides/operate-the-server.md
  - docs/design-docs/access-control.md
  - docs/design-docs/query-execution.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
decision_hash: cb96b23474da3484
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
7. `praxium ingest import`와 `praxium model apply`는 서버가 있어도 정의 폴더에 바로 쓰고 제안을 한 번에 승인해 병합한다(`solo`). 위험 등급도 다른 사람의 승인도 건너뛴다.

## 결정

1. **승인 관문은 경로가 아니라 행에서 KG를 찾는다.** 제안은 KG를 기록하지 않는다. 결정 행의 근거 후보(`EvidenceRef`)를 가진 KG를 찾고(`kgread.Service.DecisionKG`), 없으면 `main`을 쓴다. ADR-0242가 "승인 관문은 `main` KG로 판단한다"고 한 것과 같다. 승인자가 두 객체를 읽을 수 있어야 한다는 규칙은 그대로다. 같은 변경에서 후보부터 분리까지 HTTP 호출만으로 가는 시험(`dupflow_test.go`)을 더했다. 옛 코드로 돌리면 이 시험이 같은 404에서 멈춘다.
2. **승인 규칙은 그대로 두고 드러낸다.** 선택지는 둘이었다. (가) `admin`에게 승인 능력을 준다. (나) 규칙을 두고 무엇이 모자란지 말한다. 접근 제어 문서는 역할이 서로를 포함하지 않는다고 하고, 승인 능력은 `approver`(조직 표준 타입은 `model_steward`)에게만 있다. `admin`에게 능력을 주면 설정을 바꾸는 사람이 승인도 하게 되어 직무 분리가 무너지므로 (나)를 택했다. 제안의 응답 `risk.approval_requirements`는 `complete`, 요건 `required[]`(`id`, `count`, `capability`, `any_of_roles`, `satisfied`, `satisfied_by[]`), 모자란 것 `missing[]`(`requirement`, `count`, `message`)를 말한다. 승인할 수 없는 호출자의 403 `permission.role_missing`은 가진 역할 `held_roles`, 필요한 능력 `ability`와 역할 `required`, 할 일 `message`를 더한다. `admin`이면 "`admin`만으로는 승인하지 못한다. `approver`를 `POST /v1/grants`로 준다"고 말한다. 접근 제어 문서에는 "R3의 `admin` 승인은 `admin`과 `approver`를 함께 가진 사람이 한다"를 글로 적었다.
3. **준비 상태는 DB를 따른다.** `ready`는 종료 중이 아니면 KG 저장소에 읽기 역할로 `SELECT 1`을 묻는다. 답이 없으면 503 `server.unavailable`, `params.reason`은 `store_unreachable`이다. 이 경로는 인증이 없어서 호출이 몰리면 DB에 그대로 번지므로, 물음은 한 번에 2초 안에 끝나고 결과는 1초 동안 재사용한다. 저장소가 이 물음을 갖지 않는 구현(메모리)은 준비된 것으로 본다.
4. **질의 화면의 서버 카탈로그 검사를 허용 목록으로 바꾼다.** 접두어 `pg_`의 이름과 `information_schema`는 거절하고, 값의 모양만 알려 주는 다섯 함수(`pg_typeof`, `pg_size_pretty`, `pg_column_size`, `pg_input_is_valid`, `pg_input_error_info`)만 허용한다. 서버 정보를 주는 함수와 말(`version`, `current_setting`(질의 실행 자신의 설정 여섯 개를 글자 그대로 이름으로 읽을 때만 허용한다. 저장한 질의의 계획 설정을 확인하는 시험이 쓴다), `current_database`, `current_schema(s)`, `current_user`, `session_user`, `has_*`, `to_reg*`, `inet_server_*`, `reg*` 타입 같은 것)도 거절한다. 이 화면은 낱말 검사이고 마지막 방어선이 아니다. 마지막 방어선은 등급마다 `SET LOCAL ROLE`로 낮춘 DB 역할과 읽기 전용 트랜잭션이다. 시험은 서버의 로그인이 슈퍼유저인 DB에서 모든 등급이 열여섯 가지 카탈로그 질의를 거절당하고 거절만큼 감사가 남는지, 보통 질의는 그대로 도는지 본다.
5. **자동 적용이 확인 대기가 된 이유를 말한다.** 실행의 `apply_mode_reason`은 `null`이거나 `{code, message}`이다. 코드는 `first_run_high_risk`(위험이 높은 정의가 닿는 소스의 첫 실행)와 `schedule_after_review`(일정이 `after_review`로 시작)다. 이유는 실행 기록의 `counts`(이미 `||`로만 합치는 jsonb)에 한 키로 두므로 마이그레이션이 없다. 이 변경 앞의 실행은 `null`이다.
6. **안내를 고친다.** 서버 운영 안내서와 `api serve --help`가 서버는 입력 폴더(`-source-inbox`)에서 파일 소스를 읽고, 시크릿은 REST로도 다루고, 확인과 버리기 경로가 있음을 말한다. `ready`, `approval_requirements`, `apply_mode_reason`과 카탈로그 허용 목록도 적었다. `api serve --help`가 옛 문장을 더는 말하지 않음을 시험이 본다.
7. **서버가 있으면 명령줄도 제안으로 간다.** `ingest import`와 `model apply`는 서버를 지정하고(`-endpoint`, `PRAXIUM_ENDPOINT`, `-config`) `-data-dir`을 주지 않으면 REST로 보낸다. `ingest import`는 소스와 매핑을 **한 제안**(`POST /v1/branches` → `items:batch` → `:request-review`)으로, `model apply`는 파일의 오버레이마다 `POST`나 `PUT /v1/type-overlays`(번호는 서버가 준다)로 보낸다. 출력은 제안, 위험 등급, 모자란 승인을 말하고, 승인과 병합 전에는 아무것도 저장되지 않는다. 단계가 하나라도 틀리면 제안을 닫아 열린 채로 두지 않는다. **`-data-dir`을 주면 예전처럼 폴더에 직접 쓴다.** 이것이 오프라인과 처음 설치의 예외다: 처음 설치에는 서버도 승인할 사람도 없고, 서버가 쓸 정의를 만드는 것이 이 명령이다. 직접 쓰기는 등급과 다른 사람의 승인을 건너뛴다고 출력이 말하고, 정의 감사자(`LogDefinitionsAuditor`, `audit: true` 로그 줄)가 쓴 사람과 변경을 기록한다.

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
- **직접 쓰기를 없애기**(7): 처음 설치가 불가능해진다. **`-endpoint`를 주면 언제나 REST**: `-data-dir`과 `-endpoint`를 함께 주는 기존 흐름(서버가 같은 폴더를 따라가는 배포, 폴더를 읽는 PostgreSQL 서버)이 깨진다. 그 흐름은 `-data-dir`이 있으면 그대로이고 서버를 다시 읽게 하는 요청도 그대로다.
- `model apply`가 서버로 갈 때 파일에서 빠진 오버레이를 지우는 일은 하지 않았다. 지움은 제안이 따로 있어야 하고 `DELETE /v1/type-overlays/{target_id}`가 그 길이다. 출력이 그렇게 말한다.

## 한계

- 7의 예외는 **우회로가 남는다**: `-data-dir`을 줄 수 있는 사람은 승인 없이 정의 폴더에 쓸 수 있다. 이 결정은 그 길을 숨기지 않고(출력과 감사) 서버 운영자가 폴더의 쓰기 권한을 다룬다고 본다. 쓰기 권한 통제는 이 결정으로 막지 않는다.
- 4의 화면은 낱말 검사라서 새로운 이름 짓기로 피하려는 시도가 있을 수 있다. 그래서 DB 역할이 마지막 방어선이고 화면은 보이는 것을 줄이는 한 겹이다.
- 3의 물음은 한 번에 한 번이라 DB가 느리면 2초까지 `ready`가 늦다.

## 결과

- 계약: 응답의 `approval_requirements`(제안과 변경의 응답, 필수, `null` 가능)와 실행의 `apply_mode_reason`(필수, `null` 가능)을 더했다. 응답에 필드를 더하는 것이라 호출하는 쪽을 깨지 않는다. `permission.role_missing`의 `params`에 `held_roles`를 더했다. 웹 클라이언트를 다시 만들었다.
- 마이그레이션은 없다.
- 요구사항 REQ-1840~1846을 더했다(1840~1841, 1846 정의, 1842와 1845 운영, 1843 질의, 1844 수집).
