package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The views of the runs and the sources (ADR-0135). Each is made of the fields the contract names and nothing else, so a field the service
// adds later reaches no answer until the contract names it. None can hold the server that drives a run, a lease, a value of a source or
// how a source is reached: the service gives none of them to a reader.

// textOrNil is a text, or null when it is empty.
func textOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// runView is a run as the contract says it. The end is null while the run is not over; the report is the runner's, as it is.
func runView(r ingestsvc.Run) map[string]any {
	accept := r.Accept
	if accept == nil {
		accept = []string{}
	}
	var end any
	if ingestsvc.StageOver(r.Stage) {
		end = map[string]any{"class": textOrNil(r.End.Class), "code": textOrNil(r.End.Code), "reason": textOrNil(r.End.Reason)}
	}
	return map[string]any{
		"id": r.ID, "kg": r.KG, "source_id": r.Source, "kind": r.Kind, "trigger": r.Trigger, "apply_mode": r.ApplyMode, "stage": r.Stage,
		"started_at": timeText(r.StartedAt), "updated_at": timeText(r.UpdatedAt), "ended_at": timeText(r.EndedAt), "end": end,
		"accept": accept, "cancel_asked_at": timeText(r.CancelAskedAt), "report": r.Report,
	}
}

// sourceView is a source as the contract says it: what its definition says of it and the run it had last.
func sourceView(s ingestsvc.SourceInfo) map[string]any {
	datasets := make([]map[string]any, 0, len(s.Datasets))
	for _, d := range s.Datasets {
		datasets = append(datasets, map[string]any{"id": d.ID, "name": d.Name, "kind": d.Kind, "receive_mode": d.ReceiveMode})
	}
	var last any
	if r := s.LastRun; r != nil {
		last = map[string]any{"id": r.ID, "kg": r.KG, "stage": r.Stage, "started_at": timeText(r.StartedAt), "ended_at": timeText(r.EndedAt)}
	}
	return map[string]any{"id": s.ID, "name": s.Name, "adapter": s.Adapter, "collector": s.Collector, "disabled": s.Disabled, "datasets": datasets, "last_run": last}
}
