---
title: 정의의 이력과 프로그램 올리기·내리기 — 리버트, 다시 시작 없는 반영, 판을 올리고 내리는 순서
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
---
# 정의의 이력과 프로그램 올리기·내리기

조직 속성, 소스, 매핑을 바꾸고 되돌리는 일, 서버가 그 변경을 다시 시작 없이 따라가는 일, 프로그램의 판을 올리고 내리는 일을 운영자가 하는 순서로 적어요. 조직 속성 파일의 모양과 속성을 바꾸는 규칙은 [조직 속성](org-model.md)에 있어요. 왜 이렇게 정했는지는 ADR-0162, ADR-0163, ADR-0164와 [KG가 정의 세트를 따라간다](../design-docs/definitions-on-kg.md)에 있어요. 아래 출력은 이 버전의 실행 파일로 직접 돌려 얻은 것이에요. 이름, 번호, 시각은 돌린 값 그대로이고 자산 대장은 지어낸 것이에요. 출력의 문장은 영어예요.

## 1. 알아 둘 것

- 정의(조직 속성, 소스, 매핑)를 바꿀 때마다 **정의 세트** `D-1`, `D-2`, …가 하나씩 생겨요. `model apply`, `ingest import`, `ingest run -data-dir`, `definitions revert`가 모두 새 세트를 만들어요. 세트는 지워지지 않아요.
- 서버(`api serve -store postgres -store-data-dir`)는 가장 새 세트(머리)를 다시 시작하지 않고 따라가요(3절). KG는 서버가 든 세트로 쓰여요.
- 리버트는 되감기가 아니라 **지난 세트의 내용으로 새 세트를 만드는 일**이에요(2절).
- 프로그램을 올릴 때는 올리기 전에 PostgreSQL을 백업하고, 그 판에서 내릴 수 있는지를 `praxium version --compat`으로 확인해요(4절).

| 하려는 일 | 명령 | 절 |
|---|---|---|
| 세트의 목록을 본다 | `praxium definitions history -data-dir <폴더>` | 2.1 |
| 지난 세트의 내용으로 되돌린다 | `praxium definitions revert -to D-N -data-dir <폴더>` (`-dry-run`으로 먼저 본다) | 2.2 |
| 서버가 어느 세트를 들었는지 본다 | `praxium definitions status --endpoint <서버>` | 3.2 |
| 올린 판에서 앞 판으로 내릴 수 있는지 본다 | `praxium version --compat` | 4.1 |
| 앞 판으로 내린 서버가 KG에 다시 쓰게 한다 | `praxium kg definitions accept --endpoint <서버>` | 4.3 |

## 2. 정의의 이력과 리버트

### 2.1 이력

```
$ praxium definitions history -data-dir data
D-4    2026-12-03T20:37:52Z  99b8c39c  import    P-8b18755c7be72a64 cli  praxium ingest run
D-3    2026-12-03T20:37:52Z  1d8eb341  change    P-00b329b93873295c cli  비용 센터 추가
D-2    2026-12-03T20:37:48Z  223f7eb7  import    P-29036645b1f8dc84 cli  praxium ingest run
D-1    2026-12-03T20:37:48Z  effd7c6b  change    P-1586ef1dd634908f cli  관리 부서와 도입 연도 추가
```

새 세트부터 세트 번호, 시각(UTC), 해시 앞 8자, 만든 길(`change`는 `model apply`, `import`는 `ingest import`와 `ingest run`, `restore`는 리버트), 제안 번호, 만든 쪽, 메시지예요. `-limit N`으로 줄이고(기본 20) `--json`이 있어요. 폴더를 잠그지 않아서 서버가 도는 중에도 돼요. 위의 D-4는 소스에 컬럼 하나(`cost_center`)를 더하고 그 컬럼을 새 속성 `org.cost_center`에 잇는 매핑으로 바꾼 세트예요. 이 컬럼이 잘못이었다고 해 봐요.

### 2.2 리버트

먼저 `-dry-run`으로 무엇이 바뀌는지 봐요. 아무것도 저장하지 않고 잠금도 잡지 않아요.

```
$ praxium definitions revert -to D-3 -data-dir data -dry-run
revert to D-3 (scope all, head D-4): 2 item(s) change
  modify  source        src_asset_ledger
  modify  mapping       src_asset_ledger
dry run: nothing was stored; the revert would make D-5
```

D-3은 속성 `org.cost_center`가 있고 소스와 매핑은 그것을 쓰기 전이에요. 소스와 매핑 둘이 D-3의 것으로 돌아가요. 이대로 저장해요.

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

- **D-5가 새로 생겼고 D-4는 그대로예요.** D-5의 해시가 D-3과 같아요(내용이 같아요). 리버트를 리버트하려면(`-to D-4`) 같은 길로 D-4의 내용이 돌아와요.
- **`-scope all`(기본)은 조직 속성, 소스, 매핑을 모두 되돌려요.** `-scope org`는 조직 속성만 되돌리고 소스와 매핑은 머리의 것을 둬요.
- **바뀔 것이 없으면 아무것도 쓰지 않고 끝나요**(종료 코드 0). 거절되면 1이고 명령줄이 틀리면 2예요.
- **`model apply`처럼 폴더를 연 다른 praxium이 있으면 거절해요**(`local`, `api serve -store file`, `ingest run`). `-store postgres`의 서버는 폴더를 잠그지 않아요.
- 리버트는 정의만 되돌려요. KG의 값은 다음 수집 실행이 다시 계산해요. 정의가 바뀌었으므로 그 실행은 KG 전체를 계산하고, 서버에서는 안전장치 `definitions_changed`로 멈춰서 `accept`를 받아야 해요(명령줄은 멈추지 않고 `note:` 줄로 알려요). 속성이 매핑에서 빠지면 다시 계산한 행에서 그 값이 없어지고, 지난 값은 이력에 남아요. 객체의 id는 그대로예요.

**조직 속성은 값이 쓰였는지에 따라 조정해요.** 속성은 매핑이 한 번이라도 썼으면 값이 쌓여 있어서 지우지 않기 때문이에요. D-2로 되돌리는 미리 보기가 그 예예요. D-2에는 `org.cost_center`가 없는데 D-4의 매핑이 그것을 썼어요.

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
| 되돌리는 세트에 없던 속성, 어떤 세트의 매핑도 쓴 적이 없음 | 지워요. 이름은 다시 쓸 수 있고 번호와 id는 다시 주지 않아요 |
| 되돌리는 세트에 없던 속성, 매핑이 쓴 적이 있음 | 폐기 표시(`deprecated`)로 남겨요. 값은 이력에 있고 객체 상세에 "폐기됨"으로 보여요 |
| 되돌리는 세트에는 있었는데 그 뒤 지워진 속성 | 같은 id와 번호로 돌아와요. 지금 같은 이름의 다른 속성이 있으면 그것을 둬요 |
| 되돌리는 방향이 호환성을 깨는 변경(열거 값을 뺌, 민감 등급을 낮춤) | 지금 것을 두고 출력이 그렇다고 말해요 |

되돌리는 세트의 매핑이, 지금 폐기 표시가 된 채로 남을 속성을 쓰면 거절해요. 속성에 `status: active`를 주는 `model apply`로 먼저 살린 뒤 다시 해요. `-scope org`는 머리의 매핑을 그대로 두므로, 되돌려서 폐기 표시가 될 속성을 머리의 매핑이 쓰고 있으면 거절해요. 이유와 가야 할 길을 문장이 말해요(`-scope all`로 매핑도 함께 되돌리거나, `ingest import`로 매핑을 먼저 고쳐요).

### 2.3 서버에 반영하기

리버트는 정의 폴더에 새 세트를 쓸 뿐이에요. `-store postgres`의 서버는 `-definitions-poll`(기본 10초) 안에 머리를 따라가요(3절). `definitions revert`에는 `-endpoint`가 없어요. 바로 반영하려면 `model apply`나 `ingest import`에 붙이는 `-endpoint`(3.2)를 써요. `praxium local`과 `api serve -store file`은 시작할 때 한 번 읽으므로 다시 시작해야 해요.

## 3. 서버가 다시 시작 없이 반영하는 것

### 3.1 무엇을 언제 따라가나

- **머리의 세트.** 조직 속성, 소스, 매핑이에요. 서버가 `-definitions-poll`마다 머리가 바뀌었는지 보고(0이면 끄고 반영 요청만 받아요) 바뀌었으면 읽어 검사한 뒤 든 세트를 바꿔요. 새 세트를 든 뒤의 요청은 새 모델로 답해요. 서버 시작 때는 이미 따라가요.
- **시크릿.** 읽을 때마다 읽어서 넣거나 바꾼 값이 다음 실행에 쓰여요.
- **돌고 있는 실행.** 시작할 때 잡은 세트로 끝까지 가요. 그 KG는 실행이 끝난 다음 주기에 새 세트로 옮겨요. 그동안 상태는 `follow_pending`이에요.
- **깨진 정의.** 읽거나 검사하지 못하는 머리(깨진 파일, 표준 모델과 합쳐지지 않음)는 서버를 멈추지 않아요. 앞의 세트로 계속 돌고 상태와 헬스(`/v1/health/ready`의 `definitions`)가 이유를 말해요.
- **KG의 저장 구조.** 새 속성은 KG에 더해져요(더하기만 해요). 속성을 지워도 값은 남아요.

### 3.2 반영을 요청하고 상태를 본다

`model apply`와 `ingest import`는 `-endpoint`(와 `-token`)를 주면 병합 뒤 서버에 "지금 따라가라"고 요청하고(`operator` 역할) 서버가 든 세트를 말해요. 요청이 없어도 주기 안에 따라가요.

```
$ praxium definitions status
the server holds D-5 (1d8eb341), the head of the definitions
KG main writes with D-5 from change 5: followed
$ praxium model apply -file org-model-4.json -data-dir data -m "유지보수 계약 번호 추가" -endpoint http://127.0.0.1:36407
stored D-6 (dffee24a) by proposal P-7cf01ec5d2830249: 1 properties added, 0 changed
api serve -store postgres follows the definitions while it runs (within its -definitions-poll, or now with -endpoint); praxium local and api serve -store file read them when they start: start them again for the change to show.
the server holds D-6 (dffee24a), the head of the definitions
KG main writes with D-6 from change 5: followed
```

`definitions status`는 첫 줄에 서버가 든 세트와 그것이 머리인지를, 그다음 KG마다 한 줄로 어느 세트로 쓰는지(`from change N`은 그 변경 번호부터), 상태와 이유를 말해요. 읽는 역할이면 누구나 물을 수 있어요.

| 상태 | 뜻과 할 일 |
|---|---|
| `followed` | KG가 서버가 든 세트로 쓰여요 |
| `follow_pending` | 서버가 앞서 있고 KG는 옮길 차례를 기다려요. 리스가 비고 다른 세트의 실행이 끝나면 저절로 옮겨요 |
| `server_behind` | KG가 서버가 든 세트보다 앞에 있어요. 읽기는 되고 쓰기는 거절돼요. 프로그램을 내렸을 때 나와요(4.3) |
| `generator_ahead`, `generator_behind`, `not_additive` | KG를 열 수 없어요. 문장이 이유를 말해요. 더 새 생성기의 KG는 올리기 전 백업을 복원해요 |

머리를 읽지 못하면 첫 줄이 `it read D-N and keeps the set it holds (코드: 이유)`나 `the head cannot be used`로 이유를 말해요. 정의를 고치고 다시 `apply`하면 따라가요.

## 4. 프로그램 올리기와 내리기

### 4.1 올리기 전

1. **릴리스 노트의 "올리는 사람이 할 일"을 읽어요.** 판마다 계산 규칙 번호, 생성기 번호, 새 마이그레이션, 알파에서 올릴 때의 주의가 있어요.
2. **PostgreSQL을 백업해요**(데이터 폴더와 마스터 키도 설치 안내서 7절대로). 서버는 시작할 때 저장소를 새 판에 맞게 올리고, 올린 뒤에는 앞 판이 그 데이터베이스를 열지 못할 수 있어요.
3. **새 판의 실행 파일로 `praxium version --compat`을 돌려요.** 데이터베이스에 닿지 않고 새 판이 앞 판들로 내릴 수 있는지를 말해요. 릴리스 노트에도 바로 앞 판의 줄이 있어요.

```
$ praxium version --compat
praxium dev
formats:         definitions_file 1, generator 15, identity_file 1, journal 1, secrets_file 1, storage 2
standard model:  2d42f2f343d9316bd8711733bc54fa0da17512cdd92315f65841568f9d74a6bf
back to 0: can go back (it reads the KGs at once; it writes after praxium kg definitions accept)
```

`formats`는 이 판이 쓰는 파일과 저장소의 형식 번호예요. 판마다 한 줄이 나오고(`--json`이 있어요) 줄은 둘 중 하나예요.

| 줄 | 뜻 |
|---|---|
| `can go back` | 앞 판이 올린 KG를 바로 읽어요. 쓰기는 `accept` 뒤에 돼요(4.3) |
| `needs the backup from before the upgrade (…)` | 내릴 수 없어요. 괄호에 올라간 형식과 번호의 변화(`이름 앞 판의 번호 -> 이 판의 번호`)나 `standard_model`(표준 모델이 앞 판의 것에 더하기가 아님)이 나와요. 내리려면 올리기 전 백업을 복원해요 |

판정은 기계가 해요. 이 판의 형식 번호가 앞 판의 것보다 큰 것이 하나라도 있거나 표준 모델이 앞 판의 것에 더하기가 아니면 백업이 필요해요. 기록이 없는 판(알파)은 판정하지 못하니 릴리스 노트의 손으로 쓴 줄을 따라요. 위의 `0`은 기록의 시작점(이 판의 표준 모델)이에요. 이 판부터 릴리스마다 `backend/internal/pgschema/testdata/released`에 그 판의 기록이 더해져서 다음 판의 `--compat`이 이 판을 줄로 말해요.

### 4.2 올린 뒤

- 서버가 시작하면서 KG의 저장 구조를 새 판에 더하고 KG가 표준 모델의 더하기를 따라가요. 옛 생성기의 KG마다 로그에 경고가 한 줄 남아요(이 뒤로 옛 생성기의 빌드는 이 KG를 열지 못해요).
- 소스 사이에서 값을 고르는 계산 규칙의 번호가 앞 판과 다르면, 소스마다 첫 실행이 KG 전체를 다시 계산하고 서버에서는 `computation_rules_changed`로 멈춰요. 확인한 뒤 `accept`에 그 이유를 주어 다시 시작해요([서버 운영하기](operate-the-server.md) 7절). 몇 번이어야 하는지는 릴리스 노트에 있어요.

### 4.3 내리기

`can go back`인 판으로 내릴 때예요.

1. 앞 판의 실행 파일(이미지)로 서버를 바꿔 띄워요. KG의 저장 모양은 앞 판의 모델을 포함하므로 **읽기는 바로 돼요**(앞 판이 모르는 속성 번호의 값은 건너뛰어요). 쓰기는 `server_behind`로 거절되고 메시지가 다음 명령을 말해요.
2. 미리 봐요. 앞 판이 모르는 속성 번호와 그 값을 가진 객체 수가 나와요. 행이 200만 개를 넘는 표는 표본으로 센 추정이라 `estimated`라고 말해요.
3. `accept`로 KG가 쓰는 정의를 이 서버의 것으로 내려요(`operator`). 서버가 KG의 리스를 잠깐 잡고 기록 한 줄을 쓰며 KG의 저장 구조와 값은 건드리지 않아요(질의 스키마만 서버의 모델로 다시 만들어요). 리스가 잡혀 있으면 거절하고 아무것도 쓰지 않아요.

아래는 같은 상태를 옛 데이터 폴더(D-2까지 있는 사본)로 뜬 서버로 만들어 돌린 것이에요(실제 판을 내리면 서버가 든 세트가 앞 판의 모델로 정해져서 같은 이유로 `server_behind`가 돼요).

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

- 속성 번호(`attr_no`)는 `praxium model show`가 속성 이름과 함께 보여 줘요. 값이 지금 행에서 빠지는 것은 다음 실행이 다시 계산할 때예요. 값은 이력에 남고 객체의 id는 그대로예요.
- **다음 실행은 전체를 계산하고 `definitions_changed`로 멈춰요.** 받아들여서 다시 시작해요.
- **매핑이 새 판의 속성을 쓰고 있으면** 앞 판의 서버는 그 매핑을 컴파일하지 못해요(서버는 시작을 거절하고, 도는 중이면 실행이 설정 실패로 끝나요). 문장이 말하는 대로 `praxium definitions revert`로 정의를 올리기 전 세트로 되돌려요(2절).
- **다시 새 판으로 올리면** 물리 모양이 이미 있어서 KG가 쓰는 정의만 앞으로 가요. 사람이 할 일은 없어요.

**`needs the backup`인 판으로는 내릴 수 없어요.** 앞 판이 KG를 열지 못해서 `accept`도 `generator_ahead`로 거절하고 백업을 말해요. 올리기 전에 받은 백업(PostgreSQL, 필요하면 데이터 폴더와 마스터 키)으로 복원해요. 올린 뒤에 쓴 것은 복원으로 사라져요.

## 5. Kubernetes에서

설치 안내서의 서버 파드(`praxium-0`)에서 쓰는 모양이에요. 정의 파일은 설치 안내서 6절처럼 ConfigMap `praxium-import`로 파드의 `/etc/praxium/import`에 올려요.

```
kubectl -n praxium exec praxium-0 -- praxium model apply -data-dir /var/lib/praxium \
  -file /etc/praxium/import/org-model.json -m "유지보수 계약 번호 추가"
kubectl -n praxium exec praxium-0 -- praxium definitions history -data-dir /var/lib/praxium
praxium definitions status   # 설치 안내서 5절의 포트 포워드와 토큰으로, 내 컴퓨터에서
```

서버를 다시 시작하지 않아도 `-definitions-poll`(10초) 안에 따라가요. 판을 올리는 순서는 설치 안내서 7절과 이 문서의 4절이에요.

## 6. 지금의 한계

- 정의를 바꾸는 방법은 `praxium`의 명령(`model apply`, `ingest import`, `definitions revert`)뿐이에요. REST로 쓰거나 다른 사람이 승인하는 흐름, 제안 하나만 되돌리는 일은 오픈 베타에 해요. 명령은 제안을 한 번에 끝내고 기록에 `solo`가 남아요.
- 판을 내리는 길은 PostgreSQL의 KG에만 있어요. 서버를 여러 대 두었을 때 더 새 판의 서버가 남아 있는지는 검사하지 않아요.
- 값이 지금 행에서 빠지는 수는 행이 200만 개를 넘는 표에서는 추정이에요.
