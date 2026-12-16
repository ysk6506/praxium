---
title: ADR-0238 실패의 원인을 하나의 방식으로 남기고 보여 주며, 서버가 시작할 때 임시 폴더에 쓸 수 있는지 확인한다
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/cause_test.go
  - backend/internal/pgingest/cse_cause_test.go
  - backend/internal/httpapi/cse_cause_rest_test.go
  - backend/internal/ingestsvc/svc_faults_test.go
  - backend/cmd/praxium/spoolcheck_test.go
touches_protected:
  - docs/design-docs/adr/0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md
  - docs/design-docs/adr/0219-observability-at-scale-db-counted-quality-health-apart-from-quality-lineage-of-monitors-and-forgetting.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/product-specs/requirements-ingestion.md
  - docs/guides/install-on-kubernetes.md
  - docs/guides/definitions-and-upgrades.md
amends:
  - adr: "0134"
    what: 끝내지 못하고 남은 실행을 서버가 시작할 때만이 아니라 5분마다 다시 이어받는다(결정 8)
  - adr: "0219"
    what: 결정 7에서 하지 않았던 헬스의 "측정하지 못함" 이유 표시를 한다(결정 9)
decision_hash: 01b6480819883895
amended_by:
  - adr: "0250"
    what: 임시 폴더를 쓸 수 있는지 보는 일을 서버만이 아니라 명령줄 `ingest run`도 같은 함수로 한다(결정 10), 원인 글에 세부 코드와 대상을 더한다(결정 1)
---
# ADR-0238 실패의 원인을 하나의 방식으로 남기고 보여 주며, 서버가 시작할 때 임시 폴더에 쓸 수 있는지 확인한다

## 맥락

실제 API 수집에서 찾은 결함 가운데 셋은 실패해도 원인이 어디에도 남지 않아 조사할 수 없었다. 셋은 따로 보이지만 같은 구멍이다. 원인을 잃는 자리를 저장소 전체에서 찾았다.

1. **오류를 고정 문구로 바꾸며 원래 오류를 버린다.** `ingest.RunErrorReason`(flow_end.go)과 `ingestsvc.reasonOf`(takeover.go)가 종류별 고정 문구만 `end_reason`에 둔다. 오류 문구에 소스의 값이 섞일 수 있다는 이유였고, 비밀을 가려 남기는 길이 없어 원인 전체를 버렸다. `Flow.fail`은 실행을 끝내고 `nil`을 돌려주므로 `ingestsvc.report`가 로그에 남기는 `error`도 비어 있다.
2. **로그에 코드만 남긴다.** `cmd/praxium/falkor.go`(ended, keepFailure), `graphdesk.go`, `falkorstale.go`, `kafkasource/manager.go`가 `kernel.CodeOf(err)`만 적고, 헬스와 품질 일꾼의 경고는 가리지 않은 `err.Error()`를 적는다. FalkorDB가 답한 문구는 `falkorsink/client.go`가 비밀을 가려 오류에 담는데 부르는 쪽이 버린다.
3. **문제 기록이 조인 조건 때문에 빠진다.** 읽을 수 없는 줄(`unreadable_line`)은 파서가 사유와 칼럼과 줄 위치를 이미 계산해 `StageProblem`(No=-1)에 담는다. 그러나 줄에는 자연 키가 없어 `stlReceivedSQL`의 `s.key = r.key` 조인에 맞는 레코드가 없고, `DatasetIntake.count`는 종류별 개수만 센다. 사유는 실행 기록에도 보고에도 없다.

## 결정

1. **원인은 글 하나로 들고 다닌다.** `ingest.CauseText(err) string` 한 함수가 오류를 원인 글로 바꾸고 모든 자리가 이 글을 쓴다. 자리마다 다시 가리거나 자르지 않는다(저장소는 한 번 더 `CleanCause`를 거쳐 어느 쓰는 쪽이 빠뜨려도 새지 않게 한다).
2. **비밀은 값으로 먼저, 모양으로 그다음에 가린다.** (가) 그 실행이나 소스가 실제로 푼 시크릿의 값은 `WithCauseMask(err, mask)`로 오류에 달고(어댑터가 `WideMaskForms`로 만든 `SecretMask`), `CauseText`가 글에서 그 값 자체를 정확히 찾아 가린다. 상대 서버가 우리가 보낸 토큰을 오류 문구에 그대로 되돌려 줘도 가려진다. 지금 `pgsource`(읽기 오류)와 `httpsource`(읽기 실패)가 자기 오류에 달고, 시험이 이 경우를 본다. (나) 그다음 비밀의 모양을 가린다: `SensitiveName`의 낱말과 `dsn`, `pwd`, `client_secret` 등이 이름인 `이름=값`·`"이름":"값"`, 주소의 사용자 정보, `Authorization`과 `Cookie` 머리글, `Bearer`와 `Basic` 값, JWT. (다) `SourceError`는 `Message`만 쓰고 `Detail`과 안쪽 오류는 쓰지 않는다. (라) 제어 문자는 공백으로 바꿔 한 줄로 만들고 300글자(룬)에서 글자 경계로 잘라 `...`을 붙인다. 가리는 값은 `ingest.MaskedValue`(`***`)다.
3. **남기는 자리는 같은 글이다.**
   - 실행 기록: `RunEnd.Cause`를 실행의 `counts.end_cause`에 둔다(마이그레이션 없음. ADR-0235 결정 8과 같은 이유다). 읽을 때는 `RunRecord.EndCause`다. `end_reason`은 그대로이고 모든 읽는 쪽이 보는 고정 문구다. `FlowResult.End`는 글을 되풀이하지 않고 `FlowResult.Cause`가 갖는다. 서버가 넘겨받은 실행을 끝낼 때(takeover.go)도 같다.
   - 서버 로그: `ingestsvc.report`가 끝난 실행의 `cause`를 남기고, 읽을 수 없는 줄의 표본이 있으면 데이터셋마다 한 줄을 남긴다. FalkorDB 복사 경고와 헬스·품질 측정 경고는 `code`에 `cause`를 더한다. `falkorsink`는 `ingest`를 가져오지 않으므로 글은 `cmd/praxium`에서 만든다.
   - 줄 단위 문제: 줄에는 레코드가 없어 `record_problem`에 둘 수 없다(조인을 고치려면 가짜 키가 필요하고 같은 키의 실제 레코드와 섞인다). 그래서 실행 보고의 데이터셋마다 `samples`를 둔다. 데이터셋마다 앞의 10개(`MaxLineSamples`)이고 개수는 그대로 `unreadable`과 `problems`에 있다. 표본은 종류, 줄, 위치, 칼럼, 코드(파서가 준 `natural_key_empty` 따위), 글이다. 실행 기록의 `counts.receive.datasets[].samples`에 두며 마이그레이션은 없다.
   - FalkorDB 복사: `graph_export.cause`는 마지막 시도가 실패한 글이고 서버 프로세스의 메모리에 둔다. 복사의 상태 표(`kg_export_cursor`)에는 열을 더하지 않는다(마이그레이션 번호를 다른 작업과 겹치지 않으려고, 그리고 실패하면 다음 실행이 곧 다시 시도하므로). 서버를 다시 띄우면 다음 시도까지 널이다.
   - 안전장치 `incomplete`: 개수와 함께 실행 보고가 읽지 못한 것으로 보이는 데이터셋과 본 것만 읽은 것으로 보이는 데이터셋의 id를 API가 `left_out_datasets`와 `seen_only_datasets`로 준다. 저장하는 안전장치 판정(`GuardReason`)은 바꾸지 않고 보고의 데이터셋 줄(`coverage`)에서 만든다. 아예 받지 못한 데이터셋은 보고에 줄이 없어 이름이 없고 `left_out`이 센다.
4. **API의 모양.** `end.cause`는 널이거나 `{code, text, shown}`이다. `code`는 끝의 코드(화면이 번역한다)이고 `text`는 가린 글 또는 널, `shown`은 호출자가 글을 볼 수 있는지다. 그래서 "원인 없음"(`cause`가 널)과 "있지만 볼 수 없음"(`shown`이 거짓, `text`가 널)이 갈린다. `report.datasets[].samples`는 `{shown, count, items}`이고 볼 수 없으면 개수만 주고 `items`는 빈 목록이다. `graph_export.cause`는 `end.cause`와 같은 모양이다. 모두 필드를 더하는 호환되는 변경이다.
5. **누가 보는가.** 글에는 소스의 이름이나 값이 섞일 수 있다. 소스 정의의 미리 보기가 값을 보여 주는 기준(`values_shown`)을 그대로 쓴다: 능력 `inspect_sources`(편집자, 운영자, 관리자)와 그 소스의 범위(`Decide(subject, inspect_sources, Target{source, id})`). 소스 범위만 가진 운영자는 자기 소스의 실행의 원인을 본다. 읽기 역할은 볼 수 없다. `graph_export.cause`는 소스가 없어 역할만 본다. 경로의 역할(읽기)은 그대로다.
6. **오류 글을 읽지 않는다는 결정(ADR-0207)과 부딪히지 않는다.** ADR-0207이 막는 것은 오류 글을 보고 동작을 가르는 일(그래프가 있는지, 인덱스가 있는지)이다. 여기서 FalkorDB의 오류 글은 남기기만 하고, 어떤 분기에도 쓰지 않는다. 그래서 그 결정을 고치지 않고(`amends` 없음) 이 결정이 지킨다: 원인의 글은 로그와 응답으로만 가고, 코드 흐름은 이전처럼 코드(`kernel.Code`)로만 가른다.
7. **시험.** 비밀이 섞인 오류(주소의 자격 증명, 머리글, 비밀번호 키, DSN, JWT)가 기록과 로그에서 가려지고 길이가 상한 안임을 본다. 상대가 우리가 보낸 값을 아무 모양도 없는 글에서 되돌려 줘도 가려진다. 실패한 실행의 원인이 기록에 있고 끝에는 되풀이되지 않는다. 읽을 수 없는 줄의 사유와 칼럼과 줄이 PostgreSQL을 거쳐 보고에 나온다. API는 소스 범위만 가진 운영자에게 글을 주고 읽기 역할에게는 `shown`이 거짓이다. 모두 합성 데이터다.

## 남은 실행과 헬스

8. **남은 실행은 다시 이어받는다(TD-0021).** 실행기가 끝내지 못하고 남긴 실행(관문 대기 초과, 정리와 휘발 값의 실패)은 그 소스의 다음 시작을 `ingest_run_open`으로 막았고, 서버가 다시 뜰 때만 이어받았다. 서비스가 5분마다(`RetakeTick`, `DefaultRetakeTick`) `TakeOver`를 다시 부른다. 이어받다 실패하면 다른 실행처럼 원인을 로그에 남기고, 다음 주기에 다시 한다. 사람이 취소하는 길은 더하지 않는다(적용이 끝난 실행은 취소하지 않는다는 ADR-0129의 결정을 지킨다). 부채 대장에서 TD-0021을 닫는다.
9. **헬스의 "측정하지 못함".** 상태가 `unknown`인 자원은 `unknown_reason`을 준다: 그 자원이나 그것이 만들어지는 곳의 실행이 끝난 적이 없고 소비자의 검사도 돌지 않아 판정할 근거가 없다는 뜻이다. 실패한 실행은 `unknown`이 아니라 자기 검사로 `failing`이 되므로 이유는 이 하나다. 상태 표에 열을 더하지 않고 읽을 때 만든다. 헬스와 품질 일꾼의 실패 경고는 `cause`를 남긴다.

## FalkorDB 복사의 오래 걸림(P-7)에서 원인을 남기는 자리

복사는 실행이 끝난 뒤 같은 고루틴에서 동기로 돌고(`falkorCopy.ended`) 객체마다 왕복한다. 이번에는 구현하지 않는다. 나중에 비동기 작업이나 배치로 바뀌어도 원인을 남기는 자리가 바뀌지 않게 정해 둔다.

- 원인을 만드는 자리는 한 곳이다: `falkorCopy.sync`(한 번의 시도). 호출하는 쪽이 동기 훅(`ended`)이든, 다시 만들기(`rebuildOnce`)든, 앞으로의 작업 큐든 `sync`가 시도 하나의 끝에서 `setCause`를 부른다. 성공하면 지우고 실패하면 글을 둔다.
- 읽는 자리도 한 곳이다: `causeOf(kg)`를 `graph_export.cause`가 읽는다. 비동기가 되면 `running`이 참인 동안 직전 글이 보이므로, 새 시도의 결과로만 바뀐다.
- 로그는 시도 하나마다 한 줄이고 `cause`를 단다. 묶음이 되어 여러 KG를 한 번에 하면 KG마다 한 줄이다.
- 실행의 끝(`end`)에는 복사의 원인을 적지 않는다. 복사는 실행이 끝난 뒤의 일이고 실행의 결과를 바꾸지 않는다(`ended`의 계약). 원인은 KG의 `graph_export`에만 있다.
- 상태 표(`kg_export_cursor`)에 원인 열을 두는 것은 비동기 작업이 서버를 다시 띄워도 원인을 이어야 할 때의 일이고, 그때 마이그레이션으로 더한다.

## 임시 폴더

10. **시작할 때 확인한다.** 소스 수집을 켠 서버는 시작할 때(`serveSources`) 임시 폴더(`TMPDIR`, 없으면 시스템의 것)에 폴더를 만들고 지워 본다. 못 만들면 폴더 이름과 이유, 고치는 법(쓸 수 있는 폴더를 마운트하거나 `TMPDIR`을 정한다)과 매니페스트에 넣을 `emptyDir` 몇 줄을 알리고 시작하지 않는다. 일부 실행이 나중에 조용히 실패하는 것보다 처음에 분명히 알리는 편이 낫다. 파생이 없는 정의만 쓰는 배포도 멈춘다(업그레이드하는 사람이 놀라지 않게 설치 안내와 업그레이드 안내가 "이 버전부터 쓰기 가능한 임시 폴더가 필요하다"를 적는다).
11. **매니페스트.** `deploy/kubernetes/base/statefulset.yaml`의 서버 컨테이너에 `/tmp`로 마운트하는 `emptyDir`(크기 상한 1Gi)를 더한다. `readOnlyRootFilesystem`과 다른 보안 설정은 그대로 둔다.
12. **다른 쓰기 폴더는 없다.** 서버가 쓰는 폴더를 찾았다: 데이터 폴더(`/var/lib/praxium`, 이미 PVC로 쓸 수 있다. 잠금, 저널, 시크릿, 모델 파일이 여기다)와 마스터 키의 사본(`/run/praxium/key`, 메모리 `emptyDir`)이다. 입력 폴더(`/etc/praxium/import`)는 읽기만 하는 ConfigMap이다. 사용자 설정 폴더(`os.UserConfigDir`)는 명령줄과 `local`이 마스터 키를 두는 기본 위치이고 매니페스트는 키 파일을 직접 정해 쓰지 않는다. 그래서 임시 폴더만 빠져 있었고 시작 확인과 매니페스트는 이 하나다.

## 이유

- 원인이 사라지는 곳이 셋이어도 원인을 만들고 가리는 곳은 하나여야 한다. 자리마다 가리면 한 자리가 빠졌을 때 비밀이 나간다.
- 모양만 보고 가리면 아무 모양도 없는 글(상대가 되돌려 준 토큰)을 놓친다. 그 실행이 푼 값을 아는 어댑터가 값으로 먼저 가린다.
- 고정 문구(`end_reason`)는 값이 섞일 수 있어 누구에게나 보여도 되는 글이고, 원인은 조사하는 사람의 글이다. 둘을 한 칸에 섞지 않는다.
- 줄 단위 문제를 `record_problem`에 억지로 넣지 않는다. 그 표는 레코드의 문제이고 줄에는 레코드가 없다.
- 화면이 번역할 수 있게 `code`를 따로 주고, 볼 수 없는 것과 없는 것을 `shown`으로 가른다. 나중에 코드나 필드를 더해도 호환된다.
