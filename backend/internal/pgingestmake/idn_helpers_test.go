package pgingestmake

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"testing"
	"time"
)

// idnRefOf is the object a record of a dataset is bound to, by the key of the record.
func idnRefOf(bs []pgingestrig.IdnBound, dataset, key string) string {
	for _, b := range bs {
		if b.Dataset == dataset && b.Key == key {
			return b.Ref
		}
	}
	return ""
}

// idnPipelineAfter is idnPipeline for a run that goes on from the state the last run left: the run before it is ended.
func idnPipelineAfter(s *pgingestrig.RdfSetup, t *testing.T, texts pgingestrig.PgiTexts, n int) (ingest.RunLease, ingest.IdentifyCounts) {
	t.Helper()
	return pgingestrig.IdnPipeline(s, t, texts, pgingestrig.RdfT0.Add(time.Duration(n+1)*time.Hour), 0)
}

// idnUndo ends the run and empties what it received, and puts back the registry and the index of what the run before had, so that
// the same run can be done again in another order.
func idnUndo(s *pgingestrig.RdfSetup, t *testing.T, l ingest.RunLease) {
	t.Helper()
	if err := s.E.St.EndRun(s.E.Ctx, l, ingest.RunEnd{Stage: ingest.RunFailed, Class: ingest.EndProduct, Code: "test", Reason: "a test does it again"}); err != nil {
		t.Fatal(err)
	}
	trunc, err := pgschema.TruncateReceiveSQL(s.Ref.KGNo, s.Ref.SrcNo)
	if err != nil {
		t.Fatal(err)
	}
	s.E.Exec(t, trunc)
}
