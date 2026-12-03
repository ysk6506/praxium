package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// definitionSetRow is one set of "definitions history". Restores is the set a revert brought back (0 for another origin).
type definitionSetRow struct {
	Set        int64  `json:"set"`
	Hash       string `json:"hash"`
	Origin     string `json:"origin"`
	ProposalID string `json:"proposal_id"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  string `json:"created_at"`
	Message    string `json:"message"`
	Restores   int64  `json:"restores,omitempty"`
}

// definitionsHistory is `praxium definitions history`.
func definitionsHistory(f definitionsFlags, out io.Writer, w wiring) error {
	st, err := openModelState(f.dataDir, true, w.deps)
	if err != nil {
		return err
	}
	limit := f.limit
	if limit < 1 {
		limit = 20
	}
	ctx := context.Background()
	sets, err := st.svc.History(ctx, 0, limit)
	if err != nil {
		return err
	}
	rows := make([]definitionSetRow, 0, len(sets))
	for _, s := range sets {
		row := definitionSetRow{Set: s.No, Hash: s.Hash, Origin: string(s.Origin), ProposalID: s.ProposalID, CreatedBy: s.CreatedBy,
			CreatedAt: s.CreatedAt.UTC().Format(time.RFC3339), Message: s.Message}
		if row.Restores, err = restoredSet(ctx, st.svc, s); err != nil {
			return err
		}
		rows = append(rows, row)
	}
	if f.asJSON {
		return printJSON(out, rows)
	}
	printDefinitionSets(out, rows)
	return nil
}

// restoredSet is the set a restore brought back, which its branch keeps; 0 for a set of another origin or one made
// without a proposal.
func restoredSet(ctx context.Context, svc *definitions.Service, s definitions.Set) (int64, error) {
	if s.Origin != definitions.OriginRestore || s.ProposalID == "" {
		return 0, nil
	}
	p, err := svc.Proposal(ctx, s.ProposalID)
	if err != nil {
		return 0, err
	}
	b, err := svc.Branch(ctx, p.BranchID)
	if err != nil {
		return 0, err
	}
	return b.RestoresSetNo, nil
}

func printDefinitionSets(out io.Writer, rows []definitionSetRow) {
	if len(rows) == 0 {
		fmt.Fprintln(out, "no definitions are stored yet")
		return
	}
	for _, r := range rows {
		proposal := r.ProposalID
		if proposal == "" {
			proposal = "-"
		}
		line := fmt.Sprintf("D-%-4d %s  %s  %-9s %-10s %s  %s", r.Set, r.CreatedAt, short(r.Hash), r.Origin, proposal, r.CreatedBy, r.Message)
		if r.Restores > 0 {
			line += fmt.Sprintf("  (brings back D-%d)", r.Restores)
		}
		fmt.Fprintln(out, line)
	}
}
