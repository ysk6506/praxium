---
title: ADR-0267 조각 둘로 모자라는 패키지는 시험 이름의 식으로 셋 이상으로 나눠 돌린다
kind: decision
status: active
enforced_by:
  - harness/src/checks/go-shards-split.test.ts
touches_protected:
  - harness/src/checks/go-shards.ts
  - harness/src/checks/go-split.ts
  - harness/src/checks/go-results.ts
  - harness/src/checks/go-shards-split.test.ts
  - docs/design-docs/adr/0265-merge-split-and-upgrade-end-with-the-kg-that-a-build-from-nothing-would-give-by-computing-the-affected-range-again.md
updates_docs:
  - docs/product-specs/requirements-operations.md
  - docs/design-docs/harness-guide.md
amends:
  - adr: "0265"
    what: CI 패키지 나누기를 셋 이상으로
decision_hash: 26717724f507cee2
---
# ADR-0267 조각 둘로 모자라는 패키지는 시험 이름의 식으로 셋 이상으로 나눠 돌린다

## 맥락

ADR-0265는 조각 하나를 혼자 채우는 패키지를 시험 이름의 식으로 두 조각에 나눴다. ADR-0266의 식별 시험이 더해진 `cmd/praxium`은 CI에서 두 부분이 616초와 480초였다. 조각의 이른 한도(630초, ADR-0258)까지 14초가 남아, 러너가 조금만 느려도 실패한다. 나머지 조각에는 여유가 있지만 패키지를 둘로만 나눌 수 있어 쓰지 못한다.

## 결정

- `backend/ci-shards.json`의 `splits` 항목은 부분 하나(지금 모양) 또는 부분의 목록이다.
- 부분은 적힌 순서대로 시험을 떼어 간다. n번째 부분은 `-run <자기 식>`에 앞 부분들의 식을 `-skip`으로 더해 돌고, 패키지의 원래 조각은 모든 식을 `-skip`으로 돈다. 식이 서로 겹쳐도 시험마다 정확히 한 번 돈다.
- 결과를 합칠 때 원래 부분 하나와 `-run` 부분들이 한 번씩 돌았고, `-run` 부분들이 앞 식을 차례로 건너뛰며 원래 부분이 그 전부를 건너뛰었는지 확인한다. 부분이 빠지거나 두 번 돌거나 다른 식이나 순서로 나뉘면 실패다.
- 빈 목록, 같은 식 두 번, `/`가 든 식은 계획을 읽을 때 거절한다.
- `cmd/praxium`은 여러 부분으로 나눈다. 몇 부분인지와 각 식은 `backend/ci-shards.json`이 정하고, 균형은 CI에서 잰 시간으로 맞춘다. 처음에는 셋이었고, 한 부분만으로 조각이 이른 한도를 넘어 다섯으로 다시 나눴다. 오래 걸리는 다른 패키지도 같이 옮겨 조각마다의 합을 맞춘다.
- (보충) 조각을 여섯에서 여덟으로 늘렸다. ADR-0266의 식별 시험(무작위 순서 seed 넷 포함)이 더해져 한 조각이 774초였고, 러너에 따라 같은 부분의 시간이 1.6배까지 달라 일곱으로도 721초가 나왔고, `cmd/praxium`의 나머지 부분도 혼자 594초라 부분 하나를 더 뗐다. 한도는 그대로다.

**한도는 그대로다.** 조각 900초, 패키지 840초, 이른 한도 630초(ADR-0258)를 바꾸지 않고 시험을 덜지도 않는다.

## 대안

- 한도나 이른 한도를 올림: 시간이 느는 것을 미리 알리는 장치가 약해진다.
- 조각을 더 늘림: 남은 조각의 여유를 먼저 쓴다. 패키지를 둘로만 나누는 한 조각을 늘려도 도움이 없다.
- 식이 겹치지 않게 사람이 맞춤: 겹침은 정규식만 보고 확인할 수 없다.

## 시험

`harness/src/checks/go-shards-split.test.ts`: 식이 겹치는 세 부분에서 시험마다 한 번 돌고 커버리지가 한 번에 돌린 것과 같은지, 부분이 빠지거나 두 번 돌거나 순서가 바뀌면 실패하는지, 계획을 다시 만들어도 부분마다의 시간과 목록이 남는지, 잘못된 목록을 거절하는지 본다.
