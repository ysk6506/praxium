package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// targetKeys are the attributes of a log line that name what the call was about: the first of them found becomes the target of the line in the
// audit record, the rest are its detail.
var targetKeys = []string{"proposal_id", "secret_id", "query_id", "source_id", "store_id", "branch_id", "run_id", "grant_id", "switch_id", "alert_id"}

// record keeps what a call did in the audit record (ADR-0194), beside the log line. The attributes are the same ones: ids and counts, never a value
// (the record cuts a secret out of them as well). A failure to write is logged and does not undo the change that was made: the places that must
// not go on without a record (the opening of a secret) write it before they act.
func (c *call) record(action, outcome string, attrs []any) {
	if c.s.audits == nil {
		return
	}
	e := access.AuditEntry{At: c.s.clock.Now(), Actor: c.subject.ID, ActorKind: string(c.subject.Kind), Action: action, Outcome: outcome, TraceID: c.trace, Detail: map[string]any{}}
	for i := 0; i+1 < len(attrs); i += 2 {
		key, _ := attrs[i].(string)
		text, isText := attrs[i+1].(string)
		switch {
		case key == "kg" && isText:
			e.KG = text
		case e.TargetID == "" && isText && text != "" && contains(targetKeys, key):
			e.TargetKind, e.TargetID = strings.TrimSuffix(key, "_id"), text
		default:
			e.Detail[key] = attrs[i+1]
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.r.Context()), 5*time.Second)
	defer cancel()
	if err := c.s.audits.Append(ctx, e); err != nil {
		c.s.log.Error("the audit record could not be written", "event", action, "error", err.Error(), "trace_id", c.trace)
	}
}
