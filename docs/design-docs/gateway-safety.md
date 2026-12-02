---
title: 게이트웨이의 안전 (범위 밖, 본문 삭제)
kind: reference
status: archived
follows:
  - docs/design-docs/adr/0141-scope-without-e2e-process-management-and-the-mcp-gateway.md
---
# 게이트웨이의 안전 (범위 밖)

에이전트가 실제 툴을 부르는 관문(MCP 게이트웨이)은 프락시움의 범위 밖이 되었어요. 다른 제품의 일이에요(ADR-0141). 그래서 이 문서의 본문을 삭제했어요.

- 앞선 결정은 ADR-0061과 ADR-0074에 그대로 있어요. 확정된 결정 기록이 이 경로를 가리키고 그 본문은 고치지 않으므로, 파일만 남겨 두었어요.
- 삭제하기 전의 본문은 git 이력에 있어요(`git show b3e0136:docs/design-docs/gateway-safety.md`).
- 프락시움이 보장하는 것과 보장하지 않는 것은 [보장 범위 안내서](../guides/what-praxium-guarantees.md)에 있어요.
