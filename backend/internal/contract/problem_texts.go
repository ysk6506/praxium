package contract

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// problemText is what the server says in words for a code of the catalogue (ADR-0253 decision 2): Message is what happened and Fix is what the caller does
// next. A word in braces is a key of the params of the code; it is filled from the params of the problem and left out with its sentence when the problem
// has no such key. The words are English and short: a screen that knows a code says it in its own words, and a command line or an agent reads these.
type problemText struct {
	Message string
	Fix     string
}

// problemTexts has a row for every code of the catalogue: a test holds the two tables together (a code with no words, a word with no code).
var problemTexts = map[string]problemText{
	"auth.token_missing": {"The request has no bearer token.",
		"Send the token in the Authorization header as Bearer <token>."},
	"auth.token_expired": {"The bearer token has expired.",
		"Get a new token from the person or system that issues tokens, and send that."},
	"auth.token_invalid": {"The server does not accept this bearer token.",
		"Check that the token is whole and was issued for this server; get a new one if it was revoked."},
	"auth.webhook_invalid": {"The call of the webhook is not proven.",
		"Check the webhook address, its secret and the signature the sender makes, then send the call again."},
	"permission.role_missing": {"You hold no role that may do this.",
		"Ask an administrator for a role that has the ability named in the problem, or use a token that holds it."},
	"permission.not_in_scope": {"You hold the role, but not for this resource.",
		"Ask an administrator for a grant that covers this KG, source or type."},
	"permission.self_approval": {"A person cannot approve what that person changed.",
		"Ask another approver to approve it."},
	"permission.hidden_attribute": {"The request filters or groups by an attribute you may not read.",
		"Leave that attribute out of the filter, the sort and the grouping."},
	"permission.mcp_not_allowed": {"The MCP interface does not take this token.",
		"Use a service account token whose only role is the viewer role."},
	"not_found.resource": {"The {resource} {id} does not exist, or you may not read it.",
		"Check the id and the KG in the request. A resource you may not read looks the same as one that does not exist."},
	"invalid_input.field": {"One or more fields of the input are wrong.",
		"Read errors for the fields, correct each one and send the request again."},
	"invalid_input.field_format": {"A field has the wrong format.",
		"Write the field in the format the message says."},
	"invalid_input.field_required": {"A required field is missing.",
		"Add the field to the request."},
	"invalid_input.filter_field_deprecated": {"The filter names an attribute that is no longer filtered on.",
		"Filter on the attribute that replaced it, or read the values and filter them yourself."},
	"invalid_input.filter_field_unknown": {"The filter names a field that is not filterable here.",
		"Use one of the fields the list declares in the contract."},
	"invalid_input.filter_op_unknown": {"The filter uses an operation that this field does not take.",
		"Use equals, in, prefix or range, whichever the field allows."},
	"invalid_input.idempotency_key_required": {"This request needs an Idempotency-Key header.",
		"Send a new unique Idempotency-Key with the request, and send the same key again if you repeat it."},
	"invalid_input.precondition_required": {"This change needs an If-Match header.",
		"Read the item, then send its ETag in If-Match with the change."},
	"invalid_input.history_with_filter": {"A history request cannot be combined with a filter or a grouping.",
		"Ask for the history alone, or filter the present state."},
	"invalid_input.envelope_too_large": {"The envelope is larger than the limit.",
		"Split the records into several envelopes of at most {max_bytes} bytes."},
	"invalid_input.param_unknown": {"The query parameter {param} is not one this route defines.",
		"Remove the parameter, or check its name in the contract."},
	"invalid_input.param_invalid": {"The query parameter {param} has a value this route does not accept.",
		"Send a value of the form the contract describes."},
	"invalid_input.limit_invalid": {"The limit is not a whole number from {min} to {max}.",
		"Send a limit inside that range and read more pages with the cursor."},
	"invalid_input.cursor_invalid": {"The cursor is not one this route issued for this query.",
		"Start again from the first page; take a cursor only from the page you read last, with the same filter and sort."},
	"invalid_input.sort_field_unknown": {"The sort names a field that is not sortable here.",
		"Sort by one of the fields the list declares in the contract."},
	"invalid_input.fields_unknown": {"The fields list names a field the resource does not have.",
		"Pick fields from the ones the contract names."},
	"invalid_input.include_unknown": {"The include list names something this route cannot include.",
		"Use only the names the contract allows for include."},
	"invalid_input.body_too_large": {"The request body is larger than the limit.",
		"Send a smaller body of at most {max_bytes} bytes."},
	"invalid_input.method_not_allowed": {"The path exists but not for the method {method}.",
		"Use one of the methods the contract gives for this path."},
	"invalid_input.not_acceptable": {"The server answers in JSON only and the Accept header does not allow it.",
		"Send Accept: application/json, or leave the header out."},
	"invalid_input.unsupported_media_type": {"The request body is not in a media type this route takes.",
		"Send the body as application/json."},
	"invalid_input.webhook_body": {"The body of the webhook call is not accepted.",
		"Send a JSON body that is within the depth and size limits of the entrance."},
	"invalid_input.accept_invalid": {"The accept list names a reason the safeguards do not give, or has too many entries.",
		"Name only the reasons in the allowed list of the problem."},
	"invalid_input.query_failed": {"The query was refused or stopped.",
		"Read reason in the problem: narrow the query with a WHERE clause or a smaller column list, or correct what it names, and run it again."},
	"conflict.version_mismatch": {"The item changed after you read it.",
		"Read the item again, merge your change into what is there now and send it with the new ETag."},
	"conflict.idempotency_key_reused": {"This Idempotency-Key was used with a different body.",
		"Send a new key for a new request, or send the first body again with the same key."},
	"conflict.request_in_progress": {"A request with this Idempotency-Key is still running.",
		"Wait a moment and send the same request with the same key again; it is done once."},
	"conflict.generation_changed": {"The KG was restored to an earlier point, so the cursor or the event id of before no longer fits.",
		"Read the current state again and start from there."},
	"conflict.state_not_allowed": {"The current state of the resource does not allow this action.",
		"Read the resource, look at allowed_actions in its meta and do what its state allows."},
	"conflict.ingest_run_open": {"The source already has a run that is not over.",
		"Wait for run {run_id} to end, or cancel it, then start again."},
	"conflict.ingest_config_error": {"The definitions, the secrets or the key the source is read with cannot be used now.",
		"Ask an operator to mend what the problem names, then start the run again."},
	"conflict.kg_schema_mismatch": {"The storage of the KG does not fit the definitions this server holds.",
		"Follow what params.message says; an operator has to bring the storage and the definitions together."},
	"rate_limited.requests": {"There are too many requests in the period.",
		"Wait {retry_after_seconds} seconds (the Retry-After header) and send the request again; send fewer requests."},
	"rate_limited.concurrency": {"There are too many requests at the same time.",
		"Wait for a request to end before you send the next, or send them one after another."},
	"rate_limited.compute_budget": {"The compute budget of the account is used up.",
		"Wait {retry_after_seconds} seconds, or ask for a bigger budget."},
	"rate_limited.ingest_stream_full": {"The buffer of the stream is full and took nothing of the push.",
		"Send the same push again after {retry_after_seconds} seconds."},
	"rate_limited.webhook_rate": {"The webhook gets more calls than its limit allows.",
		"Slow the sender down and send again after the Retry-After seconds."},
	"blocked.proposal": {"The proposal is blocked.",
		"Read blockers in the problem and clear each one (an approval that is missing, a check that failed), then try again."},
	"stale.branch_behind_trunk": {"The branch is behind the trunk.",
		"Align the branch with POST /v1/branches/<id>:align, then try again."},
	"stale.since_too_old": {"The event id is older than the events the server keeps.",
		"Read the state again and follow the events from the id you get."},
	"stale.history_expired": {"The point you ask for is older than the history the KG keeps.",
		"Ask for a point at or after oldest_readable_at; trying again does not help."},
	"stale.projection_not_ready": {"The projection the answer needs is not built yet.",
		"Try again in a few seconds."},
	"stale.min_seq_not_reached": {"The replica has not reached the change number you wait for.",
		"Try again, or ask without min_seq."},
	"stale.run_open": {"The source has a run that is not over, so the records were not taken.",
		"Send the same call again after the Retry-After seconds; the run may be waiting for a person to confirm it."},
	"stale.source_not_receiving": {"The source is stopped or does not receive now.",
		"Send the call again later, or ask an operator to start the source."},
	"server.feature_disabled": {"This server does not offer the feature {feature}.",
		"Ask the operator of the server to start it with {flag}; trying again does not help."},
	"server.ingest_service_closed": {"The server is going down and starts no run.",
		"Start the run again on the next server."},
	"server.internal": {"The server failed in a way that is its own fault.",
		"Do not send the same request again. Report the trace_id to the operator of the server."},
	"server.unavailable": {"The server cannot answer now.",
		"Try again after a short wait; if it stays so, ask the operator of the server."},
}

var braced = regexp.MustCompile(`\{([a-z_]+)\}`)

// fallbacks are the words that stand for a key the problem does not have, so that a sentence never goes out with a hole in it.
var fallbacks = map[string]string{
	"retry_after_seconds": "a few", "max_bytes": "the limit", "min": "1", "max": "the maximum", "run_id": "of the source", "feature": "this feature",
	"flag": "the flag that turns it on", "method": "this", "param": "named", "resource": "resource", "id": "",
}

// fill puts the params of a problem into the braces of a sentence.
func fill(text string, params map[string]any) string {
	out := braced.ReplaceAllStringFunc(text, func(token string) string {
		key := strings.Trim(token, "{}")
		if v, ok := params[key]; ok && v != nil {
			switch x := v.(type) {
			case string:
				return x
			case float64:
				return strconv.FormatFloat(x, 'f', -1, 64)
			default:
				return fmt.Sprint(x)
			}
		}
		return fallbacks[key]
	})
	return strings.Join(strings.Fields(out), " ")
}

// MessageOf is the sentence that says what happened, with the params in it. The problem's own sentence (params.message) wins when it has one.
func MessageOf(code string, params map[string]any) string {
	if m, ok := params["message"].(string); ok && strings.TrimSpace(m) != "" {
		return m
	}
	return fill(problemTexts[code].Message, params)
}

// FixOf is the sentence that says what to do next.
func FixOf(code string, params map[string]any) string {
	return fill(problemTexts[code].Fix, params)
}
