package kgread_test

import (
	"errors"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// hldMismatch is a refusal of a store whose KG does not fit the definitions the server holds, as the store's error says its reason.
type hldMismatch struct {
	error
	reason string
}

func (m hldMismatch) MismatchReason() string { return m.reason }

// [REQ-793]
// A read the store refused because the KG does not fit the definitions the server holds is conflict.kg_schema_mismatch, with the
// reason and the message of the store (ADR-0152); the same refusal with no reason is still a failure of the server.
func TestHldARefusalOfTheStoreForTheDefinitionsSaysItsReason(t *testing.T) {
	w := newWorld(t)
	cause := kernel.Errorf("pgstore_schema_mismatch", "the storage schema of the KG k and the model the server holds conflict; hold a model that fits")
	p := w.svc.Refuse(w.req("main"), hldMismatch{error: cause, reason: "not_additive"})
	if p == nil || p.Code != "conflict.kg_schema_mismatch" || p.Params["reason"] != "not_additive" || p.Params["message"] != cause.Error() {
		t.Fatalf("the refusal: %+v", p)
	}
	wrapped := errors.Join(errors.New("a read of the KG"), hldMismatch{error: cause, reason: "generator_behind"})
	if p := w.svc.Refuse(w.req("main"), wrapped); p == nil || p.Params["reason"] != "generator_behind" {
		t.Fatalf("a wrapped refusal: %+v", p)
	}
	if p := w.svc.Refuse(w.req("main"), hldMismatch{error: cause}); p == nil || p.Code != "server.internal" {
		t.Fatalf("a refusal that names no reason: %+v", p)
	}
}
