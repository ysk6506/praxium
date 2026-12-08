---
title: Praxium — IT 인프라를 믿을 수 있는 지식 그래프로 만드는 오픈소스 플랫폼
kind: guide
status: active
covers:
  - package.json
follows:
  - docs/exec-plans/active/plan.md
---
# Praxium

**IT 인프라를 믿을 수 있는 지식 그래프(KG)로 만드는 오픈소스 플랫폼. 사람과 다른 시스템(에이전트와 업무 프로세스 도구)이 REST와 읽기 전용 MCP로 KG를 읽어 쓴다.**

[![ci](https://github.com/ysk6506/praxium/actions/workflows/ci.yml/badge.svg)](https://github.com/ysk6506/praxium/actions/workflows/ci.yml)

> **초기 개발 단계이며, 운영 환경에서는 쓸 수 없습니다.** 지금은 첫 클로즈드 베타(`v0.1.0-beta.2`) 단계입니다. 최신 릴리스는 [릴리스 페이지](https://github.com/ysk6506/praxium/releases)에서 받습니다. 시크릿과 암호화의 나머지, 정의의 브랜치와 승인 흐름, 프락시움 자신의 관측성, PostgreSQL의 운영 수준은 아직 갖추지 못했고, API와 데이터 형식은 예고 없이 바뀔 수 있습니다.
> 문서는 지금 한국어로만 제공합니다. 영어 문서는 오픈 베타 이후에 제공합니다.

## 무엇을 할 수 있나요

- CSV, JSON Lines 파일을 읽어 PostgreSQL에 자기 데이터로 KG를 만들 수 있습니다(`praxium ingest`). 엑셀 파일은 살펴보기만 하고, 수집하려면 시트를 "CSV UTF-8"로 저장합니다. 예제 파일은 `praxium ingest init`이 써 줍니다.
- 만든 KG를 브라우저에서 둘러볼 수 있습니다(`praxium local`). 서버, 스위치, VM과 그 연결을 봅니다.
- 만든 KG를 명령줄(`praxium kg`, `types`, `query`)과 REST API로 조회할 수 있습니다.

## 왜 필요한가요

IT 인프라 정보는 여러 시스템에 나뉘어 있습니다. 자산 대장, 가상화 관리 도구, 네트워크 장비, 설비 시스템이 각자 한 부분을 갖고 있고, 서로 어긋나는 일이 흔합니다. 사람은 경험으로 어긋남을 메웁니다. AI 에이전트는 그러지 못하고, 틀린 그림 위에서는 틀린 조치를 합니다. 에이전트에게 운영 업무를 위임하려면 믿을 수 있는 인프라의 그림이 먼저 있어야 합니다.

프락시움은 그 그림을 지식 그래프(KG)로 만듭니다. 서버, 스위치, VM 같은 대상은 객체로, 대상 사이의 연결은 링크로 둡니다. 값마다 근거 등급을 붙여서 소스에서 읽은 것(사실), 추정한 것(가정), 모르는 것(알 수 없음)을 구분해 밝힙니다. 이 릴리스는 실제 시스템을 읽기만 하고, 바꾸는 경로가 없습니다.

셀프 호스팅이 기본입니다. 표준 모델의 첫 범위는 직접 운영하는 데이터센터 인프라(설비부터 서비스까지)이고, 퍼블릭 클라우드 계층은 다음 단계에서 추가합니다.

## 지금 되는 것, 아직 안 되는 것

지금 동작하는 것입니다.

- 객체, 링크, 액션 타입을 담은 표준 모델(9개 층).
- 합성 데이터센터 생성기. 같은 시드이면 같은 세계가 나옵니다.
- 실행 파일에 포함된 웹 UI(제품 화면이 따로 생길 때까지 쓰는 임시 화면). 타입, 객체 테이블, 객체 상세(근거 등급 포함), 이웃을 읽기 전용으로 보여 줍니다.
- 로컬 모드(`praxium local`).
- CSV, JSON Lines 소스의 수집(`praxium ingest run`, PostgreSQL 18 이상 필요). CSV는 쉼표 말고 탭, 세미콜론, 세로선 구분도 읽습니다. UTF-8이 아닌 CSV(EUC-KR, CP949, UTF-16)는 이유와 해결 방법을 알려 주고 멈춥니다. 엑셀에서 "CSV UTF-8"로 저장하세요. 1차 클로즈드 베타는 엑셀 워크북을 수집하지 않습니다(`ingest inspect`로 살펴보기만 합니다). 표준 타입에 조직의 속성을 추가해 수집할 수 있습니다([조직 속성](docs/guides/org-model.md)).
- 내장 파일 스토어와 PostgreSQL 스토리지.
- 서버(`praxium api serve`)가 소스(HTTP API, PostgreSQL)를 읽어 KG를 만들고 고칩니다. 접근 토큰으로 사용자를 인증하는 운영 모드이고, 인터넷이 없는 Kubernetes 클러스터에 서버 한 대로 설치합니다([Kubernetes에 설치하기](docs/guides/install-on-kubernetes.md)).
- 정의(조직 속성, 소스, 매핑)를 바꾸면 서버가 다시 시작하지 않고 최신 정의를 반영합니다. 이력과 리버트(`praxium definitions history`, `praxium definitions revert -to D-N`)가 있습니다. 리버트는 지난 세트를 지우지 않고 새 정의 세트를 만듭니다([정의의 이력과 프로그램 업그레이드·다운그레이드](docs/guides/definitions-and-upgrades.md)).
- 조회 세 가지(객체 찾기 `find`, 하나 읽기 `get`, 이웃 보기 `neighbors`)를 REST API와 명령줄로 실행.
- 프로그램을 이전 버전으로 다운그레이드(PostgreSQL). 이전 버전은 KG를 바로 읽습니다. KG에 쓰려면 먼저 `praxium kg definitions accept`로 KG가 쓰는 정의를 이전 버전의 것으로 바꿉니다. `praxium version --compat`이 버전마다 이전 버전으로 다운그레이드할 수 있는지, 업그레이드 전 백업이 필요한지를 알려 줍니다([안내서](docs/guides/definitions-and-upgrades.md) 4절).

아직 안 됩니다.

- SSO와 객체 조건의 읽기 권한. 인증은 접근 토큰이고 역할이 있습니다.
- 서버 안의 수집 일정(외부 스케줄러가 REST를 호출합니다), 웹훅 수신, 엑셀 워크북의 수집.
- 나머지 사전 정의 질의. 영향 범위는 제품이 계산하지 않고 사용자가 질의를 써서 직접 구합니다(ADR-0078).
- 매핑을 편집하는 화면. 매핑 정의는 지금 JSON 파일로 직접 씁니다.
- 정의의 브랜치와 승인 흐름(지금은 명령 하나가 제안을 한 번에 끝냅니다), 프락시움 자신의 관측성, 시크릿과 암호화의 나머지.

## 빠른 시작

### 1. 다운로드

[릴리스 페이지](https://github.com/ysk6506/praxium/releases)에서 자기 운영체제에 맞는 압축 파일과 `SHA256SUMS`를 같은 폴더에 받습니다. 파일 이름은 `praxium_<버전>_<운영체제>_<CPU>`이고 `<버전>`에 릴리스의 버전(예: `0.1.0-beta.1`)을 넣습니다.

| 운영체제 | 파일 |
|---|---|
| 리눅스 | `praxium_<버전>_linux_amd64.tar.gz` (arm64는 `linux_arm64`) |
| 맥 | `praxium_<버전>_darwin_arm64.tar.gz` (Apple 실리콘), `darwin_amd64`(인텔) |
| 윈도우 | `praxium_<버전>_windows_amd64.zip` |

실행 파일에는 서명이 없습니다. 그래서 맥은 처음 실행할 때 확인되지 않은 개발자의 프로그램이라며 차단할 수 있고, 윈도우는 SmartScreen 경고를 띄울 수 있습니다. 받은 파일이 릴리스에 올라온 그대로인지 `SHA256SUMS`로 먼저 확인하세요.

**리눅스**

```
sha256sum -c SHA256SUMS --ignore-missing
tar xzf praxium_<버전>_linux_amd64.tar.gz
cd praxium_<버전>_linux_amd64
./praxium version
```

**맥** (맥이 실행을 차단하면 `xattr` 줄이 차단을 풉니다. 차단하지 않았다면 이 줄은 오류가 나도 괜찮습니다)

```
grep praxium_<버전>_darwin_arm64.tar.gz SHA256SUMS | shasum -a 256 -c
tar xzf praxium_<버전>_darwin_arm64.tar.gz
cd praxium_<버전>_darwin_arm64
xattr -d com.apple.quarantine ./praxium
./praxium version
```

**윈도우** (PowerShell. 처음 두 줄이 출력하는 해시 값이 같아야 합니다)

```
Get-FileHash .\praxium_<버전>_windows_amd64.zip
Select-String windows_amd64 SHA256SUMS
Expand-Archive .\praxium_<버전>_windows_amd64.zip -DestinationPath .
cd praxium_<버전>_windows_amd64
.\praxium.exe version
```

```
praxium <버전>
commit:  ...
built:   ...
go:      go1.27.4
web ui:  included
```

이 문서의 나머지 명령은 리눅스와 맥 기준(`./praxium`)입니다. 윈도우에서는 `./praxium`을 `.\praxium.exe`로 바꿔 쓰고, 줄 끝의 `\`는 쓰지 말고 한 줄로 이어 씁니다.

### 2. 내 파일로 해 보기

예제 파일을 만들고, 파일을 살펴보고, CSV 예제를 PostgreSQL의 KG로 읽어 들이고, 결과를 브라우저로 봅니다. `ingest init`이 출력하는 안내와 같은 순서입니다.

먼저 PostgreSQL 18 이상의 빈 데이터베이스가 하나 있어야 합니다. 그 접속 문자열을 파일(`db.dsn`) 한 줄에 적습니다. 비밀번호는 이 파일이 아니라 `~/.pgpass`에 두는 것이 좋습니다. 아래의 값은 지어낸 것입니다.

```
printf 'host=127.0.0.1 dbname=praxium user=praxium\n' > db.dsn
chmod 600 db.dsn
```

```
./praxium ingest init -out ex
./praxium ingest inspect -input ex/excel/datacenter.xlsx
./praxium ingest run -store-dsn-file db.dsn -source ex/csv/source.json -mapping ex/csv/mapping.json \
  -input ds_racks=ex/csv/racks.csv -input ds_servers=ex/csv/servers.csv -input ds_hosts=ex/csv/hosts.jsonl \
  -input ds_vms=ex/csv/vms.jsonl -input ds_vm_power=ex/csv/vm-power.csv
./praxium local -store-dsn-file db.dsn
```

윈도우(PowerShell)에서는 `ingest run`을 이렇게 한 줄로 씁니다.

```
.\praxium.exe ingest run -store-dsn-file db.dsn -source ex/csv/source.json -mapping ex/csv/mapping.json -input ds_racks=ex/csv/racks.csv -input ds_servers=ex/csv/servers.csv -input ds_hosts=ex/csv/hosts.jsonl -input ds_vms=ex/csv/vms.jsonl -input ds_vm_power=ex/csv/vm-power.csv
```

- `ingest init`은 예제 소스 정의, 매핑 정의, 샘플 파일(합성한 값)과 정의의 형식 문서(`ingest-definitions.md`)를 씁니다. 다음에 실행할 명령도 알려 줍니다.
- `ingest inspect`는 매핑을 쓰기 전에 파일의 시트, 컬럼, 값의 모양을 보여 줍니다. 엑셀 예제는 살펴보기만 합니다. 이 버전은 워크북을 수집하지 않으므로 시트를 "CSV UTF-8"로 저장해 CSV로 읽습니다.
- `ingest run`은 파일을 읽어 데이터베이스의 KG `main`에 저장합니다(없으면 만듭니다). 파일은 읽기만 합니다. 같은 명령을 다시 하면 바뀐 것만 반영합니다. 대량 소실처럼 안전장치가 멈춘 실행은 종료 코드 1입니다. 확인한 뒤 `-accept <코드>`로 진행합니다. Ctrl-C로 멈춘 실행은 같은 컴퓨터에서 같은 명령을 다시 하면 이어서 합니다.
- `local`은 그 KG를 웹 UI와 API로 보여 주고(읽기 전용), 접속 주소를 출력합니다. `local`이 도는 동안에도 `ingest run`을 할 수 있고, 다음 요청이 새 버전을 봅니다.

```
ingest run=1 source=src_example_files kg=main end=succeeded at=...
  dataset ds_racks coverage=complete pages=1 records=2 unreadable=0 skipped=0 added=2 ...
...
completed without problems
The result is in the KG main of the PostgreSQL database. Look at it with: praxium local -store-dsn-file db.dsn
```

`local`이 출력한 주소를 브라우저로 엽니다. KG 목록에서 시작하므로 `main`을 골라 타입 목록으로 들어갑니다. 서버(PhysicalServer) 3대가 보입니다.

자기 데이터에는 소스 정의와 매핑 정의 JSON을 직접 써야 합니다. 예제 파일이 출발점입니다. 자기 CSV(엑셀은 시트를 CSV UTF-8로 저장한 것)는 `./praxium ingest inspect -input <파일> -emit-source`로 소스 정의 초안을 만든 뒤, `ex/ingest-definitions.md`의 "따라 하기"를 보며 매핑 정의를 씁니다. 모든 필드와 문제 코드는 같은 내용의 [수집 정의 형식](docs/guides/ingest-definitions.md)에 있습니다.

### 3. 명령 개요

`./praxium --help`가 모든 명령을 보여 주고, `./praxium <명령> --help`가 사용법과 예를 보여 줍니다.

| 명령 | 하는 일 |
|---|---|
| `local` | 내 파일로 만든 KG를 웹 UI와 API로 보여 줍니다 |
| `ingest init`, `inspect`, `run` | 예제 만들기, 파일 살펴보기, 파일을 읽어 KG로 만들기 |
| `kg`, `types`, `object`, `query` | 실행 중인 서버에서 KG, 타입, 객체를 조회합니다 |
| `catalog` | 서버가 가진 목록(층, 값 타입, 링크 의미, 오류 코드 등)을 보여 줍니다 |
| `health` | 서버가 살아 있고 준비됐는지 확인합니다. `--json`을 붙이면 상태 코드가 나옵니다 |
| `version` | 버전을 보여 줍니다 |

조회 명령(`kg`, `types`, `object`, `query`, `catalog`, `health`)은 서버 주소와 토큰이 필요합니다. `local`이 토큰을 출력합니다. 아래 결과는 2단계에서 띄운 `local`(내 파일로 만든 KG)에서 나온 것입니다.

```
./praxium --endpoint http://127.0.0.1:8080 --token <토큰> query find --type PhysicalServer --limit 3
```

```
OBJECT_TYPE     COUNT
PhysicalServer  3

OBJECT_ID                             OBJECT_TYPE     DISPLAY_NAME
obj_2c5803dfabbf12d5fa85aa5b8731fb2b  PhysicalServer  SV-2003
obj_87366b3a5f92cbee9f0012df38d2674d  PhysicalServer  SV-2001
obj_b49a31d3475f13a6ae1aa062e02adca8  PhysicalServer  SV-2002
```

### 스토리지

- **PostgreSQL**(18 이상)에 KG와 수집 상태를 둡니다. `ingest run`과 `local`은 `-store-dsn-file <파일>`, `api serve`는 `-store postgres -store-dsn-file <파일>`을 줍니다. 파일에는 연결 문자열 한 줄을 넣습니다. 운영 수준의 설정은 [스토리지의 운영 수준](docs/design-docs/postgres-operations.md)에 있습니다.
- **내장 파일 스토어**(`api serve -store file -store-data-dir`)는 아직 남아 있지만 수집은 쓰지 않습니다([결정 기록](docs/design-docs/adr/0034-built-in-file-store-for-the-first-run.md)).

## 핵심 개념

용어는 [용어집](docs/design-docs/glossary.md)을 따릅니다.

- **지식 그래프(KG).** 실제 IT 인프라를 객체와 링크로 만든 그래프입니다. 변경 배치를 적용해 상태를 만들고, 이름을 붙여 확정한 시점을 확정 버전이라 합니다.
- **근거 등급.** 값과 링크마다 **사실**, **가정**, **알 수 없음** 중 하나가 붙습니다. 코드와 API에서는 `fact`, `assumed`, `unknown`입니다.
- **표준 모델.** 제품에 들어 있는 객체 타입, 링크 타입, 액션 타입의 목록입니다. 이름은 영어이고, 뼈대는 공개 표준에서 빌렸습니다.
- **소스와 매핑.** 소스는 데이터를 읽어 오는 현실 시스템이나 파일입니다. 매핑은 소스 데이터셋의 컬럼을 객체 타입의 속성에 잇는 정의입니다.

## 구조

백엔드는 Go이고 `backend/`에 있습니다. 웹 UI는 같은 리포지토리의 `apps/web`에 있고 실행 파일에 포함됩니다([결정 기록](docs/design-docs/adr/0035-web-ui-in-apps-web-embedded-in-the-program.md)). 웹 UI는 공개된 REST API만 부르는 임시 화면입니다. 클로즈드 베타까지 기능을 눌러 보는 용도이고, 제품의 화면은 따로 만들 계획입니다. 코드는 유닛으로 나뉩니다. 유닛이 무엇을 import할 수 있는지는 설정 파일이 정하고 구조 검사가 강제합니다. 서드파티 의존성은 최소로 둡니다. 백엔드의 서드파티 모듈은 PostgreSQL 드라이버 하나이고, 웹 UI의 런타임 의존성은 React와 Base UI입니다. 유닛과 의존 방향은 [ARCHITECTURE.md](ARCHITECTURE.md)에 있습니다.

## 로드맵

날짜는 정하지 않고 순서만 둡니다. 지금은 첫 클로즈드 베타(`v0.1.0-beta.2`)를 실제 소스에 붙여 쓰면서, 막힌 것을 풀고 정리하고 있습니다.

1. **알파 1.** 파일 소스 하나에서 KG를 만들고 `find`, `get`, `neighbors`로 읽습니다. 끝났습니다.
2. **클로즈드 베타.** 서버가 실제 소스(HTTP, PostgreSQL)를 읽어 KG를 만들고 고치는 것까지 확인합니다. 표준 타입에 조직의 속성을 추가할 수 있습니다. 바꾼 정의는 서버를 다시 시작하지 않고 반영되며, 이전 정의로 되돌릴 수 있습니다. 인터넷이 없는 Kubernetes 클러스터에 서버 한 대로 설치합니다. 첫 클로즈드 베타를 냈습니다.
3. **오픈 베타.** 운영 환경에 나갈 수 있는 수준을 목표로 합니다. 시크릿과 암호화, 정의의 버전 관리, 자체 운영, 스토리지의 운영 수준을 갖춥니다.
4. **정식.**

SQL 질의, 정의의 브랜치와 권한, 관측성 같은 나머지 기능의 순서는 클로즈드 베타의 결과를 보고 정합니다. 업무를 프로세스로 정의해 에이전트에게 위임하는 일(E2E 프로세스 관리)과 에이전트의 툴 호출을 통제하는 MCP 게이트웨이는 프락시움의 범위가 아닙니다. 그런 제품은 프락시움의 KG를 REST와 읽기 전용 MCP로 읽어 씁니다. 자세한 순서는 [계획](docs/exec-plans/active/plan.md)과 [제품 설계 개요](docs/design-docs/product-design.md)에 있습니다.

## 이 리포지토리의 작업 방식

코드는 코딩 에이전트가 작성합니다. 에이전트가 방향을 잃지 않도록 규칙을 말이 아니라 검사로 강제합니다. 대상은 의존 방향, 문서가 가리키는 경로와 명령, 테스트 약화 금지(테스트를 고쳐서 통과시키지 못하게 함), 기술 부채의 기한입니다. 변경은 풀 리퀘스트로만 반영하고, 검사 `gate`가 통과해야 병합합니다. 에이전트용 안내는 [AGENTS.md](AGENTS.md), 검사의 사용법은 [품질 하네스](docs/design-docs/harness-guide.md), 결정의 이유는 [결정 기록](docs/design-docs/adr)에 있습니다.

소스에서 빌드하려면 Go 1.27.4 이상, Node.js 22.12 이상, pnpm이 필요합니다. 웹 UI까지 담긴 실행 파일은 이렇게 만듭니다.

```
pnpm install --frozen-lockfile
scripts/build-with-web.sh dist/praxium
```

검사는 `scripts/with-postgres.sh pnpm check`로 실행합니다. 일부 Go 테스트가 PostgreSQL 18을 쓰며, 이 스크립트가 일회용 서버를 띄웠다가 끝나면 지웁니다. 서버 프로그램이 PATH에 없으면 `PG_BIN`에 18의 `bin` 폴더를 주세요.

## 기여, 지원, 보안

- **기여.** 환영합니다. 절차는 [CONTRIBUTING.md](CONTRIBUTING.md)에, 함께 일하는 방식은 [행동 강령](CODE_OF_CONDUCT.md)에 있습니다. 기능을 더하거나 동작을 바꾸는 변경은 이슈로 먼저 의견을 나눠 주세요. 기여자 확인은 개발자 원천 증명(DCO) 방식을 쓸 예정이며 아직 검사하지 않습니다.
- **지원.** 최선 노력으로 합니다. 응답 시간은 약속하지 않습니다.
- **보안.** 취약점은 공개 이슈로 올리지 마세요. GitHub의 비공개 취약점 신고로 알려 주세요. 방법은 [SECURITY.md](SECURITY.md)에 있습니다.

## 라이선스와 상표

Apache License 2.0([LICENSE](LICENSE))입니다. 함께 나가는 제3자 구성요소는 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)에 있습니다. 라이선스는 코드의 사용을 허락하지만, 프락시움이라는 이름과 로고를 쓸 권한을 주지는 않습니다.

이름은 실천과 행동을 뜻하는 그리스어에서 온 praxis에서 땄습니다. 프락시움은 독립된 제품이고 다른 제품에 의존하지 않습니다.

문서 전체는 [색인](docs/index.md)에서 찾을 수 있습니다.
