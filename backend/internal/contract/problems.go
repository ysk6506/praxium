package contract

import "sort"

// ProblemCode is one entry of the closed catalogue of error codes of the API
// (rest-api.md 3-9). A code is `<group>.<detail>`; once issued its meaning is
// never changed, and a new code is an addition inside the same major version.
type ProblemCode struct {
	Code    string `json:"code"`
	Group   string `json:"group"`
	Status  int    `json:"status"`
	Meaning string `json:"meaning"`
	// Message and Fix are the words of the code with no params (ADR-0253): what happened and what the caller does next. A problem the server sends has the same
	// words with its params filled in.
	Message string `json:"message"`
	Fix     string `json:"fix"`
	// Params are the keys the params of a problem of this code may have (ADR-0225, REQ-1320); a problem has no other key. The words a screen shows are its
	// own: it builds them from the code and these keys.
	Params []string `json:"params"`
}

// problemRow is a row of the table of codes before it gets its params.
type problemRow struct {
	Code    string
	Group   string
	Status  int
	Meaning string
}

// ProblemGroups returns the nine groups of error codes in the order of the design.
func ProblemGroups() []string {
	return []string{
		"auth", "permission", "not_found", "invalid_input", "conflict",
		"rate_limited", "blocked", "stale", "server",
	}
}

// problemCodes is the catalogue. The first block is what rest-api.md and the
// resource documents name; the second block is what the server of the first
// alpha needs beyond them (ADR-0024 lists each addition).
var problemCodes = []problemRow{
	{"auth.token_missing", "auth", 401, "The request carries no bearer token."},
	{"auth.token_expired", "auth", 401, "The bearer token has expired; get a new one."},
	{"auth.token_invalid", "auth", 401, "The bearer token is not accepted."},
	{"permission.role_missing", "permission", 403, "The subject holds no role that may do this."},
	{"permission.not_in_scope", "permission", 403, "The subject holds the role but not for this resource."},
	{"permission.self_approval", "permission", 403, "A subject cannot approve what it changed itself."},
	{"permission.hidden_attribute", "permission", 403, "The request filters or groups by an attribute the subject may not read."},
	{"permission.mcp_not_allowed", "permission", 403, "The MCP interface does not take this token: the roles of the token must be the viewer role and no other (in production, as a service account)."},
	{"not_found.resource", "not_found", 404, "The resource does not exist or is not visible to the subject."},
	{"invalid_input.field", "invalid_input", 422, "One or more fields of the input are wrong; see errors."},
	{"invalid_input.field_format", "invalid_input", 422, "A field has the wrong format."},
	{"invalid_input.field_required", "invalid_input", 422, "A required field is missing."},
	{"invalid_input.filter_field_deprecated", "invalid_input", 400, "The filter names a deprecated attribute: it is no longer filtered on, though its values stay readable."},
	{"invalid_input.filter_field_unknown", "invalid_input", 400, "The filter names a field that is not filterable on this resource."},
	{"invalid_input.filter_op_unknown", "invalid_input", 400, "The filter uses an operation that is unknown or not allowed on this field."},
	{"invalid_input.idempotency_key_required", "invalid_input", 400, "A create or action request needs an Idempotency-Key header."},
	{"invalid_input.precondition_required", "invalid_input", 428, "A change needs an If-Match header with the version it is based on."},
	{"invalid_input.history_with_filter", "invalid_input", 422, "A history request cannot be combined with a filter or grouping."},
	{"invalid_input.envelope_too_large", "invalid_input", 413, "The ingest envelope is larger than the limit."},
	{"invalid_input.param_unknown", "invalid_input", 400, "The request has a query parameter this operation does not define."},
	{"invalid_input.param_invalid", "invalid_input", 400, "A query parameter has a value this operation does not accept."},
	{"invalid_input.limit_invalid", "invalid_input", 400, "The limit is not a whole number from 1 to 1000."},
	{"invalid_input.cursor_invalid", "invalid_input", 400, "The cursor is not one this operation issued for this query."},
	{"invalid_input.sort_field_unknown", "invalid_input", 400, "The sort names a field that is not sortable on this resource."},
	{"invalid_input.fields_unknown", "invalid_input", 400, "The fields list names a field the resource does not have."},
	{"invalid_input.include_unknown", "invalid_input", 400, "The include list names something this operation cannot include."},
	{"invalid_input.body_too_large", "invalid_input", 413, "The request body is larger than the limit."},
	{"invalid_input.method_not_allowed", "invalid_input", 405, "The path exists but not for this method."},
	{"invalid_input.not_acceptable", "invalid_input", 406, "The server cannot answer in any media type the Accept header allows."},
	{"invalid_input.unsupported_media_type", "invalid_input", 415, "The request body is not in a media type this operation accepts."},
	{"conflict.version_mismatch", "conflict", 412, "The version in If-Match is not the current one; read again and merge."},
	{"conflict.idempotency_key_reused", "conflict", 409, "The Idempotency-Key was used with a different body."},
	{"conflict.request_in_progress", "conflict", 409, "A request with the same Idempotency-Key is still running."},
	{"conflict.generation_changed", "conflict", 409, "The generation behind a cursor, event id or min_seq has changed; read the state again."},
	{"conflict.state_not_allowed", "conflict", 409, "The current state of the resource does not allow this action."},
	{"rate_limited.requests", "rate_limited", 429, "Too many requests in the period."},
	{"rate_limited.concurrency", "rate_limited", 429, "Too many requests at the same time."},
	{"rate_limited.compute_budget", "rate_limited", 429, "The compute budget of the subject is used up."},
	{"rate_limited.ingest_stream_full", "rate_limited", 429, "The buffer of the stream holds as many events as it may and took nothing of the push; send it again after Retry-After."},
	{"blocked.proposal", "blocked", 409, "The proposal is blocked; see blockers."},
	{"stale.branch_behind_trunk", "stale", 409, "The branch is behind the trunk; align it first."},
	{"stale.since_too_old", "stale", 410, "The event id is older than the events kept; read the state again."},
	{"stale.history_expired", "stale", 410, "The change number or the version asked for is older than the history the KG keeps (the retention deleted it). params.oldest_readable_at is when the oldest point that can be read was applied, and params.oldest_readable_seq is its change number (told only to a caller that reads the whole KG). Ask for a point at or after it; trying again does not help."},
	{"stale.projection_not_ready", "stale", 503, "The projection the answer needs is not built yet."},
	{"stale.min_seq_not_reached", "stale", 503, "The replica has not reached min_seq within the wait."},
	// The receiving webhooks (ADR-0107): the codes of the entrance that other products call; every failure of the
	// proof of the sender has the one code and the one body.
	{"auth.webhook_invalid", "auth", 401, "The call of a receiving webhook is not proven: the webhook, the secret or the signature is not accepted."},
	{"stale.source_not_receiving", "stale", 503, "The source is stopped or does not receive now; send the call again later."},
	{"stale.run_open", "stale", 503, "The source has a run that is not over (it reads records, or waits for a person to confirm it), so a call that brings records took nothing; send it again after Retry-After."},
	{"rate_limited.webhook_rate", "rate_limited", 429, "The webhook gets more calls than its limit allows; see Retry-After."},
	{"invalid_input.webhook_body", "invalid_input", 400, "The body of a webhook call is not JSON, or it is deeper or longer than the limits of the entrance."},
	// The runs of the sources (ADR-0135): what a start or a cancel of a run says besides the codes above.
	{"conflict.ingest_run_open", "conflict", 409, "The source has a run that is not over; params.run_id is that run. When the run waits for a person to confirm or discard it, params.reason is awaiting_review and params.retry_after_seconds (also the Retry-After header) is when it expires at the latest."},
	{"conflict.ingest_config_error", "conflict", 409, "The definitions, the secrets or the key the source is read with cannot be used now; an operator mends them and starts again."},
	{"invalid_input.accept_invalid", "invalid_input", 400, "The accept list of a start names a reason the safeguards do not give, or has too many entries; params.allowed lists the reasons."},
	{"server.feature_disabled", "server", 503, "This server does not offer the feature: it was not started with the flag that turns it on, or its store cannot do it (ADR-0214). params.feature names it, params.flag the start flag when a flag turns it on and params.store the store it needs. It stays so until an operator starts the server again: do not retry."},
	{"server.ingest_service_closed", "server", 503, "The server is going down and starts no run; start it again on the next server."},
	// The definitions a server holds (ADR-0152): a KG whose storage does not fit them is not read; params.reason says why
	// (generator_ahead, generator_behind or not_additive) and params.message what to do next.
	{"conflict.kg_schema_mismatch", "conflict", 409, "The storage of the KG does not fit the definitions this server holds; params.reason says why and params.message what to do next."},
	// The queries that people write (ADR-0186): a query that the executor refused or the database stopped. params.reason is one of its stable reasons
	// (rejected, denied, timeout, resource, budget, row_too_big, database), params.message its fixed sentence, params.value what the database said (a value,
	// never text of the product) and params.sqlstate its code.
	{"invalid_input.query_failed", "invalid_input", 422, "The query was refused or stopped; params.reason says why (rejected, denied, timeout, resource, budget, row_too_big, database), params.message says it in a fixed sentence and params.value is what the database said."},
	{"server.internal", "server", 500, "A bug or a broken dependency; retrying does not help."},
	{"server.unavailable", "server", 503, "The server cannot answer now; retry later."},
}

// ProblemCodes returns the whole catalogue sorted by group order and then code.
func ProblemCodes() []ProblemCode {
	out := make([]ProblemCode, len(problemCodes))
	for i, p := range problemCodes {
		out[i] = p.entry()
	}
	rank := map[string]int{}
	for i, g := range ProblemGroups() {
		rank[g] = i
	}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Group] != rank[out[j].Group] {
			return rank[out[i].Group] < rank[out[j].Group]
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// LookupProblem returns the entry of a code, or false for a code outside the catalogue.
func LookupProblem(code string) (ProblemCode, bool) {
	for _, p := range problemCodes {
		if p.Code == code {
			return p.entry(), true
		}
	}
	return ProblemCode{}, false
}

// ReasonCode is one closed reason code of allowed_actions (rest-api.md section 4).
type ReasonCode struct {
	Code    string `json:"code"`
	Meaning string `json:"meaning"`
}

// ReasonCodes returns the six reason codes in the order of the design.
func ReasonCodes() []ReasonCode {
	return []ReasonCode{
		{"forbidden.role", "The subject lacks the role the action needs."},
		{"forbidden.scope", "The subject has the role but the resource is outside its scope."},
		{"conflict.state", "The current state of the resource does not allow the action."},
		{"blocked.approval_required", "An approval is needed first."},
		{"blocked.limit", "A limit (open items or budget of the subject) is reached."},
		{"unavailable.degraded", "The system is degraded and the action is not available now."},
	}
}

// entry gives a row of the table its params, as a copy.
func (r problemRow) entry() ProblemCode {
	return ProblemCode{Code: r.Code, Group: r.Group, Status: r.Status, Meaning: r.Meaning, Message: MessageOf(r.Code, nil), Fix: FixOf(r.Code, nil), Params: append([]string{}, problemParams[r.Code]...)}
}

// problemParams are the keys of the params of each code (ADR-0225). Every code of the catalogue has a row, an empty one for a code that has no params, and a
// problem the server sends has no key outside its row: a test of the server holds every problem it sends to this table. The keys of the field errors of
// invalid_input.field (errors[].params) are the rows of invalid_input.field_format and invalid_input.field_required.
var problemParams = map[string][]string{
	"auth.token_missing":                     {},
	"auth.token_expired":                     {},
	"auth.token_invalid":                     {},
	"auth.webhook_invalid":                   {},
	"permission.role_missing":                {"required", "ability", "reason", "reasons", "item", "items", "message", "held_roles", "missing"},
	"permission.not_in_scope":                {"reason", "kg", "items", "graph_max_sensitivity", "required", "ability", "message", "held_roles", "missing"},
	"permission.self_approval":               {"reason", "items", "required", "ability", "message", "held_roles", "missing"},
	"permission.hidden_attribute":            {"detail", "missing"},
	"permission.mcp_not_allowed":             {"reason", "required", "held_roles", "missing"},
	"not_found.resource":                     {"resource", "id", "item", "fix"},
	"invalid_input.field":                    {"message", "reason", "detail", "field", "omitted"},
	"invalid_input.field_format":             {"expected", "reason", "item", "message"},
	"invalid_input.field_required":           {"field", "message"},
	"invalid_input.filter_field_deprecated":  {"detail"},
	"invalid_input.filter_field_unknown":     {"detail", "field", "allowed"},
	"invalid_input.filter_op_unknown":        {"detail", "field", "op", "allowed"},
	"invalid_input.idempotency_key_required": {"min_length", "max_length", "message", "fix"},
	"invalid_input.precondition_required":    {},
	"invalid_input.history_with_filter":      {},
	"invalid_input.envelope_too_large":       {"max_bytes"},
	"invalid_input.param_unknown":            {"param"},
	"invalid_input.param_invalid":            {"param", "expected", "value", "detail", "max"},
	"invalid_input.limit_invalid":            {"min", "max"},
	"invalid_input.cursor_invalid":           {},
	"invalid_input.sort_field_unknown":       {"detail", "field", "allowed"},
	"invalid_input.fields_unknown":           {"detail", "field", "allowed"},
	"invalid_input.include_unknown":          {"include", "allowed", "detail"},
	"invalid_input.body_too_large":           {"max_bytes"},
	"invalid_input.method_not_allowed":       {"method", "allowed", "fix"},
	"invalid_input.not_acceptable":           {"accept"},
	"invalid_input.unsupported_media_type":   {"content_type", "message", "expected", "fix"},
	"invalid_input.webhook_body":             {"reason"},
	"invalid_input.accept_invalid":           {"allowed"},
	"invalid_input.query_failed":             {"reason", "message", "value", "sqlstate", "timeout_ms"},
	"conflict.version_mismatch":              {"current_etag", "current_version", "resource", "id", "item", "item_id"},
	"conflict.idempotency_key_reused":        {"reason"},
	"conflict.request_in_progress":           {},
	"conflict.generation_changed":            {},
	"conflict.state_not_allowed":             {"resource", "id", "reason", "message", "stage", "sources", "version", "item", "kind", "name", "current_etag", "item_id", "problems", "fix", "revert_first"},
	"conflict.ingest_run_open":               {"run_id", "reason", "retry_after_seconds"},
	"conflict.ingest_config_error":           {"code", "message", "fix"},
	"conflict.kg_schema_mismatch":            {"reason", "message"},
	"rate_limited.requests":                  {"limit", "limit_kind", "retry_after_seconds"},
	"rate_limited.concurrency":               {"limit", "what", "message", "reason"},
	"rate_limited.compute_budget":            {"budget", "limit", "limit_kind", "retry_after_seconds"},
	"rate_limited.ingest_stream_full":        {"limit_kind", "retry_after_seconds"},
	"rate_limited.webhook_rate":              {},
	"blocked.proposal":                       {"blockers", "conflicts", "problems", "impacts", "waits_for", "breaking", "message"},
	"stale.branch_behind_trunk":              {"base_set_no", "head_set_no", "items", "message", "fix"},
	"stale.since_too_old":                    {"reason"},
	"stale.history_expired":                  {"requested", "oldest_readable_seq", "oldest_readable_at"},
	"stale.projection_not_ready":             {},
	"stale.min_seq_not_reached":              {"detail"},
	"stale.source_not_receiving":             {},
	"stale.run_open":                         {},
	"server.feature_disabled":                {"feature", "flag", "store"},
	"server.ingest_service_closed":           {},
	"server.internal":                        {},
	"server.unavailable":                     {"reason", "message", "detail"},
}
