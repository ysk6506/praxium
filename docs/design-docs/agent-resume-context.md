---
title: 끊긴 프로세스를 이어 가기 (범위 밖, 본문 삭제)
kind: reference
status: archived
follows:
  - docs/design-docs/adr/0141-scope-without-e2e-process-management-and-the-mcp-gateway.md
---
# 끊긴 프로세스를 이어 가기 (범위 밖)

끊긴 작업을 이어 갈 맥락은 게이트웨이의 실행 기록에 의존하는 설계였고, 게이트웨이와 함께 프락시움의 범위 밖이 되었어요. 다른 제품의 일이에요(ADR-0141). 그래서 이 문서의 본문을 삭제했어요. 에이전트의 계획과 진행 기록은 에이전트의 작업 노트에 둬요.

- 앞선 결정은 ADR-0074 결정 1에 그대로 있어요. 확정된 결정 기록이 이 경로를 가리키고 그 본문은 고치지 않으므로, 파일만 남겨 두었어요.
- 삭제하기 전의 본문은 git 이력에 있어요(`git show b3e0136:docs/design-docs/agent-resume-context.md`).
- 에이전트가 KG를 읽을 때의 계약(이벤트, 참조의 약속, 토큰)은 [상시 가동 에이전트와 프락시움](agent-integration.md)에 있어요.
