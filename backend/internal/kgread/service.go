package kgread

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// KGSource is the part of the storage port the KG resource reads.
type KGSource interface {
	ListKGs(ctx context.Context) ([]graph.KG, error)
	GetKG(ctx context.Context, ref string) (graph.KG, error)
	Head(ctx context.Context, kg graph.KGID) (graph.Head, error)
}

// Who is the caller of a read as the reader judges it: the account, the highest sensitivity its grants let it read, and whether it asks on the
// channel of an agent (200 rows, 10 seconds).
type Who struct {
	Account string
	Grade   model.Sensitivity
	// Scope is the row scope of a caller whose grants cut the objects it reads by conditions on scope keys (ADR-0204); the reader over the query schema reads the
	// scoped set of the schema for it. Nil is a caller whose rows are not cut.
	Scope *model.RowScope
	Agent bool
	// Filter is what the caller may read by the types its grants cover. Only the reader of the snapshots uses it: the schemas of the query executor
	// have the grade and no type to cut by, so a caller who reads no type whole there is refused (see Service.who).
	Filter query.ReadFilter
}

// Reader makes the built-in reads over a KG: find, get, neighbors and the reachable set. The one implementation runs them as statements over the query
// schema through the executor of the queries, so that these reads, the queries of REST and the tools of MCP stand on one way of reading and one way of
// pinning a read to a version (ADR-0198). An error of a read is one of the codes of the queries, of the storage or a *QueryRefused.
type Reader interface {
	Find(ctx context.Context, who Who, in query.FindInput) (query.Answer[query.FindData], error)
	Get(ctx context.Context, who Who, in query.GetInput) (query.Answer[query.GetData], error)
	Neighbors(ctx context.Context, who Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error)
	Reach(ctx context.Context, who Who, in query.ReachInput) (query.Answer[query.ReachData], error)
}

// BatchReader is a reader that reads many objects in one statement. A reader that is not one is asked for the objects one at a time, pinned to the change number the
// first answer was read at (BatchGet).
type BatchReader interface {
	BatchGet(ctx context.Context, who Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error)
}

// ReaderFor is a reader that can be had for another model: the types and links a question names are those of the model the server holds now (ADR-0152).
type ReaderFor interface {
	With(reg *model.Registry) Reader
}

// Service answers the questions over a KG. It is safe for concurrent use.
type Service struct {
	// Registry is the type registry the read filter is built on.
	Registry *model.Registry
	// Reads makes the built-in reads; nil means the server has no query schema to read them from (see Ready).
	Reads Reader
	// MaxWait is the longest a question waits for a change number (min_seq with wait_timeout); a longer wait_timeout is cut to it and the answer says so in
	// meta.warnings. Zero is query.MaxWaitTimeout.
	MaxWait time.Duration
	// Queries serves the difference of two versions and the list of versions, which still read the snapshots of the store (ADR-0182, ADR-0080).
	Queries *query.Engine
	// KGs says which KGs there are.
	KGs KGSource
	// Log receives the failures of a read that no code of the catalogue names.
	Log *slog.Logger
	// Grants gives the grants of a subject (ADR-0194). Nil means no grants: every caller who may read holds the default grant, the whole scope at open.
	Grants access.GrantBook
	// Now gives the moment grants are judged at; nil means the clock of the process.
	Now func() time.Time
	// Cap is the highest grade this use of the service lets out whatever the grants say (the setting of the MCP interface); empty means none.
	Cap access.Grade
	// Observe is the observability of the product (ADR-0203): the health, the quality, the objectives and the hint that rides on the meta of an answer. Nil means
	// the server judges none: its routes answer server.unavailable and no answer carries a hint.
	Observe *observe.Service
	// Alerts are the alerts of the product (ADR-0216): the issues made from the health, how they were handed over and whether the way they go is well. Nil means the
	// server makes none: its routes answer server.unavailable. They need Observe, which judges what a caller sees.
	Alerts *alert.Service
}

// Capped is the service with a cap on the grade it lets out: the lower of the cap it has and the one given.
func (s *Service) Capped(max access.Grade) *Service {
	c := *s
	if max.Valid() {
		c.Cap = access.LowerGrade(max, orGrade(s.Cap, access.GradeConfidential))
	}
	return &c
}

func orGrade(g, fallback access.Grade) access.Grade {
	if g.Valid() {
		return g
	}
	return fallback
}

// Request is who asks and what they name: the subject and the id of the call (for the log), the KG as the caller wrote
// it (an id, a name or the alias main), and, for the typed forms, the object the call names outside its input (the id
// in the path of a GET), which an answer of "no such object" repeats.
type Request struct {
	Subject access.Subject
	Trace   string
	KG      string
	Object  string
	// Agent says the call is a tool of an agent: its answers are cut at what an agent can take in (ADR-0190).
	Agent bool
}

// Result is an answer that was read: the data, and the meta in the shape of the HTTP answer (rest-api.md 3-2) without
// the trace id, which the adapter adds.
type Result[D any] struct {
	Data D
	Meta map[string]any
	// Reads is what the read touched: the object types and the attributes of them it used. The adapters write it into the read record (ADR-0201). It holds
	// names of the model and no value.
	Reads []access.TypeRead
	// Count is how many results the read gave (items, or one for an object); it goes into the read record with Reads.
	Count int
}

// Ready says whether there is something to read the KGs from; without it every built-in read is server.unavailable.
func (s *Service) Ready() *Problem {
	if s.Reads == nil && s.Queries == nil || s.KGs == nil {
		return &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "queries_not_served"}}
	}
	return nil
}

// ReadyKGs says whether there is a catalog of KGs to read; without one the routes of the KGs answer server.unavailable.
func (s *Service) ReadyKGs() *Problem {
	if s.KGs == nil {
		return &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "no_store"}}
	}
	return nil
}

// ReadyHistory says whether the store can give the difference of two versions and the list of them.
func (s *Service) ReadyHistory() *Problem {
	if s.Queries == nil || s.KGs == nil {
		return &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "no_store"}}
	}
	return nil
}

// WithModel is the service over another model: the same reader over the types and links of reg.
func (s *Service) WithModel(reg *model.Registry) *Service {
	c := *s
	c.Registry = reg
	if f, ok := s.Reads.(ReaderFor); ok {
		c.Reads = f.With(reg)
	}
	return &c
}

// Find asks find with the typed input.
func (s *Service) Find(ctx context.Context, req Request, in query.FindInput) (Result[query.FindData], *Problem) {
	if p := s.Ready(); p != nil {
		return Result[query.FindData]{}, p
	}
	rd, who, p := s.who(ctx, req)
	if p != nil {
		return Result[query.FindData]{}, p
	}
	capped := s.capWait(&in.Common)
	ans, err := rd.Find(ctx, who, in)
	if err != nil {
		return Result[query.FindData]{}, s.Refuse(req, err)
	}
	res := done(s, ans, capped, s.readsOfFind(in, ans.Data), len(ans.Data.Items))
	res.Meta = s.withHint(ctx, req, res.Meta, res.Reads)
	return res, nil
}

// Get asks get with the typed input.
func (s *Service) Get(ctx context.Context, req Request, in query.GetInput) (Result[query.GetData], *Problem) {
	if p := s.Ready(); p != nil {
		return Result[query.GetData]{}, p
	}
	if req.Object == "" {
		req.Object = in.ObjectID
		if in.Identifier != nil {
			req.Object = in.Identifier.Scheme + ":" + in.Identifier.Value
		}
	}
	rd, who, p := s.who(ctx, req)
	if p != nil {
		return Result[query.GetData]{}, p
	}
	capped := s.capWait(&in.Common)
	ans, err := rd.Get(ctx, who, in)
	if err != nil {
		return Result[query.GetData]{}, s.Refuse(req, err)
	}
	res := done(s, ans, capped, readsOfGet(ans.Data), 1)
	res.Meta = s.withHint(ctx, req, res.Meta, res.Reads)
	return res, nil
}

// BatchGet asks for many objects at once with the typed input (REQ-1306): the objects the caller may read, each as get gives it, from one state of the KG. The objects
// it gives count into the objects the account may read in an hour, as those of get do.
func (s *Service) BatchGet(ctx context.Context, req Request, in query.BatchGetInput) (Result[query.BatchGetData], *Problem) {
	if p := s.Ready(); p != nil {
		return Result[query.BatchGetData]{}, p
	}
	rd, who, p := s.who(ctx, req)
	if p != nil {
		return Result[query.BatchGetData]{}, p
	}
	capped := s.capWait(&in.Common)
	var ans query.Answer[query.BatchGetData]
	var err error
	if br, ok := rd.(BatchReader); ok {
		ans, err = br.BatchGet(ctx, who, in)
	} else {
		ans, err = batchByGet(ctx, rd, who, in)
	}
	if err != nil {
		return Result[query.BatchGetData]{}, s.Refuse(req, err)
	}
	res := done(s, ans, capped, readsOfBatch(ans.Data), len(ans.Data.Items))
	res.Meta = s.withHint(ctx, req, res.Meta, res.Reads)
	return res, nil
}

// batchByGet is batch-get for a reader that has no read of many objects: one get for each id. The first answer says the change number it was read at and the
// others are pinned to it, so the objects are of one state of the KG.
func batchByGet(ctx context.Context, rd Reader, who Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error) {
	var zero query.Answer[query.BatchGetData]
	ids, err := query.CheckBatchGet(in)
	if err != nil {
		return zero, err
	}
	out := query.Answer[query.BatchGetData]{Data: query.BatchGetData{Items: []query.GetData{}, NotFound: []string{}}}
	common := in.Common
	for i, id := range ids {
		one, err := rd.Get(ctx, who, query.GetInput{Common: common, ObjectID: id, Include: in.Include})
		switch {
		case err == nil:
		case kernel.CodeOf(err) == query.CodeObjectNotFound:
			out.Data.NotFound = append(out.Data.NotFound, id)
			continue
		default:
			return zero, err
		}
		if i == 0 || len(out.Data.Items) == 0 {
			out.Meta = one.Meta
			seq := one.Meta.AsOf.ChangeSeq
			common.ChangeSeq, common.KGVersionID = &seq, ""
		}
		out.Data.Items = append(out.Data.Items, one.Data)
	}
	out.Meta.ResultComplete = query.ResultComplete{Total: len(out.Data.Items), Returned: len(out.Data.Items)}
	return out, nil
}

// Neighbors asks neighbors with the typed input.
func (s *Service) Neighbors(ctx context.Context, req Request, in query.NeighborsInput) (Result[query.NeighborsData], *Problem) {
	if p := s.Ready(); p != nil {
		return Result[query.NeighborsData]{}, p
	}
	rd, who, p := s.who(ctx, req)
	if p != nil {
		return Result[query.NeighborsData]{}, p
	}
	capped := s.capWait(&in.Common)
	ans, err := rd.Neighbors(ctx, who, in)
	if err != nil {
		return Result[query.NeighborsData]{}, s.Refuse(req, err)
	}
	res := done(s, ans, capped, readsOfNeighbors(ans.Data), len(ans.Data.Items))
	res.Meta = s.withHint(ctx, req, res.Meta, res.Reads)
	return res, nil
}

// Reach asks for the objects that can be reached with the typed input.
func (s *Service) Reach(ctx context.Context, req Request, in query.ReachInput) (Result[query.ReachData], *Problem) {
	if p := s.Ready(); p != nil {
		return Result[query.ReachData]{}, p
	}
	if s.Reads == nil {
		return Result[query.ReachData]{}, FeatureOff("queries", "-queries", "postgres")
	}
	rd, who, p := s.whoFor(ctx, req, true)
	if p != nil {
		return Result[query.ReachData]{}, p
	}
	if who.Filter != nil {
		return Result[query.ReachData]{}, &Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "no_whole_read", "kg": req.KG}}
	}
	capped := s.capWait(&in.Common)
	ans, err := rd.Reach(ctx, who, in)
	if err != nil {
		if req.Object == "" {
			req.Object = in.ObjectID
		}
		return Result[query.ReachData]{}, s.Refuse(req, err)
	}
	return done(s, ans, capped, readsOfReach(ans.Data), len(ans.Data.Items)), nil
}

// Diff asks for the difference of two versions of a KG with the typed input.
func (s *Service) Diff(ctx context.Context, req Request, in query.DiffInput) (Result[query.DiffData], *Problem) {
	if p := s.ReadyHistory(); p != nil {
		return Result[query.DiffData]{}, p
	}
	rf, p := s.ReadFilter(ctx, req)
	if p != nil {
		return Result[query.DiffData]{}, p
	}
	capped := s.capWait(&in.Common)
	ans, err := s.Queries.Diff(ctx, in, rf)
	if err != nil {
		return Result[query.DiffData]{}, s.Refuse(req, err)
	}
	return done(s, ans, capped, readsOfDiff(in, ans.Data), len(ans.Data.Items)), nil
}

// Versions lists the sealed versions of a KG, oldest first.
func (s *Service) Versions(ctx context.Context, req Request) (graph.KG, []graph.Version, *Problem) {
	if p := s.ReadyHistory(); p != nil {
		return graph.KG{}, nil, p
	}
	if _, p := s.seen(ctx, req.Subject, req.KG); p != nil {
		return graph.KG{}, nil, p
	}
	kg, vs, err := s.Queries.Versions(ctx, req.KG)
	if err != nil {
		return kg, nil, s.Refuse(req, err)
	}
	return kg, vs, nil
}

// Refuse maps an error of the storage or of the queries to the problem of the catalogue. An error that names no code
// is logged with the trace id and becomes server.internal.
func (s *Service) Refuse(req Request, err error) *Problem {
	var refused *QueryRefused
	if errors.As(err, &refused) {
		return refusedQuery(refused, req.KG)
	}
	code := kernel.CodeOf(err)
	if p, ok := queryProblems[code]; ok {
		return &Problem{Code: p.code, Params: p.params(err)}
	}
	if reason := mismatchReason(err); reason != "" {
		return &Problem{Code: "conflict.kg_schema_mismatch", Params: map[string]any{"reason": reason, "message": PlainMessage(err)}}
	}
	switch code {
	case query.CodeObjectNotFound:
		return NotFound("object", req.Object)
	case query.CodeVersionNotFound:
		return NotFound("graph_version", query.MissingVersionOf(err))
	case graph.CodeKGNotFound:
		return NotFound("kg", req.KG)
	case graph.CodeGenerationChanged:
		return &Problem{Code: "conflict.generation_changed"}
	case query.CodeHistoryGone:
		return &Problem{Code: "stale.since_too_old", Params: detail(err)}
	case graph.CodeWaitTimeout, graph.CodeNotReadable:
		return &Problem{Code: "stale.min_seq_not_reached", Params: detail(err)}
	case kernel.CodeInvalidValue:
		return &Problem{Code: "invalid_input.field", Params: fieldParams(err)}
	case kernel.CodeUnsupported:
		return &Problem{Code: "server.unavailable", Params: detail(err)}
	}
	s.Log.Error("a read of the KG failed", "error", err, "trace_id", req.Trace)
	return &Problem{Code: "server.internal"}
}

// schemaMismatch is a refusal of a store whose KG does not fit the definitions the server holds (ADR-0149): it says its reason
// (generator_ahead, generator_behind, not_additive for a read). The store's error has the method; this unit does not import the store.
type schemaMismatch interface{ MismatchReason() string }

// mismatchReason is the reason of such a refusal, or "" when err is not one (ADR-0152).
func mismatchReason(err error) string {
	var m schemaMismatch
	if errors.As(err, &m) {
		return m.MismatchReason()
	}
	return ""
}

// NotFound is the answer for a missing or invisible resource (both look alike). id is what the request asked for; it
// is left out when the request named nothing.
func NotFound(resource, id string) *Problem {
	params := map[string]any{"resource": resource}
	if id != "" {
		params["id"] = id
	}
	return &Problem{Code: "not_found.resource", Params: params}
}

func detail(err error) map[string]any { return map[string]any{"detail": err.Error()} }

// fieldParams are the params of invalid_input.field: detail is the error with its code, message the plain sentence
// and field, when the error knows it, the field of the request it is about (the notes of the error shape in
// rest-api.md; the command line and the web UI show them).
func fieldParams(err error) map[string]any {
	params := detail(err)
	params["message"] = PlainMessage(err)
	if field := query.FieldOf(err); field != "" {
		params["field"] = field
	}
	return params
}

// PlainMessage is the text of an error without its code.
func PlainMessage(err error) string {
	var ke *kernel.Error
	if !errors.As(err, &ke) {
		return err.Error()
	}
	if ke.Cause != nil {
		return ke.Message + ": " + ke.Cause.Error()
	}
	return ke.Message
}

// queryProblem is the code of the catalogue a refusal of the queries becomes, and its parameters.
type queryProblem struct {
	code   string
	params func(error) map[string]any
}

var queryProblems = map[kernel.Code]queryProblem{
	query.CodeHiddenFilter:     {"permission.hidden_attribute", detail},
	query.CodeVolatileFilter:   {"invalid_input.filter_field_unknown", detail},
	query.CodeFilterField:      {"invalid_input.filter_field_unknown", detail},
	query.CodeDeprecatedFilter: {"invalid_input.filter_field_deprecated", detail},
	query.CodeSortField:        {"invalid_input.sort_field_unknown", detail},
	query.CodeFieldsUnknown:    {"invalid_input.fields_unknown", detail},
	query.CodeFilterOp:         {"invalid_input.filter_op_unknown", detail},
	query.CodeIncludeUnknown:   {"invalid_input.include_unknown", detail},
	query.CodeCursorInvalid:    {"invalid_input.cursor_invalid", func(error) map[string]any { return nil }},
	query.CodeLimitInvalid:     {"invalid_input.limit_invalid", func(error) map[string]any { return map[string]any{"min": 1, "max": query.MaxLimit} }},
	query.CodeScopeUnsupported: {"invalid_input.param_invalid", func(err error) map[string]any {
		return map[string]any{"param": "scope_id", "detail": err.Error()}
	}},
}

// MetaOf turns an envelope of the queries into the meta of an answer (rest-api.md 3-2): the KG id is `kg`,
// volatile_as_of lies in as_of, and hidden, which only the reads of the snapshots (the difference of two versions) have, says whether anything was hidden.
func MetaOf(env query.Envelope) map[string]any {
	raw, _ := json.Marshal(env)
	var meta map[string]any
	_ = json.Unmarshal(raw, &meta)
	asOf, _ := meta["as_of"].(map[string]any)
	asOf["kg"] = asOf["kg_id"]
	delete(asOf, "kg_id")
	asOf["volatile_as_of"] = meta["volatile_as_of"]
	delete(meta, "volatile_as_of")
	if hidden, ok := meta["hidden"].(map[string]any); ok && env.Hidden != nil {
		hidden["has_hidden"] = env.Hidden.Passed || env.Hidden.Reached
	}
	return meta
}

// OptInt reads an optional change number: empty is nil, a negative or non-number is an error.
func OptInt(text string) (*int64, error) {
	if text == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "not a change number")
	}
	return &n, nil
}

// ParseDuration reads the ISO 8601 durations a client needs: P[nD][T[nH][nM][nS]].
func ParseDuration(text string) (time.Duration, error) {
	rest, ok := strings.CutPrefix(text, "P")
	if !ok || rest == "" {
		return 0, kernel.Errorf(kernel.CodeInvalidValue, "not a duration")
	}
	var total time.Duration
	inTime := false
	num := ""
	for _, r := range rest {
		switch {
		case r == 'T':
			inTime = true
		case r >= '0' && r <= '9' || r == '.':
			num += string(r)
		default:
			n, err := strconv.ParseFloat(num, 64)
			if err != nil {
				return 0, kernel.Errorf(kernel.CodeInvalidValue, "not a duration")
			}
			unit, ok := durationUnit(r, inTime)
			if !ok {
				return 0, kernel.Errorf(kernel.CodeInvalidValue, "not a duration")
			}
			total += time.Duration(n * float64(unit))
			num = ""
		}
	}
	if num != "" {
		return 0, kernel.Errorf(kernel.CodeInvalidValue, "not a duration")
	}
	return total, nil
}

func durationUnit(r rune, inTime bool) (time.Duration, bool) {
	switch {
	case r == 'D' && !inTime:
		return 24 * time.Hour, true
	case r == 'H' && inTime:
		return time.Hour, true
	case r == 'M' && inTime:
		return time.Minute, true
	case r == 'S' && inTime:
		return time.Second, true
	}
	return 0, false
}
