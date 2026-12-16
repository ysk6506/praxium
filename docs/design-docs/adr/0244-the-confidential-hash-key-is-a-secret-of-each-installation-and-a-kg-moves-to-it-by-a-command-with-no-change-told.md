---
title: ADR-0244 기밀 값의 해시 키는 설치마다 하나인 비밀이고, KG는 명령으로 그 키로 옮기며 변경은 알리지 않는다
kind: decision
status: active
enforced_by:
  - backend/internal/secrets/hashkey_test.go
  - backend/internal/graph/hashkey_test.go
  - backend/internal/pgingest/hashkey_test.go
  - backend/cmd/praxium/hashkey_test.go
  - backend/cmd/praxium/ingestrekey_test.go
  - backend/internal/pgingest/rst_links_test.go
  - backend/internal/pgstore/numbers_test.go
  - backend/internal/httpapi/serverinfo_hashkey_test.go
touches_protected:
  - docs/design-docs/adr/0134-service-of-the-runs-start-read-cancel-take-over-and-shutdown.md
updates_docs:
  - docs/design-docs/ingestion-service.md
  - docs/design-docs/kg-storage.md
  - docs/product-specs/requirements-access.md
  - docs/product-specs/requirements-ingestion.md
  - docs/design-docs/ingestion-at-scale-identity.md
  - docs/guides/definitions-and-upgrades.md
amends:
  - adr: "0134"
    what: 결정 10 뒤의 알려진 한계 가운데 "KG 내용 해시의 키는 고정 키다"가 바뀜(새 KG는 설치의 키를 쓴다)
decision_hash: b4fa1daf32e9805e
---
# ADR-0244 기밀 값의 해시 키는 설치마다 하나인 비밀이고, KG는 명령으로 그 키로 옮기며 변경은 알리지 않는다

## 맥락

KG의 내용 해시에서 `confidential` 값은 값 그대로가 아니라 키를 쓴 해시(`HMAC-SHA-256`)로 들어간다(kg-storage 7.3). 지금까지 수집은 모든 설치가 같은 고정 문자열(`praxium-ingest`)을 키로 썼다. 이 키는 프로그램을 가진 사람이면 누구나 안다. 그래서 해시만 손에 넣은 사람이 값을 짐작해 보고 해시가 같은지 대조할 수 있다. 키를 쓰는 이유가 없어진 상태였다(TD-0019).

해시 키를 바꾸면 기밀 값이 든 모든 행의 해시가 바뀐다. 그대로 바꾸면 올리고 나서 처음 하는 실행이 그 행을 모두 "바뀐 것"으로 보고, 변경 목록과 알림이 거짓으로 쏟아지고 전체를 다시 계산하게 된다. 옮기는 길과 옛것과 새것을 가르는 표시가 먼저 있어야 한다.

## 결정

1. **설치마다 비밀 키 파일 하나를 둔다.** 이름은 `<설치 토큰>.hash.key`이고 기본 위치는 사용자 설정 폴더 아래 `praxium/keys/`다. 설치 토큰은 데이터베이스에 이미 있는 값이라, 데이터베이스를 다른 서버로 복원해도 같은 이름의 파일을 찾고, 한 컴퓨터의 두 설치는 서로 다른 키를 가진다. `-hash-key-file`로 위치를 정한다. 파일은 시크릿의 마스터 키 파일과 같은 방식(소유자만 읽기, 한 번만 만들기, 형식 이름과 키 id가 든 한 줄)으로 만들고 `secrets.MasterKey` 형식을 용도(`ingest_hash`)만 달리해 쓴다. 해시 키는 마스터 키나 웹훅 키로 읽히지 않고, 그 반대도 그렇다.
2. **KG마다 키를 갈라 쓴다.** 값의 해시는 `HMAC(HMAC(설치 키, "praxium.content-hash-key.v2/" + KG id), 정규 바이트)`다. 다른 KG의 해시를 서로 맞춰 볼 수 없다.
3. **키 판(세대)을 KG마다 기록한다.** 1판은 공개된 고정 키, 2판은 설치의 키다. 표 `kg_hash_key(kg_id, gen, from_seq, moved_at)`(마이그레이션 0031)에 두고, 행이 없으면 1판이다. 해시 알고리즘 판(`HashRuleVersion`)은 그대로이고, 키 판은 따로 센다.
4. **올려도 아무것도 바뀌지 않는다.** 이미 행이 있는 KG는 기록이 없으니 1판으로 남아 해시가 전과 같고, 실행은 거짓 변경도 전체 다시 계산도 만들지 않는다. 적용한 변경이 하나도 없는 KG(새 KG)는 첫 실행에서 2판이 되고 그때 키 파일을 만든다. 이미 2판인 KG의 키 파일이 없으면 새로 만들지 않고 파일 위치와 `-hash-key-file`을 알리는 오류로 멈춘다(새 키는 모든 기밀 값의 해시를 바꾸기 때문이다). 1판으로 남은 KG는 프로세스마다 한 번 `praxium ingest rekey`를 하라는 경고를 남긴다.
5. **`praxium ingest rekey`가 KG를 2판으로 옮긴다.** 소유권(lease)을 얻고, 다른 실행이 열려 있으면 거절하고, 2판 기록을 먼저 쓰고(이때부터 시작하는 실행은 새 키로 해시한다), 기밀 값이 든 행만 같은 속성에 새 해시로 다시 쓴다. 옛 행은 이력으로 가고, 변경 목록(`ChangeEntry`)과 가벼운 쓰기는 쓰지 않아서 값이 바뀐 것으로 보이지 않고 변경을 따르는 프로그램에도 알리지 않는다. 일은 묶음(`sync`, 사건 `source_change`, 참조 `rekey`)으로 청크마다 변경 번호를 하나 쓰고 마지막에 버전을 봉인한다. 두 번 해도 같고(이미 옮긴 행은 둔다), 중간에 끊겨도 다시 하면 이어서 한다. 행의 해시가 옛 키의 것도 새 키의 것도 아니면 그 행에서 `hash_mismatch`로 멈추고 더 옮기지 않는다.
6. **키 값은 어디에도 나오지 않는다.** 키 형식은 출력, 로그, JSON, 오류에서 가려진다(마스터 키와 같다). 파일을 읽지 못하거나 형식이 틀린 오류는 파일 경로와 해결 방법만 말한다.
7. **서비스(서버)와 명령줄이 같은 길을 쓴다.** 수집 서비스는 KG마다 키 제공자를 얻는 함수(`Config.KeysFor`)를 받고, 명령줄(`ingest run`)과 서버(`api serve`)가 같은 구현을 낀다. 개발용 적재와 적합성 시험이 쓰는 시험 키는 그대로 둔다.
8. **1판으로 남은 KG를 운영자가 모르고 지나가지 않게 한다.** 서버는 시작할 때 적용한 변경이 있고 아직 1판인 KG가 있으면 경고를 한 줄 남긴다(KG 이름들과 "실행을 멈추고 `praxium ingest rekey -kg <이름>`"). `GET /v1/server-info`는 `ingest_hash_key.legacy_kgs`에 그 KG의 id와 이름을 준다(옮겼거나 변경이 없는 KG는 빠지고, 키 값은 없다). 업그레이드 안내(`docs/guides/definitions-and-upgrades.md` 4.2)에 옮기는 순서(실행을 멈춘다, `rekey`, 키 파일 백업, 실행을 켠다)를 적는다.
9. **복원 뒤 레코드가 없는 객체도 전체 모드가 닫는다(TD-0020).** 확장 단계에 규칙 `orphans`를 더한다. 모든 것을 계산하는 실행에서만, 객체 타입마다 한 번씩 읽어서, (가) `source_refs`가 모두 실행의 한 소스의 것이고, (나) KG와 실행에 그 객체를 가리키는 레코드 참조가 하나도 없고, (다) 그 소스의 열린 레코드 가운데 `source_refs`가 가리키는 것이 없고, (라) 퇴역 표시(`object_retire`)가 있고, 식별에서 풀리지 않은 짝이 없는 객체를 퇴역 후보로 `calc_object`에 더한다. 그 뒤는 다른 후보와 같다(링크는 함께 닫히고, 차이 단계가 퇴역 행을 쓴다). 다른 소스나 여러 소스의 객체, `source_refs`가 없는(수집 아닌 길로 넣은) 객체, 아직 읽는 레코드가 있는 객체, 바뀐 것만 읽는 실행은 그대로다. (다)는 참조를 잃었어도 레코드가 남은 객체를 지우지 않으려는 안전장치다. 링크는 같은 원리로 차이 단계의 `orphans` 단위가 닫는다(REQ-1610~1611).

## 이유

- 키를 설치마다 하나만 두면 관리할 파일이 하나다. KG마다 파일을 두면 KG를 만들 때마다 백업 대상이 늘고 데이터베이스만 복원한 설치에서 키가 사라진다. 갈라 쓰는 일은 계산으로 한다.
- 키를 데이터베이스 안에 두면 해시와 키가 같은 곳에 있어 값을 지키지 못한다. 마스터 키처럼 데이터베이스 밖의 파일이어야 한다.
- 판 기록을 행이 없으면 1판으로 읽게 하면 올리는 순간 쓸 것이 없다. 마이그레이션이 데이터를 건드리지 않아 올리다 멈출 일이 없고, 옮기는 시점은 사람이 정한다.
- 옮길 때 변경을 알리지 않는 것은 사실이 맞기 때문이다. 값은 바뀌지 않았고 해시를 만드는 키만 바뀌었다.

## 대안과 기각 사유

- **올리면서 모두 새 키로 다시 계산한다.** 실행이 길어지고 그 사이 거짓 변경이 나온다. 기각.
- **KG마다 키 파일을 둔다(ADR-0058이 파일 저장소에 정한 방식).** PostgreSQL 저장소에서는 KG가 많아 파일이 늘고, 데이터베이스를 복원할 때 짝을 맞추기 어렵다. 이 결정은 PostgreSQL 저장소에 대한 것이고 파일 저장소는 건드리지 않는다.
- **해시 키를 마스터 키로 래핑해 `kg_hash_key`에 둔다(kg-storage의 옛 계획).** 마스터 키가 없는 기계로 옮기면 KG를 쓸 수 없고, 키 하나를 지키는 일이 시크릿 저장소에 묶인다. 기각.
- **판 기록 없이 첫 실행에서 키를 맞춰 보고 정한다.** 행마다 두 키로 해시해 보는 일이라 실행마다 비용이 들고, 파일이 없을 때 판단이 흐려진다. 기각.

## 알려진 한계

- **복원이 옮기는 경계를 넘는 경우는 다루지 않는다.** `Restore`는 받은 키 제공자로 해시를 다시 계산하므로, 옮기기 전의 백업을 옮긴 뒤의 KG에 쓰면 해시가 맞지 않아 멈춘다. 이 경우는 옛 키로 복원한 뒤 다시 `rekey`를 한다.
- **옮기는 동안 실행을 멈춰야 한다.** 명령은 열린 실행이 있으면 거절하지만, 명령이 도는 동안 다른 곳에서 시작하는 실행은 소유권으로만 막는다.
- **원본 레코드의 요약(`ingest/rawrec.go`)은 키 없는 SHA-256이다.** 레코드 필드의 요약이라 이 결정의 범위 밖이고, 같은 문제를 가진다. 남은 일로 둔다.
- **키 파일을 잃으면 2판 KG를 읽어 들일 수 없다.** 기밀 값이 든 모든 행의 해시가 바뀌므로 백업을 안내한다(`rekey` 끝에 알림).
- **1판 KG는 옮길 때까지 공개된 키를 쓴다.** 올린 직후의 위험이 줄어든 것이 아니라, 옮기는 명령이 생긴 것이다.

## 결과

- 시험: 키 파일의 형식 구분과 가림(`secrets/hashkey_test.go`), 다시 쓰기가 기밀 값이 든 행만 옮기고 변경을 알리지 않는 것과 어느 키의 해시도 아닌 행에서 멈추는 것(`graph/hashkey_test.go`), 판 기록(진짜 PostgreSQL, `pgingest/hashkey_test.go`), 새 KG가 설치 키를 받고 올린 KG가 해시를 바꾸지 않고 키 파일이 없으면 만들지 않는 것(`cmd/praxium/hashkey_test.go`), 올린 KG를 `rekey`로 옮긴 뒤의 실행이 변경이 없는 것(`ingestrekey_test.go`).
- 요구사항 REQ-1600~1605, 객체와 링크를 닫는 규칙 REQ-1610~1612.
