---
title: 서버 운영하기 — 첫 관리자, 사용자와 토큰, 운영 모드의 시작 조건
kind: guide
status: active
follows:
  - docs/design-docs/adr/0255-a-split-off-object-is-read-again-as-itself-and-a-split-gives-back-all-the-merge-moved.md
  - docs/design-docs/adr/0044-built-in-authentication-with-access-tokens.md
  - docs/design-docs/adr/0265-merge-split-and-upgrade-end-with-the-kg-that-a-build-from-nothing-would-give-by-computing-the-affected-range-again.md
  - docs/design-docs/adr/0221-oidc-resource-server-sign-in-browser-origins-and-no-token-in-the-address.md
covers:
  - backend/cmd/praxium/admin.go
  - backend/cmd/praxium/auth.go
  - backend/cmd/praxium/oidcwire.go
  - backend/cmd/praxium/secretcmd.go
  - backend/cmd/praxium/falkor.go
  - backend/cmd/praxium/querydesk.go
  - backend/cmd/praxium/eventsink.go
---
# 서버 운영하기

`praxium api serve`를 운영 모드로 띄우고 사용자와 접근 토큰을 관리하는 순서예요. 왜 이렇게 정했는지는 ADR-0044에 있어요. 비밀번호와 기본 계정은 없어요. 신원은 접근 토큰 하나예요. Kubernetes에 설치하는 순서는 [Kubernetes에 설치하기](install-on-kubernetes.md)에 따로 있어요.

## 1. 처음 한 번: 첫 관리자

서버 기계에서 서버를 띄우기 전에 실행해요. 데이터 폴더(`-store file`)는 서버가 돌고 있지 않을 때만 열려요.

```
praxium admin bootstrap -name root -store file -store-data-dir /var/lib/praxium
```

토큰이 표준 출력에 한 줄로 한 번만 나오고 안내와 감사 로그는 표준 오류로 나가요. 토큰은 바로 비밀 저장소나 파일(권한 0600)에 옮겨요. 다시 볼 수 없어요. 활성 관리자가 이미 있으면 거절해요. PostgreSQL은 `-store postgres -store-dsn-file <파일>`이에요.

## 2. 서버 띄우기

```
praxium api serve -addr 127.0.0.1:8080 -store file -store-data-dir /var/lib/praxium
```

운영 모드(기본값)는 아래가 하나라도 어긋나면 스토어를 열기 전에 시작을 거부하고 무엇을 하면 되는지 말해요.

| 거부하는 경우 | 고치는 법 |
|---|---|
| 스토리지가 `memory`(기본값) | `-store file -store-data-dir`나 `-store postgres -store-dsn-file` |
| `-dev-*` 플래그나 개발용 토큰 환경 변수 | 지운다. 개발용은 `-mode development`에서만 쓴다 |
| 활성 관리자가 없다 | 1절의 `admin bootstrap` |
| 루프백이 아닌 주소에 TLS도 `-behind-proxy`도 없다 | `-tls-cert`와 `-tls-key`, 또는 TLS를 종료하는 프록시 뒤에서 `-behind-proxy` |
| `-tls-cert`와 `-tls-key` 중 하나만 있다 | 둘 다 준다 |
| `-store postgres`인데 접속 문자열의 호스트가 다른 기계이고 `sslmode`가 `verify-full`이나 `verify-ca`가 아니다 | 5절 |
| `-store postgres`인데 같은 데이터베이스에서 다른 서버가 이미 돌고 있다 | 아래 "서버는 한 대" |

토큰은 평문 HTTP로 보내면 안 돼요. `-behind-proxy`는 프록시가 TLS를 종료하고 `X-Forwarded-For`를 덧붙인다는 운영자의 선언이에요. 서버는 그 헤더의 모든 줄을 합친 목록에서 마지막 항목을 호출자의 주소로 믿어요. 프록시와 서버 사이는 안전한 망이어야 해요.

### 저장소와 플래그에 따라 되는 일

서버는 자기 구성에 없는 기능을 모르는 경로로 답하지 않아요. 경로는 있고, 모두 같은 503 `server.feature_disabled`로 답해요. `params.feature`가 어떤 기능인지, `params.flag`가 켜는 플래그(있으면), `params.store`가 필요한 저장소(있으면)예요. 이 답은 서버를 다시 띄워야 바뀌니 다시 시도하지 말아요. 아래는 기능마다 필요한 구성이에요.

| 기능(`params.feature`) | 필요한 구성 | 해당 경로 |
|---|---|---|
| `source_ingestion` | `-store postgres`, `-store-data-dir`, `-secrets-key-file`, `-source-ingestion` | 소스, 실행, 푸시, 시크릿, 정의 항목의 미리 보기와 제안 |
| `queries` | `-store postgres`, `-queries` | 질의와 저장한 질의 |
| `definition_changes` | `-store-data-dir`(`file`이나 `postgres`) | 정의 변경 제안, 병합 큐 |
| `graph_stores`, `graph_query`, `definitions_accept` | `-store postgres` | 그래프 저장소의 연결과 대상, 그래프 질의, KG를 서버의 정의로 되돌리는 받아들이기(`accept`) |
| `access_management` | `-mode production` | 사용자, 서비스 계정, 토큰, 권한 부여, 감사 기록 |

`-store memory`와 `-store file`로 뜬 서버도 KG 읽기와 MCP는 해요. 위의 표에서 막히는 것만 위와 같이 답해요. 이벤트(`GET /v1/events`)는 수집이 있어야 채워져요. 수집이 없는 서버는 빈 목록을 주고 `meta.events.served`가 `false`예요.

## 3. 사용자와 토큰

관리자 토큰을 환경 변수로 주고 명령을 실행해요(`--token`은 프로세스 목록에 보여서 권하지 않아요).

```
export PRAXIUM_ENDPOINT=https://praxium.example.org
export PRAXIUM_TOKEN=<관리자 토큰>
praxium admin user create ada --role viewer --display-name "Ada Example"
praxium admin token create --owner ada --role viewer --expires-in-days 30 --description "dashboard"
praxium whoami
```

- 토큰은 만들 때 한 번만 보여요. 서버는 해시만 가져요.
- 모든 토큰은 만료해요. 기본 90일이고 1일~365일(API는 1시간부터)이에요.
- 서비스 계정(수집기 같은 프로그램)은 `praxium admin account create`예요. `admin`은 가질 수 없고 `ingester`는 서비스 계정만 가져요.
- 토큰이 가진 역할은 토큰의 역할과 소유자의 현재 역할의 교집합이에요.
- 폐기는 `praxium admin token revoke <토큰 ID>`이고(ID는 `token list`에 있어요) 다음 요청부터 거부해요. 사용자를 비활성화하면 그 사용자의 모든 토큰이 거부돼요. 마지막 활성 관리자는 비활성화할 수 없어요. 다시 켜려면 `praxium admin user enable <이름>`이에요(REST는 `POST /v1/users/{user_id}:enable`). 켤 때 그 사용자의 옛 토큰은 모두 폐기하므로 새 토큰을 만들어야 해요.

### 사용자와 서비스 계정을 REST로 다루기 (ADR-0256)

관리자 토큰으로 사용자 한 명을 읽고 역할을 바꾸고 서비스 계정의 토큰을 교체할 수 있어요. 아래 주소와 이름은 지어낸 것이에요.

```
# 한 명 읽기(ETag가 와요). 명령줄: praxium admin user show ada
curl -sSi -H "Authorization: Bearer $TOKEN" "$BASE/v1/users/ada"

# 역할 바꾸기: 읽을 때 받은 ETag를 If-Match로 보내고 이유를 꼭 적어요. 명령줄: praxium admin user set-roles ada --role viewer --role editor --reason "편집 팀에 합류"
curl -sS -X PATCH -H "Authorization: Bearer $TOKEN" -H "If-Match: $ETAG" -H "Content-Type: application/json" \
  -d '{"roles":["viewer","editor"],"reason":"편집 팀에 합류"}' "$BASE/v1/users/ada"

# 서비스 계정의 토큰 교체: 새 토큰이 응답에 한 번만 보이고, 옛 토큰은 grace_seconds(기본 86400, 최대 604800) 동안만 더 써요
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: rotate-feed-0001" -H "Content-Type: application/json" \
  -d '{"token_id":"<옛 토큰 ID>","grace_seconds":3600}' "$BASE/v1/system-accounts/feed:rotate-token"
```

- 자기 역할은 자기가 바꾸지 못해요(`-solo-approval`로 띄운 서버만 달라요). 마지막 관리자에게서 `admin`을 빼는 변경과, 로그인 제공자(SSO)가 역할을 정하는 사람의 변경은 409예요. 역할이 줄면 그 사용자의 토큰도 같은 순간 줄어요.
- 교체한 토큰을 쓰는 프로그램에는 새 토큰을 전하고, 옛 토큰이 멈추기 전에 바꿔요. 유예가 0이면 옛 토큰은 바로 멈춰요. 교체한 옛 토큰에는 `replaced_by`와 `rotated_at`이 남아 `GET /v1/tokens`에서 보여요. 새 토큰의 값은 로그와 감사에 남지 않아요.
- 없는 계정은 404이고 `params.id`가 계정 이름이에요. 없는 토큰과 다른 계정의 토큰은 같은 404이고 `params.id`가 요청한 토큰 ID예요. 이미 교체했거나 폐기했거나 만료한 토큰은 409예요.
- 명령줄은 `praxium admin account rotate-token <계정> --token-id <옛 토큰 ID> --grace-seconds 3600`이에요.

## 4. 토큰을 잃었을 때

모든 관리자의 토큰을 잃거나 만료됐으면 서버 기계에서 기존 사용자의 새 토큰을 받아요. `bootstrap`은 관리자가 있으면 거절해요.

```
praxium admin issue-token -owner root -store file -store-data-dir /var/lib/praxium
```

감사 로그에 로컬 운영자가 만든 것으로 남아요.

### 되돌릴 수 있는지 서버에게 묻기 (ADR-0256)

이 빌드를 앞 릴리스로 되돌릴 수 있는지는 도는 서버에게도 물어요. `GET /v1/server-info`(`operator`, `admin`)의 `compat` 구역이 `praxium version --compat --json`과 같은 값이에요(`releases[]`마다 되돌릴 수 있는지와 백업이 필요한지, 올라간 번호와 바뀐 것). 명령줄은 빌드만 읽고 REST는 같은 계산을 서버가 해요.

## 5. 지켜볼 것

- 로그에서 `audit: true`인 줄이 감사 로그이에요: `bootstrap`, `principal_created`, `token_issued`, `token_revoked`, `auth_failed`, `auth_blocked`. 토큰의 값과 해시는 어디에도 없어요.
- 같은 주소에서 거절된 토큰이 10번 쌓이면 5분 동안 그 주소의 거절된 토큰에 429를 줘요. 유효한 토큰은 막히지 않아서 프록시 뒤의 다른 사람에게 영향이 없어요. 이 기록은 프로세스 메모리에 있어서 재시작하면 지워져요.
- 인증 저장소가 응답하지 못하면 401이 아니라 503이에요. 클라이언트는 토큰을 버리지 말고 다시 시도해요.
- `identity.json`(또는 `identity_record` 테이블)에 쓸 수 있는 사람은 전권을 가져요. 데이터 폴더의 소유권을 서버 계정으로 한정해요. 다른 사용자가 읽을 수 있는 `identity.json`은 서버가 열기를 거절해요.
- `praxium local`은 이 절차와 상관없이 그대로예요. `local`은 `-store-dsn-file`의 PostgreSQL에 `ingest run`이 만든 KG `main`을 읽기 전용으로 제공하고, 소스를 실행하지 않아요(ADR-0139).

## 5. PostgreSQL 접속의 TLS

운영 모드에서 데이터베이스가 다른 기계에 있으면 서버 인증서를 확인하는 접속이어야 시작해요(ADR-0064). 접속 문자열(`-store-dsn-file`의 파일)에 `sslmode=verify-full`이나 `sslmode=verify-ca`를 적어요. 인증서를 낸 CA를 이 기계가 믿지 않으면 `sslrootcert=<파일>`도 줘요. `sslmode`를 적지 않으면 드라이버는 `require`로 접속하는데, 이것은 인증서를 확인하지 않아서 거부해요. 호스트가 여럿이면 하나라도 다른 기계일 때 이 규칙을 적용해요.

### 서버는 한 대 (ADR-0212)

클로즈드 베타는 서버 한 대만 지원해요(쿠버네티스의 StatefulSet은 `replicas: 1`). 한도 장부, 이벤트 로그, 멱등 기록 같은 것이 서버 메모리에 있어서 두 대를 띄우면 서로 모르고 어긋나기 때문이에요. 여러 대(고가용성)는 나중에 따로 다뤄요. PostgreSQL 자체의 HA와는 상관없어요.

- `-store postgres`의 서버는 시작하면서 데이터베이스에 서버 잠금을 하나 잡아요(연결 하나를 서버가 사는 동안 쥐어요). **두 번째 서버는 이 잠금을 못 잡아서 시작하지 않고**, 로그에 이유(`another server is running on this database`)와 해결 방법(다른 서버를 멈추거나 `replicas: 1`)을 남기고 종료 코드 1로 끝나요. 서버가 죽으면 PostgreSQL이 잠금을 놓아서 지울 것이 없어요.
- **롤링 재시작**처럼 새 서버가 옛 서버가 끝나기 전에 뜨면, 새 서버는 1초마다 다시 시도하며 최대 60초 기다려요(파드의 종료 유예는 45초예요). 그래도 못 잡으면 위처럼 거부해요.
- 서버가 데이터베이스와 연결이 끊기면(장애 조치, 네트워크) 로그에 경고를 남기고 잠금을 다시 잡아요. 그 사이 다른 서버가 잡았으면 이 서버는 오류를 남기고 멈춰요. 데이터베이스에 닿지 않는 동안에는 계속 다시 시도하고 서버는 돌아요(어차피 쓸 수 없는 상태예요). 끊긴 사이에 두 번째 서버가 떴다면 첫 서버가 알아챌 때까지(최대 5초) 둘이 함께 쓸 수 있어요.
- 파일 저장소는 폴더 잠금이 같은 일을 하고, 메모리 저장소는 나눌 것이 없어요. 명령줄은 이 데이터베이스 잠금을 잡지 않아서 서버가 도는 동안에도 쓸 수 있어요. 다만 정의를 폴더에 바로 쓰는 명령 넷(`ingest import`, `ingest run`의 `-source`와 `-mapping`, `model apply`, `definitions revert`)은 폴더의 `SERVING` 잠금을 걸어 보고, 서버가 폴더를 맡고 있으면 쓰지 않아요(아래 "서버가 맡은 폴더는 명령이 쓰지 않아요"). `secret` 명령과 `admin` 명령은 이 막이 없어요.

### PostgreSQL 연결의 풀과 규칙

- **PostgreSQL 18 이상**이어야 해요. 더 낮은 서버에 붙으면 이유를 알리고 시작하지 않아요(ADR-0084).
- 연결은 풀 셋이에요: 쓰기(주 서버만), 읽기, 임의 질의. 이 풀 셋을 서버는 부분마다 따로 열어요: KG 저장소, 그래프 저장소, 관측성의 기록, `-source-ingestion`의 수집 기록, `-queries`의 질의. 서버 하나가 PostgreSQL에 쓰는 연결은 전부 합쳐 **`-db-max-connections`(기본 40, 서버 잠금 연결 하나 포함)를 넘지 않아요**. 켜진 부분들이 이 예산을 비중대로 나눠 쓰고(KG 저장소가 가장 크고 수집 기록이 그다음이에요), 기능을 더 켜도 합계는 그대로예요. PostgreSQL의 기본 `max_connections`(100)에서 백업·복제·관리용 여유를 남기려는 값이에요. 예산이 켜진 부분들이 일하는 데 필요한 최소(전부 켜면 32)보다 작으면 서버는 필요한 수를 알려 주고 시작하지 않아요. `-store-write-conns`, `-store-read-conns`, `-store-query-conns`를 주면 모든 풀 셋의 그 풀 크기가 되고, 그 합이 예산을 넘어도 시작하지 않아요(예산을 올리거나 크기를 줄이세요). 서버는 시작할 때 실제로 연 풀 셋의 수와 최대 연결 수, 예산, 부분별 나눔을 로그(`db_pool_sets`, `db_connections_max`, `db_connections_budget`, `db_connections_by_part`)에 남겨요. `max_connections`는 예산에 명령줄(`ingest run`, `admin`)이 쓰는 몫을 더한 값보다 크게 두세요. 수집은 서버 하나가 한꺼번에 네 번(`MaxRunning`)까지 돌고, 그만큼의 쓰기 연결은 예산이 작아도 보장돼요. KG 저장소에는 감사 기록만 쓰는 연결이 하나 더 있어서, 수집이 쓰기 연결을 모두 쥐고 있어도 읽기의 감사 줄이 막히지 않아요(ADR-0220). 질의의 읽기 풀은 4분의 1(최소 1개)을 조회 전용으로 비워 두고, 나머지만 질의가 써요. 이 몫이 다 찼을 때 새 읽기는 기다리지 않고 바로 429(`rate_limited.concurrency`)를 받아요. 최신 데이터를 기다리는(`min_seq`) 읽기는 서버 전체에서 한꺼번에 64개까지만 받아요. 새 연결은 풀 셋마다 따로 초당 `-store-new-conns-per-second`(20)개까지만 열어요.
- 서버는 PostgreSQL 연결의 소켓에 TCP keepalive와 `TCP_USER_TIMEOUT`을 걸어서, 상대가 아무 말 없이 사라진 연결(방화벽이 조용히 끊는 경우 따위)을 몇십 초 안에 알아채요. 기본값은 keepalive 유휴 10초(`-store-tcp-keepalive-idle`), 간격 5초(`-store-tcp-keepalive-interval`), 3회(`-store-tcp-keepalive-count`)와 `TCP_USER_TIMEOUT` 30초(`-store-tcp-user-timeout`)예요. 쉬는 연결은 25초, 쓰던 연결은 30초 안에 닫히고, 다음 요청이 새 연결을 열어요. 음수를 주면 그 설정을 꺼요. `TCP_USER_TIMEOUT`은 Linux에만 있어요. 연결 문자열에는 이 값들을 적지 않아요(아래 규칙).
- 읽기만 다른 서버(복제본)로 보내려면 그 연결 문자열을 파일에 적고 `-store-read-dsn-file`로 알려요. 없으면 `-store-dsn-file`의 것을 같이 써요. 연결 문자열은 호스트를 여럿 적을 수 있어요(`host=a,b`). 쓰기 풀은 `target_session_attrs=read-write`를 제품이 넣어서 주 서버에만 붙어요. 그 키를 직접 적으면 거절해요.
- 연결 문자열에 드라이버가 모르는 키(`search_path`, `keepalives_idle` 등)를 적으면 서버의 시작 파라미터로 나가므로 거절해요. `PGHOST` 같은 `PG*` 환경 변수가 있어도 시작하지 않아요(드라이버가 연결 문자열에 없는 값을 환경에서 채워서요). 지우고 시작하세요.
- 서버가 읽기 전용이 되었거나 연결이 끊기면 그 풀의 연결을 모두 버리고 새로 열어요. 이때 요청 하나는 `pgconn_role_changed`나 `pgconn_connection_lost`로 실패하고 다시 시도하면 돼요. 커밋 응답을 받지 못한 쓰기는 `pgconn_outcome_unknown`이에요. 적용 단계는 KG의 헤드 행(마지막 적용 ID를 가진 행)을 보고 커밋됐는지 스스로 판단해요.


- 같은 기계의 데이터베이스(`127.0.0.1`, `::1`, `localhost`, 유닛스 소켓)는 확인하지 않아요.
- 사설망이나 터널 같은 다른 수단으로 접속을 보호한다면 `-allow-unverified-db-tls`로 시작할 수 있어요. 시작 로그에 경고가 남아요.
- 개발 모드와 `-store file`에는 영향이 없어요.

### 오래된 이력 지우기 (ADR-0240)

PostgreSQL 서버는 KG마다 쌓이는 이력과 변경 기록을 기간으로 지워요. 지우지 않으면 데이터베이스가 끝없이 커져요. 무엇을 얼마나 지우는지는 시작 옵션으로 정해요.

| 옵션 | 기본값 | 지우는 것 |
|---|---|---|
| `-history-retention-days` | 365 | 이 기간보다 오래된 객체와 링크의 옛 버전(`object_hist`, `link_hist`)과 변경 기록(`change_entry`, `change_batch`, `identity_event`, 닫힌 식별자) |
| `-light-change-retention-days` | 7 | 값만 바뀐 것의 짧은 기록(`light_change`)과 그 변경 묶음 |

- **업그레이드한 직후부터 지우기 시작해요.** 이 기능이 없던 버전에서 올리면 기본값(365일과 7일)보다 오래된 이력이 첫 순회에서 바로 지워지고 되돌릴 수 없어요. 더 오래 두려면 업그레이드 전에 옵션을 크게 주거나 `0`(지우지 않음)으로 주세요. 지운 뒤에는 백업에서만 되살려요. 음수는 시작할 때 거절해요.
- 서버는 시작하고 10분 뒤에 처음, 그 뒤 한 시간마다 모든 KG를 돌아요. 한 번에 10분까지만 일하고 못 끝낸 것은 다음 순회가 이어서 해요. 수집 실행의 적용과 서로 기다리지 않아요. 열린 큰 적용이나 복원이 있거나 적용기가 일하고 있으면 그 순회에서는 기준을 올리지 않고 다음으로 미뤄요.
- **지운 것보다 오래된 시점은 읽을 수 없어요.** 그런 `change_seq`나 `kg_version_id`로 읽으면 410 `stale.history_expired`예요. 응답의 `params.oldest_readable_at`(그리고 KG를 통째로 읽는 호출자에게는 `oldest_readable_seq`)가 읽을 수 있는 가장 오래된 시점이에요. `GET /v1/kgs/{kg}`의 `history_floor_at`(`history_floor`)가 미리 알려 줘요. 복원(`kg restore`)도 그 번호보다 앞으로는 못 해요.
- **FalkorDB 복사**는 마지막으로 복사한 번호 뒤의 변경 기록이 지워졌으면 이어 붙이지 않고 KG 전체를 다시 적재해요. 며칠 동안 복사를 멈췄다 켜면 한 번 전체 적재가 일어나요.
- **무엇을 했는지 보는 곳.** 서버 시작 로그에 `praxium keeps the history`(두 기간), 순회마다 KG별 `history_pruned` 로그 한 줄과 감사 기록 한 줄(`history_pruned`, 지운 표별 행 수), `GET /v1/server-info`(운영자, 관리자)의 `history_retention`(기간, KG마다 기준 번호와 마지막 실행, 마지막 실패 이유, 지운 행 수)이 있어요.
- **디스크 공간.** 지운 자리는 같은 표가 다시 써서 표 크기는 보존 기간 분량에서 멈춰요. 하지만 파일 크기를 운영체제에 돌려주지는 않아요. 오래 쌓인 설치는 첫 순회가 몇 시간 걸리고, 그동안 디스크 사용량이 줄지 않아요. 한 표에서 10만 행 이상 지우면 그 표를 `VACUUM (ANALYZE)`로 정리해요. 파일 자체를 줄이려면 점검 시간에 운영자가 `VACUUM FULL`이나 재구성을 해요.
- 지우지 않는 것: 봉인한 버전과 그 부분합, 순서 이벤트, 객체와 링크의 등록부, 원본 레코드(소스의 현재 상태만 담아요), 감사 기록(`-audit-retention-days`가 따로 정해요).

## 6. 에이전트용 MCP 인터페이스(읽기 전용)

`POST /mcp`는 KG를 읽는 MCP 인터페이스예요(ADR-0062, ADR-0068). 운영 모드에서는 기본으로 꺼져 있어서 `-mcp`를 줘야 켜져요. 켜면 서버가 같은 주소와 포트에서 `/mcp`를 제공해요.

```
praxium api serve -addr 127.0.0.1:8080 -store file -store-data-dir /var/lib/praxium -mcp
```

- **허용하는 토큰**: 토큰이 가진 역할이 `viewer` 하나뿐인 서비스 계정의 토큰만 허용해요(`praxium admin account create`로 만들고 `viewer`만 주거나, 다른 역할이 있는 계정이면 `viewer`로 좁혀 토큰을 발급해요). 사람의 토큰이나 `viewer` 말고 다른 역할이 있는 토큰은 HTTP 403 `permission.mcp_not_allowed`이고 본문에 이유가 있어요. 개발 모드와 `local`의 실행용 토큰은 허용해요.
- **한도**: 계정마다 동시 호출 4, 분당 호출 120, 시간당 읽는 객체 20000이 시작값이에요(ADR-0190). `-mcp-concurrent`, `-mcp-calls-per-minute`, `-mcp-objects-per-hour`로 바꾸고 0은 한도 없음이에요. 넘은 호출은 기다리지 않고 `rate_limited` 코드와 기다릴 초를 받아요. 시간당 읽는 객체 수는 REST로 읽은 것도 같은 계정 몫에서 함께 세고(같은 토큰으로 입구를 바꿔도 피할 수 없어요), REST는 한도를 넘으면 429와 `Retry-After`를 받아요(ADR-0213). 값은 서버 프로세스의 메모리에서 세므로 서버가 여러 대면 대수만큼 늘어요. `kg_reachable`과 저장한 질의의 툴은 `-queries`로 띄운 서버에서만 답해요.
- **브라우저**: 브라우저가 아닌 클라이언트는 `Origin`을 보내지 않아서 그대로 받아요. 브라우저에서 부르려면 `-mcp-allowed-origins https://console.example`처럼 출처를 적어요(쉼표로 여럿). 목록에 없는 `Origin`은 403이에요. 서버를 루프백 주소에 묶었고 `-behind-proxy`를 주지 않았으면 `Host`도 루프백 이름(`localhost`, `127.0.0.1`, `::1`)만 받아요. 프록시 뒤(`-behind-proxy`)에서는 프록시가 바깥 이름을 `Host`로 넘기므로 `Host`는 보지 않고 `Origin`과 토큰만 봐요.
- **꺼져 있을 때**: `/mcp`와 `/.well-known/` 아래는 JSON 404이고 웹 화면이 대신 나오지 않아요.
- **지켜볼 것**: 툴을 부를 때마다 로그에 `read_record: true`인 `mcp_read` 줄이 한 줄 남아요(토큰 ID, 추적 ID, 툴, 프로토콜 버전, 클라이언트 이름, 걸린 시간). 프로토콜 버전별 요청 수와 버전 헤더가 없어 거절한 수는 `kg_whoami`의 `server.requests_by_version`에서 봐요(프로세스가 뜬 뒤의 숫자예요).

## 6-1. 웹 화면에서 로그인하기와 브라우저 호출 (ADR-0221)

사내 웹 화면을 쓰는 사람이 자기 계정으로 로그인해서 이 API를 쓰게 하는 방법이에요. 프락시움에는 로그인 화면도 세션도 쿠키도 없어요. 회사의 OpenID Connect(OIDC) 제공자가 내준 **액세스 토큰을 검증하기만 하는 서버**(리소스 서버)로 동작해서, 다른 사이트가 사용자의 브라우저를 이용해 요청을 보내는 일(CSRF)의 길이 없어요. 토큰을 갱신하는 일은 제공자와 화면의 몫이에요.

### 흐름

1. 화면이 제공자와 인가 코드 + PKCE로 로그인해서 액세스 토큰(JWT)을 받아요.
2. 화면이 요청마다 `Authorization: Bearer <액세스 토큰>`을 보내요.
3. 프락시움이 서명(RS256 또는 ES256, 제공자가 공개한 키), 발급자, 대상, 만료(`exp`), 시작 시각(`nbf`)을 검사하고, 토큰의 그룹을 역할과 권한 부여로 바꿔요.
4. 서비스 계정의 내장 토큰(`pxm_...`)은 그대로 함께 쓸 수 있어요. 토큰의 모양으로 어느 쪽인지 정해요.

제공자 쪽에서 해 둘 일: 화면을 공개 클라이언트로 등록하고(비밀 없이 PKCE), 액세스 토큰이 JWT(RS256 또는 ES256)로 나오게 하고, 토큰의 대상(`aud`)을 이 API의 이름(예: `api://praxium.example.test`)으로 하고, 사용자의 그룹이 토큰의 클레임에 들어가게 해요. 대상은 화면의 클라이언트 ID가 아니라 이 API의 이름이어야 해요. 그래야 제공자가 다른 용도로 내준 토큰을 여기서 받지 않아요.

### 켜기

운영 모드에서만 켜져요. 플래그가 없으면 이 기능은 꺼져 있고 서버는 전과 같아요.

```
praxium api serve -store postgres -store-dsn-file /etc/praxium/dsn ... \
  -oidc-issuer https://id.example.test \
  -oidc-audience api://praxium.example.test \
  -oidc-rules-file /etc/praxium/oidc-rules.json \
  -api-allowed-origins https://console.example.test
```

규칙 파일은 그룹마다 역할을 줘요. `kgs`와 `max_grade`를 적으면 그 KG에서 그 등급까지만 읽는 부여가 만들어지고, 적지 않으면 배포 전체에서 `open` 등급이에요.

```json
{"rules": [
  {"group": "example-viewers", "role": "viewer", "kgs": ["prod"], "max_grade": "restricted"},
  {"group": "example-operators", "role": "operator"},
  {"group": "example-admins", "role": "admin"}
]}
```

| 플래그 | 뜻 |
|---|---|
| `-oidc-issuer` | 제공자의 발급자 주소예요(토큰의 `iss`와 같은 글자). 이것을 주면 켜져요. 키는 `<발급자>/.well-known/openid-configuration`(discovery 문서)이 가리키는 키 목록에서 읽어요. |
| `-oidc-audience` | 이 API의 토큰이 `aud`에 가지는 값이에요. 필수예요. |
| `-oidc-rules-file` | 위의 규칙 파일이에요. 필수예요. 모르는 필드, 모르는 역할, `ingester`(서비스 계정용), 잘못된 KG 이름이나 등급이 있으면 서버가 시작하지 않아요. |
| `-oidc-groups-claim` | 그룹이 든 클레임이에요(목록이나 글 하나. `a.b`는 객체 `a`의 `b`). 기본은 `groups`예요. |
| `-oidc-username-claim` | 사람의 이름을 만들 클레임이에요. 기본은 `preferred_username`이에요. |
| `-oidc-ca-file` | 제공자의 인증서가 이 기계가 믿는 기관의 것이 아닐 때 그 기관의 PEM 파일이에요. |
| `-oidc-clock-skew` | 제공자와 이 서버의 시계 차이를 얼마나 봐줄지예요(기본 1분, 최대 5분). |

제공자에 닿는 연결은 소스에 접속할 때와 같은 바깥 연결 규칙(egress)을 따라요. 인증서를 늘 확인하고, 리다이렉트를 따라가지 않고, 늘 막는 주소(메타데이터 서비스, 링크 로컬, 멀티캐스트)와 이 서버 자신의 주소에는 연결하지 않으며, 암호화 없는 `http`는 루프백에만 가요. 제공자는 서버가 시작할 때가 아니라 첫 토큰이 올 때 처음 불러요. 그래서 제공자가 내려가 있어도 서버와 서비스 계정은 시작해요.

### 사람과 권한

- **사람 한 명 = (발급자, `sub`) 하나.** 로그인한 사람은 사용자 기록 하나가 되고(`praxium admin user list`에 `<이름>-<해시 8자>` 모양의 이름으로 나와요), 감사 기록의 `actor`, 계정별 한도(초당 호출, 동시 호출, 시간당 읽는 객체 수), 권한 부여가 모두 그 사람 단위예요. 사용자 이름이 바뀌어도 같은 기록을 써요.
- **그룹 → 역할.** 규칙이 역할을 하나라도 주는 사람이 처음 로그인하면 기록이 자동으로 만들어져요. 규칙이 아무 역할도 주지 않는 사람(어느 그룹도 규칙에 없음)은 기록 없이 **역할 없는 사람**으로 로그인돼요. `GET /v1/tokens/current`는 되고 역할이 필요한 경로는 모두 403이에요. 화면은 이것으로 "권한이 없어요" 안내를 보여 줘요.
- **로그인할 때마다 맞춰요.** 토큰의 그룹이 곧 지금의 그룹이에요. 역할과 규칙이 만든 부여가 토큰에 맞게 늘고 줄어요. 그룹을 떠난 사람의 역할과 그 부여는 회수되고, 관리자가 손으로 만든 부여(`POST /v1/grants`)는 그대로예요. 규칙이 만든 부여는 사유가 `oidc:`로 시작하고 `granted_by`가 `(identity provider sign-in)`이에요. 이 부여를 손으로 거둬도 다음 로그인에 규칙대로 다시 만들어져요. 좁히려면 규칙을 고쳐요.
- **즉시 차단.** 사람을 막으려면 `praxium admin user disable <이름>`을 해요. 다음 요청부터 거절돼요. 그룹의 변화는 **새 토큰부터** 반영되니 제공자에서 액세스 토큰의 수명을 짧게(15분에서 1시간) 두세요.
- **MCP.** 사람의 토큰은 읽기 전용 MCP 인터페이스(6절)가 받지 않아요. 전과 같아요.

### 거절됐을 때

| 응답 | 뜻 |
|---|---|
| 401 `auth.token_invalid` | 서명, 발급자, 대상, `nbf`, 알고리즘, 키 중 하나가 맞지 않아요. 이유는 서버 로그의 `a token of the identity provider is refused`(`reason`, `key_id`) 줄에 있어요. 토큰의 값은 로그에 나오지 않아요. |
| 401 `auth.token_expired` | 토큰이 끝났어요. 화면이 제공자에서 새 토큰을 받아요. |
| 503 `server.unavailable` | 제공자의 키를 읽을 수 없어요(처음이거나 마지막 키가 하루보다 오래됐어요). 토큰이 나쁘다는 뜻이 아니에요. 로그에 `the keys of the identity provider could not be read`가 있어요. |
| 403 `permission.role_missing` | 로그인은 됐지만 규칙이 이 사람에게 그 일의 역할을 주지 않았어요. |

제공자가 키를 바꾸면(키 교체) 새 키의 `kid`가 든 토큰이 오는 즉시 키 목록을 다시 읽어요. 모르는 `kid`가 계속 와도 다시 읽는 것은 1분에 한 번이에요. 알고리즘은 토큰이 말하는 대로 따르지 않고 RS256과 ES256만 받아요(`none`과 공유 비밀 방식은 거절).

### 브라우저에서 다른 출처로 부르기 (CORS)

화면을 API와 다른 주소(출처)에서 내면 브라우저가 먼저 사전 요청(`OPTIONS`)을 보내요. `-api-allowed-origins`에 화면의 출처를 쉼표로 적으면 서버가 토큰 없이 사전 요청에 답하고(허용 메서드 `GET, POST, PUT, PATCH, DELETE`, 허용 헤더 `Authorization`, `Content-Type`, `Accept`, `Idempotency-Key`, `If-Match`, `If-None-Match`, `Last-Event-ID`, `Traceparent`) 답에 `ETag`, `Location`, `Retry-After`, `RateLimit`, `RateLimit-Policy`, `Idempotent-Replayed`, `X-Trace-Id`를 화면이 읽을 수 있게 열어요. `-api-cors-max-age`(기본 10분, 최대 24시간)가 브라우저가 사전 요청의 답을 기억하는 시간이에요.

- 기본은 빈 목록이고, 비어 있으면 CORS는 꺼져 있어요. 출처는 통째로 비교해요(`https://console.example.test`와 `https://console.example.test:8443`은 다른 출처예요). `*`, `null`, 경로가 있는 값은 서버가 시작하지 않아요.
- 자격 증명(쿠키)은 어떤 답에서도 허용하지 않아요. 토큰이 헤더에 있어서 필요 없어요.
- 목록에 없는 출처의 사전 요청은 403이고 로그에 한 번 남아요(`a page of an origin that is not allowed called the API`).
- MCP(`/mcp`)는 따로 `-mcp-allowed-origins`를 써요.

### 같은 출처로 붙이기 (역방향 프록시)

화면과 API를 같은 출처로 내면 CORS가 필요 없어요. 내장 화면을 끄고(`-web=false`) 프록시가 화면의 파일과 `/v1/`을 한 주소로 내요. nginx 예예요.

```
server {
  listen 443 ssl;
  server_name console.example.test;
  root /srv/console;                      # 화면을 빌드한 파일
  location / { try_files $uri /index.html; }
  location /v1/ {
    proxy_pass http://127.0.0.1:8080;     # praxium api serve -addr 127.0.0.1:8080 -behind-proxy -web=false
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_buffering off;                  # 이벤트 스트림이 바로 가게 해요
    proxy_read_timeout 1h;
  }
}
```

프록시는 `Authorization`과 `Idempotency-Key`, `If-Match`를 그대로 넘겨요. 이 방식에서는 `-api-allowed-origins`를 주지 않아도 돼요. 서버는 `-behind-proxy`와 함께 시작하고 호출자의 주소는 `X-Forwarded-For`의 마지막 값이에요(2절).

### 이벤트 스트림은 fetch로 읽기

표준 `EventSource`는 요청 헤더를 붙일 수 없어서 `GET /v1/events/stream`에 쓸 수 없어요. 주소에 토큰을 넣는 방법은 **없어요**(주소의 토큰은 어떤 경로에서도 읽지 않고 401이에요. 주소는 프록시와 서버 로그와 브라우저 기록에 남아요). 화면은 `fetch`로 헤더를 붙이고 본문을 읽어요. 끊기면 마지막 `id`를 `Last-Event-ID`로 보내 이어 받고, 제공자의 토큰이 끝나서 서버가 스트림을 닫으면 새 토큰으로 다시 붙어요.

```ts
async function follow(getToken: () => Promise<string>, onEvent: (id: string, kind: string, data: string) => void, lastId = "") {
  for (;;) {
    const res = await fetch("/v1/events/stream", {
      headers: { Authorization: `Bearer ${await getToken()}`, Accept: "text/event-stream", ...(lastId ? { "Last-Event-ID": lastId } : {}) },
    });
    if (res.ok && res.body) {
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = "";
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += value;
        for (let end = buffer.indexOf("\n\n"); end >= 0; end = buffer.indexOf("\n\n")) {
          const lines = buffer.slice(0, end).split("\n");
          buffer = buffer.slice(end + 2);
          const field = (name: string) => lines.find((l) => l.startsWith(`${name}: `))?.slice(name.length + 2) ?? "";
          if (field("id")) lastId = field("id");
          if (field("event")) onEvent(field("id"), field("event"), field("data"));
        }
      }
    }
    await new Promise((resolve) => setTimeout(resolve, 3000));
  }
}
```

## 7. 시크릿: 소스의 비밀번호와 토큰

소스(데이터베이스나 API)에 접속하는 비밀번호와 토큰은 `praxium secret`으로 데이터 폴더에 넣어요(ADR-0076). 서버 없이 데이터 폴더에 바로 넣거나(서버가 PostgreSQL 저장소로 떠 있어도 폴더는 읽기만 하므로 그대로 할 수 있어요), 서버가 있으면 REST(`POST /v1/secrets`, `POST /v1/secrets/{id}/versions`, `PATCH`, `DELETE`. `operator`나 `admin` 역할)로 넣어요. 값은 암호화해서 `secrets.json`에 두고, 어떤 명령도 어떤 경로도 값을 다시 보여 주지 않아요. 아래의 값과 주소는 모두 지어낸 것이에요.

```
praxium secret put db_main -kind password -data-dir /var/lib/praxium -scope src_db -host db.example.test:5432 < ./db-credentials.txt
praxium secret list -data-dir /var/lib/praxium
praxium secret show db_main -data-dir /var/lib/praxium
```

- **값 규칙.** 값은 한 줄이고 끝의 줄바꿈 하나(`\n`이나 `\r\n`)는 값이 아니에요. NUL이나 다른 제어 문자(U+0000에서 U+001F, U+007F), 맨 앞의 BOM이 있으면 거절해요. `-field`의 파일은 보통 파일이어야 해요. 위 예의 `db-credentials.txt`는 첫 줄이 `username`, 둘째 줄이 `password`예요(파일 권한은 `chmod 600`으로 해 두고 쓴 뒤 지워요).
- **값은 인자로 줄 수 없어요.** 프로세스 목록과 셸 기록에 남기 때문이에요. 필드마다 파일(`-field token=./token.txt`)로 주거나 표준 입력에서 한 줄에 하나씩(비밀번호는 `username`, `password` 순서, 토큰은 한 줄) 파이프로 줘요. 화면에서 직접 입력하는 것은 지원하지 않아요. 값이 화면에 보이기 때문이에요.
- **`put`은 새 시크릿만 만들어요.** 있는 id에는 `praxium secret rotate <id>`로 새 버전을 더해요. 가장 높은 번호의 버전이 쓰이고 옛 버전은 `praxium secret retire <id> -version N`으로 폐기할 때까지 남아요. 폐기한 버전의 값은 지워지고 되돌릴 수 없어요.
- **누가 쓸 수 있는지를 정해요.** `-scope`(소스 id, 쉼표로 여럿)와 `-host`(`호스트:포트`)를 주지 않으면 아무도 쓸 수 없어요. 나중에 `set-scope`와 `set-hosts`로 바꿔요. 소스가 정말 있는지는 아직 확인하지 않아요.
- **마스터 키 파일.** 처음 시크릿을 넣을 때 만들고 위치를 알려 줘요. `-secrets-key-file`이 없으면 사용자 설정 폴더 아래 `praxium/keys/`에 데이터 폴더의 식별자(폴더 안의 `FOLDER_ID`)로 이름을 붙여요. 폴더를 옮겨도 같은 키를 찾아요. 데이터 폴더 안에는 둘 수 없어요. 폴더의 백업이 키를 함께 가져가기 때문이에요. **키 파일은 따로 백업해 둬요.** 잃으면 시크릿을 열 수 없고, 지우고(`delete`) 다시 넣어야 해요. 키 파일과 `secrets.json`은 소유자만 읽을 수 있어야 하고(`chmod 600`), 아니면 명령이 거절하고 고치는 법을 말해요.
- **서버가 도는 동안에도 써요.** 시크릿은 정의가 아니라서 서버가 맡은 폴더에도 `put`, `rotate`, `retire`, `set-scope`, `set-hosts`, `delete`를 할 수 있고, 서버는 실행마다 시크릿을 새로 읽어요("서버가 맡은 폴더는 명령이 쓰지 않아요"는 정의를 쓰는 명령에만 해당해요). 같은 폴더를 `ingest run`이 쓰고 있는 짧은 순간에는 "쓰고 있으니 잠시 뒤에 다시 하라"로 실패할 수 있어요. `list`와 `show`는 잠금 없이 돼요.
- 종료 코드는 0(됨), 1(실패), 2(명령줄이 틀림)이고 `--json`을 주면 표 대신 JSON을 내요. 오류에는 코드(`secret_master_key_missing` 같은 것)와 고치는 법이 있어요.
- **알아 둘 한계(ADR-0076).**
  - 기본 키 위치는 명령을 실행한 사용자의 설정 폴더예요. 다른 계정으로 도는 서버나 홈이 일회용인 컨테이너는 `-secrets-key-file`을 줘야 해요.
  - 그룹이나 다른 사용자가 읽을 수 있는 권한(`mode & 0077`이 0이 아님)은 거절해요. 링크인 키 파일은 `-secrets-key-file`로 **명시했을 때만** 링크 하나를 따라가요(아래 "마스터 키를 먼저 만들기"). 기본 위치의 링크는 거절해요.
  - 키 파일을 데이터 폴더 안에 하드 링크로 두는 것은 "데이터 폴더 밖" 검사가 알아채지 못해요. 하드 링크를 지원하지 않는 파일 시스템에서는 키 파일과 `FOLDER_ID`를 만들 수 없어 명령이 실패해요. 권한 비트가 없는 파일 시스템에서는 파일이 느슨하게 보여 읽기를 거절해요.
  - `list`와 `show`는 레코드 전체를 묶는 인증 태그를 검증하지 않아요. 폴더 권한 0700은 명령이 만드는 폴더에만 해당해요.
  - 저장소에 있는 시크릿을 암호화한 키와 다른 키로는 키를 쓰는 명령(`put`, `rotate`, `retire`, `set-scope`, `set-hosts`) 모두 못 해요(오류에 두 키 id만 나와요). `-secrets-key-file`에 빈 값을 주면 명령줄 오류예요. `FOLDER_ID`가 없거나 깨졌으면 `-secrets-key-file`로 키를 지정해요.

### 마스터 키를 먼저 만들기, 링크인 키 파일 (ADR-0132)

시크릿을 넣기 전에 키 파일만 만들 수 있어요. 오케스트레이터(예: Kubernetes)의 시크릿에 키를 먼저 넣고 서버와 명령이 그 경로를 읽게 할 때 써요. 아래의 경로는 지어낸 것이에요.

```
praxium secret keygen -secrets-key-file /secure/praxium/master.key
praxium secret put db_main -kind password -data-dir /var/lib/praxium -secrets-key-file /etc/praxium/keys/master.key < ./db-credentials.txt
```

- `keygen`은 키 파일 하나만 만들어요. `-secrets-key-file`은 마스터 키를, `-hash-key-file`은 설치마다 하나인 해시 키(ADR-0244)를 만들어요. 둘 중 하나만 줘요. 이미 있는 파일이나 링크 위에는 만들지 않고 거절해요. 권한은 0600이고 없는 폴더는 0700으로 만들어요. `-data-dir`을 주면 그 폴더 안의 경로를 거절해요(다른 명령과 같은 규칙이에요). 출력에는 파일 경로와 키 id만 있고 키는 없어요. 시크릿을 넣는 명령은 있는 키를 쓰고 다른 키를 만들지 않아요.
- **링크인 키 파일.** 오케스트레이터의 시크릿 볼륨은 파일을 링크로 줘요(`master.key` → `..data/master.key`, `..data` → 그때의 폴더). `-secrets-key-file`로 명시한 파일이 링크이면 **링크 하나만** 따라가요. 대상은 보통 파일이고, 소유자만 읽을 수 있어야 하고(`mode & 0077`이 0), 데이터 폴더 밖이어야 해요. 링크의 링크, 대상이 없는 링크(링크를 거쳐 키를 만들지 않아요), 대상이나 링크가 데이터 폴더 안인 경우는 거절해요. 대상까지 가는 길의 폴더 링크(`..data`)는 다른 경로처럼 풀어요. 볼륨의 파일 권한은 0400(`defaultMode`)으로 둬요. 배포 설정 때문에 그룹이 읽을 수 있게 되면 거절돼요. Kubernetes에서 데이터 폴더의 볼륨에 `fsGroup`을 주면 kubelet이 Secret 볼륨의 파일에도 그룹 읽기(0440)를 더하므로 키 Secret을 서버 컨테이너에 직접 마운트할 수 없어요. 설치 안내서는 init 컨테이너가 서버 사용자 소유의 0400 복사본을 메모리 볼륨에 만들어요([Kubernetes에 설치하기](install-on-kubernetes.md), ADR-0136).
- 기본 위치(설정 폴더 아래 `praxium/keys/`)의 키 파일과 데이터 폴더 안의 파일(`secrets.json`, `FOLDER_ID`)은 지금처럼 링크를 거절해요. 웹훅 키 파일도 `-secrets-key-file`로 명시하면 같은 규칙이에요.

### 소스 정의 가져오기 (ADR-0132)

소스 정의와 그 매핑 정의를 넣는 길은 둘이에요. 아래의 파일 이름과 주소는 지어낸 것이에요.

**서버가 있을 때(ADR-0252).** 서버를 지정하고(`-endpoint`, `PRAXIUM_ENDPOINT`, `-config`) `-data-dir`을 주지 않으면 소스와 매핑이 **하나의 제안**으로 서버에 가요. 서버가 위험 등급을 매기고, 등급이 요구하는 사람이 승인한 뒤에 병합해요. 명령은 제안 번호, 등급, 아직 모자란 승인(`still needed`)을 말하고 끝나요. 같은 파일로 명령을 다시 실행하면 새 제안을 열지 않고 이미 열어 둔 제안을 `already proposed: <번호>`로 말해요. 같은 사람이 같은 변경으로 열어 둔 제안이 검토 중이거나 승인된 채 있으면 서버가 그 제안을 돌려주기 때문이에요. 타입의 오버레이를 보내는 `model apply`도 같고, 같은 파일을 몇 번 보내도 속성 번호가 새로 쓰이지 않아요. 저장은 승인과 병합 뒤예요(`POST /v1/proposals/{id}:approve`, `:merge`). 토큰은 `editor` 역할이면 돼요.

```
praxium ingest import -endpoint https://praxium.example.test -token $TOKEN -source ./cmdb-source.json -mapping ./cmdb-mapping.json -message "CMDB 소스 추가"
```

**서버가 없을 때나 처음 설치할 때.** `-data-dir`을 주면 데이터 폴더의 정의 저장소(조직 속성을 두는 그 저장소)에 바로 써요. 승인할 사람도 서버도 없는 처음 설치와 오프라인 기계를 위한 길이라서 위험 등급과 승인을 거치지 않아요. 그래서 명령이 그렇게 말하고, 감사 기록(`audit: true` 로그 줄)에 남아요. 서버가 그 폴더를 맡고 있으면 이 길은 막혀요(아래 "서버가 맡은 폴더는 명령이 쓰지 않아요").

```
praxium ingest import -data-dir /var/lib/praxium -source ./cmdb-source.json -mapping ./cmdb-mapping.json -message "CMDB 소스 추가"
```

아래 설명은 두 길에 모두 맞아요(데이터 폴더에 쓰는 길의 세부는 그 길에만 해당해요).

- 소스는 종류 `source`의 항목, 매핑은 종류 `mapping`의 항목 하나가 되고 이름은 문서의 id예요. id가 없는 옛 매핑 파일은 소스의 id를 받아요. 같은 파일을 다시 가져오면 아무것도 쓰지 않고 그렇게 말해요(정의 세트 번호가 늘지 않아요).
- 저장하기 전에 저장소의 모든 소스와 매핑에 새 문서를 더해 함께 컴파일해요. 매핑은 id가 같은 소스나, 매핑이 읽는 데이터셋을 모두 정의하는 소스 하나와 짝지어요. 피드, 정제, 링크 정의의 id는 매핑 사이에서 겹치면 안 돼요. 틀린 것이 있으면 문서, id, 문서 안의 위치, 이유를 한 줄씩 모두 알려 주고 아무것도 저장하지 않아요.
- 정의에 적은 시크릿 값은 거절하고 값을 되풀이하지 않아요: `password=`, `token=`, `api_key=`, `secret=` 꼴의 값, 소스 정의에서 이름이 `password`, `token`, `api_key`, `secret`, `authorization` 같은 필드에 적은 글, 주소 속의 계정(`user:pass@`), 개인 키. 시크릿 참조(`{"secret_id": "…"}`)를 쓰고 값은 `praxium secret put`으로 넣어요. 아직 넣지 않은 시크릿을 가리켜도 저장은 돼요.
- `praxium ingest run`은 여전히 `-source`와 `-mapping` 파일을 읽어요. `-data-dir`을 주면 두 문서를 먼저 이렇게 저장한 뒤 저장된 모든 소스로 수집하고(ADR-0139), 저장된 정의는 아래의 PostgreSQL 서버도 읽어요.

### PostgreSQL 서버가 정의와 시크릿을 읽기 (ADR-0133)

PostgreSQL 저장소의 서버에 데이터 폴더를 주면 서버는 그 폴더에서 정의와 시크릿을 **읽고**, 폴더를 서버가 맡았다는 표시(`SERVING` 파일의 잠금)를 걸어요. 폴더는 서버를 시작하기 전에 있어야 해요. 서버가 도는 동안 `secret put`, `secret rotate`는 그대로 할 수 있고, 정의(조직 속성, 소스, 매핑)는 서버를 통해 제안으로 바꿔요. 아래의 경로는 지어낸 것이에요.

```
praxium api serve -store postgres -store-dsn-file /etc/praxium/dsn -store-data-dir /var/lib/praxium \
  -source-ingestion -secrets-key-file /etc/praxium/keys/master.key -source-plaintext-ranges 10.20.0.0/16
```

- 정의(조직 속성, 소스, 매핑)는 서버가 시작할 때 반영해요. 도는 동안에도 `-definitions-poll`(기본 10초, 0이면 끔)마다 바뀌었는지 확인해서, 다시 시작하지 않고 최신 정의를 반영해요. 이 기계의 폴더에 서버의 표시가 없을 때(서버가 같은 폴더를 다른 기계에서 읽는 경우처럼) `model apply`나 `ingest import`에 `-data-dir`과 함께 `-endpoint`와 `-token`을 주면 폴더에 쓴 뒤 바로 반영하라고 요청해요(`POST /v1/definitions:reload`, `operator` 역할). `-data-dir` 없이 `-endpoint`만 주면 정의를 폴더에 쓰지 않고 서버에 제안으로 보내요(위).
- `praxium definitions status --endpoint …`(`GET /v1/definitions-status`)는 서버가 쓰고 있는 정의 세트, KG마다 쓰는 정의 세트와 상태, 적용하지 못한 이유를 보여 줘요. `/v1/health/ready`의 `definitions`가 그 요약이에요. 정의가 깨져 있으면 서버는 이전 정의 세트로 계속 돌아요. 멈추지는 않아요(ADR-0162). 폴더가 없으면 시작하지 않아요(폴더는 위의 명령들이 만들어요).
- `GET /v1/health/ready`는 서버가 일을 받을 수 있을 때만 200이에요. KG를 두는 데이터베이스가 답하지 않으면 503 `server.unavailable`이고 `params.reason`이 `store_unreachable`이에요(종료 중이면 `draining`, 시작 중이면 `/v1/health/started`가 `starting`). 호출이 몰려도 데이터베이스에는 1초에 한 번만 물어요(ADR-0252). 쿠버네티스의 readiness probe가 이 경로를 보면 데이터베이스가 내려가 있는 동안 서버가 트래픽에서 빠져요.
- `-source-ingestion`은 기본이 꺼짐이에요. 켜면 `-store-data-dir`과 `-secrets-key-file`이 있어야 하고, 끄면 `-secrets-key-file`과 두 범위 플래그를 거절해요. 꺼져 있으면 시크릿 파일도 연결 문자열도 소스를 위해 읽지 않아요.
- 서버가 맡은 폴더는 명령이 쓰지 않아요(ADR-0252). 아래 "서버가 맡은 폴더는 명령이 쓰지 않아요"를 보세요.
- 실행은 시작할 때마다 정의와 시크릿을 그때의 내용으로 읽어요. 서버를 다시 시작하지 않아도 새로 넣은 정의와 바꾼 시크릿이 다음 실행에 쓰여요. 키 파일이 없거나 다른 키이면 그 실행만 설정 실패이고 서버는 그대로예요. 실행을 시작하고 보고 취소하는 REST 경로는 아래 절이에요.
- 켜진 서버는 실행을 서버 전체에서 4개까지 동시에 돌려요. 넘친 실행은 앞의 실행이 끝날 때까지 기다려요. 서버를 멈추면(종료 신호) 돌던 실행은 끝나지 않고 그 상태로 남아요(ADR-0134).
- 서버는 자기가 맡은 실행을 `-instance-name`의 이름으로 표시해요. 같은 이름으로 다시 뜬 서버는 남은 실행을 곧바로 이어받아요. 다른 이름의 서버는 그 실행의 임대(lease, 60초)가 끝난 뒤에 이어받아요. 실행을 이어받는 일은 서버가 요청 처리를 시작한 뒤 백그라운드에서 하므로 준비 상태(readiness)를 막지 않아요. 기본 이름은 이 기계의 호스트 이름과 리슨 포트예요. 쿠버네티스에서는 파드 이름을 넘겨요(예: `-instance-name=$(POD_NAME)`, 파드의 `metadata.name`을 환경 변수로). 한 기계에 서버 둘을 같은 포트로 띄우지는 않지만, 이름을 직접 줄 때는 서버마다 다르게 줘요. 같은 이름의 두 서버는 서로의 실행을 가져가요.
- 어느 소스도 서버가 리슨하는 주소와 서버 자신의 PostgreSQL(같은 서버의 다른 데이터베이스도)에 접속하지 못해요. 암호화 없는 연결(`http`, `sslmode=disable`)은 루프백과 `-source-plaintext-ranges`의 주소(IP와 CIDR, 쉼표로 구분, 이름은 받지 않아요)에만 가고, `-source-deny-ranges`의 주소는 거절해요. 클라우드 메타데이터 같은 항상 차단하는 주소는 어느 목록으로도 열리지 않아요.
- 파일 소스(`adapter: file`)는 서버가 `-source-inbox`로 정한 입력 폴더에서 읽어요(정의에는 경로가 아니라 파일 이름만 적어요). 입력 폴더 없이 뜬 서버는 파일 소스를 읽지 않아요. 그때는 `praxium ingest run`으로 읽어요. 입력 폴더에 직접 복사하지 않아도 `POST /v1/sources/{source_id}/uploads`로 파일을 올릴 수 있어요(아래 11절).


### 서버가 맡은 폴더는 명령이 쓰지 않아요 (ADR-0252)

정의를 `-data-dir`로 폴더에 바로 쓰면 위험 등급도 승인도 거치지 않아요. 그래서 서버가 도는 폴더에는 그 길을 막았어요.

- 서버(`api serve`, `local`)는 시작하면 데이터 폴더의 `SERVING` 파일에 운영체제의 공유 잠금을 걸고, 끝날 때까지 쥐고 있어요. 서로 다른 데이터베이스의 서버 둘이 한 폴더를 맡을 수 있어서 서버끼리는 잠금을 나눠 쥐어요. `SERVING`에는 아무것도 적지 않고, 서버마다 자기 항목 파일(`SERVING.<프로세스 번호>.<순번>`)에 프로세스 번호와 듣는 주소, 시작 시각을 적고 그 파일을 잠가요. 그래서 서버 둘 가운데 하나가 끝나도 다른 서버의 기록은 그대로예요.
- 서버는 0.5초마다 `SERVING`과 자기 항목 파일이 그대로인지 봐요(파일 상태를 두 번 읽는 일이라 부담이 없어요). 누가 지웠거나 다른 파일로 바꿨으면 서버가 다시 만들고 다시 잠그고 로그에 경고를 남겨요. 서버가 도는 폴더에서 이 파일들을 지우지 마세요. **한계.** 파일을 지운 뒤 서버가 다시 만들기까지의 최대 0.5초 동안에 명령이 시작하면 그 명령은 폴더를 얻어요. 폴더에는 방금까지 서버가 돌았다는 것을 믿을 만하게 알려 주는 표시가 남지 않아서(표시도 같은 도구가 지울 수 있어요) 명령은 이 경우를 서버가 없는 폴더와 구별하지 못해요. 서버가 시작할 때는 이미 끝난 서버의 항목 파일(잠금을 쥔 프로세스가 없는 것)을 지우고 로그에 남겨요.
- 정의를 폴더에 바로 쓰는 명령 넷(`ingest import`, `ingest run`의 `-source`와 `-mapping`, `model apply`, `definitions revert`)은 쓰기 전에 같은 잠금을 걸어 봐요. 서버가 쥐고 있으면 쓰지 않고, 누가 쥐고 있는지(살아 있는 서버마다 프로세스 번호와 주소)와 할 일을 말하고 끝나요. 할 일은 `-data-dir` 없이 서버를 지정해(`-endpoint` 주소 `-token` 토큰) 제안으로 보내는 거예요. `definitions revert`는 `POST /v1/definition-sets/{N}/restores`예요.
- 서버가 없으면 쓰고, "폴더에 바로 썼다"고 말하고(바뀐 것이 없어 아무것도 쓰지 않았으면 말하지 않아요), 정의 감사 기록에 남겨요. 처음 설치와 서버 없는 기계를 위한 길이에요. 명령은 쓰는 동안 같은 파일에 배타 잠금을 쥐어서 그 사이에 서버가 시작하지 못해요(서버는 몇 초 기다려요).
- 잠금은 운영체제가 쥐어 주는 거라서 서버가 죽거나 강제로 끝나도 곧 풀려요. 죽은 서버가 영영 폴더를 막지 않아요. 죽은 서버의 항목 파일은 잠금이 없어서 안내일 뿐이고, 명령은 그 파일을 지우고 "끝난 서버의 기록이 있지만 아무것도 쥐고 있지 않아 계속한다"고 말하고 써요. 잠금을 프로세스가 끝나도 풀지 못하는 시스템(리눅스와 macOS가 아닌 곳)에서는 기록이 주장으로 남아서, 서버가 없는 것을 확인한 사람이 `SERVING`과 `SERVING.*` 파일을 지워야 해요.
- 서버가 하나라도 폴더를 맡고 있으면 명령은 쓰지 못해요. 명령이 쓰는 동안 시작하는 서버는 10초쯤 기다린 뒤 누가 쓰고 있는지 말하고 시작하지 않아요.
- `secret put` 같은 시크릿 명령은 정의가 아니라서 이 막이 없고 서버가 도는 동안에도 해요. 서버가 다른 기계에서 폴더를 복사해 읽는 경우처럼 이 기계에 서버의 표시가 없으면 막을 수 없어요. 그런 경우의 변경은 서버의 REST로 해요.

### 수집 실행을 REST로 시작하고 보고 취소하기, 주기 실행 (ADR-0135)

`-source-ingestion`으로 뜬 서버는 소스와 실행의 REST 경로를 열어요. 시작과 취소는 `operator` 역할의 토큰이, 읽기는 읽을 수 있는 역할의 토큰이 해요. 켜지 않은 서버는 경로가 없는 것이 아니라 503 `server.feature_disabled`로 말해요(`params.feature`가 `source_ingestion`, `params.flag`가 `-source-ingestion`). 이 답은 서버를 다시 띄워야 바뀌니 다시 시도하지 말아요. 아래의 주소와 토큰은 지어낸 것이에요.

```bash
BASE=https://praxium.example.test
TOKEN=pxm_example_token_not_real

# 정의에 있는 소스와 마지막 실행(소스의 값, 접속 정보, 시크릿 이름은 나오지 않아요)
curl -sS -H "Authorization: Bearer $TOKEN" "$BASE/v1/sources"

# 실행 시작. 새 소스의 첫 실행은 accept에 first_apply를 줘야 해요
curl -sS -X POST "$BASE/v1/sync-runs" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: src_inventory-first-run-0001" \
  -d '{"kg":"main","source_id":"src_inventory","accept":["first_apply"]}'

# 실행 읽기와 목록(최신순, 페이지마다 100개까지)
curl -sS -H "Authorization: Bearer $TOKEN" "$BASE/v1/sync-runs/R-000007"
curl -sSg -H "Authorization: Bearer $TOKEN" "$BASE/v1/sync-runs?filter[source_id][equals]=src_inventory&limit=20"

# 취소 요청
curl -sS -X POST "$BASE/v1/sync-runs/R-000007:cancel" \
  -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: cancel-run-7-0001"

# 소스의 레코드가 지금 가진 문제(KG를 읽는 역할. 종류로 거르고 페이지마다 100개까지)
curl -sSg -H "Authorization: Bearer $TOKEN" "$BASE/v1/kgs/main/sources/src_inventory/record-problems?filter[kind][equals]=source_conflict"
```

- 시작은 202이고 `Location`이 `/v1/sync-runs/R-000007` 같은 주소예요. 실행의 번호는 제안(`P-000001`)처럼 접두사가 붙은 글자예요(`R-`은 실행, 트라이얼은 `T-`). 번호만(`7`) 보내면 404예요. 실행은 백그라운드에서 돌아요. `GET`으로 `stage`가 `succeeded`, `failed`, `canceled`, `discarded` 중 하나가 될 때까지 읽어요. 끝난 실행은 `end`에 분류(`class`), 코드, 이유가 있고 `report`에 건수와 코드가 있어요(값은 없어요).
- 실행 목록은 `meta.result_complete.next_cursor`로 다음 페이지를 이어 읽고, `has_more`가 false이면 끝이에요. 페이지는 `limit`으로 1,000개까지 받아요. 뒤에 실행이 없으면 꽉 찬 페이지에도 `next_cursor`가 없어요. `total=true`를 붙이면 읽을 수 있는 가장 최근 5,000개 안에서 `total`을 세어 주고(그보다 많으면 null), 붙이지 않으면 `total`은 null이에요. `sort`와 `fields`도 써요. 기본은 최신순(`-id`)이고, 다른 정렬은 가장 최근 5,000개 안에서만 해요(잘렸으면 `reason`이 `sort_window`예요).
- `Idempotency-Key`는 8자에서 128자예요. 같은 키와 같은 본문으로 다시 시작하면 같은 실행이 돌아오고(`Idempotent-Replayed: true`) 새 실행을 시작하지 않아요. 키는 서버 프로세스의 메모리에 10분 동안만 있어서 서버를 다시 띄우면 잊어요. 같은 키로 보낸 앞의 호출이 아직 끝나지 않았을 때 다시 보내면 409 `conflict.request_in_progress`예요. 조금 기다렸다가 같은 키와 같은 본문으로 다시 보내면 끝난 호출의 답이 돌아와요. 같은 키에 다른 본문을 보내면 409 `conflict.idempotency_key_reused`예요.
- 같은 소스에 끝나지 않은 실행이 있으면 409 `conflict.ingest_run_open`이고 `params.run_id`가 그 실행의 번호예요. 그 실행을 읽거나 취소한 뒤에 다시 시작해요.
- `accept`는 `first_apply`, `definitions_changed`, `computation_rules_changed`, `incomplete`, `mass_loss`만 받아요(안전장치의 이유 코드예요). `computation_rules_changed`는 프로그램을 새 버전으로 업그레이드한 뒤 소스 사이에서 값을 선택하는 계산 규칙이 바뀌어 KG 전체를 다시 계산하는 첫 실행이에요(정의가 같으면 이 이유 하나이고, 정의도 바뀌었으면 `definitions_changed`도 함께 나와서 둘 다 `accept`에 줘야 해요). 다른 값은 400 `invalid_input.accept_invalid`이고 받는 값의 목록이 `params.allowed`에 있어요. 주지 않은 이유로 안전장치가 멈춘 실행은 `canceled`로 끝나고 `end.code`가 `ingest_guard_stop`이에요. **새 소스의 첫 실행은 `first_apply`를 주지 않으면 이렇게 멈춰요.** 실행을 읽은 응답의 `apply_mode_reason`(`code`와 `message`, 없으면 `null`)은 `accept` 없이 자동 적용으로 시작했는데 사람의 확인을 기다리는 실행의 이유예요. `first_run_high_risk`는 위험 등급이 높은 정의가 닿는 소스의 첫 실행이고, `schedule_after_review`는 일정이 `apply: after_review`로 시작한 실행이에요(ADR-0252). 실행 하나를 읽은 응답의 `guard`가 안전장치가 찾은 이유(코드, 멈췄는지 `stop`, 수)예요. 멈추지 않고 넘어간 실행에도 있어서 그 실행이 왜 KG 전체를 다시 계산했는지(`definitions_changed`, `computation_rules_changed`, `first_apply`) 알 수 있어요. 명령줄 `ingest run`은 이 셋으로 멈추지 않고 `guard <코드> stop=…` 줄과, 멈추지 않은 이유마다 `note:` 줄로 무엇을 했는지 말해요.
- **소스나 속성의 `rank`를 바꾼 뒤에 할 일.** 순위를 바꾼 정의도 새 정의 세트예요. 그 KG의 소스마다 다음 실행이 `definitions_changed`로 멈추므로, 소스마다 한 번씩 `"accept":["definitions_changed"]`로 시작해요. 첫 실행이 전체를 다시 계산해 값이 새 순위를 따르고(객체의 id는 그대로예요), 다른 소스의 실행은 차이가 0줄이에요. 실행하기 전까지 KG는 옛 순위의 값이에요. 정의를 넣을 때(`ingest import`) 같은 순위의 두 소스가 같은 속성을 주면 `warning:` 줄이 그 소스와 속성을 알려요.
- **실행이 왜 실패했는지.** 실행을 읽은 응답의 `end`가 `class`, `code`, 고정 문구 `reason`, 그리고 `cause`(`code`, `text`, `shown`)를 줘요. `text`는 원래 오류의 글에서 비밀을 가리고 300글자까지 자른 것이고 `메시지 (세부 코드, 호스트:포트, status N, 이유)` 모양이에요(질의 문자열과 본문과 시크릿의 값은 없어요). 세부 코드의 뜻과 고칠 곳은 [수집 정의 형식](ingest-definitions.md)의 표에 있어요. 소스를 들여다볼 수 없는 역할에는 `shown`이 false이고 `text`는 null이에요. 소스가 이름 붙인 시크릿이 없으면 실행은 `source_secret_unavailable`(`class: config`)로 실패해요. 건너뛰지 않아요. 읽을 수 없는 줄의 이유는 아래 `record-problems`가 아니라 실행의 `report.datasets[].samples`(데이터셋마다 앞의 10개)에 있어요. 줄에는 레코드가 없어서 `record-problems`에는 붙지 못해요. 웹 실행 화면도 같은 값을 "끝 원인"과 "읽지 못한 줄"로 보여 줘요. 실행이 끝난 뒤에 잘못된 일(FalkorDB로 복사하지 못함)은 실행 하나, 실행 목록, 시험 실행의 `warnings`(`code`, `dataset`, `cause`)로 와요. 실행의 결과는 그대로 `succeeded`예요. `cause`는 끝 원인과 같은 규칙으로 가려져요. 경고는 실행의 기록에 곧바로 남아서 서버를 다시 띄워도, 오래된 실행이어도 읽혀요. 다만 복사의 결과가 나온 뒤에 쓰므로, 실행이 끝난 바로 뒤 아주 짧은 동안은 성공한 실행의 `warnings`가 비어 있을 수 있어요(곧 채워져요). 시험 실행은 복사하지 않으므로 `warnings`가 늘 빈 목록이에요. 마지막 복사가 어떻게 됐는지는 KG의 `graph_export`도 말해요. 그 `cause`(마지막 시도가 실패한 글, 비밀을 가림)도 복사의 상태를 적는 같은 표(`kg_export_cursor`)에 있어서 서버를 다시 띄워도 남아요. 임시 폴더에 쓸 수 없게 되면 파생 데이터셋이 있는 소스의 실행과 시험 실행은 `class: config`, `code: temp_dir_unwritable`로 실패하고 `reason`이 고칠 방법을 말해요.
- 레코드 문제(`record-problems`)는 그 소스의 레코드가 지금 KG에 가진 문제예요(한 실행의 기록이 아니에요). 줄은 종류, 데이터셋, 키, 필드, 이유이고 이유에 소스의 값이 들어서 KG를 읽는 역할만 읽어요. 첫 페이지의 `result_complete.total`이 전체 수이고 `next_cursor`로 이어 읽어요. 그 사이에 실행이 문제를 바꿔도 커서는 오류 없이 이어 가지만 같은 순간의 목록은 아니에요. KG에 붙지 않은 소스는 빈 목록이에요.
- 취소는 202이고 실행은 곧 끝나지 않을 수 있어요(취소를 받는 단계가 따로 있어요, ADR-0129). 이미 끝난 실행은 409 `conflict.state_not_allowed`예요. 없는 실행이나 소스는 404예요.
- 서버를 내리는 중에는 새 시작이 503 `server.ingest_service_closed`이고, 실행이 설정(정의, 시크릿)이나 일시적인 이유로 시작하지 못하면 409 `conflict.ingest_config_error`(`params.code`만 있어요)나 503 `server.unavailable`이에요. 글은 응답에 싣지 않고 서버 로그에 응답의 `trace_id`와 함께 남아요.
- 응답에는 실행을 맡은 서버의 이름, 임대 시각, 소스의 값, 소스에 접속하는 주소, 시크릿의 이름이 없어요. 시작과 취소는 감사 로그에 한 줄씩 남아요(누가, 실행 번호, KG, 소스).

**주기 실행.** 서버가 소스를 주기로 직접 실행할 수 있어요. 소스의 정의에 `schedule`(`every`는 `15m`, `6h`처럼 1분에서 31일, `apply`는 `auto`나 `after_review`)을 적으면 돼요(ADR-0183, 필드는 [수집 정의 안내서](ingest-definitions.md)). 다음 실행은 소스의 마지막 실행이 시작한 때부터 `every`가 지나면 돌아요. `GET /v1/sources`의 `schedule`에 `next_at`(다음 시각)과 `paused`가 있어요. 일정이 시작한 실행이 연이어 세 번 취소되거나 실패하면 일정은 멈추고(`paused`), 사람이 그 소스를 직접 한 번 실행해야 다시 돌아요. 일정이 시작한 실행을 안전장치가 멈추면 취소로 끝나지 않고 사람의 확인을 기다려요. 바깥의 스케줄러가 위의 시작을 부르는 길도 그대로 쓸 수 있어요. 아래는 쿠버네티스의 CronJob 예예요. 이름, 이미지 주소, 토큰은 지어낸 것이에요. 같은 소스에 일정과 CronJob을 함께 쓰면 일정의 실행이 돌고 있을 때 CronJob의 시작이 409 `conflict.ingest_run_open`으로 거절될 수 있어요. 하나만 고르세요. `Idempotency-Key`에 날짜를 넣으면 같은 날 Job을 다시 시도해도 실행이 둘 생기지 않아요(키는 10분만 기억하니 짧은 시간의 재시도를 막을 뿐이고, 같은 날의 다른 시작은 `conflict.ingest_run_open`이 막아요). 주기 실행에는 `accept`를 주지 않아요. 안전장치가 멈춘 실행은 사람이 보고 같은 시작을 `accept`와 함께 다시 해요.

```yaml
apiVersion: batch/v1
kind: CronJob
metadata:
  name: praxium-run-src-inventory
spec:
  schedule: "17 3 * * *"
  concurrencyPolicy: Forbid
  jobTemplate:
    spec:
      backoffLimit: 2
      template:
        spec:
          restartPolicy: Never
          containers:
            - name: start-run
              image: registry.example.test/tools/curl:8
              env:
                - name: PRAXIUM_TOKEN
                  valueFrom:
                    secretKeyRef:
                      name: praxium-operator-token
                      key: token
              command: ["/bin/sh", "-c"]
              args:
                - |
                  curl -sS --fail-with-body -X POST https://praxium.example.test/v1/sync-runs \
                    -H "Authorization: Bearer ${PRAXIUM_TOKEN}" \
                    -H "Content-Type: application/json" \
                    -H "Idempotency-Key: src_inventory-$(date -u +%Y%m%d)" \
                    -d '{"kg":"main","source_id":"src_inventory"}'
```

- 시작이 409 `conflict.ingest_run_open`이면 앞의 실행이 아직 도는 것이에요. Job은 실패로 남고 로그에 그 번호가 있어요. 그 실행이 끝나면 다음 일정이 시작해요. 시작이 202이면 Job은 끝나고 실행은 서버가 돌려요. 서버가 내려가면 실행은 끝나지 않고 남았다가 같은 `-instance-name`으로 뜬 서버가 이어받아요(위 ADR-0134).
- 토큰은 `operator` 역할이어야 해요. 값은 Secret에 두고 매니페스트에 적지 않아요. 읽기 경로는 읽을 수 있는 역할이면 돼요.

### 스트림 입구를 운영하기 (ADR-0227)

`POST /v1/sources/{source_id}/datasets/{dataset_id}/change-events`(수집 정의 가이드 8절)로 온 이벤트는 PostgreSQL의 `stream_event` 표에 쓴 뒤에 202를 줘요. 서버가 죽거나 다시 시작해도 남고, 시작한 서버가 이어서 적용해요.

- 적용 주기는 `-stream-apply-every`(1초에서 1분, 기본 2초)예요. 가장 오래된 이벤트가 이만큼 기다렸거나 1만 개가 차면 작은 실행(조각)이 하나 시작돼요(ADR-0228). 조각은 성공하면 소스의 열린 스트림 실행에 쌓이고 실행 목록에서 사라져요. 열린 실행이 10분이 지나거나 조각이 1000개가 되면 닫히고, 버전이나 새 객체나 문제를 만든 조각이 있었을 때만 스트림 실행(`trigger: stream`) 하나가 목록에 생겨요. `volatile` 값만 바뀌는 스트림은 실행 목록에 아무것도 남기지 않아요. 그 대신 소스와 데이터셋마다 1분에 한 점씩 신호가 남아요(아래). 열린 스트림 실행은 `stream_run` 표에 있어서 서버를 다시 시작해도 이어서 쌓여요.
- 적용 안 된 이벤트는 전체 20만 개, 소스마다 5만 개까지 받아요. 넘으면 429 `rate_limited.ingest_stream_full`이에요. 이 한도는 지금 플래그로 바꾸지 못해요. 자주 나오면 적용이 밀리고 있는 것이니 지연 신호와 안전장치 보류를 봐요.
- 안전장치나 첫 적용 보류로 실행이 확인을 기다리면 이벤트는 한도까지 계속 쌓여요. 운영자가 소스를 멈추면 받아 두기만 하고 적용하지 않아요. 확인하거나 폐기하면(폐기하면 그 이벤트는 버려지고 같은 `event_id`를 다시 보낼 수 있어요) 이어져요.
- 실패한 실행의 이벤트는 최대 5번 다시 적용을 시도한 뒤 버려요. 이벤트가 쌓이는 만큼 `stream_event`의 행이 늘고, 적용한 이벤트는 레코드를 지우고 이벤트 id만 1시간 둬요.
- 지연은 신호 `stream_lag_s`(받은 때부터 적용이 끝난 때까지 가장 오래 기다린 이벤트의 초, 파이프라인 단위)로 봐요. 같은 1분 점으로 `stream_events_received`와 `stream_events_applied`(데이터셋마다 건수)와 `stream_failures`(실패한 실행 수)가 있어요. 점은 서버 메모리에서 모아 분이 지나면 쓰므로 서버가 갑자기 죽으면 그 분의 점은 없을 수 있어요(이벤트와 열린 실행은 데이터베이스에 있어서 잃지 않아요).
- 확인을 기다리는 실행, 안전장치가 이유를 댄 실행, 실패한 실행은 조각이 아니라 보통의 실행으로 목록에 남고, 그 소스의 열린 실행을 먼저 닫아요. 실패한 소스는 다음 시도까지 기다리는 시간이 실패마다 두 배가 돼요(최대 1분).
- 입구의 감사는 요청마다가 아니라 호출자, 소스, 데이터셋마다 1분에 한 줄(`stream_events_received`: 요청 수, 받은 수, 중복 수)이에요. 그 분이 지난 뒤 같은 호출자의 다음 요청이나 서버의 주기적인 쓰기(10초)가 쓰고, 서버가 내려갈 때 남은 줄을 써요. 서버가 갑자기 죽으면 그 분의 줄은 없을 수 있어요.
- 이벤트 `kg_changed`·`objects_changed`는 조각마다 나가요. 조각은 실행 기록에 남지 않으므로 `kg_changed`와 `objects_changed`에는 `run_id`가 없어요.

### Kafka 소스를 운영하기 (ADR-0231)

`adapter: kafka` 소스는 서버가 컨슈머 그룹으로 토픽을 계속 읽어요(수집 정의 가이드 8-1절). 소스를 정의에 넣고 시크릿(CA, SASL 로그인)을 브로커 주소를 허용 주소로 해서 만들면, 서버가 5초 안에 소비자를 시작해요. 서버가 다시 시작해도 그룹에 커밋한 위치부터 읽어요(별도 저장소 없음).

- **상태.** `GET /v1/sources/{id}`의 `kafka`: `reading`(읽는 중), `buffer_full`(스트림 버퍼가 차서 멈춤, 자리가 나면 이어서 읽어요), `failed`(이유 코드가 있어요), `connecting`, `stopped`(비활성). 이유는 `auth_failed`(로그인 실패, 사용자와 비밀번호와 방식을 확인), `tls_failed`(인증서를 못 믿거나 이름이 맞지 않거나 TLS가 아닌 포트, CA 시크릿과 포트를 확인), `unreachable`(연결 안 됨), `secret_unusable`(시크릿이 없거나 브로커 주소에 허용되지 않음), `egress_refused`, `broker_not_listed`(브로커가 알려 준 주소가 `brokers`에 없음, 모두 나열), `topic_missing`, `not_authorized`(브로커의 접근 권한), `buffer_unavailable`(데이터베이스에 못 씀)이에요. 실패하면 1초에서 1분까지 늘려 가며 다시 시도해요.
- **밀림.** 파티션마다 `position`, `end`, `lag`이에요. 신호 `kafka_consumer_lag`, `kafka_read_delay_s`, `kafka_connect_failures`, `kafka_problem_messages`와 건강 점검 `kafka_*`(밀림 5만 건 초과는 주의)로 봐요. 나쁜 메시지는 `kafka.recent_problems`에 위치와 이유만 있어요.
- **보류와 비활성.** 소스를 보류(hold)하거나 비활성으로 하면 소비자가 그룹을 떠나고, 풀면 마지막 커밋 위치부터 다시 읽어요. 그동안 쌓인 메시지는 풀린 뒤 읽어요.
- **중복.** 커밋이 실패하거나 1시간보다 오래 끊긴 뒤에는 같은 메시지를 다시 읽을 수 있어요. 이벤트 ID가 같아 버퍼가 걸러 내고, 걸러지지 않아도 같은 값의 적용이라 객체 값은 같아요.
- **서버가 두 대가 되면** 같은 그룹의 소비자가 파티션을 나누어 읽어서 순서가 파티션별로만 지켜져요. 클로즈드 베타는 서버가 하나예요(ADR-0212).

### 직접 확인: 실제 Kafka에 붙이기 전에 볼 것

자동 시험은 kfake(Go로 만든 가짜 브로커, TLS와 SASL을 말해요)로 해요. 실제 브로커의 설정은 다음을 직접 확인해요.

1. 브로커의 `advertised.listeners`가 `brokers`에 나열한 주소와 같은지(다르면 `broker_not_listed`). 부트스트랩 주소 하나만 쓰지 말고 브로커가 알려 주는 주소를 모두 나열해요.
2. 브로커 인증서의 이름(SAN)이 `brokers`의 호스트와 맞고, 서명한 CA를 `certificate` 시크릿에 넣었는지.
3. SASL 방식(`PLAIN`, `SCRAM-SHA-256`, `SCRAM-SHA-512`)과 계정에 토픽 읽기(`Read`), 그룹 읽기(`Read`, `Describe`) 권한이 있는지(없으면 `not_authorized`).
4. 처음 읽을 때의 `start`(`earliest`는 보관된 모든 메시지를 읽어요)와 보관 기간. 큰 토픽은 처음에 버퍼가 차서(`buffer_full`) 천천히 읽어요.
5. 메시지가 JSON 객체인지(Avro, Protobuf, 배열은 문제로 건너뛰어요), 키와 헤더는 쓰지 않는다는 점.
6. 같은 그룹 이름을 다른 소비자가 쓰고 있지 않은지(파티션을 나누어 가져 일부가 읽히지 않아요).
7. 방화벽과 egress 정책이 브로커 주소와 포트를 허용하는지(`egress_refused`).

### 실행의 상태 변화와 KG의 변경을 이벤트로 받기 (ADR-0184)

이 서버가 돌린 실행이 확인 대기가 되거나 끝나면, 그리고 그 실행이 KG를 바꾸면 서버가 이벤트를 만들어요. 명령줄 `praxium ingest run`, 정의 받아들이기(`definitions:accept`), 되돌리기, 시점 복구, 다른 서버가 돌린 실행은 이벤트를 만들지 않아요. 이벤트를 받는 쪽은 이벤트가 없어도 KG가 바뀌었을 수 있다고 보고 가끔 상태를 다시 읽어요. 다만 관측 신호(헬스 상태와 알림의 바탕)는 달라요. PostgreSQL을 쓰는 서버는 시작할 때와 5분마다 실행 기록을 읽어서, 명령줄 `ingest run`이나 다른 곳에서 끝난 실행의 신호를 따라잡아 만들어요(ADR-0219). 그래서 명령줄로 돌린 실행도 최대 5분 뒤에는 헬스 상태에 반영돼요. `-source-ingestion` 없이 뜬 서버는 이벤트를 만들지 않아서 `GET /v1/events`가 빈 목록과 함께 `meta.events`로 `{"served": false, "reason": "no_event_source"}`를 줘요. 이벤트는 알림이라서 값이 없고, 받은 쪽이 실행이나 KG를 다시 읽어요. 읽기 역할(`viewer` 등)의 토큰으로 받아요.

```
# 번호로 읽기: since 뒤의 이벤트(처음에는 since 없이). meta.result_complete.next_cursor를 다음 since(또는 cursor)로 써요
curl -H "Authorization: Bearer $TOKEN" "https://praxium.example.test/v1/events?kinds=sync_run_failed,kg_changed"
# 서버가 보내는 이벤트 스트림(SSE). 끊겼다 다시 붙을 때는 마지막 id를 Last-Event-ID로 보내요
curl -N -H "Authorization: Bearer $TOKEN" -H "Accept: text/event-stream" -H "Last-Event-ID: ev_..." "https://praxium.example.test/v1/events/stream"
# 이벤트 종류와 실리는 필드
curl -H "Authorization: Bearer $TOKEN" https://praxium.example.test/v1/catalog/event-codes
```

- `sync_run_awaiting_confirmation`, `sync_run_succeeded`, `sync_run_failed`, `sync_run_canceled`는 실행(`run_id`)의 상태 변화이고, `kg_changed`는 적용된 변경 번호의 구간(`from_seq`, `to_seq`)과 타입별 건수예요. 실행이 성공하면 `kg_changed`가 실행의 이벤트보다 먼저 나와요.
- `objects_changed`는 한 실행이 추가하거나 바꾼 객체의 id를 타입과 변경 종류(`volatile`, `versioned`)마다 하나로 알려요(ADR-0227). 값은 없고 id만 최대 200개이며, 더 있으면 `truncated`가 `true`예요. 호출자가 읽을 수 없는 객체의 id는 빠지고 하나도 남지 않으면 그 호출자에게는 오지 않아요. 읽는 범위가 타입이나 행 조건으로 좁은 계정은 `truncated`로 "이 타입에 더 있다"는 사실 하나를 알 수 있어요. `type=Rack`, `object_id=...`로 걸러요(쓰면 `objects_changed`만 나와요).
- 화면이 최신 상태를 유지하도록 `sync_run_started`, `sync_run_stage_changed`, `sync_run_progress`(받은 행 수 `done`과 예상 `total`), `kg_version_sealed`, `proposal_state_changed`, `definition_merged`, `health_changed`, `metrics_changed`가 더 나가요(ADR-0224). 모두 값 없이 알림만이고, 보는 사람의 범위에 맞게 걸러져요(진행과 버전 닫힘은 KG 전체를 읽는 계정에게만, 정의 이벤트는 정의를 전체로 읽는 계정에게만). 스트림 실행은 시작, 단계, 진행을 알리지 않아요.
- 이벤트가 서버 한 대의 메모리를 채우지 않도록 양을 조절해요. `-event-progress-every`(실행마다 진행 알림 간격, 기본 2초, 0.5초에서 1분), `-metrics-change-threshold`(지표가 알린 값보다 이 비율 넘게 바뀌면 `metrics_changed`, 기본 0.2), `-metrics-change-every`(KG마다 `metrics_changed` 간격, 기본 15초, 1초에서 1시간)예요. 지표 값은 보내지 않으니 대시보드는 알림을 받으면 지표를 다시 읽어요.
- 화면은 로그인한 뒤 `GET /v1/me`로 역할과 범위, 읽는 최대 등급, 켜진 기능을 한 번 읽어 버튼을 감추고, `GET /v1/capabilities`로 서버의 기능과 한도를 읽어요. 자원 하나를 돌려주는 응답의 `meta.allowed_actions`는 지금 그 자원에 할 수 있는 일이에요. 모두 힌트이고 호출마다 서버가 다시 판정해요.
- 이벤트는 서버 한 대의 메모리에 하루, 1만 개까지 둬요(가정). 서버가 다시 시작하면 이벤트는 사라지고 이전 `event_id`는 410 `stale.since_too_old`예요. 이때 `params.reason`이 `server_restarted`(서버가 다시 시작해서 그 사이 이벤트를 몰라요)이면 실행 목록과 KG를 다시 읽고 이어 받아요. `not_kept`는 그 id 뒤의 이벤트를 이미 지웠거나 이 서버가 준 id가 아니라는 뜻이고 같게 해요. `event_id`를 만드는 키와 서버의 시작 번호는 데이터베이스에 있어서 재시작해도 이전 id를 알아봐요(파일과 메모리 저장소는 시작마다 새 키예요).
- 계정마다 열어 둘 수 있는 스트림은 5개예요(넘으면 429 `rate_limited.concurrency`). 토큰을 지우거나 계정을 끄면 30초 안에 스트림이 끊겨요.

### 알림을 웹훅으로 받기 (ADR-0216)

관측성(헬스 상태)이 나빠지면 서버는 근본 원인마다 알림 하나를 만들고 이벤트(`issue_opened`, `issue_recurred`, `issue_resolved`)로 알려요. 웹훅으로도 받으려면 라우팅 키마다 주소를 적은 JSON 파일을 `-alert-routes`로 줘요(`-source-ingestion`이 있어야 해요. 주소는 수집과 같은 송신 규칙을 따라요).

관측 기록은 무한히 쌓이지 않아요(ADR-0219). KG를 지우면 그 KG의 신호, 헬스 상태, 목표 판정, 알림도 서버가 일정 크기씩 나눠 지워요(지우는 도중에 서버가 멈추거나 PostgreSQL에서 직접 지워도 서버가 한 시간마다 찾아 지워요). 시간이 지난 기록도 지워요. 실행과 평가의 신호 90일, 품질의 신호 400일, 목표 판정 400일, 헬스 상태 변화 180일(알림이 아직 읽지 않은 변화는 남겨요), 해결된 알림 180일이에요. 열려 있는 알림은 지우지 않아요. 품질 측정은 KG마다 5분 이상 간격으로, 데이터베이스가 세어서 하고 30분이 넘으면 그 회차만 멈춰요. 헬스 상태와 알림은 품질 측정과 따로 돌아서, 품질이 느리거나 실패해도 멈추지 않아요.

```
{"routes": [
  {"route": "oncall", "url": "https://hooks.example.test/praxium-alerts", "secret": "alert-signing"},
  {"route": "default", "url": "https://hooks.example.test/praxium-default"}
]}
```

- `route`는 규칙(`GET /v1/alert-rules`)이 가리키는 라우팅 키예요. 사람 이름을 쓰지 않아요. 기본 규칙은 `default`로 보내요. 주소가 없는 라우트의 알림은 웹훅 없이 이벤트와 `GET /v1/alerts`로만 알려요.
- `url`에는 사용자, 쿼리, 조각을 쓸 수 없어요. 토큰은 주소가 아니라 시크릿 저장소에 둬요.
- `secret`이 있으면 메시지에 `Webhook-Signature`를 달아요(`v1,` 뒤에 `<Webhook-Id>.<Webhook-Timestamp>.<본문>`의 HMAC-SHA256을 base64로). 종류가 `token`인 시크릿이고, 범위에 라우팅 키를, 허용 주소에 웹훅의 `host:port`를 넣어야 열려요.
- 받는 쪽은 `Idempotency-Key`(`Webhook-Id`와 같아요)로 같은 메시지를 한 번만 처리해요. 서버는 실패하면 30초, 2분, 10분, 1시간, 6시간 간격으로 최대 6번 보내요.
- `-alert-heartbeat-every`(기본 5분, 최소 1분)마다 라우트마다 `heartbeat` 메시지(`status`: `ok` 또는 `degraded`)가 가요. 정한 시간 동안 하트비트도 알림도 안 오면 알림 길이 멈춘 거예요. `GET /v1/alert-heartbeat`로도 볼 수 있어요.

```
curl -H "Authorization: Bearer $TOKEN" "https://praxium.example.test/v1/alerts?kg=main"
# 확인하기, 한 시간 묵음(웹훅만 보류해요. 최소 1분, 최대 30일), 묵음 풀기(operator나 admin, Idempotency-Key와 If-Match가 필요해요)
# If-Match에는 알림을 읽을 때 받은 ETag를 보내요. 그 사이 알림이 바뀌었으면 412, 헤더가 없으면 428이에요(ADR-0225)
ETAG=$(curl -sI -H "Authorization: Bearer $TOKEN" "https://praxium.example.test/v1/alerts/$ISSUE_ID" | awk 'tolower($1)=="etag:"{print $2}' | tr -d '\r')
curl -X POST -H "Authorization: Bearer $TOKEN" -H "If-Match: $ETAG" -H "Idempotency-Key: ack-0001-abcd" "https://praxium.example.test/v1/alerts/$ISSUE_ID:acknowledge"
curl -X POST -H "Authorization: Bearer $TOKEN" -H "If-Match: $ETAG" -H "Idempotency-Key: sil-0001-abcd" -d '{"until":"2030-01-02T05:04:05Z","reason":"소스를 옮기는 중"}' "https://praxium.example.test/v1/alerts/$ISSUE_ID:silence"
curl -X POST -H "Authorization: Bearer $TOKEN" -H "If-Match: $ETAG" -H "Idempotency-Key: uns-0001-abcd" "https://praxium.example.test/v1/alerts/$ISSUE_ID:unsilence"
```

### 수집해 둔 원본 레코드 읽기 (ADR-0256)

소스에서 받아 둔 줄을 그대로 읽는 길이에요. 소스를 살펴볼 수 있는 역할(`editor`, `operator`, `admin`)이고 그 KG를 통째로 읽을 수 있는 호출자만 읽어요. 칸마다 값을 보여도 되는지는 소스 정의가 칸에 적은 민감 등급과 호출자의 부여 한도(`max_grade`)가 정해요. 한도가 `open`이면 `open`으로 적은 칸만, `confidential`까지 받았으면 `restricted`와 `confidential`로 적은 칸도 보여요(KG의 다른 읽기와 같아요). 소스를 살펴볼 때 쓰는 샘플(`:introspect`)은 미리 보기라서 부여와 상관없이 가장 낮은 등급에 고정이라, 같은 호출자에게 샘플은 `***`인 칸이 원본 레코드에서는 값으로 보일 수 있어요. 칸의 목록(`field-masks`)은 값이 없어서 `inspect_sources`가 없어도(`viewer`도) 읽고, 등급을 적지 않은 칸은 `sensitivity`가 `null`이에요(`open`이 아니에요). 가려진 칸은 값이 `null`이고 `reason`이 이유예요: `sensitivity_above_limit`(등급이 호출자의 한도보다 높아요), `undeclared_column`(다른 칸은 등급을 적었는데 이 칸은 적지 않았어요), `secret_name`(이름이 비밀번호나 토큰 모양이라 누구에게나 가려요), `redacted_at_intake`(받을 때 내용을 지웠어요). 타입이나 행 조건으로 좁은 부여만 가진 호출자는 일부 줄이 아니라 아무 줄도 받지 못하고 403 `permission.not_in_scope`(`no_whole_read`)예요. 읽을 때마다 감사 기록에 `read_raw_data`가 남고 값은 없어요. 주소와 id는 지어낸 것이에요.

```
# 칸마다 가려지는지와 이유(값은 없어요). 명령줄: praxium kg raw-records src_inventory ds_servers --masks
curl -sS -H "Authorization: Bearer $TOKEN" "$BASE/v1/kgs/main/sources/src_inventory/datasets/ds_servers/field-masks"
# 원본 줄(키 순서, 쪽마다 최대 200). 명령줄: praxium kg raw-records src_inventory ds_servers --limit 50
curl -sS -H "Authorization: Bearer $TOKEN" "$BASE/v1/kgs/main/sources/src_inventory/datasets/ds_servers/raw-records?limit=50"
```

### 트라이얼 수집과 정의 쓰기의 짧은 길 (ADR-0245)

**직접 적용이 없어졌어요.** 이전 버전의 `/v1/definition-items:apply`(소스와 매핑을 검토 없이 바로 저장)와 `:validate`는 없어요. 소스와 매핑도 다른 정의와 같은 흐름(초안, 검사, 제안, 승인, 적용)으로 써요. 하나는 `/v1/source-definitions`와 `/v1/mapping-definitions`(만들기는 `POST`, 항목마다 `PUT`과 `DELETE`)이고, 여러 항목은 `POST /v1/proposals`예요. 한 사람이 운영하는 배포에서 예전처럼 바로 반영하려면 서버를 `-solo-approval`로 띄워요. 그러면 `approver`나 `model_steward` 역할을 가진 사람이 제안을 내는 즉시 병합돼요. 위험 등급이 높은 변경(소스와 매핑의 연결 변경)은 두 사람의 승인이 필요하다는 규칙은 그대로예요. 그 두 승인 가운데 하나는 `admin` 역할이 있는 사람이 해야 하는데, `admin`만으로는 승인할 수 없어요(역할은 서로를 포함하지 않아요). 그래서 그 사람은 `approver`도 가져야 해요(`POST /v1/grants`로 줘요). 제안의 응답에 있는 `approval_requirements`가 요건(`required`)과 아직 모자란 것(`missing`)을 문장으로 말하고, 승인할 수 없는 사람이 승인을 보내면 403이 무엇이 모자란지 말해요(ADR-0252). 승인을 거치는 제안을 병합까지 자동으로 하려면 `-auto-merge`를 켜요. 에이전트 계정에는 두 정책이 모두 적용되지 않아요. **같은 변경을 다시 보내도 제안이 늘지 않아요.** 같은 사람이 같은 변경(같은 항목, 같은 기준 위의 같은 내용)을 이미 검토 중이거나 승인된 제안으로 열어 두었다면, 단일 호출(`POST /v1/proposals`, 항목별 `PUT`/`POST`, 저장된 질의, 조직 속성)과 브랜치의 `:request-review`는 새 제안을 열지 않고 그 제안을 돌려주며 응답에 `already_proposed: true`가 붙어요. 새 항목의 번호는 보낼 때마다 달라서 비교에 쓰지 않아요. 다른 사람이 보내거나 내용이 다르거나 그 제안이 이미 닫히고 병합된 뒤라면 새 제안이 열려요.

**트라이얼 수집**(`POST /v1/trial-ingests`)은 `-source-ingestion`으로 띄운 PostgreSQL 서버에서 돼요. 저장하지 않은 정의 초안으로 실제 원본을 읽고, 실제 실행과 같은 흐름을 검토를 기다리는 자리까지 돌려서 그 실행이 만들 차이(더하고 바꾸고 닫는 것)와 안전장치의 판정을 보여 줘요. 결과의 `report`와 `guard`는 실행의 보고, 안전장치 이유와 같은 말이에요. KG, 원본 레코드, 소스의 상태에는 아무것도 쓰지 않아요. 시험마다 `trial_<번호>`라는 임시 스키마를 만들고, KG의 표는 쓰기를 거절하는 읽기 전용 보기로만 보여요. 시험은 끝나면 스키마를 지워요(성공, 실패, 중단 모두). 같은 서버나 다른 서버의 실제 실행은 시험의 기록을 보지 못하고 이어받지도 못해요. 데이터베이스 계정에 스키마를 만들 권한이 없으면 `server.unavailable`(`reason: trial_workspace`)로 거절해요. 서버가 멈추면 시작할 때 자기 이름으로 열려 있던 시험을 `failed`로 끝내고, 그 뒤에는 1분마다 주인 없는 스키마와 만료된 행(시작 24시간 뒤)을 지워요. 소스에 끝나지 않은 실제 실행이 있으면 시험은 거절되고, 시험 중에 실제 실행이 시작되면 시험이 `canceled`(`ingest_trial_preempted`)로 물러나요.

| 플래그 | 기본 | 뜻 |
|---|---|---|
| `-trial-max-requests`, `-trial-max-requests-cap` | 300, 2000 | 요청(페이지) 수. 요청이 이름 붙이지 않았을 때와 넘을 수 없는 상한 |
| `-trial-max-records`, `-trial-max-records-cap` | 1000, 20000 | 데이터셋마다 읽는 레코드 수와 시험 전체 상한 |
| `-trial-max-seconds`, `-trial-max-seconds-cap` | 120, 600 | 읽는 시간(초) |
| `-trial-max-concurrent` | 2 | 서버 전체에서 동시에 도는 시험. 한 소스는 하나씩만 |

값은 `GET /v1/capabilities`의 `trial_ingests`에 한도로 올라와요.

### 중복 후보와 합친 객체의 값, 결정이 수집에 미치는 일 (ADR-0264)

**부모를 합치면 같은 키의 자식도 합쳐져요(ADR-0265).** 키가 부모를 갖는 객체(예: 서버 아래의 `Cpu`)는 부모가 중복 병합으로 합쳐지면 살아남은 부모 아래에서 같은 키로 다시 알아봐요. 두 부모 아래에 같은 키의 자식이 따로 있었으면 키 정의상 같은 것이므로 서버가 둘도 합쳐요. 식별 이력(`GET /v1/kgs/{kg}/identity-events`)에는 부모 병합에 따라 합쳐졌다는 `cause`(`parent_merge`)가 붙고, 부모를 분리하면 자식도 둘로 되돌아가요(그 분리 사건의 `cause`도 `parent_merge`예요). 부모가 합쳐져 있는 동안에는 그 자식 쌍만 따로 `different`로 정할 수 없어요. `409 conflict.state_not_allowed`(`reason`은 `parent_merged_first`)로 거절하고, `revert_first`에 먼저 되돌릴 부모 병합의 이벤트 id를 줘요. 부모를 먼저 분리한 다음 자식을 정하세요. 앞서 내려진 그런 결정은 `decision_contradicted`가 돼요.

**결정이 바뀌면 영향 범위를 레코드에서 다시 계산해요(ADR-0266).** 서버는 결정을 KG에 따로 써 넣지 않아요. 원본을 읽지 않는 실행(실행 목록의 `source_id`가 `praxium.decisions`, `trigger`가 `duplicate_decision`)을 한 번 돌려, 결정이 걸린 객체와 그에 딸린 것의 값, 식별자, 링크를 지금 레코드와 결정에서 계산해요. 그동안 후보의 `apply_state`는 `applying`이고, 읽기에는 앞의 값이 보일 수 있어요. 계산이 실패하면 서버가 간격을 늘려 가며 다시 하고 그동안은 `applying`이에요. 끝난 상태는 셋이에요. `applied`는 결정대로 된 것이고, `decision_contradicted`는 부모가 합쳐져 있거나 레코드가 그 결정과 어긋나는 것, `blocked`는 결정이 닫거나 나눠야 할 객체를 계산할 수 없는 것(예: 객체를 폐기하지 않는 피드의, 레코드가 없는 객체)이에요. 관계 개수 제한은 결정을 막지 않고 `applied`와 링크 문제로 남아요. `blocked`와 `decision_contradicted`는 후보의 `problems`에 위치(`object_frozen`, `no_place`, `records`, `parent_merged` 등)와 고치는 법(`fix:`)이 있고, `applied`에도 `check_records`(대표 레코드가 객체의 키를 하나도 주지 않아요, 확인하세요)나 `merge_value_differs`(합치면서 진 값)가 있을 수 있어요. 결정을 바꾸면 그 순간부터 앞 결정의 `applied`는 보이지 않아요. 키 값이 합쳐져 있는 동안 바뀌었어도 결정에 걸린 레코드는 결정을 따라가므로, 분리가 키 때문에 거절되지 않아요. 앞 릴리스의 `key_assignments`를 담은 되돌리기 요청이나 결정 행은 `422`로 거절해요.

**수집이 합친 것도 되돌릴 수 있어요(ADR-0266).** 키가 이어서 합쳤든 `same` 결정이 이었든 식별 이력에 `merge`가 남으므로 `different`로 정하면 다시 나뉘어요. 옛 객체 ID로 읽으면 식별 이력의 마지막 병합(뒤에 분리나 되살림이 없는 것)을 따라가요.

**식별 이력에는 원인이 적혀요(ADR-0266).** 병합·분리 사건마다 왜 생겼는지 적혀요. 읽는 법은 아래의 [식별 이력 읽기](#식별-이력-읽기-adr-0266)에 있어요.

**결정의 계산은 KG의 줄에서 자기 차례를 가져요.** 소스의 실행 자리를 빌리지 않으므로 모든 소스에 끝나지 않은 실행이 있어도 그 KG에 쓰는 순서가 되면 돌아요. 그 전에 계산하는 수집 실행이 있으면 그 실행이 함께 계산하므로 `applying`이 계속 남지 않아요.

**부모 객체의 레코드가 모두 없어지면 그 아래의 하위 개체도 닫혀요.** 예를 들어 서버 레코드가 모두 없어지면 그 서버를 키에 둔 프로세서 객체도 링크, 식별자와 함께 닫혀요. 서버 레코드가 돌아오면 같은 객체가 되살아나요.

결정 적용은 중복 후보를 찾는 스캔과 따로 돌아요. 객체가 많은 KG에서 스캔이 돌고 있어도 결정은 그 끝을 기다리지 않아요.

**다툼 키가 생긴 객체는 중복 후보로 올라와요(ADR-0266).** 시리얼 번호처럼 같은 방식의 강한 키가 서로 다른 두 객체가 UUID나 관리 컨트롤러 주소 하나를 함께 주장하면, 그 값은 어느 쪽에도 붙지 않고 레코드에 `identity_conflict`가 남아요. 스캔은 두 객체를 후보로 올리고 근거에 `disputed_key`와 다툰 키 이름을 적어요(값은 싣지 않아요). 다른 장비면 `different`로 정해 두세요. 같은 장비면 `same`으로 정하세요. 두 객체가 하나가 되고, 합친 객체가 다툼 값을 갖고, 그 값만 주던 레코드도 그 객체에 붙고, `identity_conflict`는 없어져요. 시리얼이 둘인 것은 후보의 `problems`에 `merge_value_differs`로 남아요. 합치기를 되돌리면 다시 다툼이 돼요. `different`로 정한 두 객체가 UUID나 관리 컨트롤러 주소를 함께 주면 그 값은 계속 누구의 것도 아니에요. 두 객체의 식별자에 나오지 않고, 그 값만 주는 레코드는 `identity_conflict`로 미해결에 남아요. 새 KG처럼 두 객체였던 적 없이 처음부터 하나로 만들어진 경우에는 비교할 앞의 두 객체가 없어서, `merge_value_differs`의 위치가 속성이 아니라 값이 둘인 강한 키의 이름(`manufacturer+serial_number`처럼)이에요. 이 알림은 객체마다 한 번이라 `same` 결정이 여럿 이어져도 그 가운데 한 후보에만 남고, 값이 하나가 되면 다음 실행에서 없어져요. 한 값을 20개보다 많은 객체가 주장하면 후보는 올라오지 않고 `identity_conflict`만 남아요(자리표시 값처럼 근거가 되지 않는 값이에요). 결정 대신 소스의 값을 고쳐 다툼이 없어지면 후보는 `stale`이 돼요.

**중복 결정은 다음 실행을 `definitions_changed`로 멈추지 않아요.** 안전장치 `definitions_changed`는 소스의 정의 세트(소스, 매핑, 순위, 같은 타입을 쓰는 다른 소스의 정의)가 바뀌었을 때만 서요. 사람이 합친다(`same`)나 다르다(`different`)를 정한 것은 정의 세트에 들어가지 않으므로(ADR-0242 결정 3) 합치기와 분리 뒤에도 다음 실행은 그대로 적용돼요. 실행이 `definitions_changed`로 멈췄다면 `guard`의 이유 코드를 보고 다음 둘 중 어느 것인지 확인하세요. 둘 다 승인(`accept`) 한 번이면 이어지고 한 번만 서요.

- **같은 타입을 쓰는 둘째 소스를 처음 수집했을 때.** 첫 소스의 정의 세트가 그 소스의 정의를 품기 때문에(ADR-0235 결정 4) 첫 소스의 다음 실행이 한 번 멈춰요. 이때 합치기 제안이 같이 있었을 뿐 합치기가 이유가 아니에요.
- **결정과 함께 소스나 매핑이 바뀌었을 때.** 제안 하나에 결정과 정의 변경(순위 포함)이 같이 들어 있으면 정의 변경 때문에 서요.

**합친 객체의 값은 하나의 순서로 정해져요.** 합친 뒤에는 두 객체에 값을 주던 소스들이 한 객체에 값을 주는 셈이므로 여러 소스의 값을 고르는 규칙(ADR-0148)을 그대로 써요. 속성의 `rank`가 낮은 값, 같으면 소스의 `rank`가 낮은 소스의 값, 같으면 소스 id가 앞선 소스의 값이 남아요. 같은 소스의 두 레코드끼리는 나중에 연 레코드가 앞서요(서버가 소스를 다시 읽을 때 쓰는 순서와 같고, 병합과 분리의 값도 이 계산으로 정해요). 진 값은 문제 목록에 `merge_value_differs`(속성 위치와 등급만이고 값은 아니에요)로 올라와요. 객체가 보여 주는 이름도 이긴 이름 값이고, 남는 객체로 어느 쪽을 골랐든 같아요. 그래서 같은 소스, 같은 정의, 같은 결정이면 병합 직후와 그 뒤의 모든 실행이 같은 값을 보여 줘요. 값이 바뀌는 것은 입력이 바뀔 때뿐이에요. 정의에서 `rank`를 바꾸면 이긴 소스가 바뀔 수 있고(그 변경은 새 정의 세트라서 소스마다 다음 실행이 `definitions_changed`로 한 번 멈춰요), 소스가 다른 값을 주면 그 값이 규칙대로 이기거나 져요.

**합친 뒤 소스 하나만 다시 읽어도 다른 소스가 준 값은 남아요.** 합친 객체의 값은 합친 직후에도, 한쪽 소스만 다시 읽은 실행 뒤에도 같은 순서(위)로 두 소스의 지금 레코드 전부에서 정해져요. 예를 들어 소스 A의 서버(제조사, 시리얼 번호가 있음)와 소스 B의 서버를 합친 뒤 B만 다시 읽어도 제조사와 시리얼 번호가 그대로예요. 합치기를 되돌리면(분리) 각 객체가 제 레코드의 값으로 돌아가요. 남겨야 하는 객체(객체를 폐기하지 않는 피드의 것)인데 분리로 레코드가 모두 빠지면 값과 식별자는 지우고 이름만 남겨요. 합친 부모의 자식(다른 소스의 `Cpu` 등)도 한쪽 소스를 다시 읽은 실행 뒤에 부모를 잃지 않아요.

**중복 결정은 서버의 모든 KG에 적용돼요.** 사람이 정한 같다/다르다는 KG가 아니라 서버의 정의(`identity_exceptions`)에 적히고 서버가 KG마다 맞춰요(ADR-0242 결정 4). 객체의 ID는 타입과 키의 내용으로 정해져서 같은 서버에서 같은 키로 만든 객체는 KG가 달라도 ID가 같아요. 그래서 시험 KG에서 정한 합치기는 같은 쌍이 있는 주 KG에도 적용돼요. 시험 KG에서 이것저것 정해 보기 전에 알아 두세요.

**실행 보고의 `waiting`은 그 실행의 소스의 줄만 세요(ADR-0265).** 아직 수집하지 않은 소스가 만들 부모를 기다리는 줄은 문제가 아니라 `waiting`으로 보여요. 같은 소스를 기다리는 다른 소스의 줄은 그 소스의 실행 보고에 있어요. KG 전체에서 지금 기다리는 줄 수는 `GET /v1/kgs/{kg}/health`의 `meta.summary.waiting`에서 봐요. 식은 [수집 정의 안내서](ingest-definitions.md)의 실행 보고 설명에 있어요.

### 결정이 지켜지지 않을 때

후보의 `apply_state`가 `decision_contradicted`이면 결정대로 계산할 수 없는 것이에요. 예를 들어 부모가 합쳐져 한 객체인 자식 둘을 `different`로 정한 경우예요. 부모 병합을 먼저 되돌리거나 결정을 거둬요. 관계 개수 제한(예: 서버 하나가 랙 두 곳)은 결정을 막지 않고 링크 문제로만 알려요. 틀린 링크를 소스에서 고치거나 `different`로 정해요. `applying`이 오래 남으면 KG의 최근 실행 가운데 `trigger`가 `duplicate_decision`인 실행이 왜 끝나지 못했는지 보세요. 서버가 간격을 늘려 가며 다시 시도해요.

### 식별 이력 읽기 (ADR-0266)

어느 레코드가 한 객체인지는 지금 레코드와 사람의 결정으로 정해요. 그래서 객체는 사람이 정하지 않아도 합쳐지거나 나뉠 수 있어요.

- 한 레코드가 두 객체의 키를 함께 주면 두 객체를 합쳐요. 그런 레코드가 없어지거나 키가 바뀌면 다시 나뉠 수 있어요.
- 두 객체가 같은 방식의 강한 키(제조사와 일련번호처럼)를 서로 다른 값으로 가지면 합치지 않아요. 둘이 함께 주장하는 키는 어느 쪽에도 주지 않고 레코드의 문제 `identity_conflict`로 알려요.
- 사람이 `different`로 정한 두 객체는 레코드가 이어도 합치지 않아요.

결정을 저장할 때 서로 모순되면 `422`로 거절해요. 응답의 문제에 코드와 고치는 법이 있어요. `identity_exceptions.row.already_same`은 다른 결정으로 이미 한 객체라 정할 것이 없다는 뜻, `identity_exceptions.row.merged_twice`는 이미 다른 객체에 흡수된 객체를 또 흡수시킨다는 뜻, `identity_exceptions.row.contradiction`은 `same` 결정들로 한 객체가 된 둘을 `different`로 정한다는 뜻이에요.

**무엇이 어디에 남나.** 감사 로그는 사람의 결정을 남겨요. 결정이나 리버트를 제출하면 `duplicate_decision_proposed`, 서버가 그 결정을 적용하면 `duplicate_decision_applied`예요. 객체가 실제로 합쳐지고 나뉜 일은 식별 이력에 남아요. 레코드 때문에 합쳐진 것은 사람이 한 일이 아니라서 감사 로그에 없고 식별 이력에서 찾아요.

식별 이력은 `GET /v1/kgs/{kg}/identity-events`(최신순)와 `.../identity-events/{event_id}`(하나)로 읽어요. 사건의 `kind`는 `merge`(`retired`가 `into`에 흡수됨), `split`(`retired`가 다시 나옴), `revive`(다른 이유로 닫힌 객체가 되살아남)예요. 레코드가 모두 다른 객체로 옮겨 가서 객체가 비면 객체를 폐기하지 않는 피드여도 닫혀요. 옮겨 간 객체가 하나면 `merge`(`cause: redirect`)가 남아 옛 ID로 읽어도 그 객체가 나오고, 둘 이상이면 옮겨 간 객체마다 `split`이 남으며 `into`가 닫힌 옛 객체예요. 두 객체를 모두 읽을 수 있는 호출자에게만 보여요. 하나를 읽으면 옮겨 간 링크의 옛 ID와 새 ID(`link_map`)도 있어요.

병합·분리 사건의 `cause`는 다음 가운데 하나예요.

| `cause` | 뜻 |
|---|---|
| `record` | 레코드가 두 객체의 키를 함께 주어 합쳐졌거나, 더는 주지 않아 나뉘었어요 |
| `decision` | 사람의 결정(같다, 다르다)으로 합쳐지거나 나뉘었어요. 결정을 만들거나 바꾸거나 회수한 것이 닿은 일이면 레코드도 함께 바뀌었어도 이 값이에요 |
| `parent_merge` | 부모가 합쳐지거나 나뉘어서 키가 같은 자식도 따라 합쳐지거나 나뉘었어요 |
| `redirect` | 분리한 뒤 흡수됐던 ID 대신 다른 ID를 쓰게 되거나, 객체의 레코드가 모두 다른 한 객체로 옮겨 가서(예: 키 값이 고쳐짐) 객체가 닫혀, 옛 ID로 읽어도 지금 객체로 답하도록 남긴 안내예요. 되돌릴 수 없어요(`revertible: false`) |
| `upgrade` | 업그레이드 뒤의 첫 계산이 앞 릴리스와 다르게 합치거나 나눴어요 |

`revive` 사건과 원인을 적기 전에 저장한 사건에는 `cause`가 없어요. 이 값은 늘어날 수 있으니 모르는 값은 그대로 두세요.

병합 사건의 `absorbed_keys`는 흡수된 객체가 갖고 있던 식별 키예요. 항목은 `scheme`(식별자 방식, 또는 키를 이루는 속성을 `+`로 이은 것)과 `value`(속성이 여럿이면 U+001F 문자로 이은 값)예요. 값은 레코드가 준 키 값을 정규화한 형식이라(MAC 주소는 구분 기호 없는 소문자), 키 속성을 객체 속성으로 두지 않은 매핑에서도 남아요. 이 사건을 되돌릴 때 흡수된 객체에서 읽을 키가 없으면 여기 저장한 강한 키를 결정에 적어요. 분리, 되살림, 키를 저장하기 전의 사건에는 없어요.

`filter[cause][equals]`나 `filter[cause][in]`(쉼표로 나열)으로 거를 수 있어요. `cause`가 없는 사건은 어느 값에도 걸리지 않아요. 아래의 주소, 객체 ID, 값은 지어낸 것이에요.

```bash
# 레코드가 합친 것만
curl -sS -g -H "Authorization: Bearer $TOKEN" "https://praxium.example.test/v1/kgs/main/identity-events?filter[cause][equals]=record"
# 사람의 결정과, 부모를 따라 일어난 것
curl -sS -g -H "Authorization: Bearer $TOKEN" "https://praxium.example.test/v1/kgs/main/identity-events?filter[cause][in]=decision,parent_merge"
```

```json
{ "event_id": "ie-4-0", "kind": "merge", "change_seq": 4, "object_type": "PhysicalServer",
  "retired": { "object_id": "obj_fedcba9876543210fedcba9876543210", "display_name": "srv-1.example.test" },
  "into": { "object_id": "obj_0123456789abcdef0123456789abcdef", "display_name": "Server SN-1" },
  "links_moved": 1, "revertible": true, "cause": "record",
  "absorbed_keys": [ { "scheme": "is.bmc_mac", "value": "02005e100001" } ] }
```

**리버트.** 잘못 합쳐진 것은 그 `merge` 사건에 `POST .../identity-events/{event_id}:revert`를 보내요. 두 객체를 `different`로 정하는 제안이 생기고, 승인하면 레코드에서 다시 계산해요. 식별 이력은 되감지 않고 분리 사건이 새로 남아요.

**되돌려도 한쪽이 돌아오지 않는 경우.** 두 객체를 이어 주던 레코드는 분리한 뒤 한쪽에만 남아요. 다른 쪽에 남길 레코드가 그 이어 주던 레코드뿐이었다면 그쪽 객체는 되살아나지 않아요. 그쪽의 키만 주는 레코드가 들어오면(이어 주던 레코드가 그렇게 바뀌어 다시 오거나, 다른 레코드가 오면) 되살아나요.

### 수집 실행을 화면에서 하기 (ADR-0140)

`-source-ingestion`으로 뜬 서버의 웹 화면에는 왼쪽 메뉴에 "수집 실행"이 있어요(주소는 `#/runs`). 위의 REST 경로를 화면으로 부르는 것이라서 규칙은 같아요. 이 화면은 기능을 확인하는 수준의 임시 화면이에요. 켜지 않은 서버에서는 화면이 "이 서버는 `-source-ingestion` 없이 시작되어 수집을 하지 않습니다"라고 말해요.

- **소스 표.** 정의에 있는 소스의 ID, 이름, 어댑터, 데이터셋 수, 켜짐이나 꺼짐, 마지막 실행의 단계와 시각이 있어요. 마지막 실행의 번호를 누르면 그 실행으로 가요.
- **시작.** `operator` 역할이 있으면 표 아래에 시작 폼이 있어요. KG(처음 값은 `main`)와 소스를 고르고, 승인할 안전장치 이유(처음 적용, 정의가 바뀜, 읽기가 불완전함, 객체가 많이 사라짐)를 체크 박스로 골라요. 체크 박스마다 쉬운 설명이 붙어 있어요. 아직 실행한 적 없는 소스를 고르면 "처음 적용"을 체크하라는 안내가 나와요. 체크하지 않으면 안전장치가 멈춰서 실행이 취소로 끝나요. 꺼진 소스는 목록에서 고를 수 없어요. 파일 어댑터(`file`) 소스는 서버에 입력 폴더(`-source-inbox`)가 있으면 고를 수 있고, 없으면 고를 수 없어요. 그때는 명령줄의 `praxium ingest run`으로 수집해요(화면이 한 번 알려 줘요). 시작하면 그 실행의 화면으로 가요. 시작을 누를 때마다 새 `Idempotency-Key`를 쓰고, 실패한 같은 시작을 다시 누르면 같은 키를 다시 써요. `operator` 역할이 없으면 폼은 없고 그 이유만 나와요.
- **같은 소스의 열린 실행.** 409 `conflict.ingest_run_open`이면 그 실행으로 가는 링크가 나와요.
- **실행 목록.** 최신순이고 소스, KG, 단계로 필터링해요. 필터링 조건은 주소에 담겨서 링크로 공유할 수 있어요. 페이지 크기는 25개, 50개, 100개예요.
- **실행 하나(`#/runs/<번호>`).** 단계, 종류(전체 읽기 등), 시작 방식(직접 시작), 적용 방식(자동 적용 등), 시작과 종료 시각, 종료 상태의 의미와 다음에 할 일, 종료 분류(설정 문제, 일시적 문제, 프락시움 안의 문제), 종료 코드(지원 문의에 쓰도록 코드 그대로), 안전장치가 찾은 이유(멈췄는지, 숫자, 승인하는 법), 실행 보고서(건수와 코드), 그 소스의 레코드 문제가 있어요. 보고서의 건수는 이 실행이 다시 본 범위의 수이고 KG 전체의 합이 아니에요(데이터가 있는 KG에 새 소스를 붙여 처음 돌린 실행은 자기 레코드만 다시 봐서 링크 수 같은 건수가 전체 계산보다 작아요. 자세한 것은 [수집 정의 안내서](ingest-definitions.md)의 실행 출력 설명). 소스의 레코드 문제는 KG에 지금 남은 것을 보여 줘요. 화면이 이름을 모르는 값은 서버가 준 값 그대로 보여요. 끝나지 않은 동안은 몇 초마다 새로 읽어요. 숨겨진 탭에서는 읽지 않고, 실행이 끝나면 멈춰요. 단계가 바뀌면 스크린 리더에도 알려요. `operator` 역할이면 "실행 취소"를 눌러요. 확인 창을 거친 뒤 취소 요청(202)을 보내고, 화면은 "취소를 요청했습니다"라고만 말해요. 실행이 안전한 지점에서 멈추면 단계가 취소됨으로 바뀌어요. 레코드 문제는 지금 KG에 남아 있는 그 소스의 문제이지 그 실행 때의 기록이 아니에요(그 실행이 다시 계산한 레코드의 문제만 바뀌어요). 앞의 50줄을 보여 주고 "더 보기"로 이어 읽어요. 종류 필터 조건은 주소(`problem_kind`)에 담겨요. KG를 읽는 역할(`read`)이 있어야 보여요. 문제에 소스의 값이 들어 있기 때문이에요.
- **확인과 버리기.** 사람의 확인을 기다리는 실행(`awaiting_confirmation`)은 REST의 `POST /v1/sync-runs/{run_id}:confirm`(계산을 다시 해서 적용)과 `POST /v1/sync-runs/{run_id}:discard`(아무것도 바꾸지 않고 끝냄)로 풀어요. `operator` 역할이 필요하고 화면에도 두 버튼이 있어요. 같은 KG에서 다른 실행이 일하는 동안에는 확인이 `409`로 거절되고, 실행을 읽으면 `waiting_for`가 어느 실행을 기다리는지 말해요. 그 실행이 끝나거나 취소된 뒤 다시 확인해요. 버리기는 언제나 돼요.
- **화면에 없는 것.** 정의와 시크릿의 편집은 화면에 없어요.

### 받는 웹훅의 키 (ADR-0107)

소스의 변화를 알리려고 다른 제품이 부르는 받는 웹훅은 서명이나 토큰으로 증명해요. 이 키는 서버가 만들고 **한 번만** 보여 줘요(값을 고르거나 다시 볼 수 없어요). 소스 접속 시크릿과 다른 파일(`webhook-secrets.json`)에 두고, 다른 키 파일(웹훅 키)로 암호화해요. 아래의 id는 지어낸 것이에요.

```bash
praxium secret webhook-issue crm/changed -kind hmac -data-dir /var/lib/praxium
praxium secret webhook-rotate crm/changed -data-dir /var/lib/praxium
praxium secret webhook-retire crm/changed -version 1 -data-dir /var/lib/praxium
praxium secret webhook-delete crm/changed -data-dir /var/lib/praxium
```

- id는 `<소스 id>/<웹훅 id>`이고 `-kind`는 증명의 종류(`hmac`, `header_token`, `basic`, `url_token`)예요. 값은 `hmac`이면 `whsec_…`, 아니면 토큰이에요. Basic의 사용자 이름은 웹훅 id예요.
- `webhook-rotate`는 새 버전을 더하고 옛 버전도 `webhook-retire`로 폐기할 때까지 확인해서, 보내는 쪽을 바꾸는 동안 끊기지 않아요.
- **웹훅 키 파일**은 처음 만들 때 사용자 설정 폴더 아래 `praxium/keys/<데이터 폴더의 식별자>.webhook.key`로 만들어요. `-secrets-key-file`로 위치를 정해요. 마스터 키와 별개이고 서로 대신하지 못해요. 따로 백업해 둬요. 잃으면 웹훅의 키를 다시 만들어요. 데이터 폴더 안에는 둘 수 없어요.
- 서버가 데이터 폴더를 사용하는 동안에도 이 명령을 쓸 수 있어요. 명령과 서버(REST)는 같은 코드와 같은 파일 잠금으로 웹훅의 비밀 파일을 써서 한쪽이 쓰는 동안 다른 쪽은 기다리고, 한쪽이 만든 키를 다른 쪽이 바로 읽어요. 서버가 다음 호출부터 새 키로 확인해요. 시험(`TestWfbTheKeysOfTheWebhooksAreMadeAndReadOverRestAndByTheSameCommands`)이 서버가 도는 동안 이 명령으로 키를 바꾸고 REST로 읽어요.
- 웹훅의 비밀은 데이터 폴더의 `webhook-secrets.json`에 있어요. 접속 시크릿의 `secrets.json`에는 들어가지 않아서, 이 기능이 없는 옛 프로그램으로 되돌려도 `secrets.json`은 그대로 열려요. 두 파일과 두 키 파일을 함께 백업해요. `praxium secret list`와 `show`는 접속 시크릿만 보여 줘요.

**REST로 하기 (ADR-0256).** 서버가 `-source-ingestion`으로 떠 있으면 같은 일을 소스 밑의 경로로 해요. `operator`와 `admin`이 바꾸고 `auditor`도 읽어요. 키의 값은 발급과 교체의 응답에 한 번만 있고 목록과 한 건 읽기에는 없어요. 서버는 `-webhook-key-file`로 웹훅 키 파일의 위치를 받아요(주지 않으면 위의 기본 자리). 파일이 없으면 처음 발급할 때 서버가 만들고 응답의 `key_file_created`가 true이니 그때 백업해요. 아래의 소스와 웹훅 id는 지어낸 것이에요.

```
# 소스 정의에 선언한 웹훅마다 한 줄(키가 없는 웹훅은 state가 not_issued)
curl -sS -H "Authorization: Bearer $TOKEN" "$BASE/v1/sources/crm/webhook-keys"
# 발급(값이 secret에 한 번 보여요). 명령줄: praxium admin webhook-key issue crm changed
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: hook-issue-0001" -H "Content-Type: application/json" -d '{"webhook_id":"changed"}' "$BASE/v1/sources/crm/webhook-keys"
# 새 버전 더하기와 옛 버전 폐기와 없애기(없애기는 읽을 때 받은 ETag를 If-Match로 보내요)
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: hook-rotate-0001" "$BASE/v1/sources/crm/webhook-keys/changed:rotate"
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: hook-retire-0001" "$BASE/v1/sources/crm/webhook-keys/changed/versions/1:retire"
curl -sS -X DELETE -H "Authorization: Bearer $TOKEN" -H "If-Match: $ETAG" "$BASE/v1/sources/crm/webhook-keys/changed"
```

명령 `praxium secret webhook-*`와 이 경로는 같은 코드와 같은 키 파일을 써서 한쪽에서 만든 키를 다른 쪽이 그대로 읽고 바꿔요. 보내는 쪽은 `POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive`로 서명한 이벤트를 보내요. 이 입구는 사용자 토큰을 쓰지 않고, 서버가 소스 정의의 웹훅 선언과 위 키로 요청을 확인해요(표준 웹훅 서명은 `Webhook-Id`, `Webhook-Timestamp`, `Webhook-Signature` 머리글이고 시계 차이는 300초까지 받아요). 확인하지 못한 요청은 이유를 구분하지 않고 모두 같은 `401`로 거절해요. 같은 `Webhook-Id`를 다시 보내면 `duplicate: true`로 답해요. 레코드 웹훅은 처음 결과를 돌려주고, 신호 웹훅은 서버가 하루 동안 기억해서 표시를 다시 하지 않아요(서버를 다시 시작하면 잊지만 신호가 두 번 받혀도 기다리는 신호는 하나라서 실행이 더 열리지 않아요). 레코드 웹훅의 소스에 끝나지 않은 실행이 있으면(레코드를 읽는 중이거나 사람의 확인을 기다리는 중) 아무것도 받지 않고 503 `stale.run_open`과 `Retry-After: 30`으로 답해요. 같은 메시지를 다시 보내요. `signal` 종류는 "소스가 바뀌었으니 다시 읽어라"는 뜻이고, 서버가 `POST /v1/sync-runs`와 같은 시작으로 그 소스의 실행을 열어요(ADR-0256). 그래서 소스가 받는 거절이 그대로 걸려요: 정의에서 끈 소스, 보류한 소스, 창 밖, 차단기가 열린 소스, 열린 실행이 있는 소스, 첫 실행의 검토. 신호에 대한 답 202는 신호를 받았다는 확인일 뿐이에요. 실행이 열렸는지는 실행 목록(`trigger`가 `webhook_signal`, `trigger_ref`가 `<웹훅 id>/<Webhook-Id>`)과 `GET /v1/sources/{source_id}`의 `signal`(`pending`, `pending_since`, `pending_ref`, `last_refusal`)로 봐요.

- **합쳐요.** 소스에 열린 실행이 있거나 마지막 실행이 시작된 지 10초가 지나지 않았으면 신호는 기다려요. 기다리는 동안 온 신호는 모두 하나예요. 실행이 끝나고 10초가 지나면 실행이 하나만 더 열려요. 신호가 몇 번 와도 실행이 쌓이지 않아요.
- **거절 원인이 소스에 보여요.** 창 밖, 차단기, 정의에서 끔 같은 이유로 실행이 열리지 못하면 신호는 기다리고 `signal.last_refusal`에 원인과 시각이 남아요. 원인이 사라지면 실행이 열려요. 기다리는 동안 `signal.pending`은 계속 true예요. 같은 원인으로 거절된 소스는 서버가 2초, 4초로 늘려 30초까지 기다렸다가 다시 보고(실행이 하나 끝나면 바로 다시 봐요), 원인이 바뀔 때만 로그와 감사에 한 줄을 남겨요. 열린 실행 때문에 기다리는 것은 거절이 아니에요. 원인이 바뀔 때 감사에 `webhook_signal_refused` 한 줄이 남고, 실행이 열릴 때마다 `webhook_signal_run`이 남아요.
- **보류한 소스는 신호를 받지 않아요.** 사람이 보류한 소스(비밀이 샌 경우와 일시 정지)와 정의에서 끈 소스에는 입구가 503 `stale.source_not_receiving`과 `Retry-After: 60`으로 답해요. 보낸 쪽이 받지 않았음을 알고 나중에 다시 보내라는 뜻이에요. 보류하기 전에 이미 받은 신호는 남아 있다가 보류가 풀리면 실행이 열려요.
- **서버를 다시 시작해도 남아요.** 기다리는 신호의 시각과 출처(`signal.pending_ref`)와 마지막 거절 원인(`signal.last_refusal`)은 데이터베이스의 소스 행에 있어서 서버를 다시 시작하거나 다른 서버가 읽어도 같아요. 실행이 시작되면 거절 원인은 지워져요. 다른 서버가 연 실행도 `trigger_ref`를 말해요. 10초는 고정값이고 플래그가 없어요.

**받는 웹훅의 엔드포인트는 TLS 뒤에서만 써요.** 고정 값 인증(`header_token`, `basic`, `url_token`)은 평문에서 망에 그대로 보여요. 평문 HTTP로 열지 말고 TLS를 종료하는 프록시나 서버 뒤에 둬요(평문으로 리슨하는 배포를 헬스 상태에 경고로 보여 주는 일은 서버 쪽 후속 변경에서 해요).

프록시 뒤에서 쓸 때는 프록시를 믿는다고 알려야 해요. 그래야 허용 목록과 실패 제한이 호출자의 주소로 동작해요. 알리지 않고 프록시 뒤에 두면 모든 호출이 프록시 주소 하나로 보여서 엔드포인트 전체의 동시 처리가 4개로 줄어요(안전한 쪽으로 실패해요). 프록시 뒤에서는 반드시 알려요. 주소는 `X-Forwarded-For`의 모든 줄을 합친 목록의 **마지막 항목**이고(프록시가 덧붙인 것이에요), 없거나 주소가 아니면 프록시의 연결 주소로 세지만 주소를 읽지 못한 것이라서 허용 목록이 있는 웹훅은 거절해요. 프록시가 이 헤더를 붙이도록 설정해요. 허용 주소 목록에는 호출자의 주소만 넣고 **프록시 자신의 주소는 넣지 않아요**. 실패 제한은 IPv6를 /64로 세고, 로그에는 온전한 주소가 남아요. 한 주소(IPv6는 /64)에서 동시에 처리하는 호출은 4개까지이고, 본문의 첫 바이트는 2초 안에, 본문 전체는 10초 안에(최대 30초) 와야 해요. 여러 주소로 흩어진 호출자는 엔드포인트가 막지 못해요(주소 4개면 한 웹훅의 동시 처리 16개, 32개면 엔드포인트 전체의 동시 처리 128개). 기한이 지나면 풀리므로 연결을 계속 새로 열어야 하고, 이것은 앞단 프록시나 방화벽의 연결 제한이 맡아요. 실패 기록의 표는 키 8,192개가 차면 비워지고 그때 실패 제한이 새로 시작해요. 처리량은 주소별 동시 4개 제한이 막아요. 검증기가 고장 나면(키 파일 문제 등) 그 로그는 웹훅마다 처음 한 줄, 그 뒤 분당 한 줄이에요. 읽기 기한을 걸 수 없는 서버 구성에서는 엔드포인트가 호출을 받지 않아요. `allow_ips`에는 IPv4 주소를 IPv4 꼴로 써요(`::ffff:`로 시작하는 꼴은 정의 오류예요).

## 8. FalkorDB로 내보내기 (ADR-0172)

KG는 언제나 PostgreSQL에 있어요(진실은 하나예요). FalkorDB를 쓰면 KG의 **현재 상태를 사본으로 그래프에 둬서** Cypher로 읽을 수 있어요. 사본이라서 FalkorDB가 멈추거나 실패해도 수집 실행은 성공으로 끝나고, 다음 실행이 이어서 맞춰요. 프락시움이 현실 시스템에 쓰는 일이 아니라, 고른 저장소로 프락시움 자신의 데이터를 내보내는 일이에요.

### 지원하는 버전

FalkorDB는 지금 두 계열이 나란히 나와요. 프락시움은 두 계열을 같은 코드로 다뤄요.

| 계열 | 엔진과 서버 | 프락시움이 맞춰 둔 버전 | 도커 태그(고정) |
|---|---|---|---|
| 6.2.x | Rust 엔진. 서버는 Valkey 9.2가 기본이에요(Redis는 `-redis` 태그) | 6.2 | `falkordb/falkordb:6.2.1` (서버를 Valkey로 못 박으려면 `6.2.1-valkey`) |
| 4.22.x | C 엔진, 유지보수 계열. 서버는 Redis예요 | 4.22 | `falkordb/falkordb:v4.22.6` |

- 태그를 `latest`로 두지 마요. 6.0부터 `latest`는 6.x를 받고, 6.2부터는 서버도 Valkey로 바뀌어서 같은 명령이 다른 서버를 받아요. 4.22.x는 `v4.22.x` 태그를 직접 써야 해요.
- 4.x 데이터 볼륨을 6.x 이미지에 그대로 붙이지 마요(6.0 발표 글은 4.x 운영 서버를 6.0으로 올리지 말라고 해요. 6.2부터 올리는 길이 생겼다고 하니 올리려면 FalkorDB 문서를 따라요). 프락시움의 그래프는 KG의 사본이라서 새 서버에 `kg export falkordb`로 다시 넣는 길이 가장 안전해요.
- 표는 가짜 서버 시험과 아래 `praxium falkordb check`가 "표에 있는 버전"으로 보는 계열이에요. 표에 없는 버전은 `check`가 알려 주고, 그래도 돌려는 보지만 확인된 것은 아니에요. 진짜 서버로 돌린 결과는 아래 절차로 사내에서 확인해요.
- 라이선스: FalkorDB 6.2.0부터 SSPLv1 또는 AGPLv3 중에서 골라요. 프락시움은 서버를 같이 배포하지 않고 접속만 해요. 서버의 라이선스는 서버를 받는 쪽이 따로 확인해요.

### 켜기

`ingest run`과 `api serve -source-ingestion`에 같은 플래그를 주면 실행이 성공할 때마다 그 KG를 적재해요. 주소가 없으면 꺼져 있어요.

```
praxium ingest run ... -store-dsn-file db.dsn \
  -falkordb-addr falkordb.example.test:6379 \
  -falkordb-password-file falkordb.pw \
  -falkordb-tls -falkordb-ca-file ca.pem
```

| 플래그 | 뜻 |
|---|---|
| `-falkordb-addr host:port` | FalkorDB 주소. 없으면 끈다 |
| `-falkordb-password-file` | 비밀번호가 든 파일. 비밀번호는 로그, 오류, 출력에 나오지 않아요 |
| `-falkordb-user` | 사용자(Redis ACL). 비우면 비밀번호만으로 로그인해요 |
| `-falkordb-tls` | TLS로 붙어요. 인증서는 언제나 검사해요(끄는 길이 없어요) |
| `-falkordb-ca-file` | 서버 인증서를 검사할 인증 기관(PEM). 없으면 시스템 기본이에요 |
| `-falkordb-graph` | 그래프 이름 틀. 기본 `praxium_{kg}`이고 `{kg}`가 꼭 있어야 해요 |
| `-falkordb-max-sensitivity` | 그래프 저장소가 없는 KG의 그래프에 복사하는 속성의 가장 높은 민감도(`open`, `restricted`, `confidential`. 기본 `open`) |

링크 로컬(`169.254.x.x` 같은), 멀티캐스트, 지정되지 않은 주소로는 붙지 않아요.

### 그래프의 모양

- 객체 하나가 노드 하나예요. 레이블은 타입 이름(`PhysicalServer`), `praxium_id`는 객체 ID(유일, 인덱스가 있어요), `praxium_name`은 표시 이름이에요.
- 나머지 속성은 KG의 현재 값이에요. 숫자는 숫자로 넣고 수량은 `<이름>`과 단위를 담은 `<이름>_unit` 둘이에요. 정수는 정수로, 소수가 있는 값은 실수로 들어가요(실수 `2.0`은 `2.0`으로 보내서 정수로 저장되지 않아요. 64비트 정수를 넘는 십진수는 실수로 넣어요). 시각은 ISO 8601 글이에요. 값이 없으면 속성을 두지 않아요. 목록은 글만, 참거짓만, 정수만 든 것일 때만 목록이고, 종류가 섞인 목록과 맵, 중첩 목록은 JSON 글이에요. 휘발성 값(전원 상태 같은)도 들어가요.
- 부모 타입이 있는 타입의 노드는 조상 타입의 레이블도 달아요. 그래서 `MATCH (n:Asset)`처럼 조상 타입으로도 찾아져요.
- 민감도가 그래프 저장소의 `max_sensitivity`(기본 `open`)보다 높은 속성은 **복사하지 않아요.** 그래프에는 KG의 접근 통제가 없기 때문이에요. 값을 올리는 방법은 아래 "민감도 상한"에 있어요.
- 링크 하나가 관계 하나예요. 관계 타입은 링크 타입 이름(`MOUNTED_IN`), 방향은 KG의 링크 방향, `praxium_id`는 링크 ID예요.
- 퇴역한(닫힌) 객체의 노드는 관계와 함께 지워요.
- 그래프에는 **메타 노드** `:PraxiumGraph`가 하나 있어요. 어떤 KG의 사본인지(`kg`), 어느 변경 번호까지 들어 있는지(`applied_seq`), 적재가 본 봉인된 버전(`kg_version_id`), 모양의 버전(`schema_version`), 복사한 속성의 가장 높은 민감도(`max_sensitivity`), 마지막으로 바꾼 시각(`loaded_at`)이 있어요. 적재는 마지막에 이 노드를 고쳐서, 변경 번호가 곧 "여기까지는 모두 들어 있다"는 뜻이에요.
- 노드 타입마다 `praxium_id`, `praxium_name`, 타입의 식별 키 속성에 인덱스를 만들어요. 있는 인덱스는 `CALL db.indexes()`로 보고 없는 것만 만들어요.
- 이 모양(레이블, 속성, 관계, 인덱스, 메타 노드)은 공개 계약이에요. 버전(`schema_version`, 지금 1)과 전체 설명은 [FalkorDB 그래프의 모양](../design-docs/falkordb-graph-schema.md)에 있어요.

### 증분 적재와 다시 적재

적재가 끝나면 그 KG의 세대와 변경 번호를 PostgreSQL(`kg_export_cursor`)에 남겨요. 다음 실행은 그 뒤에 바뀐 객체와 링크만 보내요(바뀐 게 없으면 쿼리를 보내지 않아요). 기록이 없거나 KG를 복원해서 세대가 바뀌었으면 그래프를 지우고 전부 다시 넣어요. 복사하는 속성의 집합이 바뀌었을 때(속성의 민감 등급이나 저장소의 상한을 바꿨거나 속성을 더하거나 뺐을 때)도 그래프를 처음부터 다시 만들어요. 마지막으로 복사한 번호 뒤의 변경 기록을 서버의 이력 정리가 이미 지웠을 때도 같아요("오래된 이력 지우기", ADR-0240). 서버가 쥔 정의가 바뀌면 다음 실행을 기다리지 않고 바로 만들어요. 그래프를 손으로 고쳤을 때는 직접 시켜요.

```
praxium kg export falkordb -store-dsn-file db.dsn -kg main -falkordb-addr falkordb.example.test:6379 -falkordb-password-file falkordb.pw
```

조직 속성이 있는 KG는 `-data-dir`도 같이 줘요. 실행 보고에는 한 줄이 더 나와요(`-json`이면 `falkordb` 객체):

```
  falkordb: ok graph=praxium_main changes nodes=1 relationships=0 removed=0
  falkordb: failed graph=praxium_main code=falkordb_unreachable (the KG is applied; the next run catches the graph up)
```

실패 코드는 `falkordb_unreachable`(붙지 못함), `falkordb_tls_failed`, `falkordb_auth_failed`, `falkordb_timeout`, `falkordb_query_failed`(서버가 오류로 답함), `falkordb_protocol_error`예요. 실패하면 변경 번호를 옮기지 않아서 다음 실행이 같은 변경을 다시 보내요. 서버가 권한 없음(`NOPERM`), 시간 초과, 아직 불러오는 중(`LOADING`), 바쁨(`BUSY`), 쓰기 대기열 가득 같은 오류로 답해도 모두 `falkordb_query_failed`이고, 서버의 말이 오류 글에 그대로 들어가요. 프락시움은 이 글로 동작을 정하지 않아요: 그래프가 있는지는 `GRAPH.LIST`로, 인덱스가 있는지는 `CALL db.indexes()`로 보고, 버전마다 글이 달라도 같게 동작해요.

### 읽기 예시

```
MATCH (s:PhysicalServer) RETURN s.praxium_name, s.model LIMIT 10
MATCH (s:PhysicalServer)-[:MOUNTED_IN]->(r:Rack) RETURN r.praxium_name, count(s) AS servers ORDER BY servers DESC
MATCH (n {praxium_id: 'obj_...'})-[*1..2]-(m) RETURN n, m
```

마지막 예시의 가변 길이 경로(`[*1..2]`)는 4.20.0에서 의미가 바뀌었다고만 알려져 있어서, 두 계열에서 같은 그래프로 돌려 결과 행이 같은지 확인해 봐요(아래 "진짜 FalkorDB로 확인하기"의 표).

### 웹이나 REST로 연결과 대상을 고르기 (ADR-0173)

플래그 대신 서버에 FalkorDB 연결을 등록하고 KG마다 어디로 보낼지 고를 수 있어요. 이 길은 PostgreSQL 저장소(`-store postgres`)의 서버에서 돼요. 역할은 `admin` 또는 `operator`예요.

1. **비밀번호는 시크릿 저장소에 먼저 넣어요.** 요청 본문으로는 받지 않아요. 비밀의 범위에 연결의 id를, 허용 주소에 FalkorDB 주소를 넣어요.

   ```
   praxium secret put sec_falkor -kind password -data-dir data -scope falkor-main -host falkordb.example.test:6379
   ```

   서버는 `-store-data-dir`(비밀이 있는 폴더)와 `-secrets-key-file`로 떠 있어야 해요.
2. **연결을 등록하고 시험해요.** 응답에는 비밀번호가 나오지 않고 비밀의 이름(`password_secret`)과 `has_password`만 나와요.

   ```
   POST /v1/graph-stores      {"id":"falkor-main","addr":"falkordb.example.test:6379","tls":true,"password_secret":"sec_falkor"}
   POST /v1/graph-stores/falkor-main:test      -> {"ok":true,...}  또는 {"ok":false,"code":"falkordb_auth_failed",...}
   ```

   연결을 바꾸려면 `PATCH /v1/graph-stores/{id}`, 지우려면 `DELETE`예요. 둘 다(그리고 `PATCH /v1/kgs/{kg}`도) 읽을 때 받은 `ETag`를 `If-Match`로 보내야 해요. 없으면 428, 그 사이에 바뀌었으면 412예요(아직 없는 `main`에는 `*`). KG가 쓰는 연결은 지워지지 않아요(먼저 KG를 풀어요).
3. **KG에 묶어요.** `PATCH /v1/kgs/main`에 `{"graph_store":{"id":"falkor-main","graph":"praxium_main"}}`를 주면 `main`(없으면 만들어요)의 수집 실행이 끝날 때마다 그 연결의 그 그래프로 적재해요. `graph`를 비우면 `praxium_{kg}`이에요. 이름에 `{kg}`가 없으면 고정 이름이라서 한 연결 안에서 KG 하나만 쓸 수 있어요. `{"graph_store":null}`은 묶음을 풀어서 서버의 `-falkordb-*` 플래그(있으면)를 따르게 해요. 묶음도 플래그도 없으면 적재하지 않아요.
4. **민감도 상한을 정해요(선택).** 연결을 등록하거나 고칠 때 `max_sensitivity`(`open`, `restricted`, `confidential`. 기본 `open`)를 줘요. 그 연결의 그래프에 복사하는 속성의 가장 높은 민감도예요. 기본이면 `open`보다 높은 속성은 복사하지 않고, 그래서 그래프를 읽는 데 특별한 등급이 필요 없어요. 올리면 그 등급까지의 속성이 그래프에 들어가고, 그래프를 읽는 사람은 그 등급 이상이어야 해요(아래 "Cypher로 읽기"). 값을 바꾸면 `PATCH`의 답에 `reload_required: true`가 와요. 그 연결을 쓰는 KG의 다음 적재가 그래프를 처음부터 다시 만들어서 새 상한이 들어가요(바로 하려면 다음 단계의 다시 적재). 모델이나 오버레이가 속성의 민감 등급을 올릴 때는 서버가 정의를 따라가는 대로 그래프를 바로 다시 만들어 그 속성을 지워요(소스 수집이 없어도 돼요). 다시 만드는 동안 그 그래프로 보내는 Cypher 질의는 `conflict.state_not_allowed`(이유 `graph_rebuilding`, `Retry-After`)로 거절돼요. `GET /v1/kgs/main`의 `graph_export.stale`이 그 상태를 알려요. 올릴 때는 그래프를 읽는 길(아래 "Cypher로 읽기"의 직접 연결)도 그 등급을 읽어도 되는 사람으로 좁혀져 있는지 먼저 확인해요. 플래그만 쓰는 KG는 `-falkordb-max-sensitivity`(기본 `open`)가 같은 일을 해요.
5. **다시 적재하고 상태를 봐요.** `POST /v1/kgs/main/graph-store:rebuild`는 `202`로 답하고 서버가 그래프를 지우고 전부 다시 넣어요. 넣는 동안 그래프에는 메타 노드(맨 마지막에 써요)가 없어서 읽기는 `graph_not_loaded`로 거절돼요. 다시 적재가 중간에 실패하거나 서버가 내려가면 `graph_export`가 "적재하지 않음"으로 남고 다음 적재(실행이 끝날 때나 다시 `:rebuild`)가 처음부터 전부 다시 해요. 반쪽 그래프에 바뀐 것만 덧붙이지 않아요. `GET /v1/kgs/main`의 `graph_export`에 마지막 시도의 성공 여부, 실패 이유 코드, 전부/변경, 노드·관계·지운 수, 변경 번호, 시각, 이 서버에서 도는 중인지가 있어요. 명령줄 `ingest run`은 계속 플래그만 써요.

### Cypher로 읽기 (ADR-0207)

적재한 그래프는 세 길로 읽어요. 길마다 지켜 주는 것이 달라서 고를 때 알아 둬요.

| 길 | 누가 | 프락시움이 지켜 주는 것 |
|---|---|---|
| REST `POST /v1/kgs/{kg}/graph-store:query` | 읽기 역할의 계정 | 계정의 권한과 등급, 계정별 한도, 시간 제한과 행 수 제한, 감사 기록 |
| MCP 툴 `kg_cypher` | 에이전트의 서비스 계정 | 위와 같아요(`-mcp-max-sensitivity` 상한과 `-mcp-*` 한도도 걸려요) |
| FalkorDB에 직접 연결 | FalkorDB의 계정(ACL)이 있는 사람 | **없어요.** 아래 경고를 꼭 읽어요 |

**REST와 MCP로 읽기.** 읽기 전용 질의만 보내요(`GRAPH.RO_QUERY`라서 쓰는 질의는 FalkorDB가 거절해요). 값은 질의 글에 이어 붙이지 말고 `params`로 줘요.

```
POST /v1/kgs/main/graph-store:query
{"query":"MATCH (s:PhysicalServer)-[:MOUNTED_IN]->(r:Rack) WHERE r.praxium_name = $rack RETURN s.praxium_name, s.model LIMIT 50",
 "params":{"rack":"rack-a01"}, "max_rows":50, "timeout_ms":3000}
```

- 응답의 `data`는 `columns`, `rows`, `truncated`, `elapsed_ms`이고, `meta.graph`가 그래프의 메타 노드에서 읽은 `kg_version_id`, `applied_seq`, `loaded_at`을 줘요. **그래프는 사본이라 `loaded_at`만큼 오래됐을 수 있어요.** 최신이 필요하면 `GET /v1/kgs/{kg}`의 변경 번호와 `applied_seq`를 견줘요.
- 한도: 질의는 8192바이트까지, 행은 기본 200(최대 1000, MCP는 200), 시간은 기본 5초(최대 30초, MCP는 10초)예요. FalkorDB에는 `TIMEOUT`을 주고 서버는 그보다 조금 더 기다려요. 답이 4MiB를 넘으면 `invalid_input.query_failed`(이유 `result_too_large`)니까 `LIMIT`을 걸거나 값을 줄여요.
- 수는 `params`에서 소수점이나 지수가 없으면 정수, 있으면 실수로 가요(`2`와 `2.0`은 달라요).
- 노드는 `{"_type":"node","id":...,"labels":[...],"properties":{...}}`, 관계는 `{"_type":"relationship","type":...,"src":...,"dst":...}`로 와요. `id`는 FalkorDB 안의 번호라 바뀔 수 있어요. 오래 쓸 키는 `praxium_id`예요.
- 호출자는 **그 KG를 통째로 읽을 수 있어야** 해요(타입으로 잘린 권한이면 `permission.not_in_scope`예요). 등급은 그래프가 가진 가장 높은 민감도 이상이어야 해요(연결의 `max_sensitivity`와 메타 노드가 말하는 것 가운데 높은 쪽). 낮으면 `permission.not_in_scope`(이유 `graph_sensitivity`)이고 그래프에는 아무것도 보내지 않아요.
- 적재 대상이 없는 KG, 아직 적재하지 않은 그래프는 `conflict.state_not_allowed`(이유 `kg_not_copied`, `graph_not_loaded`, `graph_rebuilding`)예요. `graph_rebuilding`은 복사하는 속성의 집합이 바뀌어 서버가 그래프를 다시 만드는 중이라는 뜻이니 `Retry-After`만큼 기다렸다 다시 물어요.
- 감사 기록(`GET /v1/audit-records?filter[action][equals]=graph_query`)에 호출마다 한 줄이 남아요: 누가, 어느 KG, 질의의 해시, 행 수, 결과(거절한 것도), 걸린 시간, 채널. **질의 글과 `params`의 값은 남기지 않아요.**
- 로그인과 연결은 적재와 같은 연결 설정을 써요. 그래서 이 길은 `GRAPH.RO_QUERY`를 쓸 수 있는 계정이어야 해요(아래 "진짜 FalkorDB로 확인하기"의 ACL 예시에 `+GRAPH.RO_QUERY`를 더해요).

**직접 연결.** FalkorDB에 `redis-cli` 같은 클라이언트로 붙어 읽어요. 읽기 전용 계정을 따로 만들어 줘요. 아래는 예시이고, 키 패턴과 `GRAPH.LIST`가 서버 버전에서 어떻게 먹는지는 서버마다 다를 수 있으니 만든 뒤에 꼭 시험해요(읽기는 되고 쓰기와 지우기는 `NOPERM`으로 거절되는지).

```
ACL SETUSER graph_reader on '>비밀번호' '%R~praxium_*' +PING +GRAPH.RO_QUERY +GRAPH.LIST
```

```
redis-cli -h falkordb.example.test -p 6379 --user graph_reader --askpass \
  GRAPH.RO_QUERY praxium_main "MATCH (m:PraxiumGraph) RETURN m.kg, m.applied_seq, m.kg_version_id, m.loaded_at, m.max_sensitivity"

redis-cli -h falkordb.example.test -p 6379 --user graph_reader --askpass \
  GRAPH.RO_QUERY praxium_main "MATCH (s:PhysicalServer)-[:MOUNTED_IN]->(r:Rack) RETURN r.praxium_name, count(s) AS servers ORDER BY servers DESC LIMIT 10"

redis-cli -h falkordb.example.test -p 6379 --user graph_reader --askpass \
  GRAPH.RO_QUERY praxium_main "MATCH (n:Asset {praxium_name: 'srv-0001'}) RETURN n.praxium_id, labels(n)"
```

- `GRAPH.QUERY`, `GRAPH.DELETE`, `GRAPH.PROFILE`(질의를 실제로 실행해요)는 이 계정에 주지 않아요.
- 쓰기 계정(프락시움이 적재에 쓰는 계정)을 사람에게 주지 마요. 그래프를 지우거나 고칠 수 있어요.

> **경고: 직접 연결은 프락시움의 권한과 감사를 거치지 않아요.** FalkorDB에 붙은 사람은 프락시움의 역할, 등급, 계정별 한도를 받지 않고, 누가 무엇을 읽었는지 프락시움의 감사 기록에도 남지 않아요(FalkorDB 쪽 기록이 있다면 거기뿐이에요). 그래프에 들어 있는 속성은 모두 읽을 수 있고, 무엇이 들어 있는지는 연결의 `max_sensitivity`가 정해요. 그래서 (1) 기본값 `open`을 올리기 전에 그 그래프에 붙을 사람 모두가 그 등급을 읽어도 되는지 확인하고, (2) FalkorDB는 사내망 안에 두고 TLS와 ACL 계정으로만 열고, (3) 그래프는 사본이라 `loaded_at`만큼 오래됐을 수 있다는 것을 알려 줘요. 읽는 사람을 프락시움의 권한으로 통제해야 하면 직접 연결을 열지 말고 REST나 MCP 길만 열어요.

### 진짜 FalkorDB로 확인하기

테스트는 가짜 서버로 하니까, 처음에는 진짜 FalkorDB로 확인해요. 계열이 두 개라서 두 서버를 나란히 띄워요(태그는 위 표대로 고정해요).

```
docker run -d --name falkordb6 -p 6379:6379 falkordb/falkordb:6.2.1
docker run -d --name falkordb4 -p 6380:6379 falkordb/falkordb:v4.22.6
```

**1. `praxium falkordb check`로 한 번에 봐요.** 서버마다 한 번씩 돌려요. 서버에 `praxium_check_...`라는 그래프를 하나 만들어 쓰고 지워요. 다른 그래프는 읽지도 쓰지도 않아요. 비밀번호는 파일로만 주고, 어느 줄에도 나오지 않아요. 한 단계라도 실패하면 종료 코드가 1이에요.

```
praxium falkordb check -falkordb-addr 127.0.0.1:6379
praxium falkordb check -falkordb-addr falkordb.example.test:6379 -falkordb-password-file falkordb.pw -falkordb-tls -falkordb-ca-file ca.pem
```

```
praxium falkordb check: 127.0.0.1:6379
  ok    connect                connected
  ok    version                server valkey 9.2.0; graph module 6.2.1, in the table of supported versions
  ok    index list             the index is in CALL db.indexes() (...)
  ok    values                 a float written with a point is a float and an integer is an integer; ...
  ...
result: 16 ok, 0 FAIL, 3 info
```

| 단계 | 무엇을 봐요 |
|---|---|
| `version` | 서버와 그래프 모듈의 버전, 지원 표에 있는지 |
| `ping`, `graph list` | 연결과 `GRAPH.LIST` 권한 |
| `index create`, `index list`, `index twice` | 인덱스를 만들고, `CALL db.indexes()`가 읽히는지(적재는 이 목록을 봐요). 두 번째 만들기에 서버가 뭐라고 답하는지는 알려만 줘요 |
| `values` | 소수점이 있는 실수가 실수로, 정수가 정수로 저장되는지, 이스케이프가 든 글(줄바꿈, 따옴표, 역슬래시, 제어 문자, 이모지, 한글), 정수와 글의 목록, 빈 목록, 지수 표기, 이름에 점이 든 속성이 그대로 돌아오는지 |
| `merge twice`, `same id in one batch` | 같은 `praxium_id`를 다시 MERGE해도 노드가 하나인지. 한 묶음 안에 같은 id가 둘일 때 서버가 몇 개를 만드는지(프락시움은 그런 묶음을 보내지 않고 같은 id는 뒤의 행 하나만 남겨요. 서버마다 달라서 알려만 줘요) |
| `write link`, `link made`, `link gone`, `node gone` | 관계 MERGE(`MATCH`, `MATCH`, `MERGE`)와 `DELETE`, `DETACH DELETE` |
| `delete graph`, `delete missing graph`, `graph list after` | 그래프 지우기. 없는 그래프를 지워도 오류가 아닌지(글이 아니라 `GRAPH.LIST`로 정해요) |

`NOPERM`이 나오면 그 계정이 그 명령을 못 쓰는 거예요. 프락시움이 적재에 보내는 명령은 `AUTH`, `PING`, `GRAPH.LIST`, `GRAPH.QUERY`, `GRAPH.DELETE`이고(Cypher 질의, 아래 "Cypher로 읽기"는 `GRAPH.RO_QUERY`를 더 써요)(`check`는 `INFO`와 `MODULE LIST`를 더 보내 버전을 보는데, 거절돼도 버전만 모르는 것으로 지나가요), 계정을 좁히려면 이렇게 줘요. 키 패턴이 `GRAPH.LIST`에도 먹는지는 서버마다 다를 수 있어서 `check`로 확인해요.

```
ACL SETUSER praxium on '>비밀번호' '~praxium_*' +PING +GRAPH.QUERY +GRAPH.DELETE +GRAPH.LIST
```

**2. 적재와 증분 적재.** 같은 KG로 두 서버에 각각 두 번 돌려요.

```
praxium ingest run ... -store-dsn-file db.dsn -falkordb-addr 127.0.0.1:6379
docker exec falkordb6 redis-cli GRAPH.QUERY praxium_main "MATCH (n) RETURN labels(n), count(n)"
```

두 번째 실행의 한 줄이 `changes nodes=0 relationships=0`이면 증분 적재가 되는 거예요. (`redis-cli`는 이미지에 들어 있어요. 6.x 이미지에서도 같아요.)

**3. 서버에서 손으로만 볼 수 있는 것.** `check`가 대신 못 해요.

| 확인 | 어떻게 |
|---|---|
| 큰 KG의 적재 시간(6.2.0에는 `UNWIND` 뒤의 둘째 `MATCH`가 인덱스를 못 쓰는 알려진 문제가 있었고 6.2.1에서 되살렸어요) | 합성 데이터로 노드 10만, 관계 30만쯤을 두 서버에 `kg export falkordb`로 넣어 시간을 견줘요. 관계 쓰기는 `GRAPH.PROFILE`로 `Node By Index Scan`이 보이는지 봐요. 6.x가 눈에 띄게 느리면 6.2.1 이상인지부터 봐요 |
| 서버의 쿼리 시간 제한 | `GRAPH.CONFIG SET TIMEOUT_MAX 1000`처럼 짧게 걸면(6.0.3부터 쓰기에도 걸려요) 1000행 묶음이 잘려서 `falkordb_query_failed`가 나올 수 있어요. 제한을 걸지 않으면(기본 0) 문제없어요. 확인한 뒤 `TIMEOUT_MAX 0`으로 되돌려요 |
| 가변 길이 경로 예시 | 위 읽기 예시의 마지막 줄을 두 서버에서 같은 그래프로 돌려 결과 행이 같은지 견줘요 |
| TLS | 쓰는 서버가 TLS면 `-falkordb-tls`(와 `-falkordb-ca-file`)로 `check`를 돌려요. 기본 도커 이미지에는 TLS가 없어요 |
| 4.22.4부터 쓰기 대기열이 가득 차면 서버가 "다시 시도" 오류로 답해요 | `falkordb_query_failed`로 보이고 다음 실행이 같은 변경을 다시 보내요. 자주 나면 서버의 대기열 설정을 봐요 |

확인한 결과(날짜, 버전, 무엇이 나왔는지)는 "지원하는 버전" 표 아래에 한 줄씩 남겨요.

## 9. 질의: 임의 질의와 저장한 질의 (ADR-0186)

`-store postgres`로 띄운 서버는 `-queries`를 주면 REST로 질의를 받아요. 주지 않으면 그 경로는 503 `server.feature_disabled`(`params.feature`가 `queries`, `params.flag`가 `-queries`)로 답하고 기존 설치는 그대로 떠요. `-store postgres`가 아닌 서버도 같은 코드로 답하고 `params.store`가 `postgres`예요.

```
praxium api serve ... -store postgres -store-dsn-file db.dsn -queries -queries-harden
```

- 질의는 읽기 전용 트랜잭션에서 부르는 사람의 민감 등급 역할로 돌아요. 한도와 거절은 [질의 실행](../design-docs/query-execution.md)에 있어요.
- 질의 실행기는 시작할 때 데이터베이스가 회수되었는지 확인해요. 회수가 안 된 데이터베이스에서는 서버가 뜨지 않고 이유를 알려요. `-queries-harden`은 시작할 때 그 회수를 해 줘요. 이 플래그는 카탈로그 함수의 소유자인 계정(슈퍼유저)이 필요하고, 그런 계정이 아니면 서버가 뜨지 않아요. 서버의 계정이 슈퍼유저가 아니면(기본 구성은 아니에요) 회수를 한 번만 슈퍼유저로 따로 해요. `praxium api harden -grantee <서버 계정> -store-dsn-file <슈퍼유저의 접속 파일>`을 실행하면 회수하고, 서버 계정에는 서버가 쓰는 함수의 권한을 다시 줘요. 슈퍼유저의 접속 정보를 이 명령에 줄 수 없으면 `-print`를 주어 SQL만 출력하고(데이터베이스에 접속하지 않아요) 그것을 슈퍼유저의 `psql`에 넣어요. 회수는 여러 번 해도 같아요. 한 번 해 두고 서버에는 `-queries`만 줘요. 쿠버네티스는 [설치 안내서](install-on-kubernetes.md) 6절에 순서가 있어요.
- 질의는 서버의 다른 풀과 같은 규칙으로 연 풀을 따로 써요(`-store-query-conns`, `-store-read-conns`의 크기를 따라요).
- 모든 호출은 로그에 `praxium query` 한 줄로 남아요(계정, 경로, 등급, 문장의 해시, 행 수, 걸린 시간, 결과). 문장의 글은 남기지 않아요. 같은 줄이 감사 기록(`query_audit`)에도 남아요(이 문서의 10절).
- 임의 질의(`POST /v1/kgs/{kg}/queries:run`)는 사람인 편집자, 운영자, 관리자만 써요. 서비스 계정은 어떤 역할이어도 거절돼요.
- 저장한 질의의 실행과 실행 계획은 KG의 경로 밑에만 있어요(`POST /v1/kgs/{kg}/saved-queries/{id}:run`, `:explain`). 저장한 질의는 서버를 올릴 때와 서버가 정의를 따라가 바꿀 때 모두 다시 준비해 봐요(백그라운드). 안 되는 질의는 `broken`으로 표시되고 부르면 고정된 오류로 답해요. 운영자는 `POST /v1/saved-queries:recheck`로 직접 시킬 수 있어요. 깨진 이유는 `GET /v1/saved-queries/{id}`의 `problems`에 있어요.
- 저장한 질의를 REST로 저장하거나 지우면(`POST /v1/saved-queries`, `PUT`과 `DELETE /v1/saved-queries/{id}`) 제안이 만들어져요. 기본 설정에서는 다른 승인자가 승인할 때까지 검토에서 기다리고(202, 응답에 제안 ID), `-solo-approval`을 켠 배포에서 `approver` 역할을 가진 사람이 저장하면 그 자리에서 병합돼요. 이 규칙은 `-store-data-dir`이 있는 서버에 모두 같아요. 폴더가 새것이고 비어 있어도 첫 질의부터 제안이에요(ADR-0208). 데이터 폴더가 없는 서버(`-store-data-dir` 없음)만 정의 저장소가 없어서 질의를 표에 바로 저장하고 201로 답해요. 응답의 `state`가 `merged`, `in_review`, `unchanged` 중 무엇인지 알려요.

## 10. 범위가 있는 권한 부여와 감사 기록 (ADR-0194)

역할만 쓰는 설치는 아무것도 바꾸지 않아도 지금까지처럼 동작해요. 어떤 역할의 부여가 하나도 없는 사람은 그 역할을 배포 전체에서 써요. 범위를 좁히려면 관리자가 부여를 만들어요.

```
# 승인자 ap1이 sales KG의 order 타입 항목만 승인하게 하기(부여가 생기면 그 역할은 이 범위에서만 써요)
curl -sS -X POST $API/v1/grants -H "Authorization: Bearer $ADMIN_TOKEN" -H "Idempotency-Key: $(uuidgen)" -H 'Content-Type: application/json' \
  -d '{"subject_id":"ap1","role":"approver","scope":{"kgs":["sales"],"members":[{"kind":"type","id":"order"}]},"max_grade":"restricted","reason":"order 담당"}'
# 부여 읽기(관리자, 감사자)와 거두기. 거두기는 읽을 때 받은 ETag를 If-Match로 보내요(ADR-0225)
curl -sS $API/v1/grants?filter[subject_id][equals]=ap1 -H "Authorization: Bearer $ADMIN_TOKEN"
GRANT_ETAG=$(curl -sI $API/v1/grants/g-0123abcd -H "Authorization: Bearer $ADMIN_TOKEN" | awk 'tolower($1)=="etag:"{print $2}' | tr -d '\r')
curl -sS -X POST $API/v1/grants/g-0123abcd:revoke -H "Authorization: Bearer $ADMIN_TOKEN" -H "If-Match: $GRANT_ETAG" -H "Idempotency-Key: $(uuidgen)"
```

- **한 역할의 부여를 모두 거두면** 그 사람은 그 역할로 아무것도 못 해요(부여가 없는 상태로 돌아가지 않아요). 처음부터 다시 배포 전체로 쓰게 하려면 범위가 없는 부여를 하나 만드세요.
- **등급 상한**: 부여의 `max_grade`(`open`, `restricted`, `confidential`)가 읽기와 질의의 등급이에요. 모든 타입을 통째로 읽는 부여가 없는 사람은 질의(`queries:run`)를 못 해요(`permission.not_in_scope`). MCP는 `-mcp-max-sensitivity`(기본 `open`)보다 높게 내보내지 않고, 넘는 속성은 값을 가려요.
- **감사 기록**: `GET /v1/audit-records`(관리자, 감사자)를 `filter[action][equals]=secret_opened`, `filter[target_id][equals]=시크릿id`처럼 걸러 읽어요. PostgreSQL 저장소에서는 데이터베이스의 `audit_record` 표에 남고 고치기와 지우기를 데이터베이스가 거절해요. `-audit-retention-days`(기본 1095, 0은 지우지 않음)가 지난 줄만 서버가 하루에 한 번 지우고 그 일을 기록해요. 파일과 메모리 저장소에서는 서버가 멈추면 사라진다고 시작할 때 알려요.
- **감사 기록을 기간과 행위자로 걸러 읽기**: `filter[at][range]=2030-01-01T00:00:00Z..2030-02-01T00:00:00Z`(시작은 포함하고 끝은 제외해요), `filter[actor][equals]=`, `filter[action][prefix]=grant_`, `filter[target_kind][equals]=`와 `sort=-at`을 함께 쓸 수 있어요. 기간 걸러내기는 시각 색인을 써서 표가 커도 빨라요. 한 번에 읽는 최근 5,000줄을 넘으면 `meta.result_complete.reason`이 `read_cap`으로 알려요(기간을 좁히세요).
- **제안 거절**: 승인자(모델 관리자 포함)는 `POST /v1/proposals/{id}:reject`에 `content_hash`와 사유(`reason`, 필수)를 보내요. 제안과 브랜치가 닫히고(`close_reason: rejected`) 감사 기록에 `definition_proposal_rejected`가 남아요.
- **범위가 좁은 호출자에게 보이는 KG의 변경 번호(알려진 한계, ADR-0230)**: 타입이나 행 조건으로 좁은 부여를 받은 호출자에게도 읽기 응답의 `meta.as_of.change_seq`와 버전 차이의 `from`, `to`는 KG 전체의 최신 변경 번호예요. 읽기를 여러 번 하면서 번호가 오르는 것을 보면 호출자가 볼 수 없는 곳에서 KG가 언제, 몇 번 바뀌었는지는 알 수 있어요. 값이나 객체, 개수는 알 수 없어요. 버전 고정 읽기와 기다림이 이 번호에 기대어서 클로즈드 베타에서는 그대로 두고, 나중에 범위별 변경 번호로 바꿀 예정이에요. 이 정도의 드러남이 곤란한 호출자에게는 부여를 주지 마세요.
- **시크릿이 새어 나갔을 때**: `POST /v1/secrets/{id}:hold-sources`(운영자, 관리자)가 그 시크릿을 쓰는 소스 전부의 시작을 거절하고 돌고 있는 실행에 끝내기를 요청해요. 값을 바꾸고(새 버전을 넣고 옛 버전을 폐기해요) `:release-sources`로 다시 열어요. 중단은 저장소에 남아서 서버를 다시 띄워도 풀리지 않고, 다른 서버는 몇 초 안에 알아봐요.
- **누가 무엇을 읽나(소비 이력)**: KG를 읽는 호출(MCP와 REST의 찾기·객체·이웃)은 성공할 때마다 감사 기록에 한 줄이 남아요(`mcp_read`, `rest_read`. 읽은 타입과 속성의 이름만 있고 값은 없어요). `GET /v1/usage-records`(관리자, 감사자)가 기간(`days`, 기본 30)마다 누가 어느 타입·속성·저장한 질의를 몇 번, 언제 읽었는지 합산해요. `GET /v1/unread-items`는 기간 안에 아무도 읽지 않은 타입·속성·피드를, `GET /v1/kgs/{kg}/flapping-states`는 상태가 자주 뒤집힌 것을 보여 줘요. 소비 이력은 감사 기록의 보존 기간(`-audit-retention-days`)까지만 거슬러 가고, 읽기가 많은 서버는 읽기 줄만큼 기록이 늘어요. 데이터를 돌려주는 읽기(찾기, 객체, 이웃, 도달 집합, 값 검사, 두 버전의 차이)는 성공할 때마다 한 줄이에요. 질의 실행기가 내장 읽기마다 만드는 문장의 기록은 로그에만 남아요. 보존 기간이 지난 줄은 하루에 한 번 1만 줄씩 나눠 지우고, 쌓인 양이 많으면 그날 안에 이어서 지워요(`audit_purged` 줄이 지운 줄 수를 말해요). 줄 종류(`mcp_read`, `rest_read`, `query_audit`)마다 20만 줄까지 읽고, 넘으면 응답의 `truncated_records`가 어느 종류가 잘렸는지 말해요. 잘렸을 때 `unread-items`는 "안 읽힘"으로 판정하지 않고 `undetermined`에 담아요. 기간(`days`)을 줄이면 다시 판정할 수 있어요. 자유 형식 문장은 타입을 가리키지 않아서 개수로만 잡혀요. 영향 분석(`POST /v1/definitions-lineage/what-depends`)은 같은 이력으로 영향받는 소비 주체와 저장한 질의를 함께 답해요(관리자와 감사자에게만).
- **시크릿 교체 알림**: 쓰고 있는 버전이 `-secret-rotation-days`(기본 90, 0은 보지 않음)에 가까워지면 시크릿 읽기의 `rotation.state`가 `due_soon`, 지나면 `overdue`가 되고 감사 기록에 하루 한 줄 `secret_rotation_due`가 남아요.
- **질의 끄기**: `POST /v1/query-switches`(`saved_query_id` 또는 감사에 나온 `statement_hash`)로 질의를 끄면 다음 호출부터 거절하고 돌고 있는 호출은 끝내요. 켜기는 `POST /v1/query-switches/{id}:restore`예요. 끈 목록은 재시작해도 남아요. 서버는 5초마다 저장소의 목록을 다시 읽어 저장소에 쓴 끄기와 켜기를 재시작 없이 반영해요(서버 한 대에서는 서버 자신의 경로로 끈 것이 바로 적용되고, 이 읽기는 다른 곳에서 쓴 것을 따라와요). 읽지 못하면 끈 것은 계속 꺼져 있어요. `-mode development`는 목록이 메모리라서 재시작하면 사라져요.

## 11. REST만으로 KG와 파일 소스를 다루기 (ADR-0254)

서버를 띄우는 일(플래그, 서버가 읽는 데이터 폴더와 입력 폴더와 키 파일), 첫 관리자 만들기, 토큰 복구는 서버 기계에서 하는 일이에요. 그 밖의 KG와 실행에 관한 일은 REST로 끝까지 돼요.

```
# 빈 KG 만들기(관리자). 만들자마자 트라이얼에 쓸 수 있어요
curl -sS -X POST $API/v1/kgs -H "Authorization: Bearer $ADMIN_TOKEN" -H "Idempotency-Key: $(uuidgen)" -H 'Content-Type: application/json' -d '{"name":"scratch","role":"test"}'
# 파일 소스의 파일 올리기(편집자, 운영자). 이름은 소스 정의의 connection.files가 정해요. 20 MB까지예요
curl -sS -X POST $API/v1/sources/src_files/uploads -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)" -F dataset=ds_servers -F file=@servers.csv
# 저장된 소스를 정의를 싣지 않고 시험해 보기
curl -sS -X POST $API/v1/trial-ingests -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)" -H 'Content-Type: application/json' -d '{"kg":"scratch","source_id":"src_files"}'
# 끝난 실행을 같은 설정으로 다시 하기, 소스 멈추기와 켜기, 열린 차단기 풀기(운영자)
curl -sS -X POST $API/v1/sync-runs/R-000007:rerun -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)"
curl -sS -X POST $API/v1/sources/src_files:pause -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)" -H 'Content-Type: application/json' -d '{"reason":"점검"}'
curl -sS -X POST $API/v1/sources/src_files:resume -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)"
curl -sS -X POST $API/v1/sources/src_files:reset-breaker -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: $(uuidgen)"
# 그래프 저장소의 복사본을 못 지워 멈춘 KG 삭제를 다시 하기(관리자). 복사본을 두고 KG만 지우려면 본문에 {"leave_graph_copy":true}
curl -sS -X POST $API/v1/kg-deletions/KD-000001:retry -H "Authorization: Bearer $ADMIN_TOKEN" -H "Idempotency-Key: $(uuidgen)"
# 해시 키 옮기기는 작업이에요: 만들고 읽고 취소해요(관리자)
curl -sS -X POST $API/v1/kgs/main/rekeys -H "Authorization: Bearer $ADMIN_TOKEN" -H "Idempotency-Key: $(uuidgen)"
curl -sS $API/v1/kgs/main/rekeys/RK-000001 -H "Authorization: Bearer $ADMIN_TOKEN"
```

- **KG 지우기는 요청과 승인이에요.** `DELETE /v1/kgs/{kg}`는 아무것도 지우지 않고 요청(`KD-000001`)만 만들어요. 읽은 ETag를 `If-Match`로, KG의 이름을 질의 `confirm`으로 보내야 해요(없으면 428, 이름이 다르면 400). 요청은 위험 등급 R3라서 사람 둘의 승인이 필요하고 그 가운데 하나는 `admin`과 `approver`를 함께 가진 사람이에요. 요청한 사람은 승인하지 못해요(`-solo-approval`로 띄운 시험 서버만 한 번의 승인으로 충분해요). `POST /v1/kg-deletions/{id}:approve`가 요건을 채우면 곧바로 지워요. 보존 기간은 없고, 보존이 필요하면 데이터베이스의 백업과 시점 복구가 해요. 승인 전에는 `:cancel`로 거둘 수 있어요. 열린 실행이 있는 KG는 요청이 거절돼요. 승인한 뒤에는 그 KG에 새 실행을 시작하지 않아요. 복사본을 지우는 동안은 `409`(`params.reason: deleting`)이고, 삭제가 KG를 가린 뒤에는 KG를 읽는 호출도 실행을 시작하는 호출도 `404`예요. 그래프 저장소에 복사본이 있으면 KG보다 먼저 지워요. 복사본을 못 지우면 KG는 그대로 두고 요청이 `failed`(`graph_store.copy_not_removed`)가 되고, 요청의 `error.message`와 `graph_store_copy`(`not_removed`와 복사본의 이름)와 감사 기록의 `kg_deletion_ended`가 같은 사실을 비밀 없이 말해요. 저장소가 다시 답하면 `POST /v1/kg-deletions/{id}:retry`가 받은 승인으로 이어 하고, 기다릴 수 없으면 본문 `{"leave_graph_copy": true}`로 복사본을 두고 KG만 지워요. 그러면 `graph_store_copy.state`가 `left`이고 복사본의 이름이 있으니 그래프 저장소에서 그 이름의 그래프를 직접 지우세요.
- **파일 올리기의 규칙**: 크기는 20 MB까지(넘으면 413), 데이터셋의 파서가 읽는 형식인지를 내용으로 확인해요(CSV와 JSON 줄은 글, `.xlsx`는 통합 문서이고 아니면 415). 파일 이름은 올린 이름이 아니라 정의의 `connection.files`가 정해요. 같은 이름이 있으면 덮어쓰고 `replaced: true`로 말해요. 입력 폴더 없이 뜬 서버는 `server.feature_disabled`로 답해요. 올린 파일은 소스 탐색(`:introspect`)이 표본으로 보이고, 트라이얼과 실행이 읽어요.
- **해시 키 옮기기**: 한 KG에 작업은 하나만 돌고 열린 실행이 있으면 거절해요. 이미 설치의 키인 KG는 `result.already: true`로 끝나요. 취소는 작업을 돌리는 서버에서 조각 사이에 멈춰요. 명령줄 `praxium ingest rekey`는 같은 함수를 부르고 서버가 없을 때의 길이에요. 중간에 취소하거나 실패한 작업 뒤에는 KG의 `hash_key.needs_rekey`가 `true`이고, 작업을 다시 만들면 반쯤 쓴 적용을 이어서 나머지 행만 옮겨요. 옮기기가 도는 동안과 멈춘 채인 동안에는 그 KG에 새 실행을 시작하지 못해요(`409`, `params.reason`이 `rekey_running` 또는 `graph_apply_in_progress`이고 `fix`가 길을 말해요). 그러니 `needs_rekey`가 `true`이면 작업을 바로 다시 만들고 `succeeded`까지 따라가세요. 적용 중에 오류가 난 실행은 `applying`에 남지 않고 원인과 함께 `failed`로 끝나요. 지우기 요청을 승인할 때 그 KG에 끝나지 않은 실행이 있으면 `409`이니 실행을 취소하고 다시 승인하세요.
- **서버를 다시 띄우면**: 열린 차단기는 모두 닫혀요(차단기는 서버의 메모리에 있어요. 소스가 계속 실패하면 다섯 번 뒤에 다시 열려요. 서버가 여럿이면 서버마다 따로예요). 직접 멈춘 소스(`:pause`)는 저장되어 있어 멈춘 채이고, 도는 해시 키 옮기기는 `failed`(`server_stopped`)로 끝나요. 소스의 읽기(`GET /v1/sources/{id}`)는 지금 서버가 아는 상태만 말해요: `breaker_open_until`은 차단기가 지금 열려 있을 때만 시각이 있어요. 실행의 `meta.allowed_actions`는 지금 할 수 있는 동작(`rerun`, `pause`, `resume`, `reset-breaker`)을 서버가 받는 조건과 같은 검사로 말해요: 멈췄거나 차단기가 열린 소스의 `start`는 허용이 아니에요. 이미 멈춘 소스를 멈추거나 멈추지 않은 소스를 풀거나 닫힌 차단기를 닫으라고 하면 `409`예요.
- **그래프 저장소 다시 적재를 멈추기**: `POST /v1/kgs/{kg}/graph-store:cancel`(관리자, 운영자)이 도는 전체 복사를 멈춰요. 돌지 않으면 409이고, 멈춘 복사는 `falkordb_canceled`로 남아 다음 적재가 처음부터 해요.
