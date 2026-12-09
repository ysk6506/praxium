---
title: ADR-0204 객체 조건 권한 - 범위용 속성의 값으로 읽기 행을 자르는 판정 하나와 질의 스키마의 보안 뷰
kind: decision
status: active
enforced_by:
  - backend/internal/model/rowscope_test.go
  - backend/internal/access/grants_conditions_test.go
  - backend/internal/queryexec/scope_test.go
  - backend/internal/kgread/rowscope_test.go
  - backend/internal/savedquery/scope_test.go
  - backend/internal/model/overlay_file_test.go
touches_protected:
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-definitions.md
  - backend/internal/contract/openapi/openapi.json
  - docs/design-docs/adr/0194-scoped-grants-and-the-durable-audit-record.md
  - docs/design-docs/adr/0080-redesign-storage-and-queries-on-one-postgresql.md
  - docs/design-docs/adr/0050-org-properties-as-overlays-in-the-model.md
updates_docs:
  - docs/design-docs/access-control.md
  - docs/design-docs/query-schema.md
  - docs/design-docs/query-execution.md
  - docs/guides/org-model.md
amends:
  - adr: "0194"
    what: 범위에 객체 조건(`object_conditions`)을 더한다
  - adr: "0080"
    what: 미정이던 행 단위 읽기 범위의 방법을 정한다
  - adr: "0050"
    what: 조직 속성 오버레이가 `scope_key`를 받는다
amends_tests: []
decision_hash: 6c8845bb67965159
---
# ADR-0204 객체 조건 권한 - 범위용 속성의 값으로 읽기 행을 자르는 판정 하나와 질의 스키마의 보안 뷰

## 맥락

권한 부여의 범위는 KG와 타입과 층까지였고, 타입이 선언한 범위용 속성(`scope_key`)의 값으로 읽기를 좁히는 것(REQ-165)은 미정이었다. 자유 SQL과 저장한 질의는 DB에서 직접 읽으므로 응답을 거르는 방식으로는 막을 수 없고, 읽는 길마다 따로 판정하면 한 곳이 빠져 범위 밖 객체가 새어 나간다.

## 결정

1. **판정은 한 곳이다.** 부여의 객체 조건에서 `model.RowScope`(타입 번호별 규칙 목록, 규칙은 범위용 속성 슬롯마다 허용 값)를 한 번 만들고 모든 읽기가 그것으로 판정한다. 부여 하나는 (타입, 조건, 등급 한도) 한 조합이고 여러 부여는 합집합이다. 한 부여의 조건은 모두 맞아야 하고(and) 한 조건의 값은 하나만 맞으면 된다. 조건에 쓴 속성이 타입에 없으면 그 부여는 그 타입을 덮지 않는다. 모델에 없는 이름은 아무것도 덮지 않으므로 실수로 읽기가 넓어지지 않는다.
2. **DB 쪽 막기는 보안 뷰를 쓴다(RLS가 아니다).** 질의 스키마마다 범위가 있는 모델에는 짝 스키마 `q_<kg>_<등급>_r`(시점 고정용 `_r_w`)를 더 만든다. 뷰는 `security_barrier`이고 행을 자르는 조건이 호출자의 조건보다 먼저 실행된다. 호출자의 함수는 범위 밖 행을 받지 못한다(적대적 시험이 확인한다). RLS도 누출 방지 규칙이 같아서 성능은 이득이 없다. RLS를 쓰지 않는 까닭: 등급 역할은 (KG, 등급)마다 하나라 범위가 호출마다 다른 것을 역할에 담을 수 없고, 정책이 저장소의 표에 걸리면 질의 스키마를 거치지 않는 읽기에도 영향을 주며, 범위 없는 호출의 비용이 바뀔 수 있다. 범위 없는 호출자는 지금의 스키마를 그대로 읽으므로 비용이 같다.
3. **호출자의 범위는 트랜잭션 설정이다.** 실행기가 읽기 전용 트랜잭션 안에서 `SET LOCAL ROLE` 전에 `set_config('praxium.row_scope', <JSON>, true)`를 쓴다. 호출자 문장의 `SET`과 `set_config`는 지금도 화면(screen)이 거절하고, 범위 스키마의 뷰만 이 설정을 읽는다. 문자열로 WHERE를 붙이지 않는다. 호출자는 짝 스키마의 이름이나 저장소 표를 이름으로 부를 수 없다(`CheckSchemas`).
4. **어디서 자르나.** 타입 뷰(하위 타입 포함), `object`, `attribute`, `identifier`, `change`, `value_change`, 과거 시점 함수(`_at`)와 큰 반영 중의 시점 뷰, `object_detail`, `link`와 링크 타입 뷰가 같은 판정을 쓴다. 링크는 **양 끝 객체를 모두 읽을 수 있을 때만** 보인다. 한쪽만 보이는 링크는 없는 것과 같다(이웃, 도달 집합, 최단 경로도 걸러진 간선으로만 계산한다). 그래서 읽을 수 없는 객체 너머로는 순회가 이어지지 않는다: 스냅샷 엔진은 숨김 객체를 지나 이어 가며 `via_hidden`을 말하지만(타입으로만 제한된 호출자는 지금대로), 객체 조건이 있는 호출자는 숨김 객체를 지나는 연결로 그 존재를 짐작할 수 없다. 도달 집합은 그만큼 작아질 수 있다. 읽을 수 없는 객체는 숨겨진 객체의 기존 규칙대로 세지도 보이지도 않는다.
5. **성능.** 범위용 속성은 `DefaultSearchSet`에 들어가 식 인덱스가 생긴다. 규칙이 모두 그 속성으로 자르면 인덱스 팔(arm)이 쓰이고 규칙 하나가 자르지 못하면 행마다 판정한다(답은 같다). 인덱스 팔은 일회성 게이트(one-time filter)로 규칙이 없는 타입에서는 실행되지 않는다. 범위 없는 호출자와 부여가 없는 설치는 스키마도 비용도 그대로다. 짝 스키마는 범위용 속성이 있는 모델에서만 만든다.
6. **부여 쪽.** `object_conditions`는 `{속성: [값]}`이고 한 부여에 키 4개, 키마다 값 256개(128자 이하)까지다. `admin`, `auditor`, `ingester`는 조건을 받지 않는다. 조건이 있는 호출자는 DB 길로 읽고(등급은 부여의 가장 낮은 한도: 한 질의는 등급이 하나다), 타입만 제한된 호출자는 지금처럼 스냅샷 엔진을 쓴다. 범위용 속성이 하나도 없는 모델의 KG는 조건 있는 호출을 `forbidden`으로 거절하고 범위 없이 읽히지 않는다.
7. **다른 읽기 길.** 내장 읽기(kgsql)와 REST와 MCP는 같은 `Request.Scope`를 실행기에 넘긴다. 저장한 질의와 그 간선 뷰도 같다. 버전 차이와 목록, 이벤트는 스냅샷 엔진의 `ReadFilter`가 같은 조건을 쓴다(`query.Grants`의 조건은 이미 있었다). 이벤트의 개수는 조건 있는 부여에서는 세지 않고 실패 쪽(fail closed)으로 낮춘다. 소비 이력은 읽은 타입과 속성의 이름만 싣는다(값 없음). 실행 계획(explain)은 범위 있는 호출자에게 거절한다(계획의 행 수 추정이 범위 밖 분포를 드러낼 수 있다). 감사 줄에는 `scoped`가 남는다.
8. **범위가 시점 고정 읽기와 만나면** 범위용 속성은 `versioned`이므로 그 시점의 값으로 판정한다.

9. **조직 속성도 범위용 속성이 될 수 있다.** 표준 모델에는 범위용 속성이 없으므로 조직 오버레이(ADR-0050)가 `scope_key: true`를 받는다("저장한 행에 범위 컬럼이 없다"는 거절 사유가 이 결정으로 없어졌다). 값 종류와 개수의 검사는 모델 검사가 한다. 이 요구(REQ-345)의 변경이라 오버레이 시험의 "scope key 거절" 항목을 없애고 거절이 둘이 됐다(`overlay_test.go`, `overlay_file_test.go`).

## 이유

- 판정이 한 값이므로 읽는 길을 하나 더해도 같은 규칙을 받고, 시험이 DB의 판정과 스냅샷 엔진의 판정을 맞춘다.
- 보안 뷰는 질의 스키마가 이미 읽기의 유일한 문이라는 설계(ADR-0181)에 그대로 얹힌다.

## 한계(알려 둔 것)

- 실행 시간과 카탈로그(`pg_` 뷰의 이름, 행 수 통계)로 범위 밖 객체의 존재를 짐작하는 것까지는 막지 않는다. 실행 계획은 거절하고 짝 스키마 밖은 이름으로 못 부르게 했다.
- 범위 있는 호출자의 비용: 누출 방지 표시가 없는 연산(`LIKE`, 정규식, `numeric` 비교, `jsonb` 연산)은 보안 뷰 안으로 내려가지 않는다(ADR-0080 프로토타입의 측정: 다단계 조인이 느려진다). 이 비용은 범위 있는 호출자만 낸다. 범위 조건 자체는 인덱스를 쓴다.
- 한 질의는 등급이 하나다. 한도가 서로 다른 부여가 섞이면 낮은 쪽으로 읽는다.
- 키로 쓰는 속성이 바뀌어 폐기된 객체는 안전하게 숨긴다(보수적).
- 저장한 질의의 `readAt` 버전 찾기는 범위 없는 스키마로 한다(버전 번호만 읽는다).

## 대안과 기각 사유

- RLS: 위 2번의 이유로 기각.
- 호출자의 문장에 `WHERE`를 문자열로 덧붙이기: 문장을 바꾸는 것이라 우회하기 쉽다. 기각.
- 응답에서 걸러내기: 자유 SQL에는 쓸 수 없다. 기각.

## 결과

마이그레이션은 없다(부여는 신원 저장소의 JSON 레코드이고 짝 스키마는 질의 스키마를 다시 만들 때 생긴다).
