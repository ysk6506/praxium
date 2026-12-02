---
title: ADR-0143 한 번에 끝나는 제안과 병합의 검사 — model apply와 ingest import가 제안으로 D-n을 만든다
kind: decision
status: active
enforced_by:
  - backend/cmd/praxium/osp_test.go
  - backend/cmd/praxium/osp_flow_test.go
  - backend/cmd/praxium/osp_sweep_test.go
  - TRACE001
touches_protected:
  - harness/config/test-lock.json
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0053-org-properties-command-line-and-start-wiring.md
  - docs/design-docs/adr/0132-import-of-definitions-key-generation-and-a-named-key-link.md
  - docs/design-docs/adr/0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md
updates_docs:
  - docs/product-specs/requirements-definitions.md
  - docs/guides/org-model.md
  - docs/design-docs/definitions.md
  - docs/design-docs/definitions-on-kg.md
  - docs/design-docs/source-editing.md
amends_tests: []
amends:
  - adr: "0053"
    what: 결정 1의 apply가 정의 저장소에 직접 적용한다는 것(한 번에 끝나는 제안으로 쓴다)
  - adr: "0132"
    what: 가져오기가 직접 적용으로 저장하고 기준 해시를 넘기지 않는다는 것(제안으로 저장하고 이 판의 기준 해시를 넘긴다)
  - adr: "0142"
    what: 결정 4의 승인 정책이 설정이라는 것(정의 저장소에 설정 자리가 없어 첫 구현은 명령의 플래그 -solo-approval)
decision_hash: 1a5522301e9816ab
---
# ADR-0143 한 번에 끝나는 제안과 병합의 검사

## 맥락

[ADR-0142](0142-kgs-follow-definition-sets-versions-reflection-and-reverts.md)는 정의의 모든 변경을 제안으로 만든 `D-n`으로 하기로 정했다(결정 3·4·5). 이 변경은 그 단계 1이다(REQ-786, REQ-787).

- `praxium model apply`와 `praxium ingest import`는 `core.definitions`의 직접 적용(`Service.Apply`)을 불렀다. 저장소의 브랜치, 제안, 승인, 병합([ADR-0049](0049-definitions-store-kind-agnostic-with-branches-and-one-file.md))은 쓰이지 않았고, 세트에 제안이 없었다.
- 합친 세트의 검사는 명령마다 따로였다. `model apply`는 조직 속성 파일과 저장된 오버레이만 견주고 저장된 매핑을 컴파일하지 않았다. 그래서 매핑이 쓰는 속성을 폐기 표시하면 저장은 되고 다음 수집이 정의 오류로 멈췄다. `ingest import`는 매핑을 컴파일했지만 기준 해시를 넘기지 않아 머리의 것을 유지했다.
- `core.definitions` 유닛은 고치지 않는다(설계 책임자). 유닛에는 승인 정책을 둘 설정 자리가 없고, 병합한 세트의 메시지는 제안의 제목이며(이름 한도 200바이트), 남은 브랜치를 정리하는 규칙이 없다.

## 결정

1. **틀 하나.** `cmd/praxium`의 `proposeOnce`(`defpropose.go`)가 머리를 읽고, 변경을 머리에 얹어 검사하고, 브랜치(머리 기준) → 항목 편집 → 검토 요청 → 승인 → 병합을 잇는다. 병합에는 이 판의 표준 모델의 해시(`Baseline`), 번호 원장의 다음 값(`Counters`), 검사 함수(`Check`)를 넘긴다. `model apply`, `ingest import`와 그것을 부르는 `ingest run -data-dir`가 이 틀만 쓴다. 명령줄의 제품 코드에 직접 적용을 부르는 곳이 없다는 것을 `TestOspNoProductCodeAppliesDirectly`가 지킨다(테스트의 준비 코드는 직접 적용을 그대로 쓴다).
2. **바뀐 것이 없으면 브랜치를 만들지 않는다.** 변경을 머리의 항목에 얹어 내용 해시를 견주고, 모두 같으면 "바뀐 것 없음"으로 끝내며 아무것도 쓰지 않는다. 머리를 읽은 뒤 다른 쓰기가 같은 내용을 먼저 넣어 브랜치가 비면, 그 브랜치를 `abandoned`로 닫고 "바뀐 것 없음"이라고 말한다.
3. **검사 함수 하나, 부르는 곳 둘.** `setCheck.judge`(`defcheck.go`)가 합친 세트를 이 순서로 본다. (가) 오버레이를 읽어 표준 모델과 합친 레지스트리가 서는가 (나) 그때의 머리의 오버레이 대비 호환성을 깨는 변경이 없는가(`model check`와 같은 비교 함수 `compareOverlays`) (다) 모든 소스와 매핑이 그 레지스트리로 `CompileSet`되는가 (라) 한도: 조직 속성의 수(대상 하나에 100개, 전체 1,000개)는 (가)의 레지스트리가, 항목·본문·브랜치의 수는 정의 저장소가 본다. 명령은 브랜치를 열기 전에 머리에 변경을 얹은 세트에 이 함수를 부르고(틀린 변경은 아무것도 쓰지 않고 거절한다. 오류는 지금과 같은 문장이다), 병합이 같은 함수를 자기가 만들 세트에 다시 부른다(`mergeCheck`). 두 번째가 실패하는 것은 그 사이에 다른 쓰기가 머리를 옮겼을 때뿐이다.
4. **실패하면 닫는다.** 브랜치를 연 뒤의 걸음이 실패하면 제안과 브랜치를 닫는다. 이유는 병합의 검사가 막았으면 `rejected`, 그 밖(머리가 같은 항목을 바꿔 `stale`, 머리의 비교 후 교체 실패, 저장소 오류)은 `abandoned`다. 오류 문장은 "nothing was merged; the proposal P-… is closed (이유)"에 원인을 붙이고, 머리가 옮겨 간 경우는 지금의 안내("run praxium model check again, then apply", 가져오기는 "run praxium ingest import again")를 앞에 둔다. 닫기마저 실패하면 그렇다고 말하고 브랜치는 다음 실행이 닫는다(결정 5). 병합은 한 번의 원자적 쓰기라서 실패한 병합은 머리도 번호 원장도 올리지 않는다. 그래서 거절된 제안이 받았던 번호는 다음 속성이 받는다(한 번도 기록된 적 없는 번호다).
5. **남은 브랜치의 정리.** 브랜치 이름이 만든 명령의 표시다(저장소에 다른 칸이 없다): 단독 승인으로 끝까지 가는 브랜치는 `one-shot/<명령>`(`one-shot/model-apply`, `one-shot/ingest-import`, `one-shot/ingest-run`), 검토를 기다리게 둔 브랜치는 `review/<명령>`이다. 명령은 브랜치를 열기 직전에 `one-shot/<자기 명령>`인 열린 브랜치 가운데 마지막 수정이 주입받은 시계로 1시간보다 앞선 것을 `abandoned`로 닫고 그 제안 ID를 한 줄로 말한다. 1시간 안의 것은 다른 실행이 쓰는 중일 수 있으므로 두고, 남은 열린 브랜치 수를 한 줄로 말한다(`open branches: N`). 이 실행의 브랜치까지 세어 한도(100개)의 80%를 넘으면 경고한다. 다른 명령의 것, `review/…`, 사람이 연 브랜치는 건드리지 않는다. 닫는 중에 다른 쓰기가 그 제안을 바꿔 비교가 어긋나면 그 브랜치는 두고 센다.
6. **승인 정책은 플래그다.** `model apply`와 `ingest import`의 `-solo-approval`(기본 true)이다. 켜져 있으면 명령의 주체가 자기 제안을 승인하고 승인 기록에 `solo`가 남는다(세트에서는 `proposal_id`로 찾는다). `-solo-approval=false`면 제안을 `in_review`로 두고 "다른 주체의 승인이 필요하고 승인과 병합의 명령은 아직 없다(오픈 베타의 역할과 함께 온다), 그러니 지금은 끌 이유가 없다"를 말하며 종료 코드 1로 끝난다. 정의 저장소에 설정 자리가 생기면(정의의 PostgreSQL 저장) 그리로 옮긴다. `ingest run -data-dir`는 플래그 없이 기본값을 쓴다.
7. **제목과 메시지.** 제안의 요약은 명령의 메시지 전체다(4,000바이트까지, 지금과 같은 한도). 제목은 메시지이고, 200바이트를 넘으면 글자 경계에서 잘라 `...`을 붙인다. 병합한 세트의 메시지는 제목이다(유닛의 규칙). 메시지가 없으면 제목은 `praxium <명령>`이다.
8. **출력.** 저장한 줄이 제안을 말한다: `stored D-12 (1a2b3c4d) by proposal P-…: …`. `model apply --json`에 `proposal_id`, `proposal_state`, 브랜치에 관한 줄(`notes`)이 더해진다. 브랜치에 관한 줄은 결과 줄 앞에 나온다.

## 이유

- **사전 검사를 같은 함수로 두면 틀린 파일이 흔적을 남기지 않는다.** 검사가 병합에만 있으면 오타 하나마다 닫힌 제안이 정의 파일에 영원히 쌓이고, "거절된 가져오기는 저장소를 그대로 둔다"(REQ-704)와 "거절된 apply는 아무것도 쓰지 않는다"(REQ-367)를 지킬 수 없다. 같은 함수라서 두 번 계산하는 비용 말고는 규칙이 둘이 되지 않는다.
- **이름을 표시로 쓰면 유닛을 고치지 않는다.** 브랜치에는 이름, 출처, 작성자 말고 칸이 없고 출처는 `change`, `import`만 받는다. 이름은 사람이 브랜치를 여는 명령이 생겨도 겹치지 않게 앞머리를 예약한다.
- **1시간.** 한 번에 끝나는 명령은 몇 초 안에 끝난다. 1시간이 지난 브랜치는 멈춘 실행의 것이고, 이보다 짧으면 느린 저장소에서 도는 실행의 브랜치를 닫을 수 있다. 시계는 주입받아 테스트가 경계(정확히 1시간은 두고 넘으면 닫음)를 잠근다.
- **검토를 기다리는 브랜치를 닫지 않는 이유.** 정책을 끈 실행은 그 제안을 남기려고 남긴 것이다. 승인 명령이 없는 동안에는 쓸 데가 없지만, 사람이 정한 것을 시계로 지우지 않는다. 한도에 다가가면 경고가 알린다.

## 대안과 기각 사유

- **검사를 병합에만 둔다.** 위의 이유. 실패한 시도의 기록이 필요하면 오픈 베타의 제안 화면이 할 일이다.
- **승인 정책을 번호 원장의 값으로 둔다.** 원장의 값은 내려가지 않으므로 한 번 끄면 켜지 못한다.
- **남은 브랜치를 모두 닫는다 / 닫지 않는다.** 모두 닫으면 다른 사람이 쓰는 중인 브랜치를 닫고, 닫지 않으면 멈춘 실행이 쌓여 한도(100개)에 닿은 뒤 모든 변경이 막힌다.
- **`definitions` 유닛에 "한 번에 끝나는 제안" 연산을 둔다.** 유닛을 고치지 않는다는 결정이 있고, 정책과 검사와 출력이 명령의 일이라서 지금은 명령 쪽에 둔다. `definitions revert`(단계 8)가 같은 틀을 쓴다.

## 결과

- **잠긴 테스트.** 바뀐 것이 없다(`amends_tests: []`). 기존 테스트는 저장된 세트의 모양에서 "세트가 생겼다"와 출력의 앞부분(`stored D-1`)만 단언하므로 그대로 통과한다. 이 결정의 동작은 새 테스트 `osp_test.go`, `osp_flow_test.go`, `osp_sweep_test.go`가 잠근다.
- **바뀐 동작.** 매핑이 쓰는 조직 속성을 폐기 표시하는 `model apply`는 이제 거절된다(매핑을 먼저 고친다). 메시지 없이 저장한 세트의 메시지는 빈 글이 아니라 `praxium <명령>`이다. 200바이트를 넘는 메시지는 세트에서 잘리고 제안의 요약에 전부 남는다. 저장소에 브랜치와 제안이 기록되므로 정의 파일이 그만큼 커진다.
- **남는 한계.** 검토를 기다리는 제안을 승인하거나 닫는 명령이 없다(오픈 베타). 서버는 여전히 다시 시작해야 바뀐 정의를 읽는다(단계 5·7). 실패한 시도의 이유는 닫힌 이유의 종류(`rejected`, `abandoned`)만 저장소에 남고 문장은 출력에만 있다.
