package pgstore

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The KG storage (ADR-0089, ADR-0094). A KG stands on its own in a storage schema of its own (s_<kg_no>): its head,
// its lease, its generations, its versions, its rows and its change records are there, so one transaction of the
// applier never leaves the schema. What is shared is the list of KGs (kg_catalog), the numbers of objects and
// links, the state of the schemas (kg_schema_state), the identity records and the number of the storage format.

// ModelProvider gives the model of a definition set by its hash: a new KG is made from the model of its set, and an access to a
// KG asks for the set the KG writes with (ADR-0149). A server holds one model (the standard one, until it holds the head of the
// definitions); a KG whose shape and definitions do not fit it is refused (CodeSchemaMismatch with a reason).
type ModelProvider func(definitionSetHash kernel.Hash) (SchemaModel, error)

// StandardModels is the provider of the standard model: every hash gets it, so a KG is made from it when its
// definition set is the standard one (CreateKG refuses a KG whose hash is not the model's). withStats says
// whether the statistics objects are made together with the tables. A server passes true (it is what Open holds when it is given no
// model). False is the light model of the tests that are not about the query schema or the statistics: a KG made from it has the
// tables only, without the statistics objects and without the query schema (views, functions and roles; ADR-0113), which costs about
// two seconds for each KG. No file of a server calls it with false. The tests of other packages take TestOnlyModelsWithoutQuerySchema
// instead: this model with the statistics objects, less the query schema.
func StandardModels(withStats bool) (ModelProvider, error) {
	reg, err := model.LoadStandard()
	if err != nil {
		return nil, err
	}
	search, err := pgschema.DefaultSearchSet(reg)
	if err != nil {
		return nil, err
	}
	m := SchemaModel{Registry: reg, Search: search, WithStats: withStats, noQuery: !withStats}
	return func(kernel.Hash) (SchemaModel, error) { return m, nil }, nil
}

// LeaseClock says whose time decides that a lease has run out.
type LeaseClock int

// The clocks. The database's is the default and the one to use: servers whose clocks differ agree on it. The
// caller's is for tests, which move a manual clock.
const (
	LeaseClockDB LeaseClock = iota
	LeaseClockCaller
)

// CodeKGRestoring is a read or a write of a KG that is being restored: it is closed until the last step.
const CodeKGRestoring kernel.Code = "pgstore_kg_restoring"

// Store is the PostgreSQL implementation of graph.Store on the storage schemas. Make one with Open.
type Store struct {
	rt      router
	poll    time.Duration
	closers []func() error
	models  ModelProvider
	clock   LeaseClock
	cache   sync.Map // KG id text -> *kgAccess
	// epoch counts the times every kept access was dropped (ForgetAccesses): an access kept in an epoch before is not used.
	epoch atomic.Int64
	// tidy counts the cleanings after a large apply and their statements (REQ-622). It is of the store, not of the process, so that the tests
	// of this unit that run side by side on stores of their own do not move each other's counts.
	tidy tidyCounts
	// hook is called between the transactions of an abandon or a restore. Only the tests of this unit set it, to
	// stop the work in the middle.
	hook func(stage string, seq int64) error
	// deleteSeen is called at the end of every transaction of a delete of a KG, in the transaction, with its step ("mark",
	// "source", "compute", "query", "last"). Only the tests of this unit (and StopDeleteAt) set it, to count the locks a transaction
	// holds or to stop the delete in the middle.
	deleteSeen func(ctx context.Context, step string, tx *sql.Tx) error
	// schemaSeen is called at the end of every transaction of a making or an adjustment of a KG's schemas (ADR-0126), in the
	// transaction, with its step ("make", "adjust", "query" for a query schema that was made, "fresh" for one that was left as it
	// was). Only the tests of this unit set it, to count the locks a transaction holds or to stop the work in the middle.
	schemaSeen func(ctx context.Context, step string, tx *sql.Tx) error
	// record is called with every chunk that ApplyChunk wrote. Only tests set it (RecordChunks).
	record func(graph.ChunkWrite)
	// deleted is told of every KG whose delete ended (AfterDelete).
	deleted deletedHooks
}

var _ graph.Store = (*Store)(nil)

// Open connects, checks the connection and brings the shared tables up to date with the migrations of this build
// (the connection base, pgconn, does all three). The DSN is never part of an error. The schemas of the KGs are made
// by CreateKG. cfg.Models is the model the server holds; when it is nil the standard model is held (with its
// statistics objects). Closing the Store closes the pool.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	models := cfg.Models
	if models == nil {
		var err error
		if models, err = StandardModels(true); err != nil {
			return nil, err
		}
	}
	pool, err := pgconn.Open(ctx, cfg.conn())
	if err != nil {
		return nil, err
	}
	sh := &shard{pool: pool}
	return &Store{rt: singleRouter{sh}, poll: cfg.poll(), closers: []func() error{pool.Close}, models: models, clock: cfg.LeaseClock}, nil
}

// Close closes the pool. The store cannot be used afterwards.
func (s *Store) Close() error {
	var first error
	for _, c := range s.closers {
		if err := c(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// kgAccess is what every access to a KG needs, found once: the shard, the schema, the model and what the schema
// was made from (D30: every access goes through the one place that makes it).
type kgAccess struct {
	sh     *shard
	id     graph.KGID
	cat    catalogRow
	rec    SchemaRecord
	model  SchemaModel
	common map[int]model.BaseKind
	state  map[int]map[int]model.BaseKind // type number -> the attributes of its own table of values
	docs   map[int]map[int]bool           // type number -> the attributes of its document (the value gate, ADR-0145)
	// writes is what the KG writes with (writingOf: the last row of kg_definition_event, or what it was made with); the model is
	// found by its set (ADR-0149).
	writes writing
	// readErr and writeErr are the judgements of a read and of a write (ADR-0149) on the record and the definitions read with it.
	readErr, writeErr error
	// epoch is the epoch of the store the access was made in: the model was asked of the provider in it.
	epoch int64
}

// t is the name of a table of the storage schema of the KG, quoted and qualified.
func (a *kgAccess) t(table string) string { return pgschema.Qualified(a.rec.Schema(), table) }

// sub puts the table in the place of the @ of a statement; a statement that starts with the table's name in the
// middle of its text (UPDATE @ SET ...) is one literal, as the check of the sessions reads it.
func (a *kgAccess) sub(query, table string) string { return strings.Replace(query, "@", a.t(table), 1) }

func (a *kgAccess) typeTable(typeNo int) string { return a.t(pgschema.TypeTable(typeNo)) }

// access resolves a KG to its shard, schema and model, and judges it for a read and a write (ADR-0149). The model is the one the
// provider gives for the definition set the KG writes with (the last row of its record of definitions, or what it was made with):
// not the hash of the row of the list, which says what the KG was made with, nor the hash of the record of the shape, which is a
// registry and, once a model left an attribute, the model of no set. The result is kept: a KG's number does not change. The record
// and the definitions can (ADR-0145, ADR-0149): an adjustment or an extension of this store, and a move of the definitions, drop what
// was kept when they end, and a write that finds that the record or the definitions of the database are not the ones kept drops it
// (generatorStill). An access that a read is refused on is not kept at all: it is read again by the next call, so a KG that another
// server brings up to the model this server holds is opened without a restart; a write that the kept access refuses reads it again
// once (opened).
func (s *Store) access(ctx context.Context, kg graph.KGID) (*kgAccess, error) {
	if kg.IsZero() {
		return nil, kernel.Errorf(graph.CodeKGNotFound, "no KG %q", kg)
	}
	epoch := s.epoch.Load()
	if v, ok := s.cache.Load(kg.String()); ok && v.(*kgAccess).epoch == epoch {
		return v.(*kgAccess), nil
	}
	sh, err := s.rt.locate(kg)
	if err != nil {
		return nil, err
	}
	a := &kgAccess{sh: sh, id: kg, epoch: epoch}
	var (
		last graph.DefinitionEvent
		std  kernel.Hash
		has  bool
	)
	err = sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+catalogColumns+` FROM kg_catalog WHERE kg_id = $1`, kg.String())
		var err error
		if a.cat, err = scanCatalog(row); err != nil {
			return notFound(err, "look a KG up", kg)
		}
		var ok bool
		if a.rec, ok, err = readRecord(ctx, tx, kg); err != nil {
			return err
		}
		if !ok {
			return kernel.Errorf(kernel.CodeNotFound, "the KG %s has no storage schema", kg)
		}
		last, std, has, err = lastWriting(ctx, tx, kg)
		return err
	})
	if err != nil {
		return nil, err
	}
	set := a.cat.definition
	if has {
		set = last.SetHash
	}
	if a.model, err = s.models(set); err != nil {
		return nil, err
	}
	a.writes = writingWith(last, std, has, a.cat.definition, a.model)
	a.common, a.state = valueKinds(a.rec.Manifest)
	a.docs = docAttrs(a.rec.Manifest)
	a.judge()
	if a.readErr == nil {
		s.cache.Store(kg.String(), a)
	}
	return a, nil
}

// judge makes the judgements of a read and of a write of the access on its record, model and definitions. A model whose plan
// cannot be made refuses both.
func (a *kgAccess) judge() {
	plan, err := modelManifest(a.rec, a.model)
	if err != nil {
		a.readErr, a.writeErr = err, err
		return
	}
	_, a.readErr = judge(a.rec, plan)
	a.writeErr = a.readErr
	if a.readErr == nil {
		a.writeErr = judgeWrite(a.rec, plan, a.model, a.writes)
	}
}

// docAttrs reads the attributes of the documents of each type out of a manifest: the ones a row of the type may carry.
func docAttrs(m pgschema.Manifest) map[int]map[int]bool {
	out := make(map[int]map[int]bool, len(m.Types))
	for _, t := range m.Types {
		have := make(map[int]bool, len(t.Docs))
		for _, c := range t.Docs {
			have[c.AttrNo] = true
		}
		out[t.TypeNo] = have
	}
	return out
}

// docKeys is the keys a document of the type may have, as the stored documents write them (graph.EncodeAttrs), in the order
// of the numbers.
func (a *kgAccess) docKeys(typeNo int) []string {
	keys := make([]string, 0, len(a.docs[typeNo]))
	for _, t := range a.rec.Manifest.Types {
		if t.TypeNo != typeNo {
			continue
		}
		for _, c := range t.Docs {
			keys = append(keys, strconv.Itoa(c.AttrNo))
		}
	}
	return keys
}

// unplacedDoc is the refusal of a value of an attribute that the document of the type has no place for in the storage schema
// of the KG (the value gate of ADR-0145): the physical shape does not hold the model of the writer.
func unplacedDoc(kg graph.KGID, typeNo int, attrNo string) error {
	return kernel.Errorf(kernel.CodeInvalidValue, "the attribute %s of the type %d has no place in the storage schema of the KG %s; "+
		"extend the schema to the model of the writer first", attrNo, typeNo, kg)
}

// valueKinds reads the tables of values out of a manifest: the common ones and those of each type.
func valueKinds(m pgschema.Manifest) (map[int]model.BaseKind, map[int]map[int]model.BaseKind) {
	common := map[int]model.BaseKind{}
	for _, c := range m.CommonState {
		common[c.AttrNo] = c.Kind
	}
	state := map[int]map[int]model.BaseKind{}
	for _, t := range m.Types {
		if len(t.State) == 0 {
			continue
		}
		state[t.TypeNo] = map[int]model.BaseKind{}
		for _, c := range t.State {
			state[t.TypeNo][c.AttrNo] = c.Kind
		}
	}
	return common, state
}

// forget drops what was kept of a KG (it was deleted).
func (s *Store) forget(kg graph.KGID) { s.cache.Delete(kg.String()) }

// ForgetAccesses drops what the store kept of every KG (ADR-0162): the provider gives another model now (the server holds another bundle
// of the definitions, or a run that read by a set ended), so every KG is judged again by the next read or write, with the model the
// provider gives then. The epoch goes up before the kept accesses go, and an access is made with the epoch it read before it asked the
// provider, so one that was being made while this ran is not used either.
func (s *Store) ForgetAccesses() {
	s.epoch.Add(1)
	s.cache.Clear()
}
