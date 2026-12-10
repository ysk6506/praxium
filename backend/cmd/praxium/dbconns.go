package main

import (
	"fmt"
	"strings"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The connections a server may have open to its PostgreSQL (ADR-0212). Every part of the server that uses the database opens a set of pools (write, read
// and free-form queries) of its own: the store of the KGs, the record of runs of the service of the sources (-source-ingestion), the desk of the graph
// stores, the record of the observability and the saved queries and their executor (-queries). The server has one budget of connections for all of
// them and the lock of the server (-db-max-connections, DefaultDBConnections), and the sets share it by weight, each with the least it needs to work.
// What it holds is never more than the budget, so that a database left at its default of max_connections has room for the backups and the people
// who work on it. The sets are counted as they are opened, and the server says how many it opened and the most they may hold.

// DefaultDBConnections is the budget of connections of a server: PostgreSQL's default max_connections is 100, and what is left is for the replication,
// the backups, the commands that run beside the server (ingest run, admin) and the people.
const DefaultDBConnections = 40

// connPart is a part of the server that opens a set of pools.
type connPart int

const (
	partStore connPart = iota
	partRuns
	partQueries
	partGraphs
	partObserve
)

// poolSize is the size of the pools of a set: the three of every set, and the connections that only the lines of the audit record are written with (the
// store of the KGs has them, ADR-0220).
type poolSize struct{ write, read, query, audit int }

func (s poolSize) sum() int { return s.write + s.read + s.query + s.audit }

// connSpec is what a part needs: the least of each pool and the weight with which it shares what is left of the budget.
type connSpec struct {
	part   connPart
	name   string
	weight int
	least  poolSize
}

// connSpecs are the parts. The store of the KGs and the record of runs have as many connections to write with as the runs a server drives at once
// (ingestsvc.MaxRunning), so that a run never waits for a connection of another run; the others are small. The read pool has two, so that a read that waits
// for another does not stop a request; the pool of free-form queries has one, and a query waits for it.
var connSpecs = []connSpec{
	{partStore, "store", 4, poolSize{ingestsvc.MaxRunning, 2, 1, 1}},
	{partRuns, "runs", 3, poolSize{ingestsvc.MaxRunning, 2, 1, 0}},
	{partQueries, "queries", 2, poolSize{2, 3, 1, 0}},
	{partGraphs, "graphs", 1, poolSize{2, 2, 1, 0}},
	{partObserve, "observe", 1, poolSize{2, 2, 1, 0}},
}

// connPlan is the sizes of the sets of a server and its budget.
type connPlan struct {
	budget int
	parts  []connSpec
	sizes  map[connPart]poolSize
}

// shareOut divides total by the weights, whole numbers that add up to total (the largest remainders get the rest, the earlier first).
func shareOut(total int, weights []int) []int {
	sum := 0
	for _, w := range weights {
		sum += w
	}
	out, rem := make([]int, len(weights)), make([]int, len(weights))
	if sum == 0 {
		return out
	}
	given := 0
	for i, w := range weights {
		out[i], rem[i] = total*w/sum, total*w%sum
		given += out[i]
	}
	for ; given < total; given++ {
		best := 0
		for i := range rem {
			if rem[i] > rem[best] {
				best = i
			}
		}
		out[best]++
		rem[best] = -1
	}
	return out
}

// planConnections divides the budget among the sets the options start: the store of the KGs, the desk of the graph stores and the record of the
// observability always (PostgreSQL), the record of runs with -source-ingestion and the queries with -queries. Nil for a store that is not PostgreSQL. A
// size given with -store-write-conns, -store-read-conns or -store-query-conns is the size of that pool in every set, and the sum still has to fit the budget.
func planConnections(o serveOptions) (*connPlan, error) {
	if o.store != storePostgres {
		return nil, nil
	}
	if o.dbMaxConns < 0 {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "-db-max-connections must not be negative")
	}
	budget := o.dbMaxConns
	if budget == 0 {
		budget = DefaultDBConnections
	}
	p := &connPlan{budget: budget, sizes: map[connPart]poolSize{}}
	p.parts = partsOf(o)
	least, weights := 1, make([]int, len(p.parts)) // the one is the connection of the lock
	for i, s := range p.parts {
		least += s.least.sum()
		weights[i] = s.weight
	}
	if least > budget {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "-db-max-connections %d is too small: the parts this server runs (%s) need at least %d connections to PostgreSQL, "+
			"the lock of the server included; raise it, or start without -source-ingestion or -queries", budget, p.names(), least)
	}
	for i, extra := range shareOut(budget-least, weights) {
		s := p.parts[i]
		by := shareOut(extra, []int{2, 2, 1})
		p.sizes[s.part] = poolSize{s.least.write + by[0], s.least.read + by[1], s.least.query + by[2], s.least.audit}
	}
	p.override(o)
	if most := p.most(); most > budget {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the pool sizes of -store-write-conns, -store-read-conns and -store-query-conns make %d connections in %d sets with the lock of the server, "+
			"which is more than -db-max-connections %d; lower them, or raise -db-max-connections", most, len(p.parts), budget)
	}
	return p, nil
}

// partsOf are the parts the options start: the record of runs only with -source-ingestion and the queries only with -queries.
func partsOf(o serveOptions) []connSpec {
	var out []connSpec
	for _, s := range connSpecs {
		if (s.part == partRuns && !o.sources.enabled) || (s.part == partQueries && !o.queries.enabled) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// override puts the sizes the flags gave over the sizes of the budget, in every set.
func (p *connPlan) override(o serveOptions) {
	for part, s := range p.sizes {
		if o.storeWriteConns > 0 {
			s.write = o.storeWriteConns
		}
		if o.storeReadConns > 0 {
			s.read = o.storeReadConns
		}
		if o.storeQueryConns > 0 {
			s.query = o.storeQueryConns
		}
		p.sizes[part] = s
	}
}

// names are the parts of the plan, for a sentence.
func (p *connPlan) names() string {
	var out []string
	for _, s := range p.parts {
		out = append(out, s.name)
	}
	return strings.Join(out, ", ")
}

// most is the most connections the whole plan may hold, with the lock of the server.
func (p *connPlan) most() int {
	n := 1
	for _, s := range p.sizes {
		n += s.sum()
	}
	return n
}

// sizeOf is the size of the set of a part; without a plan (a command that is not a server) the sizes of the flags, and the defaults where there are none.
func (p *connPlan) sizeOf(part connPart, flags poolSize) poolSize {
	if p != nil {
		if s, ok := p.sizes[part]; ok {
			return s
		}
	}
	return flags
}

// flagSize is the size the flags give one set, the defaults (8, 8 and 4) where a flag is not given.
func flagSize(write, read, query int) poolSize {
	return poolSize{orSize(write, 8), orSize(read, 8), orSize(query, 4), 0}
}

func orSize(v, def int) int {
	if v > 0 {
		return v
	}
	return def
}

// poolCount counts the sets of pools a server opened, and what they may hold.
type poolCount struct {
	plan *connPlan
	mu   sync.Mutex
	open map[connPart]poolSize
}

// opened counts the set of a part that was opened, with the size it was opened with; it does nothing on a nil count (the commands that are not a server).
func (c *poolCount) opened(part connPart, size poolSize) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open = map[connPart]poolSize{}
	}
	c.open[part] = size
}

// sizeFor is the size a part opens its set with.
func (c *poolCount) sizeFor(part connPart, flags poolSize) poolSize {
	if c == nil {
		return flags
	}
	return c.plan.sizeOf(part, flags)
}

// sets is how many sets of pools were opened.
func (c *poolCount) sets() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.open)
}

// maxConnections is the most connections the sets that were opened may hold, and the lock of the server: zero when nothing was opened.
func (c *poolCount) maxConnections() int {
	if c.sets() == 0 {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 1
	for _, s := range c.open {
		n += s.sum()
	}
	return n
}

// shares says the connections of each set that was opened, as "store=17 runs=13 ..." in the order of the parts.
func (c *poolCount) shares() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var parts []string
	for _, s := range connSpecs {
		if size, ok := c.open[s.part]; ok {
			parts = append(parts, fmt.Sprintf("%s=%d", s.name, size.sum()))
		}
	}
	return strings.Join(parts, " ")
}

// budget is the budget the server runs under: zero without a plan.
func (c *poolCount) budget() int {
	if c == nil || c.plan == nil {
		return 0
	}
	return c.plan.budget
}
