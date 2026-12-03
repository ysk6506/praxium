# 기여 안내

프락시움에 기여해 주셔서 고맙습니다. 이 문서는 변경을 올리기 전에 알아야 할 것만 짧게 적습니다. 자세한 규칙은 아래 문서에 있습니다.

- 이 저장소의 지도: [AGENTS.md](AGENTS.md)
- 제품이 무엇이고 왜 그렇게 만드는지: [README](README.md), [제품 설계 개요](docs/design-docs/product-design.md)
- 작업 원칙: [핵심 신념](docs/design-docs/core-beliefs.md)
- 검사의 사용법: [품질 하네스](docs/design-docs/harness-guide.md)
- 결정을 남기는 절차: [ADR 작성 절차](docs/design-docs/adr-process.md)

## 먼저 이슈로

작은 오탈자나 문서 수정은 바로 풀 리퀘스트로 올려도 됩니다. 기능을 더하거나 동작을 바꾸는 변경은 이슈로 먼저 의견을 나눠 주세요. 프락시움은 현실의 시스템을 읽기만 하는 제품이라서([ADR-0141](docs/design-docs/adr/0141-scope-without-e2e-process-management-and-the-mcp-gateway.md)), 시스템을 바꾸는 기능이나 업무 프로세스를 관리하는 기능은 받지 않습니다. 이슈에서 범위를 먼저 맞추면 불필요한 작업을 줄일 수 있습니다.

보안 취약점은 공개 이슈로 올리지 마세요. [SECURITY.md](SECURITY.md)의 방법을 따라 주세요.

## 빌드와 검사

필요한 것은 Go 1.27.4 이상, Node.js 22.12 이상, pnpm(버전은 `package.json`의 `packageManager`)입니다. 일부 Go 테스트는 PostgreSQL 18의 서버 프로그램(`initdb`, `pg_ctl`)을 씁니다.

```
pnpm install --frozen-lockfile
scripts/with-postgres.sh pnpm check
```

`pnpm check`는 린트, 타입 검사, 테스트, 모든 구조 검사(Go의 `gofmt`, `go vet`, 테스트 포함)를 합친 명령이고, 이것이 통과해야 변경이 끝난 것입니다. `scripts/with-postgres.sh`는 일회용 PostgreSQL 서버를 띄웠다가 끝나면 지웁니다. 서버 프로그램이 PATH에 없으면 환경 변수 `PG_BIN`에 PostgreSQL 18의 `bin` 폴더를 주세요.

- Go만 빠르게 확인하려면 `scripts/with-postgres.sh bash -c 'cd backend && go test ./... && go vet ./...'`
- 문서만 바꿨다면 `pnpm tsx harness/src/run-all.ts --base origin/main`
- 웹 화면까지 담은 실행 파일은 `pnpm web:build <출력 파일>`로 만듭니다.

검사가 실패하면 메시지가 `problem`(무엇이 틀렸는지)과 `fix`(어떻게 고치는지)를 알려 줍니다. 메시지를 따라 고치세요.

## 변경이 병합되기까지

1. 브랜치를 만들어 작업하고 풀 리퀘스트를 올립니다. main에 직접 올리지 않습니다.
2. 필수 검사 `gate`가 통과해야 병합합니다. 문서(`*.md`)만 바꾼 변경은 구조 검사만 돌립니다.
3. 보호 경로(아래)를 바꾸는 변경은 관리자의 승인이 필요하도록 [CODEOWNERS](.github/CODEOWNERS)에 정해 두었습니다.

변경을 만들 때 지켜 주세요.

- **결정은 ADR에 남깁니다.** 새 레이어, 새 외부 의존성, 의존 규칙의 변경, 여러 방안 중 하나를 고르는 설계가 그렇습니다. 하네스(`harness/`), 설정 파일, `.github/`, 결정 기록, 요구사항, `AGENTS.md`는 보호 경로라서 같은 변경에 확정된 ADR이 있어야 바꿀 수 있습니다. 목록은 `harness/config/protected-paths.txt`에 있습니다.
- **테스트는 잠겨 있습니다.** 테스트가 실패하면 테스트가 아니라 코드를 고칩니다. 요구사항이 바뀐 것이 확실할 때만 ADR의 `amends_tests`로 바꿀 수 있고, 단언을 없애거나 약하게 만드는 변경은 받지 않습니다. 새 테스트를 더한 뒤에는 `pnpm lock-tests`로 잠급니다.
- **검사를 통과시키려고 규칙을 느슨하게 하지 않습니다.** 한도, 허용 목록, 커버리지 하한, 검사 설정을 바꿔서 통과시키지 마세요. 검사를 무시하는 주석(`biome-ignore`, `//nolint` 등)과 건너뛴 테스트는 같은 줄이나 바로 위 줄에 이유와 근거 번호(`TD-NNNN` 또는 `ADR-NNNN`)를 적어야 하고 그 수는 늘릴 수 없습니다. 원인을 고치는 것이 먼저입니다.
- **문서를 코드와 함께 고칩니다.** 문서가 가리키는 코드가 바뀌면 `DOC010`이 실패합니다. 문서를 코드와 대조해 고친 뒤 `pnpm tsx harness/src/checks/docs.ts reverify <문서> --note "확인한 내용"`을 실행합니다.
- **의존성은 최소로 둡니다.** 새 서드파티 의존성은 ADR로 범위를 정해 허용받아야 하고, 라이선스는 허용 목록 안이어야 합니다(`LIC001`, `LIC002`).
- **인터넷에 연결되지 않은 환경에서도 동작해야 합니다.** 실행 중에 바깥 인터넷에 접속하는 코드(CDN, 외부 글꼴, 텔레메트리, 업데이트 확인, 실행 중에 파일을 내려받는 일)를 넣지 않습니다.
- **한국어 문서는 표준 용어를 씁니다.** 새 용어를 만들지 말고 [용어집](docs/design-docs/glossary.md)을 따르세요. 옛 표기는 검사(`WORD003`)가 알립니다.

## 공개 저장소의 규칙

이 저장소는 공개돼 있습니다. 다음은 코드, 문서, 테스트 데이터, 커밋 메시지, 이슈, 풀 리퀘스트 어디에도 적지 않습니다([ADR-0003](docs/design-docs/adr/0003-no-internal-facts-no-real-data-no-secrets.md)).

- 내부에서 알게 된 사실: 어느 조직이 무엇을 개발하거나 운영하는지, 내부 시스템의 이름, 구조, 규모, 제조사, 조직과 절차
- 실제 데이터: 실제 장비의 이름, 주소, 일련번호, 계정
- 시크릿: 비밀번호, 토큰, 키, 인증서의 개인 키

예시와 샘플은 지어내서 씁니다. 도메인은 `example.test`(어느 곳에도 등록되지 않는 이름), IP 대역은 문서용으로 예약된 `192.0.2.0/24` 같은 것을 쓰고, 데이터는 합성 세계 생성기(`praxium worldgen`)나 손으로 만든 값을 씁니다. 실제 제품의 이름을 예시로 쓰지 않습니다. 검사로 걸러 내지 못하므로 작성하는 사람이 지켜야 합니다.

## 라이선스

프락시움은 [Apache License 2.0](LICENSE)입니다. 풀 리퀘스트로 올린 변경은, 올린 사람이 따로 밝히지 않는 한 같은 라이선스로 제공된 것으로 봅니다(라이선스 5항). 남의 코드나 자료를 가져올 때는 그 라이선스가 허용 목록 안인지 먼저 확인하고, 라이선스 본문을 길게 베끼지 말고 링크로 가리키세요. 함께 나가는 제3자 구성요소는 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)에 있습니다.

기여자 확인 절차로는 개발자 원천 증명(DCO) 방식을 도입할 계획입니다. 아직 검사하지 않으며, 도입하면 이 문서와 README에 알리겠습니다.

## 행동 강령과 지원

함께 일하는 방식은 [행동 강령](CODE_OF_CONDUCT.md)을 따릅니다. 지원은 최선을 다해서 하며, 응답 시간은 약속하지 않습니다.
