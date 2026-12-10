package main

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1195]
// The sets of pools of a server share one budget: whatever parts are started and however large the budget is, what the sets and the lock of the server
// may hold is the budget and never more, and no set has less than it needs (ADR-0212).
func TestThePartsOfAServerShareOneBudgetOfConnectionsAndNeverPassIt(t *testing.T) {
	for _, runs := range []bool{false, true} {
		for _, queries := range []bool{false, true} {
			for _, budget := range []int{0, 32, 33, 40, 41, 64, 100, 257} {
				o := serveOptions{store: storePostgres, dbMaxConns: budget}
				o.sources.enabled, o.queries.enabled = runs, queries
				p, err := planConnections(o)
				want := budget
				if want == 0 {
					want = DefaultDBConnections
				}
				if err != nil {
					t.Fatalf("runs %v queries %v budget %d: %v", runs, queries, budget, err)
				}
				if got := p.most(); got != want {
					t.Errorf("runs %v queries %v budget %d: the plan holds %d connections, wanted all of the budget and no more", runs, queries, budget, got)
				}
				for _, s := range p.parts {
					size := p.sizes[s.part]
					if size.write < s.least.write || size.read < s.least.read || size.query < s.least.query || size.audit != s.least.audit {
						t.Errorf("%s has %+v, less than the %+v it needs", s.name, size, s.least)
					}
				}
				if len(p.sizes) != 3+btoi(runs)+btoi(queries) {
					t.Errorf("runs %v queries %v: %d sets", runs, queries, len(p.sizes))
				}
			}
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// [REQ-1195]
// A budget that cannot hold the parts, and pool sizes that do not fit the budget, are refused with what is needed, and a store that is not PostgreSQL has no plan.
func TestABudgetThatCannotHoldThePartsOrSizesThatDoNotFitItAreRefused(t *testing.T) {
	all := serveOptions{store: storePostgres, dbMaxConns: 20}
	all.sources.enabled, all.queries.enabled = true, true
	_, err := planConnections(all)
	if kernel.CodeOf(err) != kernel.CodeInvalidValue || !strings.Contains(err.Error(), "-db-max-connections 20 is too small") || !strings.Contains(err.Error(), "at least 32") {
		t.Errorf("a budget of 20 for every part: %v", err)
	}
	// the sizes of the flags are the sizes of every set: the old defaults (8, 8, 4) do not fit three sets in 40
	sized := serveOptions{store: storePostgres, storeWriteConns: 8, storeReadConns: 8, storeQueryConns: 4}
	if _, err = planConnections(sized); kernel.CodeOf(err) != kernel.CodeInvalidValue || !strings.Contains(err.Error(), "more than -db-max-connections 40") {
		t.Errorf("sizes that pass the budget: %v", err)
	}
	// the store of the KGs has the connection of the audit record besides (ADR-0220)
	sized.dbMaxConns = 62
	if p, err := planConnections(sized); err != nil || p.most() != 62 {
		t.Errorf("the same sizes in a budget of 62: %v", err)
	}
	if _, err = planConnections(serveOptions{store: storePostgres, dbMaxConns: -1}); err == nil {
		t.Error("a negative budget")
	}
	if p, err := planConnections(serveOptions{store: storeMemory}); p != nil || err != nil {
		t.Errorf("a store that is not PostgreSQL has a plan: %v %v", p, err)
	}
}

// [REQ-1195]
func TestAShareOfConnectionsAddsUpToWhatIsDivided(t *testing.T) {
	for total := 0; total < 60; total++ {
		sum := 0
		for _, n := range shareOut(total, []int{4, 3, 2, 1, 1}) {
			sum += n
		}
		if sum != total {
			t.Errorf("%d divided gives %d", total, sum)
		}
	}
}

// [REQ-1195]
// The store of the KGs has a connection that only the lines of the audit record are written with, whatever the budget, and the sets that have no audit
// record have none; the read pool of the queries has a connection kept for the lookups and two for the queries (ADR-0220).
func TestTheStoreKeepsAConnectionForTheAuditRecordAndTheQueriesOneForLookups(t *testing.T) {
	for _, budget := range []int{0, 32, 40, 100} {
		o := serveOptions{store: storePostgres, dbMaxConns: budget}
		o.sources.enabled, o.queries.enabled = true, true
		p, err := planConnections(o)
		if err != nil {
			t.Fatalf("budget %d: %v", budget, err)
		}
		for part, size := range p.sizes {
			if want := btoi(part == partStore); size.audit != want {
				t.Errorf("budget %d: set %d has %d connections for the audit record, wanted %d", budget, part, size.audit, want)
			}
		}
		if read := p.sizes[partQueries].read; read < 3 || read-1 < 2 {
			t.Errorf("budget %d: the queries have a read pool of %d, which leaves fewer than two for queries after the one kept for lookups", budget, read)
		}
	}
}
