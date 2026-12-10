package alert

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// Sight is what a caller sees of the resources the alerts are about (observe.Sight is one): the alerts read nothing of their own to judge it by (ADR-0216
// decision 6).
type Sight interface {
	Sees(kind, id string) bool
	Counts(kind, id string) bool
	Exact() bool
	RowCut() bool
}

// WholeSight is the sight of a caller that sees everything.
type WholeSight struct{}

func (WholeSight) Sees(string, string) bool   { return true }
func (WholeSight) Counts(string, string) bool { return true }
func (WholeSight) Exact() bool                { return true }
func (WholeSight) RowCut() bool               { return false }

// View is an issue as a caller sees it.
type View struct {
	Issue Issue
	// Check is the check of the root cause, left out for a caller that is cut by rows when the check is made of rows or records.
	Check string
	// Members are the resources under the issue that the caller sees, and Hidden how many it does not (told only to a caller that may be told).
	Members    []Member
	SomeHidden bool
	Hidden     *int
	Silence    *Silence
}

func (s *Service) viewOf(ctx context.Context, is Issue, sight Sight) (View, bool, error) {
	if !sight.Sees(is.RootKind, is.RootID) {
		return View{}, false, nil
	}
	v := View{Issue: is, Check: is.Check}
	if sight.RowCut() && observe.AggregateCheck(is.Check) {
		v.Check = ""
	}
	if is.State == StateOpen {
		members, err := s.st.Members(ctx, is.ID)
		if err != nil {
			return v, false, err
		}
		hidden := 0
		for _, m := range members {
			if sight.Sees(m.Kind, m.ID) {
				v.Members = append(v.Members, m)
			} else {
				hidden++
			}
		}
		v.SomeHidden = hidden > 0
		if sight.Exact() {
			v.Hidden = &hidden
		}
	}
	if sl, ok, err := s.st.ActiveSilence(ctx, is.ID, s.clock.Now().UTC()); err != nil {
		return v, false, err
	} else if ok {
		v.Silence = &sl
	}
	return v, true, nil
}

// List is the issues of a KG a caller sees.
type List struct {
	Views      []View
	SomeHidden bool
	Hidden     *int
}

// Issues reads the issues of a KG that the caller sees: those whose root cause it sees.
func (s *Service) Issues(ctx context.Context, kg string, sight Sight) (List, error) {
	all, err := s.st.Issues(ctx, IssueQuery{KG: kg})
	if err != nil {
		return List{}, err
	}
	var out List
	hidden := 0
	for _, is := range all {
		v, ok, err := s.viewOf(ctx, is, sight)
		if err != nil {
			return List{}, err
		}
		if !ok {
			hidden++
			continue
		}
		out.Views = append(out.Views, v)
	}
	out.SomeHidden = hidden > 0
	if sight.Exact() {
		out.Hidden = &hidden
	}
	return out, nil
}

// Find gives the issue by its id and the KG it is in, and false for one there is not. It judges nothing: the caller asks what the caller may see of that KG,
// then reads it with Get.
func (s *Service) Find(ctx context.Context, id string) (Issue, bool, error) {
	return s.st.Issue(ctx, id)
}

// Detail is one issue with its history.
type Detail struct {
	View
	Occurrences []Occurrence
	Silences    []Silence
	Deliveries  []Delivery
}

// Get reads one issue the caller sees, with its occurrences, its silences and how it was handed over. An issue the caller does not see is not found.
func (s *Service) Get(ctx context.Context, id string, sight Sight) (Detail, bool, error) {
	is, found, err := s.st.Issue(ctx, id)
	if err != nil || !found {
		return Detail{}, false, err
	}
	v, ok, err := s.viewOf(ctx, is, sight)
	if err != nil || !ok {
		return Detail{}, false, err
	}
	d := Detail{View: v}
	if d.Occurrences, err = s.st.Occurrences(ctx, id); err != nil {
		return d, false, err
	}
	if d.Silences, err = s.st.Silences(ctx, id); err != nil {
		return d, false, err
	}
	if d.Deliveries, err = s.st.Deliveries(ctx, id); err != nil {
		return d, false, err
	}
	return d, true, nil
}

// The limits of a silence (assumptions): it is held for at least a minute and at most 30 days.
const (
	MinSilence = time.Minute
	MaxSilence = 30 * 24 * time.Hour
)

// Acknowledge marks the open occurrence of an issue the caller sees as taken by the subject. It says whether it changed anything. An issue that is not open
// is ErrNotOpen; one the caller does not see is not found (false).
func (s *Service) Acknowledge(ctx context.Context, id, by string, sight Sight) (Occurrence, bool, bool, error) {
	if _, ok, err := s.visible(ctx, id, sight); err != nil || !ok {
		return Occurrence{}, false, false, err
	}
	occ, changed, err := s.st.Acknowledge(ctx, id, by, s.clock.Now().UTC())
	return occ, changed, true, err
}

// visible says whether the issue is there and the caller sees it.
func (s *Service) visible(ctx context.Context, id string, sight Sight) (Issue, bool, error) {
	is, found, err := s.st.Issue(ctx, id)
	if err != nil || !found || !sight.Sees(is.RootKind, is.RootID) {
		return Issue{}, false, err
	}
	return is, true, nil
}

// SetSilence holds an issue the caller sees back from the hand-over until the time. The silence that held it before ends. The time is at least MinSilence
// and at most MaxSilence from now.
func (s *Service) SetSilence(ctx context.Context, id, by string, until time.Time, reason string, sight Sight) (Silence, bool, error) {
	now := s.clock.Now().UTC()
	if d := until.Sub(now); d < MinSilence || d > MaxSilence {
		return Silence{}, true, kernel.Errorf(kernel.CodeInvalidValue, "a silence lasts from a minute to 30 days")
	}
	if _, ok, err := s.visible(ctx, id, sight); err != nil || !ok {
		return Silence{}, false, err
	}
	sl, err := s.st.Silence(ctx, Silence{IssueID: id, From: now, Until: until.UTC(), Reason: reason, By: by})
	return sl, true, err
}

// EndSilence ends the silence that holds an issue the caller sees. It says whether one did, and whether the issue is there for the caller.
func (s *Service) EndSilence(ctx context.Context, id, by string, sight Sight) (ended, found bool, err error) {
	if _, ok, err := s.visible(ctx, id, sight); err != nil || !ok {
		return false, false, err
	}
	ended, err = s.st.EndSilence(ctx, id, by, s.clock.Now().UTC())
	return ended, true, err
}

// IsNotOpen says whether the error is the acknowledgement of an issue that is not open.
func IsNotOpen(err error) bool { return errors.Is(err, ErrNotOpen) }

// RouteStatus is where the heartbeat to one route stands.
type RouteStatus struct {
	Beat
	// Late says that the last beat is older than two intervals.
	Late bool
}

// Heartbeat is where the way alerts go stands: the status the next beat says, when the work last went through, and the beat of each route.
type Heartbeat struct {
	EverySeconds int
	Status       string
	Reason       string
	WorkedAt     *time.Time
	Routes       []RouteStatus
}

// Heartbeat reads the status of the heartbeat.
func (s *Service) Heartbeat(ctx context.Context) (Heartbeat, error) {
	beats, err := s.st.Beats(ctx)
	if err != nil {
		return Heartbeat{}, err
	}
	h := Heartbeat{EverySeconds: int(s.beatEvery.Seconds())}
	h.Status, h.Reason = s.health()
	s.mu.Lock()
	if !s.engineAt.IsZero() {
		t := s.engineAt
		h.WorkedAt = &t
	}
	s.mu.Unlock()
	now := s.clock.Now().UTC()
	known := map[string]bool{}
	for _, b := range beats {
		known[b.Route] = true
		h.Routes = append(h.Routes, RouteStatus{Beat: b, Late: now.Sub(b.LastAt) > 2*s.beatEvery})
	}
	if s.routes != nil {
		for _, name := range s.routes.Names() {
			if !known[name] {
				h.Routes = append(h.Routes, RouteStatus{Beat: Beat{Route: name}, Late: true})
			}
		}
	}
	sort.Slice(h.Routes, func(i, j int) bool { return h.Routes[i].Route < h.Routes[j].Route })
	return h, nil
}
