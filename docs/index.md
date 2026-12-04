---
title: 문서 색인
kind: reference
status: active
covers:
  - harness/src/checks/doc-index.ts
---
# 문서 색인

모든 문서는 여기서 도달 가능해야 한다 (`DOC040`). 아래 "문서 목록"은 하네스가 문서의 `title`에서 생성한다: 새 문서를 만들어도 여기에 줄을 추가하지 않는다. 정리 작업이 `pnpm tsx harness/src/checks/docs.ts generate`로 다시 생성한다.

## 먼저 읽기

- [AGENTS.md](../AGENTS.md) — 에이전트 진입점, 절대 규칙
- [ARCHITECTURE.md](../ARCHITECTURE.md) — 유닛과 의존 방향
- [요구사항](product-specs/requirements.md) — 목표와 `REQ-NNN`의 메인 문서. 요구사항 본문은 영역별 문서(`requirements-<영역>.md`)에 있다
- [수집 정의 형식](guides/ingest-definitions.md) — 내 엑셀·CSV를 소스 정의와 매핑 정의로 설명하는 법 (필드, 문제 코드, 따라 하기)
- [제품 설계 한 장](design-docs/product-design.md) — 값, 원칙, 넘겨받은 과제, 순서
- [테라리움에서 넘겨받은 것](references/from-terrarium.md) — 그때의 요구사항, 설계 결정, 해결되지 않은 쟁점 (출발 자료)
- [품질 등급표](generated/quality.md) — 유닛별 등급 A~D (하네스가 생성한 문서)

## 문서 목록

<!-- docs-list:begin -->

### 제품 명세

- [프락시움 요구사항 — 인증, 권한, 시크릿](product-specs/requirements-access.md)
- [프락시움 요구사항 — 정의](product-specs/requirements-definitions.md)
- [프락시움 요구사항 — MCP 게이트웨이 (범위 밖, 요구사항 모두 삭제)](product-specs/requirements-gateway.md)
- [프락시움 요구사항 — 수집의 사용성과 메시지](product-specs/requirements-ingestion-usability.md)
- [프락시움 요구사항 — 수집](product-specs/requirements-ingestion.md)
- [프락시움 요구사항 — 모델과 저장](product-specs/requirements-model-storage.md)
- [프락시움 요구사항 — 운영과 관측](product-specs/requirements-operations.md)
- [프락시움 요구사항 — 질의와 API](product-specs/requirements-query-api.md)
- [프락시움 요구사항 — 웹 UI, 명령줄, 릴리스](product-specs/requirements-web-cli-release.md)
- [프락시움 요구사항](product-specs/requirements.md)

### 설계

- [권한 설계 — 내장 인증과 SSO, 역할 8종, 범위, 읽기와 마스킹, 승인, 감사](design-docs/access-control.md)
- [ADR 작성 절차](design-docs/adr-process.md)
- [상시 가동 에이전트와 프락시움 — KG를 읽는 경로, 이벤트, 참조, 토큰](design-docs/agent-integration.md)
- [끊긴 프로세스를 이어 가기 (범위 밖, 본문 삭제)](design-docs/agent-resume-context.md)
- [역량 질문의 예시 — 패턴 전체를 작성한 가상의 질문](design-docs/competency-examples.md)
- [역량 질문과 충족률 — KG가 답해야 하는 질문을 정의로 적고 객체별로 평가한다](design-docs/competency-questions.md)
- [핵심 신념](design-docs/core-beliefs.md)
- [데이터 관측성 — 신호, 헬스 상태, 목표, 알림, 실행 소스 탐색](design-docs/data-observability.md)
- [기본값 표 — 제품에 포함된 숫자는 여기에 한 번만 적는다](design-docs/defaults.md)
- [에이전트가 정의를 작성할 때의 버전 관리 — 누가, 왜, 얼마나 빠르게, 어디까지 자동으로](design-docs/definitions-at-agent-scale.md)
- [정의의 계보 — 항목, 컬럼, 속성 단위의 추적과 영향 분석](design-docs/definitions-lineage.md)
- [KG에 정의 세트를 반영하기 — 제안으로 만드는 D-n, 다시 시작 없는 반영, 리버트, 다운그레이드](design-docs/definitions-on-kg.md)
- [정의의 버전과 브랜치 — 항목과 리비전, 정의 세트, 제안과 검사, 병합 큐, 리버트, 계보](design-docs/definitions.md)
- [게이트웨이의 액션 타입 표 (범위 밖, 본문 삭제)](design-docs/gateway-actions.md)
- [게이트웨이의 안전 (범위 밖, 본문 삭제)](design-docs/gateway-safety.md)
- [게이트웨이 설계 (범위 밖, 본문 삭제)](design-docs/gateway.md)
- [일반 용어집 — 개발과 운영에서 쓰는 표준 용어](design-docs/glossary-general.md)
- [용어집 — 문서와 화면에 쓰는 표준 용어](design-docs/glossary.md)
- [품질 하네스 사용법](design-docs/harness-guide.md)
- [수집의 규모 설계 — 식별과 영향 집합, 적용, 유닛, 범위, 원형 측정](design-docs/ingestion-at-scale-identity.md)
- [수집의 규모 설계 — 원칙과 불변식, 흐름, 테이블](design-docs/ingestion-at-scale.md)
- [수집 확장 — 푸시 수집, 지정 재수집, 기대와 대조, 매핑 지원 API, 문서에서 행까지](design-docs/ingestion-extensions.md)
- [수집 서비스와 실행 — KG 단위의 계획, 수집과 적용, 재계산, 확인 후 적용, 실행 기록](design-docs/ingestion-service.md)
- [현실 데이터 수집 설계 — 소스, 수집 방식, 수집, 원본 레코드, 읽기 전용, 안전장치](design-docs/ingestion.md)
- [KG의 읽기 전용 MCP 인터페이스 — 버전 처리, 툴 다섯, 코드의 위치](design-docs/kg-mcp.md)
- [KG의 모델 설계 — 타입 등록부, 링크 의미와 채널, 이중화 그룹, 근거, 식별](design-docs/kg-model.md)
- [KG 운영 — 문제 목록, 가용성, 동기화와 스트림의 실패 처리, 백업과 복구](design-docs/kg-operations.md)
- [KG 질의 — 사전 정의 질의, 프로젝션과 엔진](design-docs/kg-queries.md)
- [KG 읽기 성능 측정 — 개발용 적재와 첫 3개 질의를 메모리 스토리지에서 측정한 결과](design-docs/kg-read-measurements.md)
- [KG의 적용 — 3단계, 큰 적용, 순서, 리스, 세대, 보존](design-docs/kg-storage-apply.md)
- [KG의 저장과 버전 — 무엇이 어디에 저장되고, 어떻게 확정되는가](design-docs/kg-storage.md)
- [표준 모델의 바인딩과 이중화 상실의 설계](design-docs/model-links.md)
- [파이프라인 설계 — 변경을 입력받아 변경을 산출하는 실행기, 정제, 피드, 식별, 링크 정의](design-docs/pipeline.md)
- [PostgreSQL의 HA와 쉬운 구성 — 제품이 지키는 규칙, 배포별 구성, 점검 명령](design-docs/postgres-ha.md)
- [스토리지의 운영 수준 — PostgreSQL을 쓰기 중심으로 오픈 베타까지, 메시지 로그 스토리지는 붙기만 한다](design-docs/postgres-operations.md)
- [엔드투엔드(E2E) 프로세스의 방향 (범위 밖, 본문 삭제)](design-docs/process-direction.md)
- [제품 설계 개요 — 프락시움의 가치, 원칙, 쟁점별 답, 순서, 설계 문서 지도](design-docs/product-design.md)
- [질의 엔진의 언어와 구조 — Go로 직접 구현하고, 측정이 드러낸 것을 설계에 반영한다](design-docs/query-engine-shape.md)
- [질의 실행기와 읽기의 세 경로 — 방어, 그래프 함수, 내장 읽기, 응답과 한도](design-docs/query-execution.md)
- [질의 스키마 — 사용자가 SQL로 KG를 묻는 뷰와 함수, 모델 설명, 민감 등급](design-docs/query-schema.md)
- [REST API 기능별 경로 — 결정이 정한 기능마다 `/v1` 경로가 있는가](design-docs/rest-api-feature-routes.md)
- [REST API의 자원과 경로 (3) — 카탈로그와 사전 검증, 에이전트 시대의 정의, 푸시 수집, 시크릿과 운영](design-docs/rest-api-resources-additions.md)
- [REST API 자원과 경로 (1) — 모델, 수집, 실행, 정의](design-docs/rest-api-resources-data.md)
- [REST API 자원과 경로 (2) — KG, 관측, 역량 질문, 권한, 기반](design-docs/rest-api-resources-graph.md)
- [REST API 예시 3가지 — 질의, 정의 수정, 보류된 스트림 해제를 처음부터 끝까지](design-docs/rest-api-walkthroughs.md)
- [REST API 설계 — 계약이 먼저, 일관된 형식, 로그인, 계약을 지키는 장치, CLI](design-docs/rest-api.md)
- [저장한 질의와 간선 정의 — 정의의 모양, 검사, 권한, REST와 MCP 툴, 질의 화면](design-docs/saved-queries.md)
- [시크릿과 암호화 — 입력 후 재조회 불가, 사용 시점에만 복호화, 사용 이력 기록](design-docs/secrets-and-encryption.md)
- [받는 웹훅의 수신 전용 키 — 확인 포트, 웹훅 키, 60초 캐시](design-docs/secrets-receive-only-keys.md)
- [프락시움 자신의 관측성과 운영 가능성 — 신호, 진단, 운영 액션, 권한과 기록](design-docs/self-observability.md)
- [정의의 쓰기, 시크릿, 경로, 화면 — 소스와 매핑을 편집하는 경로](design-docs/source-editing.md)
- [소스와 어댑터 — DB와 API 소스의 정의, 어댑터의 포트, 읽기 전용, 바깥 요청의 통제](design-docs/sources-and-adapters.md)
- [표준 모델의 요약 — 9개 층의 타입, 링크, 액션](design-docs/standard-model.md)
- [새 저장의 모양 — 타입마다 테이블, 문서가 진실인 컬럼, 스키마 관리기, 적용의 세 경로](design-docs/storage-shape.md)
- [웹 화면(콘솔) — 교체하기 쉽게 지키는 브라우저 화면](design-docs/temporary-console.md)
- [웹 UI 규칙 — 웹 화면의 코드를 짤 때 지키는 것](design-docs/web-ui-rules.md)
- [합성 세계 생성기 — 같은 시드이면 같은 데이터센터, 정답과 소스 보기와 변경 스트림과 분포 프로파일](design-docs/worldgen.md)

### 안내

- [에이전트 연결하기 — 읽기 전용 MCP 인터페이스 (예정)](guides/connect-agents.md)
- [정의 이력과 프로그램 업그레이드·다운그레이드 — 리버트, 재시작 없는 반영, 업그레이드와 다운그레이드 순서](guides/definitions-and-upgrades.md)
- [수집 정의 형식 — 내 엑셀과 CSV를 소스 정의와 매핑 정의로 설명하는 법](guides/ingest-definitions.md)
- [Kubernetes에 설치하기 — 인터넷이 없는 클러스터에 이미지, 매니페스트, 첫 관리자까지 (클로즈드 베타)](guides/install-on-kubernetes.md)
- [서버 운영하기 — 첫 관리자, 사용자와 토큰, 운영 모드의 시작 조건](guides/operate-the-server.md)
- [조직 속성 — 표준 타입에 내 컬럼을 속성으로 추가하는 법](guides/org-model.md)
- [릴리스 만들기 — 태그를 푸시하거나 Actions 화면에서 수동 실행하면 다섯 대상의 실행 파일과 리눅스 컨테이너 이미지 파일이 GitHub 릴리스로 나가요](guides/release.md)
- [프락시움이 보장하는 것과 보장하지 않는 것 — 읽기만 하는 KG 플랫폼의 경계](guides/what-praxium-guarantees.md)

### 계획

- [지금의 순서 — 첫 클로즈드 베타 다음](exec-plans/active/plan.md)

### 그 밖의 문서

- [설계 조사 — 결정의 근거가 된 조사의 요약과 한계](references/design-research.md)
- [테라리움에서 넘겨받은 것 — 요구사항, 설계 결정, 풀리지 않은 쟁점](references/from-terrarium.md)
- [테라리움에 남아 있던 제품 책임자의 요구 — KG 기반의 출발 요구](references/owner-requirements-from-terrarium.md)
- [v0.1.0-alpha.1 릴리스 노트](releases/v0.1.0-alpha.1.md)
- [v0.1.0-alpha.2 릴리스 노트](releases/v0.1.0-alpha.2.md)
- [v0.1.0-beta.1 릴리스 노트](releases/v0.1.0-beta.1.md)
- [v0.1.0-beta.2 릴리스 노트](releases/v0.1.0-beta.2.md)

<!-- docs-list:end -->

## 결정 기록

결정 기록(ADR)은 [docs/design-docs/adr/](design-docs/adr/)에 있다. 손으로 쓰는 목록은 없다: 번호 순 목록과 어느 결정이 어느 결정을 수정했는지는 하네스가 생성한 [결정 목록](generated/decisions.md)에서 본다.

## 계획과 부채

- [지금의 순서](exec-plans/active/plan.md)
- [기술 부채 대장](exec-plans/tech-debt.yaml) (YAML)
