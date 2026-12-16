package httpapi

// safePosts are the POST routes that change nothing: a closed question, the check of a draft, a read of a remote source, a preview. They are the only POSTs
// that ask for no Idempotency-Key (ADR-0241): they can be sent again. The list is the one of safe_posts in harness/config/api-contract.yaml, and the check API053
// holds the server and the contract to the same answer, so a route cannot call itself safe on its own word (TD-0018).
var safePosts = map[string]bool{
	"/v1/alert-rules:validate":                      true,
	"/v1/definition-items:preview":                  true,
	"/v1/definition-items:validate":                 true,
	"/v1/definitions-lineage/what-depends":          true,
	"/v1/edge-definitions:validate":                 true,
	"/v1/kgs/{kg}/graph-store:query":                true,
	"/v1/kgs/{kg}/objects:batch-get":                true,
	"/v1/kgs/{kg}/queries:explain":                  true,
	"/v1/kgs/{kg}/queries:find":                     true,
	"/v1/kgs/{kg}/queries:get":                      true,
	"/v1/kgs/{kg}/queries:health":                   true,
	"/v1/kgs/{kg}/queries:neighbors":                true,
	"/v1/kgs/{kg}/queries:quality":                  true,
	"/v1/kgs/{kg}/queries:reach":                    true,
	"/v1/kgs/{kg}/queries:run":                      true,
	"/v1/kgs/{kg}/saved-queries/{query_id}:explain": true,
	"/v1/kgs/{kg}/saved-queries/{query_id}:run":     true,
	"/v1/kgs/{kg}/value-checks":                     true,
	"/v1/metrics:query":                             true,
	"/v1/objectives:validate":                       true,
	"/v1/saved-queries/{query_id}:explain":          true,
	"/v1/saved-queries/{query_id}:run":              true,
	"/v1/saved-queries:check":                       true,
	"/v1/sources/{source_id}:check":                 true,
	"/v1/sources/{source_id}:introspect":            true,
	"/v1/sources:check":                             true,
	"/v1/sources:introspect":                        true,
	"/v1/type-overlays:validate":                    true,
}

// isSafe says whether a route changes nothing: every GET and HEAD, no PUT, PATCH or DELETE, and the POSTs of safePosts.
func (r routeSpec) isSafe() bool {
	switch r.method {
	case "GET", "HEAD":
		return true
	case "POST":
		return safePosts[r.path]
	}
	return false
}

// needsIdempotencyKey says that the call must carry an Idempotency-Key: a POST that is not safe.
func (r routeSpec) needsIdempotencyKey() bool { return r.method == "POST" && !r.isSafe() }
