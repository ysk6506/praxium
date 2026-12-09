package pgschema

import (
	"regexp"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// An edge definition is a SELECT that gives src and dst, and it is saved as a view of the query schema, so that the graph functions take its name as an edge
// (REQ-600, saved-queries.md 7). This file holds what a name of such a view must be; making the view in each KG is the work of the saving of the definition.

var edgeIDForm = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// EdgeViewName is the name of the view of an edge definition: its id with each hyphen turned into an underscore. It must be a name that PostgreSQL keeps
// whole (63 bytes).
func EdgeViewName(id string) (string, error) {
	if !edgeIDForm.MatchString(id) {
		return "", kernel.Errorf(kernel.CodeInvalidValue, "the id of an edge definition is a lower-case letter and then letters, digits, hyphens and underscores (at most 64)")
	}
	name := strings.ReplaceAll(id, "-", "_")
	if len(name) > MaxIdentBytes {
		return "", kernel.Errorf(kernel.CodeInvalidValue, "the view of the edge definition %q would have a name longer than %d bytes", id, MaxIdentBytes)
	}
	return name, nil
}

// CheckEdgeViewNames refuses a set of edge definitions whose views would hide or meet one another: a name that is the name of the view of a type, of a link
// type or of a common view (object, link and the others), or that two ids make alike (a-b and a_b).
func CheckEdgeViewNames(reg *model.Registry, ids []string) error {
	taken := reservedViewNames()
	for _, t := range reg.ObjectTypes() {
		taken[TypeViewName(t.Name)] = true
	}
	for _, l := range reg.LinkTypes() {
		taken[LinkViewName(l.Name)] = true
	}
	own := map[string]string{}
	for _, id := range ids {
		name, err := EdgeViewName(id)
		if err != nil {
			return err
		}
		if taken[name] {
			return kernel.Errorf(kernel.CodeInvalidValue, "the view of the edge definition %q, %s, is the name of a type, a link type or a common view", id, name)
		}
		if other, ok := own[name]; ok && other != id {
			return kernel.Errorf(kernel.CodeInvalidValue, "the edge definitions %q and %q make the same name of a view, %s", other, id, name)
		}
		own[name] = id
	}
	return nil
}
