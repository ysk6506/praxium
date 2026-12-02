---
title: 게이트웨이 설계 (범위 밖, 본문 삭제)
kind: reference
status: archived
follows:
  - docs/design-docs/adr/0141-scope-without-e2e-process-management-and-the-mcp-gateway.md
---
# 게이트웨이 설계 (범위 밖)

에이전트가 실제 툴을 부르는 관문(MCP 게이트웨이)은 프락시움의 범위 밖이 되었어요. 다른 제품의 일이에요(ADR-0141). 그래서 이 문서의 본문을 삭제했어요.

- 앞선 결정은 ADR-0061에 그대로 있어요. 확정된 결정 기록과 참고 자료가 이 경로를 가리키고 그 본문은 고치지 않으므로, 파일만 남겨 두었어요.
- 삭제하기 전의 본문은 git 이력에 있어요(`git show b3e0136:docs/design-docs/gateway.md`).
- 프락시움이 다른 시스템에 KG를 내주는 계약은 [상시 가동 에이전트와 프락시움](agent-integration.md)과 [보장 범위 안내서](../guides/what-praxium-guarantees.md)에 있어요.
