package main

import (
	"sync/atomic"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The connections a server may have open to its PostgreSQL (ADR-0212). Every set of pools (write, read and free-form queries, 8 + 8 + 4 by default) is
// opened by one part of the server on its own: the store of the KGs, the desk of the graph stores, the record of runs of the service of the sources
// (-source-ingestion) and the saved queries and their executor (-queries). The sets are counted as they are opened, and the server says how many it
// opened and the most connections they may hold, one more for the connection of the lock of the server, so that the number to size the database by is
// the one the server says and not one worked out from a list of flags.

// poolCount counts the sets of pools a server opened.
type poolCount struct{ n atomic.Int32 }

// opened counts one more set; it does nothing on a nil count (the commands that are not a server).
func (c *poolCount) opened() {
	if c != nil {
		c.n.Add(1)
	}
}

// sets is how many sets of pools were opened.
func (c *poolCount) sets() int {
	if c == nil {
		return 0
	}
	return int(c.n.Load())
}

// maxConnections is the most connections the sets that were opened may hold, and the lock of the server: zero for a store that is not PostgreSQL.
func (c *poolCount) maxConnections(o serveOptions) int {
	n := c.sets()
	if n == 0 {
		return 0
	}
	return n*pgconn.MaxConnections(o.storeWriteConns, o.storeReadConns, o.storeQueryConns) + 1
}
