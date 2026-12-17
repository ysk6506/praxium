package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The desk of the life of a KG (ADR-0254): making an empty KG, the request to delete a KG and the job that moves a KG to the hash key of the installation. The
// records are in the database of the KGs (pgingest, migration 0036); the work is the one the command line does (moveKG) and the one of the store (DeleteKG).

type kgDesk struct {
	cat   graph.Store
	rec   *pgingest.Store
	keys  *hashKeys
	reg   func() *model.Registry
	set   func() kernel.Hash
	clock kernel.Clock
	ids   kernel.IDGenerator
	log   *slog.Logger
	owner string
	base  context.Context
	cp    *falkorCopy
	// the state of the jobs this server runs
	mu      sync.Mutex
	cancels map[int64]context.CancelFunc
	wg      sync.WaitGroup
}

var _ httpapi.KGAdmin = (*kgDesk)(nil)

// kgDeleter is the part of the store that deletes a KG in steps (ADR-0125).
type kgDeleter interface {
	DeleteKG(ctx context.Context, kg graph.KGID) error
}

// serveKGAdmin makes the desk of a server over a PostgreSQL store, and takes up what a server that stopped left: the jobs it ran are failed and the deletions it
// began are ended. Any other store keeps no record of it and gets none. The function it gives waits for the work in the background.
func serveKGAdmin(ctx context.Context, p serverPlan, d wiring, addr net.Addr, on servedStore) (*kgDesk, func(), error) {
	if p.opts.store != storePostgres || on.graphs == nil {
		return nil, func() {}, nil
	}
	rec := on.graphs.rec
	owner, err := instanceName(p.opts.sources.instance, d, addr)
	if err != nil {
		return nil, func() {}, err
	}
	g := &kgDesk{cat: on.store, rec: rec, keys: newHashKeys(rec, on.store, p.opts.sources.hashKeyFile, d, on.log), reg: func() *model.Registry { return servedRegistry(on) },
		set: on.graphs.set, clock: d.clock, ids: d.ids, log: on.log, owner: owner, base: ctx, cp: on.graphs.cp, cancels: map[int64]context.CancelFunc{}}
	if _, err := rec.FailOwnRekeyJobs(ctx, owner, d.clock.Now()); err != nil {
		return nil, func() {}, err
	}
	g.resumeDeletions(ctx)
	return g, func() {
		g.mu.Lock()
		for _, cancel := range g.cancels {
			cancel()
		}
		g.mu.Unlock()
		g.wg.Wait()
	}, nil
}

// offer gives the routes the desk; a server that has none leaves them to say so.
func (g *kgDesk) offer(cfg *httpapi.Config) {
	if g != nil {
		cfg.KGAdmin = g
	}
}

// CreateKG makes an empty KG with the definitions the server holds. A KG that has no row gets the key of the installation from the first row.
func (g *kgDesk) CreateKG(ctx context.Context, in httpapi.KGCreate) (graph.KG, error) {
	id, err := kernel.NewID[graph.KGKind](g.ids, "kg")
	if err != nil {
		return graph.KG{}, err
	}
	kg, err := g.cat.CreateKG(ctx, graph.KG{ID: id, Name: in.Name, Role: in.Role, State: graph.StateBuilding, DefinitionSetHash: g.set(), CreatedAt: g.clock.Now()})
	if err != nil {
		return graph.KG{}, err
	}
	if _, err := g.keys.start(ctx, kg.ID); err != nil {
		return graph.KG{}, kernel.Wrap(kernel.CodeOf(err), err, "the KG "+kg.Name+" is made but has no hash key yet; ask for a hash key move (POST /v1/kgs/"+kg.Name+"/rekeys)")
	}
	return kg, nil
}

// HashKey says the generation of the key of the KG and whether it should move.
func (g *kgDesk) HashKey(ctx context.Context, kg graph.KGID) (httpapi.KGHashKey, error) {
	st, err := g.rec.HashKeyOf(ctx, kg)
	if err != nil {
		return httpapi.KGHashKey{}, err
	}
	out := httpapi.KGHashKey{Generation: st.Gen}
	if st.Gen == graph.HashKeyLegacy {
		head, err := g.cat.Head(ctx, kg)
		if err != nil {
			return out, err
		}
		out.NeedsRekey = head.AppliedSeq > 0
	}
	return out, nil
}

func deletionOf(d pgingest.DeletionRequest) httpapi.KGDeletion {
	out := httpapi.KGDeletion{No: d.No, KG: d.KG.String(), KGName: d.KGName, State: d.State, RequestedBy: d.RequestedBy, Reason: d.Reason, RequestedAt: d.RequestedAt,
		ContentHash: d.ContentHash, Solo: d.Solo, ErrorCode: d.ErrorCode, ErrorText: d.ErrorText}
	_ = json.Unmarshal(d.Approvals, &out.Approvals)
	if !d.EndedAt.IsZero() {
		t := d.EndedAt
		out.EndedAt = &t
	}
	return out
}

// openRuns says the number of a run of the KG that is not over, or 0.
func (g *kgDesk) openRuns(ctx context.Context, kg graph.KGID) (ingestsvc.RunID, error) {
	return ingestsvc.RunWithOtherSet(ctx, g.rec, kg, kernel.HashBytes([]byte("kg admin")), 0)
}

// RequestDeletion keeps the request. A KG that has a run going on is not asked for: stop the run first.
func (g *kgDesk) RequestDeletion(ctx context.Context, kg graph.KG, by, reason string) (httpapi.KGDeletion, error) {
	if no, err := g.openRuns(ctx, kg.ID); err != nil {
		return httpapi.KGDeletion{}, err
	} else if no != 0 {
		return httpapi.KGDeletion{}, kernel.Errorf(kernel.CodeConflict, "run %s of KG %s is not over: cancel the runs of the KG, then ask for the deletion", kernel.RunRef(no), kg.Name)
	}
	d, err := g.rec.OpenDeletionRequest(ctx, pgingest.DeletionAsk{KG: kg.ID, Name: kg.Name, By: by, Reason: reason, ContentHash: httpapi.DeletionContentHash(kg.ID.String(), kg.Name)}, g.clock.Now())
	return deletionOf(d), err
}

func (g *kgDesk) OpenDeletion(ctx context.Context, kg graph.KGID) (httpapi.KGDeletion, bool, error) {
	d, found, err := g.rec.OpenDeletionOf(ctx, kg)
	return deletionOf(d), found, err
}

func (g *kgDesk) Deletion(ctx context.Context, no int64) (httpapi.KGDeletion, error) {
	d, err := g.rec.ReadDeletionRequest(ctx, no)
	return deletionOf(d), err
}

func (g *kgDesk) Deletions(ctx context.Context, state string, before int64, limit int) ([]httpapi.KGDeletion, error) {
	all, err := g.rec.ListDeletionRequests(ctx, state, before, limit)
	out := make([]httpapi.KGDeletion, len(all))
	for i, d := range all {
		out[i] = deletionOf(d)
	}
	return out, err
}

// ApproveDeletion keeps the approvals; the one that meets the need starts the deletion in the background.
func (g *kgDesk) ApproveDeletion(ctx context.Context, no int64, approvals []definitions.Approval, solo, execute bool) (httpapi.KGDeletion, error) {
	raw, err := json.Marshal(approvals)
	if err != nil {
		return httpapi.KGDeletion{}, err
	}
	to := pgingest.DeletionAwaiting
	if execute {
		to = pgingest.DeletionDeleting
	}
	if err := g.rec.MoveDeletion(ctx, pgingest.DeletionMove{No: no, From: pgingest.DeletionAwaiting, To: to, Approvals: raw, Solo: solo}, g.clock.Now()); err != nil {
		return httpapi.KGDeletion{}, err
	}
	d, err := g.Deletion(ctx, no)
	if err == nil && execute {
		g.startDeletion(d)
	}
	return d, err
}

func (g *kgDesk) CancelDeletion(ctx context.Context, no int64) (httpapi.KGDeletion, error) {
	d, err := g.rec.ReadDeletionRequest(ctx, no)
	if err != nil {
		return httpapi.KGDeletion{}, err
	}
	if err := g.rec.MoveDeletion(ctx, pgingest.DeletionMove{No: no, From: pgingest.DeletionAwaiting, To: pgingest.DeletionCanceled, Approvals: d.Approvals, Solo: d.Solo, End: &pgingest.DeletionEnd{}}, g.clock.Now()); err != nil {
		return httpapi.KGDeletion{}, err
	}
	return g.Deletion(ctx, no)
}

// startDeletion deletes the KG of a request that is approved, in the background; the request says where it is.
func (g *kgDesk) startDeletion(d httpapi.KGDeletion) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		g.deleteKG(g.base, d)
	}()
}

// deleteKG is the work of an approved deletion: the copy in a graph store goes, then the KG, in the steps the store takes (ADR-0125). A failure is kept in the
// request and the log; the request is in the state deleting, so the next start of a server takes it up again.
func (g *kgDesk) deleteKG(ctx context.Context, d httpapi.KGDeletion) {
	del, ok := g.cat.(kgDeleter)
	if !ok {
		g.endDeletion(ctx, d, &pgingest.DeletionEnd{Code: "server.unavailable", Text: "the store of the KGs cannot delete a KG"})
		return
	}
	kg, err := kernel.ParseID[graph.KGKind](d.KG)
	if err != nil {
		g.endDeletion(ctx, d, &pgingest.DeletionEnd{Code: "server.unavailable", Text: "the id of the KG is not valid"})
		return
	}
	if no, err := g.openRuns(ctx, kg); err == nil && no != 0 {
		g.endDeletion(ctx, d, &pgingest.DeletionEnd{Code: "conflict.state_not_allowed", Text: "run " + kernel.RunRef(no) + " is not over: cancel the runs of the KG and ask again"})
		return
	}
	if row, err := g.cat.GetKG(ctx, d.KG); err == nil && g.cp != nil {
		if err := g.cp.drop(ctx, row); err != nil && g.log != nil {
			g.log.Warn("praxium could not remove the copy of a deleted KG from the graph store", slog.String("kg", d.KG), slog.String("cause", ingest.CauseText(err)))
		}
	}
	err = del.DeleteKG(ctx, kg)
	if err != nil && kernel.CodeOf(err) != graph.CodeKGNotFound {
		g.endDeletion(ctx, d, &pgingest.DeletionEnd{Code: string(kernel.CodeOf(err)), Text: ingest.CauseText(err)})
		return
	}
	g.endDeletion(ctx, d, nil)
}

func (g *kgDesk) endDeletion(ctx context.Context, d httpapi.KGDeletion, failed *pgingest.DeletionEnd) {
	to, end := pgingest.DeletionDeleted, &pgingest.DeletionEnd{}
	if failed != nil {
		to, end = pgingest.DeletionFailed, failed
	}
	raw, _ := json.Marshal(d.Approvals)
	if err := g.rec.MoveDeletion(context.WithoutCancel(ctx), pgingest.DeletionMove{No: d.No, From: pgingest.DeletionDeleting, To: to, Approvals: raw, Solo: d.Solo, End: end}, g.clock.Now()); err != nil && g.log != nil {
		g.log.Warn("praxium could not keep how the deletion of a KG ended", slog.String("kg", d.KG), slog.String("cause", ingest.CauseText(err)))
	}
}

// resumeDeletions takes up the deletions a server stopped in the middle of.
func (g *kgDesk) resumeDeletions(ctx context.Context) {
	all, err := g.rec.ListDeletionRequests(ctx, pgingest.DeletionDeleting, 0, 50)
	if err != nil {
		g.log.Warn("praxium could not read the deletions of KGs that were going on", slog.String("cause", ingest.CauseText(err)))
		return
	}
	for _, d := range all {
		g.startDeletion(deletionOf(d))
	}
}

func rekeyOf(j pgingest.RekeyJob) httpapi.KGRekey {
	out := httpapi.KGRekey{No: j.No, KG: j.KG.String(), State: j.State, RequestedBy: j.RequestedBy, RequestedAt: j.RequestedAt, CancelAsked: !j.CancelAskedAt.IsZero(),
		Objects: j.Objects, Links: j.Links, SealedNo: j.SealedVersion, Already: j.Already, ErrorCode: j.ErrorCode, ErrorText: j.ErrorText}
	if !j.EndedAt.IsZero() {
		t := j.EndedAt
		out.EndedAt = &t
	}
	return out
}

// StartRekey opens the job and moves the KG in the background. A KG that has a run going on is not moved: its run hashes with the key it began with.
func (g *kgDesk) StartRekey(ctx context.Context, kg graph.KG, by string) (httpapi.KGRekey, error) {
	if no, err := g.openRuns(ctx, kg.ID); err != nil {
		return httpapi.KGRekey{}, err
	} else if no != 0 {
		return httpapi.KGRekey{}, kernel.Errorf(kernel.CodeConflict, "run %s of KG %s is not over: stop the runs of the KG (and the sources that start them), then move it", kernel.RunRef(no), kg.Name)
	}
	job, err := g.rec.OpenRekeyJob(ctx, kg.ID, g.owner, by, g.clock.Now())
	if err != nil {
		return httpapi.KGRekey{}, err
	}
	jobCtx, cancel := context.WithCancel(g.base)
	g.mu.Lock()
	g.cancels[job.No] = cancel
	g.mu.Unlock()
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		defer func() {
			g.mu.Lock()
			delete(g.cancels, job.No)
			g.mu.Unlock()
			cancel()
		}()
		g.runRekey(jobCtx, kg, job)
	}()
	return rekeyOf(job), nil
}

// runRekey is the work of the job: the function the command line runs, with the end of the job kept.
func (g *kgDesk) runRekey(ctx context.Context, kg graph.KG, job pgingest.RekeyJob) {
	end := pgingest.RekeyEnd{State: pgingest.RekeySucceeded}
	key, err := g.keys.load(ctx, true)
	var res graph.RekeyResult
	var sealed int64
	var before graph.HashKeyState
	if err == nil {
		before, err = g.rec.HashKeyOf(ctx, kg.ID)
	}
	if err == nil {
		res, sealed, err = moveKG(ctx, moveParts{store: g.cat, mover: g.rec, reg: g.reg(), clock: g.clock, ids: g.ids}, kg, key)
	}
	switch {
	case ctx.Err() != nil:
		end = pgingest.RekeyEnd{State: pgingest.RekeyCanceled, Objects: int64(res.Objects), Links: int64(res.Links)}
		if g.base.Err() != nil {
			end = pgingest.RekeyEnd{State: pgingest.RekeyFailed, ErrorCode: "server_stopped", ErrorText: "the server stopped; ask again"}
		}
	case err != nil:
		end = pgingest.RekeyEnd{State: pgingest.RekeyFailed, ErrorCode: string(kernel.CodeOf(err)), ErrorText: ingest.CauseText(err)}
	default:
		end.Objects, end.Links, end.SealedVersion = int64(res.Objects), int64(res.Links), sealed
		end.Already = before.Gen == graph.HashKeyInstall && !res.Changed()
	}
	if err := g.rec.EndRekeyJob(context.WithoutCancel(ctx), job.No, end, g.clock.Now()); err != nil && g.log != nil {
		g.log.Warn("praxium could not keep how a hash key move ended", slog.String("kg", kg.ID.String()), slog.String("cause", ingest.CauseText(err)))
	}
}

func (g *kgDesk) Rekey(ctx context.Context, kg graph.KGID, no int64) (httpapi.KGRekey, error) {
	j, err := g.rec.ReadRekeyJob(ctx, kg, no)
	return rekeyOf(j), err
}

func (g *kgDesk) Rekeys(ctx context.Context, kg graph.KGID, before int64, limit int) ([]httpapi.KGRekey, error) {
	all, err := g.rec.ListRekeyJobs(ctx, kg, before, limit)
	out := make([]httpapi.KGRekey, len(all))
	for i, j := range all {
		out[i] = rekeyOf(j)
	}
	return out, err
}

// CancelRekey asks a job that runs on this server to stop; the job ends canceled between two rows. A job that is over, or that runs on another server, is a conflict.
func (g *kgDesk) CancelRekey(ctx context.Context, kg graph.KGID, no int64) (httpapi.KGRekey, error) {
	j, err := g.rec.ReadRekeyJob(ctx, kg, no)
	if err != nil {
		return httpapi.KGRekey{}, err
	}
	g.mu.Lock()
	cancel, mine := g.cancels[no]
	g.mu.Unlock()
	if j.State != pgingest.RekeyRunning || !mine {
		return httpapi.KGRekey{}, kernel.Errorf(kernel.CodeConflict, "the hash key move %s is %s, so there is nothing to stop", kernel.RekeyRef(no), j.State)
	}
	if _, err := g.rec.AskRekeyCancel(ctx, kg, no, g.clock.Now()); err != nil {
		return httpapi.KGRekey{}, err
	}
	cancel()
	return g.Rekey(ctx, kg, no)
}
