package ingest

import (
	"context"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// How a run ends, how it is left, and how the runner waits (ADR-0129).

// errGoOn says that the person's cancel came where it is not taken: the run goes on to its end.
var errGoOn = errors.New("the run goes on to its end")

// waitFor calls try until it is not refused with the code given, waiting between two tries by the rule of FlowWait and renewing the lease
// of the run after each wait. A try that is still refused after every wait leaves the run where it is (why).
func (r *flowRun) waitFor(why string, try func() error, code kernel.Code) error {
	w := r.f.Wait
	interval, tries, sleep := w.Interval, w.Tries, w.Sleep
	bell := sleep == nil // a wait that is not given its own sleep is woken by a run of this process that lets go
	if interval <= 0 {
		interval = DefaultFlowWaitInterval
	}
	if tries <= 0 {
		tries = DefaultFlowWaitTries
	}
	for n := 0; ; n++ {
		err := try()
		if kernel.CodeOf(err) != code {
			return err
		}
		if n == tries {
			return flowLeft{why: why}
		}
		if bell {
			rung, err := gateRung.sleepOrRing(r.work, interval)
			if err != nil {
				return err
			}
			if rung {
				n-- // a wake is no wait of the rule: it takes none of its tries
			}
		} else if err := sleep(r.work, interval); err != nil {
			return err
		}
		if err := r.f.Store.RenewRun(r.work, r.lease); err != nil {
			return err
		}
	}
}

// sleepFor waits for d, or less when the context is canceled.
func sleepFor(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// trouble says what an error makes of the run: left where it is (the server goes down, another server holds the run, it is over), canceled
// (the person canceled it), or failed.
func (r *flowRun) trouble(err error) error {
	var left flowLeft
	switch {
	case errors.As(err, &left):
		return err
	case r.base.Err() != nil:
		return flowLeft{why: LeftShutdown}
	case leaseLost(err):
		return flowLeft{why: LeftLeaseLost}
	case !r.goingOn && r.requested():
		return r.cancelRun()
	}
	return r.fail(err)
}

// leaseLost says that the run is another server's now.
func leaseLost(err error) bool {
	code := kernel.CodeOf(err)
	return code == CodeRunLeaseLost || code == CodeRunHeld
}

// cancel ends a run the person canceled: before the apply with its staged tables emptied, between the chunks of the apply after the apply is
// abandoned. Once the apply is complete the cancel is not taken, and the run goes on to its end.
func (r *flowRun) cancelRun() error {
	st, err := r.f.Store.RunState(r.base, r.lease.No)
	if err != nil {
		return err
	}
	switch st.Stage {
	case RunReceiving, RunComputing:
	case RunApplying:
		done, err := r.takeBack()
		if err != nil {
			return err
		}
		if done {
			return r.goOn()
		}
	case RunVolatile, RunSettling:
		return r.goOn()
	default:
		return flowLeft{why: LeftOver}
	}
	return r.endEmptied(RunEnd{Stage: RunCanceled, Code: string(CodeRunCanceled)})
}

// goOn does not take the person's cancel: the run goes on to its end, and the work is the server's alone.
func (r *flowRun) goOn() error {
	r.work, r.goingOn = r.base, true
	return errGoOn
}

// takeBack is abandon where an error that does not pass does not keep the run applying for good: the server going down, the lease lost, and a trouble that may pass leave
// the run to be taken up again, and any other ends it (as failed or canceled, by who asks), since a run that cannot be ended can neither be canceled nor give its KG
// back.
func (r *flowRun) takeBack() (bool, error) {
	done, err := r.abandon()
	if err == nil {
		return done, nil
	}
	var left flowLeft
	if errors.As(err, &left) || r.base.Err() != nil || leaseLost(err) {
		return false, err
	}
	if class, _ := ClassifyRunError(err); class == EndTransient {
		return false, err
	}
	return false, nil
}

// abandon takes back the chunks of the run's apply that are applied, if there are some and the apply is not complete; done says that it is
// complete, so that nothing is taken back.
func (r *flowRun) abandon() (bool, error) {
	if !r.held {
		kg, err := r.f.Graph.GetKG(r.base, r.kg.String())
		if err != nil {
			return false, err
		}
		r.gen = kg.Generation
	}
	p, err := r.f.Graph.StagedProgress(r.base, r.applyOf())
	switch {
	case kernel.CodeOf(err) == graph.CodeApplyInProgress:
		// the half done apply is another's (a move of the KG to a new hash key that was stopped, or one that is being abandoned): the run has none of its own to take
		// back, so it ends. Leaving it would keep it applying for good, with no way to cancel it.
		return false, nil
	case err != nil:
		return false, err
	case p.State == graph.StagedDone:
		return true, nil
	case p.State != graph.StagedOpen:
		return false, nil
	}
	if err := r.holdKG(r.base); err != nil {
		return false, err
	}
	return false, r.f.KG.Abandon(r.base, r.kg, r.kgLease)
}

// fail ends a run that failed, with the class and the code of the error. A run whose volatile values or cleaning failed is not ended: what
// it applied is not undone, and the run stays for the next try (LeftStuck).
func (r *flowRun) fail(cause error) error {
	st, err := r.f.Store.RunState(r.base, r.lease.No)
	switch {
	case err != nil:
		return err
	case st.Stage.Over():
		return flowLeft{why: LeftOver}
	case st.Stage == RunVolatile || st.Stage == RunSettling:
		return flowLeft{why: LeftStuck, err: cause}
	case st.Stage == RunApplying:
		done, err := r.takeBack()
		if err != nil {
			return err
		}
		if done {
			return flowLeft{why: LeftStuck, err: cause}
		}
	}
	class, code := ClassifyRunError(cause)
	return r.endEmptied(RunEnd{Stage: RunFailed, Class: class, Code: code, Reason: RunErrorReason(cause), Cause: CauseText(cause)})
}

// endEmptied ends the run with its staged tables emptied.
func (r *flowRun) endEmptied(end RunEnd) error {
	if err := r.f.Store.EndRunEmptied(r.base, r.lease, end); err != nil {
		if leaseLost(err) {
			return flowLeft{why: LeftLeaseLost}
		}
		return err
	}
	r.ended, r.cause = end, end.Cause
	r.ended.Cause = ""
	return nil
}

// CodeSecretUnavailable is the code of a run that failed because the secret its source refers to is not there to be used: it is not put in, or the version
// is retired (ADR-0250). The run is the setting's to fix (config) and the cause says which secret and what its state is, never a value.
const CodeSecretUnavailable = "source_secret_unavailable"

// CodeTempDirUnwritable is the code of a run, or a trial, that failed because the server cannot write in its temporary directory, where a derived dataset keeps its
// sorted pieces (ADR-0250). It is the setting of the server to fix (config), not a fault of the product, and the reason says what to give the server.
const CodeTempDirUnwritable kernel.Code = "temp_dir_unwritable"

// runErrorClass is the class of the codes whose class the code says, by the table of ADR-0129. The codes of adapter.pgconn are named by their
// words, since the core does not import the adapter: the connection to the database was lost, the answer to a COMMIT did not come, the
// server stopped being the primary.
var runErrorClass = map[kernel.Code]EndClass{
	CodeDefinitionsChanged:           EndConfig,
	CodeSourceChanged:                EndTransient,
	CodeKGDefinitionsAhead:           EndConfig,
	CodeKGDefinitionsNotMoved:        EndConfig,
	graph.CodeLeaseDefinitionsDiffer: EndConfig,
	kernel.CodeInvalidValue:          EndConfig,
	kernel.CodeNotFound:              EndConfig,
	kernel.CodeUnsupported:           EndConfig,
	kernel.CodeReadOnlyViolation:     EndConfig,
	kernel.CodeConflict:              EndConfig,
	graph.CodeKGNotFound:             EndConfig,
	graph.CodeSemanticTooLow:         EndConfig,
	graph.CodeApplyInProgress:        EndTransient,
	graph.CodeGenerationChanged:      EndTransient,
	graph.CodeHeadMoved:              EndTransient,
	graph.CodeLeaseLost:              EndTransient,
	"pgconn_connection_lost":         EndTransient,
	"pgconn_outcome_unknown":         EndTransient,
	"pgconn_role_changed":            EndTransient,
	CodeTempDirUnwritable:            EndConfig,
	CodeRunStage:                     EndProduct,
	kernel.CodeInternal:              EndProduct,
}

// ClassifyRunError is the class and the code a run that failed with the error ends with: an error of a source says its class and its kind
// itself (the code is source_ and the kind), a code of the table has its class, a deadline or an error that says it passes is transient,
// and anything else is the product's.
func ClassifyRunError(err error) (EndClass, string) {
	if se, ok := SourceErrorOf(err); ok {
		class := EndProduct
		switch se.Class {
		case CheckConfig:
			class = EndConfig
		case CheckTransient:
			class = EndTransient
		}
		if se.Sub == SubSecretNotFound || se.Sub == SubSecretRetired {
			return class, CodeSecretUnavailable
		}
		return class, "source_" + se.Kind
	}
	code := kernel.CodeOf(err)
	if ClassifyCheckError(err) == CheckTransient {
		return EndTransient, string(code)
	}
	if class, ok := runErrorClass[code]; ok {
		return class, string(code)
	}
	return EndProduct, string(code)
}

// RunErrorReason is the words a run that failed with the error keeps: the message of an error of a source (which holds no value of the
// source, SourceError), and for any other error the meaning of its class, since its words may hold a value of the source.
func RunErrorReason(err error) string {
	if se, ok := SourceErrorOf(err); ok {
		return se.Message
	}
	if words, ok := definitionsReasons[kernel.CodeOf(err)]; ok {
		return words
	}
	switch class, _ := ClassifyRunError(err); class {
	case EndConfig:
		return "a definition or a setting is not one the run can go on with: fix it and run again"
	case EndTransient:
		return "the trouble may pass: run again"
	}
	return "the product met a state it cannot be in"
}

// definitionsReasons are the words of a run whose KG did not write with the definition set the run reads by (ADR-0156): what to do next,
// which no word of the error needs to say (they are the product's own and hold no value of a source).
var definitionsReasons = map[kernel.Code]string{
	CodeKGDefinitionsAhead: "the KG writes with definitions ahead of the ones this run read by (server_behind): let the server hold the head of the " +
		"definitions (it does when it starts), then run again",
	CodeKGDefinitionsNotMoved: "the KG could not be brought to the definitions this run read by (its storage and the model do not hold one another, " +
		"or the KG cannot be written now): the server log says why; mend it and run again",
	graph.CodeLeaseDefinitionsDiffer: "the KG writes with other definitions than the ones this run read by: run again",
	graph.CodeApplyInProgress: "an apply of the KG is half done and is not this run's, so the run could not be written: when the KG says hash_key.needs_rekey, finish the move " +
		"to the hash key of the installation (POST /v1/kgs/{kg}/rekeys, and follow the job until it has succeeded), then run again",
	CodeTempDirUnwritable: "the server cannot write in its temporary directory, where a source with a join refinement keeps its sorted pieces: give the server a writable " +
		"temporary directory (TMPDIR; on Kubernetes an emptyDir mounted at /tmp), restart it, then run again",
}
