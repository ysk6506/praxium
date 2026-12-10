package alert

import "time"

// The shapes the routes of the alerts answer with (ADR-0216). A time is in RFC 3339 and in UTC; a value of a resource is never in them, only ids, codes and times.

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func stampOf(t *time.Time) any {
	if t == nil {
		return nil
	}
	return stamp(*t)
}

func (o Occurrence) json() map[string]any {
	m := map[string]any{"recurrence": o.Recurrence, "opened_at": stamp(o.OpenedAt), "resolved_at": stampOf(o.ResolvedAt), "severity": o.Severity, "rule_id": o.RuleID,
		"route": o.Route, "acknowledged_by": nil, "acknowledged_at": stampOf(o.AckedAt)}
	if o.AckedBy != "" {
		m["acknowledged_by"] = o.AckedBy
	}
	return m
}

func (s Silence) json() map[string]any {
	m := map[string]any{"silence_id": s.ID, "from": stamp(s.From), "until": stamp(s.Until), "by": s.By, "ended_at": stampOf(s.EndedAt)}
	if s.Reason != "" {
		m["reason"] = s.Reason
	}
	if s.EndedBy != "" {
		m["ended_by"] = s.EndedBy
	}
	return m
}

func (d Delivery) json() map[string]any {
	m := map[string]any{"delivery_id": d.ID, "key": d.Key, "recurrence": d.Recurrence, "event": d.Event, "route": d.Route, "state": d.State, "attempts": d.Attempts,
		"next_attempt_at": nil, "last_attempt_at": stampOf(d.LastAt), "sent_at": stampOf(d.SentAt), "created_at": stamp(d.CreatedAt)}
	if d.State == DeliveryPending {
		m["next_attempt_at"] = stamp(d.NextAt)
	}
	if d.LastError != "" {
		m["last_error"] = d.LastError
	}
	return m
}

// JSON is the issue as the caller sees it.
func (v View) JSON() map[string]any {
	is := v.Issue
	m := map[string]any{"issue_id": is.ID, "kg": is.KG, "state": is.State, "root_kind": is.RootKind, "root_id": is.RootID, "recurrence": is.Recurrence,
		"severity": is.Severity, "rule_id": is.RuleID, "route": is.Route, "first_opened_at": stamp(is.FirstOpened), "opened_at": stamp(is.OpenedAt),
		"resolved_at": stampOf(is.ResolvedAt), "acknowledged_by": nil, "acknowledged_at": stampOf(is.AckedAt), "silenced_until": nil, "some_hidden": v.SomeHidden}
	if v.Check != "" {
		m["check"] = v.Check
	}
	if is.AckedBy != "" {
		m["acknowledged_by"] = is.AckedBy
	}
	if v.Silence != nil {
		m["silenced_until"] = stamp(v.Silence.Until)
	}
	members := make([]map[string]any, 0, len(v.Members))
	for _, x := range v.Members {
		members = append(members, map[string]any{"resource_kind": x.Kind, "resource_id": x.ID, "health_state": x.State})
	}
	m["members"] = members
	if v.Hidden != nil {
		m["hidden_members"] = *v.Hidden
	}
	return m
}

// JSON is the issue with its history.
func (d Detail) JSON() map[string]any {
	m := d.View.JSON()
	occ := make([]map[string]any, 0, len(d.Occurrences))
	for _, o := range d.Occurrences {
		occ = append(occ, o.json())
	}
	sil := make([]map[string]any, 0, len(d.Silences))
	for _, s := range d.Silences {
		sil = append(sil, s.json())
	}
	del := make([]map[string]any, 0, len(d.Deliveries))
	for _, x := range d.Deliveries {
		del = append(del, x.json())
	}
	m["occurrences"], m["silences"], m["deliveries"] = occ, sil, del
	return m
}

// JSON is where the way alerts go stands.
func (h Heartbeat) JSON() map[string]any {
	routes := make([]map[string]any, 0, len(h.Routes))
	for _, r := range h.Routes {
		x := map[string]any{"route": r.Route, "late": r.Late, "failures": r.Failures, "last_beat_at": nil, "last_ok_at": stampOf(r.LastOKAt)}
		if !r.LastAt.IsZero() {
			x["last_beat_at"] = stamp(r.LastAt)
		}
		if r.LastError != "" {
			x["last_error"] = r.LastError
		}
		routes = append(routes, x)
	}
	m := map[string]any{"every_seconds": h.EverySeconds, "status": h.Status, "worked_at": stampOf(h.WorkedAt), "routes": routes}
	if h.Reason != "" {
		m["reason"] = h.Reason
	}
	return m
}

// JSON is the silence a caller set.
func (s Silence) JSON() map[string]any {
	m := s.json()
	m["issue_id"] = s.IssueID
	return m
}

// JSON is the occurrence a caller acknowledged.
func (o Occurrence) JSON() map[string]any {
	m := o.json()
	m["issue_id"] = o.IssueID
	return m
}
