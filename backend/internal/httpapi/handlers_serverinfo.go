package httpapi

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// infoReaders are the roles that read the numbers of the server.
var infoReaders = []string{string(access.RoleOperator), string(access.RoleAdmin)}

// What a running server says of its own version numbers (ADR-0214): the ones that decide what an upgrade or a way back costs. GET /v1/server-info is for
// the operators; it holds numbers and names of KGs, never a value of a source or a secret.

// NumberPair is a number the build has and the number the database says it has (nil for a store with no database).
type NumberPair struct {
	Build  int
	Stored *int
}

// KGGenerator is the generator that made the query schema of one KG.
type KGGenerator struct {
	KG, Name  string
	Generator int
	State     string
	// LegacyHashKey is that the KG has rows and is hashed with the fixed key of the first generation (ADR-0244).
	LegacyHashKey bool
}

// KGRetention is what the retention of the history has done to one KG (ADR-0240). The times are zero for a round that never ran.
type KGRetention struct {
	KG, Name                 string
	HistoryFloor, LightFloor int64
	HistoryFloorAt           time.Time
	LastRunAt, LastOKAt      time.Time
	LastError                string
	Removed                  map[string]int64
	RemovedTotal             int64
}

// Retention is how long the server keeps the history and what it has deleted. The periods are in days, 0 for a period that keeps for ever.
type Retention struct {
	HistoryDays, LightChangeDays int
	KGs                          []KGRetention
}

// CompatRelease says whether this build can be taken back to one release before it (Back is can_go_back or needs_backup), which formats it raised since the
// release (Raised) and which of its numbers are not the release's (Changed).
type CompatRelease struct {
	Version, Back   string
	Raised, Changed []string
}

// Compat is the report of compatibility of the build: the numbers of the formats it writes, its numbers, the hash of the standard model and a line for each
// release it knows (ADR-0256). It is what `praxium version --compat` prints; both are made by the same function.
type Compat struct {
	Formats, Numbers  map[string]int
	StandardModelHash string
	Releases          []CompatRelease
}

// ServerNumbers is the answer of ServerInfo.
type ServerNumbers struct {
	// Store is memory, file or postgres.
	Store string
	// Migrations is the last migration of the build and the last the database applied; StorageFormat the same for the format of the storage.
	Migrations, StorageFormat NumberPair
	// ComputationRules is the number of the rules that choose between the records of the sources; a source whose last run used another number stops its
	// next run at the safeguard computation_rules_changed. FalkorSchema is the version of the shape of the graph copied into FalkorDB.
	ComputationRules, FalkorSchema int
	// Generator is the generator of the build and KGs the generator of each KG (empty without a database).
	Generator int
	KGs       []KGGenerator
	// Retention is the retention of the history; nil for a store that deletes none (memory, file).
	Retention *Retention
	// Compat is the report of compatibility of the build.
	Compat Compat
}

// ServerInfo gives the numbers of the server. The database is read at each call.
type ServerInfo interface {
	Numbers(ctx context.Context) (ServerNumbers, error)
}

func serverInfoRoutes() []routeSpec {
	return []routeSpec{get("/v1/server-info", infoReaders, (*call).serverInfo)}
}

// serverInfo serves GET /v1/server-info.
func (c *call) serverInfo() {
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	n := ServerNumbers{Store: "none"}
	if c.s.info != nil {
		var err error
		if n, err = c.s.info.Numbers(c.r.Context()); err != nil {
			c.s.log.Error("praxium could not read its numbers", "error", err.Error(), "trace_id", c.trace)
			c.fail("server.unavailable", map[string]any{"reason": "server_numbers_not_read"})
			return
		}
	}
	pair := func(p NumberPair, stored string) map[string]any {
		return map[string]any{"build": p.Build, stored: p.Stored}
	}
	kgs := make([]map[string]any, 0, len(n.KGs))
	legacy := []map[string]any{}
	for _, k := range n.KGs {
		m := map[string]any{"kg": k.KG, "name": k.Name, "generator": k.Generator, "state": k.State}
		c.putKG(m, "kg")
		kgs = append(kgs, m)
		if k.LegacyHashKey {
			l := map[string]any{"kg": k.KG, "name": k.Name}
			c.putKG(l, "kg")
			legacy = append(legacy, l)
		}
	}
	out := map[string]any{
		"version": c.s.version, "store": n.Store,
		"migrations":             pair(n.Migrations, "applied"),
		"storage_format":         pair(n.StorageFormat, "stored"),
		"computation_rules":      map[string]any{"build": n.ComputationRules},
		"query_schema_generator": map[string]any{"build": n.Generator, "kgs": kgs},
		"falkordb_schema":        map[string]any{"build": n.FalkorSchema},
		"ingest_hash_key":        map[string]any{"legacy_kgs": legacy},
	}
	out["compat"] = compatView(n.Compat)
	if n.Retention != nil {
		out["history_retention"] = c.retentionView(*n.Retention)
	}
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(out, nil)
}

// retentionView is the retention of the history as the answer of the server numbers shows it.
func (c *call) retentionView(r Retention) map[string]any {
	stamp := func(t time.Time) any {
		if t.IsZero() {
			return nil
		}
		return t.UTC().Format("2006-01-02T15:04:05Z")
	}
	kgs := make([]map[string]any, 0, len(r.KGs))
	for _, k := range r.KGs {
		var failed any
		if k.LastError != "" {
			failed = k.LastError
		}
		removed := k.Removed
		if removed == nil {
			removed = map[string]int64{}
		}
		m := map[string]any{"kg": k.KG, "name": k.Name, "history_floor": k.HistoryFloor, "history_floor_at": stamp(k.HistoryFloorAt),
			"light_floor": k.LightFloor, "last_run_at": stamp(k.LastRunAt), "last_ok_at": stamp(k.LastOKAt), "last_error": failed, "removed": removed, "removed_total": k.RemovedTotal}
		c.putKG(m, "kg")
		kgs = append(kgs, m)
	}
	return map[string]any{"history_days": r.HistoryDays, "light_change_days": r.LightChangeDays, "kgs": kgs}
}

// compatView is the section compat of the answer: the same words and numbers as `praxium version --compat --json`, in the same order.
func compatView(c Compat) map[string]any {
	nums := func(m map[string]int) map[string]int {
		if m == nil {
			return map[string]int{}
		}
		return m
	}
	rels := make([]map[string]any, 0, len(c.Releases))
	for _, r := range c.Releases {
		rels = append(rels, map[string]any{"version": r.Version, "back": r.Back, "raised": nonNilStrings(r.Raised), "changed": nonNilStrings(r.Changed)})
	}
	return map[string]any{"formats": nums(c.Formats), "numbers": nums(c.Numbers), "standard_model_hash": c.StandardModelHash, "releases": rels}
}
