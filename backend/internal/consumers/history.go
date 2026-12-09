package consumers

import (
	"context"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The bounds of a window.
const (
	// DefaultDays is the window of a question that names none: a month, the usual period in which a consumer of a feed reads again.
	DefaultDays = 30
	// MaxScan is how many lines of each of the three kinds of line (mcp_read, rest_read, query_audit) one history reads at most; a kind that has more in the
	// window is cut at its oldest lines and the history says which kind it was (ADR-0209). The kinds do not share the bound, so that a kind with many lines does
	// not take the place of another.
	MaxScan = 200000
)

// pageSize is how many lines one read of the record takes (the most the record gives) and maxScan how many of each kind a history reads: variables so that a test can
// make a small window long.
var (
	pageSize = access.MaxAuditLimit
	maxScan  = MaxScan
)

// The kinds of a use.
const (
	KindType       = "type"
	KindAttribute  = "attribute"
	KindSavedQuery = "saved_query"
)

// The channels a read came by.
const (
	ChannelMCP        = "mcp"
	ChannelREST       = "rest"
	ChannelSavedQuery = "saved_query"
	targetSavedQuery  = access.TargetSavedQuery
	targetStatement   = access.TargetStatement
)

// pathBuiltin is the path of a line of query_audit that a built-in read of the server wrote before ADR-0209 kept those out of the record: the statement of the
// server is no free-form statement, and the read it was made for is in the line of its route.
const pathBuiltin = "builtin"

// Use is what one caller read over one channel in a window: a type, an attribute of a type, or a saved query. Reads is the number of calls.
type Use struct {
	Actor     string
	ActorKind string
	Channel   string
	Kind      string
	// Type and Attribute name what a type or attribute use read; SavedQuery names the query of a saved query use.
	Type, Attribute, SavedQuery string
	KGs                         []string
	Reads                       int
	FirstAt, LastAt             time.Time
}

// History is the uses of a window.
type History struct {
	Since, Until time.Time
	// Lines is how many lines of the record were read. Truncated says that a kind of line had more than MaxScan in the window, so its oldest are not in it,
	// and TruncatedRecords says which kinds (the names of the actions: mcp_read, rest_read, query_audit). What a cut kind would have shown is not known: a
	// use that is in no kept line may still have happened.
	Lines            int
	Truncated        bool
	TruncatedRecords []string
	// AdHoc is how many free-form statements were run in the window: a statement names no type, so it is in no use. A statement of the server for a
	// built-in read is not one.
	AdHoc int
	uses  map[useKey]*Use
}

type useKey struct{ actor, channel, kind, typ, attr, query string }

// Collect reads the window from the record, each kind of line (mcp_read, rest_read, query_audit) up to maxScan lines, newest first. A zero Until is the
// moment of the call's clock-free end: no upper bound.
func Collect(ctx context.Context, log access.AuditLog, since, until time.Time) (*History, error) {
	h := &History{Since: since, Until: until, uses: map[useKey]*Use{}, TruncatedRecords: []string{}}
	for _, action := range []string{access.ActionMCPRead, access.ActionRESTRead, access.ActionQueryAudit} {
		cut, err := h.collectKind(ctx, log, action)
		if err != nil {
			return nil, err
		}
		if cut {
			h.Truncated = true
			h.TruncatedRecords = append(h.TruncatedRecords, action)
		}
	}
	return h, nil
}

// collectKind reads the lines of one action up to maxScan of them, and says whether there were more.
func (h *History) collectKind(ctx context.Context, log access.AuditLog, action string) (cut bool, err error) {
	var before int64
	n := 0
	for {
		limit := min(pageSize, maxScan-n)
		if limit <= 0 {
			// the bound is reached: one more line says whether the kind has more than the bound
			rest, err := log.Query(ctx, access.AuditQuery{Action: action, Since: h.Since, Until: h.Until, BeforeSeq: before, Limit: 1})
			return len(rest) > 0, err
		}
		rows, err := log.Query(ctx, access.AuditQuery{Action: action, Since: h.Since, Until: h.Until, BeforeSeq: before, Limit: limit})
		if err != nil {
			return false, err
		}
		for _, e := range rows {
			n++
			h.Lines++
			h.add(e)
			before = e.Seq
		}
		if len(rows) < limit {
			return false, nil
		}
	}
}

// add sums one line into the uses.
func (h *History) add(e access.AuditEntry) {
	if e.Outcome != access.OutcomeOK {
		return
	}
	switch e.Action {
	case access.ActionMCPRead, access.ActionRESTRead:
		channel := ChannelMCP
		if e.Action == access.ActionRESTRead {
			channel = ChannelREST
		}
		for _, r := range access.ParseReads(e.Detail) {
			h.note(e, channel, KindType, r.Type, "", "")
			for _, a := range r.Attributes {
				h.note(e, channel, KindAttribute, r.Type, a, "")
			}
		}
	case access.ActionQueryAudit:
		switch e.TargetKind {
		case targetSavedQuery:
			h.note(e, ChannelSavedQuery, KindSavedQuery, "", "", e.TargetID)
		case targetStatement:
			if p, _ := e.Detail["path"].(string); p != pathBuiltin {
				h.AdHoc++
			}
		}
	}
}

func (h *History) note(e access.AuditEntry, channel, kind, typ, attr, query string) {
	k := useKey{e.Actor, channel, kind, typ, attr, query}
	u := h.uses[k]
	if u == nil {
		u = &Use{Actor: e.Actor, ActorKind: e.ActorKind, Channel: channel, Kind: kind, Type: typ, Attribute: attr, SavedQuery: query, FirstAt: e.At, LastAt: e.At}
		h.uses[k] = u
	}
	u.Reads++
	if e.At.Before(u.FirstAt) {
		u.FirstAt = e.At
	}
	if e.At.After(u.LastAt) {
		u.LastAt = e.At
	}
	if e.KG != "" {
		for _, kg := range u.KGs {
			if kg == e.KG {
				return
			}
		}
		u.KGs = append(u.KGs, e.KG)
		sort.Strings(u.KGs)
	}
}

// Uses lists the uses, ordered by caller, then channel, kind and what was read.
func (h *History) Uses() []Use {
	out := make([]Use, 0, len(h.uses))
	for _, u := range h.uses {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Actor != b.Actor:
			return a.Actor < b.Actor
		case a.Channel != b.Channel:
			return a.Channel < b.Channel
		case a.Kind != b.Kind:
			return a.Kind < b.Kind
		case a.Type != b.Type:
			return a.Type < b.Type
		case a.Attribute != b.Attribute:
			return a.Attribute < b.Attribute
		}
		return a.SavedQuery < b.SavedQuery
	})
	return out
}
