package queryexec

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The built-in read of the objects that can be reached (query-execution.md 4): the server makes the statement, the executor runs it in the role
// of the grade of the caller. The names of the edges are checked here and again by the function; the object is named by its ref, a value that
// is bound and never written into the text.

// Reach is a call of the read of the reachable set.
type Reach struct {
	Caller  Caller
	Channel Channel
	KGNo    int64
	Grade   model.Sensitivity
	// Ref is the ref of the object to start from.
	Ref string
	// Edges are the names of link types, or of the views of edge definitions: one to 64.
	Edges []string
	// Direction is out, in or both; empty means out.
	Direction string
	// MaxDepth and MaxNodes are the depth the search ends at and the budget of nodes it may spend; zero means the defaults of the function.
	MaxDepth, MaxNodes int
	// MaxRows asks for fewer rows than the channel gives.
	MaxRows int
	// ReadAt pins the read to a change number and Generation names the generation the caller expects, as in Request.
	ReadAt, Generation int64
}

var edgeName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

// BadReach is a call that cannot be made: the field of it that is wrong, and what is wrong with it.
type BadReach struct{ Field, Reason string }

func (e *BadReach) Error() string { return e.Field + ": " + e.Reason }

// Check says what is wrong with a call, or nil.
func (r Reach) Check() *BadReach {
	if bad := r.checkStart(); bad != nil {
		return bad
	}
	switch {
	case r.Direction != "" && r.Direction != "out" && r.Direction != "in" && r.Direction != "both":
		return &BadReach{"direction", "out, in or both"}
	case r.MaxDepth < 0 || r.MaxDepth > 64:
		return &BadReach{"max_depth", "0 to 64"}
	case r.MaxNodes < 0 || r.MaxNodes > pgschema.GraphHardNodes:
		return &BadReach{"max_nodes", "1 to " + strconv.Itoa(pgschema.GraphHardNodes)}
	}
	return nil
}

// checkStart checks where the search starts and which links it follows.
func (r Reach) checkStart() *BadReach {
	if r.Ref == "" {
		return &BadReach{"object_id", "required"}
	}
	if len(r.Edges) == 0 || len(r.Edges) > 64 {
		return &BadReach{"link_types", "give one to 64 names"}
	}
	for _, e := range r.Edges {
		if !edgeName.MatchString(e) {
			return &BadReach{"link_types", "a name of a link type or of an edge view"}
		}
	}
	return nil
}

// Statement is the one statement of the read, with its arguments: a row for each object reached (ref, type, name, depth) with the object the search starts
// from beside it (ref, type, name), and one row with nothing reached when there is nothing to reach. No row at all is an object that is not there. One
// statement is one snapshot: the start and what it reaches are of the same point of the KG. The objects reached are looked up one by one by their numbers (a
// LATERAL subquery with LIMIT 1, which the planner cannot fold into a join): a join of the view of the objects can be a pass over every object of the KG,
// which in a scoped set judges each of them (ADR-0215).
func (r Reach) Statement() (string, []any) {
	dir := r.Direction
	if dir == "" {
		dir = "out"
	}
	names := make([]string, len(r.Edges))
	for i, n := range r.Edges {
		names[i] = "'" + n + "'" // a name that edgeName let through holds no quote
	}
	args := []string{"start => s.id", "edges => ARRAY[" + strings.Join(names, ", ") + "]", "direction => '" + dir + "'"}
	if r.MaxDepth > 0 {
		args = append(args, "max_depth => "+strconv.Itoa(r.MaxDepth))
	}
	if r.MaxNodes > 0 {
		args = append(args, "max_nodes => "+strconv.Itoa(r.MaxNodes))
	}
	return "SELECT o.ref, o.type, o.name, r.depth, s.ref AS start_ref, s.type AS start_type, s.name AS start_name FROM object s LEFT JOIN LATERAL reachable(" +
		strings.Join(args, ", ") + ") r ON true LEFT JOIN LATERAL (SELECT x.ref, x.type, x.name FROM object x WHERE x.id = r.id LIMIT 1) o ON true WHERE s.ref = $1 ORDER BY r.depth, o.name, o.ref", []any{r.Ref}
}

// Reachable gives the objects that can be reached from an object (ref, type, name, depth), nearest first. found is false when no object has the
// ref (the caller sees nothing of an object its grade does not show). The budget of nodes spent is an error of the reason budget.
func (e *Executor) Reachable(ctx context.Context, r Reach) (res *Result, found bool, err error) {
	sql, args := r.Statement()
	res, err = e.Run(ctx, Request{Caller: r.Caller, Path: PathBuiltin, Channel: r.Channel, KGNo: r.KGNo, Grade: r.Grade, SQL: sql, Args: args, MaxRows: r.MaxRows,
		ReadAt: r.ReadAt, Generation: r.Generation})
	if err != nil || len(res.Rows) == 0 {
		return nil, false, err
	}
	rows := res.Rows[:0:0]
	for _, row := range res.Rows {
		if row[0] != nil {
			rows = append(rows, row[:4])
		}
	}
	res.Columns, res.Rows = res.Columns[:4], rows
	return res, true, nil
}
