---
title: ADR-0262 식별 키의 문맥은 세 개까지 쓸 수 있고, 표준 모델의 모든 타입이 (집합 키만 빼고) 수집으로 만들어진다
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/multictx_test.go
  - backend/internal/ingest/keyaudit_test.go
  - backend/internal/ingest/scalecompile_scale_test.go
  - backend/internal/pgingest/mck_test.go
  - backend/internal/pgduplicates/merge_test.go
  - backend/cmd/praxium/setkey_reject_pg_test.go
  - backend/cmd/praxium/setkey_paths_test.go
  - backend/cmd/praxium/gpu_flow_pg_test.go
touches_protected:
  - docs/design-docs/adr/0138-links-the-contexts-declare-and-keys-of-a-scheme-and-properties.md
  - docs/design-docs/adr/0243-standard-model-version-2-wide-redesign-with-gpu-scheduler-rack-software-ai-agent-and-capacity-planning.md
updates_docs:
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/design-docs/standard-model.md
  - docs/guides/ingest-definitions.md
  - docs/product-specs/requirements-ingestion.md
amends:
  - adr: "0138"
    what: 키의 문맥 구성 요소가 하나가 아니라 셋까지이고, 둘째부터는 식별 색인의 서명에 섞인다
  - adr: "0243"
    what: GPU 수요에서 사용량까지의 흐름이 수집만으로 만들어진다(타입마다 만드는 길을 점검했다)
decision_hash: c77890785d94fff7
amended_by:
  - adr: "0263"
    what: 둘째, 셋째 문맥의 섞기는 되돌릴 수 있는 XOR이고, 부모가 병합되어도 자식을 다시 알아본다
---
# ADR-0262 식별 키의 문맥은 세 개까지 쓸 수 있고, 표준 모델의 모든 타입이 (집합 키만 빼고) 수집으로 만들어진다

## 맥락

표준 모델 2판(ADR-0243)은 GPU 수요에서 사용량까지의 흐름을 위해 만들었다. 수요 신청, 투자 건, 용량 배분, 구매 건, 입고와 설치, 서비스 개시, 할당, 사용 한도와 사용 요약이 이어지고, 읽기 뷰 `allotment_status`가 배분마다 주문, 입고, 설치된 GPU, 한도, 쓴 시간을 견준다. 이 흐름을 수집만으로 만들어 보던 검증 쪽이 `UsageLimit`과 `UsageSummary`를 파일 소스로 만들 수 없어서 행을 데이터베이스에 직접 넣었다. 그러면 수집이 만든 KG가 아니라서 검증이 되지 않는다.

### 원인

두 타입의 키는 링크가 이어 주는 부모를 키의 일부로 갖는다(문맥 구성 요소). 표준 모델이 적은 키는 이렇다.

| 타입 | 키 | 문맥 |
|---|---|---|
| `UsageSummary` | `APPLIES_TO`의 대상, `period_start`, `resource_kind`, `workload_purpose` | 하나 |
| `UsageLimit` | `MANAGED_BY`의 스케줄러, `APPLIES_TO`의 대상, `limit_kind` | **둘** |

조사한 결과는 이렇다.

1. **`UsageLimit`은 어떤 소스로도 만들 수 없었다.** 소스의 종류(파일, HTTP, 데이터베이스, 스트림)와 상관없다. 매핑 언어와 식별 색인이 문맥을 키마다 하나, 그것도 첫 구성 요소로만 받았기 때문이다. 둘을 쓰면 컴파일이 `mapping.identity.context_component_invalid`로 거절했다. 색인의 줄 `object_key(type_no, ctx_no, sig_hash)`의 `ctx_no`가 부모 하나의 번호라서 부모가 둘인 키를 넣을 자리도 없었다. 같은 모양의 키가 `AgentScope`(부모 `PART_OF`, `APPLIES_TO`)와 `SoftwareDeployment`(`DEPLOYS`, `RUNS_ON`)에도 있었다.
2. **`UsageSummary`는 만들 수 있었지만 알려져 있지 않았다.** 문맥의 부모 타입은 피드마다 하나이고(링크 정의의 `to`가 타입 하나인 것과 같다), 대상이 `Queue`, `Person`, `Team`, `Project`, `ApplicationService` 가운데 어느 것인지는 행이 정한다. 그래서 대상 타입마다 피드를 하나씩 쓰면 된다. 평평한 CSV 한 줄(대상의 키 칸이 있는 행)과 대상을 따로 주는 데이터셋 둘 모두 된다는 것을 PostgreSQL 위에서 확인했다. 그런데 안내서의 4.1은 `Rack` 예 하나와 "새 흐름 전용"이라는 말뿐이어서 이 길을 아는 사람이 없었다. 부모가 아직 없으면 행은 `context_parent_missing`이 되므로(대상이 다른 소스가 만들 객체일 수 있다) 부모를 먼저 수집해야 한다.
3. **집합 키 다섯 타입은 처음부터 범위 밖이었다**(`MlagDomain`, `Tunnel`, `OverlaySegment`, `OnCallSchedule`, `Contract`). 키가 "이 링크로 이어진 부모들의 집합"이다. ADR-0086과 [수집 규모의 식별](../ingestion-at-scale-identity.md) 2.1이 뺐고 매핑이 쓰면 `mapping.identity.set_key_unsupported`다. 이 타입들은 파생되는 타입이 아니다. 모델이 파생이라고 하지 않았고 사람이 입력한다.

### 모든 타입의 점검

표준 모델의 객체 타입 221개와 키 321개를 모두 점검했다. 키마다 매핑을 만들어 새 흐름의 컴파일에 넣어 본다(`ingest/keyaudit_test.go`). 부모가 필요한 키는 그 링크가 허용하는 첫 부모 타입과 그 타입의 첫 키를 쓴다. 그래서 점검은 "이 키를 매핑으로 쓸 수 있는가"를 모든 키에서 묻는다.

| 키의 종류 | 키 수 | 만드는 길(평평한 행, 부모와 자식 소스) | 상태 |
|---|---|---|---|
| 식별자 방식 하나(`scheme`) | 67 | 행의 한 칸. 부모 없음 | 된다 |
| 속성만(`components`) | 114 | 행의 칸들. 부모 없음 | 된다 |
| 문맥 하나와 속성들 | 132 | 행에 부모의 키 칸이 있으면 한 줄로. 부모를 다른 데이터셋이나 소스가 만들면 자식 줄에는 부모의 키 칸만 있으면 된다 | 된다. `UsageSummary`는 이 안에 있고 대상 타입마다 피드가 필요하다는 것을 안내서에 적었다 |
| 문맥 둘과 속성 | 3: `UsageLimit`, `AgentScope`, `SoftwareDeployment` | 한 줄에 두 부모의 키 칸. 두 부모는 다른 데이터셋이나 소스가 만들어도 된다 | **이번에 고쳤다** |
| 집합 구성 요소 | 5: `MlagDomain`, `Tunnel`, `OverlaySegment`, `OnCallSchedule`, `Contract` | 없다 | 지원하지 않는다. 이유는 결정 7 |

타입으로 세면 213개는 이미 됐고 3개를 이번에 고쳤고 5개가 지원하지 않는 것이다. 조직이 덧붙이는 부분(`org.` 속성)은 속성만 더하므로 수집이 값을 받는 데는 문제가 없고, 조직 속성은 식별 키에 쓸 수 없다(안내서 `org-model.md`). 새 타입과 새 키를 더하는 길이 없으므로 점검할 키가 늘지 않는다.

## 결정

1. **키는 문맥 구성 요소를 최대 셋까지 가진다.** 모델이 키에 적은 순서대로 속성보다 앞에 놓는다(`ingest.MaxKeyContexts`). 부모의 키(중첩)는 하나까지다. 순서를 틀리거나, 모델 키와 다르거나, 속성이 사이에 끼거나, 한도를 넘으면 컴파일 오류(`mapping.identity.context_component_invalid`)이고 키가 아예 없으면 `mapping.identity.no_such_key`다. 지금의 표준 모델에서 가장 많은 것은 둘이다.
2. **식별 색인은 첫 부모를 `ctx_no`로 그대로 두고, 둘째부터의 부모는 서명에 섞는다.** `sig'` = `sig` ⊕ `ParentMix(2, 부모2의 ref)` ⊕ `ParentMix(3, 부모3의 ref)`(16바이트의 배타적 논리합)이고 `ParentMix`는 부모의 자리와 ref의 `sha256` 앞 16바이트다. 이름은 `graph.MixKeySignature`다. 합이 아니라 되돌릴 수 있는 형식인 이유는 부모가 중복 병합되면 그 부모의 ref를 살아남은 부모의 ref로 바꾼 서명이 필요하기 때문이다([ADR-0263](0263-the-children-of-a-parent-that-a-duplicate-merge-absorbed-are-found-again-by-lines-the-merge-adds-and-a-split-takes-away.md)). SQL과 Go가 같은 식을 쓴다(적용이 쓰는 줄과 식별이 찾는 줄이 같아야 하기 때문이다). 섞는 값은 부모의 **ref**(객체 id의 글)이지 실행이 매긴 번호가 아니다. 검토 요약(ADR-0237 결함 10)이 실행의 번호에 기대면 확인 때 다시 계산한 값이 달라진다. 단일 문맥 키의 줄은 한 글자도 바뀌지 않으므로 기존 데이터와 스키마는 그대로다.
3. **조상의 사슬은 같은 배열 쌍에 구분자로 잇는다.** 준비 행의 `anc_types`와 `anc_sigs`에 첫 문맥의 사슬, 타입 `-1`(빈 서명), 둘째 문맥의 사슬 순으로 넣는다(`ingest.AncestorArrays`). 그래서 테이블이 바뀌지 않는다. 식별(`identify_round`의 `chainSQL`), 새 객체의 id를 묻는 단계(`calc_ask`의 `parent_ref`는 부모들의 ref를 쉼표로 이은 글이고 Go가 `putParents`로 나눈다), 링크 계산(`recompute_links_ctx`)이 같은 사슬을 읽는다.
4. **문맥마다 자식에서 그 부모로 그 링크 타입의 링크를 만든다**(ADR-0138). 링크의 근거는 피드의 것이다. 같은 피드에 같은 링크 타입의 링크 정의를 쓰면 컴파일 오류인 규칙(`mapping.link.duplicates_context`)은 둘째 문맥에도 같다. 한 키에서 같은 링크 타입은 한 번만 쓴다(링크를 가르는 코드는 `ContextKey(순서, 가지)`).
5. **부모가 하나라도 없으면 그 행은 객체를 만들지 않고** `context_parent_missing`을 알린다. 글이 어느 부모(링크 타입, 부모 타입, 그 키의 이름)가 없는지 말하고 값은 쓰지 않는다. 부모를 다른 소스가 만들 때는 그 소스의 첫 실행을 기다린다(안내서 3.4의 기다림).
6. **점검을 시험으로 잠근다.** `TestKauEveryKeyOfEveryTypeOfTheStandardModelCanBeWrittenInAMapping`이 모든 키를 컴파일하고, 못 쓰는 키가 위 다섯뿐이 아니면 실패한다. 모델에 타입과 키를 더하면 이 시험이 그 키를 같이 본다. 만들 수 없는 새 키는 이 목록에 이유 없이 들어올 수 없다.
7. **집합 키는 이번에 하지 않는다.** 이유는 셋이다. (a) 매핑이 부모를 몇 개나 줄지(`MlagDomain`은 둘이고 `Contract`의 소유자는 늘 수 있다)와 한 행에 어떻게 적을지를 정하는 새 문법이 필요하다. (b) 섞는 부모들을 정렬해야 하고 `ctx_no`가 없다. 결정 2의 섞기를 재사용하면 되지만 식별과 링크 계산 양쪽에 "부모 수가 정해지지 않은" 사슬이 새로 필요하다. (c) 흐름(GPU)에 필요하지 않고 다섯 타입 모두 사람이 입력하는 정보다. 다음 결정에서 다룬다(아래 결과의 한계).
8. **GPU 흐름을 수집만으로 만드는 시험을 둔다.** 수요 신청, 투자 건, 배분, 구매 건, 입고한 서버와 GPU, 열린 프로젝트와 서비스, 스케줄러와 작업과 할당, 한도, 사용 요약을 CSV 소스 하나와 HTTP 소스 하나로 만든다. 사용 요약 하나는 스트림 이벤트로 받는다. 그 결과로 `allotment_status`의 숫자(주문, 입고, 설치된 GPU, 한도, 쓴 시간)를 검증하고, 제한 값을 보는 호출자만 `used_gpu_hours`를 읽는다는 것도 REST만으로 확인한다. 같은 소스를 다시 읽으면 바뀌는 것이 없고 시험 수집(trial)은 KG를 바꾸지 않는다.
9. **짧은 따라 하기를 안내서에 둔다.** [수집 정의 형식](../../guides/ingest-definitions.md) 4.1에 문맥이 둘인 키의 쓰는 법과 `UsageSummary`를 대상 타입마다 피드로 쓰는 법을, 그 뒤에 GPU 흐름의 합성 데이터 예를 둔다.

## 이유

- 키가 부모를 갖는 것은 "같은 이름이 다른 곳에 있으면 다른 객체"를 가르려는 것이다. 한도는 "스케줄러 A의 프로젝트 P의 쿼터"와 "스케줄러 B의 프로젝트 P의 쿼터"가 다른 객체여야 하고 프로젝트가 다르면 또 다르다. 두 부모를 모두 키에 넣지 않으면 한도가 겹쳐 합쳐지거나, 하나를 빼서 다른 한도를 같은 것으로 취급한다.
- 첫 부모를 `ctx_no`로 두면 가장 흔한 조회(부모 아래의 객체들)와 기존 줄, 인덱스, 병합 장부가 그대로 쓰인다. 둘째부터를 서명에 섞는 것은 `ctx_no`에 자리를 하나 더 만드는 스키마 변경 없이 키를 가를 수 있는 가장 작은 방법이다. 집합 키의 자리표시자(원소를 정렬해 서명에 섞고 `ctx_no`는 0)와 같은 방향이다.
- 섞는 값을 ref로 하면 부모가 같은 실행에서 만들어지는 때에도 검토 요약이 한 번 만든 것과 확인 때 다시 만든 것이 같다. 번호는 순번이라 두 번째 계산에서 달라질 수 있다.

## 대안과 기각 사유

- **`object_key`에 `ctx2`, `ctx3` 열을 더한다.** 기본키가 바뀌고 모든 줄을 옮겨야 하며 키 줄을 옮기는 병합 장부와 식별의 모든 조인이 바뀐다. 얻는 것은 지금의 서명 섞기와 같은데 비용이 크다. 기각.
- **둘째 부모의 `obj_no`를 섞는다.** 부모가 같은 실행에서 만들어지면 번호가 실행마다 다르다. 검토 요약의 결함 10과 같은 모양의 문제다. 기각.
- **`UsageLimit`을 부모 하나로 줄여 쓰고 둘째는 속성으로 받는다.** 모델의 키가 틀려지고 `ADR-0243`의 표준 키를 어긴다. 같은 키를 쓰는 개발 적재기와도 결과가 달라진다. 기각.
- **집합 키까지 이번에 한다.** 결정 7의 이유로 이번 결정의 범위를 넘는다. 기각하고 다음 결정으로 미룬다.

## 들어가는 길 (진입점)

| 일 | 어디서 | 시험 |
|---|---|---|
| 배치: 파일, HTTP, 데이터베이스 소스의 실행 | `ingest/scalecompile.go`(`contextKey`, `checkContextShape`), `ingest/prepare.go`, `ingest/preparekeys.go`, `pgingest/identify_round.go`(`chainSQL`, `sigSQL`), `identify_end.go`, `identify_decide.go`, `recompute_links_ctx.go` | `pgingest/mck_test.go`, `cmd/praxium/gpu_flow_pg_test.go` |
| 스트림: 이벤트의 `record`는 배치의 행과 같은 매핑으로 읽는다 | 같은 컴파일과 식별. 새 객체는 보통의 수집처럼 적용한다 | `gpu_flow_pg_test.go`(이벤트로 받은 사용 요약) |
| 시험 수집(trial) | 같은 컴파일과 식별을 시험용 스키마에서 한다 | `gpu_flow_pg_test.go`(시험 뒤 KG가 그대로) |
| 검토 요약(ADR-0237) | `pgingest/review.go`: 키 줄의 부모는 ref로 센다 | `mck_test.go`(확인 전후 같은 요약) |
| 중복의 병합과 분리(ADR-0255) | `pgduplicates/ledger.go`가 키 줄을 `(type_no, ctx_no, sig_hash)`로 옮기고 돌려준다. 타입을 가리지 않으므로 문맥이 둘인 객체의 줄도 그대로 움직인다 | `pgduplicates/merge_test.go`(`TestAMergeMovesTheLinesOfAKeyWithTwoContextsAndASplitGivesThemBack`) |
| 키 다시 만들기(해시 키 교체) | 서명은 값의 해시(비밀 키 없음)와 ref로 만든다. 해시 키 교체가 만지지 않는다 | `cmd/praxium/rst_rekey_pg_test.go` |
| 개발 적재기 | 이미 문맥을 몇 개든 받는다(`devload/keys.go`). 이 결정이 맞췄다 | `graph/keymix.go`의 시험과 `kgcodec` 서명 |

## 결과

- `UsageLimit`, `AgentScope`, `SoftwareDeployment`가 수집으로 만들어지고 GPU 흐름이 수집만으로 끝까지 된다. 데이터베이스에 직접 넣는 일이 없어도 `allotment_status`의 모든 컬럼이 채워진다.
- 스키마와 OpenAPI는 바뀌지 않는다. 기존 KG의 줄은 그대로 읽힌다(단일 문맥 키의 서명은 한 글자도 바뀌지 않았다).
- 안내서가 `UsageSummary`처럼 대상 타입이 여럿인 키를 쓰는 법과 GPU 흐름의 예를 갖는다. `scalecompile_scale_test.go`의 "문맥 둘은 거절한다"는 시험은 이 결정이 바꾼 한도에 맞게 고쳤다(키에 없는 문맥 둘은 여전히 `no_such_key`).
- **한계 1: 집합 키 다섯 타입은 수집으로 만들 수 없다. 다음 베타로 미룬다(아래).**
- **한계 2(해결): 부모 객체가 중복 병합으로 다른 객체에 흡수되면** 자식을 다시 알아보지 못하고 새로 만드는 결함이 있었다(문맥이 하나인 키에도 있었다). [ADR-0263](0263-the-children-of-a-parent-that-a-duplicate-merge-absorbed-are-found-again-by-lines-the-merge-adds-and-a-split-takes-away.md)이 병합이 자식의 줄을 살아남은 부모 아래에도 더하고 분리가 돌려주게 해 고쳤다.
- 이 결정의 시험은 PostgreSQL 위의 `pgingest`(식별), 실제 서버의 REST(GPU 흐름), 컴파일과 점검(`ingest`)에 있다.

## 알려진 한계 — 다음 베타로 미룸

`MlagDomain`, `Tunnel`, `OverlaySegment`, `OnCallSchedule`, `Contract`는 이번 결정으로도 수집으로 만들 수 없다. 다음 베타에서 다룬다(부채 대장 TD-0022).

- **이유.** 이 타입들의 키는 "이 링크로 이어진 부모들의 **집합**"이 정체성이다(`Contract`는 소유자들의 집합과 계약 번호, `MlagDomain`은 구성원 둘의 집합). 부모의 수가 행마다 다르고 순서는 정체성에 끼면 안 되므로, 한 행이 부모 여럿을 어떻게 주는지를 정하는 새 매핑 문법이 필요하다. 식별과 링크 계산도 부모 수가 정해지지 않은 사슬을 읽어야 한다. 문법을 정하기 전에 구현하면 이름 없는 약속이 생기므로 결정과 함께 한다.
- **지금 사용자가 받는 동작.** 조용히 틀린 객체를 만들지 않고 정의를 받는 모든 길이 거절하고 코드를 말한다. 길마다 사실은 이렇다.
  - `POST`와 `PUT /v1/mapping-definitions`, `POST /v1/mapping-definitions:validate`, `POST /v1/proposals`(정의 여럿), `POST /v1/trial-ingests`의 후보 매핑: 새 흐름의 컴파일이 거절한다. 저장과 제안과 시험은 HTTP 422이고 문제 코드 `invalid_input.field`, `errors[]`에 `pointer: /feeds/<n>/identity/<m>/components`, `code: mapping.identity.set_key_unsupported`와 글 "the identity keys of type Tunnel name a set of objects, which a mapping cannot write in this build."를 담는다. `:validate`는 200이고 `valid: false`와 같은 문제를 돌려준다. 키에 문맥을 함께 써도(예: `Chassis`를 부모로) 같은 코드다.
  - 오프라인 `praxium ingest import -data-dir`: 실패로 끝나고 오류 줄 끝에 `[mapping.identity.set_key_unsupported]`를 적는다. 데이터 폴더에는 아무것도 쓰지 않는다.
  - 온라인 `praxium ingest import -endpoint`: 이 길은 브랜치에 정의를 담고 제안을 검토에 올린다. 브랜치에 담는 단계는 거절하지 않고, **검토에 올릴 때** 서버가 제안의 검사를 돌려 실패를 `check_failed`로 낸다. 처음 구현은 이 실패를 말하지 않고 "검토 중, 승인 2건 더 필요"만 찍었다(그 제안은 승인해도 병합이 거절한다). 이제 명령이 제안을 다시 읽어 검사 실패의 코드와 글을 말하고, 제안을 닫고 0이 아닌 값으로 끝난다([ADR-0263](0263-the-children-of-a-parent-that-a-duplicate-merge-absorbed-are-found-again-by-lines-the-merge-adds-and-a-split-takes-away.md) 결정 8).
  - 어느 길도 매핑을 저장하지 않으므로 실행이 시작되지 않고 그 타입의 객체는 하나도 생기지 않는다. 다섯 타입 모두 길마다 시험이 잠근다: `cmd/praxium/setkey_paths_test.go`(저장, 검사, 제안, 두 가져오기), `setkey_reject_pg_test.go`(저장과 시험 수집의 후보), `ingest/scalecompile_scale_test.go`(컴파일, 문맥을 함께 쓴 경우 포함).
- **지금 할 수 있는 일.** 다음 베타까지 이 다섯 타입의 객체는 수집으로 만들 수 없다. 다른 타입의 수집에는 영향이 없다.
