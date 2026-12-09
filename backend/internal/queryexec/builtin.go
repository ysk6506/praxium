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

// Reachable gives the objects that can be reached from an object (ref, type, name, depth), nearest first. found is false when no object has the
// ref (the caller sees nothing of an object its grade does not show). The budget of nodes spent is an error of the reason budget.
func (e *Executor) Reachable(ctx context.Context, r Reach) (res *Result, found bool, err error) {
	base := Request{Caller: r.Caller, Path: PathBuiltin, Channel: r.Channel, KGNo: r.KGNo, Grade: r.Grade, Args: []any{r.Ref}}
	probe := base
	probe.SQL = "SELECT 1 FROM object WHERE ref = $1"
	has, err := e.Run(ctx, probe)
	if err != nil || len(has.Rows) == 0 {
		return nil, false, err
	}
	dir := r.Direction
	if dir == "" {
		dir = "out"
	}
	names := make([]string, len(r.Edges))
	for i, n := range r.Edges {
		names[i] = "'" + n + "'" // a name that edgeName let through holds no quote
	}
	args := []string{"start => (SELECT id FROM object WHERE ref = $1)", "edges => ARRAY[" + strings.Join(names, ", ") + "]", "direction => '" + dir + "'"}
	if r.MaxDepth > 0 {
		args = append(args, "max_depth => "+strconv.Itoa(r.MaxDepth))
	}
	if r.MaxNodes > 0 {
		args = append(args, "max_nodes => "+strconv.Itoa(r.MaxNodes))
	}
	run := base
	run.MaxRows = r.MaxRows
	run.SQL = "SELECT o.ref, o.type, o.name, r.depth FROM reachable(" + strings.Join(args, ", ") + ") r JOIN object o ON o.id = r.id ORDER BY r.depth, o.name, o.ref"
	res, err = e.Run(ctx, run)
	return res, true, err
}
