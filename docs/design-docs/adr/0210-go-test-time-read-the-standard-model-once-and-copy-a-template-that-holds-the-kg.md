---
title: ADR-0210 Go 테스트 시간을 줄인다 - 표준 모델을 한 번만 읽고, KG가 필요한 테스트는 KG가 든 템플릿을 복제한다
kind: decision
status: active
enforced_by:
  - backend/internal/model/standard_test.go
  - backend/internal/pgconn/tpl_test.go
touches_protected: []
updates_docs: []
updates_docs_reason: 테스트가 쓰는 도우미와 `model.LoadStandard`의 내부 동작만 바뀌고 사용자에게 보이는 동작과 설계 문서의 내용은 그대로다.
decision_hash: f468ed463668d905
---
# ADR-0210 Go 테스트 시간을 줄인다 - 표준 모델을 한 번만 읽고, KG가 필요한 테스트는 KG가 든 템플릿을 복제한다

## 맥락

CI의 Go 커버리지 검사는 패키지마다 14분 제한을 둔다. 최근 관문에서 `internal/pgingest`가 840초(테스트 약 314개), `internal/pgstore`가 728초, `cmd/praxium`이 645초였다. 제한을 넘긴 PR이 연달아 나왔고, 다른 브랜치가 테스트를 더 넣는다. 제한과 검사 규칙은 그대로 두고 일을 줄인다.

먼저 시간이 가는 곳을 쟀다(이 기계는 CPU 2개, PostgreSQL 18, `-cover`, `pgingest`를 혼자 돌림. 문장 로그와 CPU 프로파일).

- 이미 되어 있는 것: 테스트는 템플릿 복제(ADR-0120, ADR-0151)와 `t.Parallel`(ADR-0159)을 쓴다. `sleep`과 실제 시계 대기는 없다. 서버 설정(`jit`, 공유 버퍼, WAL 크기, `autovacuum`)을 바꿔 보았으나 시간은 달라지지 않았다.
- `pgingest`는 CPU에 묶여 있다. 합계는 약 660 CPU초(서버 459, 테스트 프로세스 202). 테스트 프로세스의 CPU 중 **28%가 `model.LoadStandard`**였다. 호출마다 내장 파일을 다시 읽어 검사하고 해시를 구한다(한 번에 수십 밀리초이고 쓰레기도 많이 만들어 GC가 20%를 더 먹는다). 테스트와 도우미가 테스트마다 서너 번, 연결을 열 때마다 불렀다. `pgstore`는 17%, `cmd/praxium`은 23%였다.
- 서버 쪽에서는 데이터베이스를 만들고 지우는 일(KG 하나가 든 템플릿은 파일 2,091개)이 문장 시간의 22%이고, KG를 테스트 안에서 새로 만드는 DDL(KG마다 약 1초)이 8%이다. 템플릿은 `rdfNew` 같은 도우미가 이미 쓰지만 `e.kg(t, 1)`과 `newRig`는 KG를 매번 새로 만들었다.
- 혼자 도는 측정 테스트(`pgiSerial` 등)가 직렬 단계를 이루지만, ADR-0120의 이유(플래너 통계의 시점)가 그대로라 건드리지 않는다.

## 결정

1. **`model.LoadStandard`는 프로세스에서 한 번만 읽는다.** 파일은 실행 파일에 들어 있어 답이 늘 같고, `Registry`는 만든 뒤 바뀌지 않는다(내보내는 값은 모두 복사본이다). 그래서 호출이 같은 `Registry`를 받는다. 오류도 한 번만 만들어진다(내장 파일이 깨진 때뿐이다).
2. **KG 하나가 필요한 테스트는 KG가 든 템플릿을 복제한다.** `pgingest`에는 `pgiOpenKG`(`pgiOpen`과 `e.kg(t, 1)`을 합친 것, `pgstore.NewTestDatabaseWithKG`), `pgstore`에는 `NewTestStoreWithKG`를 더하고 `newRig`가 쓴다. 복제본은 느린 길로 만든 것과 같다(`TestTpl…`이 비교한다). 다른 번호의 KG나 KG를 만드는 일 자체를 시험하는 테스트는 그대로 `CreateKG`를 부른다.
3. **하지 않은 것**: 테스트를 지우거나 약하게 하지 않았고, 제한 시간과 하네스는 그대로다. 측정 테스트를 나란히 돌리는 것, 서버 설정, 패키지 나누기는 하지 않았다(이득이 작거나 위험이 크다).

## 전과 후

같은 기계, 같은 명령(`go test -count=1 -cover`, PostgreSQL 18). 혼자 돌린 값과, 관문처럼 `pgingest`와 `pgstore`를 함께 돌린 값(CPU 2개를 나눠 쓴다)이다.

| 패키지 | 전, 혼자 | 후, 혼자 | 전, 함께 | 후, 함께(두 번) |
|---|---|---|---|---|
| `internal/pgingest` | 404초(CPU 약 660초) | 362초(CPU 약 520초) | 589초 | 507초, 492초 |
| `internal/pgstore` | 322초 | 299~320초 | 476초 | 424초, 433초 |
| `cmd/praxium` | 205초 | 174~187초 | | |

## 결과

- 테스트의 단언, 입력, 수는 그대로다. 같은 CPU 일에 더 짧은 시간이 든다.
- 남은 시간의 대부분은 테스트가 파이프라인을 돌리는 일(`pgingest`는 문장 350만 개)과 데이터베이스를 복제하고 지우는 일, 혼자 도는 측정 테스트다. 더 줄이려면 제품 쪽(트랜잭션마다 도는 확인 문장 묶기, 큰 적용 뒤 정리를 빈 표에서 건너뛰기)이나 패키지 나누기를 따로 정한다.
