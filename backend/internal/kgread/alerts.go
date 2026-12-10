package kgread

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
)

// The alerts and what a caller sees of them (ADR-0216, REQ-184, REQ-548). An issue is about one root cause in one KG, so what a caller sees of it is what it sees
// of the KG and of the root cause: the scope is the one of the health (ObserveScope), and an issue it does not see is not found and is not counted for a caller
// whose grants cut the rows.

// ReadyAlerts says whether the server makes alerts; without them the routes answer server.unavailable.
func (s *Service) ReadyAlerts() *Problem {
	if s.Alerts == nil || s.Observe == nil || s.KGs == nil {
		return &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "alerts_not_served"}}
	}
	return nil
}

// alertSight is the sight of the caller over the alerts of a KG.
func (s *Service) alertSight(ctx context.Context, req Request) (alert.Sight, *Problem) {
	sc, p := s.ObserveScope(ctx, req)
	if p != nil {
		return nil, p
	}
	return s.Observe.Sight(ctx, sc), nil
}

// AlertList gives the issues of a KG that the caller sees.
func (s *Service) AlertList(ctx context.Context, req Request) (alert.List, *Problem) {
	if p := s.ReadyAlerts(); p != nil {
		return alert.List{}, p
	}
	sight, p := s.alertSight(ctx, req)
	if p != nil {
		return alert.List{}, p
	}
	kg, err := s.Observe.KG(ctx, req.KG)
	if err != nil {
		return alert.List{}, s.observeProblem(req, err, "kg")
	}
	l, err := s.Alerts.Issues(ctx, kg.ID.String(), sight)
	if err != nil {
		return l, s.Refuse(req, err)
	}
	return l, nil
}

// issueSight finds the issue and judges what the caller sees of its KG. An issue that is not there, a KG the caller does not see and a root cause it does not
// see are all the same answer: there is no such alert.
func (s *Service) issueSight(ctx context.Context, subject access.Subject, trace, id string) (alert.Issue, alert.Sight, *Problem) {
	if p := s.ReadyAlerts(); p != nil {
		return alert.Issue{}, nil, p
	}
	req := Request{Subject: subject, Trace: trace, Object: id}
	is, found, err := s.Alerts.Find(ctx, id)
	if err != nil {
		return is, nil, s.Refuse(req, err)
	}
	if !found {
		return is, nil, NotFound("alert", id)
	}
	req.KG = is.KG
	sight, p := s.alertSight(ctx, req)
	if p != nil {
		return is, nil, NotFound("alert", id)
	}
	return is, sight, nil
}

// AlertGet gives one issue the caller sees with its history.
func (s *Service) AlertGet(ctx context.Context, subject access.Subject, trace, id string) (alert.Detail, *Problem) {
	_, sight, p := s.issueSight(ctx, subject, trace, id)
	if p != nil {
		return alert.Detail{}, p
	}
	d, found, err := s.Alerts.Get(ctx, id, sight)
	if err != nil {
		return d, s.Refuse(Request{Subject: subject, Trace: trace, Object: id}, err)
	}
	if !found {
		return d, NotFound("alert", id)
	}
	return d, nil
}

// AlertAcknowledge marks the open occurrence of an issue as taken by the subject. It says whether it changed anything.
func (s *Service) AlertAcknowledge(ctx context.Context, subject access.Subject, trace, id string) (alert.Occurrence, bool, *Problem) {
	_, sight, p := s.issueSight(ctx, subject, trace, id)
	if p != nil {
		return alert.Occurrence{}, false, p
	}
	occ, changed, found, err := s.Alerts.Acknowledge(ctx, id, subject.ID, sight)
	switch {
	case alert.IsNotOpen(err):
		return occ, false, &Problem{Code: "conflict.state", Params: map[string]any{"resource": "alert", "id": id, "state": "resolved"}}
	case err != nil:
		return occ, false, s.Refuse(Request{Subject: subject, Trace: trace, Object: id}, err)
	case !found:
		return occ, false, NotFound("alert", id)
	}
	return occ, changed, nil
}

// AlertSilence holds an issue back from the hand-over until the time.
func (s *Service) AlertSilence(ctx context.Context, subject access.Subject, trace, id string, until time.Time, reason string) (alert.Silence, *Problem) {
	_, sight, p := s.issueSight(ctx, subject, trace, id)
	if p != nil {
		return alert.Silence{}, p
	}
	sl, found, err := s.Alerts.SetSilence(ctx, id, subject.ID, until, reason, sight)
	switch {
	case err != nil:
		return sl, s.Refuse(Request{Subject: subject, Trace: trace, Object: id}, err)
	case !found:
		return sl, NotFound("alert", id)
	}
	return sl, nil
}

// AlertEndSilence lets an issue be handed over again. It says whether a silence held it.
func (s *Service) AlertEndSilence(ctx context.Context, subject access.Subject, trace, id string) (bool, *Problem) {
	_, sight, p := s.issueSight(ctx, subject, trace, id)
	if p != nil {
		return false, p
	}
	ended, found, err := s.Alerts.EndSilence(ctx, id, subject.ID, sight)
	switch {
	case err != nil:
		return false, s.Refuse(Request{Subject: subject, Trace: trace, Object: id}, err)
	case !found:
		return false, NotFound("alert", id)
	}
	return ended, nil
}

// AlertRules gives the rules in force.
func (s *Service) AlertRules(ctx context.Context, req Request) ([]alert.Rule, *Problem) {
	if p := s.ReadyAlerts(); p != nil {
		return nil, p
	}
	rules, err := s.Alerts.Rules(ctx)
	if err != nil {
		return nil, s.Refuse(req, err)
	}
	return rules, nil
}

// AlertHeartbeat says whether the way alerts go is well.
func (s *Service) AlertHeartbeat(ctx context.Context, req Request) (alert.Heartbeat, *Problem) {
	if p := s.ReadyAlerts(); p != nil {
		return alert.Heartbeat{}, p
	}
	h, err := s.Alerts.Heartbeat(ctx)
	if err != nil {
		return h, s.Refuse(req, err)
	}
	return h, nil
}

// AlertSeen says whether the caller sees the root cause of an alert in a KG: what the events of the alerts are judged by. A root cause whose id cannot be
// told (none is in the event) is seen by a caller that is told the number of what is hidden from it, and by no other.
func (s *Service) AlertSeen(ctx context.Context, subject access.Subject, kg, kind, id string) bool {
	if s.ReadyAlerts() != nil {
		return false
	}
	sight, p := s.alertSight(ctx, Request{Subject: subject, KG: kg})
	if p != nil {
		return false
	}
	if id == "" {
		return sight.Exact()
	}
	return sight.Sees(kind, id)
}
