package httpapi

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// DefinitionsAuditor keeps what the definitions service tells (ADR-0247) in the audit record: a line for every set that was made (who, which set, how it
// came to be, which items of which kind and what changed in them) and a line for every export. It writes names, ids and numbers and no value; the record
// cuts a secret out of the detail as well. A line that cannot be written is logged: the change is made already and stays.
type DefinitionsAuditor struct {
	Log    access.AuditLog
	Logger *slog.Logger
}

var _ definitions.Auditor = DefinitionsAuditor{}

// auditWriteTime bounds the write of one line, which does not wait for the call that caused it.
const auditWriteTime = 5 * time.Second

// Changed implements definitions.Auditor.
func (a DefinitionsAuditor) Changed(ctx context.Context, r definitions.ChangeRecord) {
	items := make([]any, 0, len(r.Items))
	for _, it := range r.Items {
		m := map[string]any{"id": it.ItemID, "kind": it.Kind, "name": it.Name, "op": it.Op}
		if it.Revision > 0 {
			m["revision"] = it.Revision
		}
		if len(it.Keys) > 0 {
			m["changed_keys"] = it.Keys
		}
		items = append(items, m)
	}
	detail := map[string]any{"set_no": r.SetNo, "parent_set_no": r.ParentSetNo, "origin": string(r.Origin), "items": items, "omitted_items": r.Omitted}
	if r.ProposalID != "" {
		detail["proposal_id"] = r.ProposalID
	}
	a.append(ctx, access.AuditEntry{At: r.At, Action: access.ActionDefinitionChanged, TargetKind: "definition_set", TargetID: strconv.FormatInt(r.SetNo, 10), Detail: detail}, r.Actor)
}

// Exported implements definitions.Auditor.
func (a DefinitionsAuditor) Exported(ctx context.Context, r definitions.ExportRecord) {
	items := make([]any, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, map[string]any{"id": it.ItemID, "kind": it.Kind, "name": it.Name, "revision": it.Revision})
	}
	detail := map[string]any{"set_no": r.SetNo, "items": items, "omitted_items": r.Omitted}
	a.append(ctx, access.AuditEntry{At: r.At, Action: access.ActionDefinitionExported, TargetKind: "definition_set", TargetID: strconv.FormatInt(r.SetNo, 10), Detail: detail}, r.Actor)
}

func (a DefinitionsAuditor) append(ctx context.Context, e access.AuditEntry, actor definitions.Actor) {
	if a.Log == nil {
		return
	}
	e.Actor, e.ActorKind, e.Outcome = actor.ID, string(access.SubjectPerson), access.OutcomeOK
	if actor.Kind == definitions.ActorAgent {
		e.ActorKind = string(access.SubjectSystemAccount)
		e.Detail["agent"] = true
	}
	if actor.OnBehalfOf != "" {
		e.Detail["on_behalf_of"] = actor.OnBehalfOf
	}
	if actor.RunID != "" {
		e.Detail["agent_run_id"] = actor.RunID
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTime)
	defer cancel()
	if err := a.Log.Append(ctx, e); err != nil && a.Logger != nil {
		a.Logger.Error("the audit record could not be written", slog.String("event", e.Action), slog.String("error", err.Error()))
	}
}

// LogDefinitionsAuditor is the auditor of a process that has no audit record, a command on a data folder: a line of the log with audit set to true,
// as the other commands write theirs. The sets themselves, with who made them, when and the message, stay in the history of the definitions.
type LogDefinitionsAuditor struct{ Logger *slog.Logger }

var _ definitions.Auditor = LogDefinitionsAuditor{}

// Changed implements definitions.Auditor.
func (l LogDefinitionsAuditor) Changed(_ context.Context, r definitions.ChangeRecord) {
	if l.Logger == nil {
		return
	}
	kinds := map[string]int{}
	for _, it := range r.Items {
		kinds[it.Kind]++
	}
	l.Logger.Info("audit", "audit", true, "event", access.ActionDefinitionChanged, "actor", r.Actor.ID, "set_no", r.SetNo, "origin", string(r.Origin),
		"proposal_id", r.ProposalID, "items", len(r.Items)+r.Omitted, "kinds", kinds)
}

// Exported implements definitions.Auditor.
func (l LogDefinitionsAuditor) Exported(_ context.Context, r definitions.ExportRecord) {
	if l.Logger == nil {
		return
	}
	l.Logger.Info("audit", "audit", true, "event", access.ActionDefinitionExported, "actor", r.Actor.ID, "set_no", r.SetNo, "items", len(r.Items)+r.Omitted)
}
