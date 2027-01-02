package httpapi

import (
	"encoding/json"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The views of the runs and the sources (ADR-0135). Each is made of the fields the contract names and nothing else, so a field the service
// adds later reaches no answer until the contract names it. None can hold the server that drives a run, a lease, a value of a source or
// how a source is reached: the service gives none of them to a reader.

// textOrNil is a text, or null when it is empty.
// runRefOf is the id of a run as the API says it, or nil for the number 0, which is no run (an envelope that was kept before any run took it has none).
func runRefOf(no int64) any {
	if no == 0 {
		return nil
	}
	return kernel.RunRef(no)
}

func textOrNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// runView is a run as the contract says it. The end is null while the run is not over; the report is the runner's, as it is; guard is the
// reasons of the safeguards, whether they stopped the run or let it go on (empty before they judged it, ADR-0154).
func runView(r ingestsvc.Run) map[string]any {
	accept := r.Accept
	if accept == nil {
		accept = []string{}
	}
	guard := GuardViews(r.Report, r.Guard)
	o := r.Outcome() // the end and the warnings are made once, for every reader of a run (ADR-0250)
	var end any
	if o.End != nil {
		end = o.End
	}
	return map[string]any{
		"id": kernel.RunRef(r.ID), "kg": r.KG, "source_id": r.Source, "kind": r.Kind, "trigger": r.Trigger, "trigger_ref": textOrNil(r.TriggerRef), "apply_mode": applyModeView(r.ApplyMode), "apply_mode_reason": applyReasonView(r.ApplyReason), "stage": r.Stage,
		"started_at": timeText(r.StartedAt), "updated_at": timeText(r.UpdatedAt), "ended_at": timeText(r.EndedAt), "end": end,
		"accept": accept, "cancel_asked_at": timeText(r.CancelAskedAt), "report": reportView(r.Report), "guard": guard, "warnings": o.Warnings, "waiting_for": o.Waiting, "times": timesView(r.Times),
		"review": map[string]any{"round": r.Review.Round, "changed": r.Review.Changed}, "upgrade": r.Upgrade,
	}
}

// reportView is the report of a run as the API says it: as the runner made it, with the run in it named by its id (R-000007) like everywhere else; a report that
// is no run's (a trial's) has null there.
func reportView(rep ingestsvc.Report) any {
	raw, err := json.Marshal(rep)
	if err != nil {
		return rep
	}
	var view map[string]any
	if json.Unmarshal(raw, &view) != nil {
		return rep
	}
	if n, ok := view["run"].(float64); ok {
		view["run"] = runRefOf(int64(n))
	}
	return view
}

// GuardViews are the reasons of the safeguards of a run with the report it has, as the contract says them (a trial ingest shows them as a run does).
func GuardViews(report ingestsvc.Report, reasons []ingestsvc.GuardReason) []map[string]any {
	guard := make([]map[string]any, 0, len(reasons))
	for _, g := range reasons {
		leftOut, seenOnly := ingestsvc.DatasetsByCoverage(report.Datasets)
		guard = append(guard, guardView(g, leftOut, seenOnly))
	}
	return guard
}

// timesView is the times of a run as a list, empty and not null for a run that has none.
func timesView(times []ingestsvc.RunTime) []ingestsvc.RunTime {
	if times == nil {
		return []ingestsvc.RunTime{}
	}
	return times
}

// guardView is a reason of the safeguards as the contract says it: the code, whether it stopped the run, and its numbers, each null when
// the reason has none (the type and the objects closed and alive of mass_loss, the datasets of incomplete). The objects alive are not
// counted for a type that closes ingestsvc.MassLossCount or more, and are null then.
func guardView(g ingestsvc.GuardReason, leftOut, seenOnly []string) map[string]any {
	out := map[string]any{"code": g.Code, "stop": g.Stop, "type": nil, "closed": nil, "live": nil, "datasets": nil, "left_out": nil, "seen_only": nil}
	switch g.Code {
	case ingestsvc.GuardMassLoss:
		out["type"], out["closed"] = g.Type, g.Closed
		if g.Closed < ingestsvc.MassLossCount {
			out["live"] = g.Live
		}
	case ingestsvc.GuardIncomplete:
		out["datasets"], out["left_out"], out["seen_only"] = g.Datasets, g.LeftOut, g.SeenOnly
		// the datasets the report shows as left out (incomplete) and as read for what was seen: a dataset that was not given at all has no line in it and is not named
		if len(leftOut) > 0 {
			out["left_out_datasets"] = leftOut
		}
		if len(seenOnly) > 0 && g.SeenOnly > 0 {
			out["seen_only_datasets"] = seenOnly
		}
	case ingestsvc.GuardStageLimit:
		out["bytes"], out["limit"] = g.Bytes, g.Limit
	case ingestsvc.GuardExpectation:
		out["dataset"], out["expectation"], out["violations"] = g.Dataset, g.Expectation, g.Violations
	}
	return out
}

// sourceView is a source as the contract says it: what its definition says of it and the run it had last.
func sourceView(s ingestsvc.SourceInfo) map[string]any {
	datasets := make([]map[string]any, 0, len(s.Datasets))
	for _, d := range s.Datasets {
		datasets = append(datasets, map[string]any{"id": d.ID, "name": d.Name, "kind": d.Kind, "receive_mode": d.ReceiveMode, "capabilities": nonNilStrings(d.Capabilities)})
	}
	var last any
	if r := s.LastRun; r != nil {
		last = map[string]any{"id": kernel.RunRef(r.ID), "kg": r.KG, "stage": r.Stage, "started_at": timeText(r.StartedAt), "ended_at": timeText(r.EndedAt)}
	}
	windows := make([]map[string]any, 0, len(s.Windows))
	for _, w := range s.Windows {
		windows = append(windows, map[string]any{"days": nonNilStrings(w.Days), "from": w.From, "to": w.To})
	}
	var until, conn any
	if !s.BreakerUntil.IsZero() {
		until = timeText(s.BreakerUntil)
	}
	if c := s.Connection; c != nil {
		conn = map[string]any{"checked_at": timeText(c.CheckedAt), "kind": string(c.Kind)}
	}
	out := map[string]any{"id": s.ID, "name": s.Name, "adapter": s.Adapter, "collector": s.Collector, "disabled": s.Disabled, "revision": s.Revision, "datasets": datasets, "last_run": last,
		"windows": windows, "breaker_open_until": until, "connection": conn}
	if k := s.Kafka; k != nil {
		out["kafka"] = kafkaView(*k)
	}
	if sg := s.Signal; sg != nil {
		out["signal"] = signalView(*sg)
	}
	if sc := s.Schedule; sc != nil {
		out["schedule"] = map[string]any{"every_seconds": int64(sc.Every.Seconds()), "apply": sc.Apply, "next_at": timeText(sc.NextAt), "paused": sc.Paused}
	}
	return out
}

// signalView is what a source says of the signals of its receiving webhooks: whether one waits for a run and since when, from where, and the cause that refused the run the
// last time (the words are the ones of the refusal, which hold no value of the source).
func signalView(g ingestsvc.SourceSignal) map[string]any {
	var since, ref, refused any
	if g.Pending {
		since, ref = timeText(g.Since), textOrNil(g.Ref)
	}
	if r := g.Refused; r != nil {
		refused = map[string]any{"code": r.Code, "message": r.Reason, "at": timeText(r.At)}
	}
	return map[string]any{"pending": g.Pending, "pending_since": since, "pending_ref": ref, "last_refusal": refused}
}

// kafkaView is the consumer of a Kafka source as the contract says it: where it is and how far behind. It holds codes, counts and positions, never a message, an
// address or a word of a broker (ADR-0231).
func kafkaView(k ingestsvc.KafkaStatus) map[string]any {
	parts := make([]map[string]any, 0, len(k.Partitions))
	for _, p := range k.Partitions {
		parts = append(parts, map[string]any{"dataset_id": p.Dataset, "topic": p.Topic, "partition": p.Partition, "position": p.Position, "end": p.End, "lag": p.Lag})
	}
	problems := make([]map[string]any, 0, len(k.RecentProblems))
	for _, p := range k.RecentProblems {
		problems = append(problems, map[string]any{"dataset_id": p.Dataset, "topic": p.Topic, "partition": p.Partition, "offset": p.Offset, "reason": p.Reason, "at": timeText(p.At)})
	}
	var reason, last any
	if k.Reason != "" {
		reason = k.Reason
	}
	if !k.LastMessageAt.IsZero() {
		last = timeText(k.LastMessageAt)
	}
	return map[string]any{"state": k.State, "reason": reason, "group": k.Group, "since": timeText(k.Since), "received": k.Received, "problems": k.Problems,
		"connect_failures": k.ConnectFailures, "commit_failures": k.CommitFailures, "last_message_at": last, "read_delay_seconds": k.ReadDelay.Seconds(), "lag": k.Lag(),
		"partitions": parts, "recent_problems": problems}
}

// applyReasonView is why a run is applied after review although it was not asked to be, as the contract says it: a code and a sentence; null for a run that is applied as it
// was asked (ADR-0252).
func applyReasonView(code string) any {
	var message string
	switch code {
	case ingestsvc.ApplyReasonFirstRun:
		message = "the first run of this source waits for review: a definition set of a high risk grade reaches it, so a person sees what the run would change before it is applied (confirm or discard it)"
	case ingestsvc.ApplyReasonSchedule:
		message = "the schedule of the source asks to apply its runs after review (schedule.apply is after_review): a person confirms or discards the run"
	default:
		return nil
	}
	return map[string]any{"code": code, "message": message}
}

// applyModeView is the apply_mode of a run as the contract says it (ADR-0241): the same two words the request of a run uses, auto and after_review. The store
// keeps the older words and they are not changed.
func applyModeView(stored string) string {
	switch stored {
	case ingestsvc.ApplyAutomatic:
		return "auto"
	case ingestsvc.ApplyAfterConfirmation:
		return "after_review"
	}
	return stored
}

// The views above name the KG of a run as the record has it; the answer gives it as every answer does, the id and the alias (ADR-0253 decision 4).

// runOut is runView with the KG as kg and kg_alias.
func (c *call) runOut(r ingestsvc.Run) map[string]any {
	v := runView(r)
	c.putKG(v, "kg")
	return v
}

// sourceOut is sourceView with the KG of its last run as kg and kg_alias.
func (c *call) sourceOut(s ingestsvc.SourceInfo) map[string]any {
	v := sourceView(s)
	if last, ok := v["last_run"].(map[string]any); ok {
		c.putKG(last, "kg")
	}
	return v
}

// trialOut is trialView with the KG as kg and kg_alias.
func (c *call) trialOut(t TrialIngest, samples bool, ov overlapsShown) map[string]any {
	v := trialView(t, samples, ov)
	c.putKG(v, "kg")
	return v
}
