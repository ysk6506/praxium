package main

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/mcpapi"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// What a server holds of the definitions (ADR-0142 decision 14, ADR-0152): one bundle of the definition set D-n of the head of the
// main branch, put together once and swapped whole. A request takes the bundle once when it starts and keeps it to its end. The REST
// routes, MCP, the queries, the model provider of the PostgreSQL store and the service of the runs read it from one place, the holder.

// held is one bundle: the set, its effective hash, the model it builds, the model of the storage and the plans of its sources.
type held struct {
	// setNo is the number of the set (D-n); 0 is a folder with no definitions, or no folder.
	setNo int64
	// setHash is the effective hash of the set: definitions.SetHash with the hash of the standard model of this build as the baseline
	// (ADR-0142 decision 2). A set with no items, and no set at all, has the hash of the standard model, as before.
	setHash kernel.Hash
	reg     *model.Registry
	// store is the model the PostgreSQL store makes, judges and adds to the storage of a KG with; zero for the other stores.
	store pgstore.SchemaModel
	// plans are the sources and mappings of the set, compiled with reg; none when the set has none.
	plans []*ingest.Plan
	// sources are the sources of the set by id, every one of them: a source with no mapping, or whose mapping another source pairs
	// with, has no plan of its own and is still a source of the set (a run names it, and is told what it is).
	sources map[string]ingest.Source
}

// holder holds the bundle of a server. cur is what the requests take; staged is the bundle a following brings the KGs to while it
// adds to their shapes (ADR-0142 decision 15 (다)), which the store's model provider gives while it is there. Both are swapped whole.
type holder struct {
	cur, staged atomic.Pointer[held]
}

// now is the bundle the server holds; nil before the first following.
func (h *holder) now() *held { return h.cur.Load() }

// registry is the model the server holds: what one request of the REST routes reads with. The server is made after the first
// following, so there is always one.
func (h *holder) registry() *model.Registry { return h.cur.Load().reg }

// mcpInfo is what the MCP interface tells of the server at a call: the model it holds then (ADR-0152).
func (h *holder) mcpInfo() mcpapi.Info {
	reg := h.registry()
	return mcpapi.Info{Name: "praxium", Version: version, ModelVersion: strconv.Itoa(reg.ModelVersion()), ModelHash: reg.Hash().String()}
}

// setHash is the effective hash of the set the server holds now (ADR-0152). A run takes it with the rest of the bundle (sourceRun,
// ADR-0156), so that its plans, its model and its hash are of one set.
func (h *holder) setHash() kernel.Hash { return h.cur.Load().setHash }

// models is the model provider of the PostgreSQL store (ADR-0152): for every hash, the model of the bundle a following brings the KGs
// to, or else of the bundle the server holds, with the number and the effective hash of its set. A server holds one model (ADR-0142
// decision 14); a KG that writes with another set is still read, and whether it opens and which of the two is ahead is the store's
// judgement (ADR-0149). Before anything is held there is no model.
func (h *holder) models(kernel.Hash) (pgstore.SchemaModel, error) {
	if s := h.staged.Load(); s != nil {
		return s.store, nil
	}
	if c := h.cur.Load(); c != nil {
		return c.store, nil
	}
	return pgstore.SchemaModel{}, kernel.Errorf(kernel.CodeInternal, "the server holds no definitions yet")
}

// heldReader reads the head of the definitions of a data folder and puts its bundle together (ADR-0142 decision 15 (나)): the
// organization properties put together with the standard model of this build, and the sources and mappings compiled with that model,
// as the check of a merge does (decision 5). A folder that has no definitions, and no folder, is the standard model alone.
type heldReader struct {
	dir string
	d   deps
	// base is the model of the storage of the standard model that the bundle's own takes its settings from (the statistics objects, the
	// query schema); nil for a store that has no storage schema (memory, file).
	base pgstore.ModelProvider
}

// heldError is why a bundle cannot be put together from the folder. A start says it with the way out (startRefused); a following
// that is not the start keeps the bundle it holds.
type heldError struct {
	dir   string
	cause error
	// compile says the cause is that the sources and mappings do not compile; otherwise the folder or the model cannot be used.
	compile bool
}

func (e *heldError) Error() string {
	return "the definitions of " + e.dir + " cannot be used: " + errText(e.cause)
}
func (e *heldError) Unwrap() error { return e.cause }

// atStart is the refusal of a start, with what to do next.
func (e *heldError) atStart() error {
	if !e.compile {
		return startRefused(e.dir, e.cause)
	}
	return kernel.Errorf(kernel.CodeInvalidValue, "cannot start: the sources and mappings stored in %s do not compile with the model (%s). "+
		"Import corrected ones with praxium ingest import, or put the definitions back to a set they compile in with praxium definitions revert "+
		"(a mapping of an attribute that a newer release added, after the program was taken back); or move %s away to start with the "+
		"standard model alone", e.dir, errText(setErrorsInOne(e.cause)), definitionsfile.FileName)
}

// runCause is the refusal in the words a run says it with: the cause, and for sources and mappings that do not compile the way out
// (ADR-0164).
func (e *heldError) runCause() error {
	if !e.compile {
		return e.cause
	}
	return kernel.Wrap(kernel.CodeOf(e.cause), e.cause, "the stored sources and mappings do not compile with the model this server holds: "+
		"put the definitions back to a set they compile in (praxium definitions revert), or import corrected ones (praxium ingest import)")
}

// read gives the bundle of the head of the folder.
func (r heldReader) read(ctx context.Context) (*held, error) {
	if r.dir == "" || !definitionsExist(r.dir) {
		std, err := standardState(r.d)
		if err != nil {
			return nil, err
		}
		return r.bundle(0, std.std.Hash(), std.std, nil)
	}
	st, err := openModelState(r.dir, true, r.d)
	if err != nil {
		return nil, &heldError{dir: r.dir, cause: err}
	}
	if !st.hasHead {
		return r.bundle(0, st.std.Hash(), st.std, nil)
	}
	reg, errs := st.registry()
	if len(errs) > 0 {
		return nil, &heldError{dir: r.dir, cause: joinErrors(errs)}
	}
	stored, err := readStoredIngestion(ctx, st)
	if err != nil {
		return nil, &heldError{dir: r.dir, cause: err}
	}
	var plans []*ingest.Plan
	if len(stored.sources)+len(stored.mappings) > 0 {
		if plans, err = ingest.CompileSet(reg, stored.set()); err != nil {
			return nil, &heldError{dir: r.dir, cause: err, compile: true}
		}
	}
	setHash, err := effectiveHash(st.std, st.head)
	if err != nil {
		return nil, err
	}
	h, err := r.bundle(st.head.No, setHash, reg, plans)
	if err == nil {
		h.sources = stored.sources
	}
	return h, err
}

// effectiveHash is the effective hash of a set: its content hash with the standard model of this build as the baseline (ADR-0142
// decision 2), whatever baseline the set was stored with. With no items it is the hash of the standard model.
func effectiveHash(std *model.Registry, set definitions.Set) (kernel.Hash, error) {
	text, err := definitions.SetHash(std.Hash().String(), set.Entries)
	hash, perr := kernel.ParseHash(text)
	return hash, errors.Join(err, perr)
}

// bundle makes the bundle of a set, with the model of the storage when the store has one.
func (r heldReader) bundle(no int64, setHash kernel.Hash, reg *model.Registry, plans []*ingest.Plan) (*held, error) {
	h := &held{setNo: no, setHash: setHash, reg: reg, plans: plans}
	if r.base == nil {
		return h, nil
	}
	m, err := r.base(setHash)
	if err != nil {
		return nil, err
	}
	if m.Search, err = pgschema.DefaultSearchSet(reg); err != nil {
		return nil, err
	}
	m.Registry, m.DefinitionSet, m.DefinitionSetNo = reg, setHash, no
	h.store = m
	return h, nil
}
