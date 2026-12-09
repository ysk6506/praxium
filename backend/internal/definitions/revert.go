package definitions

import (
	"context"
	"fmt"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Impact is one thing the main line holds that a revert would break (REQ-129): an item that uses what the revert takes
// away or changes back.
type Impact struct {
	ItemID  string `json:"item_id,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ImpactFunc finds what the changes of a revert would break in the head. head is the items of the main line and
// entries the changes the revert makes; the caller knows what an item means, the unit does not.
type ImpactFunc func(ctx context.Context, head []ResolvedItem, entries []BranchEntry) []Impact

// ImpactBlockedError is the refusal of a revert that would break what is used; the findings are shown.
type ImpactBlockedError struct {
	Impacts []Impact
	err     *kernel.Error
}

// Error implements error.
func (e *ImpactBlockedError) Error() string { return e.err.Error() }

// Unwrap gives the kernel error that carries the code (conflict).
func (e *ImpactBlockedError) Unwrap() error { return e.err }

// RevertInput asks for the content of an earlier set to come back as a new change (a revert goes forward).
type RevertInput struct {
	RestoreInput
	// Impact, when given, finds what the revert would break.
	Impact ImpactFunc
	// Emergency, when not empty, is why the revert goes ahead although it breaks something; the reason is kept on the
	// proposal and its approval is marked. Who may say it is the caller's rule (the admin).
	Emergency string
	// DryRun works out the changes and the impact and writes nothing.
	DryRun bool
}

// RevertResult is what a revert did or, in a dry run, would do.
type RevertResult struct {
	Entries  []BranchEntry
	Impacts  []Impact
	Branch   Branch
	Proposal Proposal
}

// impactOf asks what the changes of a revert would break in the head; no function finds nothing.
func (s *Service) impactOf(ctx context.Context, find ImpactFunc, entries []BranchEntry) ([]Impact, error) {
	if find == nil {
		return []Impact{}, nil
	}
	head, _, err := s.loadHead(ctx)
	if err != nil {
		return nil, err
	}
	items, err := s.resolve(ctx, headEntries(head))
	if err != nil {
		return nil, err
	}
	found := find(ctx, items, entries)
	if found == nil {
		found = []Impact{}
	}
	return found, nil
}

// Revert opens a restore branch like Restore, after it has looked for what the revert would break. A revert that
// breaks something is refused with the findings (ImpactBlockedError) unless an emergency reason is given; a dry run
// gives the findings and writes nothing.
func (s *Service) Revert(ctx context.Context, in RevertInput) (RevertResult, error) {
	entries, err := s.RestoreEntries(ctx, in.RestoreInput)
	if err != nil {
		return RevertResult{}, err
	}
	res := RevertResult{Entries: entries, Impacts: []Impact{}}
	if len(entries) == 0 {
		if in.DryRun {
			return res, nil
		}
		return res, ErrNothingToRestore
	}
	if res.Impacts, err = s.impactOf(ctx, in.Impact, entries); err != nil {
		return RevertResult{}, err
	}
	if in.DryRun {
		return res, nil
	}
	if len(res.Impacts) > 0 && strings.TrimSpace(in.Emergency) == "" {
		return res, &ImpactBlockedError{Impacts: res.Impacts, err: kernel.Errorf(kernel.CodeConflict,
			"the revert to D-%d would break %d thing(s) in use: %s; nothing was opened", in.SetNo, len(res.Impacts), res.Impacts[0].Message)}
	}
	title, name, summary := in.Title, in.Name, in.Summary
	if title == "" {
		title = fmt.Sprintf("Restore D-%d", in.SetNo)
	}
	if name == "" {
		name = fmt.Sprintf("restore-D-%d", in.SetNo)
	}
	emergency := strings.TrimSpace(in.Emergency)
	if emergency != "" {
		if err := s.checkText("an emergency reason", emergency, s.limits.MaxMessageLen, "max_message_len", false); err != nil {
			return res, err
		}
	}
	res.Branch, res.Proposal, err = s.openBranch(ctx, openBranch{name: name, title: title, summary: summary, origin: OriginRestore,
		actor: in.Actor, entries: entries, restores: in.SetNo, emergency: emergency})
	return res, err
}
