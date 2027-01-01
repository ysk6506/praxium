---
title: 정의 이력과 프로그램 업그레이드·다운그레이드 — 리버트, 재시작 없는 반영, 업그레이드와 다운그레이드 순서
kind: guide
status: active
follows:
  - docs/design-docs/adr/0162-reflection-without-a-restart-the-mark-the-period-the-reload-and-the-status.md
  - docs/design-docs/adr/0163-definitions-history-revert-removal-of-unused-properties-and-what-a-deprecated-one-shows.md
  - docs/design-docs/adr/0164-taking-a-kg-back-to-the-definitions-of-an-older-program-and-the-records-of-the-releases.md
covers:
  - backend/cmd/praxium/defcmd.go
  - backend/cmd/praxium/defhistory.go
  - backend/cmd/praxium/defrevert.go
  - backend/cmd/praxium/reloadcli.go
  - backend/cmd/praxium/accept.go
  - backend/cmd/praxium/compat.go
  - backend/internal/httpapi/handlers_serverinfo.go
---
# 정의 이력과 프로그램 업그레이드·다운그레이드

이 문서는 운영자가 하는 순서대로 세 가지를 설명해요. 조직 속성, 소스, 매핑을 바꾸고 되돌리는 방법, 서버가 그 변경을 재시작 없이 반영하는 방식, 프로그램을 업그레이드하고 다운그레이드하는 방법이에요. 조직 속성 파일의 형식과 속성을 바꾸는 규칙은 [조직 속성](org-model.md)에 있어요. 이렇게 정한 이유는 ADR-0162, ADR-0163, ADR-0164와 [KG와 정의 세트](../design-docs/definitions-on-kg.md)에 있어요. 아래 출력은 이 버전의 실행 파일로 직접 실행해 얻은 것이에요. 이름, 번호, 시각은 실행한 값 그대로이고 자산 대장은 지어낸 것이에요. 출력 메시지는 영어예요.

## 1. 알아 둘 것

- 정의(조직 속성, 소스, 매핑)를 바꿀 때마다 **정의 세트** `D-1`, `D-2`, …가 하나씩 생겨요. `model apply`, `ingest import`, `ingest run -data-dir`, `definitions revert`가 모두 새 세트를 만들어요. 세트는 지워지지 않아요.
- 서버(`api serve -store postgres -store-data-dir`)는 최신 정의 세트를 재시작 없이 반영해요(3절). KG에는 서버가 쓰고 있는 정의 세트를 기준으로 값을 기록해요.
- 리버트는 되감기가 아니라 **이전 세트의 내용으로 새 세트를 만드는 일**이에요(2절).
- 프로그램을 업그레이드하기 전에 PostgreSQL을 백업하고, 새 버전에서 다운그레이드할 수 있는지 `praxium version --compat`으로 확인해요(4절).

| 하려는 일 | 명령 | 절 |
|---|---|---|
| 세트 목록을 본다 | `praxium definitions history -data-dir <폴더>` | 2.1 |
| 이전 세트의 내용으로 되돌린다 | `praxium definitions revert -to D-N -data-dir <폴더>` (`-dry-run`으로 먼저 확인한다) | 2.2 |
| 서버가 어느 세트를 쓰고 있는지 본다 | `praxium definitions status --endpoint <서버>` | 3.2 |
| 업그레이드한 버전에서 이전 버전으로 다운그레이드할 수 있는지 본다 | `praxium version --compat` | 4.1 |
| 이전 버전으로 다운그레이드한 서버가 KG에 다시 쓰게 한다 | `praxium kg definitions accept --endpoint <서버>` | 4.3 |

## 2. 정의의 이력과 리버트

### 2.1 이력

```
$ praxium definitions history -data-dir data
D-4    2026-12-03T20:37:52Z  99b8c39c  import    P-8b18755c7be72a64 cli  praxium ingest run
D-3    2026-12-03T20:37:52Z  1d8eb341  change    P-00b329b93873295c cli  비용 센터 추가
D-2    2026-12-03T20:37:48Z  223f7eb7  import    P-29036645b1f8dc84 cli  praxium ingest run
D-1    2026-12-03T20:37:48Z  effd7c6b  change    P-1586ef1dd634908f cli  관리 부서와 도입 연도 추가
```

새 세트부터 차례로 나와요. 컬럼은 세트 번호, 시각(UTC), 해시 앞 8자, 만든 방법(`change`는 `model apply`, `import`는 `ingest import`와 `ingest run`, `restore`는 리버트), 제안 번호, 만든 주체, 메시지예요. `-limit N`으로 개수를 줄이고(기본 20) `--json`도 있어요. 폴더를 잠그지 않으므로 서버가 실행 중이어도 돼요. 위의 D-4는 소스에 컬럼 하나(`cost_center`)를 추가하고, 그 컬럼을 새 속성 `org.cost_center`에 연결하도록 매핑을 바꾼 세트예요. 이 컬럼 추가가 잘못이었다고 해 봐요.

화면이나 스크립트는 같은 이력을 REST로 읽어요. `GET /v1/definition-items/{item_id}/revisions`는 항목 하나의 개정을 새것부터 주고(`current`가 지금 서버가 쓰는 개정), `GET /v1/definition-items/{item_id}/revisions/{revision}`은 그 개정의 본문을, `GET /v1/definition-items/{item_id}/diff?from=1&to=2`는 두 개정에서 달라진 값을 JSON Pointer로 알려 줘요(`to`를 빼면 지금 개정과 비교해요). 항목 ID는 소스와 매핑은 목록에서, 나머지는 `ob.`(목표), `al.`(알림 규칙), `ed.`(간선 정의), `sq.`(저장한 질의), `ov.`(타입 오버레이) 뒤에 이름을 붙여 만들어요. 지워진 항목도 이력이 남아요.

목표, 알림 규칙, 간선 정의, 타입 오버레이는 `POST /v1/objectives`, `PUT /v1/objectives/{id}`처럼 라우트로 쓰고, 저장하기 전에 `POST /v1/objectives:validate`로 검사해요(문제마다 필드 위치와 코드가 있어요). 쓰기는 저장한 질의처럼 브랜치와 제안을 라우트가 만들고, 승인할 수 있는 호출자면 바로 병합돼요(201 또는 200). 아니면 검토를 기다려요(202, `Location`이 제안이에요). 읽을 때 받은 `ETag`를 바꾸기와 지우기의 `If-Match`에 그대로 보내요. 폼에 쓸 스키마와 값의 목록은 계약의 `ObjectiveBody` 같은 스키마와 `GET /v1/catalog/{이름}`에 있어요.

### 2.2 리버트

먼저 `-dry-run`으로 무엇이 바뀌는지 확인해요. 아무것도 저장하지 않고 잠금도 잡지 않아요.

```
$ praxium definitions revert -to D-3 -data-dir data -dry-run
revert to D-3 (scope all, head D-4): 2 item(s) change
  modify  source        src_asset_ledger
  modify  mapping       src_asset_ledger
dry run: nothing was stored; the revert would make D-5
```

D-3에는 속성 `org.cost_center`가 있지만, 소스와 매핑은 아직 그 속성을 쓰기 전이에요. 소스와 매핑 두 항목이 D-3의 것으로 돌아가요. 이대로 저장해요.

```
$ praxium definitions revert -to D-3 -data-dir data -m "비용 센터 컬럼을 쓰지 않기로 함"
revert to D-3 (scope all, head D-4): 2 item(s) change
  modify  source        src_asset_ledger
  modify  mapping       src_asset_ledger
stored D-5 (1d8eb341) by proposal P-aeeedde07f4061c5: the content of D-3
A running praxium reads the definitions when it starts: start praxium local or api serve again for the change to show.
$ praxium definitions history -data-dir data
D-5    2026-12-03T20:37:55Z  1d8eb341  restore   P-aeeedde07f4061c5 cli  비용 센터 컬럼을 쓰지 않기로 함  (brings back D-3)
D-4    2026-12-03T20:37:52Z  99b8c39c  import    P-8b18755c7be72a64 cli  praxium ingest run
D-3    2026-12-03T20:37:52Z  1d8eb341  change    P-00b329b93873295c cli  비용 센터 추가
D-2    2026-12-03T20:37:48Z  223f7eb7  import    P-29036645b1f8dc84 cli  praxium ingest run
D-1    2026-12-03T20:37:48Z  effd7c6b  change    P-1586ef1dd634908f cli  관리 부서와 도입 연도 추가
```

- **D-5가 새로 생겼고 D-4는 그대로예요.** D-5의 해시는 D-3과 같아요(내용이 같아요). 리버트를 다시 되돌리려면 `-to D-4`로 같은 방법을 써요. 그러면 D-4의 내용이 돌아와요.
- **`-scope all`(기본)은 조직 속성, 소스, 매핑을 모두 되돌려요.** `-scope org`는 조직 속성만 되돌리고 소스와 매핑은 최신 정의 세트의 것을 그대로 둬요.
- **바뀔 것이 없으면 아무것도 쓰지 않고 끝나요**(종료 코드 0). 거절되면 1, 명령줄이 틀리면 2예요.
- **`model apply`처럼, 폴더를 연 다른 praxium이 있으면 거절해요**(`local`, `api serve -store file`, `ingest run`). `-store postgres` 서버는 폴더를 잠그지 않아요.
- 리버트는 정의만 되돌려요. KG의 값은 다음 수집 실행이 다시 계산해요. 정의가 바뀌었으므로 그 실행은 KG 전체를 재계산해요. 서버에서는 안전장치 `definitions_changed`로 멈추므로 `accept`로 승인해야 해요(명령줄 실행은 멈추지 않고 `note:` 줄로 알려요). 매핑에서 빠진 속성은 재계산한 행에서 값이 없어지고, 이전 값은 이력에 남아요. 객체의 id는 그대로예요.

**조직 속성은 값이 쓰였는지에 따라 조정해요.** 매핑이 한 번이라도 쓴 속성은 값이 쌓여 있어서 지우지 않기 때문이에요. D-2로 되돌리는 미리 보기가 그 예예요. D-2에는 `org.cost_center`가 없지만 D-4의 매핑이 그 속성을 썼어요.

```
$ praxium definitions revert -to D-2 -data-dir data -dry-run
revert to D-2 (scope all, head D-4): 3 item(s) change
  modify  source        src_asset_ledger
  modify  mapping       src_asset_ledger
  modify  type_overlay  PhysicalServer
organization properties
  deprecated  PhysicalServer org.cost_center: the set did not have it and a mapping has used it, so it stays, deprecated; its values stay in the history
dry run: nothing was stored; the revert would make D-5
```

| 되돌리는 세트와 지금의 차이 | 결과 |
|---|---|
| 되돌리는 세트에 없던 속성, 어떤 세트의 매핑도 쓴 적이 없음 | 지워요. 이름은 다시 쓸 수 있지만 번호와 id는 다시 주지 않아요 |
| 되돌리는 세트에 없던 속성, 매핑이 쓴 적이 있음 | 폐기(`deprecated`)로 표시해 남겨요. 값은 이력에 있고 객체 상세에 "폐기됨"으로 보여요 |
| 되돌리는 세트에는 있었지만 그 뒤에 지워진 속성 | 같은 id와 번호로 돌아와요. 지금 같은 이름의 다른 속성이 있으면 그 속성을 유지해요 |
| 되돌리는 방향이 호환성을 깨는 변경(열거 값 제거, 민감 등급 낮춤) | 지금 것을 유지하고 출력에서 그 사실을 알려요 |

되돌리는 세트의 매핑이, 리버트 뒤에 폐기 상태로 남을 속성을 쓰면 거절해요. 먼저 그 속성에 `status: active`를 준 `model apply`로 속성을 다시 활성화한 뒤 다시 해요. `-scope org`는 최신 정의 세트의 매핑을 그대로 둬요. 그래서 리버트로 폐기될 속성을 그 매핑이 쓰고 있으면 거절해요. 오류 메시지가 이유와 해결 방법을 알려 줘요(`-scope all`로 매핑도 함께 되돌리거나, `ingest import`로 매핑을 먼저 고쳐요).

### 2.3 서버에 반영하기

리버트는 정의 폴더에 새 세트를 쓰기만 해요. 서버가 그 폴더를 맡고 있으면 `definitions revert -data-dir`는 쓰지 않고 거절해요(ADR-0252). 서버에는 REST로 `POST /v1/definition-sets/{N}/restores`를 `editor` 역할의 토큰으로 보내요. 그러면 되돌리는 변경도 제안이 되어 등급을 매기고 승인을 거쳐요. 서버를 멈춘 폴더나 서버가 없는 기계에서는 명령이 폴더에 바로 쓰고, 그렇게 썼다고 말하고 감사 기록에 남겨요. `-store postgres` 서버는 `-definitions-poll`(기본 10초) 안에 최신 정의 세트를 반영해요(3절). `praxium local`과 `api serve -store file`은 시작할 때 한 번만 읽으므로 재시작해야 해요.

## 3. 서버가 재시작 없이 반영하는 것

### 3.1 무엇을 언제 반영하나

- **최신 정의 세트.** 조직 속성, 소스, 매핑이에요. 서버는 `-definitions-poll`마다 최신 정의 세트가 바뀌었는지 확인해요(0이면 주기 확인을 끄고 반영 요청만 받아요). 바뀌었으면 읽어서 검사한 뒤, 쓰고 있는 정의 세트를 바꿔요. 새 세트를 적용한 뒤의 요청에는 새 모델로 응답해요. 서버가 시작할 때도 최신 정의 세트를 반영해요.
- **시크릿.** 필요할 때마다 새로 읽으므로, 추가하거나 바꾼 값이 다음 실행부터 쓰여요.
- **진행 중인 실행.** 시작할 때 잡은 세트로 끝까지 실행해요. 그 KG는 실행이 끝난 뒤 다음 주기에 새 세트로 바뀌어요. 그동안 상태는 `follow_pending`이에요.
- **깨진 정의.** 최신 정의 세트를 읽거나 검사하지 못해도(깨진 파일, 표준 모델과 합쳐지지 않는 정의) 서버는 멈추지 않아요. 이전 세트로 계속 동작하고, 상태와 헬스 상태(`/v1/health/ready`의 `definitions`)가 이유를 알려요.
- **KG의 저장 구조.** 새 속성은 KG에 추가돼요(추가만 해요). 속성을 지워도 값은 남아요.

**정의에서 소스를 빼도 그 소스가 준 객체는 지워지지 않아요(ADR-0266).** 빠진 소스의 레코드는 마지막으로 준 그대로 KG에 남고, 객체를 정하는 계산에도 계속 쓰여요. 서버는 그 레코드를 다시 읽을 수 없으므로 그것이 서 있는 객체는 그대로 두고, 다른 소스의 레코드가 같은 키를 주면 그 객체에 이어져요. 다만 빠진 소스의 레코드만 만들던 링크는 다음 계산에서 닫힐 수 있어요. 정의 파일을 잘못 고치거나 다른 데이터 폴더를 읽어서 수집해 둔 것이 지워지는 일을 막으려는 거예요. 소스를 정말로 없애고 그 레코드를 모두 닫는 기능은 아직 없어요.

### 3.2 반영을 요청하고 상태를 본다

서버가 도는 폴더는 `-data-dir`로 바로 쓸 수 없어요(ADR-0252). `-data-dir` 없이 `-endpoint`(와 `-token`)를 주면 `model apply`와 `ingest import`는 변경을 제안으로 서버에 보내고, 병합되면 서버가 `-definitions-poll` 안에 반영해요. `-data-dir`과 `-endpoint`를 함께 주는 것은 서버가 그 폴더를 맡고 있지 않을 때(서버가 같은 폴더를 다른 기계에서 읽을 때)뿐이에요. 그때는 폴더에 쓴 뒤 서버에 즉시 반영을 요청하고(`operator` 역할) 서버가 쓰고 있는 정의 세트를 출력해요.

```
$ praxium definitions status
the server holds D-5 (1d8eb341), the head of the definitions
KG main writes with D-5 from change 5: followed
$ praxium model apply -file org-model-4.json -m "유지보수 계약 번호 추가" -endpoint http://127.0.0.1:36407 -token $TOKEN
PhysicalServer: proposal P-000007 is merged, risk grade R1
$ praxium definitions status
the server holds D-6 (dffee24a), the head of the definitions
KG main writes with D-6 from change 5: followed
```

`definitions status`는 첫 줄에 서버가 쓰고 있는 세트와 그 세트가 최신인지를 보여 줘요. 그다음 KG마다 한 줄씩 어느 세트로 쓰는지(`from change N`은 그 변경 번호부터라는 뜻), 상태와 이유를 보여 줘요. 읽기 역할이 있으면 누구나 볼 수 있어요.

| 상태 | 뜻과 할 일 |
|---|---|
| `followed` | KG에 서버가 쓰고 있는 세트로 기록해요 |
| `follow_pending` | 서버가 더 새 세트를 쓰고 있고, KG는 바뀔 차례를 기다려요. 리스가 해제되고 다른 세트로 진행 중인 실행이 끝나면 자동으로 바뀌어요 |
| `server_behind` | KG가 서버가 쓰고 있는 세트보다 새 세트로 기록돼 있어요. 읽기는 되고 쓰기는 거절돼요. 프로그램을 다운그레이드했을 때 나와요(4.3) |
| `generator_ahead`, `generator_behind`, `not_additive` | KG를 열 수 없어요. 메시지가 이유를 알려요. 더 새 생성기로 만든 KG라면 업그레이드 전 백업을 복원해요 |

최신 정의 세트를 읽지 못하면 첫 줄의 `it read D-N and keeps the set it holds (코드: 이유)`나 `the head cannot be used`가 이유를 알려요. 정의를 고쳐 다시 `apply`하면 반영해요.

## 4. 프로그램 업그레이드와 다운그레이드

**한눈에 보는 순서.** 업그레이드는 아래 순서로 해요. 자세한 것은 이 절의 4.1에서 4.3이에요.

1. 릴리스 노트의 "업그레이드하는 사람이 할 일"을 읽어요.
2. PostgreSQL(필요하면 데이터 폴더와 마스터 키)을 백업해요. Kubernetes에서 베타 3 이하를 올리면 해시 키 파일도 먼저 만들어요(4.1의 5번).
3. 새 버전의 실행 파일로 `praxium version --compat`을 실행해 다운그레이드할 수 있는지 확인해요.
4. 같은 데이터베이스를 쓰는 서버를 모두 멈춘 뒤에 새 버전으로 띄워요. 옛 버전과 새 버전을 한 데이터베이스에 함께 두지 않아요(새 버전이 올린 형식은 옛 버전이 열지 못할 수 있어요). 쿠버네티스는 [설치 안내서](install-on-kubernetes.md) 7절의 순서대로 해요.
5. `GET /v1/server-info`로 서버가 쓰는 번호를 확인하고(4.2), 계산 규칙 번호가 바뀌었으면 소스마다 첫 실행을 `accept`로 다시 시작해요.
6. 문제가 있으면 4.3의 다운그레이드를 따라요. `needs the backup`인 버전은 백업을 복원하는 길뿐이에요.

### 4.1 업그레이드 전

1. **릴리스 노트에서 업그레이드할 때 할 일을 적은 절을 읽어요.** 버전마다 계산 규칙 번호, 생성기 번호, 새 마이그레이션, 알파 버전에서 업그레이드할 때의 주의 사항이 있어요.
2. **PostgreSQL을 백업해요**(데이터 폴더와 마스터 키도 설치 안내서 7절대로). 서버는 시작할 때 저장소를 새 버전에 맞게 업그레이드해요. 업그레이드한 뒤에는 이전 버전이 그 데이터베이스를 열지 못할 수 있어요.
3. **새 버전의 실행 파일로 `praxium version --compat`을 실행해요.** 데이터베이스에 접속하지 않고, 새 버전에서 이전 버전들로 다운그레이드할 수 있는지 알려 줘요. 릴리스 노트에도 바로 이전 버전에 대한 줄이 있어요. `numbers`는 계산 규칙 번호(`computation_rules`)와 이 실행 파일에 든 마이그레이션 수(`migrations`)예요. 이전 버전과 다른 번호는 줄마다 `other numbers that differ`로 나와요. 계산 규칙 번호가 다르면 소스마다 첫 실행이 KG 전체를 다시 계산해요(4.2).

```
$ praxium version --compat
praxium dev
formats:         definitions_file 1, generator 16, identity_file 1, journal 1, secrets_file 1, storage 2
numbers:         computation_rules 5, migrations 23
standard model:  2d42f2f343d9316bd8711733bc54fa0da17512cdd92315f65841568f9d74a6bf
back to 0: needs the backup from before the upgrade (generator 15 -> 16)
back to 0.1.0-beta.2: needs the backup from before the upgrade (generator 15 -> 16)
                 other numbers that differ: computation_rules 4 -> 5, migrations 15 -> 23 (a computation_rules difference stops the first run of each source at the safeguard computation_rules_changed)
```

`formats`는 이 버전이 쓰는 파일과 저장소의 형식 번호예요. 이전 버전마다 한 줄씩 나오고(`--json`도 있어요) 각 줄은 둘 중 하나예요.

| 줄 | 뜻 |
|---|---|
| `can go back` | 이전 버전이 업그레이드된 KG를 바로 읽어요. 쓰기는 `accept` 뒤에 돼요(4.3) |
| `needs the backup from before the upgrade (…)` | 다운그레이드할 수 없어요. 괄호 안에 번호가 올라간 형식과 그 변화(`이름 이전 버전의 번호 -> 이 버전의 번호`)나 `standard_model`(표준 모델이 이전 버전의 것에 추가만 한 변경이 아님)이 나와요. 다운그레이드하려면 업그레이드 전 백업을 복원해요 |

판정은 프로그램이 자동으로 해요. 이 버전의 형식 번호 중 하나라도 이전 버전보다 크거나, 표준 모델이 이전 버전의 것에 추가만 한 변경이 아니면 백업이 필요해요. 기록이 없는 버전(알파)은 판정할 수 없으니 릴리스 노트에 직접 적은 줄을 따라요. 위의 `0`은 기록의 시작점(이 버전의 표준 모델)이에요. 이 버전부터 릴리스마다 `backend/internal/pgschema/testdata/released`에 그 버전의 기록이 추가돼요. 그래서 다음 버전의 `--compat`이 이 버전에 대한 줄을 보여 줘요.

4. **서버가 쓸 수 있는 임시 폴더가 있는지 봐요.** 이 버전부터 소스 수집을 켠 서버는 시작할 때 임시 폴더(`/tmp`, 또는 `TMPDIR`)에 쓸 수 있어야 해요. 쓸 수 없으면 폴더 이름과 이유와 매니페스트에 넣을 `emptyDir` 몇 줄을 알리고 시작하지 않아요(ADR-0238). 이 저장소의 Kubernetes 매니페스트는 이미 `/tmp`에 `emptyDir`을 마운트해요. 자기 매니페스트를 쓰는 사람은 [Kubernetes에 설치하기](install-on-kubernetes.md) 7절의 줄을 더해요.
5. **Kubernetes에서 베타 3 이하를 올리면 먼저 해시 키 파일을 만들어요.** 새 매니페스트는 서버에 해시 키 파일(`-hash-key-file`)을 주고 Secret `praxium-hash-key`에서 읽어요. `praxium secret keygen -hash-key-file deploy/kubernetes/base/secrets/hash.key`로 한 번 만들고(출력에 키는 나오지 않아요) 마스터 키와 같은 곳에 백업한 뒤에 `kubectl apply -k`를 해요. 파일이 없으면 `kubectl apply -k`가 먼저 실패해요. 키 없이 서버가 떠서 새 KG의 첫 수집이 `secret_hash_key_missing`으로 멈추는 일을 막으려는 거예요([Kubernetes에 설치하기](install-on-kubernetes.md) 2절, 7절, ADR-0248). 자기 매니페스트를 쓰는 사람은 서버가 읽는 곳이 파드가 다시 떠도 남고 서버 사용자만 읽을 수 있는 파일을 `-hash-key-file`로 줘요. 이미 데이터가 든 KG는 올려도 해시가 바뀌지 않아서 이 일 말고 미리 할 일은 없어요.

### 4.2 업그레이드한 뒤

순서대로 해요. 업그레이드 통합 테스트가 이 순서를 지켜요(직전 릴리스가 남긴 데이터베이스를 지금 서버가 올려요).

1. **서버를 새 버전으로 시작해요.** 서버가 시작하면서 남은 마이그레이션을 적용하고, KG의 저장 구조에 새 버전의 내용을 추가하고, KG에 표준 모델에서 추가된 내용을 반영해요. 이전 생성기로 만든 KG마다 로그에 경고가 한 줄 남아요(이후로는 이전 생성기의 빌드가 이 KG를 열지 못해요).
2. **읽기가 이전과 같은지 봐요.** 이전 버전이 쓴 객체와 링크를 그대로 읽어요.
3. **소스마다 첫 실행을 해요.** 소스 사이에서 값을 고르는 계산 규칙의 번호가 이전 버전과 다르면, 첫 실행이 KG 전체를 재계산하고 서버에서는 `computation_rules_changed`로 멈춰요. 확인한 뒤 `accept`에 그 이유를 주어 다시 시작해요([서버 운영하기](operate-the-server.md) 7절). 어떤 번호여야 하는지는 릴리스 노트에 있어요.
4. **객체 식별을 KG마다 한 번 전체 계산해요(베타 3 이하에서 올릴 때, ADR-0266).** 예전 버전은 레코드를 읽은 순서에 따라 같은 것이 두 객체로 남을 수 있었어요. 새 버전은 업그레이드 뒤에 데이터가 들어 있던 KG를 한 번 통째로 계산해요. 서버는 시작할 때 소스 실행을 기다리지 않고 하고, 서버 없이 명령줄만 쓰면 그 KG의 첫 실행이 해요. 미리 할 일은 없지만 데이터가 많으면 이번 계산은 보통 실행보다 오래 걸려요.
   - **합쳐지는 것.** 레코드의 키로 같은 것이라고 이어지고 강한 값(예: 일련번호)이 서로 어긋나지 않는 객체들이 합쳐져요. 예전에 `identity_conflict`로 알리고 따로 둔 것이 여기에 들 수 있어요. 부모가 합쳐지면 같은 키의 자식도 합쳐져요. 값이 어긋나면 따로 둬요.
   - **나뉘는 것.** 예전 버전이 한 객체로 두었어도 강한 값이 서로 어긋나는 것(예: 같은 UUID를 가진, 일련번호가 다른 두 서버)은 둘로 나뉘어요. 나뉜 것은 식별 이력에 `split` 사건(`cause`는 `upgrade`)으로 남아요.
   - **확인.** 서버 로그에 `praxium computed a KG anew after the upgrade`와 합친 수(`objects_merged`), 나눈 수(`objects_split`), 합친 자식 수(`children_merged`)가 한 줄 남아요(명령줄 실행은 `upgrade objects_merged=… objects_split=… children_merged=…` 줄). API에서는 그 계산을 한 실행을 `GET /v1/sync-runs/{id}`로 읽으면 `upgrade`에 `merged`, `split`, `children`이 나와요(다른 실행은 `null`). 합쳐진 객체는 식별 이력(`GET /v1/kgs/{kg}/identity-events?filter[cause][equals]=upgrade`)에서 확인해요. 사건의 `absorbed_keys`는 흡수된 객체가 갖고 있던 키예요. 옛 객체 ID로 읽으면 살아남은 객체를 따라가요.
   - **잘못 합쳐졌으면** 그 두 객체를 `different`로 정해요([서버 운영하기](operate-the-server.md)의 중복 결정). 다만 한쪽에 남는 레코드가 두 객체의 키를 함께 주는 레코드뿐이면 그 레코드는 한쪽에만 붙어요. 그때는 두 객체로 다시 나뉘지 않을 수 있으니 소스의 레코드를 먼저 바로잡아요.
5. **이력 정리가 시작돼요(이 기능이 들어간 버전으로 올릴 때).** 새 버전의 서버는 시작하고 10분 뒤부터 기본 기간(과거 이력과 변경 기록 365일, 가벼운 변경 기록 7일)보다 오래된 이력과 변경 기록을 지워요. 업그레이드 직후 첫 순회에서 지워지고 되돌릴 수 없어요. 지우기 전에 백업을 받았는지 확인하고, 더 오래 두려면 `-history-retention-days`와 `-light-change-retention-days`를 크게 주거나 `0`(지우지 않음)으로 줘요([서버 운영하기](operate-the-server.md)의 "오래된 이력 지우기"). 지운 시점보다 앞의 `change_seq`나 버전으로 읽으면 410 `stale.history_expired`로 바뀌고(전에는 `stale.min_seq_not_reached`나 `stale.since_too_old`), `GET /v1/server-info`의 `history_retention`에서 상태를 봐요.
6. **새 기능은 그 뒤에 켜요.** 예를 들어 오버레이에서 속성의 `scope_key`를 켜면 객체 조건으로 권한을 가르는 호출자용 스키마가 만들어져요.
7. **KG의 해시 키를 옮겨요(ADR-0244).** 업그레이드해도 이미 데이터가 든 KG는 기밀 값의 해시에 공개된 고정 키(1판)를 계속 써요. 그래서 아무 값도 바뀌지 않고 실행도 변경을 보지 않지만, 프로그램을 가진 사람이면 해시만 보고 값을 짐작해 맞춰 볼 수 있는 상태가 옮기기 전까지 남아요. 서버는 시작할 때 이런 KG가 있으면 경고를 한 줄 남기고(KG 이름과 할 일이 들어 있어요), `GET /v1/server-info`의 `ingest_hash_key.legacy_kgs`에 목록을 보여 줘요. 옮기는 순서는 이래요.
   1. 그 KG에 붙은 소스의 실행을 멈춰요(예약 실행, 웹훅, 스트림 포함). 열린 실행이 있으면 명령이 거절해요.
   2. `praxium ingest rekey -store-dsn-file <파일> -kg <이름>`을 해요. 설치의 키 파일(`<설치 토큰>.hash.key`, 기본은 사용자 설정 폴더의 `praxium/keys/`, `-hash-key-file`로 바꿔요)이 없으면 이때 만들어요. Kubernetes에는 사용자 설정 폴더가 없어서 서버와 같은 파일을 `-hash-key-file`로 줘요(5절). 기밀 값이 든 행만 새 해시로 다시 쓰고, 값이 바뀐 것으로 보이지 않으며 변경을 따르는 프로그램에도 알리지 않아요. 두 번 해도 같고, 끊기면 다시 하면 이어서 해요.
   3. **키 파일을 백업해요.** 잃으면 옮긴 KG를 읽어 들일 수 없어요. 서버와 명령줄이 같은 파일을 보도록 `-hash-key-file`을 같게 줘요.
   4. 소스의 실행을 다시 켜요. `server-info`의 목록에서 그 KG가 빠졌는지 봐요.
   옮기기 전 백업을 옮긴 뒤의 KG에 복원하는 일은 안 돼요(해시가 맞지 않아 멈춰요). 그 경우는 옛 키로 복원한 뒤 다시 옮겨요.

- **업그레이드가 됐는지 확인해요.** 운영자나 관리자의 토큰으로 `GET /v1/server-info`를 불러요(읽기만 하고 아무것도 바꾸지 않아요). `migrations`(`build`는 실행 파일에 든 수, `applied`는 데이터베이스에 적용된 수), `storage_format`(`build`와 `stored`), `computation_rules.build`, `query_schema_generator`(`build`와 KG마다의 `generator`)가 나와요. `build`와 데이터베이스 쪽 값이 같으면 업그레이드가 끝난 거예요. `praxium version --compat`의 `numbers`와 같은 번호를 실행 중인 서버에서 읽는 거예요. PostgreSQL이 아닌 저장소(`store`가 `memory`나 `file`)에는 데이터베이스 쪽 값(`applied`, `stored`)이 `null`이에요.

### 4.3 다운그레이드

`can go back`인 버전으로 다운그레이드할 때예요.

1. 이전 버전의 실행 파일(이미지)로 서버를 바꿔 실행해요. KG의 저장 구조는 이전 버전의 모델을 포함하므로 **읽기는 바로 돼요**(이전 버전이 모르는 속성 번호의 값은 건너뛰어요). 쓰기는 `server_behind`로 거절되고, 메시지가 다음에 실행할 명령을 알려 줘요.
2. 미리 보기를 실행해요. 이전 버전이 모르는 속성 번호와, 그 값을 가진 객체 수가 나와요. 행이 200만 개를 넘는 테이블은 샘플로 센 추정치라서 `estimated`라고 표시해요.
3. `accept`로 KG가 쓰는 정의를 이 서버의 정의로 되돌려요(`operator`). 서버는 KG의 리스를 잠깐 잡고 기록 한 줄을 써요. KG의 저장 구조와 값은 건드리지 않아요(질의 스키마만 서버의 모델로 다시 만들어요). 리스가 이미 잡혀 있으면 거절하고 아무것도 쓰지 않아요.

아래는 이전 데이터 폴더(D-2까지 있는 사본)로 실행한 서버에서 같은 상태를 만들어 실행한 결과예요. 실제로 다운그레이드하면 서버가 쓰는 정의 세트가 이전 버전의 모델로 정해지므로, 같은 이유로 `server_behind`가 돼요.

```
$ praxium definitions status
the server holds D-2 (223f7eb7), the head of the definitions
KG main writes with D-6 from change 5: server_behind (the KG kg-4214fa77f12b87a8 writes with definitions ahead of the server (D-6, another model; the server holds D-2); reads go on, and this server does not write to it until it holds those definitions)
$ praxium kg definitions accept --dry-run
KG kg-4214fa77f12b87a8: the server is behind the definitions the KG writes with; an acceptance takes the KG back to the server's (dry run, nothing written).
  the KG wrote with   D-6 (model a62b264e58b2, standard model 2d42f2f343d9)
  the server holds    D-2 (model 8a180c961365, standard model 2d42f2f343d9)
  the next run leaves these values out of the rows of now (they stay in the history):
    PhysicalServer (type 45): attributes 100002, 100003; 3 objects have a value now
Run it again without -dry-run to take the KG back.
$ praxium kg definitions accept
KG kg-4214fa77f12b87a8: took back to the definitions of the server from change 5.
  the KG wrote with   D-6 (model a62b264e58b2, standard model 2d42f2f343d9)
  the server holds    D-2 (model 8a180c961365, standard model 2d42f2f343d9)
  the next run leaves these values out of the rows of now (they stay in the history):
    PhysicalServer (type 45): attributes 100002, 100003; 3 objects have a value now
The next run computes the whole KG again (the definitions changed: start it with the safeguard definitions_changed accepted). If a mapping uses an attribute the server's model has not, put the definitions back with praxium definitions revert.
$ praxium definitions status
the server holds D-2 (223f7eb7), the head of the definitions
KG main writes with D-2 from change 5: followed
```

- 속성 번호(`attr_no`)는 `praxium model show`가 속성 이름과 함께 보여 줘요. 값이 현재 행에서 빠지는 시점은 다음 실행이 재계산할 때예요. 값은 이력에 남고 객체의 id는 그대로예요.
- **다음 실행은 KG 전체를 계산하고 `definitions_changed`로 멈춰요.** 확인하고 승인해서 다시 시작해요.
- **매핑이 새 버전의 속성을 쓰고 있으면** 이전 버전의 서버는 그 매핑을 컴파일하지 못해요(서버는 시작을 거절하고, 이미 실행 중이면 수집 실행이 설정 실패로 끝나요). 메시지대로 `praxium definitions revert`로 정의를 업그레이드 전 세트로 되돌려요(2절).
- **다시 새 버전으로 업그레이드하면** 물리 구조가 이미 있으므로 KG가 쓰는 정의만 새 세트로 바뀌어요. 따로 할 일은 없어요.

**`needs the backup`인 버전으로는 다운그레이드할 수 없어요.** 이전 버전이 KG를 열지 못하므로 `accept`도 `generator_ahead`로 거절하고 백업 복원을 안내해요. 업그레이드 전에 받은 백업(PostgreSQL, 필요하면 데이터 폴더와 마스터 키)으로 복원해요. 업그레이드한 뒤에 쓴 데이터는 복원하면 사라져요.

## 5. Kubernetes에서

설치 안내서의 서버 파드(`praxium-0`)에서 쓰는 방법이에요. 정의를 바꾸는 명령은 서버가 폴더를 맡고 있어서 파드 안에서 `-data-dir`로는 거절되므로, 내 컴퓨터에서 서버에 제안으로 보내요(설치 안내서 6절). 읽기만 하는 `definitions history`는 파드 안에서 돼요.

```
praxium model apply -file ./org-model.json -m "유지보수 계약 번호 추가"   # 설치 안내서 5절의 포트 포워드와 토큰으로, 내 컴퓨터에서
kubectl -n praxium exec praxium-0 -- praxium definitions history -data-dir /var/lib/praxium
praxium definitions status
```

서버를 재시작하지 않아도 `-definitions-poll`(10초) 안에 반영돼요. 업그레이드 순서는 설치 안내서 7절과 이 문서의 4절에 있어요.

KG의 해시 키를 옮기는 4.2의 7번은 서버 파드에서 서버와 같은 키 파일(init 컨테이너가 Secret `praxium-hash-key`를 옮겨 놓은 `/run/praxium/key/hash.key`)로 해요. 그 KG의 실행을 멈춘 뒤에 해요.

```
kubectl -n praxium exec praxium-0 -- praxium ingest rekey -store-dsn-file /etc/praxium/db/dsn -kg main \
  -hash-key-file /run/praxium/key/hash.key
```

## 6. 지금의 한계

- 정의는 서버의 REST(제안, 승인, 병합)나 `praxium` 명령(`model apply`, `ingest import`, `definitions revert`)으로 바꿔요. 서버가 도는 폴더에는 명령이 직접 쓰지 않고 서버에 제안으로 보내요(ADR-0252). 서버 없이 폴더에 바로 쓰는 명령은 제안을 한 번에 끝내고 기록에 `solo`가 남아요.
- 다운그레이드는 PostgreSQL의 KG에서만 돼요. 서버를 여러 대 두었을 때 더 새 버전의 서버가 남아 있는지는 검사하지 않아요.
- 값이 현재 행에서 빠지는 객체 수는, 행이 200만 개를 넘는 테이블에서는 추정치예요.
- 소스를 없애고 그 소스의 레코드를 모두 닫는 기능은 없어요(3.1).
