---
title: ADR-0186 저장한 질의와 질의 실행의 REST
kind: decision
status: active
enforced_by:
  - backend/internal/savedquery/service_test.go
  - backend/internal/queryexec/named_test.go
  - backend/internal/httpapi/queries_rest_test.go
  - backend/cmd/praxium/qdk_test.go
touches_protected:
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-definitions.md
  - harness/config/architecture.yaml
updates_docs:
  - docs/design-docs/saved-queries.md
  - docs/design-docs/query-execution.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-definitions.md
  - docs/guides/operate-the-server.md
  - ARCHITECTURE.md
amends_tests: []
decision_hash: 113846830116a437
---
# ADR-0186 저장한 질의와 질의 실행의 REST

## 맥락

ADR-0181이 질의 실행기를 만들었지만 서버에는 연결되지 않았다. ADR-0080은 저장한 질의를 정의의 종류로 두고 REST 경로와 MCP 툴로 내보내기로 했다. 이 변경은 실행기를 REST로 연결하고, 저장한 질의의 저장, 준비, 검사, 다시 검사, 실행과 실행 계획 보기를 REST로 만든다. MCP 툴(REQ-597)과 웹 질의 화면(REQ-601)은 하지 않는다.

## 결정

1. **새 유닛 `adapter.savedquery`.** `backend/internal/savedquery`가 저장한 질의의 정의, 준비, 저장소, 실행을 맡는다. 실행은 모두 `queryexec.Executor`를 지나고 이 패키지는 SQL을 직접 돌리지 않는다.
2. **저장소는 자기 테이블이다.** 저장한 질의는 정의 저장소(제안과 승인의 흐름)의 종류가 아니라 PostgreSQL의 `saved_query` 테이블(마이그레이션 0018)에 둔다. 항목처럼 id, 리비전, 정의 문서를 가지므로 나중에 정의 흐름으로 옮길 수 있다. 정의 저장소의 종류를 더하는 일은 제안, 승인, 병합, 브랜치, 번들 해시를 모두 건드려서 이 변경에 너무 크다. 그래서 REQ-592의 "변경 절차(제안, 승인)"는 남긴다. 지금의 변경은 편집자 역할이 바로 저장하고 `If-Match`로 리비전을 맞춘다.
3. **이름 있는 파라미터.** SQL의 `:이름`(`::` 형 변환은 구분한다)을 `$n::타입`으로 바꾸어 실행기에 보낸다(`queryexec.ParseNamed`). 파라미터가 값 위치가 아니면(문자열, 주석 안, 따옴표 이름 안) 거절한다. 선언하지 않은 이름, 쓰지 않은 파라미터, 기본값이 타입과 맞지 않는 경우는 틀린 정의로 장소와 함께 나온다. `SELECT *`는 거른다(`StarProblems`).
4. **준비는 DB가 한다.** 실행기에 `Mode`를 더했다. `describe`는 `LIMIT 0`으로 열의 이름과 타입(`Result.Types`)을 받고, `explain`은 `EXPLAIN (FORMAT JSON)`만 돌린다(`ANALYZE` 없이, 아무것도 실행하지 않는다). 둘 다 실행과 같은 검사, 같은 트랜잭션, 같은 역할을 지난다. 저장할 때 `open`, `restricted`, `confidential` 순으로 준비해서 처음 되는 등급을 `min_grade`로, 그 열을 `columns`로 적는다. 어느 등급에서도 안 되면 마지막 오류가 틀린 정의로 나온다.
5. **부르는 사람의 등급으로 돈다(REQ-595).** 저장한 사람의 권한을 빌리지 않는다. 호출의 등급은 서버가 `Config.QueryGrade`로 정하고 비어 있으면 `open`이다(등급 부여가 아직 없다). 낮은 등급이 높은 등급의 속성을 쓰는 질의를 부르면 DB의 거절이 "등급이 모자람"으로 바뀌어 나온다.
6. **예상과 어긋남(REQ-624).** 저장할 때 `EXPLAIN`의 비용과 행 수를 적고, 다시 검사할 때의 계획이 비용이나 행 수에서 10배 이상 어긋나면 경고(`saved_query.plan.drift`)를 단다. 경고는 질의를 깨뜨리지 않는다. 계획의 설정을 질의에 붙이는 일은 하지 않는다(미결 그대로).
7. **다시 검사(REQ-594의 일부).** 서버를 올릴 때와 서버가 정의를 따라가 번들을 바꾼 뒤에, 저장한 질의를 모두 지금 모델로 다시 준비해 본다(백그라운드). 안 되는 질의는 `broken`으로 표시하고 이유를 적으며, 부르면 고정된 오류(`conflict.state_not_allowed`, 이유 `saved_query_broken`)로 답한다. 다시 되면 `ok`로 돌아온다. 확인할 수 없었던 질의(실행기가 바쁨, KG가 없음)는 그대로 둔다. 운영자는 `POST /v1/saved-queries:recheck`로 직접 시킬 수 있다. 속성을 빼는 제안의 미리 보기가 깨질 질의를 보이는 일은 정의 흐름과 같이 남긴다.
8. **REST.** `POST /v1/kgs/{kg}/queries:run`과 `:explain`(임의 질의, 사람인 편집자·운영자·관리자만, 서비스 계정은 실행기가 거절), `GET/POST /v1/saved-queries`, `POST /v1/saved-queries:check`, `:recheck`, `GET/PUT/DELETE /v1/saved-queries/{id}`, `POST /v1/saved-queries/{id}:run`과 `:explain`. 같은 URL에 동사가 여럿이라 `{query_action}` 와일드카드 하나로 모아 갈래를 나눈다. 새 문제 코드는 `invalid_input.query_failed`(422) 하나이고, 실행기의 안정된 이유는 `params.reason`에 싣는다. DB가 한 말은 값(`params.value`)으로만 보이고 문장에 섞지 않는다.
9. **서버 플래그.** 질의는 `-queries`로 켠다(`-store postgres`만). 켜지 않은 서버는 경로가 `server.unavailable`(이유 `queries_not_served`)로 답한다. 실행기는 시작할 때 DB가 회수되었는지 확인하므로 안 된 DB에서는 서버가 뜨지 않는다. `-queries-harden`을 같이 주면 시작할 때 `Harden`을 돌린다(카탈로그 함수의 소유자 계정이 필요하다). 그래서 기존 설치는 플래그 없이 그대로 뜬다. 질의는 서버의 다른 풀과 같은 규칙으로 연 풀을 따로 쓰고, 감사는 slog 한 줄(문장의 해시, 글은 남기지 않는다)로 나간다. 감사의 영구 저장은 하지 않는다.
10. **간선 정의(REQ-600)는 하지 않는다.** 간선 정의는 모든 KG의 질의 스키마에 뷰를 만들고 KG마다 "쓸 수 없음"을 보여야 하는데, 이는 정의 저장소의 종류와 스키마 갱신에 묶여 있어서 2번과 같은 이유로 정의 흐름과 같이 한다.

## 이유와 대안

- 정의 저장소의 종류로 바로 넣는 길은 기각했다. 제안과 승인, 번들 해시, 이벤트까지 한꺼번에 바뀌어 실행 쪽의 위험이 커진다. 테이블은 나중에 옮기기 쉽다.
- 저장할 때 준비를 한 등급으로만 하는 길은 기각했다. 등급마다 되는지가 달라서 호출할 수 있는 가장 낮은 등급을 알려면 모두 해 보아야 한다.
- 다시 검사를 요청 안에서 하는 길은 기각했다. 질의가 많으면 오래 걸려서 백그라운드로 돌리고, 결과는 질의의 상태로 본다.
- 요구사항: REQ-592(일부), REQ-593, REQ-594(일부), REQ-595, REQ-624(REST).
