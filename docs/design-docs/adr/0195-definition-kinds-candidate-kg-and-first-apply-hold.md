---
title: ADR-0195 저장한 질의·간선 정의를 정의 종류로, 후보 KG 드라이 런, 높은 등급 변경의 첫 적용 보류, 서버의 병합 큐 처리
kind: decision
status: active
enforced_by:
  - backend/internal/savedquery/defs_test.go
  - backend/internal/proposalcheck/candidate_test.go
  - backend/internal/pgingest/storedrecords_test.go
  - backend/internal/ingestsvc/fap_first_apply_test.go
  - backend/internal/httpapi/queue_drain_test.go
  - backend/cmd/praxium/defquery_test.go
  - backend/cmd/praxium/firstapply_test.go
touches_protected:
  - docs/product-specs/requirements-definitions.md
  - docs/product-specs/requirements-query-api.md
  - harness/config/api-contract.yaml
  - harness/config/architecture.yaml
updates_docs:
  - docs/design-docs/rest-api-feature-routes.md
decision_hash: d68351f0d1fbf563
amended_by:
  - adr: "0208"
    what: 결정 6의 후보 KG를 "등급을 낮추는 근거"로 쓴다는 말을 고친다. 후보는 등급을 올리기만 하고 낮추지 않는다(코드가 맞다). 후보는 값이 바뀐 객체도 비교한다
---
# ADR-0195 저장한 질의·간선 정의를 정의 종류로, 후보 KG 드라이 런, 높은 등급 변경의 첫 적용 보류, 서버의 병합 큐 처리

## 맥락
저장한 질의(ADR-0186)와 간선 정의는 정의 저장소 밖의 표에 있어 브랜치·제안·승인·개정을 거치지 않았다(REQ-592, REQ-600).
제안의 위험은 정적 계산뿐이라 KG가 실제로 어떻게 바뀔지, 깨질 질의가 있는지 알 수 없었고, 위험한 변경도 첫 실행이 바로 적용됐다(REQ-109, REQ-219, REQ-220, REQ-418, REQ-221).

## 결정
1. **새 정의 종류 둘.** `saved_query`(항목 ID `sq.<id>`)와 `edge_definition`(`ed.<id>`)을 정의 저장소의 종류로 둔다. 본문은 질의 문서와 간선 문서다. 승인 범위 종류는 `query`, `edge`다. 병합 검사가 두 종류의 문서 규칙, 도구 이름 충돌, 뷰 이름 충돌(타입·링크·공통 뷰)을 본다.
2. **표는 저장소를 따라간다.** `saved_query` 표와 REST는 그대로 두고, 저장은 항목을 먼저 쓰고(한 번에 제안·승인·병합) 표를 뒤에 쓴다. 개정 번호는 항목의 개정이고 `If-Match`는 그것을 본다. 서버가 시작할 때와 머리가 바뀔 때와 1분마다 표를 항목에 맞추고, 표에만 있던 옛 행은 한 번 저장소로 옮긴다(`content_hash` 없음이 표지). 데이터 폴더가 없으면 예전처럼 표만 쓴다.
3. **간선 정의는 모든 KG의 질의 스키마에 뷰로 만든다.** 뷰 이름은 id의 `-`를 `_`로 바꾼 것이고 그래프 함수가 그 이름을 간선으로 받는다. 만들 수 없는 KG(모델에 컬럼이 없거나 src·dst 모양이 아님)는 그 KG에서만 `unusable`과 이유(`kgs[].reason`)를 남기고 다른 KG에는 영향이 없다. 쓸 수 있는 가장 낮은 등급은 그 SELECT가 되는 첫 등급이다. 모델 뷰를 덮어쓰지 않도록 뷰에 표지를 달고, 질의 스키마를 계획 해시로 다시 만들 때도 간선은 항목에서 맞춘다. 읽기 경로는 `GET /v1/edge-definitions`다.
4. **계획 설정(REQ-624).** 저장한 질의는 계획의 `work_mem_mb`, `parallel_workers` 두 수만 가질 수 있고(실행기 한도 안), 실행기가 그 값으로 돌린다. 인덱스 사용이나 조인 순서는 질의가 정하지 않는다. 계획이 달라지면 경고만 한다.
5. **후보 KG는 저장된 원본 레코드로만 계산한다.** 소스를 다시 읽지 않고, KG를 건드리지 않는 격리된 메모리 계산이다. 선언한 컬럼이 곧 저장된 셀이라 매핑만 바뀐 경우는 온전히 계산하고, 소스 선언이 바뀌거나 새 소스면 `incomplete`로 보고한다. 데이터셋마다 레코드 상한과 시간 제한을 두고 넘으면 키 해시로 표본을 쓴다. 결과는 타입별 개체·링크 증감, 차이 요약, 깨질 저장한 질의(REQ-594)다. 속성 값 변화는 계산하지 않고 `unchecked`에 적는다.
6. **후보 KG의 쓰임.** 위험 등급에 후보가 보태 닿는 것이 없으면 낮추는 근거가 되고(REQ-220), 선언한 의도의 증감 수를 관찰값과 견주고(REQ-219), 호환을 깨는 변경(식별 규칙, 속성 삭제, 피드 삭제)은 마이그레이션 문서가 없으면 승인·병합이 `migration_required`로 막히고 있으면 후보로 확인한다(REQ-109).
7. **높은 등급의 첫 적용 보류.** R2·R3 제안을 병합하면 계보상 닿는 소스(바뀐 소스, 바뀐 매핑의 소스와 읽는 데이터셋의 소스, 바뀐 타입을 만드는 매핑의 소스)마다 `definition_first_apply` 행을 둔다. 그 소스의 첫 실행은 어떻게 시작했든 `after_review`로 시작해 `awaiting_confirmation`에서 사람의 확인을 기다리고, 확인하면 끝나며 버리면 그대로다. 닿지 않은 소스는 새 정의로 바로 이어서 처리한다(REQ-221).
8. **서버의 병합 큐 처리.** 설정 `-auto-merge`를 켜면 서버가 승인 직후와 30초마다 큐를 차례대로 훑어, 준비된 제안을 시스템 행위자로 병합한다. 준비는 앞선 제안과 같은 항목이 없고, 기준이 낡지 않았고, 지금의 위험이 요구하는 승인을 채웠고, 호환을 깨면 마이그레이션이 있는 것이다. 긴급 리버트는 사람만 병합한다. 승인자 범위는 이 결정의 밖이다.
9. **구조와 번호.** `adapter.savedquery`가 `core.definitions`를 가져올 수 있게 `architecture.yaml`에 더한다. 표 변경은 0020(정의 종류), 0021(첫 적용)이다.

## 결과
- 새 의존성이 없다. 새 코드는 `edge_definition.*`, `saved_query.limits.over_executor`의 `/plan/...` 위치, `migration_required`다.
- 남은 것: 속성 값 변화의 후보 계산, 소스 선언이 바뀐 변경의 후보, 범위를 가진 승인 권한, 계보의 소스·질의 연결.
