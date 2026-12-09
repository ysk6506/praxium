package kgsql

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// Reach is the read of the objects that can be reached from an object along links of the named types: the graph function of the query schema, run by the
// executor in the role of the grade of the caller, with a budget of the objects it may visit. An agent reads it on the channel of an agent (200 rows).
func (r *Reader) Reach(ctx context.Context, who kgread.Who, in query.ReachInput) (query.Answer[query.ReachData], error) {
	var zero query.Answer[query.ReachData]
	// a link type is named as the model does (MEMBER_OF) or as its view does (member_of); an edge view is named as the view
	edges := make([]string, len(in.LinkTypes))
	for i, n := range in.LinkTypes {
		edges[i] = n
		if lt, ok := r.reg.LinkTypeByName(n); ok {
			edges[i] = r.ix.linkView[lt.Name]
		}
	}
	call := queryexec.Reach{Ref: in.ObjectID, Edges: edges, Direction: in.Direction, MaxDepth: in.MaxDepth, MaxNodes: in.MaxNodes}
	if bad := call.Check(); bad != nil {
		return zero, query.InputError(bad.Field, "%s", bad.Reason)
	}
	f, err := r.begin(ctx, who, in.Common)
	if err != nil {
		return zero, err
	}
	sql, args := call.Statement()
	res, err := r.runOn(ctx, f, sql, args, who.Agent)
	if err != nil {
		return zero, err
	}
	if len(res.Rows) == 0 {
		return zero, kernel.Errorf(query.CodeObjectNotFound, "no object %s", in.ObjectID)
	}
	first := res.Rows[0]
	data := query.ReachData{Object: query.ObjectRef{ObjectID: text(first[4]), ObjectType: r.ix.typeOfView(text(first[5])), DisplayName: text(first[6])}, Items: []query.ReachItem{}}
	for _, row := range res.Rows {
		if row[0] == nil {
			continue
		}
		data.Items = append(data.Items, query.ReachItem{ObjectID: text(row[0]), ObjectType: r.ix.typeOfView(text(row[1])), DisplayName: text(row[2]), Depth: int(whole(row[3]))})
	}
	rc := query.ResultComplete{Total: len(data.Items), Returned: len(data.Items), Truncated: res.Truncated}
	if res.Truncated {
		reason := "limit"
		rc.Reason = &reason
	}
	return query.Answer[query.ReachData]{Meta: r.envelope(f, res, rc, query.NewUsage(r.cfg.Clock.Now())), Data: data}, nil
}
