---
title: ADR-0243 표준 모델 2판 - 확장 원칙, 판 관리, GPU·스케줄러·랙 규격·소프트웨어 공급망·AI와 에이전트·용량 계획 영역, 식별 키
kind: decision
status: active
enforced_by:
  - backend/internal/model/v2_additive_test.go
  - backend/internal/observe/std2_domains_test.go
  - backend/internal/pgstore/v2_follow_test.go
  - backend/internal/observe/std2_scheduler_test.go
  - backend/internal/observe/std2_chain_test.go
  - backend/internal/observe/std2_security_test.go
  - backend/internal/pgstore/plan_allotment_test.go
  - backend/internal/observe/std2_scope_test.go
touches_protected:
  - docs/design-docs/adr/0007-kg-model.md
  - docs/design-docs/adr/0164-taking-a-kg-back-to-the-definitions-of-an-older-program-and-the-records-of-the-releases.md
  - docs/product-specs/requirements-model-storage.md
  - docs/product-specs/requirements.md
amends_tests:
  - backend/internal/model/smf_frozen_test.go
  - go:backend/internal/pgstore::TestDgrTheStandardModelOfTheRowTellsTheOrderOfTwoBuildsWithOneSet
test_change_reason: 제품 책임자가 모델 고정(REQ-999)을 풀었다. 고정한 값(판, 해시, 번호의 해시)을 2판의 값으로 바꾸고, 더하기만 했는지는 1판 기록과 대조하는 새 시험이 지킨다. 앞뒤 판정의 시험(Dgr)은 "지금 빌드의 표준 모델이 릴리스 기록에 있다"는 확인 한 줄만 "지금 빌드가 자기 표준 모델을 안다"로 바꿨다(5-2). 판정의 사례 표와 나머지 단언은 그대로이다.
updates_docs:
  - docs/design-docs/standard-model.md
  - docs/design-docs/kg-model.md
amends:
  - adr: "0164"
    what: 결정 3의 "이 빌드가 기록을 가진 판"에 이 빌드 자신이 든다(릴리스 기록은 지난 빌드를 알아보는 데만 쓴다)
  - adr: "0007"
    what: 층의 고정 목록(9개와 system)이 14개와 system이 됨
decision_hash: 277ba36bd2519302
amended_by:
  - adr: "0261"
    what: 읽기 뷰 `allotment_status`가 모든 민감 등급에 있고, 높은 등급 속성에서 계산하는 컬럼만 낮은 등급에서 빠진다(결정 4)
  - adr: "0262"
    what: GPU 수요에서 사용량까지의 흐름이 수집만으로 만들어진다(타입마다 만드는 길을 점검했다)
---
# ADR-0243 표준 모델 2판

업계 표준 조사의 결론(가져옴, 맞춤, 참고만)은 이 ADR의 표와 대응표에 옮겼다. 요구사항은 REQ-1550~1599를 쓴다.

## 맥락

- 지금 표준 모델은 9개 분야, 종류 168개, 링크 이름 55개이다. 요구가 올 때마다 덧대면 부채가 쌓인다. 제품 책임자가 모델 고정(REQ-999)을 풀었으니, 넓게(확장성, 유연성) 다시 설계한다. 다만 기존 KG와 정의가 깨지면 안 된다.
- 새로 담을 영역이 다섯이다. GPU 인프라, 작업 스케줄러(HPC와 쿠버네티스 계열), 다양한 랙 규격, 소프트웨어 공급망, AI 에이전트. 여기에 GPU를 끝에서 끝까지 잇는 일(GPU, 서버, 작업, 서비스, AI 모델, 사용자, 목적)과 GPU 용량의 계획 흐름을 더한다.
- 여러 사람이 서로 다른 기준으로 같은 대상을 수집한다. 식별 키가 제품의 중복 관리(ADR-0242)의 바탕이다.
- 지금 모델의 규칙을 그대로 따른다: 타입의 이름에 제품 이름을 넣지 않는다, 링크에는 속성이 없다(속성이 필요하면 객체), 링크는 `volatile`이 될 수 없다, 객체의 `name`과 식별 키의 속성은 `open` 등급이어야 한다, 타입과 속성은 지우지 않고 폐기로 둔다(ADR-0007, ADR-0012, ADR-0050).

## 결정

### A. 확장 원칙

1. **분야 모듈.** 객체 파일을 분야마다 하나 둔다. 지금 9개에 `accelerator`(GPU 인프라), `scheduling`(작업 스케줄러), `software`(소프트웨어 공급망), `ai`(AI 모델과 에이전트), `planning`(용량 계획) 5개를 더한다. `layer` 값의 고정 목록이 10개에서 15개(14개와 `system`)가 된다(ADR-0007의 목록을 고친다. 앞에 `amends`로 이었다). 기존 타입은 `layer`를 바꾸지 않는다(권한의 타입 범위가 `layer`를 쓰므로).
2. **종류의 가족과 공통 특성.** 가족은 부모 타입(하나만)으로, 여러 가족에 걸치는 성질은 특성(trait)으로 둔다. 링크 바인딩은 타입이나 특성에 건다(이미 그렇다). 새 특성: `tr.job_host`(작업을 받는 노드, 스케줄러가 보는 상태와 할당 가능 자원), `tr.gpu_device`(GPU로서의 속성), `tr.deliverable`(구매·납품 대상. 제품과 구매 건에 이어짐), `tr.versioned_artifact`(내용 해시, 만든 곳).
3. **규격은 종류가 아니라 속성.** 랙은 `Rack` 하나이고 규격, 단위, 형태, 전원 공급, 냉각 방식이 속성이다(C3). 서버와 네트워크 장비도 같은 방식으로 제품 카탈로그가 규격을 가진다.
4. **조직으로 넓히는 길.** 조직은 속성 오버레이(`org.` 속성, ADR-0050)와 `ext` 하위 타입으로 넓힌다. 여러 곳이 쓰면 `org`로 올리고(ID 유지), 대응표를 갖추고 둘 이상의 소스가 쓰면 표준으로 올린다. 표준으로 올릴 때는 이름을 바꾸지 않고 `layer`와 `namespace`만 옮기는 것을 기본으로 한다.
5. **외부 표준과의 대응표는 모델 파일에 둔다.** 타입, 속성, 링크가 `standard_ref`(지금 문자열)를 가진다. 이것을 구조로 바꾼다: `crosswalk: [{standard, version, item, relation: same|narrower|broader|related, license_note}]`. 모델 해시에 넣지 않는다(고쳐도 정의가 안 바뀐다). 조사 판정(가져옴, 맞춤, 참고만)을 `license_note`와 함께 적는다.
6. **이름은 하나로, 가까운 개념은 한 곳에서 구분한다.** 이 ADR의 용어: **배분**(계획에서 서비스나 과제에 나눈 양, `CapacityAllotment`)과 **할당**(실제 스케줄러가 작업에 자원을 붙인 것, `Allocation`)은 다르다. **AI 모델**(`AiModel`)과 **제품 모델**(`HardwareProduct`)은 이름 공간과 설명으로 구분한다.

### B. 판 관리

1. **표준 모델의 판 번호는 정수 하나이다.** `meta.json`의 `model_version`(지금 1)이 판이다. 이 ADR의 묶음이 2판이다. 판이 바뀔 때마다 `model_changelog.json`에 변경을 종류별로 적는다: `added`, `renamed`(옛 이름→새 이름, 별칭 끝나는 API 메이저), `deprecated`(후속), `compatible_change`, `breaking_change`.
2. **더하기만 하는 변경이 기본이다.** 종류, 링크 이름, 바인딩, 속성, 열거 값, 특성을 더하는 일과 속성을 선택에서 필수로 바꾸지 않는 일. 이것은 기존 정의를 깨지 않는다.
3. **이름 바꾸기.** ID와 번호는 그대로, 옛 이름은 별칭으로 둔다. 별칭은 `since`(판)와 `until`(API 메이저)을 가진다(ADR-0007 17번과 같은 규칙: 메이저 하나 동안). `until`이 지나면 받지 않고 오류가 새 이름을 알려 준다. 별칭이 끝나는 일은 판 번호만 올리고 해시에는 영향이 없다(이름과 별칭은 해시에 안 든다, ADR-0020).
4. **폐기.** 표준 타입과 속성은 지우지 않고 `deprecated`와 `superseded_by`로 둔다(ADR-0007 15번). 폐기된 것은 새 정의에 못 쓰고 읽기는 계속된다. 열거 값은 빼지 않는다(폐기 표시).
5. **깨지는 변경**(식별 키 바꾸기, 링크 의미 바꾸기, 값 종류 바꾸기)은 이 ADR의 묶음에 없다. 필요하면 새 ADR과 이전 계획, 브랜치 드라이런(ADR-0007 15번)을 거친다.
6. **기존 KG를 올릴 때 일어나는 일.** (a) 서버가 시작할 때 모델 판과 해시를 저장된 것과 비교한다. (b) 변경을 `ClassifyOverlay`와 같은 틀로 추가, 호환, 깨짐으로 나눈다. (c) 추가와 호환은 자동으로 적용한다. 기존 객체, 링크, 이력은 그대로이다. (d) 정의 세트(ADR-0235)는 소스마다 따로 센다. 이 묶음은 새 종류만 더하므로 기존 소스의 정의 세트 해시가 바뀌지 않고, 전체 계산이 일어나지 않는다. 바뀐 속성(랙의 새 속성)을 읽는 소스만 닿는다. (e) 깨짐이 있으면 올리기를 거절하고 이유를 알린다. (f) 올린 판은 변경 기록에 남아 "그 판 시점의 모델"로 과거를 읽을 수 있어야 한다(구현 순서 1).

### C. 영역별 결정

#### C1. GPU 인프라 (`accelerator` 모듈, 하드웨어 일부)

`Accelerator`(하드웨어 층)는 그대로 둔다. 하위 타입 `Gpu`를 만들지 않는다. 이유: 객체 id가 타입이 든 키의 해시라서, 기존 객체를 하위 타입으로 좁히려면 id 대응까지 필요하다. 이번에는 지원하지 않는다. 나중에 할 수 있는 길은 "타입 좁히기" 이전 사건이다: 같은 강한 키로 새 객체를 만들고 `identity_event`에 옛 id와 새 id의 대응을 남기는 방식(병합과 같은 틀, kg-model 10.4). 대신 `tr.gpu_device`를 `Accelerator`에 더하고 `accelerator_kind=gpu`일 때 채운다.

| 종류 | 부모·특성 | 핵심 속성 | 식별 키 |
|---|---|---|---|
| Accelerator (바뀜) | 특성 `tr.gpu_device` 추가 | `gpu_uuid`, `pcie_bus_id`, `slot_index`, `partition_mode`(none, mig, time_slice, other), `driver_version`(slow) | 제조사+시리얼(강), `gpu_uuid`(강), 서버+`slot_index`(약) |
| GpuPartition | accelerator 모듈 | `partition_kind`(mig, time_slice, mps, vgpu, other), `profile`, `memory_gib`, `partition_uuid` | `partition_uuid`(강), GPU+프로필+배치 번호(약) |
| GpuFabric | `LogicalGroup` 하위 | `fabric_kind`(scale_up_link, other), `link_technology`(열거: nvlink, ualink, infinity_fabric, other), `bandwidth_gbps_per_gpu`, `member_count` | `fabric_uuid`(강), 이름+위치(약) |
| GpuFabricSwitch | `NetworkDevice` 하위 | `radix`, `link_technology` | 제조사+시리얼(강), 장비 GUID(강) |
| GpuCluster | `LogicalGroup` 하위 | `cluster_purpose`(training, inference, mixed), `member_count`(도출) | 이름+위치(약). 소스의 클러스터 식별자(강) |

- GPU 사이 연결은 `Interface`(`interface_kind=gpu_link`)의 `CABLED_TO`/`CONNECTED_TO`와 `GpuFabric`의 `MEMBER_OF`로 둔다. 단 모든 링크를 다 모으지 않아도 `GpuFabric`의 구성원만으로 "같은 연결 구역"을 답한다.
- 서버 사이 고속망은 새 종류를 만들지 않는다. `Fabric.fabric_kind`에 `ib`가 이미 있고 `roce_ethernet`, `ultra_ethernet`를 더한다. 인피니밴드 서브넷은 `NetworkInstance.instance_type`에 `ib_subnet`을 더하고(파티션 키는 VLAN과 같은 자리), 카드는 `NetworkAdapter`의 종류에 `hca`를 더한다(없으면 속성을 새로). 식별자 방식에 `ib_node_guid`, `ib_port_guid`, `ib_system_guid`를 더한다.
- `GpuCluster`가 `Fabric`을 `UPLINKED_VIA`로, 서버를 `MEMBER_OF`로 둔다.
- 사실상 표준이 없어서 이름은 `standard_ref` 대신 `crosswalk`에서 Redfish(Port, Switch, Processor)와 OpenTelemetry 하드웨어 규약(GPU)에 `related`로 맞춘다.

#### C2. 작업 스케줄러 (`scheduling` 모듈)

두 계열을 같은 무게로 한 모델에 둔다. 공통 개념은 스케줄러, 대기열, 자원 묶음, 작업, 할당, 예약, 사용 한도, 사용 요약이다.

| 종류 | 설명 | 핵심 속성 | 식별 키 |
|---|---|---|---|
| Scheduler | 배치를 정하는 제어부 | `scheduler_family`(hpc_batch, kubernetes), `scheduler_kind`(slurm, kube_scheduler, kueue, volcano, other), `cluster_name`, `version` | 가족+클러스터 이름(강, 소스 범위), 소스의 UID(강) |
| Queue | 대기열 | `queue_kind`(partition, cluster_queue, local_queue, volcano_queue, other), `priority`, `state`, `pending_jobs`, `running_jobs`(dynamic) | 스케줄러+이름(강) |
| CapacityPool | 스케줄러가 쓰는 자원 묶음 | `pool_kind`(node_set, resource_flavor, device_class, other) | 스케줄러+이름(강) |
| SchedulerNode | 스케줄러에 등록된 노드(쿠버네티스는 `ClusterNode`가 이 자리) | `node_state`(idle, mixed, allocated, drain, down, unknown), `gpu_total`, `gpu_allocated` | 스케줄러+노드 이름(강), 하드웨어 키로 서버와 이음 |
| Job | 스케줄러가 한 덩어리로 받는 작업 | `job_kind`(batch, service, interactive, array_task), `job_state`, `workload_purpose`(training, inference, fine_tuning, evaluation, interactive, other), `submitted_at`, `started_at`, `ended_at`, `gpu_count` | 스케줄러+작업 번호+제출 시각(강. 번호는 다시 쓰일 수 있다), 쿠버네티스는 객체 UID |
| Allocation | 어느 작업이 어느 자원을 쓰는 중 | `allocation_state`(pending, active, ended), `resource_kind`, `amount`, `unit`, `started_at`, `ended_at` | 작업+자원 묶음(강) |
| Reservation | 미리 잡아 둔 자원 | `starts_at`, `ends_at`, `resource_kind`, `amount`, `state` | 스케줄러+이름(강) |
| UsageLimit | 사용 한도(쿼터, 우선순위, 빌려 쓰기) | `limit_kind`(quota, borrow_limit, max_runtime, fairshare_weight, other), `resource_kind`, `amount`, `unit`, `period` | 스케줄러+대상+종류(강) |
| UsageSummary | 기간별 실제 사용 요약(GPU·시간) | `period_start`, `period_end`, `resource_kind`, `amount_used`, `unit`, `workload_purpose` | 대상+기간+용도(강) |

대응표(이름이 어디에 닿는가):

| 공통 | Slurm | Kueue | Volcano | 쿠버네티스 기본과 DRA |
|---|---|---|---|---|
| Scheduler | 클러스터(제어 데몬) | Kueue 제어기 | Volcano 스케줄러 | kube-scheduler |
| Queue | 파티션 | ClusterQueue, LocalQueue | Queue, NamespaceQueue | (없음. 네임스페이스) |
| CapacityPool | 파티션의 노드 집합, GRES 유형 | ResourceFlavor | (HyperNode를 위치 참고) | DeviceClass, ResourceSlice의 풀 |
| SchedulerNode | 노드 | (노드) | (노드) | `ClusterNode` (이미 있음) |
| Job | 작업 | Workload | VolcanoJob, PodGroup | Job, 서빙 워크로드 |
| Allocation | 작업이 받은 노드와 GRES | 승인(admission)이 붙인 flavor | PodGroup이 받은 자원 | ResourceClaim의 할당 결과 |
| Reservation | 예약 | (같은 개념 없음) | (없음) | (없음) |
| UsageLimit | QOS, 연관(association)의 한도, 공정 분배 가중치 | nominalQuota, borrowing 한도 | Queue의 capability, guarantee | ResourceQuota |
| 사용 한도의 대상 | 연관 = 클러스터+계정+사용자+파티션 | LocalQueue(네임스페이스) | Queue | 네임스페이스 |
| 빌려 쓰는 묶음 | (없음) | Cohort → `LogicalGroup` | (없음) | (없음) |

링크: `Allocation` `PART_OF` `Job`, `Allocation` `ALLOCATES`(새, `requires`) `Accelerator`/`GpuPartition`/`SchedulerNode`, `Job` `MEMBER_OF` `Queue`, `Job` `OWNED_BY` `Person`/`Team`, `Job` `FOR_SERVICE`, `Job` `FOR_PROJECT`(새, `record_only`), `Queue` `PART_OF` `Scheduler`, `SchedulerNode` `MEMBER_OF` `CapacityPool`, `SchedulerNode` `MANAGED_BY` `Scheduler`, `SchedulerNode` `REALIZED_BY` `PhysicalServer`/`VirtualMachine`, `UsageLimit` `APPLIES_TO` 대기열이나 사람, 팀, 과제, 서비스, `Reservation` `APPLIES_TO` `CapacityPool`.

**수명이 짧고 수가 많은 작업의 처리.**

1. 종류에 `retention_class`(durable, ephemeral)를 더한다. `Job`, `Allocation`, `BuildRun`, `TrainingRun`이 `ephemeral`이다. 끝난 `ephemeral` 객체는 두 길로 닫는다. 소스가 끝 사건(작업 완료, 취소)을 주면 그 즉시 닫고(`job_state`와 `ended_at`), 주지 않으면 기존의 "연속으로 안 보임" 규칙으로 닫는다. 이력은 ADR-0240의 보존 기간이 지운다. 새 삭제 길을 만들지 않는다.
2. 작업을 수집하는 범위는 소스 정의로 고른다: `summary_only`(`UsageSummary`만), `active`(대기, 실행 중과 보존 기간 안), `all`. 기본은 `active`이다.
3. 서빙처럼 오래 도는 작업(`job_kind=service`)은 `durable`처럼 오래 남는다(수가 적다).
4. 상태가 자주 바뀌는 속성은 `dynamic`(`volatile`)이다: `job_state`, `node_state`, 대기열의 개수. 링크는 `volatile`이 될 수 없으므로 `Allocation`을 객체로 둔다. 링크 쓰기 양은 스케줄러 단계에서 작은 합성 부하 시험(빠른 것)만 넣는다. 큰 측정은 실제 환경에서 하고 그 결과로 `all` 범위의 권장 한도를 정한다.
5. 수집 길은 이미 있는 스트림 입구(ADR-0227, ADR-0228, ADR-0231)를 쓴다. 작업 시작과 끝 사건이 `Job`과 `Allocation`을 만들고 닫는다. 큰 클러스터는 사건이 수만 건이므로 스트림 버퍼의 한도 안에서 `summary_only`로 시작하는 것을 권한다.
6. 사용량 숫자의 시계열은 KG에 담지 않는다(지금 규칙). 기간별 합계(`UsageSummary`)만 담는다.

#### C3. 랙의 규격 (`facility` 변경)

`Rack`은 하나이다. 속성을 더한다.

| 속성 | 값 | 비고 |
|---|---|---|
| `rack_standard` | `eia_310_19`, `eia_310_23`, `etsi_300_119`, `ocp_open_rack_v1`, `ocp_open_rack_v2`, `ocp_open_rack_v3`, `other`, `unknown` | 새 규격은 열거 값만 더한다. 공식 규격에서 확인하지 못한 규격(Open19)은 `other`로 받고 이름은 `rack_standard_note`에 적는다 |
| `unit_kind` | `u`, `ou`, `su`, `other` | `total_u`는 이 단위의 수. 이름은 그대로(별칭 없음) |
| `unit_height_mm` | 44.45(U), 48(OU, OCP 규격에서 확인), 25(`su`, ETSI의 장착 간격에서 확인) | 다른 규격의 장비를 섞을 때 환산한다 |
| `rail_width_mm` | 값은 소스가 준다 | 기존 `width_mm`은 바깥 폭으로 읽는다. ETSI의 폭 600mm와 장착 구멍 폭 535mm는 규격에서 확인했다 |
| `power_delivery` | `pdu_outlet`, `busbar_12v`, `busbar_48v`, `cable`, `other` | 섞어 쓰면 주된 것 하나와 설명 |
| `cooling_method` | `air`, `rear_door`, `direct_liquid`, `immersion`, `hybrid`, `other` | |
| `form_factor` | 기존 값 유지 | 형태 |

장착 장비의 `height_u`는 "그 랙의 단위로 센 높이"로 읽는다. 새 부품 종류(`facility` 층): `RackBusbar`, `BatteryShelf`, `CoolantManifold`, `QuickConnector`, `EquipmentTray`. 이미 있는 `PowerShelf`, `Cdu`, `RearDoorCooler`와 `PART_OF`, `POWERED_BY`, `COOLED_BY`로 잇는다. `Rack`에 `rack_serial`을 식별 키(강)로 더한다.

#### C4. 소프트웨어 공급망 (`software` 모듈)

| 종류 | 핵심 속성 | 식별 키 |
|---|---|---|
| SourceRepository | `forge_kind`, `default_branch`, `license_expression`(SPDX 식), `visibility` | 정규화한 복제 주소(강), 호스트 안의 저장소 번호(강. 이름이 바뀌어도 유지) |
| SourceRevision | `revision_kind`(commit, tag, release), `commit_id`, `tag_name`, `released_at` | 저장소+커밋 해시(강). 태그와 릴리스 이름은 약(옮길 수 있다) |
| CodeModule | `path`, `language`, `module_kind` | 저장소+경로(강) |
| Package | `ecosystem`, `package_name` | `purl`(버전 없는 형태, 강) |
| PackageVersion | `version`, `license_expression`, `content_digest` | `purl`(강), 내용 해시(강) |
| BuildArtifact (`tr.versioned_artifact`) | `artifact_kind`(container_image, binary, package, helm_chart, vm_image, model_weights, other), `content_digest` | 내용 해시(강), 이름+태그(약) |
| ContainerImage (바뀜) | 부모를 `BuildArtifact`로 | 지금 키 유지 |
| BuildRun (`ephemeral`) | SLSA 출처 필드: `build_type`, `builder_id`, `invocation_id`, `started_at`, `finished_at` | 빌더+실행 번호(강) |
| SoftwareDeployment | `deployment_kind`, `deployed_at`, `state`, `strategy` | 산출물+대상+환경(강) |

링크: `SourceRevision` `PART_OF` `SourceRepository`, `CodeModule` `PART_OF` `SourceRepository`, `BuildRun` `BUILT_FROM`(새) `SourceRevision`, `BuildArtifact` `PRODUCED_BY`(새) `BuildRun`, `BuildArtifact`와 `PackageVersion`과 `CodeModule`의 `DEPENDS_ON`(바인딩 더하기), `CodeModule` `PUBLISHED_AS`(새) `Package`, `Application` `DEFINED_IN`(새) `CodeModule`, `SoftwareDeployment` `DEPLOYS`(새, `requires`) `BuildArtifact`, `SoftwareDeployment` `RUNS_ON` `Workload`/`VirtualMachine`/`PhysicalServer`/`ClusterNode`/`Environment`, `ApplicationService` `REALIZED_BY` `SoftwareDeployment`, `SoftwareInstance` `INSTANCE_OF`(바인딩 더하기) `PackageVersion`.

"어느 서비스가 어느 저장소의 어느 판에서 빌드됐고 무슨 패키지를 쓰며 어디에 배포됐나"는 `ApplicationService → SoftwareDeployment → BuildArtifact → BuildRun → SourceRevision → SourceRepository`와 `BuildArtifact → PackageVersion`, `SoftwareDeployment → RUNS_ON` 경로이다. 수집은 모든 커밋이 아니라 빌드와 배포가 가리키는 판만 올린다. 취약점과 사용권 판정은 이 묶음에 넣지 않는다.

#### C5. AI 모델과 에이전트 (`ai` 모듈)

| 종류 | 부모 | 핵심 속성 | 식별 키 |
|---|---|---|---|
| AiModel | | `model_family`, `model_kind`(llm, embedding, vision, other), `license_expression`, `provider_kind`(self_trained, third_party, hosted) | 등록부+이름(강, 등록부 범위) |
| AiModelVersion | `BuildArtifact` | `version`, `parameter_count`, `format`, `context_length`, `base_model_version`(참조) | 가중치 내용 해시(강), 등록부+모델+판(강) |
| ModelEndpoint | `Endpoint` | `serving_runtime`, `api_style`, `hosting`(internal, external) | 서비스+이름(강), 주소(약) |
| TrainingRun (`ephemeral`) | | `run_kind`(pretrain, fine_tune, eval), `started_at`, `ended_at`, `state` | 소스의 실행 번호(강) |
| Agent | | `agent_kind`, `framework`, `version`, `description`, `card_url` | 에이전트 카드 주소(강), 플랫폼+에이전트 번호(강) |
| AgentScope | | `task_kind`(monitor, diagnose, propose, change), `permission_level`(read, propose, execute), `approval_required`, `valid_from`, `valid_to`, `state` | 에이전트+대상+작업 종류(강) |
| McpServer | | `transport`, `endpoint`, `version` | 주소(강), 이름+호스트(약) |
| McpTool | | `tool_name`, `mutates`, `reversibility`, `description` | 서버+도구 이름(강) |

링크: `AiModelVersion` `PART_OF` `AiModel`, `AiModelVersion` `PRODUCED_BY` `TrainingRun`, `AiModelVersion` `DERIVED_FROM`(새) `AiModelVersion`, `Job` `PART_OF` `TrainingRun`, `ModelEndpoint` `SERVES`(새, `requires`) `AiModelVersion`, `ModelEndpoint` `RUNS_ON` `Job`/`Workload`/`VirtualMachine`, `ApplicationService`/`Application`/`Agent` `USES_MODEL`(새, `requires`) `ModelEndpoint`/`AiModel`, `Agent` `USES_TOOL`(새, `requires`) `McpTool`, `McpTool` `PART_OF` `McpServer`, `Agent` `CALLS`(바인딩 더하기) `Agent`, `Agent` `RUNS_ON`, `Agent` `OWNED_BY` `Team`, `AgentScope` `PART_OF` `Agent`, `AgentScope` `APPLIES_TO` 아무 객체(`any` 바인딩). 대응표: OpenTelemetry 생성형 AI 규약의 `gen_ai.agent.id/name/description/version`("개발 중"이라 맞춤), A2A 카드의 이름, 설명, 주소, 기능(저장소가 Apache-2.0이라 필드 이름과 열거 값은 가져옴), MCP의 서버와 도구(규격과 코드가 Apache-2.0, 문서는 CC-BY-4.0이라 이름과 필드는 가져옴), MLflow의 등록 모델과 모델 판(맞춤).

"어느 에이전트가 어느 시스템에서 무슨 일을 하나"는 `Agent ← AgentScope → 대상`과 `task_kind`, `permission_level`로 답한다. 도구의 `mutates`와 `reversibility`는 액션 타입의 축 이름을 그대로 쓴다.

#### C6. GPU를 끝에서 끝까지 잇기

`Accelerator`(GPU)가 한 줄로 이어진다.

```
GPU --PART_OF--> PhysicalServer (--REALIZED_BY<-- SchedulerNode / ClusterNode)
Allocation --ALLOCATES--> GPU            Allocation --PART_OF--> Job
Job --FOR_SERVICE--> ApplicationService  Job --FOR_PROJECT--> Project
Job --OWNED_BY--> Person / Team          Job.workload_purpose = 학습 | 추론 ...
ModelEndpoint --RUNS_ON--> Job           ModelEndpoint --SERVES--> AiModelVersion --PART_OF--> AiModel
ApplicationService --USES_MODEL--> ModelEndpoint
TrainingRun <--PART_OF-- Job    AiModelVersion --PRODUCED_BY--> TrainingRun
```

작업과 서비스의 연결은 스케줄러의 계정, 네임스페이스, 라벨에서 도출한 것이므로 근거는 `derived`이고 매핑 규칙을 소스 정의가 가진다(`declared`로 적은 것과 구분).

#### C7. 용량 계획 (`planning` 모듈, 과제는 `service` 층)

흐름: 수요 조사 → 투자 심의와 진행 → 배분량 산정 → 장비 입고와 설치 → 서비스 개시 → 자원 할당. 모든 계획 객체가 `capacity_stage`(demand_survey, investment_review, allotment, receiving_setup, service_open, allocation)와 자기의 `state`를 가진다.

| 쪽 | 종류 | 핵심 속성 |
|---|---|---|
| 계획 | PlanningCycle(조사 회차) | `period_start`, `period_end`, `state` |
| 계획 | DemandRequest(수요 신청) | `purpose`(training, inference), `quantity`, `period_start`, `period_end`, `state`. 신청자, 서비스, 과제, GPU 제품 모델은 링크 |
| 계획 | Project(과제, `service` 층) | `project_code`, `project_kind` |
| 계획 | InvestmentCase(투자 건) | `review_state`, `progress_state`, `amount`(`confidential`) |
| 계획 | CapacityAllotment(배분) | `quantity`, `resource_kind`, `period_start`, `period_end`, `state` |
| 계획 | PurchaseOrder(구매·입고) | `ordered_at`, `expected_arrival`, `quantity_ordered`, `quantity_received`, `state` |
| 관측 | 실제 장비(`Accelerator`, `PhysicalServer`, …), `Job`, `Allocation`, `UsageSummary`, `UsageLimit` | 위 C1~C2 |

링크: `DemandRequest` `PART_OF` `PlanningCycle`, `DemandRequest` `OWNED_BY`(신청자) `Person`/`Team`, `DemandRequest` `FOR_SERVICE`/`FOR_PROJECT`, `DemandRequest` `FOR_PRODUCT`(새, `record_only`) `HardwareProduct`, `DemandRequest` `COVERED_BY`(바인딩 더하기) `InvestmentCase`, `CapacityAllotment` `FUNDED_BY`(새) `InvestmentCase`, `CapacityAllotment` `APPLIES_TO` 서비스나 과제, `PurchaseOrder` `FULFILLS`(새) `InvestmentCase`/`CapacityAllotment`, 도착한 장비 `FULFILLS` `PurchaseOrder`, `UsageLimit` `ENFORCES`(새) `CapacityAllotment`.

**의도와 관측 대조.** 같은 속성의 두 값을 대조하는 ADR-0199의 길은 그대로 쓴다. 이 영역의 대조는 서로 다른 객체 사이의 수 비교라서 새 읽기 뷰 `allotment_status`가 한다(`redundancy_status` 뷰의 선례): 배분마다 배분량, 구매 건 수량, 받은 수량, 설치된 GPU 수(관측), 한도에 반영된 양(`UsageLimit`), 쓴 양(`UsageSummary`)을 내고, "배분 대비 실제 사용"과 "신청했지만 아직 입고나 설치가 안 된 것"을 가른다. 장비가 도착하기 전에는 개별 장비 객체가 없으므로 `lifecycle_state`(planned, ordered, staged)의 객체는 만들지 않고 구매 건의 수량으로 센다.

#### C8. 제품 카탈로그

`HardwareProduct`(`hardware` 층)를 둔다. NetBox의 장비 종류, 모듈 종류, 랙 종류가 같은 틀이다.

| 종류 | 부모 | 핵심 속성 | 식별 키 |
|---|---|---|---|
| HardwareProduct | | `product_kind`, `manufacturer`, `product_name`, `part_number`, `product_aliases` | 제조사+부품 번호(강), 제조사+제품 이름(약, 표기가 다르다) |
| GpuProduct | HardwareProduct | `memory_gib`, `architecture`, `tdp_w`, `link_technology`, `partition_support` | 위와 같음 |
| ServerProduct | HardwareProduct | `form_factor`, `height_units`, `max_gpu_count` | |
| NetworkDeviceProduct | HardwareProduct | `port_count`, `max_speed_gbps`, `fabric_kind` | |
| RackProduct | HardwareProduct | `rack_standard`, `unit_kind`, `total_units`, `power_delivery`, `cooling_method` | |

개별 장비는 `INSTANCE_OF`(바인딩 더하기, 특성 `tr.serialized`에 건다)로 제품을 가리킨다. 장비의 `manufacturer`와 `model` 값은 그대로 관측값으로 남고 제품 링크와 어긋나면 의도와 관측의 불일치로 문제 목록에 오른다. 신청과 구매 건은 `FOR_PRODUCT`로 같은 객체를 가리킨다. 서버, 네트워크 장비, 랙에도 같은 방식이다.

#### C9. 방화벽과 보안 정책 (`network` 층)

지금 모델에는 `Firewall` 장비(`ha_mode`, `inspection`, `policy_engine_version`)만 있다. 장비 방화벽, 클라우드 보안 그룹, 쿠버네티스 네트워크 정책을 한 벌의 공통 개념으로 담는다.

| 종류 | 부모 | 핵심 속성 | 식별 키 |
|---|---|---|---|
| SecurityZone | `LogicalGroup` | `zone_kind`(trust, untrust, dmz, internal, external, management, other) | 장비+이름(강) |
| SecurityPolicy (정책 묶음) | | `policy_kind`(device_rulebase, nat_rulebase, cloud_security_group, cloud_network_acl, kubernetes_network_policy, other), `evaluation_mode`(ordered_first_match, priority_first_match, additive_allow, other), `default_action`, `stateful`, `rule_count` | 소스의 객체 번호(강), 장비+이름(약) |
| SecurityRule | | `rule_id`, `position`(정책 묶음 안의 평가 순서), `priority_raw`, `enabled`, `action`(accept, drop, reject), `direction`(ingress, egress, both), `protocol`, `ip_family`, `source_ports`, `destination_ports`, `logging`, `hit_count`(`dynamic`) | 정책 묶음+규칙 번호(강), 소스의 객체 번호(강) |
| NatRule | | `rule_id`, `position`, `enabled`, `nat_kind`(source_nat, destination_nat, static_nat, other), `translated_address`, `translated_ports`, `hit_count` | 정책 묶음+규칙 번호(강) |
| AddressObject | | `address_kind`(host, prefix, range, fqdn, service_tag, any, other), `value`, `ip_family` | 소스의 객체 번호(강), 장비+이름(약) |
| AddressGroup | `LogicalGroup` | 묶음 종류 | 소스의 객체 번호(강) |
| ServiceObject | | `protocol`, `source_ports`, `destination_ports`, `service_origin` | 소스의 객체 번호(강), 장비+이름(약) |
| ServiceGroup | `LogicalGroup` | | 소스의 객체 번호(강) |

새 식별자 방식은 `security_object_id`(소스 범위) 하나이다.

**조사의 판정**(공식 문서 한두 곳만 읽었다).

| 대상 | 판정 | 이유와 가져온 것 |
|---|---|---|
| IETF ACL YANG(RFC 8519) | 가져옴 | 사용권이 간소화 BSD(IETF 신뢰 법률 조항)이다. `action`의 값 `accept`, `drop`, `reject`(forwarding 값), 방향 `ingress`, `egress`, 규칙이 순서 있는 목록이라는 점, 일치 조건(3층 주소, 4층 포트)의 이름을 쓴다 |
| OpenConfig ACL | 참고 | 쪽 문서에 사용권 문구가 없어 확인하지 못했다. 구조(`acl-set`, `sequence-id`가 작은 것부터)는 RFC 8519와 같은 방향이라 이름만 맞춘다 |
| IETF I2NSF NSF 쪽 인터페이스 | 참고 | 아직 인터넷 초안이다(RFC 번호 없음). 규칙의 `enable`, 우선순위(1~255, 큰 것이 먼저), 해결 전략(처음 맞는 규칙 등)의 개념만 참고하고 이름은 맞추지 않는다 |
| 쿠버네티스 NetworkPolicy | 맞춤 | 3, 4계층을 다루고 네트워크 플러그인이 있어야 적용된다는 것을 확인했다. 허용만 있고(거부 규칙 없음) 규칙이 더해진다. `SecurityPolicy`의 `additive_allow` |
| 클라우드 보안 그룹과 방화벽 규칙 | 맞춤 | AWS 보안 그룹은 허용만 있고 규칙이 하나로 합쳐지며 출처가 대역, 접두어 목록, 다른 보안 그룹이다. Azure 네트워크 보안 그룹은 우선순위 100~4096에서 작은 것이 먼저이고 처음 맞는 규칙에서 멈추며 허용과 거부가 있다. Google의 VPC 방화벽 규칙은 우선순위 0~65535(기본 1000)이고 켜짐과 꺼짐이 있으며 대상을 태그나 서비스 계정으로 고른다 |

대응표(공통 이름이 어디에 닿는가).

| 공통 | 장비 방화벽 | RFC 8519 | OpenConfig | I2NSF | 쿠버네티스 | AWS | Azure | Google |
|---|---|---|---|---|---|---|---|---|
| SecurityZone | 구역 | (없음) | (없음) | (없음) | (없음) | (없음) | (없음) | (없음) |
| SecurityPolicy | 규칙 묶음 | ACL | acl-set | policy | NetworkPolicy | 보안 그룹, 네트워크 ACL | 네트워크 보안 그룹 | 방화벽 규칙의 묶음, 방화벽 정책 |
| SecurityRule | 규칙 | ACE | acl-entry | rule | ingress, egress 한 줄 | 규칙 | 보안 규칙 | 규칙 |
| `action` | 허용, 차단, 거절 | accept, drop, reject | ACCEPT, DROP, REJECT | pass, drop, reject | (허용만) | (허용만) | Allow는 accept, Deny는 drop | allow는 accept, deny는 drop |
| `position`, `priority_raw` | 순서 | ACE의 순서 | sequence-id | priority | (없음) | (없음) | priority | priority |
| `enabled` | 켜짐 | (없음) | (없음) | enable | (없음) | (없음) | (없음) | 켜짐과 꺼짐 |
| AddressObject | 주소 객체 | prefix 일치 | 주소 | 3층 조건 | ipBlock | 대역, 접두어 목록 | 주소, 서비스 태그 | 대역 |
| AddressGroup | 주소 그룹 | (없음) | (없음) | (없음) | (없음) | 접두어 목록, 다른 보안 그룹 | 애플리케이션 보안 그룹 | (없음) |
| ServiceObject | 서비스 | 4층 포트 | transport | 4층 조건 | ports | 프로토콜과 포트 범위 | 프로토콜과 대상 포트 | 프로토콜과 포트 |

**기존 모델과 잇기.** 규칙의 주소는 `MATCHES_SOURCE`, `MATCHES_DESTINATION`(새, `record_only`)로 `AddressObject`, `AddressGroup`, 기존 `IpAddress`와 `Prefix`에 잇고, 쿠버네티스는 `Namespace`와 `Workload`와 `Pod`, 클라우드 보안 그룹은 다른 `SecurityPolicy`와 `VirtualMachine`에 잇는다. 서비스는 `MATCHES_SERVICE`, 구역은 `FROM_ZONE`, `TO_ZONE`, 변환 뒤의 주소는 `TRANSLATES_TO`(모두 새, `record_only`)이다. `AddressObject`는 기존 `RESOLVES_TO`로 `IpAddress`와 `Prefix`에 닿는다. 구역은 `Interface`와 `Vlan`이 `MEMBER_OF`로 속한다. 정책 묶음은 `APPLIES_TO`로 장비, `VirtualMachine`, `VirtualNic`, `Interface`(클라우드 보안 그룹), `Namespace`, `Workload`, `Pod`(쿠버네티스 정책)에 걸린다. 규칙은 `PART_OF`로 정책 묶음에 속한다.

**규모와 변동성.** 장비 하나에 규칙이 수만 개일 수 있다. 규칙 순서는 `position`(정책 묶음 안의 위치)이고, 적중 횟수 `hit_count`는 `dynamic`(`volatile`)이라 현재 값만 둔다. 규칙 수집은 소스 정의로 켜고 끈다.

**보안.** 규칙, 주소와 서비스 객체의 내용 속성(`action`, `protocol`, 포트, `value`, 변환 주소, `hit_count`)은 기본 `confidential`이다. `name`과 `rule_id`는 `open`이라 사람이 쓴 설명이 아니라 중립 값이다. 행 범위 키로 쓸 속성은 `owner_team`, `service_name`이다(정책 묶음, 규칙, NAT 규칙, 주소와 서비스 객체와 그룹). 표준 모델은 범위 키를 선언하지 않고 조직이 선언한다.

**이번 범위 밖.** 통과 여부 계산, 즉 여러 방화벽을 지나는 경로 판정은 하지 않는다. 나중에 할 길은 이렇다. 장비마다 규칙을 평가하는 순수 함수(`evaluation_mode`와 `position`으로 처음 맞는 규칙을 고른다)를 두고, 경로(`CABLED_TO`와 `NEXT_HOP_VIA`의 끝)에 있는 방화벽의 판정을 차례로 이어 붙인다. 이때 `SecurityZone`과 `Interface`의 소속이 입구와 출구 구역을 준다. 이 일은 별도의 결정으로 한다.

### D. 식별 키

1. 종류마다 강한 키를 여럿 둔다. 위 표의 "식별 키" 열이 초안이다. 모델 파일의 키 정의에 다음을 더한다: `scope`(global, source, parent, host), `reuse`(unique, reusable), `placeholder_values`(제조사가 빈칸으로 두는 값. 예: 모두 0인 UUID, "To Be Filled By O.E.M." 같은 문자열).
2. **같은 대상으로 볼 수 있는 기준을 표로 적는다**(`identity_equivalence`). 한 종류 안에서 어느 키끼리 같은 대상의 다른 이름인가.

| 종류 | 서로 같은 대상으로 봐도 되는 키(같은 줄) | 같은 대상으로 보면 안 되는 것 |
|---|---|---|
| PhysicalServer | 제조사+시리얼 = 시스템 UUID = BMC가 낸 시스템 번호(BMC 범위) = BMC MAC(BMC 객체를 거쳐) | 호스트 이름(재사용), OS의 머신 ID(OS 설치의 것. 복제 이미지에서 겹침) |
| Accelerator | `gpu_uuid` = 제조사+시리얼 = BMC가 낸 프로세서 번호(BMC 범위) | PCIe 버스 번호(서버 안에서만 안정) |
| NetworkAdapter | 시리얼 = MAC들의 집합 = 인피니밴드 노드 GUID | 이름(`eth0` 등) |
| NetworkDevice(스위치) | 시리얼 = LLDP 섀시 ID = 시스템 GUID | 관리 주소(재사용) |
| Job | 스케줄러+작업 번호+제출 시각 = 객체 UID | 작업 번호 단독(다시 쓰인다) |
| SourceRepository | 정규화한 복제 주소 = 저장소 번호(호스트 안) | 저장소 이름(바뀐다) |
| BuildArtifact | 내용 해시 | 이름+태그(옮길 수 있다) |
| PackageVersion | `purl` = 내용 해시 | 이름만 |
| AiModelVersion | 가중치 내용 해시 = 등록부+모델+판 | 표시 이름 |
| Agent | 카드 주소 = 플랫폼+에이전트 번호 | 이름 |
| HardwareProduct | 제조사+부품 번호 | 제품 이름만(표기 차이는 별칭표로 모은다) |

3. 판정 3가지(ADR-0242가 쓴다): 같은 줄의 강한 키가 하나라도 맞으면 `same`; 약한 키만 맞으면 `possibly_same`(기존 `POSSIBLY_SAME_AS`); 같은 줄에서 강한 키 두 개가 서로 다른 값으로 어긋나면 `conflict`(합치지 않고 문제 목록).
4. 식별자 방식(`identifier_schemes.json`)에 더한다: `gpu_uuid`, `gpu_partition_uuid`, `ib_node_guid`, `ib_port_guid`, `ib_system_guid`, `purl`, `git_commit_id`, `repo_clone_url`, `forge_repo_id`, `content_digest`, `slurm_job_key`, `a2a_card_url`, `mcp_server_url`, `hardware_part_number`, `rack_serial`.

### E. 개인 정보

- 사람이 연결되는 속성(신청자, 작업 제출자, 사용자별 사용 요약)의 기본 민감 등급은 `restricted`이다. 금액(`InvestmentCase.amount`), 에이전트 권한 범위의 상세는 `confidential`이다.
- `name`은 `open`이어야 하므로 이 종류들의 `name`은 사람이 읽는 이름이 아니라 스케줄러의 작업 번호, 신청 번호 같은 중립 값이다. 사용자가 붙인 작업 이름, 명령, 경로는 별도 속성(`restricted`, 수집 기본 꺼짐)이다.
- 행 범위 권한의 `scope_key`(타입마다 4개까지)로 쓸 속성을 이렇게 둔다(표준 모델이 선언하지는 않는다. 조직이 겹침으로 정한다. "구현에서 달라진 것" 5, 5-3): `Job`, `Allocation`, `UsageSummary`, `DemandRequest`는 `project_code`, `service_name`, 소유 팀. `Person`은 `Person`의 소속 팀을 읽는 쪽이 정한다. 사용자별 사용량은 본인과 그 팀 담당자만 본다.
- `Person`은 지금처럼 로그인 시스템의 불투명한 참조만 둔다.

### F. 구현 순서

1. 판 관리 바탕: `model_changelog.json`, 별칭 `since/until`, `crosswalk` 구조, 판 비교와 변경 분류, 과거 판 읽기. 시험은 "새 종류만 더하는 판 올리기가 기존 KG와 해시를 안 건드린다".
2. 식별 키 확장(`scope`, `reuse`, `placeholder_values`, `identity_equivalence`)과 새 식별자 방식. ADR-0242가 바로 쓸 수 있게 한다.
3. 랙의 속성과 새 부품, `HardwareProduct`와 `INSTANCE_OF` 바인딩. (기존 데이터를 가장 덜 건드린다.)
4. GPU 인프라(`tr.gpu_device`, `GpuPartition`, `GpuFabric` 등)와 제품 연결.
5. 스케줄러: `retention_class`와 `ephemeral_ttl`, 합성 부하로 링크 쓰기 양을 잰 다음, 종류 더하기, 스트림 수집, `UsageSummary`.
6. 소프트웨어 공급망과 AI 모델(같은 `BuildArtifact`를 쓰는 부분을 함께), 에이전트.
7. 용량 계획 종류와 `allotment_status` 뷰. GPU를 끝에서 끝까지 잇는 질의를 역량 질문(competency)에 올린다.
8. 설계 문서와 합성 세계(worldgen)에 새 영역을 더한다.
9. 방화벽과 보안 정책(C9): 구역, 정책 묶음, 규칙, NAT 규칙, 주소와 서비스 객체와 그룹, 링크 6개. 시험은 "서비스 A에서 B로 가는 통신을 허용하는 규칙 찾기"와 "서버 하나를 없앴을 때 대상이 사라지는 규칙 찾기"이다.

## 이유

- 규격마다 종류를 나누면 규격이 늘 때마다 모델과 정의가 깨진다. 속성이면 열거 값만 더한다(조사 결과 NetBox도 폼 팩터와 폭만 속성으로 두고 규격은 안 다룬다).
- 스케줄러 두 계열은 개념이 거의 겹쳐서 공통 이름 한 벌과 대응표가 가장 단순하다. 예약만 한쪽에 있다.
- 소프트웨어 공급망은 `purl`, CycloneDX, SLSA가 열려 있고 널리 쓰여서 이름을 가져온다. 에이전트와 AI 모델은 표준이 아직 "개발 중"이라 이름만 맞춘다.
- 링크에 속성이 없으니 "누가 어느 시스템에서 무슨 일"과 "작업이 쓰는 GPU"는 객체(`AgentScope`, `Allocation`)로 둔다.

## 대안과 기각

| 대안 | 기각 이유 |
|---|---|
| 규격마다 `Rack` 하위 타입 | 규격이 늘 때마다 타입이 늘고 한 KG에 섞이면 질의가 갈라진다 |
| `Gpu`를 `Accelerator`의 하위 타입으로 | 기존 객체의 타입을 옮기는 길이 정해져 있지 않다. 특성으로 시작하고 길이 생기면 다시 본다 |
| 스케줄러마다 종류(`SlurmJob`, `KueueWorkload`) | 두 계열을 같은 무게로 묻지 못한다 |
| 작업 모두를 KG에 영구 보관 | 수가 많고 수명이 짧다. `UsageSummary`로 충분하다 |
| 작업과 GPU를 링크로만(`Allocation` 없이) | 링크에는 속성이 없고 `volatile`도 못 된다 |
| 외부 표준의 파일을 저장소에 복사 | 라이선스가 갈리고 표준이 바뀌면 틀어진다. 이름만 대응한다 |
| 에이전트 모델을 OpenTelemetry 규약에 그대로 | 아직 "개발 중"이고 권한 범위가 없다 |

## 결과

- 종류는 168에서 221, 링크 이름은 55에서 77로 늘었다(구현 뒤 데이터 파일이 확정한 수).
- 기존 KG, 정의, 식별 키, ID와 번호는 그대로이다. 바뀌는 종류(`Rack`, `Accelerator`, `ContainerImage`, `Fabric`, `NetworkInstance`)는 더하기만 한다.
- ADR-0242(중복 관리)가 D의 키와 같은 줄 표를 바로 쓸 수 있다.
- 구현은 순서대로 하고 단계마다 합성 예시와 이음 시험을 둔다.

## 정한 것 (제품 책임자, 열린 질문의 답)

1. 기존 객체의 타입 좁히기는 이번에 지원하지 않는다. GPU는 `Accelerator`와 특성 `tr.gpu_device`로 표현한다(C1).
2. `ephemeral` 객체는 끝 사건이 있으면 즉시, 없으면 "연속으로 안 보임" 규칙으로 닫는다(C2).
3. 하루 작업 수는 작은 합성 부하 시험만 넣고, 큰 측정은 실제 환경에서 한다(C2).
4. `allotment_status`는 저장하지 않는 읽기 뷰(계산)이다. 의도와 관측을 대조하는 기존 방식과 같다(C7).
5. A2A(저장소 Apache-2.0)와 MCP(규격과 코드 Apache-2.0, 문서 CC-BY-4.0)는 확인했다. 열거 값과 필드 이름을 "가져옴"으로 올린다.
6. Open19는 공식 규격으로 확인하지 못해 열거에 넣지 않고 `other`로 받는다. ETSI는 폭 600mm, 깊이 300 또는 600mm, 높이 2200mm, 장착 간격 25mm, 장착 폭 535mm를 확인했다(EN 300 119-3).

## 구현에서 달라진 것

구현하면서 봉인한 본문과 달라진 곳을 적는다. 모두 더하기만 하는 쪽으로 정했다.

1. `ContainerImage`의 부모를 `BuildArtifact`로 바꾸지 않는다. 부모를 바꾸면 기존 종류가 바뀌는 것이라, 표지 특성 `tr.versioned_artifact`를 `BuildArtifact`, `AiModelVersion`, `ContainerImage`에 붙이고 링크는 이 특성에 건다. `AiModelVersion`도 `BuildArtifact`의 하위가 아니라 같은 특성을 가진 별도 종류이다.
2. `tr.deliverable`은 만들지 않았다. 필요가 없어졌다.
3. `Project`(과제)는 링크 `FOR_PROJECT`가 5단계에서 필요해 그때 더했다.
4. `ephemeral_ttl`은 만들지 않았다. 끝난 객체의 이력은 ADR-0240의 보존 기간이 지운다.
5. 행 범위 키(`scope_key`)는 표준 모델이 선언하지 않는다. 표준 모델이 선언하면 모든 KG가 행 범위용 질의 스키마를 하나 더 갖게 되어(6에서 12) 만들기와 지우기가 두 배로 무거워지고, 기존 KG에도 스키마가 늘어난다. 범위 키로 쓸 속성(`project_code`, `service_name`, `owner_team`)만 두고, 선언은 조직이 한다(ADR-0050의 겹침 속성).
5-1. 종류가 53개 늘어 KG 하나를 지울 때 마지막 단계의 잠금이 한도(5120)를 넘었다. 종류별 표(`t_N`, `s_N`)를 24개씩 먼저 지우는 단계(`types`)를 더했다. 한도는 그대로이다.
5-2. 릴리스 기록(`pgschema/testdata/released`)에는 이 판의 기록을 미리 더하지 않는다. 기록은 릴리스 때 마지막 커밋에서 만든다(`praxium version --record`). 처음에는 기록이 없으면 앞뒤 판정의 시험(`pgstore/dgr_accept_test.go`) 셋이 실패했다. 판정이 "이 빌드의 표준 모델이 릴리스 기록에 있다"를 바랐기 때문이다. 이러면 릴리스 사이에 표준 모델을 바꾸는 모든 변경이 깨지고, 기록을 미리 만들어 맞추면 거짓 기록이 된다. 그래서 판정 코드를 고쳤다(`pgstore/defstandard.go`). 빌드는 자기 표준 모델을 실행 파일에 담고 있으므로 자기 자신에 대해서는 기록이 필요 없다. 알아볼 수 있는 표준 모델은 "릴리스 기록 전부와 이 빌드 자신"이고, 이 빌드 자신이 가장 새것이다(빌드는 자기보다 뒤의 릴리스 기록을 담지 못한다). 줄이 말하는 표준 모델이 이 안에 있고 자기 것이 아니면 서버가 앞이고, 이 안에 없으면 더 새 빌드가 쓴 줄이라 서버가 뒤이다. 릴리스 사이의 개발 빌드는 기록이 없으므로 다른 빌드가 앞뒤를 가릴 수 없고 "더 새 빌드"로 본다. 이 판정은 안전한 쪽(서버가 뒤이면 쓰지 않고 읽기만)이다. 시험의 사례 표(두 빌드의 순서, 이름이 바뀐 모델, 승인으로 되돌리기)와 단언은 그대로이고, 첫 줄의 확인만 "기록에 있다"에서 "자기 표준 모델을 안다"로 바꿨다. ADR-0164의 "이 빌드가 기록을 가진 판"(결정 3)에 이 빌드 자신이 든다는 뜻이다.
5-3. 조직이 행 범위 키를 정하는 방법. 겹침(ADR-0050)은 속성을 더하기만 하므로, 표준 모델의 `project_code`를 범위 키로 바꾸지는 못한다. 조직은 겹침으로 `org.`로 시작하는 새 속성(예: `org.project_scope`)을 `scope_key: true`로 `Job`과 `DemandRequest`(또는 공통 특성 `tr.common`)에 더하고, 수집 매핑이 소스의 과제 코드를 이 속성에 채운다. 그다음 권한 부여의 범위에 객체 조건 `org.project_scope = proj-a`를 두면 그 과제의 작업만 보인다. 합성 예시를 시험(`observe/std2_scope_test.go`)으로 지킨다: 과제 하나만 받은 사람은 그 과제의 작업과 수요 신청만 보고, 다른 과제의 것과 범위 키가 없는 종류는 보이지 않는다. 표준 속성을 직접 범위 키로 지정하는 길은 지금 없다(겹침은 기존 속성을 바꾸지 못한다). 범위 키가 하나라도 있는 종류가 있으면 그 KG는 행 범위용 질의 스키마를 6개 더 가지므로, 쓰는 조직만 그 비용을 낸다.
6. 합성 세계의 골든 해시를 한 번 바꿨다(기존 종류에 속성과 키가 더해져 생성기가 채우는 값이 달라졌다). 객체와 링크의 수는 그대로이고, 새 영역은 인자 `gpu_servers`(기본 0)로만 만든다.
7. 9단계(방화벽과 보안 정책)를 제품 책임자가 더했다(C9).

8. KG 하나를 만드는 비용을 재고, 종류별 표를 처음 쓸 때 만드는 방식(지연 생성)은 하지 않기로 했다. 한 서버에서 SQL을 차례로 실행해 문장 종류별로 쟀다(같은 기계, 기준은 1판 직전 커밋 `511723c7`, 표준 모델 168종과 221종).

   | 문장 | 기준 (문장 수, ms) | 지금 (문장 수, ms) |
   |---|---|---|
   | 표 | 265, 267 | 328, 360~400 |
   | 색인 | 651, 189 | 830, 295~315 |
   | 통계 | 342, 67 | 440, 83~85 |
   | 뷰 | 472, 933 | 658, 2060~2190 |
   | 함수 | 342, 126 | 474, 264~267 |
   | 권한 | 6, 448 | 6, 854~856 |
   | 합계 | 약 2530 | 약 4400~4740 |

   KG 하나를 만들고 지우는 시험(`TestIngestMakingAndDroppingAKGOfTheStandardModelFitsInTheDefaultLockTable`)은 45.3초에서 62.5초가 되었다. 합계의 약 3분의 2가 질의 스키마(뷰, 함수, 권한)이고, 표와 색인과 통계는 약 15~20%이다. 종류가 1.3배 늘었는데 뷰와 권한의 시간은 2배가 되었다(종류마다 속성이 늘어 뷰의 열이 많아졌다). 지연 생성은 줄일 수 있는 몫이 표, 색인, 통계의 15~20%뿐이고, 뷰는 표가 없어도 있어야 해서 빈 뷰를 두었다가 처음 쓸 때 바꿔야 한다. 그러면 수집, 지우기, 모델 갱신(Diff), 모든 시험이 "표는 있다"를 전제로 하므로 고칠 곳이 많고 이득이 작아 위험이 더 크다. 그래서 하지 않았다. 지우는 쪽은 `types` 단계(5-1)로 이미 잠금 한도 안에 든다. 뷰와 권한이 가장 컸으므로 권한을 줄였다. 질의 스키마를 만든 뒤 뷰와 함수마다 권한을 다시 주던 것(`GRANT ... ON ALL TABLES`)을 스키마의 기본 권한(`ALTER DEFAULT PRIVILEGES`)으로 바꿨다. 객체가 만들어질 때 권한이 같이 붙어 두 번 쓰지 않는다(`pgschema/qplan.go`). 읽는 사람이 받는 권한은 같고(등급별 역할이 자기 등급과 그 아래 스키마의 뷰와 함수를 읽는다), 행 범위와 등급별 접근 시험은 고치지 않고 통과한다. 뷰를 등급 사이에 나눠 쓰는 것은 이미 되어 있다(같은 뷰는 아래 등급의 스키마에서 찾는다: open 311개, restricted 7개, confidential 11개). 남은 두 벌은 워터마크 판(`_w`)이고 본문이 달라 나눌 수 없다.

   | 같은 기계에서 KG 하나의 SQL 합계 | 기준 | 권한 바꾸기 전 | 바꾼 뒤 |
   |---|---|---|---|
   | 권한 문장 (ms) | 448 | 855 | 1 |
   | 뷰 (ms) | 933 | 2060~2190 | 2140~2350 |
   | 합계 (ms) | 약 2530 | 약 4400~4740 | 약 3260~3580 |

   합계는 약 25% 줄었다. 뷰(약 65%)가 남은 몫이고, 뷰의 열이 늘어난 것이 원인이라 표준 모델 쪽에서 줄일 수 있는 것이 아니다. 전체 `go test ./...`는 58개 패키지가 모두 통과했다(`pgstore` 747초, `pgingest` 842초, `queryexec` 75초. 같은 기계를 다른 작업과 나눠 쓴 값이라 앞의 값과 바로 견주지 않는다). 패키지 시험 시간의 앞 값은 약 994초와 958초였다. 시험 시간을 줄이는 일은 다른 작업(`fix/small-and-ci`)이 맡는다.

9. 합성 세계 시험(`v2_chain`, `v2_domains`, `v2_scheduler`, `v2_scope`, `v2_security`, 시험 도구)은 `model` 단위가 `graph`와 `memstore`를 부를 수 없어서 `observe` 단위로 옮겼다(`observe/std2_*_test.go`). 같은 이유로 1판 기록은 `go:embed`로 읽고(`os`를 쓰지 않는다), `pgstore`는 자기 `testdata`에 1판 기록의 사본을 둔다. 작업 시간 재는 단언은 뺐다(시계를 읽지 않는 규칙).

## 요구사항

REQ-1550(표준 모델 판 번호와 올리기), REQ-1551(GPU 인프라), REQ-1552(작업 스케줄러와 수명), REQ-1553(랙 규격 속성), REQ-1554(소프트웨어 공급망), REQ-1555(AI 모델과 에이전트), REQ-1556(용량 계획과 계획 대 관측), REQ-1557(제품 카탈로그), REQ-1558(여러 식별 키와 같은 대상 표), REQ-1559(외부 표준 대응표), REQ-1560(개인 정보 기본값), REQ-1561(방화벽과 보안 정책), REQ-1562(규칙과 객체의 민감 등급). 요구사항 문서(requirements-model-storage.md)에 올렸다. REQ-999(모델 고정)는 풀렸다.
