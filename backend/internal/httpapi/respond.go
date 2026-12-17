package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

const jsonMediaType = "application/json"

// call is one request being served: the pieces every handler needs.
type call struct {
	s       *Server
	w       http.ResponseWriter
	r       *http.Request
	trace   string
	authed  bool
	subject access.Subject
	// idem is the claim on the Idempotency-Key of a creating or acting call.
	idem *idemSlot
	// m is the view of the model the call reads with, taken when it starts (ADR-0152).
	m *modelView
	// release lets go of what the call opened (the definitions of a request that change them); it runs when the handler ends.
	release func()
	// kgRefs holds the KGs the call has named, by what was written (kgRef).
	kgRefs map[string]kgread.KGRef
	// unstored says that no cache may keep the answer, so it has no entity tag (noStore).
	unstored bool
}

// v is the view of the model the call reads with: the one it took when it started, or, for a call made outside a route, the one the
// server holds when it first needs one.
func (c *call) v() *modelView {
	if c.m == nil {
		c.m = c.s.view()
	}
	return c.m
}

// writeJSON writes a JSON body with its status and media type.
func (c *call) writeJSON(status int, mediaType string, body any) {
	data, err := json.Marshal(body)
	if err != nil {
		c.s.log.Error("cannot encode a response", "error", err, "trace_id", c.trace)
		status, mediaType = http.StatusInternalServerError, problemMediaType
		fallback, _ := json.Marshal(contract.NewErrorAnswer("server.internal", nil, c.trace, nil, nil))
		data = fallback
	}
	c.w.Header().Set("Content-Type", mediaType)
	c.w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	c.w.WriteHeader(status)
	_, _ = c.w.Write(data)
	c.remember(status, data)
}

// envelope is the shape of every success answer: data and meta (rest-api.md 3-2).
type envelope struct {
	Data any            `json:"data"`
	Meta map[string]any `json:"meta"`
}

// ok writes a 200 answer; trace_id is added to meta.
func (c *call) ok(data any, meta map[string]any) {
	if meta == nil {
		meta = map[string]any{}
	}
	// every list read by GET has an entity tag, made from what the caller reads (the trace id is not in it), and answers 304 to a tag that is still current
	// (ADR-0253 decision 6); a list that sets its own tag keeps it
	if c.r.Method == http.MethodGet && c.w.Header().Get("ETag") == "" && c.storable() && isList(data) {
		raw, _ := json.Marshal(map[string]any{"data": data, "meta": meta})
		if c.notModified(digestETag(raw)) {
			return
		}
	}
	meta["trace_id"] = c.trace
	c.writeJSON(http.StatusOK, jsonMediaType, envelope{Data: data, Meta: meta})
}

// allowedAction is one entry of meta.allowed_actions (rest-api.md section 4).
type allowedAction struct {
	Action     string  `json:"action"`
	Allowed    bool    `json:"allowed"`
	ReasonCode *string `json:"reason_code"`
}

// allowedActions lists what the subject may do with a resource. The type
// registry offers one action in this step: edit (the edit_definitions ability
// of the role table); the proposal flow that performs it comes later.
func (c *call) allowedActions(kind, id string) []allowedAction {
	d := c.s.authz.Decide(c.subject, access.AbilityEditDefinitions, access.Target{Kind: kind, ID: id})
	entry := allowedAction{Action: "edit", Allowed: d.Allowed}
	if !d.Allowed {
		reason := d.ReasonCode
		entry.ReasonCode = &reason
	}
	return []allowedAction{entry}
}

// quote makes a strong entity tag from a hash text.
func quote(hash string) string { return `"` + hash + `"` }

// digestETag is the entity tag of bytes: the hex SHA-256 in quotes.
func digestETag(data []byte) string {
	sum := sha256.Sum256(data)
	return quote(hex.EncodeToString(sum[:]))
}

// notModified sets ETag and the caching headers and, when the request's
// If-None-Match already names this tag, answers 304 and returns true. A GET
// whose answer depends on the caller (the token) varies on Authorization.
func (c *call) notModified(etag string) bool {
	h := c.w.Header()
	h.Set("ETag", etag)
	h.Set("Cache-Control", "private, no-cache")
	h.Add("Vary", "Authorization")
	if !matchesETag(c.r.Header.Get("If-None-Match"), etag) {
		return false
	}
	c.w.WriteHeader(http.StatusNotModified)
	return true
}

// matchesETag implements the weak comparison of If-None-Match: a list of tags,
// each optionally weak, or *.
func matchesETag(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == etag {
			return true
		}
	}
	return false
}

// tagOf is the ETag of the single resource whose answer is data: a hash of its text, so that the tag changes with whatever the caller reads (ADR-0245). A
// resource that has a number of its own for each change (a branch, a proposal) says that instead.
func tagOf(data any) string {
	raw, err := json.Marshal(data)
	if err != nil {
		return `"0"`
	}
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}

// isList says whether the data of an answer is a list.
func isList(data any) bool {
	if data == nil {
		return false
	}
	return reflect.TypeOf(data).Kind() == reflect.Slice
}
