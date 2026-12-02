---
title: ADR-0137 릴리스에 리눅스 컨테이너 이미지 파일을 붙인다 — 두 아카이브의 이미지와 합계, amd64 이미지는 돌려서 버전을 확인한다
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/release_images_test.go
touches_protected:
  - .github/workflows/release.yml
  - docs/design-docs/adr/0039-release-build-for-five-targets-with-a-reproducible-program.md
  - docs/design-docs/adr/0136-kubernetes-install-image-manifests-and-the-key-copy.md
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-web-cli-release.md
  - harness/config/test-lock.json
updates_docs:
  - docs/guides/release.md
  - docs/guides/install-on-kubernetes.md
  - docs/product-specs/requirements.md
  - docs/product-specs/requirements-web-cli-release.md
amends:
  - adr: "0136"
    what: 하지 않은 일 첫 항목인 릴리스의 이미지 단계
  - adr: "0039"
    what: 6번의 빌드 단계와 10번에서 미룬 컨테이너 이미지
decision_hash: 9122bceaf4307e85
---
# ADR-0137 릴리스에 리눅스 컨테이너 이미지 파일을 붙인다

## 맥락

[ADR-0136](0136-kubernetes-install-image-manifests-and-the-key-copy.md)은 릴리스 아카이브에서 컨테이너 이미지를 파일 하나로 만드는 스크립트(`scripts/build-image.sh`)와 설치 순서를 정했다. 하지만 이미지는 설치하는 사람이 podman이나 docker가 있는 기계에서 직접 만들어야 한다. 그리고 "이 PR이 하지 않은 일"에 릴리스 워크플로의 이미지 단계를 적어 두었다(제품 책임자가 그 `.github` 변경을 허락했고 다음 변경에서 한다고 했다). [ADR-0039](0039-release-build-for-five-targets-with-a-reproducible-program.md)의 10번은 컨테이너 이미지를 오픈 베타 전의 일로 미루었다.

클로즈드 베타의 설치는 인터넷이 없는 망에서 한다. 파일을 받아 옮기는 사람에게는 릴리스에서 이미지 파일을 곧바로 받아 `SHA256SUMS`로 확인하는 길이 가장 짧다. 설계 전에 확인한 사실은 아래와 같다.

1. `Containerfile`에는 `RUN`과 `ADD`가 없다. 이미지는 `scratch` 위에 릴리스 아카이브의 파일을 `COPY`할 뿐이라 다른 CPU용 이미지를 지을 때 에뮬레이터가 필요 없다.
2. 릴리스 워크플로의 `build` 작업은 `ubuntu-latest`에서 돌고, 이 러너 이미지의 도구 목록에는 Podman 4.9.3, Buildah, Skopeo가 있다(러너 이미지의 공개 목록에서 읽었다. 이 환경에는 podman이 없어서 직접 돌려 보지 못했다).
3. `release` 작업의 `scripts/release-publish.sh`는 폴더의 모든 파일을 올리고 먼저 `sha256sum -c SHA256SUMS`로 확인한다. 이미지 파일과 그 합계 줄이 폴더에 있으면 스크립트를 고치지 않아도 확인되고 올라가며, 릴리스 노트의 `SHA256SUMS` 블록에도 보인다.
4. 최근 릴리스 워크플로 실행 셋(수동 실행)은 모두 1분 37초에서 2분 55초 사이에 끝났다(GitHub Actions 실행 목록). `build` 작업의 시간 한도는 30분이다.

## 결정

1. **릴리스 파일에 이미지 둘을 더한다.** `praxium-image_<버전>_linux_amd64.tar`와 `praxium-image_<버전>_linux_arm64.tar`(podman의 OCI 아카이브)이고, 두 파일의 `sha256` 줄이 `SHA256SUMS`에 파일 이름 순서로 들어간다. 이미지는 같은 릴리스의 같은 이름 아카이브에서 만든다.
2. **새 스크립트 `scripts/release-images.sh <폴더>`가 한다.** 폴더에 리눅스 amd64와 arm64 아카이브가 같은 버전으로 하나씩 있어야 한다(다른 대상의 아카이브는 그대로 둔다). 아카이브마다 `scripts/build-image.sh --archive … --out … --tag praxium:<버전>-<arch> --tool podman`을 부른다. 이 스크립트가 아카이브를 `SHA256SUMS`와 대조하고 `--network none`으로 짓는다. 로컬 이름에 아키텍처를 넣어 두 빌드가 같은 이름을 나눠 쓰지 않게 한다(저장한 파일 안의 이름도 서로 다르다).
3. **amd64 이미지만 돌려 본다.** 짓고 나서 `podman run --rm --network none <이미지> version`을 돌려 출력에 `praxium <버전>` 줄이 있어야 한다(아카이브 이름의 버전과 같아야 한다). 이것으로 ADR-0136의 "클러스터에서 확인할 것" 8번의 일부, 곧 이미지가 숫자 사용자 65532로 프로그램을 실행하고 버전을 낸다는 것을 릴리스마다 확인한다. arm64 이미지는 짓기만 하고 돌리지 않는다. 러너에 arm64 에뮬레이터가 없고, 위 1번 때문에 짓는 데도 필요 없다.
4. **조용히 건너뛰지 않는다.** podman이 없거나 `podman info`에 답하지 않거나, 리눅스 아카이브가 하나라도 없거나 둘 이상이거나 버전이 다르거나, 같은 이름의 이미지 파일이나 `SHA256SUMS` 줄이 이미 있거나, 이미지를 짓지 못하거나, 저장한 파일이 비었거나, amd64 이미지가 돌지 않거나 다른 버전을 내면 스크립트가 1로 끝나고 릴리스는 만들어지지 않는다. 어디서 실패하든 이미 만든 이미지 파일은 지우고 `SHA256SUMS`는 고치지 않는다. `SHA256SUMS`는 마지막에 같은 폴더의 임시 파일을 이름 바꾸기로 한 번에 바꾼다.
5. **워크플로는 `build` 작업에 단계 하나만 더한다.** 연기 테스트(`release-smoke.sh`) 다음, 파일 목록 앞에 `scripts/release-images.sh "$RUNNER_TEMP/release"`를 둔다. 새 액션, 새 권한, 새 시크릿이 없고 `build` 작업은 읽기 권한 그대로다. 입력과 `github.*` 값은 이 단계에 넘기지 않는다(경로는 러너의 환경 변수 `RUNNER_TEMP`다). 파일 맨 위 주석의 스크립트 목록에 새 스크립트 이름을 적었다.
6. **시간 한도 30분은 그대로 둔다.** 더해지는 일은 네 파일(프로그램과 라이선스 파일 셋)을 담는 이미지 빌드 둘, 파일 저장 둘, 컨테이너 실행 한 번이고 베이스 이미지를 받지 않는다(`scratch`). 3분 안쪽인 지금의 실행에 1분 안팎이 더해질 것으로 본다(재 보지는 않았다). 한도는 멈춘 실행을 끊는 안전장치로 충분하다.
7. **하지 않는 것.** 레지스트리에 이미지를 올리는 일, 이미지 서명, SBOM, 다른 `.github` 파일의 변경. 이미지 파일이 같은 커밋에서 같은 바이트로 다시 만들어진다고 약속하지 않는다(ADR-0039의 약속은 아카이브에 대한 것이다).

## 이유

- **파일로 붙인다.** 인터넷이 없는 망으로 옮기는 것이 파일이므로 릴리스에서 파일을 받아 `SHA256SUMS`로 확인하는 길이 가장 짧고 이미 있는 확인(`release-publish.sh`의 `sha256sum -c`)이 이미지에도 그대로 쓰인다. 레지스트리에 올리려면 쓰기 권한(`packages: write`)을 새로 열어야 하고 ADR-0039가 정한 "쓰기는 `release` 작업에만, 시크릿은 `GITHUB_TOKEN`뿐"을 건드린다.
- **`build` 작업에서 만든다.** 이미지를 짓고 돌리는 일은 코드를 실행하는 일이다. 쓰기 권한이 있는 `release` 작업이 아니라 읽기 권한의 `build` 작업에서 하고, `release`는 만들어진 파일을 올리기만 한다(ADR-0047의 권한 분리).
- **amd64 이미지를 돌려 본다.** 이미지가 시작하지 않는 문제(복사한 경로, 실행 권한, 숫자 사용자)는 폐쇄망의 레지스트리에 올린 뒤에야 드러나기 쉽다. 릴리스에서 한 번 돌려 보면 그 전에 잡는다. 아카이브의 연기 테스트도 amd64뿐이라서 arm64 이미지는 arm64 아카이브와 같은 정도로만 확인된다. 그 나머지는 arm64 클러스터에서의 확인(ADR-0136)이 맡는다.
- **건너뛰지 않는다.** 이미지가 있는 릴리스와 없는 릴리스가 섞이면 설치 안내서가 먼저 권하는 방법(릴리스의 이미지 파일 사용)이 어떤 버전에서는 안 된다. 그것을 사용자가 설치할 때 알게 하는 것보다 릴리스를 못 내는 쪽이 낫다.
- **실패해도 폴더를 그대로 둔다.** 이미지 파일만 남고 합계가 없는 폴더는 `sha256sum -c`를 통과하면서 확인 안 된 파일을 싣고 나간다. 합계를 마지막에 한 번에 바꾸고 만든 파일을 지우면 그런 폴더가 생기지 않는다.

## 대안과 기각 사유

- **`release` 작업에서 이미지를 만든다.** 쓰기 권한이 있는 작업에서 컨테이너 도구를 돌린다. 기각.
- **ghcr 같은 레지스트리에 올린다.** 새 권한과 새 확인(서명, 태그 규칙)이 따르고 폐쇄망에서는 파일로 옮겨야 해서 이득이 작다. 범위 밖이다.
- **두 아키텍처를 한 파일(OCI 인덱스)로 묶는다.** 받는 사람에게 필요 없는 쪽의 프로그램까지 싣게 되고 `podman manifest` 단계가 더해진다. 노드의 CPU에 맞는 파일 하나를 받는 쪽이 단순하다.
- **QEMU로 arm64 이미지도 돌린다.** 새 액션이나 권한이 필요하다. 이미지에 `RUN`이 없어 짓는 데는 필요 없다. 기각.
- **podman이 없으면 경고만 하고 넘어간다.** 위 "건너뛰지 않는다". 기각.
- **docker를 쓴다.** 러너에는 docker도 있고 `build-image.sh`가 지원하지만 설치 안내서의 `skopeo copy oci-archive:` 길과 맞는 것은 podman의 OCI 아카이브라서 podman으로 정한다.
- **이미지를 같은 바이트로 다시 만들게 한다**(`--timestamp` 등). 이 변경의 범위 밖이다. 필요해지면 따로 정한다.

## 결과

- 새 것: `scripts/release-images.sh`, 테스트 `backend/cmd/praxium/release_images_test.go`(가짜 podman과 실제 `build-image.sh`로, 갈래마다), 요구사항 REQ-734, 이 ADR.
- 바뀐 것: `.github/workflows/release.yml`(한 단계와 맨 위 주석), 릴리스 안내서, Kubernetes 설치 안내서 1절(릴리스에서 받는 길을 먼저, 직접 만드는 길을 그다음에), REQ-283의 마지막 문장과 요구사항 입구의 한 줄. ADR-0136과 ADR-0039에는 `amended_by`만 붙는다.
- 릴리스 파일이 아카이브 다섯 개와 이미지 둘로 늘고 `SHA256SUMS`는 일곱 줄이다. 이미지 파일의 크기와 단계의 걸리는 시간은 재 보지 않았다.
- **러너에서 실제로 돌려 보지 못했다.** 이 환경에는 podman이 없어서 스크립트는 가짜 podman으로만 테스트했다. 아직 확인되지 않은 것: 러너의 podman이 `podman info`에 답하고 사용자 네임스페이스에서 이미지를 짓고 돌리는지, 러너가 amd64 기계라서 amd64 이미지를 돌릴 수 있는지, amd64 러너에서 `--platform linux/arm64`로 `scratch` 위의 이미지를 짓고 저장할 수 있는지. 첫 릴리스 전에 `version`을 비운 수동 실행(스냅숏)으로 확인한다. 이 중 하나라도 안 되면 단계는 실패하고, 보안 설정을 풀거나 단계를 건너뛰지 않고 멈추고 보고한다.
- ADR-0136의 "클러스터에서 확인할 것" 8번은 amd64 이미지가 `version`을 내는 부분을 릴리스가 맡는다. 클러스터에 올린 이미지가 도는지와 arm64 이미지는 여전히 클러스터에서 확인한다.
- ADR-0039의 10번에서 미룬 것 가운데 컨테이너 이미지 파일은 이 결정으로 나간다. 서명, SBOM, 빌드 출처 증명, 맥 공증과 윈도우 코드 서명, 패키지 관리자 배포, 레지스트리에 올리기, 이미지 서명은 계속 미룬다.
