package duplicates

import (
	"context"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Rescan scans again, from the first object, a type a person asked for (Store.AskRescan): up to the limits of a pass of the objects of the type, and the next
// call goes on from where it stopped. It gives false when no type is asked for.
func (s *Scanner) Rescan(ctx context.Context, kg graph.KGID) (PassResult, bool, error) {
	opts := s.Opts.fill()
	started := s.now()
	st, err := s.Store.State(ctx, kg)
	if err != nil || len(st.Rescans) == 0 {
		return PassResult{}, false, err
	}
	names := make([]string, 0, len(st.Rescans))
	for t := range st.Rescans {
		names = append(names, t)
	}
	sort.Strings(names)
	typeID, after := names[0], st.Rescans[names[0]]
	var res PassResult
	tid, perr := kernel.ParseID[model.ObjectTypeKind](typeID)
	ot, ok := s.Reg.ObjectType(tid)
	if perr != nil || !ok {
		return res, true, s.Store.SetRescan(ctx, kg, typeID, "", true)
	}
	head, err := s.Reader.Head(ctx, kg)
	if err != nil {
		return res, true, err
	}
	snap, err := s.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: head.ReadableThrough})
	if err != nil {
		return res, true, err
	}
	pc := s.newPass(kg, snap, head.ReadableThrough, opts, &res)
	cursor, done, err := s.rescanType(ctx, pc, ot, after, started)
	if err != nil {
		return res, true, err
	}
	if err := s.Store.SetRescan(ctx, kg, typeID, cursor, done); err != nil {
		return res, true, err
	}
	res.More = !done
	st, err = s.Store.State(ctx, kg)
	if err != nil {
		return res, true, err
	}
	return res, true, s.finish(ctx, kg, st, pc, passEnd{watermark: st.Watermark, started: started, more: res.More})
}

// rescanType judges the objects of a type after the object given, in the order of the ids, up to the limits. It gives the last object it read and whether the
// type is done.
func (s *Scanner) rescanType(ctx context.Context, pc *pass, ot model.ObjectType, after string, started time.Time) (string, bool, error) {
	var last graph.ObjectID
	if after != "" {
		id, err := kernel.ParseID[graph.ObjectKind](after)
		if err != nil {
			return "", false, err
		}
		last = id
	}
	const page = 1000
	full := func() bool { return pc.res.Seen >= pc.opts.MaxObjects || s.now().Sub(started) >= pc.opts.MaxTime }
	for {
		rows, err := pc.snap.ScanObjects(ctx, last, page)
		if err != nil {
			return "", false, err
		}
		var ids []graph.ObjectID
		for _, row := range rows {
			last = row.ID
			if row.SeqTo == 0 && row.TypeNo == ot.TypeNo {
				ids = append(ids, row.ID)
			}
		}
		at, err := s.judgeAll(ctx, pc, ids, full)
		if err != nil {
			return "", false, err
		}
		if !at.IsZero() {
			return at.String(), false, nil
		}
		if len(rows) < page {
			return "", true, nil
		}
	}
}
