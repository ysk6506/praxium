---
title: ADR-0248 Kubernetes에서는 해시 키를 설치하는 사람이 한 번 만든 Secret으로 두고, 서버는 마스터 키처럼 그 복사본만 읽는다
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/kmfsecurity_test.go
  - backend/cmd/praxium/kmfmanifest_test.go
  - backend/cmd/praxium/secretkeygenhash_test.go
  - backend/cmd/praxium/hashkey_test.go
touches_protected: []
updates_docs:
  - docs/guides/install-on-kubernetes.md
  - docs/guides/definitions-and-upgrades.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-operations.md
decision_hash: 01ba0c142bed808a
---
# ADR-0248 Kubernetes에서는 해시 키를 설치하는 사람이 한 번 만든 Secret으로 두고, 서버는 마스터 키처럼 그 복사본만 읽는다

## 맥락

ADR-0244는 기밀 값의 해시 키를 설치마다 하나인 파일로 정했다. 기본 위치는 사용자 설정 폴더 아래이고 `-hash-key-file`로 바꾼다. 새 KG(적용한 변경이 없는 KG)의 첫 수집이 파일을 만들고, 이미 2판인 KG의 파일이 없으면 새로 만들지 않고 `secret_hash_key_missing`으로 멈춘다.

Kubernetes 매니페스트(ADR-0136)는 이 파일을 다루지 않았다. 서버 컨테이너에는 `-hash-key-file`이 없고, 이미지는 `scratch`라서 사용자 설정 폴더가 없고, 루트 파일 시스템은 읽기 전용이다. 그래서 새 KG의 첫 수집은 "사용자 설정 폴더가 없다"며 멈춘다. 다른 구성(홈 폴더를 쓸 수 있게 한 설치)이라면 파드가 다시 뜰 때 사라지는 곳에 키가 만들어지고, 그 뒤 실행은 2판 KG에서 키를 찾지 못하거나 다른 키를 만나 해시를 확인하지 못한다. 후자가 더 나쁘다. 릴리스 전에 고쳐야 한다.

고칠 때 정할 것은 두 가지다. 키를 어디에 두느냐와, 파일을 누가 처음 만드느냐.

## 결정

1. **키는 설치하는 사람이 한 번 만들어 Secret `praxium-hash-key`에 넣는다.** `secrets/hash.key`를 `secretGenerator`가 읽고(DSN, 마스터 키, 인증서와 같은 길이고 `.gitignore`가 막는다), 저장소에는 값이 없다. 이름에 해시를 붙이지 않는다.
2. **서버는 마스터 키처럼 0400 복사본만 읽는다.** 서버의 키 검사(소유자만 읽기)는 `fsGroup`이 Secret 볼륨 파일에 그룹 읽기(0440)를 더해서 Secret 볼륨의 파일을 받지 못한다(ADR-0136 맥락 2). 그래서 init 컨테이너 `stage-hash-key`가 서버 사용자 소유 0400 복사본을 마스터 키와 같은 메모리 볼륨에 만들고, 서버 컨테이너는 그 복사본만 읽기 전용으로 마운트한다. 서버 컨테이너는 이 Secret 볼륨을 마운트하지 않는다. 서버 인자는 `-hash-key-file=/run/praxium/key/hash.key`다.
3. **서버와 `ingest rekey`가 같은 파일을 쓴다.** `rekey`는 서버 파드에서 `kubectl exec`로 하고(`import`, `secret put`과 같은 방식), 같은 `-hash-key-file`을 준다. 파일이 이미 있어서 첫 사용 때 만드는 길(`makeHashKey`)은 타지 않는다. 읽기 전용 볼륨에서는 만들 수도 없다.
4. **파일은 `praxium secret keygen -hash-key-file <파일>`로 만든다.** 마스터 키의 `secret keygen`(ADR-0132)에 같은 방식으로 더한 것이다(소유자만 읽기 0600, 이미 있는 파일 위에는 만들지 않음, 출력에는 경로와 키 id만 있고 키는 없음). 형식(`praxium-hash-key`와 키 id)을 설치 안내서에 셸 명령으로 풀어 쓰면 형식이 바뀔 때 안내서가 조용히 틀려서, 프로그램이 만든다. `-secrets-key-file`과 `-hash-key-file` 중 하나만 받는다.
5. **업그레이드하는 사람이 할 일.** 새 매니페스트는 `secrets/hash.key`가 없으면 `kubectl apply -k`가 실패한다. 의도한 것이다. 베타 3 이하에서 올리는 사람은 올리기 전에 `keygen` 한 줄을 한다. 이미 데이터가 든 KG는 1판으로 남아 해시가 그대로이므로 다른 일은 없고, 옮기는 일(`rekey`)은 올린 뒤에 한다(ADR-0244 결정 4, 8).
6. **키가 없다는 오류는 이 설치 단계를 가리킨다.** 사용자 설정 폴더가 없을 때와 2판 KG의 키 파일이 없을 때의 메시지가 설치 안내서 2절을 말한다. 키 값은 어디에도 나오지 않는다(ADR-0244 결정 6).
7. **첫 관리자 파드(`bootstrap`)와 `with-postgres`는 바뀌지 않는다.** `admin bootstrap`은 해시를 만들지 않아서 키가 필요 없다. `with-postgres`는 `base`를 그대로 가져와 같은 Secret을 읽는다. 저장소의 예제에는 `ingest run`과 `rekey`의 Job이 없다(서버가 파일 소스를 읽지 않고, `rekey`는 서버 파드에서 한다).

## 이유

- **ADR-0244의 뜻은 "키가 해시와 다른 곳에 있고, 한 번 만든 키를 잃지 않는 것"이다.** Secret은 데이터베이스 밖이고, 클러스터와 설치하는 사람의 보관본 두 곳에 있고, 파드가 다시 떠도 같은 값이다.
- **마스터 키와 같은 길을 쓰면 새로 만든 규칙이 없다.** 같은 init 컨테이너 방식, 같은 메모리 볼륨, 같은 `secrets/` 폴더, 같은 백업 안내다. 검사(`kmf*_test.go`)도 같은 꼴로 더했다.
- **서버가 키를 만들게 하지 않는 편이 안전하다.** 서버가 첫 사용 때 만드는 길은 파일을 둘 곳이 필요하다. 읽기 전용 루트 파일 시스템에서는 볼륨뿐이고, 어느 볼륨이든 따로 백업해야 하는 새 대상이 된다. 설치하는 사람이 처음부터 파일을 쥐고 있으면 잃을 일이 줄고, 파일이 없으면 apply가 실패해서 문제가 서버 로그가 아니라 설치 단계에서 드러난다.

## 대안과 기각 사유

- **서버가 데이터 폴더(PVC)의 파일을 첫 사용 때 만든다.** 설치하는 사람이 할 일은 없다. 그러나 키가 정의와 암호화한 시크릿이 있는 폴더 안에 놓이고(ADR-0132는 마스터 키를 데이터 폴더 밖에 두게 했다. 폴더의 복사본이 키를 실어 가지 않게 하려는 것이다), 데이터 폴더의 백업과 PVC가 같이 가며, PVC를 잃으면 2판 KG를 읽어 들일 수 없고 설치하는 사람에게 사본이 없다. 데이터 폴더는 이 설치에서 가장 쉽게 지워지거나 복제되는 볼륨이다. 기각.
- **해시 키 Secret을 서버 컨테이너에 직접 마운트한다.** `fsGroup` 때문에 0440이 되어 서버가 거절한다(ADR-0136). 검사를 풀지 않는다. 기각.
- **init 컨테이너 하나가 두 키를 모두 복사한다.** 안내서와 ADR-0136이 `stage-master-key`라는 이름을 쓰고 있어서 이름을 바꾸면 봉인한 결정과 어긋난다. 컨테이너를 하나 더 두는 편이 낫다. 기각.
- **안내서에 `openssl`로 키 파일을 만드는 명령을 적는다.** 키 id가 키의 해시에서 나오므로 명령이 길어지고, 파일 형식을 안내서가 따로 가지게 된다. 기각.
- **`ingest rekey`가 키를 만든다.** 이미 그렇게 동작하지만(`load(create=true)`) 이 길은 KG가 있어야 도달하고, 서버가 키 없이 먼저 뜨는 문제를 풀지 못한다.

## 알려진 한계

- **베타 3 이하에서 올릴 때 `secrets/hash.key`를 만들어야 한다.** 안 만들면 apply가 실패하고 안내서와 `definitions-and-upgrades.md`가 이유를 말한다.
- **키를 바꾸는 길은 없다.** 한 번 만든 키를 다른 키로 바꾸면 2판 KG를 읽어 들일 수 없다. 키를 돌리는 일은 ADR-0244의 남은 일이다.
- **실제 클러스터에서 확인하지 못했다.** ADR-0136의 "클러스터에서 확인할 것" 3번에 `stage-hash-key`가 끝나고 `ls -ln /run/praxium/key`에 `hash.key`가 `65532 65532`, `-r--------`로 보이는지를 더해서 본다. 이 환경에서는 컨테이너처럼(사용자 설정 폴더 없이) 새 KG를 수집해 `-hash-key-file` 없이는 멈추고, `keygen`이 만든 파일을 주면 수집하고 서버가 키를 만들지 않음을 확인했다.

## 결과

- 바뀐 것: `deploy/kubernetes/base/{statefulset,kustomization}.yaml`, `secret keygen -hash-key-file`, 두 오류 메시지, 설치·업그레이드 안내서와 REQ-732의 설명.
- 계약과 스키마는 바뀌지 않는다. 새 의존성은 없다.
