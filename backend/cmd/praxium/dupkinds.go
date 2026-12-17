package main

import (
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

// rebaseKinds is definitions.Config.Rebase: the kinds whose item is a list of rows that fit together when two proposals change different rows. Today that is the
// exceptions of identity (ADR-0242 decision 3); any other kind is changed whole, so a branch that touches an item the main line changed is stale.
func rebaseKinds(kind string, base, head, branch json.RawMessage) (json.RawMessage, bool) {
	if kind != definitions.KindIdentityExceptions {
		return nil, false
	}
	return duplicates.RebaseBody(base, head, branch)
}
