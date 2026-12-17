package httpapi

import (
	"net/http"
	"regexp"
)

// movedRoute is a route of an earlier release that is not served any more, and the words that tell a client where the job went (ADR-0253 decision 3). A client built
// for the old route gets a fix in its answer and not only a bare 405 or 404.
type movedRoute struct {
	match *regexp.Regexp
	fix   string
}

var movedRoutes = []movedRoute{
	{regexp.MustCompile(`^/v1/saved-queries/[^/]+:(run|explain)$`),
		"A saved query runs on a KG, so the KG is in the path: POST /v1/kgs/{kg}/saved-queries/{query_id}:run (or :explain), with {kg} the id or the alias main, and no kg in the body."},
	{regexp.MustCompile(`^/v1/kgs/[^/]+/queries:find$`), "Search objects with POST /v1/kgs/{kg}/objects:search; the list of objects is data[] and the rest is in meta."},
	{regexp.MustCompile(`^/v1/kgs/[^/]+/queries:get$`), "Read one object with GET /v1/kgs/{kg}/objects/{object_id}."},
	{regexp.MustCompile(`^/v1/kgs/[^/]+/queries:neighbors$`), "Read the links of one object with GET /v1/kgs/{kg}/objects/{object_id}/links."},
	{regexp.MustCompile(`^/v1/kgs/[^/]+/queries:health$`), "Read the health of a KG with GET /v1/kgs/{kg}/health."},
	{regexp.MustCompile(`^/v1/kgs/[^/]+/objects$`), "List objects with POST /v1/kgs/{kg}/objects:search, which takes the type and the filters in its body."},
}

// movedFix is what to do next for a request to a route that moved, or empty when the route is not one of them.
func movedFix(r *http.Request) string {
	for _, m := range movedRoutes {
		if m.match.MatchString(r.URL.Path) {
			return m.fix
		}
	}
	return ""
}

// noRoute answers a request no route serves: 405 with the methods the path has, or 404, each with the fix of a route that moved when it is one.
func (s *Server) noRoute(c *call) {
	fix := movedFix(c.r)
	if allowed := s.allowedMethods(c.r); len(allowed) > 0 {
		c.w.Header().Set("Allow", joinMethods(allowed))
		params := map[string]any{"method": c.r.Method, "allowed": allowed}
		if fix != "" {
			params["fix"] = fix
		}
		c.fail("invalid_input.method_not_allowed", params)
		return
	}
	if fix != "" {
		c.fail("not_found.resource", map[string]any{"resource": "route", "id": c.r.URL.Path, "fix": fix})
		return
	}
	c.notFound("route", c.r.URL.Path)
}
