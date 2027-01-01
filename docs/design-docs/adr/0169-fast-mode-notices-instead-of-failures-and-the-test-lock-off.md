---
title: ADR-0169 개발 속도를 위해 문서·추적·커버리지·결정 기록 절차의 검사를 알림으로 내리고 테스트 잠금을 끈다
kind: decision
status: active
enforced_by:
  - harness/src/advisory.ts
touches_protected:
  - harness/**
  - package.json
  - docs/design-docs/adr/**
updates_docs:
  - AGENTS.md
  - docs/design-docs/harness-guide.md
  - docs/design-docs/adr-process.md
amends:
  - adr: "0002"
    what: 문서 절차 검사와 결정 기록 봉인을 알림으로 내림
  - adr: "0023"
    what: Go 테스트 잠금을 끄고 요구사항 추적을 알림으로 내림
  - adr: "0028"
    what: 잠금에 포함하는 지원 코드의 효력이 없어짐
  - adr: "0029"
    what: 문서의 옛 표기 검사(WORD003)를 알림으로 내림
decision_hash: 653aa1245be03f72
amended_by:
  - adr: "0268"
    what: 결정 4 가운데 TRACE001, TRACE006, TRACE007을 다시 실패로 올림(나머지 TRACE는 알림 그대로)
---
# ADR-0169 개발 속도를 위해 문서·추적·커버리지·결정 기록 절차의 검사를 알림으로 내리고 테스트 잠금을 끈다

## 맥락

제품 책임자가 정했다. 개발 속도와 토큰 사용량이 문제다. 테스트 하나, 문서 한 줄을 고칠 때마다 결정 기록, 잠금 갱신, 문서 재확인 같은 절차가 따라붙어 이번 주 범위(공개 전 기능 마무리)를 늦춘다. 검사를 통과시키려고 규칙을 고치는 것이 아니라 작업 방식을 바꾸는 결정이다.

## 결정

1. **테스트 잠금을 끈다.** `TLOCK*`는 어떤 검사에서도 돌지 않는다. 기존 테스트는 결정 기록 없이 고칠 수 있고 `pnpm lock-tests`는 없앴다. `amends_tests`는 선택이고 검사하지 않는다. 잠금 코드(`test-lock.ts`)와 마지막 잠금 파일은 남긴다.
2. **문서 절차 검사를 알림으로 내린다.** `DOC010`, `DOC011`, `DOC020`, `DOC050`, `DOC080`, `DOC090`. 다만 릴리스 검사(`docs.ts --release`)의 `DOC013`은 릴리스 때만 돌고 릴리스 절차의 일부라 실패로 둔다.
3. **결정 기록 절차를 가볍게 한다.** 봉인이 없거나 맞지 않아도(`DOC071`, `PROT002`) 확정한 본문을 고쳐도(`DOC070`) 알림만 나온다. 보호 경로 변경은 같은 변경에 ADR이 있어야 하고(`PROT001`) ADR은 짧아도 된다. 보호 경로는 `harness/`, `.github/`, 설정 파일, ADR 폴더로 줄이고 요구사항 문서와 `AGENTS.md`는 뺀다.
4. **요구사항 추적(`TRACE*`)을 알림으로 내린다.**
5. **커버리지 하한(`COV*`, `GOCOV*`)을 알림으로 내린다.** 측정과 하한 파일은 그대로 둔다.
6. **문서의 옛 표기(`WORD003`)를 알림으로 내린다.** 화면 문구 검사는 그대로다.

알림은 `harness/src/advisory.ts`의 목록 하나로 정하고 검사는 그대로 돈다. 결과에 `NOTE` 줄로 나오고 종료 코드에 영향이 없다.

그대로 두는 것: 테스트 실패와 약화(`TEST*`, `GOTEST004`~`GOTEST006`), 내부 사실·실제 데이터·시크릿 금지(ADR-0003), 빌드, 형식·정적 분석·타입 검사, API 계약, 의존 방향과 새 의존성, 라이선스, 무시 주석, 부채, 문서가 가리키는 경로·명령(`DOC031`, `DOC094`, `DOC095`), 생성물 수동 수정(`DOC099`), 보호 경로에 ADR 없음(`PROT001`).

## 되돌릴 조건

오픈 베타 준비를 시작하면 이 결정을 되돌린다. `advisory.ts`에서 코드를 빼면 실패로 돌아오고, `ui-words.yaml`의 `documents.mode`를 `fail`로, `protected-paths.txt`에 요구사항 문서와 `AGENTS.md`를 다시 넣고, 잠금은 `testguard.ts`에 `test-lock.ts`를 다시 연결해 잠금 파일을 새로 만든다.

## 결과

- 알림은 늘어 쌓일 수 있다. 되돌릴 때 한꺼번에 정리해야 한다.
- 테스트 잠금이 없어도 테스트 약화는 `TEST*`와 검토가 막는다.
