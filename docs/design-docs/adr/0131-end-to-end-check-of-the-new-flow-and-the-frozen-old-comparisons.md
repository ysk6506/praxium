---
title: ADR-0131 새 수집 흐름의 끝에서 끝까지 적합성 테스트(ingestpgcheck)와 옛 대조 테스트의 얼린 기대값
kind: decision
status: active
enforced_by:
  - TLOCK001
  - backend/internal/ingestpgcheck/ipc_accept_test.go
  - backend/internal/ingestpgcheck/ipc_whole_test.go
  - backend/internal/pgingestmake/frz_rdf_test.go
  - backend/internal/pgingestmake/frz_idn_test.go
  - backend/internal/pgingestmake/frz_exp_test.go
  - backend/internal/pgingestmake/frz_rcl_test.go
  - backend/internal/pgingestmake/frz_rcp_test.go
touches_protected:
  - harness/config/architecture.yaml
  - harness/config/test-lock.json
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/adr/0086-redesign-ingestion-for-tens-of-millions-of-objects.md
updates_docs:
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/ingestion-at-scale-identity.md
amends:
  - adr: "0086"
    what: 결정 34의 ingestpgcheck에 두는 테스트와 결정 35의 옛 테스트를 지우는 변경의 나눔
decision_hash: 58edbaa1946b1f37
amended_by:
  - adr: "0138"
    what: 알려진 한계 가운데 문맥 링크와 스킴을 이름 짓는 속성 키
---
# ADR-0131 새 수집 흐름의 끝에서 끝까지 적합성 테스트(ingestpgcheck)와 옛 대조 테스트의 얼린 기대값

## 맥락

새 흐름의 실행기(ADR-0129)와 안전장치(ADR-0130)가 들어와 수집이 파일에서 PostgreSQL의 KG까지 새 흐름만으로 돈다. 옛 길(`ingest.Runner`, `State`, 파일 상태 저장소)을 지우려면(I-7d2) 두 가지가 먼저 있어야 한다.

- [ADR-0086](0086-redesign-ingestion-for-tens-of-millions-of-objects.md) 결정 34의 테스트만 있는 유닛 `adapter.ingestpgcheck`이 없었다. 수집으로 만든 KG와 개발 적재기(`adapter.devload`)의 KG가 같은지는 옛 길로만 확인했고(`ingestcheck`, `pgcheck`), 옛 길은 문맥 키를 만들지 못해 표준 타입의 일부만 견줬다.
- `adapter.pgingest`의 테스트 여럿이 같은 캡처를 옛 `Runner`와 새 흐름에 주고 둘을 견준다. 옛 길을 지우면 기준이 사라진다. 설계 책임자의 결정(I-7 결정 5): 삭제 전에 대조 결과를 기대값으로 얼리거나(가) 개발 적재·전체 계산(I2)을 기준으로 바꾼다(나). 테스트 안에 옛 코드를 남기는 안(다)은 기각했다. 단언이 약해지면 멈추고 보고한다.

나눔에서 이 변경은 I-7d1a다. 명령줄(`ingest run`, `local`)을 새 흐름으로 바꾸는 일(I-7d1b)과 옛 코드·테스트를 지우는 일(I-7d2)은 다른 변경이다. 계약, 스키마, 생성기 세대는 바뀌지 않는다.

## 결정

1. **`adapter.ingestpgcheck`(테스트만, 제품 코드는 패키지 절뿐).** `test_may_import`는 `core.kernel`, `core.model`, `core.graph`, `core.worldgen`, `core.ingest`, `core.query`, `adapter.devload`, `adapter.filesource`, `adapter.pgconn`, `adapter.pgstore`, `adapter.pgingest`다. 테스트마다 자기 데이터베이스(마이그레이션을 마친 템플릿의 복제)에서 나란히 돈다. 수집은 새 흐름의 파일 어댑터(`filesource.PageSource`), 실행기(`ingest.Flow`), 실행 기록(`pgingest.Store`), 명령줄 정책의 안전장치(`CommandLinePolicy`)로 한다. 명령줄이 쓸 조립과 같은 조각이다.
2. **옛 수용 검사의 시나리오를 새 흐름으로(`ipc_accept_test.go`).** `ingest init`의 예제 정의와 합성 세계(시드 7, 규모 500)에서 만든 파일이다.

   | 테스트 | 확인하는 것 |
   |---|---|
   | `TestIpcTheFilesOfTheWorldGiveTheGraphHashTheOldPipelineGaveAndASecondRunChangesNothing` | 깨끗한 파일이 옛 흐름이 메모리와 PostgreSQL에서 똑같이 준 그래프 해시 `e0c17997…82df`(행 103)를 준다(얼린 값). 객체 52, 링크 51, 문제 `undeclared_column=3`. 두 번째 실행은 차이 0줄, 변경 번호와 해시가 그대로, 모든 레코드가 바뀌지 않음 |
   | `TestIpcTheKGTheFilesMakeIsTheOneTheDevelopmentLoaderMakesFromTheSameWorld` | 개발 적재기의 KG와 견줌(옛 `readView`의 타입 넷과 링크 셋), 질의 엔진의 타입별 개수가 같음 |
   | `TestIpcChangingOneRowChangesOnlyThatObject` | 한 행의 값이 바뀌면 그 객체만 다르다 |
   | `TestIpcAVanishedRowIsRetiredAfterThreeCompleteRunsAndADay` | 사라진 행은 완전한 세 번의 실행 동안 닫히지 않고 하루 뒤에 객체 하나와 그 링크가 닫힌다 |
   | `TestIpcBadRowsAreReportedAndTheRestIsApplied` | 식별 없는 행과 JSON이 아닌 줄은 `missing_identity=1`, `unreadable_line=1`이고 KG는 깨끗한 파일의 얼린 해시와 같다 |
   | `TestIpcFlawedFilesStillGiveARunThatAccountsForEveryRow` | 흠을 넣은 세계의 파일도 실행이 끝나고, 데이터셋마다 레코드 = 추가 + 바뀜 + 그대로 + 반복 키이며 완전하고, `value_without_object` 문제와 적용한 줄이 있다 |
   | `TestIpcTheFirstRunOfTheSliceMakesSixObjectsAndTwoLinksAndTheSecondChangesNothing` | 수직 슬라이스의 첫 실행(컬럼의 다른 이름, null 값)이 객체 6, 링크 2이고 두 번째는 차이 0줄 |
3. **합성 세계의 모든 객체를 개발 적재기와 같은 키로(`ipc_model_test.go`, `ipc_whole_test.go`).** 테스트가 진실 파일에서 정의와 파일을 만든다. 객체마다 개발 적재기가 그 객체를 키로 삼는 방법(타입의 식별 키를 우선순위대로 보아 처음 만들 수 있는 것, 문맥 구성 요소는 문맥 링크가 가리키는 객체를 같은 방법으로)을 따라가고, 같은 길(같은 키, 문맥이면 같은 부모 타입과 그 부모의 길)의 객체를 데이터셋 하나와 피드 하나로 묶는다. 피드의 식별은 그 키 하나(부모는 매핑이 쓰는 대로 중첩), 속성은 그 레코드가 값을 준 속성 전부다. 키가 같으므로 객체 id가 같고(`graph.NewObjectID`), 견줌은 id마다 이름과 값(변동 값 포함)이다. 매핑이 쓸 수 없는 키로 키를 삼는 객체는 이유와 함께 뺀다.

   | 측정(시드 7, 규모 500, 생성기가 만드는 가장 작은 세계) | 값 |
   |---|---|
   | 세계의 타입 | 67(표준 168 가운데) |
   | 모든 객체를 같은 키로 수집해 id·이름·값이 같은 타입 | 63 |
   | 그 가운데 문맥 키로 키를 삼는 타입 | 32 |
   | 뺀 타입 | 4: `bmc`(9, 스킴을 이름 짓는 속성 키), `storage_volume`(4, 같은 이유), `mlag_domain`(1, 집합 구성 요소), `rack`(1, 부모가 매핑의 깊이 한도 4보다 깊음) |
   | 문맥이 선언한 링크(자식 → 부모) | 개발 적재기의 KG에 310개, 새 흐름의 KG에 0개 |

   숫자와 뺀 이유는 테스트에 얼렸다. 바뀌면 테스트가 실패한다.
4. **옛 대조 테스트의 결과를 얼린다(가).** 새 테스트(`frz_*_test.go`, 이름이 `TestFrz…`)는 옛 테스트의 새 흐름 쪽을 그대로 돌리고, 옛 테스트가 견주던 것을 옛 테스트와 같은 꼴의 줄로 만들어 얼린 요약값과 견준다. 요약값은 줄을 정렬해 해시한 앞 16자와 줄 수다(`frzDigest`). 어긋나면 줄 전체를 출력한다. 요약값은 커밋하지 않은 기록용 테스트가 옛 `Runner`를 나란히 돌려 옛 쪽의 줄에서 한 번 만들었고, 그때 새 쪽의 줄과 단계마다 같음을 확인했다.

   | 옛 테스트(`go:backend/internal/pgingest::…`) | 지키던 뜻 | 새 기준 |
   |---|---|---|
   | `TestRdfTheComparisonGivesTheRawRecordsTheWaitsTheCountsAndTheLiveObjectsTheOldPipelineGivesForTheSameCaptures` | 25단계, 버킷 크기 0과 1에서 원본 레코드(내용, 해시, 운명, 연 단계), 기다림(종류, 횟수, 처음 시각), 건수, 살아 있는 객체가 옛 흐름과 같다 | `TestFrzRdf…AsFrozen`(가), 단계마다 같은 줄 |
   | `TestIdnTheObjectsTheIdentificationMakesAreTheObjectsTheOldPipelineMakesForTheSameCaptures` | 단계마다 객체 수, 정확한 단계는 id까지 같다 | `TestFrzIdnTheObjects…AsFrozen`(가) |
   | `TestIdnTwoDatasetsThreeKindsOfKeyARepeatedKeyAndARecordThatIsClosedMakeTheObjectsTheOldPipelineMakes` | 만든 객체 전부의 id, 풀리지 않은 것과 묶지 못한 것 0 | `TestFrzIdnTwoDatasets…AsFrozen`(가) |
   | `TestRclTheStagedLinksAreTheOnesTheOldPipelineMakesFromTheSameCaptures` | 링크 줄(끝, 등급, 근거, 시각 뺀 속성, 출처, 내용 해시), 링크 문제(걸러진 레코드의 것 제외), 사례에 링크·문제·걸러진 레코드가 있음 | `TestFrzRcl…AsFrozen`(가). 걸러진 레코드의 옛 문제 목록도 얼려 새 흐름이 말하지 않음을 본다 |
   | `TestRcpTheStagedObjectsAreTheOnesTheOldPipelineMakesFromTheSameCaptures` | 객체 줄(이름, 최소 등급, 시각 뺀 속성, 출처, 내용 해시). ADR-0115 표의 1행(본 시각)만 다름 | `TestFrzRcp…AsFrozen`(가), 본 시각은 줄에 없음 |
   | `TestExpTheCandidatesForRetirementAreTheObjectsTheOldPipelineRetiresInTheSameCaptures` | 남는 객체 id와 퇴역 후보 수 = 옛 퇴역 수, 사례가 퇴역함 | `TestFrzExpTheCandidates…AsFrozen`(가) |
   | `TestExpAnObjectThatOnlyARecordOfAFeedThatAddsValuesStandsUnderIsRetiredAsTheOldPipelineRetiresIt` | (`expParity`) 단계마다 남는 수와 퇴역 수, 합이 0이 아님 | `TestFrzExpAnObjectThatOnly…AsFrozen`(가) |
   | `TestExpAnObjectTwoFeedsMakeOfWhichOneRetiresIsRetiredAsTheOldPipelineRetiresItWhicheverFeedLetsGoOfItFirst` | 같음(두 하위 테스트) | `TestFrzExpAnObjectTwoFeeds…AsFrozen`(가) |
   | `TestExpAnObjectIsRetiredAsTheOldPipelineRetiresItWhenTheRecordOfAFeedThatAddsValuesChangesInEveryRun` | 같음(`exp_valueonly_test.go`도 `expParity`를 쓴다) | `TestFrzExpAnObjectIsRetired…AsFrozen`(가) |

   | 옛 테스트 | 지키던 뜻 | 새 기준 |
   |---|---|---|
   | `go:backend/internal/ingest::TestFirstRun` | 첫 실행 객체 6, 링크 2, 두 번째는 바뀌지 않음 | `TestIpcTheFirstRunOfTheSlice…`(나) |
   | `go:backend/internal/pgcheck::TestPgxIngestionGivesTheSameGraphHashAsMemory` | 수집이 PostgreSQL과 메모리에서 같은 그래프 해시 | `TestIpcTheFilesOfTheWorldGive…`(가, 그 해시를 얼림) |
   | `go:backend/internal/ingestcheck::TestIngestedKGMatchesTheLoadedReference` | 개발 적재기와 같은 KG(타입 넷) | `TestIpcTheKGTheFilesMake…`(나)와 `TestIpcEveryObjectOfTheWorld…`(나, 문맥 키 타입까지 넓힘) |
   | `…::TestReingestingTheSameFilesChangesNothing` | 같은 파일의 재수집은 무변화 | `TestIpcTheFilesOfTheWorldGive…`(나) |
   | `…::TestChangingOneRowChangesOnlyThatObject` | 한 행의 변경은 그 객체만 | `TestIpcChanging…`(나) |
   | `…::TestVanishedRowIsRetiredAfterThreeCompleteCapturesAndADay` | 세 번과 하루 뒤의 퇴역 | `TestIpcAVanishedRow…`(나) |
   | `…::TestBadRowsAreReportedAndTheRestIsApplied` | 문제 행은 종류별로 세고 나머지는 적용 | `TestIpcBadRows…`(나, 나머지가 그대로임을 얼린 해시로 확인) |
   | `…::TestFlawedFilesStillGiveABalancedRun` | 흠 있는 파일도 행의 균형이 맞음 | `TestIpcFlawedFiles…`(나). 균형은 새 보고의 식(레코드 = 추가 + 바뀜 + 그대로 + 반복 키, 못 읽은 줄은 따로)이다 |
   | `ingestcheck`의 워크북 테스트 넷(`xlsx_test.go`, `xlsxmessy_test.go`) | 엑셀 수집 | 없음. 새 흐름은 엑셀을 읽지 않는다(베타 동안 엑셀 수집 없음, 받아들인 결정). I-7d2가 엑셀과 함께 지운다 |
5. **옛 테스트는 이 변경에서 지우지 않는다.** 대체한 옛 테스트와 그것이 쓰는 옛 도우미는 I-7d2가 옛 코드와 함께 지운다(위 표가 `amends_tests`의 근거다). 얼린 테스트는 옛 테스트 파일의 도우미 가운데 `Runner`를 쓰지 않는 것을 그대로 쓴다: `rcpApply`, `rcpJSON`, `rcpWithoutTime`(`rcp_parity_test.go`), `idnNewObjects`, `idnParitySteps`, `idnParityStep`(`idn_parity_test.go`), `idnMoreSource`, `idnMoreMapping`, `idnMoreSteps`, `idnMoreStep`, `idnMoreTexts`(`idn_parity_more_test.go`), `rclSteps`, `rclStep`, `rclOwnRacks`(`rcl_parity_test.go`), `rdfParitySource`, `rdfParityMapping`, `rdfParitySteps`, `rdfStep`과 그 메서드 `rdfRows`·`rdfCut`, `rdfCSV`(`rdf_parity_test.go`), `expFeeds`, `expApplyMarked`, `expStep`, `expA`, `expV`, `expValueSource`, `expValueMapping`, `expTwoSource`, `expTwoMapping`, `expTwoSteps`(`exp_followup_test.go`). I-7d2는 이것들을 지우지 않고 옮긴다(이름과 몸체가 같으면 지문은 그대로다).

## 이유

- 같은 키로 수집하면 id가 같아 객체마다 견줄 수 있다. 이름으로 맞추는 옛 방법(`readView`)은 타입마다 맞출 속성을 손으로 골라야 해 타입 넷에 머물렀다.
- 얼린 값은 옛 테스트가 실제로 견주던 줄에서 만들어 단언의 범위가 같다. 요약값 하나로 단계의 모든 줄이 같아야 하므로 약해지지 않고, 어긋나면 줄을 보여 원인을 찾을 수 있다. 기록할 때 옛 쪽과 새 쪽이 같았으므로 얼린 값은 지금 코드의 결과이자 옛 흐름의 결과다.
- 옛 테스트를 이 변경에서 지우지 않으면 잠긴 테스트를 고치지 않고 대체를 먼저 세울 수 있고, 지우는 변경은 표를 따라 한 번에 지운다.

## 대안과 기각 사유

- **기대값을 옛 테스트의 모양 그대로(줄 전체) 테스트 데이터로 얼린다.** 원본 차이만 25단계에 수백 줄이다. 요약값과 어긋날 때의 출력이 같은 일을 한다. 기각.
- **옛 테스트를 이 변경에서 지운다.** 다른 옛 대조 테스트(`stl_frozen`, `iso_parity`, `dfi_parity`, `flw_parity`, `rcp_conflict_parity`, `rdf_parity_more`)가 같은 파일의 `Runner` 도우미(`rclOldNew`, `rcpOldNew`, `rdfNewParity`)를 쓴다. 지우려면 그것들도 함께 바꿔야 한다. 옛 코드와 함께 I-7d2에서 한다. 기각.
- **세계 전체 비교에서 키를 테스트가 고른다(예: 늘 첫 키).** 개발 적재기와 다른 키면 id가 달라 객체마다 견줄 수 없다. 기각.

## 알려진 한계

- **문맥이 선언한 링크를 새 흐름이 만들지 않는다.** [식별의 설계](../ingestion-at-scale-identity.md) 2.5는 "문맥의 선언이 그 링크도 만든다"고 하지만 링크 계산(ADR-0122)은 링크 정의만 읽는다. 세계 전체 비교에서 개발 적재기의 KG에 있는 문맥 링크 310개가 새 흐름의 KG에 없다(객체는 같다). 테스트는 이 수를 얼려 두었다. 고치는 변경이 이 테스트를 `amends_tests`로 같음(0개 차이)으로 바꾼다. 설계 책임자의 판단이 필요하다.
- **스킴을 이름 짓는 속성 키는 매핑으로 쓸 수 없다.** 모델의 키에 구성 요소와 스킴이 함께 있으면(`bmc`의 `mac_address`, `storage_volume`의 `wwn`) 컴파일은 구성 요소의 키를 스킴이 없는 키에서만 찾는다. 개발 적재기는 그 키를 속성으로 만든다. 그런 객체는 같은 id로 수집할 수 없다.
- **문맥의 깊이.** 매핑이 쓰는 부모의 깊이는 4(`ingest.MaxContextDepth`)이고 모델의 깊이는 7까지다. 세계의 랙 하나가 깊이 5로 키를 삼는다.
- 집합 구성 요소의 키(5개)는 이번 범위 밖이다(설계 그대로). 목록과 맵 값의 속성은 파일의 칸이 주지 못해 견줌에서 양쪽 모두 뺀다. 문맥이 아닌 링크는 생성한 매핑이 만들지 않아 견주지 않는다(예제 정의의 링크 셋은 2번의 테스트가 견준다).
- 생성기의 가장 작은 세계에는 표준 타입 168개 가운데 67개만 있다. 세계 전체 비교의 수는 생성기가 만드는 타입에 대한 것이다.
- 세계 전체 비교는 한 테스트에 약 9초다(개발 적재와 수집을 나란히, 두 KG의 읽기를 나란히). 생성기가 더 작은 세계를 만들지 못해 줄일 수 없다.

## 결과

- 새 유닛 `adapter.ingestpgcheck`(`harness/config/architecture.yaml`, `ARCHITECTURE.md`), 테스트 8개. `adapter.pgingest`에 얼린 테스트 9개(`frz_*_test.go`).
- 요구사항 REQ-997. 고친 문서: [식별의 설계](../ingestion-at-scale-identity.md) 6절의 테스트 3·4.
- ADR-0086 결정 34의 테스트 가운데 I1과 I2의 성질, 영향 집합의 고정 사례, 단계마다 죽이고 이어 가기는 단계를 지은 변경들이 `adapter.pgingest`에 두었고 이 유닛에는 KG의 비교와 옛 시나리오를 둔다. 결정 35의 "그 변경이 옛 코드와 옛 테스트를 함께 지운다"는 대체(이 변경)와 삭제(I-7d2)로 나뉜다.
