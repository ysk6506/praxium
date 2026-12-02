---
title: 게이트웨이의 액션 타입 표 (범위 밖, 본문 삭제)
kind: reference
status: archived
follows:
  - docs/design-docs/adr/0141-scope-without-e2e-process-management-and-the-mcp-gateway.md
---
# 게이트웨이의 액션 타입 표 (범위 밖)

에이전트가 실제 툴을 부르는 관문(MCP 게이트웨이)은 프락시움의 범위 밖이 되었어요. 다른 제품의 일이에요(ADR-0141). 그래서 게이트웨이가 처음 열 액션을 가린 이 표의 본문을 삭제했어요.

- 액션 타입(이름, 위험 축, 효과, 역방향)은 모델의 자료로 남아요([KG의 모델](kg-model.md)). 실행과 툴 매핑과 승인 기본값은 프락시움이 정하지 않아요.
- 앞선 결정은 ADR-0061에 그대로 있어요. 확정된 결정 기록이 이 경로를 가리키고 그 본문은 고치지 않으므로, 파일만 남겨 두었어요.
- 삭제하기 전의 본문은 git 이력에 있어요(`git show b3e0136:docs/design-docs/gateway-actions.md`).
