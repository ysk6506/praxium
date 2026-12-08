---
title: ADR-0172 정제 연산 아홉 개, 링크 조건 세 개, 링크의 인자 값(sets_param), 매핑 제안의 첫 형태
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/refine_ops_test.go
  - backend/internal/ingest/linkcond_test.go
  - backend/internal/ingest/sps_param_test.go
  - backend/internal/ingest/suggest_test.go
  - backend/internal/model/sps_params_test.go
  - backend/internal/graph/sps_param_test.go
  - backend/internal/httpapi/ingest_suggest_test.go
touches_protected:
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
updates_docs:
  - docs/guides/ingest-definitions.md
  - docs/product-specs/requirements-ingestion.md
  - docs/product-specs/requirements-model-storage.md
amends_tests: []
decision_hash: 371c7641d7ee6b44
---
# ADR-0172 정제 연산 아홉 개, 링크 조건 세 개, 링크의 인자 값(sets_param), 매핑 제안의 첫 형태

## 맥락

ADR-0008은 정제 연산 14종, 링크 조건 6종, 매핑을 돕는 API를 정했고 구현은 연산 3종과 조건 1종뿐이었다. ADR-0066은 링크의 인자 값(`sets_param`)을 다음 변경으로 미뤘다.
새 수집 흐름은 한 행을 보고 한 행을 내는 연산과, 행마다 키 하나를 내는 링크 조건만 읽는다. 표준 모델은 1차 클로즈드 베타 동안 고치지 않는다(REQ-999).

## 결정

1. **정제 연산 여섯을 더한다.** `split_column`(`separator`, `into`), `select_rename`(`columns`, `rename`), `cast`(`to`), `regex_extract`(`pattern`, `into`), `concat`(`columns`, `separator`, `into`), `lookup_replace`(`table`, `default`, `into`). 모두 한 행을 보고 한 행을 낸다. 만드는 컬럼(`into`)은 입력에 없는 이름이어야 하고, 연산이 읽지 않는 필드는 거절한다. `cast`는 그 종류가 아닌 칸을 그대로 두어 속성이 틀린 칸으로 알리게 한다. `concat`은 한 칸이라도 비면 빈 칸이다(반쪽 이름을 만들지 않는다). `lookup_replace`의 표는 매핑 안의 표이고 다른 데이터셋을 읽는 표는 아니다. 정규식은 RE2이다.
2. **남기는 연산 다섯**: 행으로 펼치기, 컬럼으로 모으기, 조인, 유니언, 중복 행 제거. 행의 개수를 바꾸거나 두 입력을 읽어서 새 흐름의 키별 상태에 맡겨야 한다. 이 빌드는 이름을 알고도 `mapping.refinement.op.unsupported`로 거절한다.
3. **링크 조건 둘을 더한다.** `slot_matches`는 컨테이너와 칸 위치 두 컬럼으로 맞추고 위치는 숫자로 맞춘다(`U42`는 `42`). `in_list`는 `from` 컬럼의 값이 `values`에 있는 행만 링크를 만들고, 링크는 `to` 컬럼 값이 `target`인 행의 객체로 간다. 둘 다 한 행이 키 하나를 내는 틀 안이라 키 조회 방식(`same_key`와 같은 인덱스)을 바꾸지 않는다. `values`와 `target`을 다른 조건에 쓰면 거절한다.
4. **남기는 조건 셋**: `in_range`, `same_parent`, `follow_link`. 범위 검색, 한 행이 여러 끝을 내는 링크, 다른 링크를 따라가는 검색이어서 키 조회로는 되지 않는다.
5. **`sets_param`.** 속성 정의에 `sets_param`을 두고(해시에는 값이 있을 때만 들어간다), 링크 타입의 속성에만 쓴다. 가리키는 인자는 링크 의미의 enum 인자로 링크 타입이 고정하지 않은 것이고, `enum_values`는 인자의 값 전체와 같으며 `required`가 아니고 민감도는 `open`이다. 한 인자를 두 속성이 정하지 못하고 조직 속성은 아직 쓰지 못한다. `model.WrittenParams`가 링크의 속성에서 쓴 값을 읽고 `model.ParamAllowed`가 허용 여부를 정한다. 값을 정하는 순서(`ResolveParams`)와 같은 함수를 쓰므로 수집, 그래프, 읽기가 어긋나지 않는다.
6. **허용 밖의 값.** 수집은 칸의 값만 빼고 링크는 만들며 `invalid_value`로 알리고(이유에 허용하는 값과 기본값으로 계산된다는 말이 있다) 고정값이 허용 밖이면 매핑을 읽을 때 거절한다. 그래프 쓰기는 그런 값이 든 링크가 있는 배치를 `graph_batch_invalid`로 거부한다.
7. **표준 모델의 네 링크 타입(`DEPENDS_ON`, `SECURED_BY`, `MOUNTS`, `PART_OF`)에 속성을 더하는 일은 하지 않는다.** REQ-999가 베타 동안 표준 모델의 고침을 막는다. 그래서 `sets_param`은 만들어 두었지만 표준 모델에서는 아직 쓰이지 않고, REQ-436은 예정으로 남는다.
8. **매핑 제안.** `GET /v1/sources/{source_id}/datasets/{dataset_id}/suggestions?object_type=`이 컬럼 이름과 모델만 보고 속성 제안과 식별 키 제안을 준다. 규칙은 고정이다: 이름이 같다(100), 속성의 다른 이름이다(90), 한쪽이 다른 쪽을 품는다(60), 한두 글자 다르다(50). 50 미만은 제안하지 않는다. 식별 제안은 속성만으로 된 키와 식별자 방식 키 가운데 컬럼이 모두 있는 것이다. 소스의 값은 읽지 않으므로 샘플과 통계는 이 답에 없다.

## 이유와 대안

- 셋이던 연산을 아홉으로 늘리는 데 값싼 길은 한 행을 보고 한 행을 내는 연산뿐이다. 나머지 다섯은 새 흐름의 키별 상태를 먼저 정해야 한다. 옛 실행기에만 넣는 길은 옛 코드를 지우기로 했으므로(계획 2번) 택하지 않았다.
- `in_list`의 목록을 다른 데이터셋의 컬럼으로 두는 길은 한 `to` 행이 여러 끝을 내야 해서 기각했다. 데이터셋의 목록은 `same_key`로 이미 된다.
- 표준 모델을 고쳐 속성을 더하는 길은 기존 PostgreSQL의 KG가 열리지 않게 하므로(REQ-999) 기각했다.
- 요구사항: REQ-115, REQ-116(일부), REQ-227(일부), REQ-420, REQ-436(일부), REQ-437.
