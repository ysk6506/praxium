package ingest

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Discarding a run (ADR-0130, ingestion-at-scale.md 4): the way out of a run that cannot go on, the stuck one above all (its volatile values
// or its cleaning failed, ADR-0129), which holds the gate of its KG and so every run of it. The run ends as discarded with its staged tables
// emptied. What its apply wrote to the KG stays, and is not taken back: the permanent tables (the raw records, the references, the waits)
// may be half cleaned, so the source of a run that is discarded after its apply is marked (full_receive and full_compute) and the next run
// of the KG computes everything from them, which makes the KG what the records say without undoing the change the run applied.
//
// | Stage | What the discard does |
// |---|---|
// | receiving, computing, awaiting_confirmation | ends it (nothing was written outside the staged tables) |
// | applying, its apply not begun or with no row | ends it |
// | applying, between its chunks | takes the chunks back (abandon) and ends it |
// | applying, its apply complete; volatile; settling | ends it and marks its source |

// Discard discards the run held by lease, which the caller took (AcquireRun once its lease ran out, or its own). It needs the store of the
// ingestion, the store of the KG, the writer of the KG and a clock; the plans and the reader are not read. It gives the end it wrote.
func (f *Flow) Discard(ctx context.Context, lease RunLease) (RunEnd, error) {
	if f.Store == nil || f.Graph == nil || f.KG == nil || f.Clock == nil {
		return RunEnd{}, kernel.Errorf(kernel.CodeInvalidValue, "a discard needs the stores, the writer of the KG and a clock")
	}
	st, err := f.Store.RunState(ctx, lease.No)
	if err != nil {
		return RunEnd{}, err
	}
	r := &flowRun{f: f, lease: lease, base: ctx, work: ctx, kg: st.KG}
	defer r.letKGGo()
	end := RunEnd{Stage: RunDiscarded, Code: string(CodeRunDiscarded)}
	switch st.Stage {
	case RunReceiving, RunComputing, RunAwaitingConfirmation:
	case RunApplying:
		done, err := r.abandon()
		if err != nil {
			return RunEnd{}, err
		}
		end.Full = done
	case RunVolatile, RunSettling:
		end.Full = true
	default:
		return RunEnd{}, kernel.Errorf(CodeRunStage, "the run %d is %s: there is nothing to discard", lease.No, st.Stage)
	}
	if err := f.Store.EndRunEmptied(ctx, lease, end); err != nil {
		return RunEnd{}, err
	}
	return end, nil
}
