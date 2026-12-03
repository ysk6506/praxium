---
title: ADR-0157 PostgreSQL 소스도 읽은 행에서 자기 시크릿을 가린다 — HTTP와 같은 규칙과 core.ingest의 가리기 함수 하나
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/ingest/smk_mask_test.go
  - backend/internal/pgsource/psm_unit_test.go
  - backend/internal/pgsource/psm_read_test.go
  - backend/cmd/praxium/psmmask_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0093-postgres-source-adapter-keyset-pages-and-driver-containment.md
  - docs/design-docs/adr/0154-what-decided-between-sources-the-record-problems-route-and-the-reasons-of-every-run.md
amends_tests:
  - go:backend/internal/httpsource::TestTheRequestIsMadeInOnePlaceWithTheTwoMethodsAndNoOtherNetworkCodeIsImported
  - go:backend/internal/httpsource::TestTheValuesOfASecretAreTakenOutInOneFileAndNothingIsLoggedOrPrinted
  - go:backend/internal/pgsource::TestPgsTheCodeHasNoWayAroundTheDefence
  - go:backend/internal/pgsource::TestPgsStatementsNameTheSchemaOfTheirFunctions
  - go:backend/internal/pgsource::TestPgsHxbTheOnlyWayToTheTLSSettingsIsTheRegistrationOfEgress
  - go:backend/internal/pgsource::TestPgsHxbTheScanFailsForTheWaysAround
test_change_reason: 여섯 테스트는 자기 패키지의 Go 파일 전체(go:embed *.go, 테스트 파일 포함)를 읽어 방어를 우회하는 글자가 없는지 보므로, REQ-746을 위해 가리기를 core.ingest로 옮기고(httpsource의 mask.go, auth.go) PostgreSQL 어댑터에 가리기와 그 테스트 파일을 더하면(pgsource의 mask.go, credential.go, pages.go, reader.go, session.go, connect.go, doc.go, psm_unit_test.go, psm_read_test.go) 지문이 바뀐다. 테스트 파일은 한 글자도 바뀌지 않았고 단언과 기대 값도 그대로이며, 새 소스에서도 여섯 테스트가 통과한다
updates_docs:
  - ARCHITECTURE.md
  - docs/design-docs/sources-and-adapters.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0093"
    what: 행과 이어 읽기 토큰과 서버 문장에서 시크릿 값을 가린다(결정 13, 14와 토큰)
  - adr: "0154"
    what: 알려진 한계의 PostgreSQL 소스 시크릿 가리기를 푼다(읽은 행에서 비밀번호를 가린다)
decision_hash: 58c435ffa3914a09
---
# ADR-0157 PostgreSQL 소스도 읽은 행에서 자기 시크릿을 가린다

## 맥락

HTTP 어댑터는 열어 둔 시크릿의 값을 레코드가 행(데이터와 자연 키)이 되기 전에 가린다(REQ-690, REQ-744, ADR-0097, ADR-0100 결정 13). 그래서 값, 자연 키, `source_conflict`의 문장, 레코드 문제, REST 응답, 로그에 시크릿이 남지 않는다.

PostgreSQL 소스 어댑터(ADR-0093)는 비밀번호를 연결할 때만 쓰고 오류의 메시지와 사건과 샘플에 넣지 않지만, 읽은 행에서는 자기 비밀번호를 가리지 않았다. 미리 보기만 열 이름으로 가렸다(REQ-660). 그 소스의 데이터에 비밀번호가 들어 있으면(설정 테이블, 접속 문자열을 담은 컬럼, 함수의 결과, `sql` 데이터셋이 고른 값) 다음에 그대로 남았다.

- 수집한 값과 그 값으로 만든 자연 키, 그 키를 담는 레코드 문제와 `source_conflict`의 문장
- 이어 읽기 토큰(마지막 키의 글이라 실행 기록에 저장된다)
- 서버의 문장(SQLSTATE 42, 22, 0A의 `Detail`. 형 변환에 실패한 값을 서버가 문장에 넣는다)

공개 제품의 보안 규칙이 어댑터마다 다르면 안 된다. 이 결정은 ADR-0154(소스 사이에서 무엇이 정했는지 보이기)의 알려진 한계("PostgreSQL 소스 어댑터는 읽은 행에서 자기 비밀번호를 가리지 않는다")를 푼다. 그리고 가리기의 꼴과 길이 기준과 가리는 함수가 `adapter.httpsource` 안에 묶여 있어서 PostgreSQL 어댑터가 쓸 수 없었다.

## 결정

1. **같은 규칙을 PostgreSQL 소스에 적용한다.** 가릴 집합은 읽기마다 열어 둔 시크릿(`password` 종류)의 모든 필드로 만든다. 비밀 필드는 비밀번호이고, 이름은 사용자 이름이다.
   - **행.** 행을 만들기 전에 레코드의 글과 숫자(JSON 컬럼의 안쪽 포함)에서 비밀번호를 8바이트 이상일 때만 `***`로 바꾼다. 자연 키는 바꾼 값으로 만든다. 사용자 이름은 행에서 가리지 않는다.
   - **꼴.** HTTP와 같은 꼴(그대로, `url.QueryEscape`, `url.PathEscape`, base64 넷, JSON 글자 안의 두 꼴)에 접속 문자열 안의 꼴 둘을 더한다: 키워드 값에서 따옴표와 백슬래시를 이스케이프한 꼴(`password='p\'w'`의 `p\'w`)과 URI 사용자 부분의 이스케이프(`postgresql://u:p%40w@host`의 `p%40w`). 이 어댑터는 접속 문자열을 만들지 않지만, PostgreSQL의 데이터에는 자기 서버의 접속 문자열(논리 복제의 구독, 외부 서버의 사용자 매핑, 응용 프로그램의 설정 테이블)이 흔히 있다. HTTP 어댑터가 Basic 값과 접두어가 붙은 값을 덧붙이듯 이 어댑터가 덧붙이는 목록이고, 그대로의 비밀번호와 같은 꼴은 더하지 않는다.
   - **서버의 문장.** 오류가 요청한 사람에게 싣는 서버의 문장(`Detail`)은 비밀번호와 사용자 이름을 4바이트 이상에서 가린다. 읽기를 시작하다 실패한 오류(연결, 문장 설명)와 읽는 중의 오류가 모두 지나는 두 곳에서 건다.
   - **이어 읽기 토큰.** 페이지의 마지막 키(서버가 적은 글, 또는 토큰의 JSON 글)에 4바이트 이상 집합의 글이 들면 그 페이지는 토큰 없이 내고 사건 `token_left` 하나로 알린다(HTTP와 같다, ADR-0097 결정 1). 토큰은 페이지를 자를 때만 만든다(`PageWriter.AddLazy`). 다른 페이지의 토큰은 그대로다.
   - **미리 보기.** 행은 실행의 행과 같고(행용 집합이라 사용자 이름과 8바이트보다 짧은 비밀번호는 보인다), 그 위에 열 이름으로 가리는 규칙(REQ-660)이 걸린다. 시크릿 값을 하나라도 가렸으면 `Masked`를 켠다. PostgreSQL의 미리 보기에는 교환 기록이 없어서, 넓은 집합(사용자 이름 포함)이 걸리는 곳은 오류의 서버 문장과 토큰이다.
   - **고정된 글.** 오류의 메시지, 사건의 이유, 데이터셋 끝의 이유는 이 어댑터의 고정된 글이고 소스의 값이 들어가지 않는다(ADR-0093 결정 14). 그래서 거기는 가리지 않는다. HTTP는 메시지에 정책의 이유와 주소의 경로가 들어가므로 메시지도 가린다.
2. **가리는 함수는 하나다.** 꼴(`MaskForms`, `MaskJSONForms`), 길이 기준(`MinMaskBytes` 4, `MinRowMaskBytes` 8), 두 집합(`RowMaskForms`, `WideMaskForms`), 가리기(`SecretMask`의 `Clean`과 `CleanRecord`), 사건의 종류(`EventTokenLeft`)를 `adapter.httpsource`에서 `core.ingest`(`secretmask.go`, `observe.go`)로 옮겼다. 두 어댑터 모두 이미 `core.ingest`를 import하므로 새 유닛과 새 의존이 없다. HTTP 어댑터의 동작은 바뀌지 않는다: 옛 이름(`maskForms`, `jsonTexts`, `minMaskBytes`, `tokenLeft`)은 같은 함수와 값을 가리키는 이름으로 남았고, 잠긴 HTTP 테스트가 한 글자도 바뀌지 않은 채 통과한다. 어댑터가 하는 일은 시크릿에서 꺼낸 값과 자기가 만든 꼴의 목록을 내는 것뿐이다. 시크릿의 값을 꺼내는 `Reveal`은 어댑터마다 한 파일 그대로다(`pgsource/credential.go`, `httpsource/auth.go`).
3. **가린 뒤 자연 키가 같아진 행은 HTTP와 같게 다룬다.** 어댑터는 두 행을 그대로 넘기고, 2단계가 중복으로 다룬다(나중 행이 이기고 키마다 `duplicate_key` 한 줄, REQ-780). 페이지는 서버의 키로 자르므로 서버의 한 키는 한 페이지에 있다(ADR-0093 결정 10). 가린 뒤 같아진 서버의 두 키는 다른 페이지에 있을 수 있고, 2단계는 페이지를 넘어 같은 결과를 낸다.
4. **요구사항.** REQ-746을 더한다. REQ-744와 REQ-690은 고치지 않는다.

## 이유

- 같은 시크릿이 어댑터에 따라 다르게 다뤄지면 운영자가 규칙을 믿을 수 없다. 같은 레코드를 두 어댑터로 읽어 같은 행이 나오는지를 테스트가 직접 견준다.
- 행을 만들기 전에 가리면 자연 키, 객체의 값, 문장, 문제, 응답이 시크릿으로 만들어지지 않는다. 내보내는 곳마다 따로 가리면 빠뜨리는 곳이 생긴다(ADR-0097의 이유와 같다).
- 길이 기준(행은 8바이트, 글은 4바이트)의 이유는 ADR-0097과 ADR-0100 그대로다. 짧은 값을 행에서 가리면 시크릿이 아닌 데이터가 바뀌어 가짜 변경이 생긴다.
- 함수를 하나로 두면 꼴을 더하거나 기준을 바꿀 때 두 어댑터가 함께 바뀐다.

## 대안과 기각 사유

- **수신 단계(`core.ingest`의 수신)에서 모든 어댑터의 행을 가린다.** 수신 단계는 시크릿을 모르고, 시크릿을 여는 것은 어댑터다. 시크릿의 값을 어댑터 밖으로 넘겨야 한다. 기각.
- **새 공통 유닛을 둔다.** 두 어댑터가 이미 `core.ingest`를 쓰고 `MaskedValue`와 `MaskText`가 거기 있다. 유닛과 의존 규칙만 늘어난다. 기각.
- **PostgreSQL 미리 보기의 행에서 사용자 이름과 짧은 비밀번호도 가린다.** 미리 보기는 실행이 넣을 행을 보이는 것이 목적이고, HTTP의 미리 보기 행도 행용 집합이다(ADR-0100 결정 13, 잠긴 `TestHxaAUserNameInTheDataChangesNoRowAndNoKey`가 미리 보기의 행에 사용자 이름이 그대로인 것을 단언한다). 두 어댑터가 달라진다. 기각.
- **오류의 메시지와 사건의 이유도 넓은 집합으로 가린다.** 고정된 글에는 소스의 값이 들 수 없고, 흔한 사용자 이름(예: `postgres`)이 고정된 글을 깨뜨린다. 기각.
- **접속 문자열의 꼴을 더하지 않는다.** 따옴표나 `@`, `:` 같은 문자가 든 비밀번호가 구독이나 설정 테이블의 접속 문자열에 있으면 그대로 남는다. 더하는 꼴은 비밀번호 하나에 둘까지다. 채택하지 않았다.

## 결과

- 확인한 테스트:
  - `ingest`의 `smk_mask_test.go`: 두 집합의 길이 기준과 순서, 모든 꼴, 출력(`%v`, `%+v`, `%#v`, JSON)에 값이 없음, 레코드의 깊이와 숫자와 센 수.
  - `pgsource`의 `psm_unit_test.go`: 8바이트보다 짧은 비밀번호와 사용자 이름(행에서는 그대로, 글에서는 가림), 접속 문자열의 두 꼴, 행과 키와 토큰(가린 키가 겹친 두 행, 토큰 없는 페이지와 사건, 다른 페이지의 토큰), 서버 문장.
  - `pgsource`의 `psm_read_test.go`: 진짜 서버에서 읽기(행, 키, 토큰, 사건, 토큰으로 이어 읽기), 미리 보기, 점검, 서버 문장의 세 길(읽는 중의 형 변환 실패 둘, 문장 설명의 실패).
  - `cmd/praxium`의 `psmmask_test.go`: 같은 레코드를 PostgreSQL 어댑터와 HTTP 어댑터(같은 시크릿으로 Basic)로 읽어 같은 행. PostgreSQL 소스 둘(순위 0과 1)을 서버에서 실행해 객체의 값과 id, `source_conflict`와 `duplicate_key`의 문장(저장소의 레코드 문제와 레코드 문제의 REST 응답), 실행 목록, 소스, 서버 로그에 비밀번호가 없다.
- 잠긴 테스트: 아래 여섯의 지문만 바뀐다. 모두 자기 패키지의 Go 파일 전체를 `go:embed *.go`로 읽어 검사하는 테스트이고, 읽는 파일이 바뀌었기 때문이다. 테스트 파일, 단언, 기대 값은 그대로이고 새 소스에서 통과한다.

| 테스트 | 무엇이 바뀌었나 | 단언 |
|---|---|---|
| `httpsource`의 `TestTheRequestIsMadeInOnePlaceWithTheTwoMethodsAndNoOtherNetworkCodeIsImported` | 읽는 소스(`mask.go`, `auth.go`의 가리기가 `core.ingest`를 부른다) | 같음 |
| `httpsource`의 `TestTheValuesOfASecretAreTakenOutInOneFileAndNothingIsLoggedOrPrinted` | 같음 | 같음(`Reveal`은 여전히 `auth.go` 한 곳) |
| `pgsource`의 `TestPgsTheCodeHasNoWayAroundTheDefence` | 읽는 소스(새 `mask.go`, `credential.go`의 `masksOf`, 흐름과 읽기의 가리기, 새 테스트 파일 둘) | 같음(`Reveal`은 여전히 `credential.go` 한 곳) |
| `pgsource`의 `TestPgsStatementsNameTheSchemaOfTheirFunctions` | 같음 | 같음 |
| `pgsource`의 `TestPgsHxbTheOnlyWayToTheTLSSettingsIsTheRegistrationOfEgress` | 같음 | 같음 |
| `pgsource`의 `TestPgsHxbTheScanFailsForTheWaysAround` | 같음 | 같음 |
- 알려진 한계:
  - 가리기는 정해진 꼴만 찾는다(ADR-0100의 남는 위험 2와 같다). 해시, 값의 일부, 나뉜 값, 소스가 다른 변환으로 준 값은 못 찾는다. 8바이트보다 짧은 비밀번호는 행에서 가리지 않는다.
  - 사용자 이름이 든 키(예: 계정 이름이 키인 테이블)가 마지막 키인 페이지는 토큰이 없어 이어 읽으면 처음부터 읽는다. 지금의 수신은 다시 시작할 때 늘 첫 페이지부터 받으므로(REQ-702) 실행의 결과는 같다.
  - 열어 둔 시크릿이 아닌 비밀(소스의 데이터에 든 다른 계정의 비밀번호)은 가리지 않는다. 열 이름으로 가리는 것은 미리 보기뿐이다.
