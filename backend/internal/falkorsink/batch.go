package falkorsink

import (
	"context"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The batches of an export: the rows of a query are kept until a batch is full, and the indexes are made once for each pass.

// buffer holds the rows of one query until a batch is full. A row is kept once for each id: the same id twice in one query is one row, the
// later one (the writes would have run in this order, and the later wins), for servers do not agree on what a MERGE does with the same
// key twice in one batch (it may make two nodes).
type buffer struct {
	rows  []any
	at    map[string]int
	count *int64
}

// add puts a row to the batch of a query, and sends the batch when it is full.
func (x *pass) add(ctx context.Context, query string, row map[string]any, count *int64) error {
	b := x.bufs[query]
	if b == nil {
		b = &buffer{count: count}
		x.bufs[query] = b
	}
	if id, ok := row["id"].(string); ok {
		if i, dup := b.at[id]; dup {
			b.rows[i] = row
			return nil
		}
		if b.at == nil {
			b.at = map[string]int{}
		}
		b.at[id] = len(b.rows)
	}
	b.rows = append(b.rows, row)
	if len(b.rows) >= x.size {
		return x.send(ctx, query, b)
	}
	return nil
}

func (x *pass) send(ctx context.Context, query string, b *buffer) error {
	if len(b.rows) == 0 {
		return nil
	}
	if err := x.cli.Query(ctx, x.graph, query, map[string]any{"rows": b.rows}); err != nil {
		return err
	}
	*b.count += int64(len(b.rows))
	b.rows, b.at = b.rows[:0], nil
	return nil
}

// flush sends every batch that is not empty, in the order of the query text (so the order is the same each time).
func (x *pass) flush(ctx context.Context) error {
	queries := make([]string, 0, len(x.bufs))
	for q := range x.bufs {
		queries = append(queries, q)
	}
	sort.Strings(queries)
	for _, q := range queries {
		if err := x.send(ctx, q, x.bufs[q]); err != nil {
			return err
		}
	}
	return nil
}

// index makes the index of a property of the nodes of a label, once for each pass. Whether it is there is read from the list of the indexes of
// the server (never from the words of the error of a second CREATE INDEX, which differ between versions); an index that is there is made no
// more. When the list cannot be read the index is made and an error of it is an error. When the server refuses the create, the list is read
// again, for another writer may have made the index in between.
func (x *pass) index(ctx context.Context, label, prop string) error {
	key := label + "." + prop
	if x.indexed[key] {
		return nil
	}
	if !x.listed {
		indexes, _, err := x.cli.NodeIndexes(ctx, x.graph)
		if err != nil {
			return err
		}
		x.indexes, x.listed = indexes, true
	}
	name := strings.Trim(label, "`")
	if !x.indexes[name][prop] {
		if err := x.cli.Query(ctx, x.graph, indexQuery(label, prop), nil); err != nil {
			indexes, known, lerr := x.cli.NodeIndexes(ctx, x.graph)
			switch {
			case lerr != nil || (known && !indexes[name][prop]):
				return err
			case !known:
				return kernel.Errorf(CodeQuery, "%v (the list of the indexes of this server has a shape this client does not read, so it cannot tell whether the index is there: run praxium falkordb check)", err)
			}
		}
	}
	x.indexed[key] = true
	return nil
}
