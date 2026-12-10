package graph

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// GraphStoreKindFalkorDB is the one kind of graph store there is: a FalkorDB the KGs are copied into (ADR-0172).
const GraphStoreKindFalkorDB = "falkordb"

// GraphStore is a store of graphs that a person registered at the server, to copy KGs into: where it is and how to log in. The password is
// not part of it: PasswordSecret is the id of a secret of the secret store (core.secrets) that holds it, "" for a server without one. A
// record is never shown with more than whether it has a password.
type GraphStore struct {
	ID             string
	Kind           string
	Addr           string
	User           string
	TLS            bool
	CAPEM          string
	PasswordSecret string
	// MaxSensitivity is the highest sensitivity of a property that is copied into the store; empty is open, the lowest (ADR-0207).
	MaxSensitivity model.Sensitivity
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// KGGraphStore says into which graph store a KG is copied, and under which graph name ("" is the default name, praxium_{kg}).
type KGGraphStore struct {
	KG    KGID
	Store string
	Graph string
}

// GraphStoreKeeper keeps the graph stores and which one each KG is copied into, in the database the KGs are in.
type GraphStoreKeeper interface {
	// ListGraphStores lists the stores by id.
	ListGraphStores(ctx context.Context) ([]GraphStore, error)
	// GraphStore reads one store, and whether there is one.
	GraphStore(ctx context.Context, id string) (GraphStore, bool, error)
	// CreateGraphStore makes a store; one with that id is a conflict (kernel.CodeConflict).
	CreateGraphStore(ctx context.Context, s GraphStore) error
	// UpdateGraphStore replaces what a store holds but its id, kind and creation time; a store that is not there is kernel.CodeNotFound.
	UpdateGraphStore(ctx context.Context, s GraphStore) error
	// DeleteGraphStore deletes a store that no KG is copied into (else kernel.CodeConflict); one that is not there is kernel.CodeNotFound.
	DeleteGraphStore(ctx context.Context, id string) error
	// KGGraphStore says into which store a KG is copied, and whether it is.
	KGGraphStore(ctx context.Context, kg KGID) (KGGraphStore, bool, error)
	// SetKGGraphStore makes a KG be copied into a store (a store that is not there is kernel.CodeNotFound).
	SetKGGraphStore(ctx context.Context, b KGGraphStore) error
	// ClearKGGraphStore makes a KG be copied into no store.
	ClearKGGraphStore(ctx context.Context, kg KGID) error
}
