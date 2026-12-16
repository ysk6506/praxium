---
title: Kubernetes에 설치하기 — 인터넷이 없는 클러스터에 이미지, 매니페스트, 첫 관리자까지 (클로즈드 베타)
kind: guide
status: active
follows:
  - docs/design-docs/adr/0136-kubernetes-install-image-manifests-and-the-key-copy.md
  - docs/design-docs/adr/0137-release-files-with-the-container-images-of-the-linux-archives.md
covers:
  - Containerfile
  - scripts/build-image.sh
  - deploy/kubernetes/base/kustomization.yaml
  - deploy/kubernetes/base/statefulset.yaml
  - deploy/kubernetes/with-postgres/kustomization.yaml
  - deploy/kubernetes/with-postgres/postgres.yaml
  - deploy/kubernetes/bootstrap/pod.yaml
---
# Kubernetes에 설치하기

인터넷에 닿지 않는 Kubernetes 클러스터에 프락시움 서버 한 대를 설치하는 순서예요. 왜 이렇게 정했는지는 ADR-0136에 있어요. 아래의 이름, 주소, 비밀번호는 모두 지어낸 것이에요(`example.test`).

이 매니페스트는 아직 실제 클러스터에서 테스트하지 않았어요. 설치하면서 ADR-0136의 "클러스터에서 확인할 것"을 함께 봐 주세요. 해시 키는 서버 컨테이너에서 `ls -ln /run/praxium/key`가 `master.key`와 `hash.key`를 `65532 65532`, `-r--------`로 보이는지 함께 봐요(ADR-0248). 업그레이드하는 사람은 그 버전의 릴리스 노트에서 "업그레이드하는 사람이 할 일" 절을 먼저 읽어요(7절).

## 0. 무엇이 설치되나

| 구성 | 내용 |
|---|---|
| 서버 | StatefulSet 하나, 복제본 1. 데이터 폴더(정의와 암호화한 시크릿)는 PVC 하나예요. 서버가 TLS를 직접 종료해요(TLS termination) |
| PostgreSQL 18 | KG와 수집 기록, 사용자와 토큰이 있는 곳이에요. 클러스터 바깥의 것을 쓰거나(`base`), 같은 네임스페이스에 하나 띄워요(`with-postgres`) |
| 첫 관리자 파드 | 일회용이에요(`bootstrap`). 서버는 활성 관리자가 없으면 시작하지 않아서 이 파드가 먼저 한 명을 만들어요 |

**서버는 한 대만 지원해요(ADR-0212).** `replicas`를 늘리거나 같은 데이터베이스에 두 번째 서버를 띄우면 두 번째 서버는 "another server is running on this database"라는 이유를 로그에 남기고 시작하지 않아요. 업데이트 때 새 파드가 옛 파드가 끝나기 전에 뜨면 새 서버가 최대 60초 기다려요. 서버가 PostgreSQL에 쓰는 연결은 `-db-max-connections`(기본 40)를 넘지 않으니(시작 로그의 `db_connections_max`) 데이터베이스의 `max_connections`를 그보다 넉넉하게 두세요. 서버를 여러 대로 늘리는 일, 정의와 시크릿을 PostgreSQL에 두는 일, Helm 차트는 아직 없어요(오픈 베타). `with-postgres`의 PostgreSQL은 복제도 백업도 없는 한 대라서 잃으면 안 되는 데이터를 맡기지 마세요.

서버가 읽는 소스는 HTTP API와 PostgreSQL이에요. 파일 소스(CSV 등)는 서버가 읽지 않아요(6절). 서버의 읽기 전용 MCP 엔드포인트(`/mcp`)는 운영 모드에서 기본으로 꺼져 있고 이 매니페스트도 켜지 않았어요.

준비물은 아래와 같아요.

| 준비물 | 어디서 |
|---|---|
| 릴리스 파일: 이미지 파일 `praxium-image_<버전>_linux_<arch>.tar`, 압축 파일 `praxium_<버전>_linux_<arch>.tar.gz`(마스터 키와 해시 키를 만들 때 프로그램을 써요), `SHA256SUMS` | GitHub 릴리스, 또는 `scripts/release-build.sh`와 `scripts/release-images.sh`(릴리스 안내서) |
| `skopeo`(권해요)나 podman | 레지스트리가 있는 망에 |
| podman이나 docker | 이미지를 직접 지을 때만. 인터넷이 되는 쪽에 |
| 도구 이미지 | `sh`, `cp`, `chmod`가 있는 작은 이미지(BusyBox 같은 것). 마스터 키와 해시 키를 옮기는 init 컨테이너가 써요 |
| PostgreSQL 18 이미지 | `with-postgres`만. 공식 이미지를 받아 옮겨 둬요 |
| `kubectl`(`-k`를 지원하는 버전), `openssl`, 클러스터의 레지스트리 | |

## 1. 이미지 받고 옮기기

이미지는 `scratch` 위에 프로그램과 라이선스 파일만 담아요. 셸과 CA 인증서와 시간대 파일이 없어서, 비공개 CA는 파일로 마운트하고 `SSL_CERT_FILE`로 알려요(3절).

**릴리스에서 받아요(먼저 권해요).** GitHub 릴리스에 이미지 파일 `praxium-image_<버전>_linux_amd64.tar`과 `praxium-image_<버전>_linux_arm64.tar`이 있어요(OCI 아카이브, ADR-0137). 클러스터 노드의 CPU에 맞는 것을 `SHA256SUMS`와 같은 폴더에 받아 확인해요.

```
sha256sum -c --ignore-missing SHA256SUMS
```

릴리스 작업은 amd64 이미지를 한 번 돌려 `praxium version`이 아카이브와 같은 버전을 내는지 보고 올려요. arm64 이미지는 러너에서 돌릴 수 없어서 만들기만 하고 돌려 보지 않아요. 이미지 파일이 없는 옛 릴리스는 아래 "직접 만들어요"로 해요.

**직접 만들어요.** 같은 릴리스의 리눅스 압축 파일로 podman이나 docker가 있는 기계에서 이미지 파일을 만들어요.

```
scripts/build-image.sh --archive praxium_0.1.0-beta.2_linux_amd64.tar.gz
```

`SHA256SUMS`가 같은 폴더에 있으면 맞는지 확인하고, 아카이브에 프로그램과 라이선스 파일 셋 말고 다른 것이 있으면 거절해요. 빌드는 네트워크 없이(`--network none`) 해요. 결과는 `praxium-image_0.1.0-beta.2_linux_amd64.tar` 한 파일이에요(podman이면 OCI 아카이브, docker이면 docker 아카이브). podman도 docker도 쓸 수 없는 기계에서는 그렇게 말하고 끝나요. 도구가 있는 기계에서 하세요.

**옮겨요.** 그 파일과 도구 이미지, PostgreSQL 이미지를 인터넷이 없는 망으로 옮기고 레지스트리에 올려요(`registry.example.test`는 지어낸 이름이에요).

```
skopeo copy oci-archive:praxium-image_0.1.0-beta.2_linux_amd64.tar docker://registry.example.test/praxium:0.1.0-beta.2
skopeo copy oci-archive:tools.tar docker://registry.example.test/tools:1
skopeo copy oci-archive:postgres.tar docker://registry.example.test/postgres:18
```

docker로 만든 이미지 파일은 `oci-archive:` 대신 `docker-archive:`로 읽어요. `skopeo`가 없으면 `podman load -i`, `podman tag`, `podman push`로 해요. 도구 이미지와 PostgreSQL 이미지를 파일로 만드는 일은 인터넷이 되는 기계에서 `skopeo copy docker://<이미지> oci-archive:<파일>`로 해요.

올린 이름과 태그를 `deploy/kubernetes/base/kustomization.yaml`의 `images`에 적어요. `with-postgres`를 쓰면 그 폴더의 `kustomization.yaml`에도, 4절의 `deploy/kubernetes/bootstrap/kustomization.yaml`에도 같게 적어요. 폴더마다 `images`가 따로 있어서, 하나라도 `0.0.0`으로 남으면 그 파드는 `ImagePullBackOff`예요. 레지스트리가 로그인을 요구하면 서비스 계정 `praxium`과 `praxium-postgres`에 `imagePullSecrets`를 더하는 패치를 직접 만들어요.

## 2. 비밀 파일 만들기

`secretGenerator`는 `secrets/` 폴더의 파일을 읽어요. 이 폴더는 `.gitignore`가 막아서 커밋되지 않아요. 파일은 직접 만들고, 끝나면 안전한 곳에 보관하거나 지워요.

**마스터 키.** 시크릿(소스의 비밀번호와 토큰)을 암호화하는 키예요. 릴리스 파일에서 푼 프로그램으로 만들어요.

```
mkdir -p deploy/kubernetes/base/secrets
praxium secret keygen -secrets-key-file deploy/kubernetes/base/secrets/master.key
```

**잃으면 시크릿을 열 수 없어요.** 클러스터 밖에 따로 백업해 두세요.

**해시 키.** KG의 기밀 값을 해시할 때 쓰는 설치마다 하나인 키예요(ADR-0244). 서버가 새 KG의 첫 수집을 하려면 이 파일이 있어야 해요. 이미지에는 사용자 설정 폴더가 없고 파드가 다시 뜨면 지워지는 곳에 키를 만들면 다음 실행이 해시를 확인할 수 없어서, 서버는 키를 스스로 만들지 않고 아래 Secret에서 읽어요. 이 파일도 프로그램으로 만들어요. 출력에는 파일 경로와 키 id만 나오고 키는 나오지 않아요.

```
praxium secret keygen -hash-key-file deploy/kubernetes/base/secrets/hash.key
```

- **한 번만 만들고 바꾸지 않아요.** 다른 키로 바꾸면 기밀 값이 든 모든 행의 해시가 달라져서 이미 이 키로 옮긴(2판) KG는 읽어 들일 수 없어요(ADR-0244). 파일이 이미 있으면 `keygen`이 거절해요.
- **마스터 키와 같은 곳에 따로 백업해요.** 잃으면 2판 KG를 읽어 들일 수 없어요. 마스터 키와 다른 파일이고 서로 대신 쓸 수 없어요.
- 서버(`api serve`)와 `praxium ingest rekey`가 같은 파일을 읽어요(6절, 7절). 서버 컨테이너에는 마스터 키처럼 0400 복사본만 마운트해요(`/run/praxium/key/hash.key`, 인자 `-hash-key-file`).

**CA와 인증서.** 서버는 다른 기계의 데이터베이스에 인증서를 확인하는 접속(`sslmode=verify-full`이나 `verify-ca`)만 해요. 아니면 시작하지 않아요(ADR-0064). 이미 CA가 있으면 그것으로 아래 두 인증서를 받아도 돼요. 없으면 만들어요(bash에서). 아래의 이름은 `with-postgres`의 서비스 이름이에요.

```
mkdir -p deploy/kubernetes/with-postgres/secrets
cd deploy/kubernetes/with-postgres/secrets
openssl req -x509 -newkey rsa:3072 -nodes -keyout ca.key -out ca.crt -days 365 -subj "/CN=praxium-example-ca"
# PostgreSQL의 인증서
openssl req -newkey rsa:3072 -nodes -keyout server.key -out server.csr -subj "/CN=praxium-postgres.praxium.svc"
openssl x509 -req -in server.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 365 -out server.crt \
  -extfile <(printf 'subjectAltName=DNS:praxium-postgres.praxium.svc\n')
# 서버(HTTPS)의 인증서. 클라이언트가 쓰는 이름을 모두 적어요
openssl req -newkey rsa:3072 -nodes -keyout ../../base/secrets/tls.key -out tls.csr -subj "/CN=praxium.praxium.svc"
openssl x509 -req -in tls.csr -CA ca.crt -CAkey ca.key -CAcreateserial -days 365 -out ../../base/secrets/tls.crt \
  -extfile <(printf 'subjectAltName=DNS:praxium.praxium.svc,DNS:localhost,DNS:praxium.example.test\n')
cd ../../../..   # 리포지토리 루트로 돌아와요
```

**비밀번호와 접속 문자열(DSN).** 비밀번호는 줄바꿈 없이 파일에 넣고, 같은 값을 DSN에 적어요. 영문자와 숫자만 있으면 따옴표가 필요 없어요.

```
K=deploy/kubernetes
PW="$(openssl rand -hex 24)"
printf '%s' "$(openssl rand -hex 24)" > $K/with-postgres/secrets/postgres-superuser-password
printf '%s' "$PW" > $K/with-postgres/secrets/postgres-praxium-password
printf 'host=praxium-postgres.praxium.svc port=5432 dbname=praxium user=praxium password=%s sslmode=verify-full sslrootcert=/etc/praxium/ca/ca.crt' "$PW" > $K/base/secrets/dsn
```

`sslrootcert`의 경로는 서버 컨테이너 안의 것이에요(`praxium-ca`가 거기에 놓여요). 클러스터 바깥의 PostgreSQL을 쓰면(`base`만) `host`를 그 주소로 바꾸고 그 서버의 CA를 `praxium-ca`에 넣어요(3절).

## 3. 설치하기

**함께 설치하는 PostgreSQL(`with-postgres`)을 쓸 때**

```
kubectl apply -k deploy/kubernetes/with-postgres
kubectl -n praxium rollout status statefulset/praxium-postgres
```

PostgreSQL이 처음 뜰 때 역할 `praxium`(`CREATEROLE`을 가진 슈퍼유저가 아닌 역할, 아래 "문제 해결"의 표)과 데이터베이스 `praxium`을 만들어요. 서버는 첫 관리자가 생길 때까지 시작을 거절하고 다시 시작을 되풀이해요. 정상이에요.

**클러스터 바깥의 PostgreSQL을 쓸 때**

```
kubectl apply -f deploy/kubernetes/base/namespace.yaml
kubectl -n praxium create configmap praxium-ca --from-file=ca.crt=./ca.crt
kubectl apply -k deploy/kubernetes/base
```

`praxium-ca`는 PostgreSQL의 CA와, HTTPS로 읽는 소스의 CA를 한 파일에 이어 붙인 것이에요. 서버는 이 파일만 믿어요. 바깥 PostgreSQL은 18 이상이어야 하고, DSN의 역할은 그 데이터베이스의 소유자이면서 `CREATEROLE`을 가져야 해요(슈퍼유저는 필요 없어요, ADR-0113). 아래 "문제 해결"의 표를 봐요.

## 4. 첫 관리자

일회용 파드가 서버와 같은 DSN으로 관리자 한 명(`root`)을 만들고 토큰을 한 번만 보여 줘요.

```
kubectl apply -k deploy/kubernetes/bootstrap
kubectl -n praxium wait --for=jsonpath='{.status.phase}'=Succeeded pod/praxium-bootstrap --timeout=120s
kubectl -n praxium logs praxium-bootstrap | grep '^pxm_'
kubectl delete -k deploy/kubernetes/bootstrap
```

`root`는 관리자 역할만 가져서 소스를 실행하지 못해요(실행은 `operator` 역할만 해요). 실행하는 사용자는 5절에서 만들어요. 토큰은 파드의 로그에 있는 동안 읽을 수 있으니 바로 옮기고 파드를 지워요. 관리자가 이미 있으면 파드가 거절해요. 토큰을 잃었으면 `pod.yaml`의 `bootstrap`을 `issue-token`으로, `-name=root`를 `-owner=root`로 바꿔서 다시 돌려요(운영 안내서 4절).

서버가 다시 시작되면 `kubectl -n praxium get pods`에서 `praxium-0`이 `Running`, `1/1`이 돼요(처음 시작은 저장소를 만들어서 몇 분 걸려요).

## 5. 사용자와 웹 화면

클러스터 안에서만 접근할 수 있는 서비스(ClusterIP)예요. 밖에서는 포트 포워드로 봐요.

```
kubectl -n praxium port-forward svc/praxium 8443:443
export SSL_CERT_FILE=deploy/kubernetes/with-postgres/secrets/ca.crt PRAXIUM_ENDPOINT=https://localhost:8443 PRAXIUM_TOKEN=<4절의 토큰>   # 리눅스. 다른 운영체제는 CA를 시스템에 등록해요
praxium whoami
praxium admin user create ada --role viewer --display-name "Ada Example"
praxium admin user create ops --role operator --display-name "Ops Example"
praxium admin token create --owner ops --role operator --expires-in-days 30 --description "run sources"
```

`SSL_CERT_FILE`은 2절에서 만든 CA 파일이에요(자기 CA를 쓰면 그 파일). 마지막 명령이 `operator` 토큰을 한 번만 보여 주니 6절의 실행 시작에 쓰도록 옮겨 두세요. 주기 실행(CronJob)에는 사람 대신 서비스 계정(`praxium admin account create`)의 `operator` 토큰을 써요(운영 안내서 3절).

웹 화면은 `https://localhost:8443/`이에요(프로그램에 들어 있어요). 처음에는 "접속 설정"에 접근 토큰을 붙여 넣어요. 사용자와 토큰은 운영 안내서 3절과 같아요. 밖에서 계속 쓰려면 ingress나 게이트웨이를 앞에 둬요. 서버가 TLS를 직접 종료하므로 TLS를 그대로 통과시키거나(TLS 패스스루) HTTPS로 다시 암호화해서 넘겨야 해요. 서버의 `-behind-proxy`는 켜지 않았어요.

## 6. 정의와 시크릿 넣기, 실행 시작

서버의 데이터 폴더(`/var/lib/praxium`)에는 소스와 매핑의 정의, 조직 속성의 정의, 암호화한 시크릿이 있어요. 이 버전에서 서버가 읽는 소스는 HTTP API와 PostgreSQL이에요([소스와 어댑터](../design-docs/sources-and-adapters.md)). 파일 소스(`adapter: file`)는 서버가 읽지 않으니 `praxium ingest run`으로 읽어요.

`kubectl cp`는 안 돼요(이미지에 `tar`가 없어요). 정의 파일은 ConfigMap으로 올리면 서버 파드의 `/etc/praxium/import`에 보여요(1 MiB까지).

```
kubectl -n praxium create configmap praxium-import --from-file=cmdb-source.json --from-file=cmdb-mapping.json
```

파일이 파드에 나타나는 데 1분쯤 걸려요. 정의는 서버가 도는 동안 넣어도 돼요(운영 안내서 7절).

```
kubectl -n praxium exec praxium-0 -- praxium ingest import -data-dir /var/lib/praxium \
  -source /etc/praxium/import/cmdb-source.json -mapping /etc/praxium/import/cmdb-mapping.json -message "CMDB 소스 추가"
kubectl -n praxium exec -i praxium-0 -- praxium secret put db_main -kind password -data-dir /var/lib/praxium \
  -secrets-key-file /run/praxium/key/master.key -scope src_db -host db.example.test:5432 < ./db-credentials.txt
```

`/run/praxium/key/master.key`는 서버가 읽는 키의 복사본이고(ADR-0136), 클러스터의 Secret에 넣은 키와 같은 키예요. `secret list`와 `delete`는 키 플래그를 받지 않아요. 새로 넣거나 바꾼 정의와 시크릿은 서버를 다시 시작하지 않아도 다음 실행에 쓰여요.

**해시 키로 옮기기(`rekey`).** 해시 키를 도입하기 전의 버전(베타 3 이하)에서 올린 KG는 값이 바뀌지 않도록 옛 고정 키(1판)를 계속 써요. 서버가 시작할 때 이런 KG를 로그에 알리고 `GET /v1/server-info`의 `ingest_hash_key.legacy_kgs`에 보여 줘요. 옮기는 명령은 서버 파드에서 서버와 같은 키 파일로 해요. 먼저 그 KG에 붙은 소스의 실행과 예약 실행을 멈춰요.

```
kubectl -n praxium exec praxium-0 -- praxium ingest rekey -store-dsn-file /etc/praxium/db/dsn -kg main \
  -hash-key-file /run/praxium/key/hash.key
```

순서와 뜻은 [정의의 이력과 프로그램 업그레이드·다운그레이드](definitions-and-upgrades.md) 4.2의 6번이에요. 새로 만든 KG는 처음부터 이 키를 써서 옮길 일이 없어요.

**조직 속성과 정의의 변경.** 조직 속성(`praxium model apply`로 넣은 것)도 소스와 매핑처럼 데이터 폴더에 두고 수집에 써요. 속성 파일(`org-model.json`)도 `--from-file=org-model.json`을 더해 ConfigMap `praxium-import`로 올려요. 정의를 바꾸면 서버를 다시 시작하지 않아도 10초(`-definitions-poll`) 안에 반영해요. 이미 돌고 있는 실행은 시작할 때의 정의 세트로 끝까지 돌아요.

```
kubectl -n praxium exec praxium-0 -- praxium model apply -data-dir /var/lib/praxium \
  -file /etc/praxium/import/org-model.json -m "유지보수 계약 번호 추가"
praxium definitions status   # 5절의 포트 포워드와 토큰으로, 내 컴퓨터에서
```

`definitions status`는 서버가 쓰고 있는 정의 세트와 KG가 쓰는 정의 세트를 보여 줘요. 이전 정의 세트로 되돌리는 방법은 [정의의 이력과 프로그램 업그레이드·다운그레이드](definitions-and-upgrades.md)에 있어요.

**실행 시작.** 소스를 읽어 KG에 반영하는 일은 `operator` 토큰으로 REST를 불러서 해요. 5절의 포트 포워드가 열려 있고, 5절에서 받은 `operator` 토큰을 `OPERATOR_TOKEN`에 넣었다고 가정해요. 새 소스의 첫 실행은 `accept`에 `first_apply`를 줘야 하고, 주지 않으면 안전장치가 멈춰서 실행이 `canceled`(`end.code`는 `ingest_guard_stop`)로 끝나요.

```
curl -sS --cacert deploy/kubernetes/with-postgres/secrets/ca.crt -X POST https://localhost:8443/v1/sync-runs \
  -H "Authorization: Bearer $OPERATOR_TOKEN" -H "Content-Type: application/json" \
  -H "Idempotency-Key: src_db-first-run-0001" \
  -d '{"kg":"main","source_id":"src_db","accept":["first_apply"]}'
```

시작은 202이고 `Location`의 주소(`/v1/sync-runs/<번호>`)를 `GET`으로 읽어 `stage`가 `succeeded`, `failed`, `canceled` 중 하나가 될 때까지 봐요. 같은 소스에 끝나지 않은 실행이 있으면 409 `conflict.ingest_run_open`이에요. 안전장치가 멈춘 이유는 실행 응답의 `guard`에 있고, 업그레이드한 뒤의 첫 실행은 `computation_rules_changed`로 멈출 수 있어요(7절). 웹 화면의 "수집 실행"에서도 같은 일을 할 수 있어요. 화면은 기능을 확인하는 수준의 임시 화면이에요. 모든 경로와 응답은 운영 안내서 7절에 있어요.

**주기 실행.** 서버가 직접 돌리게 하려면 소스의 정의에 `schedule`을 적어요(운영 안내서 7절). 바깥의 CronJob이 같은 REST를 부르는 길도 있어요(둘을 한 소스에 함께 쓰지 않아요). 예는 운영 안내서 7절에 있고, 이 설치에서는 세 가지를 바꿔요. 주소는 `https://praxium.praxium.svc`(2절의 인증서가 이 이름을 가져요)이고, `praxium-ca` ConfigMap의 `ca.crt`를 마운트해 `--cacert`로 주고, 파드는 네임스페이스의 `restricted` 표준을 지켜요(9절과 같은 보안 설정). 토큰은 Secret에 두고, `accept`는 주지 않아요.

**질의 켜기(선택).** REST로 질의를 받으려면 서버에 `-queries`를 줘야 하고(기본은 꺼져 있어요. 켜지 않으면 질의의 경로가 503 `server.feature_disabled`로 답해요), 그 전에 데이터베이스에서 위험한 카탈로그 함수를 회수해 둬야 해요. 이 설치의 서버 계정 `praxium`은 슈퍼유저가 아니라서 서버가 직접 회수할 수 없어요(`-queries-harden`을 쓰지 않아요). 회수는 슈퍼유저로 한 번만 하고, 서버 계정이 쓰는 함수의 권한은 그대로 남겨요. 서버 파드가 SQL을 만들고 PostgreSQL 파드의 `psql`이 실행해요.

```
kubectl -n praxium exec praxium-0 -- praxium api harden -print -grantee praxium \
  | kubectl -n praxium exec -i praxium-postgres-0 -- psql -U postgres -d praxium -v ON_ERROR_STOP=1
```

여러 번 해도 같아요. 그다음 `deploy/kubernetes/base/statefulset.yaml`의 `args`에서 `# - -queries` 줄의 `#`를 지우고 `kubectl apply -k`를 다시 해요. 서버가 시작하면서 회수가 되어 있는지 확인하고, 안 되어 있으면 뜨지 않고 이유를 로그에 남겨요. 질의의 규칙은 [서버 운영하기](operate-the-server.md) 9절이에요.

## 7. 업그레이드와 설정 변경

- 새 버전은 1절처럼 새 이미지를 레지스트리에 올리고, `images`의 `newTag`를 바꾸고 `kubectl apply -k`를 다시 해요. StatefulSet은 옛 파드를 멈춘 뒤에 새 파드를 띄워요(둘이 겹치지 않아요). 그동안 서버는 응답하지 않아요.
- **베타 3 이하에서 올리는 사람은 `kubectl apply -k`를 하기 전에 해시 키 Secret의 파일을 만들어요.** 이 버전의 매니페스트는 서버에 `-hash-key-file`을 주고 Secret `praxium-hash-key`를 읽어서, `secrets/hash.key`가 없으면 `kubectl apply -k`가 실패해요. 2절의 `praxium secret keygen -hash-key-file deploy/kubernetes/base/secrets/hash.key` 한 줄이면 돼요(출력에 키는 나오지 않아요). 이미 데이터가 든 KG는 올려도 해시가 바뀌지 않으니 다른 일은 없고, KG를 새 키로 옮기는 일은 올린 뒤에 6절의 `rekey`로 해요. `with-postgres`를 쓰면 `base`의 `secrets/` 폴더가 같은 파일을 읽어요.
- 새 버전은 시작할 때 저장소를 새 버전에 맞게 업그레이드해요. 그러니 업그레이드하기 전에 PostgreSQL을 백업해 둬요. 업그레이드한 뒤에는 이전 버전이 데이터베이스를 열지 못할 수 있어요.
- 업그레이드의 순서, 확인(`GET /v1/server-info`), 되돌리기는 [정의의 이력과 프로그램 업그레이드·다운그레이드](definitions-and-upgrades.md) 4절 한 곳에 모았어요. 이전 버전으로 다운그레이드할 수 있는지는 새 버전의 `praxium version --compat`이 판정하고, 릴리스 노트에도 이전 버전에 대한 줄이 있어요.
- **이 버전부터 서버 컨테이너에 쓸 수 있는 임시 폴더가 필요해요.** 루트 파일 시스템은 읽기 전용(`readOnlyRootFilesystem`)으로 두고, 매니페스트는 `/tmp`에 `emptyDir`(크기 상한 1Gi)을 마운트해요. 소스 수집을 켠 서버는 시작할 때 이 폴더에 쓸 수 있는지 보고, 못 쓰면 이유를 알리고 시작하지 않아요. 파생(join refinement)이 있는 실행은 이 폴더에 정렬용 파일을 만들어요. 자기 매니페스트를 쓰는 사람은 서버 컨테이너에 `volumeMounts: [{name: tmp, mountPath: /tmp}]`와 `volumes: [{name: tmp, emptyDir: {sizeLimit: 1Gi}}]`를 더해요(ADR-0238).
- 소스 사이에서 값을 선택하는 계산 규칙의 번호가 바뀐 버전으로 업그레이드하면, 소스마다 첫 실행이 KG 전체를 다시 계산해요. 서버에서는 이 실행이 안전장치 `computation_rules_changed`로 멈춰요. 확인하고 `accept`에 그 이유를 주어 다시 시작해요. 버전마다 해야 하는 일은 릴리스 노트의 "업그레이드하는 사람이 할 일" 절에 있어요.
- 인증서, DSN, 마스터 키와 해시 키 Secret이나 CA ConfigMap `praxium-ca`를 바꿨으면 `kubectl apply -k`(또는 ConfigMap을 다시 만든 것) 뒤에 `kubectl -n praxium rollout restart statefulset/praxium`이에요. 서버는 시작할 때 읽어요.
- 지울 때 `kubectl delete -k`는 데이터 폴더의 PVC를 지우지 않아요(StatefulSet의 규칙). 정의와 시크릿이 거기에 있어요.
- 백업은 넷이에요: PostgreSQL, 데이터 폴더(PVC), 마스터 키, 해시 키. 두 키는 데이터 폴더와 PostgreSQL의 백업과 따로 둬요. 해시는 PostgreSQL에 있으니, 키가 같은 곳에 있으면 키가 해시를 지키지 못해요.
- 서버는 자기가 맡은 소스 실행을 파드 이름(`-instance-name=$(POD_NAME)`, `praxium-0`)으로 표시해요. 다시 뜬 파드는 같은 이름이라 멈출 때 하던 실행을 곧바로 이어받아요(ADR-0134). 멈출 때는 요청에 15초, 실행에 15초까지 기다려서 `terminationGracePeriodSeconds`를 45초로 뒀어요.

## 8. 문제 해결

| 증상 | 원인과 할 일 |
|---|---|
| 서버가 "there is no administrator in this store"로 시작을 거절한다 | 4절의 첫 관리자 파드를 아직 안 돌렸어요 |
| 키 파일이 "is readable by other users (mode 0440)"로 거절된다 | `kubectl -n praxium logs praxium-0 -c stage-master-key`를 봐요. 도구 이미지에 `sh`, `cp`, `chmod`가 있어야 해요. 키 Secret을 서버 컨테이너에 직접 마운트하지 마세요. `fsGroup`이 파일에 그룹 읽기 권한을 더해서(0440) 거절돼요. 검사를 풀지 말고 init 컨테이너를 쓰세요 |
| 새 KG의 첫 수집이 `secret_hash_key_missing`으로 멈춘다. 또는 서버 로그에 해시 키 파일이 "is not there"라고 나온다 | 서버에 해시 키 파일이 없어요. 매니페스트가 `-hash-key-file=/run/praxium/key/hash.key`를 주는지, Secret `praxium-hash-key`가 있는지, 파드의 init 컨테이너 `stage-hash-key`가 끝났는지(`kubectl -n praxium logs praxium-0 -c stage-hash-key`) 봐요. 2판 KG가 있는데 파일이 없을 때 새 키를 만들면 모든 기밀 값의 해시가 달라지므로 서버는 새로 만들지 않아요. 처음 만든 파일을 Secret에 다시 넣어요 |
| `/var/lib/praxium`에 쓸 수 없다(`permission denied`) | 스토리지가 `fsGroup`을 지원하는지 `kubectl -n praxium exec praxium-0 -- ls -ln /var/lib/praxium`로 봐요(그룹이 65532여야 해요). 지원하지 않는 스토리지 클래스(일부 NFS 등)는 바꿔요. 루트로 `chown`하는 init 컨테이너는 `restricted` 표준에 어긋나서 쓰지 않아요 |
| PostgreSQL 접속이 `x509: certificate signed by unknown authority`나 이름 불일치로 실패한다 | `praxium-ca`에 그 CA가 있는지, 인증서의 `subjectAltName`이 DSN의 `host`와 같은지 봐요. DSN에 `sslmode=verify-full`이 없으면 서버가 시작하지 않아요 |
| KG를 만들 때 PostgreSQL이 `permission denied to create role`로 거절한다 | 서버의 역할에 `CREATEROLE`이 없어요. KG마다 민감도 등급의 역할을 만들기 때문에 필요해요(ADR-0113). `select rolcreaterole, rolsuper from pg_roles where rolname = 'praxium'`로 보고, 없으면 PostgreSQL의 관리자가 `ALTER ROLE praxium CREATEROLE`을 해요. 슈퍼유저는 주지 않아요. `with-postgres`는 처음 뜰 때 한 번만 역할을 만들어요(데이터가 있는 PVC에서는 안 돌아요). 그때는 `kubectl -n praxium exec praxium-postgres-0 -- psql -U postgres -c 'ALTER ROLE praxium CREATEROLE'`이에요 |
| 바깥 PostgreSQL이 18보다 낮다 | 서버가 이유를 알리고 시작하지 않아요. `max_locks_per_transaction`은 128을 권해요(`with-postgres`는 그렇게 띄워요) |
| 소스가 평문 HTTP나 `sslmode=disable`이라 거절된다 | 암호화 없는 연결은 루프백과 `-source-plaintext-ranges`의 주소에만 가요. 소스의 대역을 서버 인자에 더하는 패치를 만들어요(아래). 클러스터 안의 주소 대역만 적고, 가능하면 소스를 TLS로 바꿔요 |
| 서버가 "cannot write in its temporary directory"로 시작을 거절한다 | 서버 컨테이너에 쓸 수 있는 `/tmp`가 없어요. 7절의 `emptyDir` 마운트를 더해요. `readOnlyRootFilesystem`을 끄지 마세요 |
| `ImagePullBackOff` | `images`의 이름과 태그가 레지스트리에 있는지, 레지스트리가 로그인을 요구하는지(1절) 봐요 |
| 정의 파일이 `/etc/praxium/import`에 없다 | ConfigMap을 만든 뒤 1분쯤 걸려요. 1 MiB가 넘으면 안 올라가요 |
| 파드가 `restricted` 표준 때문에 거절된다 | 설정을 푸는 대신 어느 항목이 어긋나는지를 `kubectl describe`로 보고 알려 주세요. 네임스페이스의 라벨을 낮추지 마세요 |

평문 소스 대역 패치(`kustomization.yaml`에 더하고, `192.0.2.0/24`는 지어낸 대역이에요).

```
patches:
  - target: {kind: StatefulSet, name: praxium}
    patch: |-
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: -source-plaintext-ranges=192.0.2.0/24
```

## 9. 보안 설정과 시작값

모든 컨테이너(init 포함)에 아래 설정을 적용했어요. 하나라도 빼면 테스트가 실패해요(REQ-731).

| 설정 | 값 |
|---|---|
| 사용자 | 숫자 65532(서버), 999(PostgreSQL). `runAsNonRoot` |
| 파일 시스템 | `readOnlyRootFilesystem`. 쓰는 곳은 마운트한 볼륨뿐이에요(데이터 폴더, 메모리 볼륨) |
| 권한 | `allowPrivilegeEscalation: false`, capability 모두 버림, `seccompProfile: RuntimeDefault` |
| 서비스 계정 | 토큰을 붙이지 않아요(`automountServiceAccountToken: false`). 서버는 Kubernetes API를 부르지 않아요 |
| 네임스페이스 | `pod-security.kubernetes.io/enforce: restricted` |
| 접근 | Service는 ClusterIP. Secret 볼륨 파일은 0440 이하 |

자원은 시작값이에요(측정하지 않았어요). 서버는 요청 500m과 1Gi, 한도 2 CPU와 2Gi예요. 한도보다 조금 낮은 1800MiB(한도 2Gi의 약 88%)를 `GOMEMLIMIT`로 줘요. 그러면 메모리가 한도에 닿기 전에 가비지 컬렉터가 더 자주 돌아요. PostgreSQL은 같은 값에 `shared_buffers` 512MB예요. 데이터 폴더 PVC는 2Gi, PostgreSQL의 PVC는 10Gi예요. 클로즈드 베타에서 사용량을 보고 바꿔요.

서버가 바깥(소스)으로 나가는 주소는 서버의 egress 규칙이 막아요(운영 안내서 7절). NetworkPolicy는 그 위에 더하는 선택 사항이에요. CNI가 지원해야 하고, 아래는 서버 파드의 나가는 트래픽(egress)을 DNS, PostgreSQL, 소스 대역으로 좁히는 예예요(`192.0.2.0/24`는 지어낸 대역이에요).

```
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata: {name: praxium-egress, namespace: praxium}
spec:
  podSelector: {matchLabels: {app.kubernetes.io/name: praxium, app.kubernetes.io/component: server}}
  policyTypes: [Egress]
  egress:
    - to: [{namespaceSelector: {matchLabels: {kubernetes.io/metadata.name: kube-system}}}]
      ports: [{port: 53, protocol: UDP}, {port: 53, protocol: TCP}]
    - to: [{podSelector: {matchLabels: {app.kubernetes.io/name: praxium-postgres}}}]
      ports: [{port: 5432}]
    - to: [{ipBlock: {cidr: 192.0.2.0/24}}]
```
