package ingest

import (
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The revision of a source definition a run collects by (REQ-481, ADR-0196). A run reads by one definition set from its start to its end (ADR-0156), so the
// plans it collects by cannot change under it. What can change is the definitions in the store, while it collects, and a run that collected by a source
// that is not the source of the definitions any more must not go on to compute and apply what it collected: it is discarded and fails, and the next run collects by
// the new definition. The revision a run is pinned to is the hash of the definition of its source (the text the person wrote, not the datasets a plan made of its
// mapping), kept in the counts of the run beside the definition set that is applied.

// CodeSourceChanged is the code of a run that collected by a definition of its source that was changed while it collected.
const CodeSourceChanged kernel.Code = "ingest_source_changed"

// SourceRevision is the revision of the definition of the source of the plan: a hash of it as it was written, whatever the plan made of the mapping.
func (p *Plan) SourceRevision() string { return p.srcRev }

// SourceRevisionOf is the revision of a source definition: the hash of the definition as it was written, which a run keeps in its record and a read of the
// sources tells (REQ-485), so that the two are compared without the definition.
func SourceRevisionOf(src Source) string { return revisionOf(src) }

func revisionOf(src Source) string {
	b, err := json.Marshal(src)
	if err != nil {
		return ""
	}
	return kernel.HashBytes(b).String()
}

// SourcePin says what the definition of a source is now, in the definitions as they are while a run collects.
type SourcePin interface {
	// SourceRevision is the revision of the source in the definitions now; a source that is not there any more has none, which is not the
	// revision of the run either.
	SourceRevision(ctx context.Context, source string) (string, error)
}

// verifyPin is the check a run makes when its datasets are received and before they are computed: the source it collected by is the one of the definitions
// now. A run with no pin to ask has nothing to hold it to.
func (r *flowRun) verifyPin(ctx context.Context) error {
	if r.f.Pin == nil {
		return nil
	}
	now, err := r.f.Pin.SourceRevision(ctx, r.plan.Source.ID)
	if err != nil {
		return err
	}
	if now != r.plan.SourceRevision() {
		return kernel.Errorf(CodeSourceChanged, "the definition of the source %q was changed while the run collected by it: what was collected is discarded, and the next run collects by the new one", r.plan.Source.ID)
	}
	return nil
}
