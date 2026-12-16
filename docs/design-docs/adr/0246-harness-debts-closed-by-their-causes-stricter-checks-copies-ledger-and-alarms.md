---
title: ADR-0246 하네스 쪽 부채를 원인에서 갚는다. 더 정확해진 검사, 복사본 원장, 실패를 사람에게 잇는 길
kind: decision
status: active
enforced_by:
  - harness/src/checks/go-test-rules.test.ts
  - harness/src/checks/go-debt.test.ts
  - harness/src/checks/api-breaking.test.ts
  - harness/src/checks/doc-audit.test.ts
  - harness/src/checks/doc-units.test.ts
  - harness/src/checks/doc-claims.test.ts
  - harness/src/checks/doc-facts.test.ts
  - harness/src/checks/upstream.test.ts
touches_protected:
  - harness/**
  - .github/**
updates_docs:
  - AGENTS.md
  - ARCHITECTURE.md
  - docs/design-docs/harness-guide.md
  - docs/design-docs/adr-process.md
  - docs/guides/operate-the-server.md
decision_hash: 14c03b5fa221786d
---
# ADR-0246 하네스 쪽 부채를 원인에서 갚는다

## 맥락

부채 대장의 하네스(검사 도구) 쪽 열린 항목이 한도까지 차 있었다(TD-0001, 0002, 0003, 0012, 0015, 0016, 0017, 0018의 남은 몫). 하나씩 덧대지 않고 원인을 고친다. 한도와 검사 규칙은 낮추지 않는다. 규칙은 더 정확해지기만 하고, 그 결과 기존 코드에서 새로 잡힌 위반은 코드를 고쳤다. 규칙에 예외를 더하지 않았다.

## 결정

1. **Go 테스트 규칙이 이름으로 닿는 상수와 버린 에러를 본다(TD-0015).** `GOTEST004`는 테스트 파일이나 테스트 함수 안에서 리터럴로 선언한 상수(`const want = 3`)를 그 값으로 풀어 조건을 본다. 같은 이름을 함수가 다시 선언하면(`:=`, `var`, 매개변수, `range`) 상수로 보지 않는다. 검사 대상 코드의 상수는 풀지 않는다. 그것을 값과 견주는 시험은 값을 못 박는 것이고 상수를 고치면 실패하기 때문이다. `GOTEST005`는 테스트 안의 `_ = err`(에러를 이름으로 받아 버리는 문장)를 잡는다. 기존 코드에서 새로 잡힌 것은 없었다.
2. **스스로 하는 면제를 좁힌다(TD-0018의 남은 몫).** Go 부채 검사에서 첫 줄의 `debt-ok`는 파일 길이(`GODEBT020`)에만 쓰이고 함수 한도는 그 함수가 보고된 줄의 면제만 인정한다. `breaks_contract` 선언의 `contract_break_reason`은 40자 이상이면서 키마다 그것이 무엇에 관한지(매개변수, 필드, 경로의 마지막 이름)를 들어야 한다(`API031`). API 계약의 `x-safe`는 ADR-0241이 이미 갚았다.
3. **다시 확인이 읽은 증거가 되게 한다(TD-0016).** `reverify`는 문서와 대상이 모두 그 대상의 마지막 기록 때와 같으면 그 대상에 기록을 만들지 않고, 남는 대상이 없으면 거절한다. 문서 검사 `DOC110`은 ARCHITECTURE.md의 단위 표를 `architecture.yaml`의 경로, `may_import`, `test_may_import`와 견준다. 견주어 보니 표에 없던 단위가 일곱, 열이 빠진 행이 둘, 낡은 import 목록이 여럿 있어 표를 고쳤다. 감사 대기열의 앞 셋을 독립적으로 읽는 일은 AGENTS.md의 정비 작업에 이미 있다.
4. **테스트 태그가 그 테스트가 보는 요구사항만 단다(TD-0012).** 여섯 요구사항을 한꺼번에 달던 `memstore`의 테스트를 요구사항마다 하나씩인 여섯 테스트로 나눴다. 개발용 인증과 운영 모드 거부의 시험은 REQ-148에서 그 조항인 REQ-245로 옮겼다.
5. **하네스를 이 저장소에 맞춘다(TD-0003).** 문서의 숫자 검사는 옛 이름의 숫자(entity_kinds, tools 등)와 그것을 세던 스크립트를 지우고 조립한 계약의 길 수(`contract_routes`)와 검사 코드 수만 센다. 문서가 이름 댄 `METHOD /v1/...` 길은 `docs.yaml`의 `route_docs`에 든 문서(안내서, 루트 문서)에서 조립한 계약(`openapi.json`)과 견준다. 계약 밖에서 서버가 받는 길(웹훅 입구)은 `routes_outside_contract`에 적고 Go 코드에 그 경로가 있는 동안만 인정한다. 설계 문서는 예정된 길도 적으므로 견주지 않는다. 환경 변수는 `backend`의 Go 코드에서도 찾는다. 이 견줌으로 안내서의 어긋난 표기 하나(`DELETE /v1/saved-queries`)를 고쳤다.
6. **두 저장소가 복사본을 쓰는 문제는 옮겨 오는 절차로 다룬다(TD-0001).** 공통 패키지는 지금 만들면 두 제품의 작업이 거기에 묶이므로(ADR-0002) 만들지 않는다. `harness/config/shared-paths.txt`(`harness/src`, kernel)의 경로를 고치는 변경은 `docs/exec-plans/upstream-ledger.yaml`에 항목을 더해 옮길 것(`to_port`), 옮긴 것(`ported`, 그쪽 커밋을 `ref`에), 이 저장소에만 둘 것(`local`)을 밝혀야 한다(`UPS001`, `UPS002`). 정비 작업이 `upstream.ts queue`의 항목을 옮기고 `ported`로 바꾼다. 원장은 보호 경로가 아니라 정비 작업이 ADR 없이 고친다.
7. **검사가 빨개져도 아무도 모르는 일을 없앤다(TD-0017).** 낡은 품질 등급표는 알림이고(`QUAL001`) 변경이 생성물을 커밋하지 않으므로 병합을 막지 않는다. 표와 커버리지 기록은 하루 한 번 정비 작업이 만든다. CI가 만든 것을 봇이 커밋하는 길은 택하지 않는다. 기본 토큰으로 올린 변경은 필수 검사를 일으키지 않아 병합할 수 없다. 대신 main에서 `gate`가 실패하거나 주간 `entropy`가 실패하면 같은 제목의 이슈 하나를 열거나 댓글을 단다(`scripts/open-alarm-issue.sh`, `ci.yml`의 `alarm`, `entropy.yml`).
8. **닫기만 한 항목의 이유를 바로잡는다(TD-0002).** 화면이 이제 이 저장소의 `apps/web`에 있어 "화면은 다른 저장소의 일"이라는 닫은 이유가 틀렸다. 화면에 맞는 검사(`WEB*`)가 이미 있으므로 이유를 그렇게 고쳐 쓰고 `done`으로 한다. TD-0007은 닫은 이유(ADR-0069)가 그대로 맞다.

## 이유

- 규칙을 더 정확하게 만드는 일은 허용되고 약하게 만드는 일은 금지다. 위 결정은 모두 전자다. 새로 잡힌 위반은 코드와 문서를 고쳐 풀었다.
- 문서 도장은 읽었다는 증거가 못 되므로 기계가 견줄 수 있는 것(단위 표, 계약의 길)은 기계가 견준다.
- 두 저장소를 잇는 일은 한 저장소의 검사로 막을 수 없다. 그래서 변경이 그것을 밝히게 하고 밝힌 것을 정비 작업이 이어 받게 했다.

## 대안과 기각 사유

- 복사본의 해시를 서로 견주는 검사: 다른 저장소를 볼 수 없어 이 저장소의 검사로 만들 수 없다.
- 봇이 생성물을 PR로 올리는 길: 기본 토큰으로 올린 PR은 필수 검사를 일으키지 않는다. 별도의 토큰을 새로 두는 것은 이 결정의 범위 밖이다.
- 설계 문서의 길까지 계약과 견주기: 예정된 길이 약 150개라 그 문서들을 현재형으로 못 박아야 하고 그것은 문서의 성격을 바꾼다.

## 결과

- 부채 대장에서 TD-0001, 0002, 0003, 0012, 0015, 0016, 0017, 0018이 닫힌다. 부채 한도는 그대로다.
- 하네스와 kernel을 고치는 모든 변경은 원장에 한 줄을 더한다.
