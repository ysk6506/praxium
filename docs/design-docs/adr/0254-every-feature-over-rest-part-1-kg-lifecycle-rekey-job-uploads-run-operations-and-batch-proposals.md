---
title: ADR-0254 제품의 기능은 REST만으로 끝까지 된다 (1부) - KG 만들기와 지우기, 해시 키 옮기기 작업, 파일 올리기, 실행 다루기, 모델 변경 묶음 제안
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/rst_e2e_pg_test.go
  - backend/cmd/praxium/rst_model_batch_test.go
  - backend/cmd/praxium/rst_graphcancel_test.go
  - backend/cmd/praxium/rst_rekey_pg_test.go
  - backend/cmd/praxium/rst_deletecopy_pg_test.go
  - backend/cmd/praxium/rst_breaker_pg_test.go
  - backend/cmd/praxium/rst_runs_pg_test.go
  - backend/internal/httpapi/ingestrest_actions_test.go
  - backend/internal/httpapi/kgadmin_actions_test.go
  - backend/internal/httpapi/wording_test.go
  - backend/internal/ingest/flw_end_test.go
  - backend/internal/pgingest/rst_kgadmin_test.go
  - backend/internal/pgingest/rcl_test.go
  - backend/internal/filesource/pages_scale_test.go
  - apps/web/src/rst-screen.test.tsx
touches_protected:
  - docs/product-specs/requirements-operations.md
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0252-rest-defects-found-in-review-duplicate-approval-approval-requirements-ready-follows-the-database-catalog-allow-list-apply-mode-reason-and-cli-changes-as-proposals.md
updates_docs:
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/design-docs/access-control.md
  - docs/design-docs/kg-operations.md
  - docs/guides/operate-the-server.md
  - docs/guides/org-model.md
amends:
  - adr: "0252"
    what: "`model apply`가 서버로 갈 때 오버레이마다 제안 하나가 아니라 파일 전체가 제안 하나(묶음)이다. 지우기와 만들기가 한 제안에 있어 위험 등급은 가장 높은 것이고 승인은 한 번이다"
decision_hash: 31e1929ba45f1fb9
---
# ADR-0254 제품의 기능은 REST만으로 끝까지 된다 (1부)

## 맥락

제품이 지원하는 기능은 REST로 끝까지 되어야 한다. 사람과 에이전트와 다른 시스템이 같은 길을 쓰고, 명령줄과 화면은 그 길의 겉모습이다. 지금은 그렇지 않은 곳이 있다. 서버를 띄운 기계에 들어가 명령을 쳐야 하거나, 서버가 읽는 폴더에 파일을 놓아야 하는 일들이다. 이 결정은 그 가운데 KG와 실행과 모델 변경에 관한 것을 모은다(1부). 접근 제어, 받는 웹훅 키, 호환 정보, 원본 레코드는 2부이다.

1. **KG를 만들고 지울 길이 없다.** KG `main`은 첫 실행이 만들고, 다른 KG를 만드는 길은 없다. 지우는 길도 없다(저장소에는 여러 단계로 나뉜 안전한 삭제가 있지만 호출하는 곳이 없다). 그래서 소스를 정의해도 "빈 KG를 만들고 시험해 보기"가 REST로 되지 않는다.
2. **해시 키 옮기기(rekey)는 명령줄뿐이다.** `praxium ingest rekey`가 데이터베이스를 직접 열어 임차권을 잡고 행을 다시 쓴다. 서버가 떠 있어도, 서버 기계에 들어가지 못해도 할 수 없다. 오래 걸리는 일인데 상태도 취소도 없다.
3. **그래프 저장소로 다시 적재하는 일을 멈출 수 없다.** `POST /v1/kgs/{kg}/graph-store:rebuild`는 시작만 있다.
4. **파일 소스에 파일을 넣는 길이 서버의 입력 폴더에 직접 복사하는 것뿐이다.** 소스 탐색은 파일 소스의 표본을 보이지도 못한다.
5. **트라이얼은 후보 정의가 꼭 있어야 한다.** 저장된 소스를 그대로 시험해 보고 싶을 때에도 정의를 본문에 실어야 한다.
6. **실행을 다룰 길이 모자라다.** 같은 실행을 다시 하는 길, 소스를 잠시 멈추고 다시 켜는 길, 연달아 실패해 열린 차단기를 푸는 길이 없다.
7. **`model apply`가 서버로 갈 때 오버레이마다 제안 하나**(ADR-0252 결정 8)다. 한 번에 원자적이지 않고, 승인이 여러 번이며, 일부만 승인되면 모델이 어긋난다.

## 결정

### 결정 1. KG 만들기: `POST /v1/kgs`

본문 `{name, role}`로 빈 KG를 만든다. `role`은 `production`, `test`, `candidate`이고 꼭 보낸다. `production`은 이름이 `main`이어야 하고, 나머지는 소문자·숫자·`_`·`-`로 1~63자이며 소문자나 숫자로 시작하고 `main`이 아니다. 틀리면 `422`와 필드별 오류, 이름이 겹치면 `409`이다(`main`은 `production`인 KG가 이미 있을 때만 겹친다. 다른 KG가 있어도 `main`을 만들 수 있다). 응답은 `201`과 `Location: /v1/kgs/{id}`, 본문은 KG 자원(ADR-0253)이다. 만든 KG는 해시 키 세대 2를 곧바로 받는다(설치의 해시 키가 있어야 하고 없으면 서버가 만든다, ADR-0244). **빈 KG에서 곧바로 트라이얼을 할 수 있다**(결정 5). `admin`만 만든다(새 능력 `manage_kgs`, 접근 제어 문서 4절의 표). 만들기, 지우기 요청, 해시 키 옮기기와 그 취소에서 역할이 없어 `403`이 나면 `params.ability`는 `manage_kgs`이다. PostgreSQL 저장소가 아니면 `503 server.feature_disabled`이다. 감사 기록에 `kg_created`를 남긴다.

KG 목록과 단건은 `hash_key`(`generation`, `needs_rekey`)와 `deletion`(지우기 요청이 열려 있으면 `id`와 `state`, 없으면 null)을 더 말한다. 상태(`state`)는 전부터 있던 필드이다. KG의 읽기는 `meta.allowed_actions`에 전부터 있던 `edit`에 더해 `delete`(지우기 요청), `rekey`(해시 키 옮기기), `graph_store_cancel`(도는 전체 복사 멈추기)을 말한다. 각각 역할(`manage_kgs`, 복사 멈추기는 `admin`과 `operator`)과 상태를 길이 판단하는 같은 검사로 따진다: 끝나지 않은 실행이나 열린 요청이나 도는 작업이 있으면 `delete`와 `rekey`는 `allowed: false`(`conflict.state`)이다.

### 결정 2. KG 지우기: 요청, 승인, 곧바로 실제 삭제

`DELETE /v1/kgs/{kg}`는 **지우기 요청**만 만들고 아무것도 지우지 않는다. 요청에는 `If-Match`(호출자가 읽은 KG의 ETag, 없으면 428, 다르면 412)와 질의 문자열 `confirm`(KG의 이름. 다르면 `400 invalid_input.param_invalid`)이 필요하고 `reason`(이유)은 고른다. `admin`만 요청한다. 요청이 만들어지면 `202`, `Location: /v1/kg-deletions/{deletion_id}`이다. 같은 KG에 열린 요청이 있거나 KG에 열린 실행이 있으면 `409`이다(수집이 끝난 뒤에 다시 요청한다).

**요청과 실행이 겹칠 때는 승인하는 때에 다시 본다.** 요청을 만든 뒤에 시작한 실행이 있을 수 있으므로, 요건을 채워 삭제를 시작하게 되는 승인(요건이 모자란 첫 승인은 기록만 하므로 아니다)은 그 KG에 끝나지 않은 실행이 있거나 해시 키 옮기기 작업이 돌고 있으면 `409`이다. 문장이 실행의 번호와 길을 말한다(실행을 취소하거나 끝나기를 기다린 뒤, 옮기기는 끝나기를 기다리거나 멈춘 뒤 다시 승인한다). 승인한 뒤에는 그 KG에 새 실행을 시작하지 않는다. 삭제가 KG를 가리기 전, 곧 그래프 저장소의 복사본을 지우는 동안은 `409`(`params.reason: deleting`)이고, 삭제가 KG를 가린 뒤에는 그 KG가 없는 것과 같아서 읽기도 실행 시작도 `404`이다(이때 `deleting`이라는 이유는 나오지 않는다). 이 방식을 택한 까닭은 요청에서 승인까지 몇 시간이 걸릴 수 있어 요청 때만 보면 늦게 시작한 실행이 삭제와 부딪치기 때문이고, 승인을 막는 대신 실행을 막는 길(요청이 열린 동안 새 실행 거절)은 승인되지 않을 요청이 KG를 오래 잠그므로 쓰지 않았다. 요청의 읽기는 `approve`를 이 검사까지 따져서 말한다: 요청한 사람, 이미 승인한 사람, 승인 역할이 없는 사람, 승인하면 삭제가 시작되는데 끝나지 않은 실행이나 도는 옮기기 작업이 있는 경우에는 `allowed: false`이다.

지우기는 **위험 등급 R3**이다(되돌릴 수 없고 모든 소비자에게 닿는다). 승인 요건은 정의의 제안과 같은 규칙표이다(`proposalcheck.NeedOf`): 사람 둘이고 그 가운데 하나는 `admin`과 `approver`를 함께 가진 사람이다(ADR-0252). 요청한 사람은 승인할 수 없고(`solo_approval`을 켠 시험 배포만 한 번의 승인으로 충분하다), 한 사람이 두 번 승인하지도 못한다. 요청의 응답은 제안과 같은 모양의 `approval_requirements`(요건, 채운 것, 모자란 것)를 준다.

| 경로 | 하는 일 |
|---|---|
| `GET /v1/kg-deletions`, `GET /v1/kg-deletions/{deletion_id}` | 요청의 목록과 하나. 번호는 `KD-000001`. 상태 `awaiting_approval`, `deleting`, `deleted`, `canceled`, `failed` |
| `POST /v1/kg-deletions/{deletion_id}:approve` | 승인한다(`approver`, `model_steward`, `admin`). 요건이 아직 모자라면 `200`, 채워져 삭제가 시작되면 `202` |
| `POST /v1/kg-deletions/{deletion_id}:cancel` | 승인 전에 요청을 거둔다(`admin`). 거두면 KG는 그대로이고 새 요청을 만들 수 있다 |
| `POST /v1/kg-deletions/{deletion_id}:retry` | 실패한 삭제를 이미 받은 승인으로 다시 한다(`admin`, 본문 `leave_graph_copy`). `202`로 요청이 `deleting`이 되고 삭제는 뒤에서 돈다. 실패하지 않은 요청은 409 |

**곧바로 삭제하고 보존 기간을 두지 않는다.** 보존 기간 뒤 삭제와 곧바로 삭제 가운데 곧바로를 택했다. 이유는 다섯 가지이다. (가) 숙고는 되돌릴 수 있는 앞쪽에 있다: 이름 확인, ETag, 사람 둘의 승인, 승인 전의 취소. 보존 기간은 되돌릴 수 없는 일 뒤에 숙고를 두는 것이라 앞쪽의 장치를 약하게 만든다. (나) KG는 소스에서 다시 만들 수 있는 파생물이다. 정의, 소스, 시크릿은 KG 밖에 있고 지워지지 않는다. (다) 지우려는 이유가 값의 폐기(민감한 값이 들어 있음)일 때 보존 기간은 그 값을 더 오래 두는 것이다. (라) 보존하려면 닫힌 KG를 읽기 전용으로 두고 되살리는 길과 기간이 지나면 치우는 일꾼을 더 만들어야 하는데, 되살리는 길은 데이터베이스의 백업과 시점 복구가 이미 하는 일이다(`postgres-operations.md`). (마) 삭제는 저장소에 이미 있는 여러 단계의 안전한 삭제(`pgstore.DeleteKG`)를 쓴다: 첫 단계에서 KG가 닫히고(읽기, 쓰기, 수집 거절) 중간에 서버가 죽어도 시작할 때 이어서 끝낸다. 그래프 저장소에 복사본이 있으면 KG보다 먼저 그것을 지운다. 복사본을 지우지 못하면 아래처럼 삭제를 멈춘다.

**그래프 저장소의 복사본을 못 지우면 조용히 넘기지 않는다.** 처음에는 복사본을 못 지워도 삭제를 계속하기로 했으나, 그러면 지운 KG의 값이 복사본으로 남는데 아무도 모른다. 그래서 복사본을 못 지우면 **KG를 지우지 않고 멈춘다.** 요청은 `failed`가 되고 `error.code`는 `graph_store.copy_not_removed`, `error.message`는 원인(`ingest.CleanCause`로 비밀의 모양을 뺀 글)과 할 일(저장소가 답하면 다시 하거나, 복사본을 두고 지우거나)을 말하며, 요청의 `graph_store_copy`가 `{state: "not_removed", name: <복사본의 이름>}`이다. KG는 그대로 읽고 쓸 수 있다(삭제의 첫 단계가 KG를 닫기 전에 멈춘다). 다시 하는 길은 `:retry`이다: 이미 받은 승인으로 같은 삭제를 다시 하고(승인을 새로 받지 않는다), 저장소가 답하면 복사본과 KG가 지워진다(`graph_store_copy.state`가 `removed`). 저장소를 기다릴 수 없으면 본문 `{"leave_graph_copy": true}`로 다시 한다: 복사본을 두고 KG만 지우고, 요청의 `graph_store_copy`가 `{state: "left", name}`이라 그래프 저장소의 운영자가 그 이름의 그래프를 직접 지울 수 있다. 복사본이 없는 KG는 `none`이다. 삭제의 끝마다 감사 기록에 `kg_deletion_ended`(행위자는 서버, 대상은 KG, 결과는 `ok`나 `failed`, 자세한 내용에 `deletion_id`, `state`, `graph_copy`, `graph_name`, 실패면 `error_code`와 비밀을 뺀 `cause`)가 남고, `:retry`는 `kg_deletion_retried`(`leave_graph_copy`)를 남긴다. 서버가 삭제 도중 멈췄다 다시 뜨면 `deleting`인 요청을 이어서 하되 복사본은 두지 않는다(`leave_graph_copy`는 한 번의 호출에서만 뜻이 있다).

삭제 도중 실행이 시작되면(요청 뒤에 열렸다면) 삭제는 충돌 코드로 `failed`가 되고 요청은 닫힌다. 실행을 기다리거나 취소하고 다시 요청한다. 감사 기록에 `kg_deletion_requested`, `kg_deletion_approved`, `kg_deletion_canceled`를 남기고 값은 싣지 않는다. 삭제의 끝(성공, 실패)은 요청 자원의 `state`, `ended_at`, `error`가 말한다.

### 결정 3. 해시 키 옮기기는 작업 자원이다

| 경로 | 하는 일 |
|---|---|
| `POST /v1/kgs/{kg}/rekeys` | 작업을 만든다(`202`, `Location`). 열린 작업이나 열린 실행이 있으면 409. 이미 설치의 키로 해시된 KG는 옮길 행이 없다고 `result.already: true`로 끝낸다 |
| `GET /v1/kgs/{kg}/rekeys`, `GET /v1/kgs/{kg}/rekeys/{rekey_id}` | 작업의 목록과 하나. 번호 `RK-000001`. 상태 `running`, `succeeded`, `failed`, `canceled`, 옮긴 객체와 링크의 수, 봉인한 버전, 원인 |
| `POST /v1/kgs/{kg}/rekeys/{rekey_id}:cancel` | 취소를 요청한다(`202`). 작업은 조각 사이에서 멈추고 `canceled`가 된다. 끝난 작업은 409. 멈추면 쓴 조각은 그대로 두고 KG는 전과 같게 읽힌다. 다시 만들면 나머지를 옮긴다 |

`admin`이 한다(`manage_kgs`). 작업은 서버 안에서 돌고 **명령줄 `praxium ingest rekey`와 같은 함수(`moveKG`)가 행을 옮긴다.** 명령줄은 여전히 데이터베이스를 직접 열어 그 함수를 부르고(서버가 없을 때의 길), 서버가 도는 동안 두 길이 겹치지 않는 것은 KG의 임차권이 지킨다. 옮기기는 조각을 이어 쓰는 한 번의 적용이고 읽는 쪽은 마지막 조각을 쓰기 전에는 새 행을 보지 못한다. 조각 사이에서 멈추면(취소, 실패, 서버가 죽음) 그 적용은 반쯤 쓴 채로 남고 KG는 전과 같게 읽힌다. 멈춘 KG는 새 세대의 키를 이미 받았고 옮기지 못한 행이 남아 있다(행마다 어느 키로 해시했는지가 변경 번호로 가려진다). KG의 읽기는 `hash_key.needs_rekey: true`로 "다시 옮기라"고 말한다(가장 나중 작업이 `canceled`나 `failed`일 때). **새 작업은 반쯤 쓴 적용을 이어 간다**: 옮긴 행은 두고 나머지만 옮겨 마지막 조각에서 적용을 끝내고 버전을 봉인하며, 끝나면 `needs_rekey`가 `false`이다. 이 일을 위해 옮기기의 적용 번호는 `rekey-`로 시작하고(`graph.Applier.Rekey`), 다른 적용이 반쯤 쓴 채일 때는 이어 가지 않고 `graph_apply_in_progress`로 거절한다(수집 실행이 쓴 조각은 옮기기가 건드리지 않는다). 반쯤 쓴 적용이 있는 동안에는 그 KG에 수집 실행을 시작하지 않는다: 시작이 곧바로 `409 conflict.state_not_allowed`(`params.reason: graph_apply_in_progress`)로 거절되고 문장이 "옮기기가 중간에 멈췄다"고, 고치는 길(`POST /v1/kgs/{kg}/rekeys`를 다시 만들어 `succeeded`까지 따라간다)을 말한다. 옮기기 작업이 `running`인 동안의 시작도 `409`이다(`params.reason: rekey_running`). 실행을 받아 두고 기다리게 하지 않는다. 그러므로 `needs_rekey`가 `true`이면 작업을 다시 만든다. 이 틈을 지나 적용 단계에서 그 오류가 나더라도(시작과 적용 사이에 일어난 일, 다른 서버의 일) 실행은 `applying`에 남지 않고 `failed`로 끝나며 원인은 같은 문장이다. 취소는 작업을 돌리는 서버 안에서만 멈춘다(문맥을 끝낸다): 그 서버가 아닌 쪽에서 온 취소는 요청이 기록되기만 하고, 서버가 죽어 끊긴 작업은 다음 시작 때 `failed`(`server_stopped`)가 되어 다시 만들 수 있다. 감사 기록에 `kg_rekey_started`, `kg_rekey_cancel_asked`를 남긴다.

### 결정 4. 그래프 저장소 다시 적재를 취소한다

`POST /v1/kgs/{kg}/graph-store:cancel`은 서버가 돌리는 전체 복사(`:rebuild`)를 멈춘다(`200`, 응답은 KG 자원). 돌고 있지 않으면 409 `conflict.state_not_allowed`. 멈춘 복사는 `export.ok=false`와 `export.code=falkordb_canceled`로 남고, 다음 `:rebuild`가 처음부터 다시 한다(적재가 중간에 끝난 그래프를 증분이 이어 쓰지 않는다, REQ-1194). 권한은 `:rebuild`와 같다(`admin`, `operator`). 감사 기록에 `kg_graph_store_rebuild_canceled`를 남긴다.

### 결정 5. 파일 올리기와 후보 없는 트라이얼

`POST /v1/sources/{source_id}/uploads`는 파일 소스의 입력 폴더에 파일을 넣는다. **서버의 입력 폴더에 직접 놓는 것과 같은 효과**이다: 같은 폴더, 같은 이름, 같은 규칙으로 읽는다. 올린 파일은 소스 탐색, 확인, 트라이얼, 실행이 그대로 읽는다. 본문은 `multipart/form-data`이고 파일은 `file` 부분, 어느 데이터셋의 파일인지는 `dataset` 부분(또는 질의 문자열)이다. 규칙:

- **크기 한도**: 파일 소스의 한도와 같은 20 MB(`filesource.DefaultMaxBytes`). 넘으면 `413`이다. 한도에 닿는 즉시 읽기를 멈춘다(본문 전체를 메모리에 올리지 않는다).
- **이름 규칙**: 파일은 `dataset`이 가리키는 데이터셋의 정의가 말하는 이름(`connection.files`)으로 저장된다. 올린 파일의 원래 이름은 쓰지 않는다. 그래서 경로 이름, 숨김 파일, 다른 소스의 파일을 덮어쓰는 일이 없다. 정의에 없는 데이터셋은 거절한다(4xx).
- **형식 확인**: 확장자가 아니라 그 데이터셋의 파서가 읽는 형식인지를 내용으로 본다(CSV와 JSON 줄은 글, `.xlsx`는 통합 문서). 맞지 않으면 `415`이다. 행이 맞는지는 올릴 때가 아니라 트라이얼이나 실행이 말한다.
- **한 번에 놓기**: 임시 이름에 쓰고 이름을 바꾼다. 읽는 쪽은 반쯤 쓴 파일을 보지 않는다. 같은 이름이 있으면 덮어쓰고 응답이 `replaced: true`를 말한다. 응답은 `201`과 파일 이름, 크기, 해시, 형식이다.
- **권한**: `upload_files` 능력(`editor`, `operator`), 그 소스를 범위에 가진 호출자만. `Idempotency-Key`가 필요하고 같은 키와 같은 파일은 같은 올리기이다. 입력 폴더가 없는 서버는 `503 server.feature_disabled`(`source_uploads`, 플래그 `-source-inbox`)이다. 감사 기록에 `source_file_uploaded`를 남긴다(값은 없고 해시와 크기만 있다).

`GET /v1/sources/{source_id}/uploads`는 그 소스의 데이터셋마다 폴더에 어떤 파일이 있는지(이름, 있는지, 크기, 바뀐 시각)를 읽는다.

**파일 소스도 소스 탐색에서 표본을 보인다.** 파일 어댑터가 첫 행들을 읽는 길(`Previewer`)을 더해, `POST /v1/sources/{source_id}:introspect`가 올린 파일의 열과 가린 표본을 보인다(민감한 이름의 열의 값은 가린다).

**트라이얼은 후보가 없어도 된다.** `POST /v1/trial-ingests`가 `candidate` 없이 `source_id`만 받으면 저장된 정의 그대로 시험한다. `items`와 `branch_id`를 함께 보내는 것을 거절하던 규칙은 그대로이다.

### 결정 6. 실행 다루기

| 경로 | 하는 일 |
|---|---|
| `POST /v1/sync-runs/{run_id}:rerun` | 끝난 실행과 같은 KG, 같은 소스, 같은 적용 방식으로 새 실행을 시작한다. `202`, `Location`은 **새 실행**이고 응답의 `meta.rerun_of`가 옛 실행이다. 본문은 고르는 `accept`, `read`이다. 끝나지 않은 실행은 409이고, 소스나 KG가 시작을 거절할 상태(멈춤, 보류, 차단기, 옮기기)여도 같은 이유로 409이다 |
| `POST /v1/sources/{source_id}:pause` | 소스를 멈춘다(보류). 운영자가 직접 보류한 것은 비밀이 샌 것으로 보류한 것과 같은 장치(`SourceHolds`)이고, 시작과 일정과 스트림이 모두 이를 지킨다. 돌고 있는 실행은 취소를 요청한다(`meta.runs_cancel_asked`) |
| `POST /v1/sources/{source_id}:resume` | 직접 멈춘 것을 푼다. 시크릿 때문에 보류한 것은 풀지 않는다 |
| `POST /v1/sources/{source_id}:reset-breaker` | 연달아 실패해 열린 차단기를 닫는다(`meta.breaker_was_open`). 차단기는 서버의 메모리에 있다 |

**서버를 다시 띄우면 차단기는 닫힌다.** 차단기가 연달아 실패를 세는 값과 열린 때는 서버 프로세스의 메모리에 있고 저장하지 않는다. 그래서 서버가 다시 뜨면 모든 소스의 차단기가 닫히고 실패를 처음부터 센다. 여러 서버가 돌면 서버마다 자기 차단기를 가진다(`:reset-breaker`는 응답한 서버의 것만 닫는다). 이것이 허용되는 까닭은 차단기가 소스를 보호하는 속도 조절일 뿐 사실의 기록이 아니기 때문이다: 닫힌 채 다시 뜨면 소스는 다시 시도되고, 계속 실패하면 다섯 번 뒤에 다시 열린다. 반대로 **멈춤(`:pause`)은 보류 장치에 저장되어 재시작을 넘는다.** 소스의 읽기는 지금 서버가 아는 상태를 말한다: `breaker_open_until`은 차단기가 지금 열려 있을 때만 시각이 있고(닫혔거나 재시작했거나 풀었으면 `null`), `paused`와 `held`는 보류 장치를 읽은 값이다. `:reset-breaker`의 응답은 닫은 뒤의 소스이다.

**지금 할 수 있는 동작은 `meta.allowed_actions`가 말한다.** 실행의 읽기는 `cancel`(끝나지 않았을 때)과 `rerun`(끝났을 때)을, 소스의 읽기와 `:pause`, `:resume`, `:reset-breaker`의 응답은 `start`(서버가 지금 시작을 받아 줄 때만 허용: 멈추거나 보류하거나 차단기가 열렸거나 일정 밖이거나 끝나지 않은 실행이 있으면 아니다), `pause`(멈추지 않았을 때), `resume`(멈췄을 때), `reset-breaker`(차단기가 열려 있을 때)를 말한다. 실행의 `rerun`은 끝난 실행이고 그 소스가 시작을 받아 주고 그 KG도 받아 줄 때만 허용이다. 호출자에게 역할이 없으면 사유 코드와 함께 `allowed: false`이다. 동작이 말하는 것과 서버가 받는 것이 어긋나지 않도록 동작의 판단은 핸들러가 쓰는 검사를 그대로 부른다(`ingestsvc.SourceStartRefusal`, `KGStartRefusal`, 지우기와 옮기기는 `KGAdmin.DeleteRefusal`, `RekeyRefusal`, `ApprovalRefusal`). 소스의 `start`는 소스만 따지고 KG는 시작하는 호출이 정하므로 KG 쪽 이유는 `rerun`과 시작의 거절이 말한다.

**상태에 맞지 않는 동작은 같은 모양으로 `409`이다.** 멈춘 소스를 다시 멈추기, 멈추지 않은 소스를 풀기, 닫힌 차단기를 닫기는 `409 conflict.state_not_allowed`이고 `params.reason`이 `already_paused`, `not_paused`, `breaker_closed`이다(허용하지 않는다고 말한 동작이 `200`을 받지 않게 한다). 시작의 `409`는 이유(`disabled`, `held`, `breaker_open`, `outside_window`)를 `params.reason`뿐 아니라 문장과 `fix`에도 말한다. 그래서 `meta.breaker_was_open`은 `:reset-breaker`가 성공하면 늘 `true`이다.

**적용 단계에서 오류가 나는 실행은 끝난다.** 적용 중에 오류가 나면 실행은 이미 쓴 조각을 되돌리고 `failed`(취소를 요청받았으면 `canceled`)로 끝나며 원인은 공용 결과 모델(`end`)로 읽힌다. 되돌리는 일이 오류를 내는 경우에도(반쯤 쓴 적용이 이 실행의 것이 아니거나, 되돌릴 수 없는 오류) 실행은 `applying`에 남지 않고 끝난다: 서버가 내려가거나 임차권을 잃거나 잠깐의 오류만 실행을 두고 다음에 다시 이어 받는다. 이 규칙이 없으면 끝나지 않는 실행이 KG를 붙잡아 새 옮기기와 삭제까지 막고 REST로는 풀 길이 없다. 웹의 실행 화면은 "같은 설정으로 다시 실행" 단추를 `rerun`이 허용인지로만 정하고 역할과 단계를 스스로 따지지 않는다.

**다시 실행을 `:rerun`으로 한 이유.** 같은 소스로 `POST /v1/sync-runs`를 다시 보내도 되지만, 그러면 호출자가 옛 실행의 KG와 소스와 적용 방식을 읽어 다시 써야 하고 "이것을 다시 했다"는 관계가 감사에 남지 않는다. 실행의 다른 동작(`:cancel`, `:confirm`, `:discard`)과 같은 자리에 있고, 안전장치 수락(`accept`)은 옛 실행에서 이어받지 않고 본문으로만 받는다(한 번 받아들인 위험을 자동으로 되풀이하지 않는다). 권한은 `run_sources`(`operator`)이다. 소스의 읽기에는 `paused`(이 경로로 멈춤), `held`(보류 전체)가 더해지고 `breaker_open_until`은 전부터 있다. 감사 기록에 `sync_run_rerun`, `source_paused`, `source_resumed`, `source_breaker_reset`을 남긴다.

### 결정 7. 모델 변경 묶음 제안: `POST /v1/type-overlays:batch`

제안 하나에 오버레이의 추가, 바꾸기, 지우기를 여럿 담는다(`editor`).

```json
{"title": "...", "dry_run": false, "changes": [
  {"op": "put", "target": "ot.rack", "document": {...}, "if_match": "\"r3\""},
  {"op": "put", "target": "ot.site", "document": {...}},
  {"op": "remove", "target": "ot.chassis", "if_match": "\"r1\""}]}
```

- `changes`는 1~100개이고 항목마다 `op`(`put`, `remove`)와 `target`(타입이나 특성의 id)이 있으며 같은 `target`을 두 번 쓰지 못한다. 이미 있는 오버레이를 바꾸거나 지우는 항목은 읽은 `if_match`를 꼭 보내고, 없는 오버레이를 만드는 항목은 보내지 않는다. 다르면 412이다.
- **한 제안, 한 승인, 한 트랜잭션.** 변경 전부가 브랜치 하나의 항목이 되고 제안 하나로 검토된다. 승인은 한 번이고 병합은 정의 집합 하나를 만든다. 일부만 반영되는 일이 없다. 새 속성의 번호는 묶음 전체에서 차례로 받고 한 번에 검사한다(`OverlayBatchPlanner`). 하나라도 틀리면 아무것도 만들지 않고 틀린 변경마다 `errors[]`로 말한다(`pointer`는 `/changes/3/document/...`).
- **위험 등급은 담은 것 가운데 가장 높은 것**이다(`proposalcheck.Assess`). 승인 요건도 그 등급의 것이다. 추가 둘과 지우기 하나의 묶음은 지우기의 R3이다.
- **되돌리기도 묶음 단위**이다. 병합이 만든 정의 집합 하나를 `POST /v1/definition-sets/{set_no}/restores`로 앞 집합으로 되돌리면 한 제안이 묶음 전체를 되돌린다.
- **`already_proposed`가 그대로 동작한다.** 같은 사람이 같은 묶음(같은 항목, 같은 내용, 같은 기준)을 열어 두었다면 새 제안을 만들지 않고 그 제안을 `already_proposed: true`로 돌려준다(ADR-0252). 열린 제안이 쓴 속성 번호는 다시 쓰이므로 번호가 새로 쓰이지 않는다.
- **`dry_run: true`**는 아무것도 저장하지 않고 검사 결과를 `state: checked`와 항목별 `status`(`added`, `changed`, `removed`, `unchanged`)로 돌려준다. 등급은 제안을 만들 때 매겨지므로 주지 않는다.
- 단건 경로(`POST /v1/type-overlays`, `PUT`, `DELETE /v1/type-overlays/{target_id}`)는 전과 같이 있고 같은 제안 함수를 쓴다. `model apply`(서버로 갈 때)는 파일 전체를 묶음 하나로 보낸다(지울 것과 만들거나 바꿀 것을 한 제안에). 그래서 `model apply`는 원자적이고 승인은 한 번이다.

### 결정 8. REST로 하지 않는 것

다음만 REST 바깥에 남고 이유가 있다.

| 일 | 왜 REST가 아닌가 |
|---|---|
| 첫 관리자 만들기(`praxium admin bootstrap`) | 인증하는 이가 아직 없다. 서버를 띄운 기계에서만 한다(ADR-0044) |
| 토큰 복구(관리자 토큰을 잃었을 때) | 같은 이유이다. 서버 기계의 파일 권한이 신원이다(ADR-0044) |
| 서버 시작 설정(플래그: 저장소, 주소, 입력 폴더, 데이터 폴더, 키 파일 등) | 서버가 뜨기 전의 일이고 REST가 닿을 서버가 없다. 서버가 읽는 폴더와 키 파일은 배포가 먼저 마련한다 |
| 데이터베이스 보호 설정(`praxium api harden`) | 서버가 데이터베이스를 쓰기 전에 하는 설치 단계의 일이다. 서버가 쓰는 계정의 권한을 정하므로 그 계정으로 도는 서버가 대신할 수 없다 |
| 비밀 키 파일 만들기(`praxium secret keygen`) | 서버가 뜨기 전에 있어야 하는 파일(`-secrets-key-file`)을 만든다. 서버가 자기가 읽을 키를 스스로 만들어 두면 키가 서버와 같은 곳에 놓인다 |

웹훅 비밀은 이 ADR에서 REST로 옮기지 않는다. 웹훅 비밀을 REST로 다루는 일은 다음 변경(W5b, ADR-0256)에서 한다. 위 표는 서버가 뜨기 전의 설정만 담고, 그 뒤에 하는 일은 모두 REST로 된다.

그 밖의 기능은 REST로 된다. 명령줄은 같은 서버 코드를 부르는 겉모습이고, 서버가 없을 때(처음 설치, 오프라인)만 데이터베이스나 폴더를 직접 연다.

### 결정 9. 새 경로는 ADR-0253의 규칙을 따른다

목록은 `data[]`와 `meta`, 오류는 RFC 9457(`code`, `fix`, `params`, `errors[]`), 번호는 접두사 문자열(`KD-`, `RK-`), `kg`는 별칭이나 번호로 받는다, 모든 경로에 `429`, 목록에 `ETag`와 `304`, 경로 마디는 복수형, 모든 쓰기는 `Idempotency-Key`. 항목을 바꾸는 `DELETE`는 `If-Match`를 받는다. 위험이 있는 쓰기는 위험 등급과 승인을 거친다(정의 변경은 제안으로, KG 지우기는 결정 2의 요청으로). 새 문제 코드는 만들지 않았다.

## 진입점 표

칸의 `없음`은 그 읽는 쪽에 이 기능이 아직 없다는 뜻이다. MCP는 읽기 전용이라 이 결정의 쓰기에는 없다.

| 기능 | REST | 명령줄 | 웹 화면 | MCP | 하는 일 |
|---|---|---|---|---|---|
| KG 만들기 | `POST /v1/kgs` | 없음 | KG 목록의 "새 KG" | 없음 | 빈 KG를 만든다 |
| KG 상태 읽기 | `GET /v1/kgs`, `GET /v1/kgs/{kg}` | 없음 | KG 목록(해시 키 옮기기 필요, 지우기 요청 표시) | 없음 | 상태, 해시 키 세대, 지우기 요청을 보인다 |
| KG 지우기 요청 | `DELETE /v1/kgs/{kg}` | 없음 | KG 목록의 "지우기 요청"(이름 다시 입력) | 없음 | If-Match와 이름 확인으로 R3 요청을 만든다 |
| 지우기 승인, 취소, 다시 하기 | `GET /v1/kg-deletions`, `GET .../{deletion_id}`, `POST .../{deletion_id}:approve`, `:cancel`, `:retry` | 없음 | 없음 | 없음 | 승인되면 곧바로 실제로 지운다. 복사본을 못 지워 멈춘 삭제는 `:retry`로 이어 간다 |
| 해시 키 옮기기 | `POST /v1/kgs/{kg}/rekeys` | `ingest rekey`(같은 함수 `moveKG`를 부른다) | 없음 | 없음 | 작업을 만들어 행을 옮긴다 |
| 옮기기 상태와 취소 | `GET /v1/kgs/{kg}/rekeys`, `GET .../{rekey_id}`, `POST .../{rekey_id}:cancel` | 없음 | 없음 | 없음 | 진행을 보고 조각 사이에서 멈춘다 |
| 그래프 저장소 적재 취소 | `POST /v1/kgs/{kg}/graph-store:cancel` | 없음 | 없음 | 없음 | 도는 전체 복사를 멈춘다 |
| 지울 때 그래프 저장소가 안 될 때 | 그래프 저장소에 복사된 KG를 지우는 요청을 승인하는 동안 저장소가 모든 명령에 오류로 답하게 하면(오류의 글에 `token=…` 모양의 값을 넣는다) 요청이 `failed`, `error.code`가 `graph_store.copy_not_removed`, `graph_store_copy.state`가 `not_removed`이고 글에 비밀이 없으며 KG는 그대로 읽힌다. 감사 기록에 `kg_deletion_ended`(`failed`, `graph_copy: not_removed`)가 비밀 없이 남는다. 저장소가 답하는 동안의 `:retry`는 복사본과 KG를 지우고(`removed`), 저장소가 안 답하는데 `leave_graph_copy`로 다시 하면 KG만 지우고 `left`와 복사본의 이름을 말한다. 끝난 요청의 `:retry`는 409이다 |
| 파일 올리기 | `POST /v1/sources/{source_id}/uploads` | 없음 | 없음 | 없음 | 입력 폴더에 놓는 것과 같다 |
| 올린 파일 보기 | `GET /v1/sources/{source_id}/uploads` | 없음 | 없음 | 없음 | 데이터셋마다 폴더의 파일 |
| 파일 소스의 표본 | `POST /v1/sources/{source_id}:introspect` | 없음 | 없음 | 없음 | 올린 파일의 열과 가린 표본 |
| 후보 없는 트라이얼 | `POST /v1/trial-ingests`(`source_id`만) | 없음 | 없음 | 없음 | 저장된 정의를 그대로 시험한다 |
| 다시 실행 | `POST /v1/sync-runs/{run_id}:rerun` | 없음 | 실행 화면의 "같은 설정으로 다시 실행"(`allowed_actions`의 `rerun`으로 정함) | 없음 | 같은 KG, 소스, 적용 방식으로 새 실행 |
| 소스 멈춤과 풂 | `POST /v1/sources/{source_id}:pause`, `:resume` | 없음 | 없음 | 없음 | 시작, 일정, 스트림을 멈추거나 푼다 |
| 차단기 풀기 | `POST /v1/sources/{source_id}:reset-breaker` | 없음 | 없음 | 없음 | 열린 차단기를 닫는다 |
| 모델 변경 묶음 | `POST /v1/type-overlays:batch`, 단건 경로 | `model apply`(서버로 갈 때 묶음 하나) | 없음 | 없음 | 한 제안, 한 승인, 한 트랜잭션 |
| 묶음 되돌리기 | `POST /v1/definition-sets/{set_no}/restores` | 없음 | 없음 | 없음 | 묶음이 만든 집합 하나를 되돌린다 |

명령줄과 웹 화면은 REST의 겉모습이라 빠진 칸은 REST로 되는 일을 겉모습이 아직 부르지 않는다는 뜻이다. 이 결정은 REST와 서버 코드를 완성하고, 겉모습은 이미 있는 화면과 명령이 그 일을 자연스럽게 맡는 곳(KG 목록, 실행 화면, `ingest rekey`, `model apply`)만 더했다. 나머지 겉모습은 2부 뒤의 일이다.

## 완료 기준

"REST만으로, 처음부터 끝까지" 시험이 있고, 서버를 PostgreSQL 위에 실제로 띄워 HTTP 호출만 쓴다(명령줄, 폴더 직접 쓰기, 데이터베이스 직접 조회 없이). 새로 설치한 서버에서 시작한다. 서버를 띄우는 데 쓰는 폴더와 키 파일은 시작 설정(결정 8)이라 시험이 미리 마련한다.

| 기능 | 시험이 REST만으로 하는 일 |
|---|---|
| KG 수명 | `POST /v1/kgs`로 KG를 만들고 `GET`으로 `hash_key.generation: 2`를 읽는다. 이름이 겹치면 409, 이름이 틀리면 4xx. `DELETE`는 `If-Match` 없이 428, 이름이 틀리면 400. 올바르게 하면 202와 `KD-000001`, 등급 R3. 같은 KG에 두 번째 요청은 409. 승인하면 KG가 사라져 `GET /v1/kgs/main`이 404이고 요청은 `deleted`이다. 단독 승인을 끈 서버에서는 요청한 사람의 승인이 거절되고, 요청을 거두면 KG가 그대로이며 새 요청이 `KD-000002`로 만들어진다 |
| 해시 키 옮기기 | 만든 KG에 `POST .../rekeys`(202) → `GET`으로 `succeeded`와 `result.already: true`. 끝난 작업의 취소는 409이다. 실제 행의 이동도 REST로 본다: 첫 세대의 KG(업그레이드가 남기는 상태이고 REST로는 만들 수 없어 시험이 데이터베이스를 그 상태로 둔 것이 REST 아닌 유일한 단계이다)에 비밀 값이 있는 행을 읽혀 두고 `POST .../rekeys`로 옮겨 `succeeded`, 옮긴 객체의 수, 봉인한 버전을 읽는다. 옮긴 뒤 같은 객체 번호로 읽으면 같은 값이고, 같은 파일을 다시 읽는 실행은 행을 바꾸지 않고 객체를 늘리지 않는다. 조각 사이에서 멈춘 옮기기(시험은 조각을 한 행으로 하고 첫 조각 뒤에 붙잡는다)는 `canceled`로 끝나고 KG는 같게 읽히며 `needs_rekey: true`라고 말한다. 다시 만든 작업은 나머지 행을 옮겨 `succeeded`이고 `needs_rekey`가 `false`가 되며 같은 파일의 실행은 행을 바꾸지 않는다 |
| 적재 취소 | 돌지 않는 복사에 `:cancel`이 409이다. 도는 복사를 멈추는 장치는 단위 시험이 본다 |
| 파일 올리기 | 파일 소스의 정의를 `POST /v1/source-definitions`와 `/v1/mapping-definitions`로 만들고 파일을 `uploads`로 올려 `201`(이름은 정의가 말하는 `servers.csv`). 같은 이름을 다시 올리면 `replaced: true`, 형식이 틀리면 415, 정의에 없는 데이터셋은 4xx. 올린 파일 목록이 `present: true`이다 |
| 표본과 후보 없는 트라이얼 | `:introspect`가 올린 파일의 열을 보이고, `source_id`만으로 `POST /v1/trial-ingests`가 202이며 끝나면 `succeeded`이다. 빈 KG에서도 된다 |
| 실행, 다시 실행 | 파일 소스의 첫 실행이 확인을 기다리면 `:confirm`으로 적용해 `succeeded`. 끝난 실행에 `:rerun`이 202이고 새 번호, `meta.rerun_of`가 옛 실행이다 |
| 멈춤과 풂 | `:pause` 뒤에 소스가 `paused`와 `held`이고 새 실행이 시작되지 않으며, `:resume` 뒤에 풀린다 |
| 차단기 | 파일이 없는 소스의 실행을 다섯 번 실패시켜 차단기를 열면 소스의 읽기가 `breaker_open_until`과 허용된 `reset-breaker`를 말하고 새 실행은 시작되지 않는다. `:reset-breaker`가 200이고 `meta.breaker_was_open: true`, 응답의 소스는 `breaker_open_until: null`이며 `reset-breaker`는 허용이 아니다. 다시 풀면 `breaker_was_open: false`이다. 멈춤과 풂 뒤에 `pause`와 `resume`의 허용이 바뀐다 |
| 묶음 제안 | `:batch`로 추가 셋을 보내면 제안 하나이고 승인과 병합으로 셋이 모두 저장되며 속성 번호가 겹치지 않는다. 같은 묶음을 다시 보내면 `already_proposed: true`이다. 추가와 지우기의 묶음은 R3이다. 틀린 문서나 틀린 `if_match`가 있는 묶음은 아무것도 만들지 않고 틀린 자리를 말한다. 집합을 되돌리면 묶음이 만든 것이 모두 되돌아간다 |

여기에 더해 명령줄 시험(`model apply`를 서버로 세 번)은 제안이 하나뿐임을 본다. 웹 시험은 KG 목록의 만들기와 지우기 요청(이름 다시 입력, 읽은 ETag), 실행 화면의 다시 실행을 본다.

## 이유

- 기능이 REST 위에 있어야 에이전트와 다른 시스템이 같은 길로 일한다. 명령줄만 되는 기능은 서버 기계에 들어갈 수 있는 사람만 쓴다.
- KG 지우기는 되돌릴 수 없으므로 정의 변경과 같은 수준의 관문(등급, 사람 둘의 승인)을 같은 규칙표로 건다. 새 규칙을 만들지 않는다.
- 해시 키 옮기기는 오래 걸리는 일이라 ADR-0253의 "일마다 자기 자원"(`202`, 상태, 취소)을 따른다.
- 묶음 제안은 새 저장 형식이 필요 없다. 정의의 브랜치와 제안은 이미 여러 항목을 담고, 병합은 정의 집합 하나를 만들며, 위험 등급은 항목마다 매겨 가장 높은 것을 고른다. 빠졌던 것은 REST와 명령줄이 그것을 한 번에 쓰는 길과, 새 속성의 번호를 묶음 전체에서 차례로 매기는 계획이다.

## 대안과 기각 사유

- **KG를 보존 기간 뒤에 지운다.** 위 결정 2의 이유로 기각. 보존이 필요하면 데이터베이스의 백업이 한다.
- **`DELETE /v1/kgs/{kg}`가 승인 없이 곧바로 지운다.** 이름 확인과 `If-Match`만으로는 한 사람이 실수나 탈취된 토큰으로 KG 전체를 잃는다. 등급 R3의 승인이 있는 정의 변경보다 약하면 규칙표가 어긋난다. 기각.
- **지우기를 정의의 제안으로 담는다.** 제안은 정의 저장소의 브랜치와 항목에 묶여 있고 KG는 정의가 아니다. 억지로 담으면 정의 이력에 KG 삭제가 섞인다. 기각. 요청 자원이 같은 승인 규칙(`ApprovalNeed`)을 쓰는 것으로 충분하다.
- **열린 실행이 있는 KG의 삭제가 실행을 취소하고 끝나기를 기다린다.** 삭제 요청이 사람 둘의 승인을 기다리는 동안 상태가 바뀌므로, 승인 뒤에 몰래 실행을 취소하는 것은 요청한 이도 승인한 이도 몰랐던 일이 된다. 열린 실행은 요청을 거절하고 삭제는 충돌로 멈춘다. 기각.
- **업로드한 파일의 원래 이름을 쓴다.** 이름이 폴더 안의 다른 소스의 파일을 덮어쓸 수 있고 이름 규칙을 지킬 책임이 호출자에게 간다. 정의가 말하는 이름으로 저장하면 규칙은 정의 검사가 이미 지킨다. 기각.
- **작업 자원을 공통 `/v1/jobs`로 둔다.** ADR-0253 3-7의 규칙(일마다 자기 자원)과 어긋난다. 기각.
- **묶음을 `PUT /v1/type-overlays`(컬렉션 통째 바꾸기)로 한다.** 컬렉션을 통째로 바꾸는 쓰기는 읽은 뒤 바뀐 것을 조용히 덮는다. 항목마다 `if_match`를 받는 묶음이 낙관적 동시성 제어를 지킨다. 기각.
- **묶음의 항목을 하나씩 계획한다.** 새 속성의 번호가 항목마다 같은 값에서 시작해 겹치고 집합 검사가 깨진다. 묶음을 한 번에 계획한다. 기각.

## 결과

- 계약의 연산이 19개 늘고(KG 수명 11, 적재 취소 1, 올리기 2, 다시 실행 1, 멈춤·풂·차단기 3, 묶음 1), `POST /v1/trial-ingests`의 본문이 느슨해진다(깨지 않는다). 계약을 깨는 변경은 없다. 예정 목록에 있던 올리기, 멈춤, 풂의 세 줄은 구현되어 목록에서 빠진다.
- 제안의 `approvals_needed.roles`는 모양은 그대로이고 값이 바뀐다. 전에는 등급표의 역할(R3이면 `admin`만, 아니면 비어서 아무나)이어서 조직 표준을 바꾸는 제안에도 `approver`가 나왔는데 `approver`는 그것을 승인하지 못한다. 이제는 `approval_requirements`의 사람 요건이 말하는 역할(`any_of_roles`)과 같다(조직 표준이면 `model_steward`만). R3이 더 요구하는 `admin`의 승인 한 번은 `approval_requirements`의 `role` 요건에만 있다. 이 값을 읽어 "admin이 하나 있어야 한다"를 판단하던 호출자는 `approval_requirements`를 읽어야 한다. 모양이 같아 계약을 깨지는 않는다.
- 새 능력 `manage_kgs`(`admin`)가 접근 제어 표에 생긴다.
- 마이그레이션 0036이 두 표를 더한다(`kg_rekey_job`, `kg_deletion_request`). 지우기 요청의 표에는 그래프 저장소의 복사본이 어떻게 되었는지(`graph_copy`, `graph_name`)가 있다.
- `model apply`가 서버로 갈 때 제안 하나를 만든다(전에는 오버레이마다 하나). 단건 경로는 그대로이다.
- 남는 위험과 한계: 파일 올리기의 형식 확인은 파서가 읽는 형식인지를 보는 확인이라 형식이 맞아 보이는 깨진 행은 올라가고 트라이얼이나 실행이 읽을 때 문제로 말한다. 입력 폴더가 여러 서버에 나뉘면(서버가 여러 대) 올린 파일은 그 서버의 폴더에만 있다(서버가 입력 폴더를 한 곳에 둔다는 전제는 전과 같다). 보류의 범위는 서버 하나의 일정이 아니라 소스 전체이고, 차단기는 서버의 메모리에 있어 서버를 다시 띄우면 닫힌다(결정 6). 해시 키 옮기기의 취소는 작업을 돌리는 서버에서만 멈춘다. KG를 지울 때 그래프 저장소의 복사본을 못 지우면 삭제는 KG를 두고 멈추고 `failed`로 말하며, `:retry`로 다시 하거나 복사본을 두고 지울 수 있다. 복사본을 두고 지운 경우 그 복사본은 그래프 저장소의 운영자가 지운다.
