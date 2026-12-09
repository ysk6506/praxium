package httpapi

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// readRecord keeps a read of the KG over REST in the audit record (ADR-0201), the line that mcp_read is for the MCP interface: who read which KG, with
// which route, which object types and which attributes of them, how many results. The consumer history is made of these lines. It holds names of the
// model and counts, never a value of a filter or an attribute. A read that was refused wrote nothing was read, so it writes no line (the refusals are in
// the log). A failure to write is logged and does not undo the answer.
func (c *call) readRecord(route string, reads []access.TypeRead, count int) {
	if c.s.audits == nil {
		return
	}
	detail := map[string]any{"result_count": count, "path": c.r.URL.Path}
	if r := access.ReadsDetail(reads); r != nil {
		detail[access.ReadsKey] = r
	}
	e := access.AuditEntry{At: c.s.clock.Now(), Actor: c.subject.ID, ActorKind: string(c.subject.Kind), Action: access.ActionRESTRead, TargetKind: "route",
		TargetID: route, KG: c.r.PathValue("kg"), Outcome: access.OutcomeOK, TraceID: c.trace, Detail: detail}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.r.Context()), 5*time.Second)
	defer cancel()
	if err := c.s.audits.Append(ctx, e); err != nil {
		c.s.log.Error("the read record of a call could not be written to the audit record", "error", err.Error(), "trace_id", c.trace)
	}
}
