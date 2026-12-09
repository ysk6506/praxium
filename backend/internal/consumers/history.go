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
	// MaxScan is how many lines of the record one history reads at most; a window with more is cut at the oldest lines and says so.
	MaxScan = 200000
)

// pageSize is how many lines one read of the record takes (the most the record gives) and maxScan how many a history reads: variables so that a test can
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
	targetSavedQuery  = "saved_query"
	targetStatement   = "statement"
)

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
	// Lines is how many lines of the record were read. Truncated says the window had more than MaxScan, so the oldest are not in it.
	Lines     int
	Truncated bool
	// AdHoc is how many free-form statements were run in the window: a statement names no type, so it is in no use.
	AdHoc int
	uses  map[useKey]*Use
}

type useKey struct{ actor, channel, kind, typ, attr, query string }

// Collect reads the window from the record. A zero Until is the moment of the call's clock-free end: no upper bound.
func Collect(ctx context.Context, log access.AuditLog, since, until time.Time) (*History, error) {
	h := &History{Since: since, Until: until, uses: map[useKey]*Use{}}
	for _, action := range []string{access.ActionMCPRead, access.ActionRESTRead, access.ActionQueryAudit} {
		var before int64
		for {
			if h.Lines >= maxScan {
				h.Truncated = true
				break
			}
			rows, err := log.Query(ctx, access.AuditQuery{Action: action, Since: since, Until: until, BeforeSeq: before, Limit: pageSize})
			if err != nil {
				return nil, err
			}
			for _, e := range rows {
				h.Lines++
				h.add(e)
				before = e.Seq
			}
			if len(rows) < pageSize {
				break
			}
		}
	}
	return h, nil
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
			h.AdHoc++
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
