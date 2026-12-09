package httpapi

import (
	"context"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The operator's switches of the queries (REQ-586, ADR-0194 10): a saved query is turned off by its id and a free-form query by the hash of its statement
// (the hash the audit shows). A query that is off is refused by the executor from the next call, the refusal is in the audit, and a call that runs now
// is ended. Turning one on again is a call of its own. The roles are the operator's and the admin's.

// The kinds of switch.
const (
	SwitchSavedQuery = "saved_query"
	SwitchStatement  = "statement"
)

// QuerySwitch is a query that is turned off.
type QuerySwitch struct {
	// ID is "saved_<id>" for a saved query and "statement_<hash>" for a statement.
	ID     string
	Kind   string
	Key    string
	Reason string
	By     string
	Since  time.Time
}

// QuerySwitches is what the routes need of the list of the queries that are off.
type QuerySwitches interface {
	List(ctx context.Context) ([]QuerySwitch, error)
	// Off turns a query off and says how many calls that ran were ended. A query that is off already is not an error and ends nothing more.
	Off(ctx context.Context, by access.Subject, kind, key, reason string) (QuerySwitch, int, error)
	// On turns it on again. A switch that is not there is a QuerySwitchMissing.
	On(ctx context.Context, by access.Subject, id string) (QuerySwitch, error)
}

// QuerySwitchMissing is a switch that is not there.
type QuerySwitchMissing struct{ ID string }

func (e *QuerySwitchMissing) Error() string { return "no switch " + e.ID }

var switchRoles = []string{string(access.RoleOperator), string(access.RoleAdmin)}

func switchRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/query-switches", switchRoles, (*call).listQuerySwitches),
		post("/v1/query-switches", switchRoles, (*call).turnQueryOff),
		{method: "POST", path: "/v1/query-switches/{switch_id}:restore", roles: switchRoles, handle: (*call).turnQueryOn, mux: "/v1/query-switches/{switch_action}"},
	}
}

func (c *call) querySwitches() (QuerySwitches, bool) {
	if c.s.switches == nil {
		c.fail("server.unavailable", map[string]any{"reason": "queries_not_served"})
		return nil, false
	}
	c.w.Header().Set("Cache-Control", "no-store")
	return c.s.switches, true
}

func switchView(s QuerySwitch) map[string]any {
	return map[string]any{"id": s.ID, "kind": s.Kind, "key": s.Key, "reason": s.Reason, "turned_off_by": s.By, "turned_off_at": timeText(s.Since)}
}

func (c *call) listQuerySwitches() {
	sw, ok := c.querySwitches()
	if !ok {
		return
	}
	items, err := sw.List(c.r.Context())
	if err != nil {
		c.s.log.Error("the switches of the queries cannot be read", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	d := &listDef{filters: map[string][]string{"kind": opsEqIn}, sorts: []string{"turned_off_at"}, defSort: []string{"turned_off_at"}}
	for _, s := range items {
		d.rows = append(d.rows, row{id: s.ID, out: switchView(s), vals: map[string]any{"kind": s.Kind, "turned_off_at": s.Since.UTC().Format(time.RFC3339)}})
	}
	c.serveList(finishFields(d, "id", "kind", "key", "reason", "turned_off_by", "turned_off_at"), "query-switches", "", nil)
}

type switchBody struct {
	SavedQueryID  string `json:"saved_query_id"`
	StatementHash string `json:"statement_hash"`
	Reason        string `json:"reason"`
}

func (c *call) turnQueryOff() {
	sw, ok := c.querySwitches()
	if !ok {
		return
	}
	var body switchBody
	if !c.readIdempotent(&body) {
		return
	}
	hash := strings.ToLower(strings.TrimSpace(body.StatementHash))
	var kind, key string
	switch {
	case body.SavedQueryID != "" && hash != "":
		c.fail("invalid_input.field", nil, field("/statement_hash", "invalid_input.field_format", map[string]any{"reason": "name the saved query or the statement, not both"}))
		return
	case body.SavedQueryID != "":
		kind, key = SwitchSavedQuery, body.SavedQueryID
	case hash != "":
		if !isSHA256Hex(hash) {
			c.fail("invalid_input.field", nil, field("/statement_hash", "invalid_input.field_format", map[string]any{"expected": "the 64 hexadecimal characters of the hash the audit shows"}))
			return
		}
		kind, key = SwitchStatement, hash
	default:
		c.fail("invalid_input.field", nil, field("/saved_query_id", "invalid_input.field_required", map[string]any{}))
		return
	}
	if len(body.Reason) > 256 {
		c.fail("invalid_input.field", nil, field("/reason", "invalid_input.field_format", map[string]any{"expected": "at most 256 characters"}))
		return
	}
	s, ended, err := sw.Off(c.r.Context(), c.subject, kind, key, body.Reason)
	if err != nil {
		c.s.log.Error("a query could not be turned off", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	c.audit(access.ActionQuerySwitched, "switch_id", s.ID, "kind", kind, "ended_calls", ended)
	view := switchView(s)
	view["ended_calls"] = ended
	c.created(view)
}

func (c *call) turnQueryOn() {
	sw, ok := c.querySwitches()
	if !ok {
		return
	}
	id, ok := c.actionID("switch_action", "restore")
	if !ok || !c.readIdempotent(&struct{}{}) {
		return
	}
	s, err := sw.On(c.r.Context(), c.subject, id)
	if err != nil {
		if _, missing := err.(*QuerySwitchMissing); missing {
			c.notFound("query-switch", id)
			return
		}
		c.s.log.Error("a query could not be turned on", "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	c.audit(access.ActionQueryRestored, "switch_id", s.ID, "kind", s.Kind)
	c.ok(switchView(s), nil)
}

func isSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
