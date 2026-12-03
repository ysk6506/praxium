---
title: ADR-0140 수집 실행 화면 하나 — 소스 목록, 실행 시작, 실행 상태를 보는 닫힌 베타용 임시 화면
kind: decision
status: active
enforced_by:
  - ARCH010
  - TRACE001
  - apps/web/src/data/runs.test.ts
  - apps/web/src/data/runsHooks.test.tsx
  - apps/web/src/data/runReport.test.ts
  - apps/web/src/ui/runparts.test.tsx
  - apps/web/src/runs-screen.test.tsx
touches_protected:
  - docs/product-specs/requirements-web-cli-release.md
  - harness/config/test-lock.json
updates_docs:
  - docs/design-docs/temporary-console.md
  - docs/guides/operate-the-server.md
  - docs/product-specs/requirements-web-cli-release.md
decision_hash: c42d828a5d5b2ad9
amended_by:
  - adr: "0161"
    what: 결정 6의 안전장치가 멈춘 이유(REST가 주지 않아 화면이 보이지 않는다는 부분)
---
# ADR-0140 수집 실행 화면 하나

## 맥락

ADR-0135가 수집 실행의 REST 경로(소스 목록, 실행의 시작·읽기·목록·취소)를 열었다. 닫힌 베타에서 제품 책임자가 터미널 없이 실행을 시작하고 상태를 보려면 화면이 필요하다. 화면의 코드는 `apps/web`에 있고 공개된 `/v1`만 쓴다(ADR-0069). 지금의 화면은 모두 읽기이고 모양은 임시다(ADR-0035). 제품 책임자는 프런트엔드를 잘 모르므로 문구는 쉬운 표준 한국어로 쓰고 다음에 할 일을 말해야 한다.

## 결정

1. 화면은 하나다. 메뉴에 "수집 실행"을 두고 주소는 `#/runs`(소스 표, 시작 폼, 실행 목록)와 `#/runs/<번호>`(실행 하나)다. 정의와 시크릿의 편집 화면은 이 결정에 없다.
2. 시작 폼과 취소 단추는 `operator` 역할에게만 보인다. 시작은 `GET /v1/tokens/current`의 역할로, 취소는 실행의 `meta.allowed_actions`로 정한다(서버의 판단을 그대로 따른다). 시작과 취소는 시도마다 새 `Idempotency-Key`를 쓰고, 실패한 같은 시도의 재시도는 같은 키를 쓴다(`useMutation`, ADR-0072).
3. 끝나지 않은 실행(소스 표의 마지막 실행, 실행 목록, 실행 하나)은 3초마다 다시 읽고, 숨은 탭에서는 쉬며, 끝난 단계(`succeeded`, `failed`, `canceled`, `discarded`)와 읽기 실패에서 멈춘다(`useAsync`의 `poll`). 단계가 바뀌면 화면 낭독기에 한 문장으로 알린다.
4. 취소의 202는 "취소를 요청했다"로만 말한다. 실행이 안전한 지점에서 멈추기 전까지 단계는 서버가 준 그대로 보인다.
5. 문제 코드는 `errors.ts`에서 쉬운 한국어와 다음에 할 일로 바꾼다: `conflict.ingest_run_open`(그 실행으로 가는 링크), `invalid_input.accept_invalid`(`params.allowed`), `server.ingest_disabled`, `server.ingest_service_closed`, `conflict.ingest_config_error`(`params.code`와 `trace_id`), 403(필요한 역할). `conflict.state_not_allowed`는 자원이 `sync-run`일 때만 "이미 끝난 실행입니다"로 말하고, 다른 자원은 묶음 문구를 그대로 쓴다(이미 잠긴 테스트가 그 모양을 지킨다).
6. 새 소스(마지막 실행이 없는 소스)의 첫 실행에는 `first_apply`가 필요하다는 안내를 보인다. 안전장치가 멈춘 이유(`counts.guard`)는 REST가 주지 않아 보여 주지 않고, 확인과 버리기는 경로가 없어서 화면에도 없다.
7. 모양은 임시다. 색과 간격은 토큰과 `src/ui` 부품에만 있다. 새 부품은 `Checkbox`의 설명, `SelectField`(라벨이 늘 보이는 기본 선택 상자), `Notice`(안내와 주의를 글자로 말하는 고정 문구)이고 새 색 쌍이나 새 npm 패키지는 없다.
8. 어댑터가 `file`인 소스는 서버가 읽지 않으므로(REQ-710, `ingest_source_not_on_server`) 시작 폼의 목록에서 고를 수 없다(꺼진 소스도 같다). 목록 아래에 "파일 소스는 명령줄의 `praxium ingest run`으로 수집합니다"를 한 번 보이고, 서버가 그래도 이 코드로 거절하면(`conflict.ingest_config_error`의 `params.code`) 같은 안내를 오류 문구로 말한다.
9. 실행 하나의 종류(`kind`), 시작 방식(`trigger`), 적용 방식(`apply_mode`), 끝 분류(`end.class`)는 서버의 값 대신 쉬운 한국어 이름(전체 읽기, 직접 시작, 자동 적용, 일시적 문제 등)을 보인다. 이름이 없는 값은 서버가 준 그대로 보여 새 값이 숨지 않게 한다. 끝 코드는 지원 문의에 쓰므로 코드 그대로 둔다.
10. 화면의 문구는 기존 화면과 같은 합니다체로 쓴다(권유는 "하십시오").
11. 테스트: 순수 논리는 `src/data`와 `src/ui`의 테스트(`[REQ-736]`, 잠금 대상)가, 화면의 동작은 `apps/web/src/runs-screen.test.tsx`가 맡는다. `src/screens` 안의 테스트는 `react-dom`과 `test-support`를 가져올 수 없어서(`ARCH020`, `ARCH010`) 기존 `*-screen.test.tsx`와 같은 자리에 둔다.

## 이유

- 서버가 이미 역할과 상태로 허용 여부를 판단하므로 화면은 그 답(`allowed_actions`)을 따르고 따로 규칙을 만들지 않는다. 시작은 실행이 없어서 허용 여부를 줄 자리가 없으므로 토큰의 역할을 쓴다.
- 실행은 몇 분 걸리므로 읽기를 되풀이해야 하고, 끝나면 멈춰야 서버를 괴롭히지 않는다. 숨은 탭을 쉬는 것은 기존 `useAsync`의 규칙이다.
- 202를 "취소됨"으로 말하면 아직 도는 실행을 멈춘 것으로 오해한다.
- 문구를 문제 코드별로 `errors.ts`에 두면 다른 화면이 같은 코드를 만나도 같은 말을 한다.

## 대안과 기각 사유

- 화면 둘(소스, 실행)로 나누기: 소스 표의 "마지막 실행"이 실행으로 가는 길이고 시작 폼이 소스를 고르므로 한 화면이 짧고 이해하기 쉽다. 기각.
- 서버가 보내는 이벤트(SSE, 웹소켓)로 읽기: 계약에 없고 새 경로가 필요하다. 3초 읽기로 충분하다. 기각.
- 시작 권한을 시도해 보고 403으로 알기: 폼을 보여 놓고 거절하는 것은 불친절하다. 역할로 먼저 가린다.
- 실행 취소의 확인 창 생략: 되돌릴 수 없는 일이므로 기존 `ConfirmDialog`로 묻는다.

## 결과

- 문구의 말투는 기존 화면과 하나로 같다(합니다체). 값의 이름 표는 계약이 값을 늘리면 함께 늘려야 하고, 모르는 값은 그대로 보이므로 늘리기 전에도 화면은 깨지지 않는다.
- 시작 폼의 KG는 글자 입력이고 처음 값은 `main`이다(첫 시작 전에는 KG 목록에 없을 수 있다).
- 꺼진 소스와 파일 소스는 화면이 시작하지 않는다(서버의 판단을 기다리지 않고 미리 안내한다).
- 안전장치가 멈춘 이유는 REST가 주게 되면 화면에 더한다.
