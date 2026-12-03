---
title: ADR-0166 go test가 패키지마다 주는 시간 제한을 하네스의 제한보다 1분 짧게 한다
kind: decision
status: active
enforced_by:
  - harness/src/checks/go-test-timeout.test.ts
touches_protected:
  - harness/src/checks/go-cover.ts
  - harness/src/checks/go-test-timeout.test.ts
  - harness/config/test-lock.json
  - docs/design-docs/adr/0165-go-tool-time-limit-fifteen-minutes-for-runner-speed.md
updates_docs:
  - docs/design-docs/harness-guide.md
amends:
  - adr: "0165"
    what: 결정 2에서 패키지마다 go test의 기본 제한(10분)을 그대로 둔다는 부분
decision_hash: 73d08abff8580919
---
# ADR-0166 go test가 패키지마다 주는 시간 제한을 하네스의 제한보다 1분 짧게 한다

## 맥락

ADR-0165는 러너 속도의 차이(같은 커밋이 390초와 600초 넘게 걸림) 때문에 하네스가 Go 도구를 멈추는 제한을 15분으로 올렸다. 그때 "패키지마다 `go test`의 기본 제한(10분)은 그대로"라고 적었다. `go test`는 `-timeout`을 주지 않으면 테스트 프로그램마다 10분에서 `panic: test timed out after 10m0s`로 멈춘다.

2026-12-03의 PR #158 관문(느린 러너)에서 바로 그 제한에 걸렸다. 하네스의 시간 알림(ADR-0158)은 "Go 테스트 609.6초. 오래 걸린 패키지: internal/pgingest 600.2초, internal/pgstore 538.5초"였고, `pgingest`가 `panic: test timed out after 10m0s`로 끝났다. 같은 시간대에 다른 러너에서 돈 PR #156의 관문은 `pgingest` 493.3초, `pgstore` 391.2초였다. `pgstore`가 1.4배쯤 느린 러너였고, 가장 긴 패키지 하나가 그 러너에서 10분을 넘었다. 그래서 ADR-0165가 올린 15분은 가장 긴 패키지에는 닿지 않았다. 묶는 제한이 하네스의 제한에서 패키지의 기본 제한으로 옮겨 갔을 뿐이다.

## 결정

1. **하네스는 `go test`에 `-timeout`을 준다. 값은 하네스의 제한보다 1분 짧다**(`PACKAGE_TIME_LIMIT_MS = TOOL_TIME_LIMIT_MS - 60초`, 지금 840초). 인자는 함수 하나(`go-cover.ts`의 `goTestArgs`)가 만든다.
2. **1분 짧은 이유**: 패키지가 멈추거나 너무 오래 돌면 그 패키지가 먼저 스스로 멈춘다. 그러면 `panic:`과 그때 돌던 테스트 목록이 출력에 남고, `failureLines`(ADR-0147)와 시간 제한 메시지(ADR-0158)가 그것을 담는다. 하네스의 제한과 같으면 하네스가 먼저 멈춰 그 목록이 남지 않을 수 있다.
3. **바뀌지 않는 것**: 돌리는 테스트, 단언, 입력, 덮임, 판정(종료 코드), 하네스의 제한(15분)은 그대로다. ADR-0165 결정 3의 되돌리는 조건도 그대로다. 하네스의 제한을 10분으로 되돌리면 패키지의 제한도 함께 9분이 된다.

## 대안

- **패키지의 기본 제한을 그대로 둔다**: 가장 긴 패키지가 느린 러너에서 10분을 넘으므로 ADR-0165의 결정이 그 패키지에는 효과가 없다. 기각했다.
- **패키지의 제한을 하네스의 제한과 같게(15분) 한다**: 두 제한이 같은 때 걸려 돌던 테스트의 목록이 남지 않을 수 있다. 기각했다.

## 결과

- 느린 러너에서 가장 긴 패키지가 10분을 조금 넘어도 끊기지 않는다.
- 멈춘 패키지는 지금처럼 `panic:`과 돌던 테스트를 남긴다.
- 테스트(`go-test-timeout.test.ts`)가 인자의 값과 자리, 그리고 실제 `go test`가 그 인자를 받아 테스트를 도는지 확인한다.
