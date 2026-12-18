package main

import (
	"context"
	"fmt"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// What keeps an administrator's work on a KG out of a run, and a run out of it (ADR-0254): the checks the routes and the actions they list are judged by.

// openRuns says the number of a run of the KG that is not over, or 0.
func (g *kgDesk) openRuns(ctx context.Context, kg graph.KGID) (ingestsvc.RunID, error) {
	return ingestsvc.RunWithOtherSet(ctx, g.rec, kg, kernel.HashBytes([]byte("kg admin")), 0)
}

// KGBusy says whether an administrator is working on the KG so that no run is written into it now: a move to the hash key goes on, or the deletion has begun. A start of a
// run is refused with the reason (ingestsvc.Config.KGBusy).
func (g *kgDesk) KGBusy(ctx context.Context, kg graph.KGID) (string, error) {
	jobs, err := g.rec.ListRekeyJobs(ctx, kg, 0, 1)
	if err != nil {
		return "", err
	}
	if len(jobs) == 1 && jobs[0].State == pgingest.RekeyRunning {
		return ingestsvc.BusyRekey, nil
	}
	d, found, err := g.rec.OpenDeletionOf(ctx, kg)
	if err != nil {
		return "", err
	}
	if found && d.State == pgingest.DeletionDeleting {
		return ingestsvc.BusyDeleting, nil
	}
	return "", nil
}

// openRunFix is the way out of a refusal for a run of the KG that is not over: end the run named, or wait for it, then do again what was refused.
func openRunFix(no ingestsvc.RunID, again string) string {
	ref := kernel.RunRef(no)
	return fmt.Sprintf("Cancel the run with POST /v1/sync-runs/%s:cancel (or :discard when it waits for review), or wait until it ends (GET /v1/sync-runs/%s), then %s.", ref, ref, again)
}

// DeleteRefusal is why the request to delete the KG is refused now: it has a run that is not over (cancel the runs first), or a request to delete it that is not over.
func (g *kgDesk) DeleteRefusal(ctx context.Context, kg graph.KG) error {
	if no, err := g.openRuns(ctx, kg.ID); err != nil {
		return err
	} else if no != 0 {
		return httpapi.NewFixedConflict(openRunFix(no, "ask for the deletion again"),
			"run %s of KG %s is not over: cancel the runs of the KG, then ask for the deletion", kernel.RunRef(no), kg.Name)
	}
	if d, found, err := g.rec.OpenDeletionOf(ctx, kg.ID); err != nil {
		return err
	} else if found {
		return kernel.Errorf(kernel.CodeConflict, "the KG %s has the request %s to delete it, which is not over: approve it or cancel it first", kg.Name, kernel.DeletionRef(d.No))
	}
	return nil
}

// ApprovalRefusal refuses the approval that would start the deletion of a KG that has a run which is not over: the run is cancelled, or ends, and the approval is given again.
func (g *kgDesk) ApprovalRefusal(ctx context.Context, no int64) error {
	d, err := g.rec.ReadDeletionRequest(ctx, no)
	if err != nil {
		return err
	}
	open, err := g.openRuns(ctx, d.KG)
	if err != nil {
		return err
	}
	if open != 0 {
		return httpapi.NewFixedConflict(openRunFix(open, "approve the deletion again"),
			"run %s of KG %s is not over, so the deletion is not approved now: cancel the runs of the KG (POST /v1/sync-runs/%s:cancel) or wait for them to end, then approve again", kernel.RunRef(open), d.KGName, kernel.RunRef(open))
	}
	if busy, err := g.KGBusy(ctx, d.KG); err != nil {
		return err
	} else if busy == ingestsvc.BusyRekey {
		return kernel.Errorf(kernel.CodeConflict, "the KG %s is being moved to the hash key of the installation, so the deletion is not approved now: wait for the job to end or stop it (POST /v1/kgs/%s/rekeys/{rekey_id}:cancel), then approve again", d.KGName, d.KGName)
	}
	return nil
}

// RekeyRefusal is why the job that moves the KG to the hash key is refused now: it has a run that is not over (its run hashes with the key it began with), a job that runs, or
// a deletion that has begun.
func (g *kgDesk) RekeyRefusal(ctx context.Context, kg graph.KG) error {
	if no, err := g.openRuns(ctx, kg.ID); err != nil {
		return err
	} else if no != 0 {
		return httpapi.NewFixedConflict(openRunFix(no, "start the move again"),
			"run %s of KG %s is not over: stop the runs of the KG (and the sources that start them), then move it", kernel.RunRef(no), kg.Name)
	}
	busy, err := g.KGBusy(ctx, kg.ID)
	switch {
	case err != nil:
		return err
	case busy == ingestsvc.BusyRekey:
		return kernel.Errorf(kernel.CodeConflict, "the KG %s is being moved to the hash key already: follow the job (GET /v1/kgs/%s/rekeys), or stop it first", kg.Name, kg.Name)
	case busy != "":
		return kernel.Errorf(kernel.CodeConflict, "the KG %s is being deleted, so it is not moved", kg.Name)
	}
	return nil
}
