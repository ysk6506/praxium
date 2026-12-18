---
title: ADR-0250 실행의 결과를 읽는 쪽마다 같은 모양으로 주고, 실패의 원인에 세부 코드와 대상을 싣는다
kind: decision
status: active
enforced_by:
  - backend/internal/ingest/wro_outcome_test.go
  - backend/internal/ingestsvc/wro_stream_test.go
  - backend/internal/httpsource/wro_subcode_test.go
  - backend/internal/egress/wro_refused_test.go
  - backend/cmd/praxium/wro_run_pg_test.go
  - backend/internal/pgsource/wro_subcode_test.go
  - backend/internal/pgingest/wro_warning_test.go
  - backend/internal/ingest/wro_jsonreason_test.go
  - apps/web/src/run-outcome-screen.test.tsx
touches_protected:
  - docs/design-docs/adr/0238-one-way-to-carry-the-cause-of-a-failure-and-a-writable-temporary-folder.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/product-specs/requirements-ingestion.md
  - docs/guides/ingest-definitions.md
  - docs/guides/operate-the-server.md
amends:
  - adr: "0238"
    what: 임시 폴더를 쓸 수 있는지 보는 일을 서버만이 아니라 명령줄 `ingest run`도 같은 함수로 한다(결정 10), 원인 글에 세부 코드와 대상을 더한다(결정 1)
decision_hash: 9de4182e73da584c
amended_by:
  - adr: "0261"
    what: 실행 결과의 경고에 `rate_reduced`가 더해진다(결정 12의 자리를 쓴다)
---
# ADR-0250 실행의 결과를 읽는 쪽마다 같은 모양으로 주고, 실패의 원인에 세부 코드와 대상을 싣는다

## 맥락

ADR-0238은 실패의 원인을 한 방식으로 남겼다. 그 뒤 실제 API 수집에서 찾은 결함을 다시 따라가 보니, 원인과 읽을 수 없는 줄이 저장소에는 남는데 읽는 쪽에는 닿지 않는 자리가 아직 있었다. 같은 결과를 읽는 쪽이 넷(REST 응답, 명령줄 글, 명령줄 `-json`, 웹 실행 화면)이고, 쓰는 코드가 쪽마다 따로여서 한 쪽을 고치면 다른 쪽이 빠졌다.

1. **결과를 쪽마다 따로 만든다.** REST는 `httpapi/ingest_views.go`가 `end`를 조립하고, 명령줄은 `ingestout.go`가 글을 따로 찍고, 시험 실행(`trialrun.go`)은 `end`를 또 따로 만든다. 시험 실행은 원인을 `res.End.Cause`에서 읽었는데 흐름의 끝(`FlowResult.End`)에는 원인이 없고 `FlowResult.Cause`에 있어서, 시험 실행이 실패해도 원인이 늘 비어 있었다.
2. **명령줄이 원인과 줄을 보여 주지 않는다.** `ingest run`은 실패해도 고정 문구만 찍고, 읽을 수 없는 줄은 개수만 찍는다. `-json`에는 `end`가 없다. FalkorDB 복사가 실패해도 원인이 없고, `kg export falkordb`와 `falkordb check`는 FalkorDB가 답한 글을 가리지 않고 그대로 찍는다.
3. **스트림 실행이 줄 샘플을 잃는다.** 열린 스트림 실행은 조각으로 나뉘고(ADR-0228) 조각의 보고를 `mergeDatasets`가 합치는데, 데이터셋의 `samples`는 합치지 않아 마지막 조각의 것만 남거나 아예 없었다.
4. **원인에 어디서 무엇이 틀렸는지가 없다.** 접속 실패와 상태 코드 오류의 원인이 "소스에 닿지 못했다" 같은 한 줄이라서 연결이 거부됐는지, 이름이 풀리지 않았는지, 403인지 404인지, 응답이 JSON이 아닌지를 알 수 없다.
5. **없는 시크릿이 "입력이 없음"으로 삼켜진다.** 소스가 이름 붙인 시크릿이 아직 넣지 않은 것이면 저장소가 NotFound를 주고, 입력을 받는 쪽(`Intake.Run`)이 `kernel.CodeOf`가 SourceError를 벗겨 안의 NotFound까지 읽는 바람에 "이 데이터셋의 입력이 주어지지 않았다"로 보고 조용히 건너뛰었다. 실행이 실패하지 않고 빈 채로 끝났다.
6. **원인이 없는 끝이 있다.** 실행이 읽은 행을 하나도 남기지 못하고 끝나는 길(`rowsNotKept`)은 끝에 원인을 달지 않았다.
7. **명령줄은 임시 폴더를 확인하지 않는다.** 서버는 시작할 때 임시 폴더에 쓸 수 있는지 보는데(ADR-0238), 명령줄은 보지 않는다. 파생 데이터셋이 있는 소스를 읽는 동안 폴더에 쓰지 못하면 한참 읽은 뒤에야 모호한 오류로 멈춘다.
8. **웹 실행 화면이 원인과 샘플을 보여 주지 않는다.** 생성된 클라이언트에는 `end.cause`와 `samples`가 이미 있는데 `RunScreen`이 쓰지 않는다.
9. **안내가 빠졌다.** 읽을 수 없는 줄의 이유를 어디서 보는지 안내서에 없어서 `record-problems`에서 찾게 된다. 줄에는 레코드가 없어서 거기에는 없고, 보고(`report.datasets[].samples`)에 있다. 실패의 원인 글을 읽는 법도 안내서에 없다.
10. **경고가 REST 응답에 없다.** 같은 모델이라고 했는데 FalkorDB 복사 실패의 경고가 명령줄 `-json`에만 있고 실행과 시험 실행의 응답에는 없었다. 웹은 서버가 정한 샘플 선별을 한 번 더 하는 코드를 따로 두었다.
11. **PostgreSQL 소스의 오류에는 어디에 닿으려 했는지가 없다.** HTTP 소스와 달리 연결이 실패한 원인에 호스트와 포트가 없다.
12. **줄을 읽지 못한 이유가 같은 말을 두 번 하고 자리가 없다.** 깨진 JSON 줄은 `invalid_json: invalid_json`로 나오고 어디서 깨졌는지 알 수 없다.

## 결정

1. **결과는 모델 하나로 만든다.** `ingest.RunOutcome`(outcome.go)이 실행의 끝(`end`: 상태 종류, 코드, 고정 문구, 원인 `{code, text, shown}`), 데이터셋마다의 읽을 수 없는 줄(`samples`, 앞의 10개), 경고(`warnings[]`: 코드와 원인)를 가진다. `OutcomeOf`가 이것을 한 곳에서 만들고 원인 글은 거기서 한 번 `CleanCause`를 거친다. REST(`runView`, `graph_export.cause`), 명령줄 글과 `-json`, 시험 실행, 웹이 모두 이 모델에서 읽는다. 소스를 들여다볼 수 없는 호출자에게 가리는 일(`shown`)도 이 모델의 `NewOutcomeCause` 한 곳에서 한다. `httpapi`는 `core.ingest`를 가져올 수 없어서(아키텍처 규칙) `ingestsvc`가 별칭(`Outcome`, `OutcomeCause`, `NewOutcomeCause`)을 준다.
2. **세부 코드는 원인에만 싣고 고정 문구에는 싣지 않는다.** `SourceError`에 `Sub`(세부 코드), `Target`(`host:port`), `Status`(숫자), `Note`(짧은 이유)를 더하고 `CauseText`가 `메시지 (세부 코드, 대상, status N, 이유)`로 쓴다. 세부 코드는 `connect_refused`, `connect_failed`, `dns`, `tls`, `timeout`, `http_status`, `auth_rejected`, `response_format`, `too_large`, `policy_denied`, `secret_not_found`, `secret_retired`, `secret_denied`이다. 질의 문자열, 본문, 헤더 값, 시크릿의 값은 싣지 않는다. 오류의 종류(`kind`)와 끝 코드(`source_<종류>`)는 늘리지 않는다: 바깥에 약속한 코드의 수가 늘면 고치는 쪽(클라이언트, 문서, 알림)이 따라 바뀌어야 하고, 세부 코드는 조사하는 사람의 글이라 원인에 있으면 충분하다.
3. **연결 거부는 대상을 그대로 따지지 않고 `egress`가 알린다.** `egress.Error`에 `Refused`를 더해 연결이 거부됐는지를 알린다. `syscall`과 `net`을 가져오지 않는 규칙(`egress`, `httpsource`의 막는 시험)을 지키려고 오류 글에 "refused"가 있는지로 가르고, 대상의 `host:port`는 주소 글에서 직접 만든다(IPv6는 괄호).
4. **없는 시크릿은 실행을 실패시킨다.** 입력을 받는 쪽은 SourceError를 "주어지지 않음"으로 보지 않는다(`notGiven`). 시크릿이 없거나(`secret_not_found`) 그 버전이 폐기됐으면(`secret_retired`) 실행은 `failed`, 코드 `source_secret_unavailable`, 종류 `config`로 끝나고 원인이 시크릿의 이름(`secret <id>`)과 상태를 말한다. 값은 말하지 않는다. 쓸 수 없게 막힌 시크릿(`secret_denied`)은 이전처럼 `source_secret_unusable`이다. 이름에 `source_` 접두사를 붙여 `source_<종류>` 코드들과 같은 줄에 두었다.
5. **원인이 없는 끝은 없다.** 읽은 행을 남기지 못한 끝(`rowsNotKept`)과 비우기 실패 로그도 `CauseText`로 원인을 단다. 시험 실행은 `res.Cause`를 읽는다.
6. **스트림 실행은 조각의 줄 샘플을 합친다.** `mergeDatasets`가 `samples`를 합친다: 앞 조각의 항목이 먼저이고 뒤 조각이 채우되 10개를 넘기지 않으며 어느 한쪽이 가려져 있으면 가려진 것으로 한다.
7. **명령줄 글의 모양.** 끝이 실패이면 첫 줄 아래에 `  cause: <원인>` 한 줄을 찍고, 실패한 오류 메시지에도 `(cause: …)`를 붙인다. FalkorDB 복사가 실패했으면 `  warning graph_copy_failed: <원인>`를 찍는다. 읽을 수 없는 줄은 데이터셋마다 3개까지 `  unreadable <데이터셋> line=N where=… column=… code=…: <글>`로 찍고 나머지는 `  ... N more lines of <데이터셋> that could not be read (M in all; …)`로 센다. `-json`은 `end`와 `warnings`를 더해 모델 전체를 준다(`stage`, `code`, `reason`은 그대로이므로 더하기만 한다). `kg export falkordb`와 `falkordb check`가 찍는 글은 `CleanCause`를 거친다.
8. **웹 실행 화면.** `RunScreen`이 `end.cause`를 "끝 원인"으로 보여 주고(가려졌으면 권한이 없다는 안내), `RunReport`가 데이터셋마다 "읽지 못한 줄"의 앞 항목과 남은 수를 보여 준다. 문구와 배치는 `web-ui-rules`를 따른다.
9. **명령줄도 같은 임시 폴더 확인을 한다(ADR-0238 결정 10의 변경).** `checkSpoolDir`를 서버와 명령줄이 같이 쓴다. 파생 데이터셋(`derive`)이 있는 소스를 실행하기 전에 확인해, 쓸 수 없으면 읽기를 시작하기 전에 폴더 이름, 이유, `TMPDIR`을 쓸 수 있는 곳으로 두라는 안내와 함께 멈춘다. 파생 데이터셋이 없으면 임시 폴더를 쓰지 않으므로 확인하지 않는다. 파생 데이터셋인지는 소스 정의의 데이터셋이 아니라 컴파일된 계획에서 본다.
10. **안내서.** 읽을 수 없는 줄의 이유는 `record-problems`가 아니라 보고의 `samples`(`-json`의 `report.datasets[].samples`, 웹의 "읽지 못한 줄")에 있고 그 이유는 줄에 레코드가 없기 때문이라고 쓴다. 실패의 원인을 읽는 법(어느 세부 코드가 무엇인지, 무엇을 고치는지)을 안내서에 표로 둔다.

11. **경고는 실행 기록에 영구히 남는다.** 같은 `OutcomeOf`가 만든 `warnings[]`(`code`, `dataset`, `cause`)를 실행 하나(`GET /v1/sync-runs/{id}`), 실행 목록, 시험 실행(`GET /v1/trial-ingests/{id}`)의 응답이 그대로 준다. FalkorDB 복사 실패는 실행이 끝난 뒤에 알게 되므로, 복사의 결과가 나오는 자리(`falkorCopy.ended`)에서 곧바로 `AddRunWarning`으로 그 실행의 기록(`sync_run.counts`의 `outcome_warnings`)에 쓴다. 끝, 원인, 샘플과 같은 기록이므로 마이그레이션은 없고, 서버를 다시 띄워도, 오래된 실행이어도 같은 경고가 나온다. 쓰기는 자기 트랜잭션이고 임대(lease)를 잡지 않는다(실행은 이미 끝났다). 같은 `code`와 `dataset`의 경고는 새 것으로 바뀌고(복사를 다시 시도해도 둘이 되지 않는다), 원인 글은 쓰기 전에 `CleanCause`를 거친다. 기록을 쓰지 못하면 로그에 남기고 실행의 끝은 바뀌지 않는다. 경고는 복사의 결과가 나온 뒤에 쓰므로 실행이 끝난 바로 뒤 아주 짧은 동안은 성공한 실행의 `warnings`가 비어 있을 수 있다(안내서에 적었다). 서버의 메모리에 따로 두는 경고는 없다(읽는 곳은 기록 하나이다). 경고의 원인 글도 끝 원인과 같은 규칙으로 소스를 들여다볼 수 없는 호출자에게는 `shown`이 false이다. 시험 실행은 FalkorDB로 복사하지 않으므로 `warnings`가 늘 빈 목록이다.
12. **데이터셋 하나에 대한 이유가 들어갈 자리.** 경고의 `dataset`이 그 자리이다. 실행 전체의 경고는 `dataset`이 null이고, 데이터셋 하나의 경고는 그 데이터셋의 id를 담는다. 새 이유(예를 들어 어떤 값이 왜 걸러져 수집이 온전하지 않았는지)는 코드와 원인 글을 가진 경고 하나로 `OutcomeInput.Warnings`에 더하면(`ingest.DatasetWarning`) 모든 읽는 쪽이 같은 모양으로 받는다. 읽는 쪽마다 따로 만들지 않는다.
13. **웹은 서버가 정한 것을 그린다.** 웹 실행 화면은 `end.cause`와 `warnings[].cause`와 `report.datasets[].samples`의 `shown`과 `items`를 있는 그대로 그린다. 샘플을 거르거나 읽을 수 있는지를 다시 판단하는 코드는 없고(`data/runCause.ts`는 코드의 이름만 붙인다), 누가 읽을 수 있는지는 서버만 정한다.
14. **PostgreSQL 소스의 오류에도 대상(`host:port`)을 싣는다.** HTTP 소스와 같이, 연결이 실패한 원인(`connect_refused`, `connect_failed`, `dns`, `tls`, `timeout`, `auth_rejected`, `policy_denied`)에 정의의 호스트와 포트를 싣는다. 사용자, 비밀번호, DSN, 데이터베이스 이름, 연결의 매개변수는 싣지 않고 고정 문구(`reason`)에도 싣지 않는다. 원인 글은 `CleanCause`를 한 번 더 거친다. ADR-0093이 오류의 고정 문구에 호스트를 담지 않는다고 한 것은 그대로이다. 원인은 소스를 들여다볼 수 있는 호출자만 읽고, 그 호출자는 소스 정의의 호스트도 읽는다.
15. **읽을 수 없는 JSON 줄의 이유는 한 문장에 자리를 담는다.** `invalid_json`이 같은 말을 두 번 하던 것을 `invalid_json: <문장>`으로 바꾼다: 줄의 몇 번째 바이트에서 깨졌는지, 값이 끝나기 전에 줄이 끝났는지, 값이 둘 이상인지, 객체가 아닌지. 줄의 글(소스의 값)은 담지 않는다. 문장은 `Unreadable.Detail`에 있고 표(`Table`)의 JSON에는 들어가지 않는다.
16. **명령줄이 멈춘 이유와 시험 실행의 임시 폴더.** 명령줄이 "이어 갈 수 없었다"고 알리는 오류 글(`LeftStuck`)도 `CauseText`를 거쳐 비밀을 가린다. 시험 실행의 겹친 데이터셋 임시 파일도 서버의 임시 폴더를 쓴다(`diskSpools(tmpDir)`). 시작할 때 확인한 폴더와 같은 곳이다.

17. **읽는 쪽과 그 쪽이 읽는 결과.** 모두 같은 결과 모델(`ingest.RunOutcome`)에서 읽고, 경고는 모두 실행 기록에서 온다.

    | 읽는 쪽 | 어디서 읽나 | 경고 |
    |---|---|---|
    | REST 실행 하나 | `GET /v1/sync-runs/{id}`의 `end`, `report.datasets[].samples`, `warnings` | 기록의 경고. 서버를 다시 띄워도 있다 |
    | REST 실행 목록 | `GET /v1/sync-runs`의 각 실행(`fields`에 `warnings`를 줄 수 있다) | 같다 |
    | 시험 실행 결과 | `GET /v1/trial-ingests/{id}` | 시험 실행은 복사하지 않으므로 늘 `[]` |
    | REST KG 보기 | `GET /v1/kgs/{kg}`의 `graph_export.cause` | 복사의 상태 표(`kg_export_cursor.cause`)에서 읽는다. 서버를 다시 띄워도 있다 |
    | 명령줄 글 | `praxium ingest run`의 `cause:`, `warning ...:`, `unreadable ...` 줄 | 실행이 끝난 뒤 읽은 기록의 경고 |
    | 명령줄 `-json` | `end`, `warnings`, `report` | 같다 |
    | 웹 실행 화면 | `RunScreen`의 끝 원인, 읽지 못한 줄, "경고" | 응답의 `warnings`를 그대로 그린다 |

18. **KG의 `graph_export.cause`도 기록에 남긴다.** 마지막 복사가 실패한 글은 ADR-0238 결정 3에서 서버의 메모리에 두었고 서버를 다시 띄우면 널이 되어 `ok`와 `code`만 남았다. 복사는 실행 말고도(다시 적재, 요청한 복사) 일어나므로 실행의 경고에서 읽지 않고, 복사의 상태를 적는 표 `kg_export_cursor`에 열 `cause`를 더한다(마이그레이션 0035, 기본값이 빈 글인 확장 단계). `ExportState.Cause`를 복사가 상태를 쓰는 같은 자리(`falkorsink.Exporter.Sync`, 시작도 못 한 실패의 `keepFailure`)에서 함께 쓰고, 글은 `cmd/praxium`이 `ingest.CauseText`로 만들어 넘기며(`falkorsink`는 `ingest`를 가져오지 않는다) 저장할 때 `CleanCause`를 한 번 더 거친다. 성공한 시도는 빈 글을 쓴다. 읽는 곳은 `KGGraph` 하나이고 서버의 메모리 맵(`causes`)은 없앴다. 이것이 ADR-0238 결정 3의 FalkorDB 복사 항목("서버 프로세스의 메모리, 열을 더하지 않는다")과 결과의 "서버를 다시 띄우면 다음 시도까지 널"을 바꾼다. 실행의 경고(결정 11)는 그 실행이 끝난 뒤의 복사를, `graph_export.cause`는 KG의 마지막 시도를 말한다.
19. **서버가 쓸 수 없는 임시 폴더는 `config`이다.** 파생 데이터셋의 조각을 만들 폴더(`diskSpools`)에 쓸 수 없으면 실행과 시험 실행 모두 `class: config`, `code: temp_dir_unwritable`(`ingest.CodeTempDirUnwritable`)로 끝나고, 시작할 때의 확인(`checkSpoolDir`)도 같은 코드이다. 전에는 `internal`(`product`)로 끝나 제품의 결함처럼 보였다. 고정 문구는 쓸 수 있는 임시 폴더를 주고 Kubernetes에서는 `/tmp`에 `emptyDir`를 붙이라고 말하며, 원인 글은 폴더를 말한다.

## 이유

- 경고를 REST 응답에 싣지 않으면 FalkorDB 복사 실패를 명령줄 `-json`에서만 볼 수 있어 "모든 읽는 쪽이 같은 모델"이라는 것이 거짓이 된다. 응답 형태가 같으므로 새 읽는 쪽이 생겨도 같은 필드를 읽는다.
- 같은 결과를 넷이 따로 조립하는 한 하나를 고칠 때 셋이 빠진다. 시험 실행의 원인이 늘 비어 있던 결함이 그 예이다. 모델을 하나로 만들면 쪽마다 하는 일은 그대로 찍는 것뿐이다.
- 가리는 일(`shown`)과 글을 정리하는 일(`CleanCause`)을 모델에서 한 번만 하면 새 읽는 쪽이 생겨도 비밀이 나가지 않는다.
- 세부 코드를 끝 코드(`source_<종류>`)로 올리면 바깥에 약속한 코드가 늘어난다. 원인에 두면 고정 문구와 알림, 클라이언트는 그대로이면서 조사하는 사람은 거부인지 이름 풀이 실패인지 상태 코드인지 안다.
- "입력이 없음"으로 삼키는 것은 실패를 성공처럼 보이게 한다. 이 소스는 읽을 입력을 시크릿으로 받는 소스이므로 시크릿이 없으면 읽을 수 없고, 이것이 사용자가 고쳐야 할 설정이다.
- 줄 샘플은 줄에 레코드가 없어서 `record-problems`에 넣을 수 없다. 보고에 두면 실행마다 그 실행의 줄을 말한다.
- 명령줄과 서버가 같은 확인을 같은 함수로 해야 한쪽만 통과하고 다른 쪽이 늦게 멈추는 일이 없다.

## 대안과 기각 사유

- **읽는 쪽마다 모델을 따로 두고 서로 맞춘다.** 지금의 모양이고, 결함이 그래서 났다. 기각.
- **줄 샘플을 `record-problems`에 넣는다.** 그 표의 키가 레코드의 자연 키라서 줄이 맞지 않고, 실행의 것과 KG의 것이 섞인다(ADR-0238 이유). 기각.
- **세부 코드마다 `SourceError` 종류를 새로 둔다.** 닫힌 종류와 등급의 표(ADR-0129)가 커지고 바깥 코드가 늘어난다. 기각.
- **네트워크 오류의 글을 파싱해 세부 코드를 가른다.** 글은 운영체제와 라이브러리에 따라 달라서 깨지기 쉽다. 연결 거부만 `egress`가 이미 가진 오류 값으로 알리고 나머지는 이미 구분된 값(`ee.Kind` 등)을 쓴다. 기각.
- **`egress`와 `httpsource`가 `syscall`과 `net`을 가져와 거부와 주소를 정확히 가른다.** 우회 길을 막는 시험(`TestTheCodeHasNoWayAroundTheDefence` 등)이 있고, 그 규칙을 느슨하게 하지 않는다. 기각.
- **없는 시크릿을 건너뛰고 경고만 둔다.** 데이터가 빠진 채 `succeeded`로 끝나 알림도 없다. 기각.
- **명령줄은 임시 폴더를 확인하지 않고 오류가 나면 그때 알린다.** 오래 읽은 뒤에야 알게 된다. 기각.

- **복사 실패를 서버의 메모리에만 둔다(최근 몇 개 실행까지).** 서버를 다시 띄우면 사라지고 오래된 실행에서는 읽는 쪽마다 비어 보여서, 결과가 쪽마다 다르다. 기각. 실행의 `counts`에 쓰면 마이그레이션 없이 한 곳에서 읽는다.
- **복사 실패마다 새 표나 새 열(마이그레이션)을 둔다.** 끝, 원인, 샘플이 이미 같은 `counts`에 있으므로 더할 이유가 없다. 기각.
- **웹이 읽을 수 있는지를 `end.cause`의 글이 있는지로 판단한다.** 서버가 정한 `shown`을 그대로 쓰는 것과 다르지 않지만, 웹마다 한 번 더 판단하는 코드가 생긴다. 기각.
- **PostgreSQL 소스의 오류에는 호스트를 싣지 않는다.** 어느 서버에 닿지 못했는지가 가장 먼저 필요한 정보이고(HTTP 소스는 이미 싣는다), 원인을 읽을 수 있는 호출자는 소스 정의의 호스트도 읽을 수 있다. 기각.

## 결과

- REST 응답의 `end` 키(`class`, `code`, `reason`, `cause`)는 그대로이고 값만 늘었으므로 계약(OpenAPI)은 바뀌지 않는다. `-json`에는 `end`와 `warnings`가 더해진다.
- 시크릿이 없는 실행은 `source_secret_unavailable`(종류 `config`)로 실패한다. 전에는 입력이 없는 것처럼 빈 채로 끝났다.
- 원인 글이 `(세부 코드, 호스트:포트, status N, 이유)`를 가진다. 질의 문자열과 시크릿의 값은 없다.
- 시험 실행의 실패에 원인이 나온다.
- KG의 `graph_export.cause`는 서버를 다시 띄워도 남는다(마이그레이션 0035로 `kg_export_cursor.cause` 열이 더해졌다).
- 임시 폴더에 쓸 수 없는 실행과 시험 실행은 `config`, `temp_dir_unwritable`로 실패한다.
- 응답에 `warnings`가 더해졌다(실행, 실행 목록, 시험 실행). 경고는 실행 기록에 남아 서버를 다시 띄워도 읽힌다. 계약(OpenAPI)에 `SyncRunWarning`이 더해졌고 웹 클라이언트를 다시 만들었다. 계약의 필드가 더해진 것뿐이라 읽는 쪽은 그대로 쓸 수 있다.
- PostgreSQL 소스의 연결 실패 원인이 `(세부 코드, 호스트:포트)`를 가진다.
- 스트림 실행의 보고가 조각들의 읽을 수 없는 줄을 합쳐 10개까지 보인다.
- 명령줄 `ingest run`이 파생 데이터셋이 있는 소스를 읽기 전에 임시 폴더를 본다.
- 시험은 서버(REST), 명령줄(글과 `-json`), 스트림 실행, 시험 실행과 웹 화면에서 위 결함을 처음 상황 그대로 다시 만들어 본다.
