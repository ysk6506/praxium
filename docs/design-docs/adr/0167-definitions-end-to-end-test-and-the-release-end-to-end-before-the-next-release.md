---
title: ADR-0167 정의의 끝에서 끝까지 테스트 하나로 단계 10을 줄이고, 판의 끝에서 끝까지는 다음 릴리스 전으로 — ADR-0142의 단계 10
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/e2e_definitions_pg_test.go
  - backend/cmd/praxium/guide_definitions_test.go
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
updates_docs:
  - docs/product-specs/requirements-definitions.md
  - docs/exec-plans/active/plan.md
  - docs/design-docs/definitions-on-kg.md
amends:
  - adr: "0142"
    what: 단계 10의 범위(판의 끝에서 끝까지 REQ-817을 다음 릴리스 전으로 미룸)
decision_hash: ea7ef0f491cffbd0
---
# ADR-0167 정의의 끝에서 끝까지 테스트 하나로 단계 10을 줄이고, 판의 끝에서 끝까지는 다음 릴리스 전으로

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 KG가 정의 세트를 따라가는 일을 열 단계로 구현한다. 단계 1~9는 끝났다(ADR-0143·0144·0145·0149·0152·0156·0162·0163·0164). 단계 10에는 요구사항 셋이 남았다: 정의의 끝에서 끝까지(REQ-816), 판의 끝에서 끝까지(REQ-817), 안내서(REQ-818). 첫 클로즈드 베타(`v0.1.0-beta.1`)를 빨리 내야 해서 단계 10의 범위를 줄인다.

## 결정

1. **REQ-816은 테스트 하나로 끝낸다.** `backend/cmd/praxium/e2e_definitions_pg_test.go`의 `TestE2eDefinitionsFromAPropertyToTheRevertOfTheRevertWhileOneServerRuns`가 PostgreSQL 위에서 서버 하나를 **한 번도 다시 시작하지 않고** 다음을 차례로 한다. 서버는 주기 없이(`-definitions-poll 0`) 반영 요청으로만 따라간다. 데이터는 지어낸 자산 원장(CSV 파일 소스)이다.
   - 조직 속성 둘을 `model apply -endpoint`로 병합하고 서버가 그 세트를 든다(`definitions status`).
   - 매핑을 `ingest import -endpoint`로 넣고 수집해 값을 REST(`object get`)와 질의 스키마의 타입 뷰에서 읽는다.
   - `definitions revert -to` 속성 전의 세트, REST `definitions:reload`. 두 속성이 `deprecated`로 표시되고, 값은 객체에 폐기 표시와 함께 남고, 타입 뷰에서 컬럼이 빠진다.
   - 두 속성을 쓰지 않는 매핑으로 다시 수집하면 지금 행에서 값이 빠지고, 수집 전의 변경 번호로 읽으면(`--at-seq`) 값이 있다.
   - 리버트를 다시 리버트하면 두 속성이 같은 ID와 번호로 돌아오고, 다음 수집으로 값이 그 번호로 돌아온다.

   단계마다의 세부(병합 출력, 드라이 런, 거절, 해시, 주기, 상태의 이유)는 이미 있는 테스트(`rld_*`, `rvt_*`, `dgr_*`)가 잠그므로 되풀이하지 않는다. 이 테스트가 잠그는 것은 "한 서버가 도는 동안 처음부터 끝까지 이어진다"는 것이다.
2. **REQ-817(판의 끝에서 끝까지)은 다음 릴리스 전으로 미룬다.** 판의 기록은 `0.json` 하나뿐이고 `v0.1.0-beta.1`이 첫 판 기록이다. 그래서 "앞 판으로 내리기"를 실제로 겪는 것은 다음 판부터다. 그때까지는 단계 9([ADR-0164](0164-taking-a-kg-back-to-the-definitions-of-an-older-program-and-the-records-of-the-releases.md))의 테스트가 앞뒤 판정, `accept`, 표준 모델의 더하기를 단위마다 잠근다. [진행 중 계획](../../exec-plans/active/plan.md)에 "다음 릴리스 전" 항목으로 남긴다.
3. **REQ-818(안내서)은 새 안내서 `docs/guides/definitions-and-upgrades.md` 하나다.** 조직 속성 더하기는 있던 안내서(`org-model.md`)를 가리킨다. 안내서의 출력 예시는 실제로 돌린 것이다. `guide_definitions_test.go`가 안내서가 운영자의 순서(이력과 리버트, 다시 시작 없는 반영, 판의 판정, `accept`)대로 명령을 보이는지, 보이는 명령과 플래그가 이 프로그램의 도움말에 있는지 확인한다. 그래서 명령이나 플래그가 바뀌면 안내서도 함께 고쳐야 한다.

### ADR-0142 "구현 전에 잴 것"이 적힌 곳

새로 측정하지 않았다. 일곱 줄은 모두 단계의 결정 기록에 적혀 있다.

| 무엇 | 적힌 곳 |
|---|---|
| 물리 더하기의 트랜잭션마다 잠금 수(조직 속성 1,000개) | [ADR-0145](0145-physical-addition-the-check-of-making-a-kg-the-value-gate-and-the-access-cache.md) 결정 2 |
| 같은 모델에서 질의 스키마를 다시 만드는 시간 | ADR-0145 결정 3 |
| 정의 파일의 변경 표시 읽기와 열기 | [ADR-0162](0162-reflection-without-a-restart-the-mark-the-period-the-reload-and-the-status.md) 결과의 "잴 것" |
| 든 것을 바꾸는 동안 읽기 요청의 실패 수 | [ADR-0152](0152-the-definitions-a-server-holds-following-the-head-at-the-start-and-the-reads.md) 결과의 "잰 것", 따라가기 중의 읽기는 ADR-0162 |
| "포함" 규칙으로 결과가 달라지는 잠긴 테스트 | [ADR-0149](0149-opening-a-kg-by-inclusion-the-reasons-and-the-shape-that-keeps-what-it-had.md)의 `amends_tests` |
| REST 계약 문서와 응답 캐시가 레지스트리에서 만들어지는 곳 | ADR-0152 결정 7 |
| 매니페스트에 없는 문서 속성 번호의 값을 쓰기가 받는지 | ADR-0145 결정 5 |

## 이유

- REQ-816의 위험은 단계 사이의 이음새다(반영 뒤의 질의 스키마, 리버트 뒤의 수집, 같은 번호). 단계마다의 테스트는 대부분 서버를 다시 띄우거나 저장소를 직접 불러 확인했으므로, 이음새는 서버 하나를 끝까지 두는 테스트 하나로 본다.
- REQ-817은 지금 겪을 수 없는 일을 위한 것이다. 앞 판이 없으니 지금 만들면 지어낸 판 기록을 상대로 한 테스트가 되고, 단계 9의 단위 테스트보다 더 확인하는 것이 없다.

## 대안과 기각 사유

- **REQ-817을 지금 지어낸 앞 판으로 테스트한다**: 위의 이유로 더 확인하는 것이 없고 베타가 늦어진다. 기각했다.
- **REQ-816을 단계마다의 테스트를 모은 것으로 끝으로 본다**: 이음새를 확인하지 못한다. 기각했다.

## 결과

- 테스트 하나가 늘었다(PostgreSQL, 템플릿 복제 데이터베이스, 다른 테스트와 나란히 돈다). 잠긴 테스트는 바뀌지 않았다.
- REQ-816은 끝, REQ-817은 예정 그대로이고 다음 릴리스 전에 한다.
