package ingestsvc

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What keeps a start out of a KG that is not to be written now (ADR-0254): a move of the KG to a new hash key is going on, the KG is being deleted, or an apply that
// no run holds is half done on it (a move that was stopped). A start that is refused for it ends at once with a sentence; it is not taken in to wait, or to hang.

// CodeSecretUnavailable is the code of a run that failed because the secret its source refers to is not there to be used (ingest.CodeSecretUnavailable).
const CodeSecretUnavailable = ingest.CodeSecretUnavailable

// CodeKGBusy is a start in a KG that is not to be written now. KGBusyReason says why.
const CodeKGBusy kernel.Code = "ingest_kg_busy"

// The reasons a KG is not written now.
const (
	// BusyApplyHalfDone: an apply is half done and no run holds it (the move to a new hash key that was stopped); finishing the move ends it.
	BusyApplyHalfDone = "graph_apply_in_progress"
	// BusyRekey: a move of the KG to the hash key of the installation is going on.
	BusyRekey = "rekey_running"
	// BusyDeleting: the KG is being deleted.
	BusyDeleting = "deleting"
)

// KGBusyError is a start that the state of its KG refuses.
type KGBusyError struct {
	Reason string
	err    error
}

func (e *KGBusyError) Error() string { return e.err.Error() }
func (e *KGBusyError) Unwrap() error { return e.err }

// KGBusyReason is why a start was refused for its KG, when it was.
func KGBusyReason(err error) (string, bool) {
	var b *KGBusyError
	if errors.As(err, &b) {
		return b.Reason, true
	}
	return "", false
}

// NewKGBusy is the refusal of a start for the state of its KG.
func NewKGBusy(reason, words string) error {
	return &KGBusyError{Reason: reason, err: kernel.Errorf(CodeKGBusy, "%s", words)}
}

// kgRefusal is why a start in the KG is refused now whatever the source: the work of an administrator on the KG (Config.KGBusy), or an apply that is half done and that
// no run of the KG holds.
func (s *Service) kgRefusal(ctx context.Context, kg graph.KGID) error {
	if s.cfg.KGBusy != nil {
		reason, err := s.cfg.KGBusy(ctx, kg)
		if err != nil {
			return err
		}
		switch reason {
		case "":
		case BusyRekey:
			return NewKGBusy(reason, "the KG is being moved to the hash key of the installation, so no run is written into it until the move ends")
		default:
			return NewKGBusy(reason, "the KG is being deleted, so no run is written into it")
		}
	}
	head, err := s.cfg.KGs.Head(ctx, kg)
	if err != nil || !head.Open() {
		return err
	}
	open, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{KG: kg, Stages: openStages(), Limit: 1})
	if err != nil || len(open) > 0 {
		return err
	}
	return NewKGBusy(BusyApplyHalfDone, "an apply of the KG is half done and no run holds it (a move to the hash key of the installation that was stopped), so no run can be written into it")
}

// KGStartRefusal says why a run in the KG would be refused now for the KG's sake, without starting one: nil when nothing keeps it. The KG is named by its id or its name; a
// KG that is not there is not refused (the start says so).
func (s *Service) KGStartRefusal(ctx context.Context, ref string) error {
	kg, err := s.cfg.KGs.GetKG(ctx, ref)
	if err != nil {
		if kernel.CodeOf(err) == graph.CodeKGNotFound {
			return nil
		}
		return err
	}
	return s.kgRefusal(ctx, kg.ID)
}

// SourceStartRefusal says why a start of the source would be refused now for the source's sake, without starting one: it is disabled, on hold, outside its windows,
// cut off by its breaker, or it has a run that is not over. Nil when nothing keeps it. A source the definitions do not have is not found.
func (s *Service) SourceStartRefusal(ctx context.Context, id string) error {
	defined, err := s.defined(ctx)
	if err != nil {
		return err
	}
	for _, src := range defined {
		if src.ID != id {
			continue
		}
		if src.Disabled {
			return disabledError(src.ID)
		}
		if err := s.mayReach(src); err != nil {
			return err
		}
		return s.openRunOf(ctx, id)
	}
	return kernel.Errorf(kernel.CodeNotFound, "the definitions have no source %q with a mapping", id)
}

// openRunOf is the error of a start of a source that has a run that is not over, nil when it has none.
func (s *Service) openRunOf(ctx context.Context, source string) error {
	runs, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{Source: source, Stages: openStages(), Limit: 1})
	if err != nil || len(runs) == 0 {
		return err
	}
	return s.openRefused(ctx, kernel.Errorf(ingest.CodeRunOpen, "the source %q has a run that is not over", source), runs[0].KG, source)
}

// disabledError is the refusal of a start of a source whose definition says it is disabled.
func disabledError(id string) error {
	return kernel.Errorf(CodeSourceDisabled, "the source %q is disabled in its definition; store it without \"disabled\": true to run it", id)
}
