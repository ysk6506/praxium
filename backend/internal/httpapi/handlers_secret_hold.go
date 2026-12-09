package httpapi

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The operator's actions on a secret that may have leaked (REQ-217, ADR-0194 10): stop at once every source that uses it, and let them go again when the
// secret is changed. Going back to the version before is retiring the new one (versions/{n}:retire), which exists. No value is in any answer.

// SecretReferrers is what a secret service may also give: the ids of the sources of the head of the definitions that name the secret.
type SecretReferrers interface {
	Referrers(ctx context.Context, id string) ([]string, error)
}

// SourceHolds keeps the sources that must not start a run, for the secret that put them on hold. It is kept so that a restart does not let them go.
type SourceHolds interface {
	// Hold puts the sources on hold for the secret.
	Hold(ctx context.Context, by access.Subject, secretID string, sources []string, reason string) error
	// Release lets go the sources that the secret put on hold and says which they were. A source that another secret holds stays held.
	Release(ctx context.Context, by access.Subject, secretID string) ([]string, error)
	// HeldBy says which sources the secret holds.
	HeldBy(ctx context.Context, secretID string) ([]string, error)
}

func secretHoldRoutes() []routeSpec {
	return []routeSpec{
		{method: "POST", path: "/v1/secrets/{secret_id}:hold-sources", roles: secretWriters, handle: (*call).holdSecretSources, mux: "/v1/secrets/{secret_action}"},
		{method: "POST", path: "/v1/secrets/{secret_id}:release-sources", roles: secretWriters, handle: (*call).releaseSecretSources, mux: "/v1/secrets/{secret_action}"},
	}
}

// secretAction reads the id of `{id}:verb` and finds what the actions of a secret need.
func (c *call) secretAction(verb string) (id string, svc SecretAdmin, holds SourceHolds, ok bool) {
	if svc, ok = c.secretService(); !ok {
		return "", nil, nil, false
	}
	if c.s.holds == nil {
		c.fail("server.unavailable", map[string]any{"reason": "holds_not_kept"})
		return "", nil, nil, false
	}
	if id, ok = c.actionID("secret_action", verb); !ok {
		return "", nil, nil, false
	}
	return id, svc, c.s.holds, true
}

type holdBody struct {
	Reason string `json:"reason"`
}

// holdSecretSources serves POST /v1/secrets/{secret_id}:hold-sources.
func (c *call) holdSecretSources() {
	id, svc, holds, ok := c.secretAction("hold-sources")
	if !ok {
		return
	}
	var body holdBody
	if !c.readIdempotent(&body) {
		return
	}
	if len(body.Reason) > 256 {
		c.fail("invalid_input.field", nil, field("/reason", "invalid_input.field_format", map[string]any{"expected": "at most 256 characters"}))
		return
	}
	if _, err := svc.Get(c.r.Context(), id); err != nil {
		c.secretError(err, id)
		return
	}
	refs, ok := svc.(SecretReferrers)
	if !ok {
		c.fail("server.unavailable", map[string]any{"reason": "sources_not_listed"})
		return
	}
	sources, err := refs.Referrers(c.r.Context(), id)
	if err != nil {
		c.secretError(err, id)
		return
	}
	if err := holds.Hold(c.r.Context(), c.subject, id, sources, body.Reason); err != nil {
		c.s.log.Error("sources could not be put on hold", "secret_id", id, "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	ended := c.endRunsOf(sources)
	c.audit(access.ActionSecretSourcesHeld, "secret_id", id, "sources", nonNilStrings(sources), "cancel_asked_runs", ended)
	c.ok(map[string]any{"secret_id": id, "sources": nonNilStrings(sources), "held": true, "cancel_asked_runs": ended}, nil)
}

// endRunsOf asks the runs that go on for the sources to end, and says how many it asked.
func (c *call) endRunsOf(sources []string) int {
	if c.s.ingest == nil {
		return 0
	}
	asked := 0
	for _, src := range sources {
		page, err := c.s.ingest.List(c.r.Context(), ingestsvc.Filter{Source: src})
		if err != nil {
			c.s.log.Warn("the runs of a source on hold could not be listed", "source_id", src, "trace_id", c.trace)
			continue
		}
		for _, run := range page.Runs {
			if run.EndedAt.IsZero() && c.s.ingest.Cancel(c.r.Context(), run.ID) == nil {
				asked++
			}
		}
	}
	return asked
}

// releaseSecretSources serves POST /v1/secrets/{secret_id}:release-sources.
func (c *call) releaseSecretSources() {
	id, svc, holds, ok := c.secretAction("release-sources")
	if !ok {
		return
	}
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	if _, err := svc.Get(c.r.Context(), id); err != nil {
		c.secretError(err, id)
		return
	}
	freed, err := holds.Release(c.r.Context(), c.subject, id)
	if err != nil {
		c.s.log.Error("sources could not be released", "secret_id", id, "error", err.Error(), "trace_id", c.trace)
		c.fail("server.unavailable", nil)
		return
	}
	c.audit(access.ActionSecretSourcesFreed, "secret_id", id, "sources", nonNilStrings(freed))
	c.ok(map[string]any{"secret_id": id, "sources": nonNilStrings(freed), "held": false}, nil)
}

// The rotation of a secret (REQ-213): a version that is older than the days the server is set to is overdue, and one that is within the warning of
// becoming so is due soon. The age is the age of the version in use; a new version is the rotation.
const rotationWarning = 14 * 24 * time.Hour

// rotationOf says where the version in use of a secret stands. days is zero when the server does not watch the age.
func rotationOf(m SecretInfo, days int, now time.Time) map[string]any {
	if days <= 0 || m.Version == 0 {
		return map[string]any{"state": "not_watched", "due_at": nil}
	}
	var since time.Time
	for _, v := range m.Versions {
		if v.Version == m.Version {
			since = v.CreatedAt
		}
	}
	if since.IsZero() {
		return map[string]any{"state": "not_watched", "due_at": nil}
	}
	due := since.AddDate(0, 0, days)
	state := "ok"
	switch {
	case !now.Before(due):
		state = "overdue"
	case due.Sub(now) <= rotationWarning:
		state = "due_soon"
	}
	return map[string]any{"state": state, "due_at": timeText(due)}
}

// RotationState says where the version in use of a secret stands, for the sweep that writes the due ones to the audit record: the state is ok,
// due_soon, overdue or not_watched, and due is zero when the secret is not watched.
func RotationState(m SecretInfo, days int, now time.Time) (state string, due time.Time) {
	r := rotationOf(m, days, now)
	state, _ = r["state"].(string)
	if text, ok := r["due_at"].(string); ok {
		due, _ = time.Parse(time.RFC3339, text)
	}
	return state, due
}
