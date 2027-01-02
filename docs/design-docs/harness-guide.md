---
title: 품질 하네스 사용법
kind: guide
status: active
covers:
  - harness/src/run-all.ts
---
# 품질 하네스

`harness/`는 리포지토리의 품질이 오래 유지되도록 지키는 검사 모음이다. 각 검사는 자신의 메타 테스트(`harness/src/checks/*.test.ts`)로 "정말 위반을 잡는가"가 검증되어 있다. 테라리움의 하네스를 가져온 것이다(ADR-0002).

| 요구 | 검사 | 코드 |
|---|---|---|
| 문서 품질 (REQ-020) | `harness/src/checks/docs.ts` | `DOC*` |
| 아키텍처 강제 (REQ-021) | `harness/src/checks/architecture.ts` | `ARCH*` |
| 제3자 라이선스 (함께 나가는 npm 패키지와 자료는 허용 목록 안의 라이선스여야 한다) | `harness/src/checks/licenses.ts` | `LIC*` |
| REST 계약 (REQ-143, REQ-148) | `harness/src/checks/api-contract.ts` (`architecture` 안에서 실행된다) | `API*` |
| 웹 UI(`apps/web`)의 의존성 허용 목록, 생성한 API 코드와 계약의 일치, 색 리터럴, 백엔드의 독립, 웹 UI 규칙의 기계 검사(토큰 대비, 위험한 삽입 함수, 외부 주소, 포커스 표시, 움직임, 번들 예산) (REQ-276, REQ-277, REQ-279, REQ-316~REQ-318) | `harness/src/checks/web.ts` (`architecture` 안에서 실행된다. 설정은 `harness/config/web.yaml`) | `WEB*` |
| 기술 부채 (REQ-022) | `harness/src/checks/debt.ts` | `DEBT*` |
| 검사 무시 금지 (무시 주석·건너뛴 테스트·CI `continue-on-error`는 이유와 근거 번호가 있어야 하고 수는 늘 수 없다) | `harness/src/checks/ignores.ts` | `IGN*` |
| 테스트 변조 방지 (REQ-023) | `harness/src/checks/testguard.ts` | `TEST*` `TCFG*` (Go 테스트 함수도). `TLOCK*`는 끄고 있다(ADR-0169) |
| 커버리지 (REQ-023) | `harness/src/checks/coverage.ts` | `COV*` (알림) |
| 요구사항 추적 (`**예정(ADR-NNNN)**` 요구는 따로 나열, Go 테스트는 `Test` 함수 위 `// [REQ-NNN]` 주석을 읽는다) | `harness/src/checks/traceability.ts` | `TRACE*` |
| 화면의 용어와 문서의 표준 용어 (한 가지 의미에 한 가지 용어, 옛 표기 금지) | `harness/src/checks/ui-words.ts`, `doc-terms.ts` | `WORD*` |
| 품질 등급표 (REQ-024, 단위별 등급 A~D, 하네스가 만드는 생성물) | `harness/src/checks/quality.ts` | `QUAL*` |
| 가드레일 보호 | `harness/src/checks/protected.ts` | `PROT*` |
| Go 코드(ADR-0019): 단위와 import, 공개 인터페이스, 시계·난수·환경, 모듈 표, 크기, 검사 무시, 테스트, 형식 | `harness/src/checks/go-*.ts` | `GOARCH*` `GODEP*` `GODEBT*` `GOIGN*` `GOTEST*` `GOCOV*` `GOTOOL*` |

문서 용어 검사(ADR-0029): `WORD003`은 용어집 표의 옛 표기가 문서에 있으면, `WORD004`는 사전을 읽지 못하면 발생한다. 설정은 `ui-words.yaml`의 `documents:`이고 `mode`가 `report`이면 개수만 알리고 `fail`이면 실패한다. 문서별 개수는 `pnpm tsx harness/src/checks/ui-words.ts --documents`, 행 단위로는 `--detail`로 확인한다. 코드, 인용, 링크 대상, 참조 문서는 건너뛴다.

설정은 `harness/config/`에 있고 보호 경로다. 변경하려면 같은 변경에 결정 기록이 있어야 한다(짧아도 되고, 봉인은 알림이다).

## 알림으로 내린 검사 (ADR-0169)

개발 속도와 토큰을 아끼려고 아래를 실패가 아닌 알림으로 내렸다. 검사는 그대로 돌고 `NOTE` 줄로 알리며 종료 코드에 영향이 없다. 목록은 `harness/src/advisory.ts` 하나이고, 코드를 거기서 빼면 다시 실패가 된다. 오픈 베타 준비를 시작하면 되돌린다.

- 커버리지 하한 `COV*`, `GOCOV*`

요구사항 추적 `TRACE*`는 여기서 알림으로 내렸다가 다시 실패로 되돌렸다(ADR-0268). 새 요구와 그 시험은 같은 변경에 넣는다.
- 문서 절차: `DOC010`, `DOC011`, `DOC020`, `DOC050`, `DOC080`, `DOC090`, `DOC110`(ARCHITECTURE.md의 단위 표가 `architecture.yaml`과 다름), `UPS001`~`UPS002`(다른 저장소와 나누는 복사본의 변경과 원장)
- 결정 기록 절차: `DOC070`(확정한 본문 수정), `DOC071`(봉인 없음), `PROT002`(봉인 안 된 ADR로 보호 경로 변경)
- 문서의 옛 표기 `WORD003`(`ui-words.yaml`의 `documents.mode: report`)
- 테스트 잠금 `TLOCK*`는 검사에서 뺐다. 코드(`test-lock.ts`)와 마지막 잠금 파일(`harness/config/test-lock.json`)은 되돌릴 때를 위해 남겼고 아무것도 읽지 않는다.

그대로 실패하는 것: 테스트 실패와 약화(`TEST*`, `GOTEST004`~`GOTEST006`), 조각 하나의 Go 시험 시간이 한도의 70%(630초)를 넘는 것(`GOTEST008`, ADR-0258), 문서가 가리키는 경로·명령(`DOC031`, `DOC094`, `DOC095`), 생성물 수동 수정(`DOC099`), 보호 경로에 ADR 없음(`PROT001`), 의존 방향·새 의존성, 라이선스, 무시 주석, 부채, API 계약, 비밀·내부 사실.

## Go 코드를 읽는 검사 (ADR-0019)

하네스는 TypeScript 도구로 남고 Go 코드를 읽는다. Go 검사는 이미 있는 검사 이름 안에서 실행된다(검사 이름의 목록은 `common.test.ts`가 잠그고 있다): `architecture`에서 `GOARCH*`(단위, import, 공개 인터페이스, 시계·난수·환경, 금지 구문, 빌드 제약, 컴파일된 실행 파일), `GODEP*`(`go.mod`와 ARCHITECTURE.md의 모듈 표), `GOTOOL*`(`gofmt`, `go vet`), `debt`에서 `GODEBT*`, `ignores`에서 `GOIGN*`, `test-integrity`에서 `GOTEST002`(테스트 없는 단위), `GOTEST003`~`GOTEST006`(테스트의 정적 규칙), `coverage`에서 `GOTEST001`(`go test` 실패)과 `GOCOV*`(단위의 문장 커버리지 하한)다. 구조 계약은 `harness/config/architecture.yaml`의 `go:` 절이고, 한도와 대장은 TypeScript와 같은 `debt.yaml`과 대장을 쓴다.

- `GOTEST001`(`go test` 실패)의 메시지는 실패한 테스트와 그 테스트가 남긴 줄, 실패한 패키지, `panic:`과 시간 초과 때 돌던 테스트 목록, 빌드 오류를 출력에 나온 순서대로 먼저 담고(최대 60줄), 그 뒤에 출력의 마지막 5줄을 붙인다. 실패의 줄이 없으면 마지막 15줄이다. 줄마다 500자에서 자른다. 이 규칙은 `go-run.ts`의 `failureLines` 하나다. 판정은 메시지가 아니라 `go test`의 종료 코드로 한다(ADR-0147). `failureLines`가 읽는 글은 `-json` 이벤트로 다시 만든, `-json` 없이 돌렸을 때와 같은 모양의 출력이다(`go-test-json.ts`의 `outputText`: 패키지마다 한 덩어리, 실패한 테스트는 `--- FAIL:` 줄 아래에 남긴 줄을 들여 쓰고, 통과한 테스트와 그 로그는 빼고, 통과한 패키지는 마지막 줄만). 시간 제한(15분, ADR-0165)에 걸려 멈추면 메시지는 그 앞에 시작했지만 끝나지 않은 패키지와 그 안에서 돌던 테스트를 시작한 뒤 지난 시간과 함께 적고, 실행 차례를 기다리던 병렬 테스트는 수만 적는다(최대 60줄, ADR-0158).
- `go test`는 한 번 돌고(`-count=1 -json -timeout=… -coverprofile=…`, 패키지마다의 제한은 하네스의 제한보다 1분 짧다, ADR-0166), 패키지는 `go:` 절의 `test_first`에 적은 단위를 그 순서로 먼저 주고 그 뒤에 `./...`를 준다. `go test`는 받은 순서대로 패키지를 시작하고 두 번 받은 패키지는 한 번만 돌리므로, 돌리는 테스트는 `./...`와 같고 시작 순서만 바뀐다. 가장 오래 걸리는 패키지가 마지막에 시작해 전체 시간을 늘리지 않게 하려는 것이다. 없는 단위를 적으면 `GOARCH006`이다(ADR-0151).
- `-json`은 패키지와 테스트의 이벤트를 받은 순서에 묶지 않고 생기는 대로 낸다. 그래서 커버리지 검사는 통과하든 실패하든 알림 `GOTEST007`(실패가 아니다) 한 줄로 Go 테스트 전체 시간과 가장 오래 걸린 패키지 5개, 최상위 테스트 5개를 시간과 함께 낸다(하위 테스트는 빼고, 같은 시간이면 이름 순서). `run-all --with-coverage`와 `coverage.ts`가 알림 줄로 출력한다(ADR-0158).
- Go 테스트는 커버리지 검사(`run-all --with-coverage`)에서만 돈다. 이 검사는 테스트가 통과하면 단위별 문장 커버리지를 `coverage/go-coverage-summary.json`(`quality-go.ts`의 `GO_SUMMARY_FILE`, 커밋하지 않는 폴더)에 남긴다. 내용은 `go:<단위>`별 퍼센트(소수 둘째 자리에서 반올림)와 그 값을 측정한 커밋(`git rev-parse HEAD`)이다. 테스트를 시작하기 전에 있던 파일을 지우므로, 테스트가 실패하거나 중간에 멈추거나 커밋을 읽지 못하면 파일이 남지 않는다. `quality.ts record`는 Go 테스트를 다시 돌리지 않고 이 파일을 읽는다(`quality-go.ts`의 `coverageRecord`). 파일이 없거나 적힌 커밋이 지금 `HEAD`와 다르면 TypeScript 요약이 없을 때처럼 실패하고, 먼저 `run-all --with-coverage`를 돌리라고 알린다. 커밋하지 않은 변경은 구별하지 못하므로 기록은 깨끗한 체크아웃에서 만든다(ADR-0155).
- import는 `go list`가 아니라 소스에서 읽는다(`go-lex.ts`). 테스트 파일, 빌드 태그가 붙은 파일, 별칭, 행 번호를 한 번에 확인하려는 것이다. 컴파일러가 아는 것(타입 오류, 없는 패키지)은 `go vet`이 본다.
- Go가 설치돼 있어야 한다(`GOTOOL000`). 하네스는 `GOTOOLCHAIN=local`로 다른 Go를 내려받지 않고, 모듈 파일을 수정하지 않는다.
- 커버리지 하한은 `harness/config/coverage-floor.json`에 `go:<단위>`로 있고, `pnpm ratchet`이 올린다. 하한이 `ratchet`이 정할 값보다 1점 넘게 낮으면 `COV006`(TypeScript)과 `GOCOV003`(Go) 알림이 나온다: 높인 커버리지는 곧바로 고정한다.
- import할 수 있는 단위는 `may_import`(제품 코드와 테스트 파일)와 `test_may_import`(`_test.go`만 추가로)로 구분해 적는다. 제품 코드가 테스트 전용 단위를 import하면 `GOARCH010`이고(`GOARCH005`는 두 목록에 같은 이름이 있을 때, `GOARCH004`는 없는 단위일 때), 새 단위에서 "테스트에서만 쓴다"고 적은 허용은 `test_may_import`에 둔다.
- `restricted_stdlib`의 항목이 `.go`로 끝나면 그 파일 하나다(없는 파일이나 단위는 `GOARCH006`). `os`는 `cmd.praxium`과 `backend/internal/kernel/entropy.go`만 import한다.
- import 경로는 보이는 그대로 읽는다: 이스케이프나 사용하지 않는 문자가 포함된 경로는 `GOARCH054`다. 테스트 파일의 빌드 제약(`//go:build`, `// +build`, OS·아키텍처 접미사)은 `GOARCH055`, 커밋될 수 있는 위치의 컴파일된 실행 파일과 `*.test`는 `GOARCH056`이다(`.gitignore`가 차단한다).
- 테스트의 정적 규칙(TypeScript의 `TEST003`~`TEST005`에 해당): `GOTEST004`는 상수로 결정되는 조건(`if 1+1 != 2`, `if x != x`), `GOTEST005`는 에러 검사 뒤에 실패 처리 없이 `return`·`continue`·`break`하거나 `_ = err`로 에러를 버리거나 실패할 경로가 없는 `recover()`, `GOTEST006`은 `m.Run`을 호출하지 않는 `TestMain`과 `test.run` 같은 플래그를 설정하는 코드다. 테스트 파일(`_test.go`)이나 테스트 함수 안에서 `const want = 3`처럼 리터럴만으로 선언한 상수는 그 값으로 풀어 조건을 본다(`const got = 3`과 `if got != want`도 `GOTEST004`). 검사 대상 코드의 상수는 풀지 않는다. 그것을 값과 견주는 것은 값을 못 박는 시험이기 때문이다.
- 요구사항 추적과 품질 등급표도 Go를 읽는다(ADR-0023, 부채 TD-0008을 닫았다). 아래 절에 있다.

## 웹 UI 검사 (ADR-0035)

`architecture` 안에서 도는 `WEB*` 검사가 `apps/web`을 지킨다. 검사 이름 목록은 늘리지 않았다. `WEB001`은 `apps/web/package.json`의 의존성이 허용 목록에 있는지, `WEB010`~`WEB013`은 생성한 API 코드의 계약 해시와 본문 해시와 생성기를 다시 돌린 결과, `WEB020`·`WEB021`은 토큰 파일 밖의 색, `WEB030`~`WEB032`는 백엔드가 `apps/web` 없이 빌드되는지 본다. `WEB040`~`WEB045`는 [웹 UI 규칙](web-ui-rules.md)의 기계 검사다: 토큰의 글자와 테두리 대비(쌍은 `web.yaml`의 `rules.contrast`), 위험한 삽입 함수, 절대 주소, 포커스 표시 제거, 움직임 줄이기, 번들 예산(`pnpm tsx harness/src/checks/web.ts --budget`, CI가 웹 빌드 뒤에 돌린다). 마지막 것은 빌드 결과가 없으면 `pnpm check`에서는 건너뛴다. Base UI를 `ui` 계층에서만 import하는 규칙은 `ARCH020`이다. `tests.yaml`의 `unlocked_globs`(화면 `apps/web/src/screens/**`)에 포함된 테스트 파일은 잠금과 요구사항 추적에서 빠지고 정적 테스트 규칙은 그대로 받는다.

## 워크플로의 액션 고정 검사 (ADR-0064)

`architecture` 안에서 도는 `WFL001`이 `.github/workflows`와 `.github/actions`의 `uses:`를 본다. 바깥 액션은 40자리 커밋 해시로만 참조할 수 있고(`owner/name@<해시> # v4.4.0`), 태그, 브랜치, 버전 없음은 실패한다. 같은 리포지토리의 액션(`./`)과 다이제스트로 고정한 `docker://` 이미지는 통과하고, 해시 뒤의 버전 주석은 검사하지 않는다. 설정 파일은 없다. 액션을 올리는 절차는 [릴리스 만들기](../guides/release.md)의 8절이다.

## REST 계약 검사 (ADR-0024)

`architecture` 안에서 도는 `API*` 검사가 `backend/internal/contract`의 OpenAPI 계약을 지킨다. 설정은 `harness/config/api-contract.yaml`이다. 검사 이름 목록은 늘리지 않았다.

- **린트** (`API001`~`API019`): `rest-api.md`의 규칙을 문서에서 읽는다. 경로 이름, 동사, 엔벨로프, 오류 응답, `x-required-role`, 목록의 페이지네이션 매개변수, 예시가 스키마를 준수하는지 같은 것이다. `API019`는 모든 목록이 `filter`, `sort`, `fields`, `total`을 선언하거나 `x-list-exempt`에 이유를 적게 한다(ADR-0223).
- **병합 결과 = 조각** (`API020`~`API022`): Go가 병합한 결과가 커밋된 `openapi.json`과 같아야 한다.
- **호환성을 깨는 변경** (`API030`~`API032`): 기준 ref의 계약과 비교해 경로, 역할, 매개변수, 응답, 필드, 문제 코드가 빠지거나 좁아지면 실패한다. 새로 확정된 ADR의 front matter `breaks_contract`(키 목록)와 `contract_break_reason`(40자 이상이고 키마다 매개변수·필드·경로의 이름을 들어 무엇이 깨지는지 적는다)으로 선언한다. 선언한 변경이 실제로는 호환성을 깨지 않으면 무효한 선언이다(`API032`).
- **경로 등록부** (`API040`~`API045`): 아직 구현되지 않은 경로(`planned/routes.json`)와 `rest-api-feature-routes.md`의 표, 구현된 경로가 서로 불일치하지 않아야 한다.
- **서버 적합** (`API050`~`API052`): 서버가 등록한 경로(`api routes --json`)가 계약의 구현된 경로와 같아야 한다.
- **스키마 부분집합** (`API091`): Go의 `SchemaKeywords()`와 설정의 목록이 같아야 한다.

Go 프로그램은 한 번 빌드해 임시 디렉터리에서 실행한다. 인증 없이 호출할 수 있는 경로는 설정의 `anonymous_operations`뿐이다(`API016`).

## Go 테스트의 요구사항 추적과 품질 등급표 (ADR-0023)

- **약화.** 새 테스트에 실패를 호출하는 경로(`t.Fatal`, `t.Error`와 그 계열, 그리고 그것을 호출하는 도우미)가 없으면 `GOTEST003`이다. 건너뛰기(`t.Skip` 계열)는 이유와 근거 번호가 없으면 `GOIGN*`이 막고, 상수 단언·삼킨 실패·가려진 테스트(`GOTEST004`~`GOTEST006`)는 잠금이 꺼진 뒤에도 그대로 실패한다.
- **요구사항 추적.** `Test` 함수 바로 위 주석 행 `// [REQ-001] [REQ-002]`과 `t.Run`에 전달한 하위 테스트 이름의 `[REQ-NNN]`이 테스트와 요구사항을 연결한다(`TRACE001`, `TRACE002`, `TRACE006`이 TypeScript와 같이 확인한다). 어디에도 연결하지 못하는 태그(함수 본문 안의 주석, 한 괄호에 여러 id)는 `TRACE007`이다.
- **품질 등급표.** Go 단위는 `go:<단위>` 행이다. 같은 기준표로 등급이 산출되고 Go 측 입력은 `go test`의 문장 커버리지(커버리지 검사가 남긴 요약을 `pnpm quality record`가 기록 파일에 옮긴다), 크기와 복잡도, 검사 무시 수, 열린 부채다. 측정하지 못한 입력은 "알 수 없음"이다.

## 임시 디렉터리 (ADR-0036)

임시 디렉터리는 만든 쪽이 지운다. 테스트 지원 코드(`harness/src/test-support`)를 import하는 테스트 파일은 `scratch-hook.ts`가 `TMPDIR`을 `<tmp>/praxium-scratch/run-<pid>-<임의 문자>/`로 바꾸고 파일이 끝날 때(실패와 시간 초과 포함) 지운다. 검사 코드는 `harness/src/scratch.ts`의 `openScratch`로 디렉터리를 얻고 `finally`에서 지운다. 강제 종료로 남은 것은 다음 실행이 시작할 때 지운다: 마지막 수정이 하루를 넘고 소유 프로세스가 없는 `run-*`만이고, 살아 있는 실행의 것과 다른 접두사의 것은 건드리지 않는다. 새 테스트 파일이 `mkdtempSync`나 `tmpdir()`을 쓰면 지원 코드를 import해야 한다(`scratch.test.ts`가 확인한다).

## 명령

- `pnpm check` — 전부 실행. 끝나기 전에 반드시 통과.
- `pnpm check:pr` — 기준 브랜치(origin/main)와 비교 포함 (CI와 동일).
- `pnpm ratchet` — 커버리지를 높였을 때 하한을 올리고, 해결한 부채 기준선 항목을 삭제하고, 줄어든 검사 무시 수의 기준선을 낮춘다.
- `pnpm tsx harness/src/run-all.ts --timing` — 검사마다 소요된 시간을 보여 준다.
- `pnpm quality write` — 품질 등급표(`docs/generated/quality.md`)를 다시 생성한다. 손으로 수정하지 않는다.
- `pnpm tsx harness/src/checks/docs.ts generate` — [결정 목록](../generated/decisions.md)과 [색인](../index.md)의 문서 목록을 한 번에 다시 생성한다. 변경은 이 파일들을 커밋하지 않는다: 오래되면 알림만 나오고, 손으로 수정하면 `DOC099`로 실패한다.
- 문서가 이름 댄 것(`DOC094`): `PRAXIUM_` 환경 변수, `pnpm` 스크립트, 검사 코드, ADR과 REQ 번호는 모든 문서에서, `METHOD /v1/...` 경로는 `harness/config/docs.yaml`의 `route_docs`에 든 문서(안내서와 루트 문서)에서 조립한 계약(`openapi.json`)과 견준다. 계약 밖에서 서버가 받는 길은 `routes_outside_contract`에 적고, 그 경로가 Go 코드에 있는 동안만 인정한다. 설계 문서는 예정된 길도 적으므로 견주지 않는다. 숫자(`DOC095`)는 `contract_routes`(계약의 길 수)와 `check_codes`만 센다.
- `pnpm tsx harness/src/checks/docs.ts reverify <문서> --note "…"` — 문서가 오래된 대상 모두에 `docs/verified/` 기록을 쓴다. `--target <경로>`는 한 대상만 쓴다 (`DOC010`, `DOC011`). 대상이 이미 가진 기록과 같은 메모는 거절하고, 문서와 대상이 모두 마지막 기록 때와 같은 대상에는 기록을 만들지 않으며(남은 대상이 없으면 거절한다. TD-0016), 한 번에 10개를 넘는 대상은 `--target`으로 나눠 각각 자기 메모를 적게 한다 (ADR-0028).
- `pnpm tsx harness/src/checks/docs.ts --release` — 릴리스 검사. 문서 검사 전체에, `recheck: release`인 `follows` 관계의 낡은 기록을 실패(`DOC013`)로 세는 것을 더한다. 보통 검사에서는 같은 것이 알림(`DOC103`)이고 종료 코드에 영향이 없다. 릴리스 워크플로의 `plan` 단계가 태그와 릴리스를 만들 때 이 명령을 워크플로를 실행한 ref의 문서에 돌린다([릴리스 안내서](../guides/release.md), ADR-0056).
- `recheck: release`는 지금 제품 설계 개요가 요구사항 문서(`requirements*.md`)를 따르는 관계에만 쓴다. 실제 저장소 전체에서 이 관계가 그 하나뿐임을 테스트(`doc-release.test.ts`)가 확인한다. 다른 문서가 변경마다의 확인을 피하려고 이 표기를 쓰지 못하게 하는 장치이고, 넓히려면 그 테스트를 `amends_tests`로 고치는 결정이 필요하다 (ADR-0056).
- 요구사항은 `docs/product-specs/requirements.md`(메인 문서)와 `requirements-<영역>.md`에 있다. 추적 검사(`TRACE*`)와 문서의 `REQ-NNN` 참조 검사는 모두를 읽고, 같은 번호가 두 곳에 있으면 `TRACE004`로 실패한다 (ADR-0063).
- `pnpm tsx harness/src/checks/docs.ts seal-adr <ADR>` — 결정 기록을 확정한다. 확정한 뒤에는 본문을 수정할 수 없다 (`DOC070`).
- `pnpm tsx harness/src/checks/docs.ts link-amends <ADR>` — 새 ADR의 `amends`가 가리키는 ADR에 `amended_by`를 남긴다 (`DOC091`).
- `pnpm tsx harness/src/checks/docs.ts audit-queue` — 본문이 바뀌지 않은 채 다시 확인만 된 문서를 감사받은 지 오래된 순으로 보여 준다. 읽은 뒤 `docs.ts audit <문서> --note "한 줄"`.
- `pnpm tsx harness/src/checks/licenses.ts write` — 제3자 고지 파일(`THIRD_PARTY_NOTICES.md`)을 다시 생성한다. 손으로 수정하지 않는다.

## CI

`.github/workflows/ci.yml`이 병합 게이트다. 필수 검사는 `gate` 하나다. main에 병합한 뒤(push)에도 같은 전체 경로가 실행돼야 하고, `test` 잡은 측정한 커버리지를 기록 파일에 기록해(`quality.ts record`가 생성하고, 커밋하지 않는다) 품질 등급표의 커버리지 항목이 "알 수 없음"으로 남지 않게 한다. 기록은 앞 단계가 `coverage/`에 남긴 요약(TypeScript는 `pnpm test`, Go는 `run-all --with-coverage`)을 읽기만 하고 테스트를 다시 돌리지 않는다(ADR-0155).

- 일반 변경: `lint-types`(Biome와 타입), `go-test`(Go 시험을 조각(shard) 여러 개로 나눠 서로 다른 러너에서 동시에 돌린다. 조각 이름은 `backend/ci-shards.json`이 정하고, 조각마다 자기 일회용 PostgreSQL과 커버리지로 돌아 결과를 산출물로 남긴다, ADR-0258), `test`(조각의 결과를 받아 합치고 TypeScript 시험과 커버리지를 실행해, 그 커버리지로 구조 검사 전체를 실행한다). 조각의 결과는 환경 변수 `PRAXIUM_GO_RESULTS`가 가리키는 폴더에서 읽는다. 변수가 없으면 구조 검사가 `go test`를 직접 돌린다(로컬).
- Go 시험 조각의 계획 다시 만들기(ADR-0258): 시험이 늘거나 조각의 시간이 어긋나면 CI의 산출물 `go-test-<조각>`의 `<조각>.json`을 모두 내려받아 `pnpm tsx harness/src/checks/go-shards.ts plan <json 파일>... --write`를 돌린다. 걸린 시간이 긴 패키지부터 가장 가벼운 조각에 넣는다(조각 개수는 `--shards 5`처럼 바꾼다). `backend/ci-shards.json`에 없는 패키지는 기본 조각에서 돌아 빠지지 않는다. 시험은 이 파일이 가리키는 패키지가 없으면 실패해서 지운 패키지가 계획에 남지 않게 한다. 한 조각만 로컬에서 보려면 `scripts/with-postgres.sh pnpm tsx harness/src/checks/go-shards.ts run <조각> --out <폴더>`를 돌린다.
- 패키지 하나가 조각 하나를 채우면(ADR-0265, ADR-0267): `backend/ci-shards.json`의 `splits`에 패키지, 시험 이름의 식(`tests`, `/` 없이), 조각을 적으면 그 조각은 `-run`으로, 패키지의 원래 조각은 `-skip`으로 돈다. 셋 이상으로 나눌 때는 부분을 목록으로 적는다. 뒤 부분은 앞 부분의 식을 건너뛰고(`-skip`), 원래 조각은 모든 식을 건너뛴다. 식이 겹쳐도 시험마다 정확히 한 번 돈다. 계획 명령은 `<조각>.json` 옆의 `<조각>.meta.json`에서 부분별 시간을 읽으므로 둘을 같은 폴더에 둔다.
- `go-sum`: `backend/go.sum`의 줄을 공식 체크섬 데이터베이스에 다시 묻는다(`scripts/verify-go-sum.sh`, ADR-0032). 외부 모듈을 처음 들일 때 데이터베이스를 거치지 않았기 때문이다.
- 문서(`*.md`)만 바뀐 풀 리퀘스트: `docs`(구조 검사만).
- `.github/workflows/entropy.yml`은 아무도 푸시하지 않아도 주 1회 구조 검사를 실행한다. 문서는 시간이 지나면 오래된 것이 되고 부채는 기한이 도래한다.

## PostgreSQL이 필요한 Go 테스트 (ADR-0032)

`adapter.pgconn`과 `adapter.pgstore`의 테스트와 `api serve -store postgres`의 기동 테스트는 실제 PostgreSQL 18에서 돈다. 서버의 주소는 환경 변수 `PRAXIUM_TEST_PG_DSN`이 준다. **변수가 없으면 건너뛰지 않고 실패한다**(조용히 통과하는 경로를 두지 않는다). 테스트마다 자기 데이터베이스를 쓰고 끝나면 지운다. 마이그레이션을 마친 데이터베이스나 KG를 만든 데이터베이스에서 시작하는 테스트는 그 상태를 서버에 한 번 만들어 둔 템플릿 데이터베이스(`praxium_tpl_`로 시작하는 이름)를 복제해 받는다. 복제는 파일 복사(`STRATEGY FILE_COPY`)다(ADR-0151). 템플릿은 서버를 버릴 때 함께 사라진다. 버리지 않는 자기 서버를 쓰면 코드를 바꾼 뒤 이 데이터베이스들을 지운다(지우지 않아 낡은 템플릿을 받으면 복제본을 새로 만든 것과 비교하는 테스트가 실패한다, ADR-0120).

- 로컬: `scripts/with-postgres.sh <명령>`이 일회용 서버를 소켓에만 띄우고 변수를 정해 명령을 실행한 뒤 서버와 데이터를 지운다. 예: `scripts/with-postgres.sh pnpm check`, `scripts/with-postgres.sh bash -c 'cd backend && go test ./...'`. 서버 프로그램(`initdb`, `pg_ctl`)이 있는 PostgreSQL 18이 필요하다(찾는 순서는 `PG_BIN`, `pg_config`, PATH, `/usr/lib/postgresql/<버전>/bin`의 가장 새 것이고, 18 미만이면 이유를 알리고 실패한다). root이면 비특권 사용자로 띄운다. 변수가 이미 있으면(자기 서버, CI) 명령만 실행한다.
- TCP 연결(원본 PostgreSQL에 붙는 어댑터의 테스트용): 일회용 서버는 소켓 외에 `127.0.0.1`의 빈 포트 하나도 연다(실행마다 고르고, 쓰이면 다른 포트로 다시 시도한다). 명령에는 네 변수가 함께 주어진다. `PRAXIUM_TEST_PG_TCP_HOST`는 `127.0.0.1`, `PRAXIUM_TEST_PG_TCP_PORT`는 그 포트, `PRAXIUM_TEST_PG_TCP_USER`는 `CREATEDB`만 가진 로그인 역할(슈퍼유저 아님), `PRAXIUM_TEST_PG_TCP_PASSWORD`는 실행마다 무작위로 만든 비밀번호다. TCP 연결은 `scram-sha-256` 비밀번호를 요구하고, 소켓 연결은 전과 같이 신뢰한다. TLS는 켜지 않는다. `PRAXIUM_TEST_PG_DSN`이 이미 있어 스크립트가 명령만 실행하면 이 네 변수는 주어지지 않는다.
- CI: `go-test`의 조각 잡마다 `scripts/ci-install-postgres.sh`로 러너에 PostgreSQL 18의 서버 프로그램을 깔고, 같은 `scripts/with-postgres.sh`로 Go 시험을 돌린다(ADR-0082, ADR-0258). 서비스 컨테이너는 쓰지 않는다. 일회용 서버는 JIT를 끈다(`jit=off`). 짧은 시험 문장에는 JIT이 이득이 없고 컴파일 시간만 들 수 있으며, 계획은 그대로다(ADR-0249). 조각 잡은 Go 가비지 수집을 `GOGC=400`으로 돌리고, 시험 실행 전에 릴리스 빌드의 컴파일(`CGO_ENABLED=0 go build -trimpath`)을 한 번 해 두어 `cmd/praxium`의 릴리스 빌드 시험이 링크만 하게 한다(ADR-0249).
- 기동 코드의 `os/exec`가 막혀 있어(`restricted_stdlib`) Go 테스트가 서버를 직접 띄우지 못하므로 서버는 테스트 바깥에서 준비한다.

## 리포지토리 호스트에서 활성화해야 하는 설정 (리포지토리 밖)

1. 기본 브랜치 보호: `gate` 통과 필수, 직접 push 금지.
2. "코드 소유자 승인 필수"를 쓸 때는 `.github/CODEOWNERS`의 소유자를 실제 사용자나 팀으로 둔다.

## 테라리움 하네스와의 동기화

하네스는 테라리움의 복사본이라 두 리포지토리에서 각각 수정된다(TD-0001). 테라리움에서 하네스가 수정되면 그 변경을 확인해 여기에 반영하고, 여기서 수정한 것은 테라리움에도 알린다. 가져오지 않은 것(UX 측정, 화면 도우미 검사)은 ADR-0002에 적혀 있다.
