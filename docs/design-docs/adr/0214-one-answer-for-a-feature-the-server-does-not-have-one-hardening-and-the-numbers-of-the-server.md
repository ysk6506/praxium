---
title: ADR-0214 켜지 않은 기능의 답은 하나다 - server.feature_disabled, 질의용 일회 회수, 서버 번호 읽기
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/feature_off_test.go
  - backend/internal/httpapi/idem_progress_test.go
  - backend/internal/httpapi/serverinfo_test.go
  - backend/internal/pgstore/numbers_test.go
  - backend/internal/queryexec/adversarial_test.go
  - backend/cmd/praxium/queryharden_test.go
  - backend/cmd/praxium/compatnumbers_test.go
  - backend/cmd/praxium/ignoredflags_test.go
  - backend/internal/access/audit_test.go
touches_protected:
  - harness/config/api-contract.yaml
  - docs/design-docs/adr/0135-rest-routes-of-the-runs-of-sources-the-contract-and-the-problem-codes.md
updates_docs:
  - docs/guides/operate-the-server.md
  - docs/guides/install-on-kubernetes.md
  - docs/guides/definitions-and-upgrades.md
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
amends:
  - adr: "0135"
    what: 결정 11의 server.ingest_disabled를 server.feature_disabled로 바꾼다
decision_hash: 74b446f710d2099b
---
# ADR-0214 켜지 않은 기능의 답은 하나다 - server.feature_disabled, 질의용 일회 회수, 서버 번호 읽기

## 맥락

기능이 없는 서버(플래그 없음, 파일이나 메모리 저장소)의 응답이 경로마다 달랐다. 404, 409, 503 `server.unavailable`, 503 `server.ingest_disabled`가 섞여 있어서 사람도 클라이언트도 "다시 시도할 일인가"를 알 수 없었다.
기본 Kubernetes 구성에서는 서버 계정이 슈퍼유저가 아니라서 `-queries-harden`을 쓸 수 없었고, 업그레이드 안내는 여러 문서에 흩어져 있었고, 서버가 쓰는 번호를 서버에게 물을 길이 없었다.

## 결정

1. **켜지 않은 기능의 답은 하나다.** 503 `server.feature_disabled`이고 `params`는 `feature`(`source_ingestion`, `queries`, `definition_changes`, `graph_stores`, `graph_query`, `definitions_accept`, `access_management`, `source_masking`), `flag`(켜는 플래그, 없으면 빼요), `store`(필요한 저장소, 없으면 뺀다)다. 서버를 다시 띄워야 바뀌므로 다시 시도하지 않는다. 한 곳(`kgread.FeatureOff`)이 만들고 REST와 MCP가 같은 것을 쓴다. `server.ingest_disabled`는 없앤다.
2. **상태는 503이다.** 501은 쓰지 않는다. 계약의 경로마다 응답 코드를 다시 적어야 하고, 501을 자동으로 다시 시도하는 프록시가 없다는 보장이 없다. 503이어도 `Retry-After`는 주지 않는다.
3. **이벤트의 경로는 이 규칙 밖이다.** `GET /v1/events`는 수집이 없는 서버에서 빈 목록과 `meta.events.served: false`로 답한다(ADR-0212의 한 서버 정리가 정했다).
4. **같은 멱등 키의 앞 호출이 끝나기 전의 재호출은 `conflict.request_in_progress`다.** 다른 본문은 그대로 `conflict.idempotency_key_reused`다.
5. **질의를 쓰려는 서버가 슈퍼유저가 아니면 회수를 한 번만 따로 한다.** `praxium api harden -grantee ROLE`은 카탈로그 함수를 PUBLIC에서 회수하고 서버 계정에 서버가 쓰는 함수의 권한(`set_config`, `pg_advisory_*`, plpgsql, `pg_stat_activity`)을 다시 준다. `-print`는 데이터베이스에 접속하지 않고 SQL만 출력해서 `psql`에 넣게 한다. 서버의 시작 확인(`CheckHardened`)은 그대로이고 보안을 줄이지 않는다. 기본 Kubernetes 구성은 이 한 번의 일을 안내서에 두고 `-queries`는 주석으로 둔다. 회수 없이 켜면 서버가 뜨지 않기 때문이다.
6. **서버가 쓰는 번호를 서버에게 묻는 읽기 경로 `GET /v1/server-info`가 있다**(`operator`, `admin`). 마이그레이션 수(실행 파일, 데이터베이스), 저장 형식, 계산 규칙 번호, 생성기 번호(KG마다), FalkorDB 모양의 번호를 준다. 값과 비밀은 없다.
7. **`praxium version --compat`은 계산 규칙 번호와 마이그레이션 수를 함께 보여 준다.** 릴리스 기록에는 `numbers`를 더한다. 이전 버전과 다른 번호는 줄마다 알려 주고 다운그레이드의 판정(`Back`)은 바꾸지 않는다.
8. **업그레이드 안내는 `definitions-and-upgrades.md` 4절 한 곳에 둔다.** 설치 안내서와 운영 안내서는 거기를 가리킨다.
9. **부채를 함께 정리한다.** `ingest/definition.go`를 둘로 나누고(`definition_schedule.go`), 메모리 감사 기록은 가득 차면 가장 오래된 줄부터 버리며, FalkorDB 복사의 결과는 최근 64번만 남기고, `server.unavailable`의 이유는 코드 단어(`timeout`)로 쓰며, 시작할 때 쓰이지 않는 플래그(`-solo-approval`, `-auto-merge`, `-definitions-poll`, 풀 플래그)는 로그에 한 줄로 알린다.

## 결과

- ADR-0135에는 `amended_by` 줄만 더한다(본문은 그대로다).
- 경로 `/v1/server-info`는 복수 자원 이름이 아니라서 `harness/config/api-contract.yaml`의 `singular_segments`에 더한다(보호된 경로라 이 결정이 허락한다).
- 클라이언트는 `server.feature_disabled` 하나만 알면 된다. 웹 화면은 `params.feature`로 문구를 고른다(수집은 전과 같은 문구).
- 이전에 404였던 사용자, 부여, 감사 기록 경로와 409였던 그래프 저장소, 받아들이기 경로가 503으로 바뀐다. 계약의 응답 코드와 예시를 같이 고쳤다.
- 저장소가 없는 기능에 대한 `kgread.Ready()`의 `server.unavailable`(`queries_not_served`)은 다른 일(질의 엔진이 없는 서버의 읽기)이라 그대로 둔다.
