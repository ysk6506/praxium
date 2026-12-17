package httpapi

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// targetKeys are the attributes of a log line that name what the call was about: the first of them found becomes the target of the line in the
// audit record, the rest are its detail.
var targetKeys = []string{"proposal_id", "secret_id", "query_id", "source_id", "store_id", "branch_id", "run_id", "grant_id", "switch_id", "alert_id", "deletion_id", "rekey_id", "upload_id"}

// targetIsKG makes the KG the target of an event of the KG itself (made, graph store changed, ...) that names no other target.
func targetIsKG(e *access.AuditEntry) {
	if e.TargetID == "" && e.KG != "" && strings.HasPrefix(e.Action, "kg_") {
		e.TargetKind, e.TargetID = "kg", e.KG
	}
}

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
			e.KG = c.kgRef(text).ID // the record holds the id, whatever name the request used (ADR-0253 decision 4)
		case e.TargetID == "" && isText && text != "" && contains(targetKeys, key):
			e.TargetKind, e.TargetID = strings.TrimSuffix(key, "_id"), text
		default:
			e.Detail[key] = attrs[i+1]
		}
	}
	targetIsKG(&e)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.r.Context()), 5*time.Second)
	defer cancel()
	if err := c.s.audits.Append(ctx, e); err != nil {
		c.s.log.Error("the audit record could not be written", "event", action, "error", err.Error(), "trace_id", c.trace)
	}
}

// maxAuditIn is how many values of an in filter are given to the record; a list longer than that is judged by the list alone.
const maxAuditIn = 50

// auditPick turns the filters of a request into what the record is asked for. A filter that the record cannot judge as it was written (a list that is too long,
// a time that is not one) is left out: the list judges it, or refuses it, afterwards.
func auditPick(q url.Values) access.AuditQuery {
	pick := access.AuditQuery{Limit: auditReadCap}
	one := map[string]*string{"action": &pick.Action, "actor": &pick.Actor, "target_kind": &pick.TargetKind, "target_id": &pick.TargetID, "outcome": &pick.Outcome}
	many := map[string]*[]string{"action": &pick.Actions, "actor": &pick.Actors, "target_kind": &pick.TargetKinds, "target_id": &pick.TargetIDs, "outcome": &pick.Outcomes}
	for field, dst := range one {
		if v := q.Get("filter[" + field + "][equals]"); v != "" && !strings.Contains(v, ",") {
			*dst = v
		}
		if list := splitList(q.Get("filter[" + field + "][in]")); len(list) > 0 && len(list) <= maxAuditIn {
			*many[field] = list
		}
	}
	if v := q.Get("filter[action][prefix]"); v != "" {
		pick.ActionPrefix = v
	}
	pick.Since, pick.Until = auditPeriod(q)
	return pick
}

// auditPeriod is the period the filters on the time name: a prefix of a time names one, a range names one, and both together name where they meet.
func auditPeriod(q url.Values) (since, until time.Time) {
	if v := q.Get("filter[at][prefix]"); v != "" {
		if from, to, ok := timesOfPrefix(v); ok {
			since, until = from, to
		}
	}
	if v := q.Get("filter[at][range]"); v != "" {
		if from, to, ok := parseTimeRange(v); ok {
			if from.After(since) {
				since = from
			}
			if !to.IsZero() && (until.IsZero() || to.Before(until)) {
				until = to
			}
		}
	}
	return since, until
}

// parseTimeRange reads `from..to`, two times in RFC 3339 either of which may be empty; the first moment is in the range and the last is not.
func parseTimeRange(text string) (from, to time.Time, ok bool) {
	// a plus sign of an offset that was not encoded in the address arrives as a space
	a, b, found := strings.Cut(strings.ReplaceAll(text, " ", "+"), "..")
	if !found {
		return from, to, false
	}
	var err error
	if a != "" {
		if from, err = time.Parse(time.RFC3339Nano, a); err != nil {
			return time.Time{}, time.Time{}, false
		}
	}
	if b != "" {
		if to, err = time.Parse(time.RFC3339Nano, b); err != nil {
			return time.Time{}, time.Time{}, false
		}
	}
	return from.UTC(), to.UTC(), true
}

// timesOfPrefix is the period a prefix of a time in RFC 3339 names ("2026-12" is the month, "2026-12-01" the day, "2026-12-01T09" the hour), for a prefix that
// ends at a whole unit of time.
func timesOfPrefix(p string) (from, to time.Time, ok bool) {
	layouts := map[int]string{4: "2006", 7: "2006-01", 10: "2006-01-02", 13: "2006-01-02T15", 16: "2006-01-02T15:04", 19: "2006-01-02T15:04:05"}
	layout, found := layouts[len(p)]
	if !found {
		return from, to, false
	}
	t, err := time.Parse(layout, p)
	if err != nil {
		return from, to, false
	}
	switch len(p) {
	case 4:
		to = t.AddDate(1, 0, 0)
	case 7:
		to = t.AddDate(0, 1, 0)
	case 10:
		to = t.AddDate(0, 0, 1)
	case 13:
		to = t.Add(time.Hour)
	case 16:
		to = t.Add(time.Minute)
	default:
		to = t.Add(time.Second)
	}
	return t.UTC(), to.UTC(), true
}
