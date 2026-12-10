---
title: ADR-0208 저장한 질의의 REST 저장을 제안으로 하고, 질의의 승인 범위, 민감 등급 상향의 등급, 후보의 값 비교, 깨지는 질의 찾기, 계보의 질의 노드를 정한다
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/queries_change_test.go
  - backend/internal/httpapi/queries_rest_test.go
  - backend/internal/definitions/rules_test.go
  - backend/cmd/praxium/dfc_desk_test.go
  - backend/internal/proposalcheck/proposalcheck_test.go
  - backend/internal/proposalcheck/candidate_test.go
  - backend/internal/lineage/lineage_test.go
touches_protected:
  - docs/product-specs/requirements-definitions.md
  - docs/design-docs/adr/0194-scoped-grants-and-the-durable-audit-record.md
  - docs/design-docs/adr/0195-definition-kinds-candidate-kg-and-first-apply-hold.md
updates_docs:
  - docs/design-docs/saved-queries.md
  - docs/design-docs/definitions-lineage.md
  - docs/guides/operate-the-server.md
amends:
  - adr: "0195"
    what: 결정 6의 후보 KG를 "등급을 낮추는 근거"로 쓴다는 말을 고친다. 후보는 등급을 올리기만 하고 낮추지 않는다(코드가 맞다). 후보는 값이 바뀐 객체도 비교한다
  - adr: "0194"
    what: 저장한 질의와 간선 정의의 승인 범위를 질의가 읽는 타입으로 정한다. 읽는 타입을 알 수 없으면 전체 범위의 승인자만 승인한다
amends_tests: []
decision_hash: 4732b499be07a8dd
---
# ADR-0208 저장한 질의의 REST 저장을 제안으로 하고, 질의의 승인 범위, 민감 등급 상향의 등급, 후보의 값 비교, 깨지는 질의 찾기, 계보의 질의 노드를 정한다

## 맥락

저장한 질의의 REST 저장은 위험 등급, 승인, 드라이 런을 거치지 않고 한 번에 반영하는 길(`proposeOnce`와 단독 승인)로 갔다. 같은 종류가 명령줄과 정의 변경 경로에서는 제안 절차를 지난다. 이 결정은 그 틈과, 검토에서 드러난 이웃한 틈(범위 승인, 등급, 후보 비교, 깨지는 질의, 계보)을 닫는다.

## 결정

1. **REST 저장은 제안이다.** `POST`, `PUT`, `DELETE /v1/saved-queries`는 브랜치와 제안을 만들고 검토를 요청해 드라이 런을 돌린다. 승인 정책이 허락하면(작성자가 승인자 역할이고 `-solo-approval`이 켜졌을 때) 그 자리에서 병합하고, 아니면 검토에서 기다린다. 응답은 `state`(`merged`, `in_review`, `approved`, `unchanged`), `proposal_id`, `risk_grade`, 필요한 승인 수와 받은 승인 수를 알린다. 병합되지 않았으면 202와 `Location`이다. 같은 내용은 `unchanged`다. 등급에 따른 자동 승인은 이 결정에 없다(REQ-220의 정책 자동 병합은 그대로 클로즈드 베타). `definition-items:apply`는 REQ-496의 예외로 두고, 명령줄의 `model apply`, `ingest import`도 그대로다. 서버를 올릴 때 표에만 있던 옛 행을 저장소로 옮기는 일은 그대로 한 번에 한다.
2. **질의의 승인 범위는 읽는 타입이다.** `saved_query`와 `edge_definition` 항목의 소속은 SQL에서 읽은 타입(`type` 범위)이다. 삭제는 머리의 항목 본문을 읽는다. 읽는 타입을 알 수 없으면 전체 범위의 승인자만 승인하고 거절 메시지가 그렇게 말한다.
3. **민감 등급을 올리는 오버레이는 R2다.** 올리면 낮은 등급 호출자가 속성을 잃고, 저장한 질의의 가장 낮은 등급이 오르고, KG 밖의 복사본(FalkorDB 같은)은 옛 값을 가진다. R1이면 읽는 쪽이 모르고 지나간다. 필요한 승인 수는 R1과 같지만 닿는 소스의 첫 적용이 검토를 기다린다. 이유 코드는 `sensitivity_raised`이다. 복사본을 지우는 일은 따로 한다.
4. **후보는 등급을 올리기만 한다.** `WithCandidate`는 낮추지 않는다. 후보에서 닿는 것이 없다는 사실로 정적 등급을 내리면 후보가 모르는 것(소스 선언, 접속)을 놓친다.
5. **후보가 값이 바뀐 객체를 센다.** 객체마다 속성 값의 해시(바뀌는 속성은 빼고)를 비교해 타입별 `modified`를 낸다. 하나라도 바뀌면 R2 이상, 기준 객체의 10% 이상이면 R3이다. 표본이 한도를 넘으면 결과에 알린다. 계산한 후보의 `unchecked`는 `attribute_values`가 아니라 `attribute_ranking`만 남는다.
6. **지우는 항목도 종류와 이름을 가진다.** 지움 항목이 종류와 이름 없이 저장돼 등급이 R3(`kind_unclassified`)이 되고 범위 검사가 지움을 놓쳤다. 지움 항목에 종류와 이름을 적고, 옛 브랜치는 머리의 항목으로 채운다.
7. **깨지는 질의 찾기를 넓힌다.** 타입을 만들던 마지막 매핑을 지우거나 바꾸는 변경과, 간선 정의를 바꾸거나 지우는 변경도 그 뷰 이름을 읽는 저장한 질의를 알린다(이름으로 읽으므로 "깨질 수 있음"이다).
8. **계보에 질의 노드를 둔다.** `saved_query`와 `edge_definition` 노드, 타입에서 질의로, 간선 뷰에서 질의로 가는 `reads` 간선을 SQL 본문이 보여 주는 만큼만 둔다. 타입을 지우거나 간선 정의를 바꾸면 그것을 읽는 질의가 영향받는 항목으로 나온다.
9. **넓은 영향 범위의 개수에 질의를 세지 않는다.** 계보에 질의가 들어와도 "닿는 항목이 10개를 넘으면 R3"의 개수는 타입, 매핑, 소스만 센다. 한 타입을 읽는 질의가 많다는 이유만으로 R3가 잦아지면 승인 피로로 검토가 형식이 된다. 그 변경을 읽는 저장한 질의와 간선 정의는 영향 분석의 `will_break`와 `may_change` 목록과 넓은 범위 이유의 메시지(개수만)로 보인다. 타입을 지워 질의가 깨지는 일은 7항의 깨지는 질의 목록이 알린다.

## 이유

- 한 종류가 두 길로 바뀌면 검토를 건너뛰는 길이 곧 기본 길이 된다.
- 범위가 있는 승인자가 질의를 승인하지 못하면 범위를 쓰는 의미가 없다. 읽는 타입이 가장 가까운 소속이다.
- 속성 값만 바뀌는 변경(열 이름을 바꾸기 따위)은 키가 같아 객체 수가 안 변하므로 값 해시가 없으면 "차이 없음"으로 보인다.

## 결과

- 저장한 질의를 REST로 저장하는 호출은 기본 설정에서 202로 검토를 기다린다. 화면과 에이전트는 `state`를 본다.
- 계보에 질의가 더해져도 넓은 범위의 R3 기준은 그대로다(9항).
- 후보 계산에 값 해시를 더해 표본이 큰 소스에서 계산이 조금 늘고, 한도를 넘으면 표본으로 계산했다고 알린다.
