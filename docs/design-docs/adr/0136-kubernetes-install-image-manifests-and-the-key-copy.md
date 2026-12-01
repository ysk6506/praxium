---
title: ADR-0136 인터넷이 없는 Kubernetes 설치 — scratch 이미지, 서버 한 대와 PVC, 마스터 키의 메모리 복사, 첫 관리자 파드, 함께 든 PostgreSQL의 TLS
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/kmfmanifest_test.go
  - backend/cmd/praxium/kmfsecurity_test.go
  - backend/cmd/praxium/kmfpostgres_test.go
  - backend/cmd/praxium/kmfscript_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-operations.md
updates_docs:
  - docs/guides/install-on-kubernetes.md
  - docs/guides/operate-the-server.md
  - docs/guides/release.md
  - docs/product-specs/requirements-operations.md
decision_hash: ea85dc76a5ed8239
amended_by:
  - adr: "0137"
    what: 하지 않은 일 첫 항목인 릴리스의 이미지 단계
---
# ADR-0136 인터넷이 없는 Kubernetes 설치

## 맥락

클로즈드 베타는 인터넷에 닿지 않는 Kubernetes 클러스터에서 한다. 서버는 한 대이고, 정의와 암호화한 시크릿은 데이터 폴더(PVC)의 파일 저장소에, KG와 수집 기록은 PostgreSQL 18에 있다([ADR-0133](0133-server-reads-definitions-and-secrets-and-assembles-source-readers.md)이 서버가 그 폴더를 읽기만 하게 했다). 이미지, 매니페스트, 설치 안내서는 없었다. 설계 전에 확인한 사실이 구성을 정한다.

1. 서버는 마스터 키 파일을 **소유자만 읽을 수 있을 때**(`mode & 0077 == 0`) 받는다. 소유자가 누구인지는 보지 않는다([ADR-0132](0132-import-of-definitions-key-generation-and-a-named-key-link.md)).
2. Secret 볼륨의 파일은 root 소유로 만들어진다. `fsGroup`이 있으면 kubelet이 파일의 그룹을 `fsGroup`으로 바꾸고 모드에 `0440`을 더한다(Secret 볼륨은 읽기 전용이라서). 그래서 `defaultMode: 0400`이어도 `fsGroup`을 주면 파일은 `0440`이 되어 서버가 거절한다. `fsGroup` 없이는 파일이 root의 `0400`이라 비루트 사용자가 읽지 못한다.
3. 데이터 폴더의 PVC에 비루트 서버가 쓰려면 보통 `fsGroup`이 필요하다.
4. 운영 모드의 서버는 활성 관리자가 없으면 시작하지 않는다. 시작하지 않는 파드에는 `kubectl exec`를 할 수 없다.
5. 다른 파드의 데이터베이스에는 인증서를 확인하는 접속(`sslmode=verify-full`이나 `verify-ca`)만 받는다([ADR-0064](0064-security-basics-report-channel-pinned-actions-and-database-tls.md)).
6. 프로그램은 `CGO_ENABLED=0`으로 짓는 정적 실행 파일이고 웹 화면을 안에 담는다([ADR-0035](0035-web-ui-in-apps-web-embedded-in-the-program.md)). 인터넷이 없으니 이미지는 네트워크 없이 만들어져야 한다.

## 결정

1. **이미지는 `scratch` 위에 프로그램과 라이선스 파일만 `COPY`한다.** `Containerfile`은 저장소 뿌리에 있고 `RUN`과 `ADD`가 없다. 숫자 사용자 65532로 돈다. 셸, CA 인증서, 시간대 파일, 사용자 데이터베이스가 이미지에 없다. 비공개 CA는 파일로 마운트하고 `SSL_CERT_FILE`로 알린다. `scripts/build-image.sh`는 릴리스 아카이브(`praxium_<버전>_linux_<arch>.tar.gz`)를 받아 `SHA256SUMS`와 대조하고, 프로그램과 라이선스 파일 셋만 보통 파일로 든 아카이브만 받아 `--network none`으로 짓고 파일 하나(podman은 OCI 아카이브)로 저장한다. 폐쇄망으로 옮겨 레지스트리에 올리는 순서는 안내서에 있다.
2. **서버는 한 대, 데이터 폴더는 PVC 하나.** StatefulSet(`replicas: 1`, 업데이트 때 옛 파드가 멈춘 뒤 새 파드가 뜬다), `volumeClaimTemplates`의 ReadWriteOnce 볼륨, `fsGroup: 65532`와 `OnRootMismatch`, ClusterIP Service, 서비스 계정 토큰 없음. 서버가 TLS를 직접 끝낸다(`-tls-cert`, `-tls-key`, `-behind-proxy` 없음). 설정은 모두 인자이고 시작·생존·준비 프로브는 계약의 `/v1/health/started`, `/live`, `/ready`다.
3. **마스터 키는 init 컨테이너가 메모리 볼륨에 서버 사용자 소유 `0400`으로 복사한다.** 서버 컨테이너는 키 Secret 볼륨을 마운트하지 않고 그 복사본(`emptyDir`, `medium: Memory`, 1Mi)만 읽기 전용으로 마운트한다. 복사는 `sh -ec "umask 077 && cp … && chmod 0400 …"`이고 init 컨테이너도 65532로 돈다(Secret 파일은 `fsGroup`의 그룹 읽기로 읽는다). 복사하려면 `sh`, `cp`, `chmod`가 필요한데 프락시움 이미지에는 없으므로 **도구 이미지**(BusyBox 같은 것)를 설치하는 사람이 레지스트리에 올린다. 서버의 키 검사는 그대로다.
4. **보안 설정**은 모든 컨테이너(init 포함)에 건다. `runAsNonRoot`와 0이 아닌 `runAsUser`, `readOnlyRootFilesystem`, `allowPrivilegeEscalation: false`, capability 모두 버림, `seccompProfile: RuntimeDefault`, CPU와 메모리의 요청과 한도. 파드에는 서비스 계정 토큰과 서비스 환경 변수가 없고 `hostPath`, `hostNetwork`, `hostPort`, 특권이 없다. Secret 볼륨은 `0440`이다. 네임스페이스는 `pod-security.kubernetes.io/enforce: restricted`다. 이 설정을 풀어야만 되는 일은 이 ADR의 범위 밖이고, 풀지 않고 멈추고 보고한다.
5. **첫 관리자는 일회용 파드가 만든다**(`deploy/kubernetes/bootstrap`). 서버와 같은 이미지와 같은 DSN Secret으로 `admin bootstrap -store postgres`를 한 번 돌리고 토큰을 표준 출력에 한 줄로 낸다. 안내서가 로그에서 읽고 파드를 지우는 순서를 정한다.
6. **시크릿 값은 저장소에 없다.** `secretGenerator`가 `secrets/` 폴더의 파일(DSN, 마스터 키, 인증서)만 읽고, `.gitignore`가 그 폴더와 저장한 이미지 파일을 막는다. 이름에 해시를 붙이지 않는다(`disableNameSuffixHash`). 정의 파일은 선택 ConfigMap `praxium-import`로 서버 파드에 올리고(`kubectl cp`는 이미지에 `tar`가 없어 안 된다) `kubectl exec`로 `ingest import`와 `secret put`을 한다.
7. **함께 든 PostgreSQL**(`with-postgres`): 공식 이미지 18, 한 대, PVC. TLS를 켜고(`ssl=on`, 설치하는 사람이 만든 CA와 인증서), `pg_hba.conf`는 컨테이너 안의 소켓과 역할 `praxium`의 `hostssl … scram-sha-256` 한 줄만 둔다(슈퍼유저는 네트워크로 못 들어온다). 첫 시작의 스크립트가 역할을 `LOGIN CREATEROLE NOSUPERUSER`로, 자기 데이터베이스의 소유자로 만든다(KG마다 등급의 역할을 만들기 때문이다, [ADR-0113](0113-query-schema-roles-views-functions-and-the-one-place-grades-are-cut.md)). 비밀번호는 환경에서 읽는다. `max_locks_per_transaction=128`([ADR-0095](0095-ingestion-tables-in-the-schema-plan.md)). 서버는 `sslmode=verify-full`과 `sslrootcert`가 있는 DSN으로 붙는다. `-allow-unverified-db-tls`는 쓰지 않는다.
8. **막는 테스트**가 매니페스트를 읽는다: 인자가 모두 `api serve`와 `admin bootstrap`의 플래그인지, 운영 모드와 소스 읽기의 시작 검사를 통과하는지, 프로브 경로가 계약에 있는지, 보안 설정이 빠지지 않았는지, 시크릿처럼 보이는 값이 없는지, 키 Secret이 init 컨테이너에만 마운트되는지, 안내서의 DSN이 TLS 규칙을 통과하는지. 저장소에 YAML 라이브러리가 없고 새 의존성을 들이지 않으므로 테스트 파일 안의 작은 읽기기가 매니페스트가 쓰는 꼴만 읽고 그 밖은 줄 번호와 함께 거절한다.

## 이유

**마스터 키(결정 3).** 서버의 검사를 느슨하게 하지 않고 통하는 구성은 키 파일이 서버 사용자 소유의 `0400`이거나 소유자와 무관하게 `0400`이고 읽을 수 있는 것이다. Secret 볼륨은 그것을 줄 수 없다. 근거는 아래와 같다.

| 출처 | 내용 |
|---|---|
| kubernetes.io/docs/tasks/inject-data-application/distribute-credentials-secure/ ("Set POSIX permissions for Secret keys") | `defaultMode: 0400`이면 "all the files created by the secret volume mount have permission 0400". 8진수는 YAML에서만 쓴다(JSON은 십진수) |
| kubernetes.io/docs/concepts/storage/volumes/ ("File owner") | "Volume file group ownership (GID) is controlled by the pod's `spec.securityContext.fsGroup`". 사용자 소유(`defaultUser`)는 알파(1.37부터)이고 기본으로 꺼져 있어서 기댈 수 없다 |
| kubernetes.io/docs/tasks/configure-pod-container/security-context/ (fsGroup) | 볼륨의 소유권과 권한을 `fsGroup`에 맞게 바꾼다. `fsGroupChangePolicy`는 `secret`, `configMap`, `emptyDir`에는 효과가 없다 |
| kubernetes 소스 `pkg/volume/volume_linux.go`, `pkg/volume/secret/secret.go` | Secret의 `SetUpAt`이 `ChangePermissions()`를 부르고, 마운터가 `ReadOnly: true`라서 파일마다 `Lchown(-1, fsGroup)`과 `Chmod(mode \| 0440)`을 한다 |

문서는 `0440`을 더한다는 것을 문장으로 말하지 않고(그룹 소유만 말한다), 그 규칙은 소스에서 읽었다. 그래서 설치 뒤 한 번 `ls -ln`으로 확인하게 한다(아래 결과). 이 환경에서 같은 모양을 다시 만들어 보았다(scratch와 같은 chroot, 사용자 65532): init 컨테이너와 같은 복사는 65532 소유 `0400`을 주고 서버가 받는다. root 소유 `0400`은 읽을 수 없고, root:65532 `0440`은 서버가 거절한다.

## 대안과 기각 사유

- **서버를 root로.** `restricted` 표준과 `runAsNonRoot`에 어긋난다. 기각.
- **키 검사를 그룹 읽기까지 허용하게 느슨하게.** 키를 지키는 검사를 설치 환경에 맞추는 일이다. 기각.
- **`fsGroup` 없이 PVC를 root가 chown하는 init 컨테이너.** init 컨테이너가 root여야 해서 `restricted`에 어긋난다. 기각.
- **Secret 볼륨의 `defaultUser`.** 알파이고 기본으로 꺼져 있다. 클러스터의 판을 모르는 설치에서 기대지 않는다. 클러스터가 지원하면 init 컨테이너를 없앨 수 있으니 나중에 다시 본다.
- **`praxium`의 새 하위 명령이 키를 복사한다**(도구 이미지가 필요 없다). 제품 코드에 Kubernetes만을 위한 길이 늘고 이 변경의 범위를 넘는다. 둘째 이미지를 올려야 하는 부담은 안내서가 말하고, 오픈 베타에서 다시 정한다.
- **`kubectl exec`로 첫 관리자.** 서버가 안 떠서 안 된다(맥락 4). 서버를 개발 모드로 먼저 띄우는 방법은 운영 모드의 보호를 건너뛴다. 기각.
- **Deployment.** 업데이트 때 새 파드가 먼저 떠서 두 서버가 같은 데이터 폴더를 쥔다. StatefulSet은 한 이름의 파드를 둘 띄우지 않는다.
- **`-allow-unverified-db-tls`.** 보안을 푸는 플래그다. 설치하는 사람이 CA를 만들게 한다.
- **Helm 차트.** 새 도구를 들여야 한다. 오픈 베타에서 본다.

## 결과

- 새 것: `Containerfile`, `scripts/build-image.sh`, `deploy/kubernetes/{base,with-postgres,bootstrap}`, `docs/guides/install-on-kubernetes.md`, 요구사항 REQ-729~733, 테스트 `kmf*_test.go`.
- 계약과 스키마는 바뀌지 않는다. 제품 코드(Go)도 바뀌지 않는다.
- 서버는 소스의 실행을 파드 이름(`-instance-name=$(POD_NAME)`)으로 쥔다. StatefulSet의 파드는 다시 떠도 같은 이름이라 서버가 멈출 때 하던 실행을 곧바로 이어받는다([ADR-0134](0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md)). 테스트는 이 인자가 파드 이름으로 채워져 `api serve`의 검사를 통과하는지 본다. 서버는 멈출 때 요청에 15초, 실행에 15초까지 기다리므로 `terminationGracePeriodSeconds`는 45초다.
- 한계: 서버가 한 대라서 올리는 동안 서버가 답하지 않는다. 정의와 시크릿(PVC)과 KG(PostgreSQL)의 백업 시점이 다를 수 있다. 도구 이미지가 하나 더 필요하다. `with-postgres`는 복제도 백업도 없다.
- 이 PR이 하지 않은 일: 릴리스 워크플로(`.github`)에 이미지 단계를 더하는 일(릴리스 작업이 리눅스 두 아카이브를 만든 뒤 `scripts/build-image.sh`를 돌려 `praxium-image_<버전>_linux_<arch>.tar`를 릴리스 파일에 더한다. 제품 책임자가 이 변경을 허락했고 다음 변경에서 한다), Helm, 서버 여러 대, 정의와 시크릿의 PostgreSQL 저장, 실행을 시작하는 API와 CronJob 예.
- **이 구성을 실제 클러스터에서 확인하지 못했다.** 이 환경에는 클러스터도 `kustomize`도 `kubectl`도 컨테이너 데몬도 없어서, YAML은 읽기기와 PyYAML로만 확인했고 이미지는 짓지 못했다(스크립트는 가짜 도구로 테스트했다). 서버, 첫 관리자, 비밀 파일 넣기, 프로브, 종료 신호는 scratch와 같은 chroot에서 사용자 65532로 PostgreSQL 16과 18에 대고 돌려 보았다. 이 환경의 PostgreSQL 18은 TLS를 뺀 빌드라서 TLS와 `pg_hba.conf`는 16에서 확인했고, 서버가 `verify-full`로 TLS 접속하는 끝에서 끝은 해 보지 못했다.

### 클러스터에서 확인할 것

1. `kubectl kustomize deploy/kubernetes/base`, `with-postgres`, `bootstrap`이 빌드되고 `kubectl apply --dry-run=server`가 통과한다(스키마, `restricted` 표준).
2. 네임스페이스의 Pod Security 라벨이 실제로 강제된다(제어기가 켜져 있다).
3. init 컨테이너 `stage-master-key`가 끝나고 서버 컨테이너에서 `ls -ln /run/praxium/key`가 `65532 65532`와 `-r--------`를 낸다.
4. 스토리지 클래스가 PVC에 `fsGroup`을 적용한다(`ls -ln /var/lib/praxium`의 그룹이 65532이고 `ingest import`가 쓴다).
5. 서버 파드를 지우면 다시 뜬 `praxium-0`이 하던 실행을 이어받는다(로그의 owner가 파드 이름이다).
6. 서버가 `sslmode=verify-full`과 `sslrootcert`로 `with-postgres`에 붙고(인증서의 `subjectAltName`, CA 경로), PostgreSQL 18 이미지가 root 소유 `0440`의 키 파일을 받아들인다.
7. 첫 설치에서 첫 관리자 파드와 되풀이해 시작하는 서버가 같은 빈 데이터베이스를 동시에 연다. 마이그레이션이 하나씩 되는지 본다.
8. `scripts/build-image.sh`가 podman이나 docker가 있는 기계에서 이미지를 짓고, 올린 이미지가 `praxium version`을 낸다.
9. 서버 파드가 `readOnlyRootFilesystem` 아래에서 `ingest import`와 `secret put`을 하고(`/tmp`가 없다), 종료 신호에 45초 안에 끝난다.
