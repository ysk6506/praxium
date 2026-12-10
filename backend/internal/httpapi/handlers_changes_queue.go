package httpapi

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// The server merges the queue itself (REQ-221, ADR-0195). A proposal that is approved waits in the merge queue; with the setting auto_merge the server takes the
// proposals in the order of the queue and merges each one that is ready: no proposal ahead of it changes the same items, its base is not stale, the risk it has now is
// met by the approvals it holds, and a change that breaks compatibility has its migration. What is not ready waits, with the reason, for the next turn; nothing is
// refused for good here. The merge is the same step a person takes, with the same check, and it is put down to the system, not to a person. An emergency revert is
// merged by a person only.

// QueueDrain is what a turn of the server over the merge queue did: the proposals it merged, and for each one that waits why.
type QueueDrain struct {
	Merged []string
	Waits  map[string]string
}

// systemActor is who the server merges as.
var systemActor = definitions.Actor{ID: "system", Kind: definitions.ActorAgent}

// DefaultMergeQueueTick is how often the server looks over the merge queue when auto_merge is on.
const DefaultMergeQueueTick = 30 * time.Second

// kickQueue asks the loop of the server to look over the queue now (after an approval).
func (s *Server) kickQueue() {
	if !s.autoMerge {
		return
	}
	select {
	case s.queueKick <- struct{}{}:
	default:
	}
}

// runMergeQueue looks over the merge queue when asked and every tick until ctx ends.
func (s *Server) runMergeQueue(ctx context.Context) {
	t := time.NewTicker(DefaultMergeQueueTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.queueKick:
		}
		out, err := s.DrainMergeQueue(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			s.log.Warn("the server could not look over the merge queue", "error", err.Error())
		case len(out.Merged) > 0:
			s.log.Info("the server merged proposals of the queue", "proposals", out.Merged)
		}
	}
}

// DrainMergeQueue merges the approved proposals that are ready, one at a time in the order of the queue, and gives what it merged and what waits.
func (s *Server) DrainMergeQueue(ctx context.Context) (QueueDrain, error) {
	out := QueueDrain{Waits: map[string]string{}}
	if s.changes == nil {
		return out, nil
	}
	ch, release, err := s.changes.Open(ctx, true)
	if err != nil {
		return out, err
	}
	defer release()
	s.observeDefinitions(ch.Svc)
	for {
		q, err := ch.Svc.MergeQueue(ctx)
		if err != nil {
			return out, err
		}
		progressed := false
		for _, e := range q {
			id := e.Proposal.ID
			if reason := s.queueHold(e); reason != "" {
				out.Waits[id] = reason
				continue
			}
			reason, merged := s.mergeReady(ctx, ch, e.Proposal)
			if !merged {
				out.Waits[id] = reason
				continue
			}
			delete(out.Waits, id)
			out.Merged = append(out.Merged, id)
			progressed = true
			break // the queue is read again: what waited for this one is ready now
		}
		if !progressed {
			return out, nil
		}
	}
}

// queueHold is why an entry of the queue is not taken now, or empty.
func (s *Server) queueHold(e definitions.QueueEntry) string {
	switch {
	case e.Proposal.Emergency != "":
		return "emergency_by_person"
	case len(e.WaitsFor) > 0:
		return "queue_order"
	case e.Stale:
		return "stale"
	}
	return ""
}

// mergeReady merges one proposal the way the merge route does. A reason says why it was not merged.
func (s *Server) mergeReady(ctx context.Context, ch *DefinitionChanges, p definitions.Proposal) (string, bool) {
	in := definitions.MergeInput{ProposalID: p.ID, Actor: systemActor, Check: ch.Check, Solo: s.soloApproval}
	if ch.Baseline != nil {
		in.Baseline = ch.Baseline()
	}
	grade := ""
	ans, has, _, err := s.dryRunOf(ctx, ch, p, "", false)
	if err != nil {
		return "dry_run_failed", false
	}
	if has {
		need := ans.DryRun.Risk.Need
		in.Need = &need
		grade = string(ans.DryRun.Risk.Grade)
		if ans.Migration.Required && !ans.Migration.Declared {
			return "migration_required", false
		}
	}
	res, err := ch.Svc.Merge(ctx, in)
	if err != nil {
		s.log.Debug("the server did not merge a proposal of the queue", "proposal", p.ID, "error", err.Error())
		return mergeRefusal(err), false
	}
	s.log.Info("audit", "audit", true, "event", "definition_merged", "actor", systemActor.ID, "actor_kind", string(systemActor.Kind), "proposal_id", p.ID)
	s.noteMerged(ctx, ch, res, grade, "")
	return "", true
}

// QueueWaits lists the reasons in the order of the proposals, for a log line.
func (d QueueDrain) QueueWaits() []string {
	out := make([]string, 0, len(d.Waits))
	for id, why := range d.Waits {
		out = append(out, id+": "+why)
	}
	sort.Strings(out)
	return out
}

// mergeRefusal is the word for why a merge was refused, the one the merge route gives as a blocker.
func mergeRefusal(err error) string {
	var (
		stale    *definitions.StaleError
		conflict *definitions.ConflictError
		checked  *definitions.CheckFailedError
		approval *definitions.ApprovalError
	)
	switch {
	case errors.As(err, &stale):
		return "stale"
	case errors.As(err, &conflict):
		return "conflicts"
	case errors.As(err, &checked):
		return "check_failed"
	case errors.As(err, &approval):
		return "approvals_missing"
	}
	return "refused"
}
