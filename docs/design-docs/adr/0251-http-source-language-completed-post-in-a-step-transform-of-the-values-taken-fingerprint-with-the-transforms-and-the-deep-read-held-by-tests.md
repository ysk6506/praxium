---
title: ADR-0251 HTTP 소스 정의 언어의 남은 틈을 닫는다 - 단계 안의 POST, 앞 단계 값의 변환, 변환을 담은 선언 지문, 깊이 5의 읽기를 지키는 시험
kind: decision
status: active
enforced_by:
  - backend/internal/httpsource/hcp_steps_test.go
  - backend/internal/ingest/tdh_declhash_test.go
  - backend/internal/pgingest/tdh_incremental_test.go
  - backend/cmd/praxium/hcp_depth_test.go
  - backend/cmd/praxium/kmftmp_test.go
  - backend/cmd/praxium/hcp_curl_test.go
  - backend/cmd/praxium/hcp_guide_test.go
  - harness/src/checks/api-breaking.test.ts
  - backend/internal/ingest/hcp_readerrors_test.go
  - backend/internal/ingest/planconsumes_test.go
  - backend/internal/httpsource/hcp_adr_example_test.go
  - backend/internal/pgingest/unr_unread_test.go
  - backend/internal/ingest/hns_notsent_test.go
  - backend/internal/httpapi/hns_notsent_rest_test.go
  - backend/cmd/praxium/hns_notsent_pg_test.go
  - apps/web/src/run-outcome-screen.test.tsx
touches_protected:
  - harness/src/checks/api-breaking.ts
  - harness/src/checks/api-breaking.test.ts
  - docs/design-docs/adr/0237-numbers-and-sets-that-guard-a-run-follow-the-declaration-and-the-content-not-the-runs-own-numbers.md
  - docs/design-docs/adr/0239-http-source-definition-language-as-one-chain-of-steps-form-bodies-paths-links-and-transforms.md
updates_docs:
  - docs/design-docs/sources-and-adapters.md
  - docs/design-docs/ingestion-at-scale.md
  - docs/product-specs/requirements-ingestion.md
  - docs/guides/ingest-definitions.md
amends:
  - adr: "0237"
    what: 선언의 지문에 칼럼 변환과 단계의 값을 더한다(결정 3)
  - adr: "0239"
    what: 단계 안의 POST와 앞 단계 값의 변환 `from.transform`을 더하고, 예 4의 `expand`가 `items`가 빈 단계를 읽는 틀린 쓰임을 바로잡는다(결정 1, 2, 10)
decision_hash: 7efccc23eb0d2f82
---
# ADR-0251 HTTP 소스 정의 언어의 남은 틈을 닫는다

## 맥락

실제 API 수집에서 찾은 결함을 ADR-0237과 ADR-0239가 고친 뒤에, 독립 검증이 같은 뿌리의 틈 몇 개를 더 찾았다. 하나씩 덧대어 고치지 않고, 정의 언어(단계, 값, 변환)와 그것을 지키는 선언 지문과 시험이 서로 맞물리는지를 한 번에 본다.

1. **단계 안에서 POST를 쓸 수 없다.** 단계를 읽는 숨은 데이터셋(`hiddenStep`)이 데이터셋의 `post_reads`를 받지 못해, 단계의 요청이 POST이면 정의가 "post_reads를 말하라"며 거절됐다. 말할 곳도 없었다(소스의 `read`에 `post_reads`를 써도 같은 오류였다). 폼 본문만 받는 export API나 id를 본문으로 받는 상세 API는 단계로 읽을 수 없었다. 이것을 시험하다가 같은 뿌리의 것이 하나 더 나왔다: 본문의 `{from.이름}`이 값으로 바뀌지 않고 글자 그대로 나갔다(`{parent.이름}`만 바뀌었다).
2. **앞 단계의 값을 다듬을 수 없다.** 응답이 링크(`/Systems/S1/`)를 주는데 다음 요청의 경로나 질의나 본문에는 id(`S1`)만 넣어야 하는 API가 있다. 컬럼에는 변환(ADR-0239)이 있지만 `from.values`에는 없어서, 링크는 "경로의 한 마디가 될 수 없는 값"으로 거절되고 읽기가 "본 것만"으로 끝났다.
3. **선언의 지문이 변환을 모른다.** ADR-0237의 지문은 칼럼의 이름, 경로, 값, 선택 여부만 담아서, 칼럼의 `transform`만 바뀐 정의는 리비전이 오르지 않았다. 증분 소스는 옛 변환으로 보관한 칸과 새 변환으로 받은 칸을 섞었다. 단계를 읽는 데이터셋은 읽는 단계의 `items`(`records_path`)도 지문에 없었다.
4. **지켜야 할 것을 시험이 지키지 않는다.** 단계의 깊이는 4까지만 시험했고(상한은 5), 단계 안의 POST와 끝까지(서버 실행과 트라이얼) 도는 시험이 없었다. 서버가 임시 폴더에 쓰는 일(ADR-0238)을 위해 매니페스트에 둔 `/tmp` 볼륨을 지키는 시험이 없고 `Containerfile`의 머리 주석이 낡았다. `ingest import`와 `ingest init`이 알려 주는 `curl` 예시에 실행 시작에 꼭 필요한 `Idempotency-Key`가 없어서, 그대로 치면 거절됐다.

## 결정

1. **단계 안의 POST를 쓸 수 있게 한다.** 단계 하나는 그 단계를 읽는 숨은 데이터셋으로 검사하고 읽는다(ADR-0239). 숨은 데이터셋은 데이터셋의 `post_reads`를 이어받고, `read`를 읽는 데이터셋은 데이터셋의 것과 `read`의 것 가운데 하나라도 참이면 참이다(`stepLine.post`). 말하지 않은 POST는 전처럼 `source.request.post_not_declared`이고, 오류 위치는 그 단계의 `request.method`다. 폼 형식과 본문은 요청의 필드라 전과 같이 따라간다. 본문의 `{from.이름}`은 `{parent.이름}`과 같이 값 전체일 때 그 값(글자나 정수)으로 바뀐다. 데이터셋을 쓴 대로 보관하므로 `post_reads`는 다시 쓰지 않는다(`normalizeDataset`이 읽은 대로 되돌린다).
2. **앞 단계의 값은 `from.transform`으로 다듬는다.** `from`(그리고 짧은 쓰기인 `parent`)에 `transform`을 더한다. 값은 `values`의 이름에서 컬럼의 `transform`과 같은 연산 목록(`trim`, `lower`, `upper`, `last_segment`, `prefix`, `suffix`, `match`, `map`, `epoch_seconds`, `epoch_millis`, 세 개까지)이다. 변환은 값을 읽어 낸 바로 뒤(`pickTyped`)에, 값을 보낼 수 있는지 거르기 전에 한다. 그래서 다음 요청의 경로, 질의, 본문, `follow`와 `^.이름`으로 읽는 값이 모두 다듬은 값이다. 변환의 결과는 글자다(JSON 본문에도 글자로 들어간다). 변환이 값을 못 만들면(일치 없음, 빈 값) 그 값은 보내지 않고 읽지 못한 값으로 센다(5%와 3개의 규칙은 그대로다). 정의 검사는 값에 없는 이름, 연산이 없는 목록, 쓸 수 없는 연산, 네 개 이상을 정의 오류로 거절한다: 단계는 `source.from_values_invalid`, 부모 블록은 `source.parent_invalid`이다(새 코드를 만들지 않는다). 경로에 넣는 값은 전과 같이 한 마디여야 한다: 슬래시와 역슬래시, 인코딩된 구분자, 점 마디가 남은 값은 거절한다. 거절한 값은 보내지 않고, 그 까닭(값 자체가 아니라 고정된 문구)은 실행의 경고 `values_not_sent`와 보고서의 `not_sent` 개수로 나온다(결정 11, 이벤트에는 붙지 않는다). 슬래시이면 `last_segment`를, 링크의 마지막 마디에 인코딩이 남았으면 `match`로 필요한 부분을 뽑으라고 안내한다.
3. **선언의 지문이 변환과 단계를 담는다.** 칼럼의 `transform`을 지문에 넣는다. 단계를 읽는 데이터셋(HTTP)은 읽는 단계의 `items`, `response_format`, `missing_array`, `max_elements`, `expand`를 지문에 넣는다(지금까지는 데이터셋의 `records_path`가 비어 있어서 빠졌다). 컬럼이 `^.`로 앞 단계가 받은 값을 읽거나 단계에 `from.transform`이 있을 때만 단계의 `id`와 `from.values`, `from.transform`을 넣고, 부모 블록도 같다. 값을 받는 경로는 그 값이 칸에 들어갈 때만 칸을 정하므로, 그렇지 않으면 빼서 이미 보관한 소스가 올린 뒤 가짜 리비전 올림을 겪지 않게 한다. 요청의 경로, 질의, 본문, 이름, 메모는 칸을 정하지 않으므로 넣지 않는다(ADR-0237의 원칙 그대로). 결과: 이 가운데 하나만 바뀌어도 `decl_rev`가 오르고(ADR-0237 결정 1), 증분 소스의 다음 실행은 전체 읽기이며 그다음은 다시 커서 뒤부터다.
4. **시험이 나머지를 지킨다.**
   - 단계 안의 POST(폼과 JSON, 데이터셋의 `steps`와 소스의 `reads` 모두)와 거절.
   - `from.values`의 변환으로 링크에서 id를 뽑아 다음 요청의 경로, 질의, JSON 본문, 폼에 넣기. 부모 블록의 변환. 정의 오류.
   - 깊이 5의 하이퍼링크 소스(마지막 단계는 링크 끝의 id를 POST)를 가짜 서버로 서버 실행과 트라이얼로 끝까지 읽기.
   - 선언 지문이 변환만 바뀌어도 바뀌고, 라벨이나 요청 경로만 바뀌면 그대로이며, 증분 소스가 그다음 실행에서 전체를 읽고 이어 커서 뒤부터 읽기(PostgreSQL).
   - 서버 매니페스트에 임시 폴더용 쓰기 가능한 디스크 볼륨과 크기 상한이 있고 루트 파일 시스템은 읽기 전용이며, `Containerfile`의 머리 주석이 그것을 말하기.
5. **능력 표시.** 소스의 `read`를 읽는 데이터셋은 그 `read`의 단계가 POST이거나 `read`가 `post_reads`를 말하면 능력 `post_read`를 가진다(`SourceDatasetCapabilities`). 지금까지는 데이터셋 자신의 `steps`만 보았다.
6. **안내와 계약.** `ingest import`와 `ingest init`이 알려 주는 첫 실행의 `curl` 예시에 `Idempotency-Key`를 넣는다. 정의 안내서(두 복사본이 같다), 설계 문서, 정의 본문의 계약 스키마(`DefFrom.transform`, `DefParent.transform`: 더하는 선택 필드), 정의 오류 코드의 설명을 고친다. 계약에서 필드만 더하므로 깨는 변경이 아니다.
7. **깨는 변경을 세는 검사를 고친다.** 새 선택 필드(`transform`) 아래의 필수 키는 깨는 변경이 아니다(이름 있는 속성만 새 선택 필드로 센다. 맵의 값 스키마 `/*`나 배열의 원소 `[]`는 센다고 하지 않는다. 이미 있던 맵에 값 스키마가 생겨 필수 키가 더해지면 깨는 변경이다). 기준 계약을 쓰는 클라이언트는 그 필드를 보내지 않으므로, 그 아래의 키가 필수여도 이미 있는 요청이 거절되지 않는다. 그런데 검사(`api-breaking.ts`)는 새 배열 필드의 원소 키를 "새 필수 키"로 세어 거짓 경고를 냈다. 본문의 새 선택 필드 아래에 새로 생긴 키는 깨는 변경으로 세지 않는다. 필드 자체가 필수이거나 이미 있던 필드 아래의 새 필수 키는 전처럼 센다(`api-breaking.test.ts`가 지킨다). 그래서 이 ADR은 `breaks_contract`를 선언하지 않는다.
8. **정의 오류와 걸러낸 값의 까닭을 다듬는다.** 읽기의 단계에서 나온 정의 오류는 읽기에서 한 번만 알리고, 그 읽기를 쓰는 데이터셋마다 되풀이하지 않는다. 오류의 `params.read`가 그 읽기를 가리킨다(`source.steps_invalid`와 `source.from_values_invalid`의 값에 `read`를 더했다). 단계의 요청 오류는 메시지에 단계가 속한 데이터셋이나 읽기와 단계의 이름을 쓰고, 숨은 데이터셋의 이름 `step`을 데이터셋 자리에 쓰지 않는다. 인코딩된 슬래시, 점, 역슬래시가 변환 뒤에도 남아 걸러진 값의 까닭은 `last_segment`나 `match`로 필요한 부분만 뽑거나 원본에서 인코딩하지 않은 값을 받으라고 알린다. 변환 `match`와 `map`은 디코딩하지 않으므로 디코딩하라고는 쓰지 않는다. 값 자체는 싣지 않는다.
9. **쓰는 곳이 없는 데이터셋의 레코드는 바뀐 것으로 세지 않는다.** 쓰이지 않은 채 굳은 레코드는 전부터 다시 읽어 바뀐 것으로 세었다(찾지 못한 객체나 참조를 다시 찾아 보게 하려는 것이다). 그런데 매핑의 피드와 정제가 읽지 않는 데이터셋(`Plan.Consumes`)은 다시 찾아 볼 것이 없어서, 원본이 그대로여도 실행마다 바뀐 것으로 세어졌다. 읽는지는 피드가 읽는 데이터셋과 정제에서 시작해, 정제의 입력과 `join`의 `with`, `union`의 `inputs`를 따라가고, 행 연산으로 계획이 만든 파생 데이터셋의 입력(파생 위의 파생까지)도 따라가 정한다. 이런 데이터셋의 레코드는 행이 같으면 같은 것으로 센다. 읽는 데이터셋의 동작은 그대로다.
10. **ADR-0239의 예 4를 바로잡는다.** `expand`는 단계의 `items`가 가리키는 배열의 원소 안에 있는 배열을 펼친다(ADR-0239 결정 2). 예 4는 `items`가 빈 단계(루트 객체 하나가 레코드인 단계)에 `expand`를 써서 검사기가 거절하는 정의였고, `from.values`의 값을 배열로 쓴 곳도 틀렸다. 루트 객체 안의 배열을 펼치는 쓰임은 `items`가 있어야 한다는 규칙을 그대로 두고 예를 고쳤다(`ds_nic`은 어댑터 배열을 품은 `Members`를 읽는 `systems` 단계를 읽는다). 고친 예는 시험이 ADR 본문에서 그대로 꺼내 끝에서 끝까지 읽는다.
11. **보내지 못한 값은 실행 결과의 경고로 알린다.** 앞 단계의 값을 요청에 보내지 못해 불완전해진 데이터셋은 이유를 DB에만 두지 않는다. 읽는 쪽이 이유별 개수를 세어(`Completeness.NotSent`, 고정된 글이고 값은 없다) 실행의 받은 데이터셋 줄에 저장하고(`report.datasets[].not_sent`), 결과를 만드는 한 곳(`ingest.OutcomeOf`)이 `ingest.DatasetWarning`으로 데이터셋마다 경고 하나(`values_not_sent`)를 만든다. 그래서 실행과 목록과 시험 수집, 명령줄의 글과 `-json`, 웹의 실행 화면이 같은 경고를 보여 준다. 보고서는 실행의 기록에 저장되므로 서버를 다시 시작해도 남는다(ADR-0250의 경고처럼). 이유의 글은 소스를 살펴볼 수 있는 역할만 읽는다(`WithoutSamples`가 글을 비우고 개수는 남긴다). 데이터셋과 코드마다 경고 하나이고 이유가 여럿이면 한 글에 이어 쓴다(원인의 글은 300자에서 잘린다). 안내서는 이벤트가 이유를 가진다고 말하지 않고 경고와 보고서를 말한다.

## 이유

- 같은 모델(단계 = 숨은 데이터셋)을 다시 쓴다. 단계 안의 POST는 새 기능이 아니라 숨은 데이터셋이 데이터셋의 설정을 빠뜨린 것이고, 값의 변환은 컬럼의 변환을 같은 연산 목록과 같은 검사로 한 번 더 쓴다. 새 연산도 새 문법도 새 오류 코드도 없다.
- 변환을 값을 읽어 낸 자리 하나(`pickTyped`)에서 하므로 경로, 질의, 본문, `follow`, `^.`가 같은 값을 본다. 값마다 쓰는 자리에서 따로 다듬으면 자리마다 달라질 수 있다.
- 선언 지문은 "칸을 정하는 것"만 담는다는 ADR-0237의 원칙을 변환과 단계에도 적용한 것이다. 변환은 칼럼의 칸을 정하므로 빠져서는 안 되었고, 단계의 값은 칸에 들어갈 때만 넣어서 올리기 전의 소스를 흔들지 않는다.
- 상한과 깊이를 시험으로 지킨다: 정의 언어의 가장 깊은 읽기가 서버와 트라이얼에서 끝까지 도는지를 한 번 본 적이 없으면 상한은 약속이 아니다.

## 대안과 기각 사유

- **`values`의 값을 `{path, transform}` 객체로도 쓰게 한다.** 이미 쓰는 정의(글자)를 그대로 두려면 글자나 객체를 둘 다 읽어야 해서 스키마에 `oneOf`와 읽는 코드가 더 든다. 이웃 필드 `transform`은 기존 정의를 건드리지 않고 이름으로 값에 붙는다. 기각.
- **요청의 자리 표시자에 변환을 쓴다(`{from.id|last_segment}`).** 새 문법이고 같은 값을 여러 곳에 쓰면 되풀이한다. 변환이 값을 받는 쪽(`from`)에 한 번만 있는 것이 읽기 쉽다. 기각.
- **POST를 `post_reads` 없이 단계에서 허용한다.** `post_reads`는 이 POST가 읽기만 한다는 선언이고 승인 분류가 그것에 기댄다(본문이 시크릿과 함께 나갈 수 있다). 단계라고 선언을 빼면 안전장치를 우회하는 길이 된다. 기각.
- **지문에 요청 전체를 넣는다.** 경로 한 글자나 이름을 고쳐도 모든 레코드를 다시 받는다. ADR-0237이 이미 기각한 길이다. 기각.
- **변환한 값을 숫자로 되돌린다.** 변환의 결과는 글자이고 JSON 본문에서 숫자가 필요하면 상대가 글자도 받는 경우가 많다. 규칙을 하나로 두려고 글자만 한다. 필요가 나오면 그때 연산 하나를 ADR로 더한다. 보류.
- **링크에 슬래시가 있어도 경로에 넣는다(조각마다 인코딩).** 상대가 `%2F`를 어떻게 읽는지 알 수 없고 경로 조작(`..`)의 길이 된다. 한 마디만 허용하는 지금의 안전 규칙을 그대로 둔다. 기각.

## 알려진 한계

- 변환의 결과는 글자이므로, JSON 본문에 숫자로 넣어야 하는 값은 변환 없이(앞 단계의 정수를 그대로) 쓴다.
- 단계를 읽는 데이터셋은 지문에 읽는 단계의 `items` 같은 것이 새로 들어가므로, 변환을 쓰지 않아도 이 변경을 올린 뒤 첫 실행은 전체를 한 번 읽는다. 옛 지문이 덜 담았을 뿐이고, 한 번 더 읽는 것 말고는 해로운 일이 없다. 변환과 `^.`를 쓰지 않는 부모 블록과 앞 단계의 값은 지문에 들지 않는다.
- 지문은 요청(경로, 질의, 본문)을 담지 않는다. 요청이 바뀌어 같은 칸에 다른 내용이 들어오는 것은 지문이 알아채지 않는다(ADR-0237의 한계와 같다).
