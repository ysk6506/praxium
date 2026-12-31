---
title: ADR-0263 중복 병합으로 흡수된 부모 아래의 자식은 병합이 더하는 색인 줄로 다시 알아보고, 분리가 그 줄을 돌려준다
kind: decision
status: active
enforced_by:
  - backend/internal/pgduplicates/ctxmove_test.go
  - backend/cmd/praxium/merged_parent_pg_test.go
  - backend/internal/pgingest/mck_test.go
  - backend/internal/ingest/multictx_test.go
  - backend/cmd/praxium/setkey_paths_test.go
  - backend/cmd/praxium/setkey_reject_pg_test.go
touches_protected:
  - docs/design-docs/adr/0255-a-split-off-object-is-read-again-as-itself-and-a-split-gives-back-all-the-merge-moved.md
updates_docs:
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0255"
    what: 병합이 부모 아래의 자식 줄도 더하고(복사), 분리가 그 줄을 지워 병합 전의 색인으로 돌려준다
  - adr: "0262"
    what: 둘째, 셋째 문맥의 섞기는 되돌릴 수 있는 XOR이고, 부모가 병합되어도 자식을 다시 알아본다
decision_hash: 785e4e09c697e0b1
amended_by:
  - adr: "0265"
    what: 옮긴 색인 줄은 유지하고, 병합과 분리 뒤에 하위 개체의 링크와 값도 그때 다시 계산한다. 결정 4(같은 키의 자식은 후보로 올려 사람이 정한다)는 뒤집어, 부모와 함께 병합한다
  - adr: "0266"
    what: 색인 줄 복사와 충돌 목록을 없앤다. 결정 2의 섞기(XOR)는 남긴다
---
# ADR-0263 중복 병합으로 흡수된 부모 아래의 자식은 병합이 더하는 색인 줄로 다시 알아보고, 분리가 그 줄을 돌려준다

## 맥락

ADR-0262의 독립 검증에서 머지를 막는 결함이 나왔다. 합성 데이터로 재현하면 이렇다.

1. 소스 A(키: 제조사와 일련번호)와 소스 B(키: 시스템 UUID)가 같은 서버를 따로 가지고 있다. `:propose {"verdict":"same","survivor":B}`를 병합하면 A의 서버가 B의 서버에 흡수된다.
2. 소스 C가 그 서버의 자식(`Cpu`, `SoftwareDeployment`)을 수집한다. 자식의 키는 문맥(링크가 이어 주는 부모)으로 서버를 갖는다.
3. 병합 뒤에 C의 정의에 속성 하나를 더하고 "정의가 바뀐 실행"을 받아들이면 `Cpu`가 4에서 6, `SoftwareDeployment`가 4에서 6이 된다. 새 자식이 살아남은 서버 아래에 만들어지고, 이전 자식은 링크가 0인 고아가 된다.

**원인.** 자식의 색인 줄 `object_key(type_no, ctx_no, sig_hash)`는 첫 부모의 번호를 `ctx_no`에 갖고, 둘째, 셋째 부모는 `sig_hash`에 섞여 있다. 병합 장부(ADR-0255)는 부모 객체의 줄만 살아남는 쪽으로 옮기고 자식의 줄은 건드리지 않는다. 소스는 부모를 **부모의 키**로 부르는데, 병합 뒤에는 그 키가 살아남은 부모를 가리킨다. 그래서 자식의 줄(`ctx_no` = 흡수된 부모)을 찾지 못하고 새 자식을 만든다. 문맥이 하나인 키에서도 같다. 이 PR이 만든 결함은 아니지만 문맥이 둘, 셋인 키가 생기면서 넓어졌고 이미 병합된 KG의 데이터를 계속 불리므로 이 PR에서 고친다(ADR-0262 한계 2가 이것이었다).

## 결정

1. **쓰는 쪽에서, 병합할 때 고친다.** 흡수된 객체를 문맥으로 쓰던 색인 줄마다 살아남은 부모 아래의 줄을 하나 더 만든다. 줄은 **복사**다. 이전 줄은 그대로 있고 아무것도 옮기거나 지우지 않는다. 읽는 쪽에서 병합의 사슬을 따라가는 별칭은 두지 않는다. 색인이 유일한 진실이다.
   - 첫 문맥: 서명이 같고 `ctx_no`가 최종 살아남은 객체의 번호인 줄. 흡수된 객체가 `ctx_no`인 줄은 타입마다 기본키의 앞부분(`type_no`, `ctx_no`)으로 찾는다.
   - 둘째, 셋째 문맥: 서명을 부모의 ref로 다시 계산한 줄. 자식 후보는 병합 때 닫힌 링크(`link_hist`)에서 찾고, 그 링크 타입이 자식 타입의 키에서 몇째 문맥인지는 모델의 식별 키로 정한다(`KeyRules.Branches`). 키에 쓰이지 않는 링크로는 줄을 만들지 않는다.
   - 병합이 이어져 있으면(A→B, B→C) 사슬을 따라 최종 살아남은 객체 아래에 만든다.
2. **섞기를 되돌릴 수 있게 바꾼다.** ADR-0262는 둘째, 셋째 부모를 `sha256`으로 섞었다. 흡수된 부모의 ref를 살아남은 부모의 ref로 바꾼 서명을 얻으려면 되돌릴 수 있어야 한다. 서명을 열을 하나 더 두는 방식으로 길게 하면 `sig_hash`가 16바이트라고 가정하는 표와 해시가 모두 바뀌므로, 길이는 16바이트로 두고 섞기만 바꾼다.
   - `sig' = base ⊕ ParentMix(2, ref2) ⊕ ParentMix(3, ref3)`, `ParentMix(k, ref) = sha256("praxium.keyctx.v1" 0x1f k 0x1f ref)`의 앞 16바이트(`graph.ParentMix`). 부모를 바꾸는 것은 `graph.RekeyParent(sig, k, from, to)`로 `from`의 값을 빼고 `to`의 값을 더한다.
   - SQL(`pgingest/identify_round.go`의 `mixSQL`, `xorSQL`)과 Go가 같은 식을 쓰고 시험이 두 결과의 같음을 잠근다. 둘째 이상의 부모를 쓰는 키는 ADR-0262와 함께 이번 베타에서 처음 나가므로 이미 만들어진 서명이 없다. 문맥이 하나인 키의 서명은 바뀌지 않는다.
3. **병합 기록에 만든 줄을 적는다.** `dup_merge.moves`(jsonb, 마이그레이션 0038)에 이 병합이 더한 줄 `[{type_no, ctx_no, sig_hash}]`를 적는다. `NULL`은 아직 이 일을 하지 않았다는 뜻이고(이전 릴리스에서 병합했거나 서버가 도중에 죽었다), 목록은 했다는 뜻이다(빈 목록도). **분리**는 적힌 줄을 지우고 `moves`를 빈 목록으로 한다. 분리한 뒤의 색인은 병합 전과 같다(시험이 줄 단위로 비교한다).
4. **충돌은 조용히 만들거나 합치지 않고 후보로 올린다.** 살아남은 부모 아래에 같은 (타입, 서명)의 줄이 이미 있고 다른 살아있는 객체를 가리키면 그 줄은 더하지 않는다. 그 자식 쌍을 중복 후보로 올린다(판정 `possibly_same`, 점수 0.9, 근거 이름 `same_key_under_merged_parents`, 상태 열림). 사람이 같다고 하면 보통의 병합이다. 그동안 다시 읽으면 살아남은 부모 아래의 자식으로 풀린다. 이미 닫힌(없어진) 객체의 줄과 부딪치면 그 줄은 건너뛴다. 주기적인 후보 검사(`StaleExcept`)는 이 근거의 후보를 낡았다고 닫지 않는다.
5. **손자는 건드리지 않는다.** 자식의 번호가 바뀌지 않으므로 자식을 부모로 하는 줄(`ctx_no` = 자식)은 그대로 맞다. 시험이 `Site → Building → Floor → Room`으로 잠근다.
6. **이미 병합된 KG는 서버가 시작할 때 한 번 고친다.** 세대 단계(`pgschema/generations.go`)는 KG마다 스키마만 더하는 단계이고, 이 일은 병합 장부(`dup_merge`, 전역 표), 객체의 리스, 후보 저장소를 함께 써야 해서 Reconciler만 할 수 있다. 그래서 마이그레이션 0038은 열 하나를 더하는 것뿐이고, 일은 중복 책상(`dupDesk`)이 서버가 시작할 때와 주기적으로 도는 Reconciler 한 번(`Pass`)의 첫머리(`mend`)에서 한다. `moves`가 `NULL`인 병합 기록마다 KG의 리스를 잡고(잡혀 있으면 다음 번으로 미룬다) 한 트랜잭션에서 줄을 만들고 `moves`를 적는다. 같은 일을 두 번 하지 않는다. **이미 생긴 고아 중복은 지우지 않는다.** 줄이 충돌하는 쌍은 후보로 올린다.
7. **운영자가 본다.** 병합마다 감사 사건 `identity_merge_children_found_again`(만든 줄 수 `lines_made`, 올린 쌍 수 `pairs_raised`)을 쓰고, 서버 로그 "the decisions about duplicates were applied"에 `child_lines_made`, `child_pairs_raised`가 있다.
8. **같은 때에 고친 것.**
   - 온라인 `praxium ingest import -endpoint`는 제안을 검토에 올린 뒤 제안을 다시 읽어 검사 실패(`check_failed`)가 있으면 코드와 글을 말하고 0이 아닌 값으로 끝나며 제안을 닫는다. 오프라인 가져오기의 오류 줄도 끝에 코드를 적는다.
   - `context_parent_missing`의 글이 어느 부모(링크 타입, 부모 타입, 그 키의 이름)가 없는지 말한다. 값은 쓰지 않는다.
   - 확인을 기다렸다가 적용한 실행의 보고(풀리지 않은 행, 기다리는 행)가 바로 적용한 실행의 것과 같은지 시험이 잠근다.

## 이유

- 색인이 정체성의 유일한 진실이다. 읽을 때 병합의 사슬을 따라가면 모든 식별 조회마다 병합 표를 조인하고, 색인이 아닌 곳이 정체성을 정하게 된다. 줄을 더하는 쪽이 읽기 경로를 바꾸지 않는다.
- 복사하고 지우지 않으면 분리가 단순하다. 적힌 줄만 지우면 병합 전의 색인이 된다. 옮기는 방식은 분리가 어디서 왔는지를 줄마다 되짚어야 한다.
- 되돌릴 수 있는 섞기는 열을 더하거나 서명을 길게 하는 것보다 작은 변경이다. 서명의 길이가 16바이트인 표가 많다(`typeHash16`, 키 행의 요약).
- 충돌을 후보로 올리는 것은 ADR-0255가 "같은 것인가는 사람이 정한다"고 한 원칙과 같다. 서버가 두 자식을 합치면 한쪽의 속성을 조용히 잃는다.

## 대안과 기각 사유

- **읽을 때 병합의 사슬을 따라 부모를 푼다(별칭).** 모든 식별 조회와 링크 계산, 검토 요약이 사슬을 알아야 하고 색인이 정체성의 유일한 진실이라는 성질이 깨진다. 기각.
- **병합할 때 자식의 줄을 옮긴다(복사하지 않는다).** 분리가 옮긴 줄을 되돌리려면 어느 줄이 어디서 왔는지를 줄마다 적어야 하고, 충돌하는 줄은 옮길 수 없어 규칙이 둘이 된다. 복사는 더한 줄을 적어 두는 것으로 끝난다. 기각.
- **고아가 된 자식을 자동으로 합친다.** 조용히 두 객체를 합치는 일이다. 사람이 판정하게 후보로 올린다. 기각.
- **세대 단계(DDL 단계)나 마이그레이션 SQL로 고친다.** 병합 장부는 전역 표이고 KG마다의 리스와 후보 저장소가 필요하다. 마이그레이션은 열 하나만 더하고 일은 Reconciler가 한다(결정 6). 기각.

## 들어가는 길 (진입점)

| 일 | 어디서 | 시험 |
|---|---|---|
| 중복 병합(제안의 병합, 자동 적용) | `duplicates/apply_task.go`의 `applyMerge`가 `Ledger.Merged` 직후(리스를 쥔 채) `recontext`를 부른다. 줄은 `pgduplicates/recontext.go` | `pgduplicates/ctxmove_test.go`, `cmd/praxium/merged_parent_pg_test.go` |
| 분리 | `pgduplicates/ledger.go`의 `Split`이 `moves`에 적힌 줄을 지우고 `moves`를 `[]`로 한다 | `ctxmove_test.go`(병합과 분리 뒤의 색인이 병합 전과 같음), `merged_parent_pg_test.go`(병합, 분리, 다시 읽기) |
| 업그레이드(이미 병합된 KG) | `Reconciler.Pass`의 `mend`. `cmd/praxium/dupdesk.go`가 서버 시작과 주기마다 `Pass`를 돌린다 | `ctxmove_test.go`(`moves`가 NULL인 기록, 줄을 지운 뒤 새 자식이 있는 경우) |
| 정의가 바뀐 실행, 다음 실행(배치) | 식별이 색인 줄을 찾는다. 살아남은 부모 아래의 줄이 있으므로 자식을 다시 알아본다 | `merged_parent_pg_test.go`(문맥 하나와 둘) |
| 스트림, 시험 수집, 검토 요약 | 같은 식별을 쓴다. 따로 고칠 것이 없다 | `pgingest/mck_test.go`(SQL과 Go의 서명이 같음) |
| 후보 검사(`scanAll`) | `StaleExcept`가 `same_key_under_merged_parents` 후보를 닫지 않는다 | `ctxmove_test.go`(충돌 시험) |
| 키 다시 만들기(해시 키 교체) | 서명이 값의 해시와 ref로 만들어진다. 이 결정이 만지지 않는다 | `rst_rekey_pg_test.go` |

## 결과

- 병합 뒤 정의를 바꿔 다시 계산해도 `Cpu`, `SoftwareDeployment`의 수가 그대로다(문맥 하나와 둘). 병합, 분리, 다시 읽기는 병합 전의 KG와 같은 결과를 낸다.
- 마이그레이션 0038(`dup_merge.moves`)이 하나 늘고 OpenAPI는 바뀌지 않는다.
- **한계 1.** 병합이 이어졌을 때(A→B, B→C) 앞 병합(A→B)을 분리하면서 뒤 병합(B→C)이 활성이면, 뒤 병합이 복사해 간 줄이 남는다. 사슬 병합의 분리는 뒤에서부터 하는 것이 맞고 이 한계는 ADR-0255의 규칙과 같다.
- **한계 2.** 이미 닫힌(없어진) 객체의 줄과 부딪친 줄은 후보로 올리지 않고 건너뛴다. 그 줄은 쓰이지 않는다.
- **한계 3.** 두 자식이 살아남은 부모 아래에서 같은 키로 수렴하는 것은 후보로 올리는 데까지다. 합치는 것은 사람이 한다.
- **한계 4.** 이 결정 이전에 고아가 된 자식(이미 병합된 KG의 중복)은 지우지 않는다. 시작할 때의 수리가 줄을 더하고, 이미 두 자식이 있으면 쌍을 후보로 올려 사람이 합친다.
