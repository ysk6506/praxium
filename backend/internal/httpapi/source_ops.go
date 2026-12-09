package httpapi

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The connection to a source that a person asks for (REQ-491, REQ-495): the check of a source (does it connect, sign in and read a first
// page) and the introspection (the columns and a sample of each dataset, which a screen keeps to preview a mapping with). Both are
// synchronous calls with a time limit; neither is kept for an Idempotency-Key, since the answer holds values of the source (REQ-483).

// SourceOps is what the routes need of the service that reaches the sources.
type SourceOps interface {
	// Check reads the first page of each dataset of the source (or of the one named) for real and says how each step came out. A
	// failure of a step is the answer, not an error of the call.
	Check(ctx context.Context, in SourceOpInput) (SourceCheck, error)
	// Introspect reads the columns and a masked sample of each dataset of the source (or of the one named), read-only.
	Introspect(ctx context.Context, in SourceOpInput) (SourceIntrospection, error)
}

// SourceOpInput says which source: a stored one by its id, or a definition that is not stored (Document, the whole source document).
type SourceOpInput struct {
	SourceID  string
	Document  json.RawMessage
	DatasetID string
	// Actor is who asked: the audit line of every use of a secret names them.
	Actor string
	// MaxRows is how many rows of each dataset a sample has at most (0 is ingestsvc.DefaultPreviewRows).
	MaxRows int
}

// SourceTarget is the source an operation was made of and where it went: the adapter and the address (a host and a port), which the
// audit line of the connection names.
type SourceTarget struct {
	SourceID, Adapter, Host string
	Port                    int
	Stored                  bool
}

// SourceCheck is the answer of a check: one result for each dataset read.
type SourceCheck struct {
	Target   SourceTarget
	Datasets []DatasetCheck
}

// DatasetCheck is how the check of one dataset came out.
type DatasetCheck struct {
	Dataset string
	Result  ingestsvc.CheckResult
}

// SourceIntrospection is the answer of an introspection.
type SourceIntrospection struct {
	Target   SourceTarget
	Datasets []DatasetSample
	// Tables are what a database source offers (tables, columns, primary keys) when its adapter can tell; nil otherwise.
	Tables []DatabaseTable
}

// DatasetSample is the columns and the sample of one dataset. A dataset that could not be read says why (Kind and Message) and has no
// rows. Rows are masked (a column whose name is a secret's has its value left out); Masked says that some were.
type DatasetSample struct {
	Dataset      string
	Capabilities []string
	Kind         ingestsvc.CheckKind
	Message      string
	Columns      []string
	Rows         []map[string]string
	Masked       bool
	Note         string
	// Stats are what the rows say of each column and KeyCandidates the columns that are unique in them (REQ-227); the sample's only.
	Stats         []ingestsvc.ColumnStat
	KeyCandidates []string
}

// DatabaseTable is a table (or view) of a database source with its columns and the columns of its primary key (a candidate for the
// natural key of a dataset).
type DatabaseTable struct {
	Schema, Name string
	Columns      []DatabaseColumn
	PrimaryKey   []string
}

// DatabaseColumn is a column of a table.
type DatabaseColumn struct {
	Name, Type string
	Nullable   bool
}

// The limits of the samples a server keeps for a person (REQ-483).
const (
	sampleTTL       = 10 * time.Minute
	sampleMaxPerWho = 5
)

// sampleStore keeps the samples of the introspections in the memory of the server for a short time, so that a screen can preview a mapping
// with them later without reading the source again. A handle is of the one who made it; each one has a few, and a new one beyond that
// lets the oldest go.
type sampleStore struct {
	mu      sync.Mutex
	clock   kernel.Clock
	ids     kernel.IDGenerator
	entries map[string]*sampleEntry
}

type sampleEntry struct {
	owner    string
	made     time.Time
	expires  time.Time
	source   string
	datasets map[string][]json.RawMessage
}

func newSampleStore(clock kernel.Clock, ids kernel.IDGenerator) *sampleStore {
	return &sampleStore{clock: clock, ids: ids, entries: map[string]*sampleEntry{}}
}

// put keeps the samples of a source for who and gives the handle and the time it ends.
func (s *sampleStore) put(who, source string, datasets map[string][]json.RawMessage) (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	var mine []string
	for h, e := range s.entries {
		switch {
		case !now.Before(e.expires):
			delete(s.entries, h)
		case e.owner == who:
			mine = append(mine, h)
		}
	}
	sort.Slice(mine, func(i, j int) bool { return s.entries[mine[i]].made.Before(s.entries[mine[j]].made) })
	for len(mine) >= sampleMaxPerWho {
		delete(s.entries, mine[0])
		mine = mine[1:]
	}
	handle := s.ids.Next("smp")
	end := now.Add(sampleTTL)
	s.entries[handle] = &sampleEntry{owner: who, made: now, expires: end, source: source, datasets: datasets}
	return handle, end
}

// take gives the samples of a handle that is who's and is not over; no one else's handle is found.
func (s *sampleStore) take(who, handle string) (map[string][]json.RawMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[handle]
	if !ok || e.owner != who || !s.clock.Now().Before(e.expires) {
		return nil, false
	}
	return e.datasets, true
}
