package graph

import (
	"context"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The generation of the key a KG hashes its confidential values with (ADR-0244). It is the "edition" of the keyed hash: a value of one
// generation is never compared with a hash of the other, so a KG moves from the first to the second in one step that is told and checked
// (Rekey), and the rows that hold no confidential value are not touched by it, because their hash does not depend on a key.
const (
	// HashKeyLegacy is the first generation: one fixed key that the source of the program prints (LegacyKeyProvider). Every KG made before ADR-0244
	// has it, and it protects nothing against a person who reads the hashes. It is kept to read those KGs until they move.
	HashKeyLegacy = 1
	// HashKeyInstall is the second: a key of the installation, derived for each KG, that only the installation holds.
	HashKeyInstall = 2
)

// legacyHashKey is the fixed key of the first generation. It is public (it is in the source), which is why it is a generation of its own.
const legacyHashKey = "praxium-ingest"

// NewLegacyKeyProvider is the key provider of the first generation, for a KG that has not moved to a key of the installation. Its hashes can be
// guessed by anyone who has the program; nothing new is hashed with it.
func NewLegacyKeyProvider() KeyProvider { return testKeys{secret: []byte(legacyHashKey)} }

// HashKeyState is the generation of the key of a KG, and from which change number the rows of it carry that generation (0: from the start).
type HashKeyState struct {
	Gen     int
	FromSeq int64
}

// HashKeyKeeper keeps the HashKeyState of each KG next to the KG. A KG it has nothing for has the first generation: every KG that was made
// before the generation was written down is one, and an upgrade changes nothing for it.
type HashKeyKeeper interface {
	// HashKeyOf is the state of the KG.
	HashKeyOf(ctx context.Context, kg KGID) (HashKeyState, error)
	// StartHashKey gives a KG that has not had a change applied the second generation (the state is written, so every program that reads it
	// afterwards hashes with the key of the installation) and gives back the state the KG has: a KG that has rows, or that has a generation
	// already, is returned as it is.
	StartHashKey(ctx context.Context, kg KGID) (HashKeyState, error)
	// MoveHashKey gives a KG the second generation from the change number given, which every program that reads the state hashes with from now
	// on. It does nothing for a KG that has it already (the rekey that was cut off is run again, and what it keeps is the first change number).
	MoveHashKey(ctx context.Context, kg KGID, fromSeq int64) error
}

// rekeyApplyPrefix is what the id of the apply of a rekey starts with: a rekey that is cut off between two chunks leaves its apply half done, and the next rekey takes
// it up only when the id says it is a rekey's.
const rekeyApplyPrefix = "rekey"

// RekeyResult says what a Rekey rewrote.
type RekeyResult struct {
	Result
	Objects, Links int
}

// Rekey rewrites the content hash of the rows of a KG that hold a confidential value, from the hash under the keys of `from` to the hash under
// the keys of the applier (ADR-0244). It changes no value and makes no entry in the list of changes: the rows are written again with the same
// attributes (the old row goes to the history), so what a reader sees of the KG is the same and no change is told. A row whose stored hash is the
// new one already is left (a rekey that was cut off is run again), and a row whose stored hash is neither is a mismatch the command stops at
// (CodeHashMismatch): the KG is not what its hashes say. The caller holds the lease, has made the KG move to the new generation first
// (HashKeyKeeper.MoveHashKey, so that a run that starts meanwhile hashes with the new key) and seals after.
func (a *Applier) Rekey(ctx context.Context, kg KGID, lease Lease, from KeyProvider) (RekeyResult, error) {
	kgRow, err := a.store.GetKG(ctx, kg.String())
	if err != nil {
		return RekeyResult{}, err
	}
	head, err := a.store.Head(ctx, kg)
	if err != nil {
		return RekeyResult{}, err
	}
	// the apply of a rekey that was cut off is gone on with; any other apply that is half done is not the rekey's to end
	resume := head.Open()
	if resume && !strings.HasPrefix(head.ApplyID, rekeyApplyPrefix+"-") {
		return RekeyResult{}, kernel.Errorf(CodeApplyInProgress, "apply %s is half done: resume it or abandon it before the KG is rekeyed", head.ApplyID)
	}
	snap, err := a.store.Snapshot(ctx, ReadPoint{KG: kg, Kind: ReadApplied})
	if err != nil {
		return RekeyResult{}, err
	}
	objects, links, err := a.rekeyRows(ctx, snap, kg, from)
	if err != nil {
		return RekeyResult{}, err
	}
	out := RekeyResult{Objects: len(objects), Links: len(links)}
	if len(objects)+len(links) == 0 {
		if resume {
			return out, kernel.Errorf(CodeApplyInProgress, "apply %s is half done and has no row left to move: abandon it before the KG is rekeyed", head.ApplyID)
		}
		return out, nil
	}
	digest, err := kernel.ContentHash([]any{"praxium.rekey.v1", kg.String(), len(objects) + len(links)})
	if err != nil {
		return out, err
	}
	applyID, first := a.ids.Next(rekeyApplyPrefix), 0
	if resume {
		// the rows that were written are seen as moved by the applier's snapshot, so the rows that are left are the ones to write, as the chunks after the written ones
		applyID, first = head.ApplyID, head.NextChunkNo
	}
	p := &plan{batch: Batch{Kind: BatchSync, Event: OrderSourceChange, EventRef: "rekey", ApplyID: applyID}, digest: digest}
	size := a.opts.ChunkRows
	count := first + (len(objects)+len(links)+size-1)/size
	run := &Run{a: a, kg: kgRow, lease: lease, plan: p, chunk: first, count: count, ingest: head.IngestSeq + 1, res: Result{ApplyID: applyID}}
	if err := run.rekeyChunks(ctx, snap, objects, links, first); err != nil {
		return out, err
	}
	out.Result = run.Result()
	return out, nil
}

// rekeyChunks writes the moved rows, one chunk (one change number) at a time.
func (run *Run) rekeyChunks(ctx context.Context, snap Snapshot, objects []ObjectChange, links []LinkChange, first int) error {
	kg, size, total := run.kg.ID, run.a.opts.ChunkRows, len(objects)+len(links)
	for run.chunk < run.count {
		cur, err := run.a.store.Head(ctx, kg)
		if err != nil {
			return err
		}
		if err := run.ownsHead(cur); err != nil {
			return err
		}
		last := run.chunk == run.count-1
		cb := newChunkBuilder(run.a, kg, snap, cur.Hash)
		at := run.chunk - first
		if err := cb.moveRows(objects, links, at*size, min((at+1)*size, total)); err != nil {
			return err
		}
		w, err := run.write(cur, cb, last)
		if err != nil {
			return err
		}
		if err := run.a.store.ApplyChunk(ctx, w); err != nil {
			return err
		}
		run.record(w, last)
	}
	return nil
}

// rekeyRows lists the rows that hold a confidential value, each with the row it becomes: the same row with the new hash.
func (a *Applier) rekeyRows(ctx context.Context, snap Snapshot, kg KGID, from KeyProvider) ([]ObjectChange, []LinkChange, error) {
	old := hasher{reg: a.reg, keys: from, kg: kg, objTypes: a.objTypeIDs, linkTypes: a.linkTypeIDs}
	cur := hasher{reg: a.reg, keys: a.keys, kg: kg, objTypes: a.objTypeIDs, linkTypes: a.linkTypeIDs}
	objects, err := rekeyObjects(ctx, snap, old, cur)
	if err != nil {
		return nil, nil, err
	}
	links, err := rekeyLinks(ctx, snap, old, cur)
	return objects, links, err
}

func rekeyObjects(ctx context.Context, snap Snapshot, old, cur hasher) ([]ObjectChange, error) {
	var out []ObjectChange
	var after ObjectID
	for {
		rows, err := snap.ScanObjects(ctx, after, scanPage)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			after = r.ID
			next, moved, err := rekeyed(r.ID.String(), r.ContentHash, func(h hasher) (kernel.Hash, error) { return h.objectContent(r) }, old, cur)
			if err != nil {
				return nil, err
			}
			if moved {
				row := r
				row.ContentHash = next
				out = append(out, ObjectChange{Old: &r, New: &row})
			}
		}
		if len(rows) < scanPage {
			return out, nil
		}
	}
}

func rekeyLinks(ctx context.Context, snap Snapshot, old, cur hasher) ([]LinkChange, error) {
	var out []LinkChange
	var after LinkID
	for {
		rows, err := snap.ScanLinks(ctx, after, scanPage)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			after = r.ID
			next, moved, err := rekeyed(r.ID.String(), r.ContentHash, func(h hasher) (kernel.Hash, error) { return h.linkContent(r) }, old, cur)
			if err != nil {
				return nil, err
			}
			if moved {
				row := r
				row.ContentHash = next
				out = append(out, LinkChange{Old: &r, New: &row})
			}
		}
		if len(rows) < scanPage {
			return out, nil
		}
	}
}

// rekeyed judges one row: it is left when its stored hash is the one under the new keys (it has no confidential value, or it was moved), moved
// when the stored hash is the one under the old keys, and a mismatch when it is neither.
func rekeyed(id string, stored kernel.Hash, content func(hasher) (kernel.Hash, error), old, cur hasher) (next kernel.Hash, moved bool, err error) {
	if next, err = content(cur); err != nil || next == stored {
		return next, false, err
	}
	was, err := content(old)
	if err != nil {
		return next, false, err
	}
	if was != stored {
		return next, false, kernel.Errorf(CodeHashMismatch, "the row %s has a stored content hash that is neither the one under the old key nor the one under the new key; the KG is not rekeyed", id)
	}
	return next, true, nil
}

// moveRows puts the rows lo..hi of the list (the objects first, then the links) in the chunk, and counts them in the running hash.
func (c *chunkBuilder) moveRows(objects []ObjectChange, links []LinkChange, lo, hi int) error {
	for i := lo; i < hi; i++ {
		if i < len(objects) {
			ch := objects[i]
			key, err := c.objectKey(ch.Old.TypeNo)
			if err != nil {
				return err
			}
			if err := c.count(key, entityObject, ch.Old.ID.String(), ch.Old.ContentHash, true); err != nil {
				return err
			}
			if err := c.count(key, entityObject, ch.New.ID.String(), ch.New.ContentHash, false); err != nil {
				return err
			}
			c.objects = append(c.objects, ch)
			continue
		}
		ch := links[i-len(objects)]
		key, err := c.linkKey(ch.Old.TypeNo)
		if err != nil {
			return err
		}
		if err := c.count(key, entityLink, ch.Old.ID.String(), ch.Old.ContentHash, true); err != nil {
			return err
		}
		if err := c.count(key, entityLink, ch.New.ID.String(), ch.New.ContentHash, false); err != nil {
			return err
		}
		c.links = append(c.links, ch)
	}
	return nil
}
