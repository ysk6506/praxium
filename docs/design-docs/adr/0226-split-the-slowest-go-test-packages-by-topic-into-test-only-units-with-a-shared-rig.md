---
title: ADR-0226 가장 오래 걸리는 Go 테스트 패키지(pgingest, pgstore)를 주제별 테스트 전용 단위로 나누고 공용 도우미를 도우미 단위에 둔다
kind: decision
status: active
enforced_by:
  - GOARCH010
  - GOARCH011
  - backend/internal/pgingestrig/rig_test.go
  - backend/internal/pgstorerig/rig_test.go
touches_protected:
  - harness/config/architecture.yaml
  - docs/design-docs/adr/0032-postgresql-adapter-closes-the-storage-port-and-td-0011.md
  - docs/design-docs/adr/0073-preview-of-a-batch-without-applying.md
  - docs/design-docs/adr/0098-receiving-step-and-run-ledger-in-adapter-pgingest.md
  - docs/design-docs/adr/0102-raw-diff-step-and-three-way-completeness.md
  - docs/design-docs/adr/0108-identify-step-slots-rounds-and-groups-in-sql.md
  - docs/design-docs/adr/0113-query-schema-roles-views-functions-and-the-one-place-grades-are-cut.md
  - docs/design-docs/adr/0114-expansion-of-the-affected-set-and-retire-candidates.md
  - docs/design-docs/adr/0115-recompute-objects-step-of-the-new-ingestion-flow.md
  - docs/design-docs/adr/0116-identify-follow-up-groups-left-whole-and-the-reads-and-lease-of-go.md
  - docs/design-docs/adr/0118-expansion-follow-up-support-mark-and-units-after-review.md
  - docs/design-docs/adr/0119-recompute-objects-left-objects-and-limits-after-review.md
  - docs/design-docs/adr/0120-test-databases-copied-from-templates.md
  - docs/design-docs/adr/0121-expansion-second-follow-up-value-feeds-feed-table-question-statistics.md
  - docs/design-docs/adr/0122-recompute-links-step-of-the-new-ingestion-flow.md
  - docs/design-docs/adr/0123-isolation-of-the-fifth-step-identifiers-ends-and-cardinality.md
  - docs/design-docs/adr/0127-difference-of-the-fifth-step-order-chunks-counts-and-fingerprint.md
  - docs/design-docs/adr/0128-cleaning-step-of-the-new-ingestion-flow-and-the-apply-side.md
  - docs/design-docs/adr/0129-runner-of-the-new-ingestion-flow-ends-leases-and-the-run-report.md
  - docs/design-docs/adr/0130-safeguards-source-marks-computation-of-everything-and-the-discard.md
  - docs/design-docs/adr/0131-end-to-end-check-of-the-new-flow-and-the-frozen-old-comparisons.md
  - docs/design-docs/adr/0138-links-the-contexts-declare-and-keys-of-a-scheme-and-properties.md
  - docs/design-docs/adr/0144-record-of-the-definitions-a-kg-writes-with-and-the-lease-that-holds-them.md
  - docs/design-docs/adr/0145-physical-addition-the-check-of-making-a-kg-the-value-gate-and-the-access-cache.md
  - docs/design-docs/adr/0146-a-run-whose-definitions-changed-makes-the-problems-of-the-definitions-again.md
  - docs/design-docs/adr/0150-source-rank-order-of-sources-and-computation-rules.md
  - docs/design-docs/adr/0153-order-of-the-records-of-one-link-by-the-order-of-the-sources.md
  - docs/design-docs/adr/0154-what-decided-between-sources-the-record-problems-route-and-the-reasons-of-every-run.md
  - docs/design-docs/adr/0156-a-run-takes-one-definition-set-the-lease-asks-for-it-and-org-properties-are-ingested.md
  - docs/design-docs/adr/0159-measurement-tests-side-by-side-and-the-serial-tests-that-need-not-be.md
  - docs/design-docs/adr/0160-links-that-compete-for-an-end-held-to-one-by-the-order-of-the-sources.md
  - docs/design-docs/adr/0170-filtered-rows-feed-nothing.md
  - docs/design-docs/adr/0180-ingestion-step-times-and-the-slowest-statements-of-a-first-run.md
  - docs/design-docs/adr/0189-incremental-collection-minimal-stream-and-scale-measurement-tool.md
  - docs/design-docs/adr/0196-ingestion-semantics-derived-datasets-link-conditions-by-pairs-run-row-counts-and-the-pinned-source.md
  - docs/design-docs/adr/0199-model-semantics-evidence-freshness-expectation-and-redundancy-evaluation.md
  - docs/design-docs/adr/0205-a-mapping-of-several-sources-slices-per-source-and-waiting-for-a-source-not-collected.md
  - docs/design-docs/adr/0218-a-source-is-collected-when-a-run-is-applied-waits-have-reasons-and-dormant-waits-are-not-read-again.md
updates_docs:
  - ARCHITECTURE.md
decision_hash: d154f219d34786ff
---
# ADR-0226 가장 오래 걸리는 Go 테스트 패키지(pgingest, pgstore)를 주제별 테스트 전용 단위로 나누고 공용 도우미를 도우미 단위에 둔다

## 맥락

Go 커버리지 검사는 패키지마다 14분(840초) 제한을 두고(`harness/src/checks/go-cover.ts`), 최근 CI에서 `internal/pgingest`는 816초, `internal/pgstore`는 710초, `cmd/praxium`은 600초가 걸렸다. 러너 속도에 따라 같은 코드가 550초에서 840초까지 달라져서 제한에 걸릴 수 있다. 제한을 늘리거나 테스트를 빼지 않고, 패키지 하나가 맡는 테스트를 줄여 패키지마다 걸리는 시간을 절반 아래로 낮춘다.

## 결정

1. **테스트를 주제별 테스트 전용 단위로 옮긴다.** Go 패키지는 폴더이므로 새 폴더가 필요하다. `adapter.pgingest`는 `pgingestmake`(식별·확장·계산), `pgingestrun`(실행 흐름·정리·보류·재개 등), `pgingestmeasure`(측정 테스트 아홉 개)로, `adapter.pgstore`는 `pgstoreschema`(질의 스키마, KG 확장), `pgstoremake`(KG 표의 생성과 조정), `pgstoreapply`(삭제, 만들기, 청크 쓰기, 읽기, 외부 패키지 테스트)로 나눈다. 새 단위는 `may_import: []`이고 테스트 파일만 `test_may_import`로 필요한 단위를 가져온다(`pgcheck`, `ingestpgcheck`, `sourcecheck`와 같은 모양). 규칙을 풀지 않고 새 단위를 등록한 것이다.
2. **공용 도우미는 도우미 단위에 둔다.** 여러 새 단위가 같이 쓰는 도우미(테스트 서버 열기, 표본 소스, KG 만들기 등)는 `adapter.pgingestrig`, `adapter.pgstorerig`로 옮겨 이름을 대문자로 내보낸다. `*testing.T` 대신 `TB` 인터페이스를 받아 `testing`을 가져오지 않는다(GOARCH013). 운영 코드 규칙(복잡도, 인자 수, 드라이버 가져오기)도 적용되므로 함수를 쪼개고 인자는 `IdnLimits`로 묶고, 서버의 SQLSTATE를 읽는 `pgstore.SQLState`를 `seam.go`에 둔다. 도우미 단위는 테스트 단위만 `test_may_import`로 가져온다. 도우미가 옳게 동작하는지는 각 단위의 `rig_test.go`가 확인한다.
3. **안 보이는 이름이 필요한 테스트는 원래 패키지에 남는다.** 필드나 메서드를 직접 쓰는 테스트는 그 패키지에 그대로 둔다(pgingest 45개, pgstore 약 110개). 그 테스트가 쓰는 도우미는 복사본을 함께 둔다(중복 약 1,200줄).
4. **다른 폴더의 테스트가 읽어야 하는 이름은 최소로 내보낸다.** 시험용 훅 필드(`IdentSeen`, `ExpTest`, `RcpSeen`, `RclSeen`, `IsoSeen`, `DiffSeen`, `StlSeen`, `LiveSeen`, `PrbSeen`, `SchemaSeen`, `DeleteSeen`)와 `SchemaModel.Token`, `NoQuery`, `queryPart.Name`, `Mark`는 이름만 바꾸어 내보내고(동작은 같다, 운영 코드는 nil로 둔다), 안 보이는 함수와 상수는 각 패키지의 `seam.go`에 별칭으로 둔다.
5. **`test_first`에 새 단위를 넣는다.** `go test`는 앞에 적은 패키지부터 시작한다(ADR-0151). 오래 걸리는 새 단위를 앞에 둔다.
6. **테스트 수와 요구사항 태그는 같다.** 나누기 전후로 테스트 함수 이름 목록과 `[REQ-NNN]` 태그가 같다: pgingest 322개와 태그 494개, pgstore 229개와 태그 288개. 새로 더한 것은 도우미 단위의 확인 테스트 하나씩뿐이다.
7. **문서와 ADR이 가리키던 옮긴 테스트 파일 경로를 새 위치로 고쳤다**(`DOC031`). 그래서 보호 경로인 ADR 파일이 바뀌어 `touches_protected`에 적는다. 옮긴 경로만 바뀌었고 결정 내용은 그대로다.
8. **`cmd/praxium`은 이 결정에서 나누지 않는다.** 테스트 122개 파일이 모두 `package main`에서 안 보이는 `run`과 `deps`를 쓰고, 시간이 한두 테스트에 몰리지 않고 고르게 퍼져 있다(462개 테스트, 가장 긴 것이 20초). 다른 폴더로 옮길 수 있는 파일은 합쳐서 3초 안팎이라 절반으로 줄지 않는다. 절반으로 줄이려면 구현을 `internal` 패키지로 옮기는 운영 코드 변경이 필요한데, 같은 파일을 고치는 다른 작업과 겹쳐서 따로 한다.

## 측정

한 번에 한 패키지씩(`go test -p 1 -cover`), 2코어 PostgreSQL 18, 다른 작업이 같은 기계를 쓰는 상태라 흔들림이 있다(초). "전"은 같은 기계에서 나누기 전 코드로 잰 값이다.

| 패키지 | 전 | 후 | 후/전 |
| --- | --- | --- | --- |
| pgingest 전체 | 392.7 | pgingestmeasure 104.3, pgingestmake 101.8, pgingestrun 172.3, pgingest 20.8 | 최대 0.44 |
| pgstore 전체 | 279.3 | pgstoreschema 70.3, pgstoremake 123.1, pgstoreapply 99.5, pgstore 95.5 | 최대 0.44 |
| cmd/praxium | 258.3 | 나누지 않음 | 1.0 |

(`cmd/praxium`의 전 값은 이 환경에서 릴리스 빌드 테스트 셋이 바로 실패한 값이라 CI의 600초보다 짧다.) 다섯 패키지를 동시에 돌릴 때는 서로 CPU를 나누어 pgingestmake 178.6, pgingestmeasure 182.5, pgingestrun 143.8, pgingest 21.5초였다(전 392.7초의 절반인 196초 안). CI의 비율(816초 대 393초, 약 2.1배)을 곱하면 pgingest의 가장 긴 조각은 CI에서 400초 안팎으로 예상된다. 이는 예상이고 CI에서 확인한 값이 아니다.

## CI에서 실제로 줄어드는 근거

- CI는 공개 저장소의 `ubuntu-latest`(vCPU 4개)이고 `go test`는 `-p`를 따로 정하지 않아 한 번에 4개 패키지를 돈다(`go-cover.ts`는 `-count=1 -json -timeout -coverprofile`만 넘긴다). 이 기계는 2코어라서 CI는 패키지 동시 실행이 두 배이다.
- 느린 러너의 CI 로그에서 Go 테스트 전체가 826초이고 pgingest가 815초, 빠른 러너에서 전체 488초에 pgingest 480초였다. 가장 긴 패키지가 전체 시간을 정하므로 가장 긴 패키지가 줄면 제한까지의 여유가 직접 늘어난다.
- 전체 시간 추정: 느린 러너에서 오래 걸린 다섯 패키지의 시간 합이 2,367초(815+685+628+129+110)이고 전체는 826초이므로 평균 약 2.9개가 동시에 돌았다(빠른 러너는 1,350초에 488초로 2.8개). 4코어가 거의 차 있으므로 전체 시간은 가장 긴 패키지와 (전체 일)/(코어 수) 가운데 큰 쪽에 가깝다. 나누면 가장 긴 패키지가 약 400초로 줄어 전체 시간은 일의 합(다섯 패키지만 2,367초, 4코어에서 약 600초)에 묶인다. 그래서 느린 러너의 826초는 650~700초 안팎으로 줄 것으로 예상한다(추정이고 CI에서 확인하지 않았다). 일 자체는 줄지 않으므로 CPU가 꽉 찬 러너에서는 줄어드는 폭이 이보다 작을 수 있다.
- 도구 전체 제한(900초, `go-run.ts`)은 그대로이다. 이 결정은 패키지 하나가 840초를 넘는 위험을 없애는 것이고, 전체를 900초 안에 안정적으로 넣으려면 일의 합을 줄여야 한다. 후보는 느린 테스트의 세계 크기와 문장·트랜잭션 수(한 테스트가 126초 걸리는 식별의 문장별 측정, 45초와 34초 걸리는 `pgstore`의 확장 단계별 중단과 잠금 표 테스트), 테스트마다 데이터베이스를 새로 만드는 비용, `kgsql`, `cmd/praxium`의 `package main` 테스트 분리이다. 제한 값은 바꾸지 않았다.

## 한계

- 단위 커버리지는 단위 자신의 테스트로만 재므로(`-coverpkg` 없음) 옮긴 테스트가 채우던 `adapter.pgingest`(90.2%에서 24.3%)와 `adapter.pgstore`(92.7%에서 86.5%)의 값이 내려간다. 커버리지 문턱은 알림만 낸다(ADR-0169). 하네스의 커버리지 측정을 `-coverpkg`로 바꾸는 일은 `go-cover.ts` 변경이라 이 결정에 넣지 않았다.
- `pgingest/rules_test.go`가 `//go:embed *.go`로 자기 폴더의 소스를 훑는 검사는 옮긴 테스트 파일을 더는 보지 않는다. 훑는 대상은 폴더에 남은 파일이다.
- `pgstoreschema/qsc_gaps_test.go`가 서버 파일에서 무질의 스키마 모델을 만드는 호출을 찾는 검사는, 시험 도우미 폴더인 `pgingestrig`, `pgstorerig`를 `testdb.go`처럼 건너뛴다. 이 폴더들은 테스트 단위만 가져온다.
- 남은 테스트가 쓰는 도우미 복사본(약 1,200줄)은 한쪽을 고칠 때 다른 쪽도 고쳐야 한다.
