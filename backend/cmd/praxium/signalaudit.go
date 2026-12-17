package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The lines of the audit record of the signals of the receiving webhooks (ADR-0256 decision 3): the run a signal started (webhook_signal_run) and the cause that refused it
// (webhook_signal_refused, written when the cause is a new one for the source, so a source that is held does not write a line each second). The system is the actor: no
// person made the run. The lines name the webhook and the id of the message the signal came with, and never a value of the call.
const (
	actionSignalRun     = "webhook_signal_run"
	actionSignalRefused = "webhook_signal_refused"
)

// signalAudit gives the function the service tells its signals to: it writes a line to the audit record (when the server has one) and to the log.
func signalAudit(audit access.AuditLog, clock kernel.Clock, log *slog.Logger) func(ingestsvc.SignalNote) {
	return func(n ingestsvc.SignalNote) {
		e := access.AuditEntry{At: clock.Now(), Actor: auditSystem.ID, Action: actionSignalRun, TargetKind: "source", TargetID: n.Source, KG: n.KG, Outcome: access.OutcomeOK,
			Detail: map[string]any{"trigger_ref": n.Ref}}
		if n.Refused != nil {
			e.Action, e.Outcome = actionSignalRefused, access.OutcomeRefused
			e.Detail["code"], e.Detail["reason"] = n.Refused.Code, n.Refused.Reason
		} else {
			e.Detail["run_id"] = kernel.RunRef(n.Run)
		}
		log.Info("audit", "audit", true, "event", e.Action, "actor", e.Actor, "source_id", n.Source, "trigger_ref", n.Ref)
		if audit == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := audit.Append(ctx, e); err != nil {
			log.Error("the audit record could not be written", "event", e.Action, "error", err.Error())
		}
	}
}
