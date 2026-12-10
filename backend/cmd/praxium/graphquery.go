package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The Cypher query on the copy of a KG (ADR-0207): a read, through GRAPH.RO_QUERY, on the graph the KG is copied into. The desk is what the REST route and the
// MCP tool are the transport of. It judges what the graph has no way to judge (the copy has no access control of the KG): the caller reads the whole KG
// (the adapter has settled that and gives its grade), the grade is at least the highest sensitivity the graph holds, and the graph has been loaded. Every
// run goes to the audit record with the hash of the query and the number of rows, never the text or a value.

// graphQueryGrace is how long after the timeout given to the server the desk waits for its answer: the server stops the query, and this is the time it
// has to say so.
const graphQueryGrace = 3 * time.Second

// cypherDesk implements kgread.CypherReader.
type cypherDesk struct {
	cp    *falkorCopy
	audit access.AuditLog
	log   *slog.Logger
	clock kernel.Clock
	// limits are the limits of an account for the calls of the REST route, the same instance the MCP interface counts with (ADR-0213), so the objects an account reads in an hour are one count; the MCP interface counts around every tool, so a call by it is not counted twice.
	limits *kgread.AccountLimits
}

var _ kgread.CypherReader = (*cypherDesk)(nil)

// cypher gives the port of the Cypher query over the graph desk; limits are the limits of an account of the REST route (nil: none).
func (g *graphDesk) cypher(limits *kgread.AccountLimits) *cypherDesk {
	if g == nil {
		return nil
	}
	return &cypherDesk{cp: g.cp, audit: g.audit, log: g.log, clock: g.clock, limits: limits}
}

// reader is the port of kg_cypher, with no limits of its own (the MCP handler counts them); a server without the desk gives nil, not a typed nil.
func (g *graphDesk) reader() kgread.CypherReader {
	if g == nil {
		return nil
	}
	return g.cypher(nil)
}

// graphQueryRun is what the audit line says of a call, filled as the call goes.
type graphQueryRun struct {
	hash      string
	kgName    string
	kgID      string
	graph     string
	level     model.Sensitivity
	rows      int
	truncated bool
	seq       int64
	outcome   string
	reason    string
}

func queryHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return "sha256:" + hex.EncodeToString(sum[:16])
}

func (d *cypherDesk) Cypher(ctx context.Context, req kgread.CypherRequest) (kgread.CypherAnswer, *kgread.Problem) {
	if p := req.Normalize(); p != nil {
		return kgread.CypherAnswer{}, p
	}
	start := d.clock.Now()
	run := &graphQueryRun{hash: queryHash(req.Query), kgName: req.KG, outcome: access.OutcomeFailed}
	ans, p := d.run(ctx, req, run)
	d.record(ctx, req, run, p, d.clock.Now().Sub(start))
	return ans, p
}

// halt is why a call stopped: how the record says it ended, the reason, and what the caller is told.
type halt struct {
	outcome, reason string
	p               *kgread.Problem
}

func stop(outcome, reason string, p *kgread.Problem) *halt { return &halt{outcome, reason, p} }

// run is the call after the request is known to be well formed; p is what the caller is told, and run what the record says.
func (d *cypherDesk) run(ctx context.Context, req kgread.CypherRequest, run *graphQueryRun) (kgread.CypherAnswer, *kgread.Problem) {
	ans, h := d.attempt(ctx, req, run)
	if h != nil {
		run.outcome, run.reason = h.outcome, h.reason
		return kgread.CypherAnswer{}, h.p
	}
	return ans, nil
}

func (d *cypherDesk) attempt(ctx context.Context, req kgread.CypherRequest, run *graphQueryRun) (kgread.CypherAnswer, *halt) {
	kg, place, h := d.locate(ctx, req, run)
	if h != nil {
		return kgread.CypherAnswer{}, h
	}
	release, p := d.enter(req)
	if p != nil {
		return kgread.CypherAnswer{}, stop(access.OutcomeRefused, p.Code, p)
	}
	if release != nil {
		defer release()
	}
	cfg, err := d.cp.connection(ctx, place)
	if err != nil {
		return kgread.CypherAnswer{}, stop(access.OutcomeFailed, string(kernel.CodeOf(err)), d.unavailable(err))
	}
	cfg.Timeout = time.Duration(req.TimeoutMS)*time.Millisecond + graphQueryGrace
	callCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()
	cli, err := falkorsink.Dial(callCtx, cfg)
	if err != nil {
		return kgread.CypherAnswer{}, stop(access.OutcomeFailed, string(kernel.CodeOf(err)), d.unavailable(err))
	}
	defer func() { _ = cli.Close() }()
	g, h := d.loaded(callCtx, cli, kg, place, req, run)
	if h != nil {
		return kgread.CypherAnswer{}, h
	}
	began := d.clock.Now()
	res, err := cli.ReadQuery(callCtx, place.graph, req.Query, req.Params, req.MaxRows, time.Duration(req.TimeoutMS)*time.Millisecond)
	elapsed := d.clock.Now().Sub(began)
	if err != nil {
		reason, p := d.queryFailure(err, elapsed, req.TimeoutMS)
		return kgread.CypherAnswer{}, stop(access.OutcomeFailed, reason, p)
	}
	run.outcome, run.rows, run.truncated = access.OutcomeOK, len(res.Rows), res.Truncated
	if req.Channel == kgread.CypherREST && d.limits != nil {
		d.limits.Read(req.Subject.ID, len(res.Rows)) // the rows count against the objects the account may read in an hour
	}
	return kgread.CypherAnswer{Columns: res.Columns, Rows: res.Rows, Truncated: res.Truncated, ElapsedMS: elapsed.Milliseconds(), Graph: g}, nil
}

// locate finds the KG and the place of its graph and checks the grade of the caller against what the place allows, before any connection is made.
func (d *cypherDesk) locate(ctx context.Context, req kgread.CypherRequest, run *graphQueryRun) (graph.KG, falkorPlace, *halt) {
	var none falkorPlace
	kg, err := d.cp.kgs.GetKG(ctx, req.KG)
	if err != nil {
		if kernel.CodeOf(err) == graph.CodeKGNotFound || kernel.CodeOf(err) == kernel.CodeNotFound {
			return kg, none, stop(access.OutcomeRefused, "kg_not_found", kgread.NotFound("kg", req.KG))
		}
		d.log.Error("the KG of a Cypher query cannot be read", slog.String("error", err.Error()))
		return kg, none, stop(access.OutcomeFailed, "kg_read_failed", &kgread.Problem{Code: "server.unavailable"})
	}
	run.kgID, run.kgName = kg.ID.String(), kg.Name
	place, ok, err := d.cp.place(ctx, kg)
	switch {
	case err != nil && !ok:
		d.log.Error("the place of a Cypher query cannot be read", slog.String("error", err.Error()))
		return kg, none, stop(access.OutcomeFailed, "place_failed", &kgread.Problem{Code: "server.unavailable"})
	case !ok:
		return kg, none, stop(access.OutcomeRefused, "kg_not_copied", &kgread.Problem{Code: "conflict.state_not_allowed",
			Params: map[string]any{"resource": "kg", "id": kg.Name, "reason": "kg_not_copied"}})
	case err != nil:
		return kg, none, stop(access.OutcomeRefused, "graph_name", &kgread.Problem{Code: "conflict.state_not_allowed",
			Params: map[string]any{"resource": "kg", "id": kg.Name, "reason": "graph_name_invalid"}})
	}
	run.graph, run.level = place.graph, place.max
	if !kgread.CypherAllowed(req.Grade, place.max) {
		return kg, none, stop(access.OutcomeDenied, "grade_below_graph", gradeProblem(kg.Name, place.max))
	}
	return kg, place, nil
}

// loaded reads the meta node of the graph, which says what the graph holds, and checks the grade of the caller against the higher of that and the place.
func (d *cypherDesk) loaded(ctx context.Context, cli *falkorsink.Client, row graph.KG, place falkorPlace, req kgread.CypherRequest, run *graphQueryRun) (kgread.CypherGraph, *halt) {
	kg := row.Name
	meta, found, err := cli.MetaRead(ctx, place.graph)
	if err != nil {
		return kgread.CypherGraph{}, stop(access.OutcomeFailed, string(kernel.CodeOf(err)), d.unavailable(err))
	}
	if !found {
		return kgread.CypherGraph{}, stop(access.OutcomeRefused, "graph_not_loaded", &kgread.Problem{Code: "conflict.state_not_allowed",
			Params: map[string]any{"resource": "kg", "id": kg, "reason": "graph_not_loaded"}})
	}
	g := graphOf(place.graph, meta)
	run.seq = g.AppliedSeq
	// the level the graph holds is what its meta node says (what was copied into it), the higher of that and what the place allows
	if level := model.Sensitivity(g.MaxSensitivity); level.Valid() && level.Rank() > run.level.Rank() {
		run.level = level
	}
	if !kgread.CypherAllowed(req.Grade, run.level) {
		return g, stop(access.OutcomeDenied, "grade_below_graph", gradeProblem(kg, run.level))
	}
	// a graph that holds another set of properties than the one copied now may hold a value the model no longer lets out (a sensitivity raised): it is not read
	// until it is made again, which is started now when nothing has started it (ADR-0217)
	if d.cp.staleMeta(place, meta) {
		d.cp.setStale(row.ID, true)
		d.cp.kick(row.ID)
		return g, stop(access.OutcomeRefused, "graph_rebuilding", &kgread.Problem{Code: "conflict.state_not_allowed", RetryAfter: graphRebuildRetry,
			Params: map[string]any{"resource": "kg", "id": kg, "reason": "graph_rebuilding", "retry_after_seconds": graphRebuildRetry}})
	}
	return g, nil
}

func gradeProblem(kg string, level model.Sensitivity) *kgread.Problem {
	return &kgread.Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "graph_sensitivity", "kg": kg, "graph_max_sensitivity": string(level)}}
}

// enter counts a call of the REST route against the limits of the account; the MCP interface has counted its own.
func (d *cypherDesk) enter(req kgread.CypherRequest) (func(), *kgread.Problem) {
	if req.Channel != kgread.CypherREST || d.limits == nil {
		return nil, nil
	}
	return d.limits.Enter(req.Subject.ID)
}

// unavailable is the problem of a failure that is not the query's: the graph store cannot be reached, logged in to, or its secret opened. The cause is
// logged with the trace; the caller is told which kind of failure it was, by code.
func (d *cypherDesk) unavailable(err error) *kgread.Problem {
	d.log.Warn("a Cypher query could not reach the graph store", slog.String("code", string(kernel.CodeOf(err))), slog.String("error", errText(err)))
	return &kgread.Problem{Code: "server.unavailable", Params: map[string]any{"reason": "graph_store_unavailable", "failure": string(kernel.CodeOf(err))}}
}

// queryFailure turns a failure of the read into a reason and a problem. The words of the server are not read to decide anything: a query that the server
// answered with an error after it ran as long as it was given is a timeout by the clock, and every other error of the query is the caller's, shown with
// what the server said (it holds no secret, and the password is scrubbed from it).
func (d *cypherDesk) queryFailure(err error, elapsed time.Duration, timeoutMS int) (string, *kgread.Problem) {
	limit := time.Duration(timeoutMS) * time.Millisecond
	switch kernel.CodeOf(err) {
	case falkorsink.CodeTooLarge:
		return "result_too_large", &kgread.Problem{Code: "invalid_input.query_failed", Params: map[string]any{"reason": "result_too_large",
			"message": "the answer is larger than this server hands out: narrow the query (RETURN fewer values, add LIMIT)"}}
	case falkorsink.CodeTimeout:
		return "timeout", timeoutProblem(timeoutMS)
	case falkorsink.CodeQuery:
		if limit > 0 && elapsed >= limit-limit/10 {
			return "timeout", timeoutProblem(timeoutMS)
		}
		return "query_failed", &kgread.Problem{Code: "invalid_input.query_failed", Params: map[string]any{"reason": "graph_query_failed", "message": "FalkorDB refused or failed the query",
			"value": errText(err)}}
	}
	var ke *kernel.Error
	if errors.As(err, &ke) {
		return string(ke.Code), d.unavailable(err)
	}
	return "failed", d.unavailable(err)
}

func timeoutProblem(ms int) *kgread.Problem {
	return &kgread.Problem{Code: "invalid_input.query_failed", Params: map[string]any{"reason": "timeout", "timeout_ms": ms,
		"message": "the query did not finish in the time it was given: narrow it or ask for more time (timeout_ms, at most 30000)"}}
}

// graphOf reads what the meta node says of the graph.
func graphOf(name string, meta map[string]any) kgread.CypherGraph {
	text := func(k string) string { s, _ := meta[k].(string); return s }
	num := func(k string) int64 { n, _ := meta[k].(int64); return n }
	return kgread.CypherGraph{Name: name, KG: text("kg"), KGVersionID: text("kg_version_id"), AppliedSeq: num("applied_seq"), Generation: num("generation"),
		LoadedAt: text("loaded_at"), SchemaVersion: num("schema_version"), MaxSensitivity: text("max_sensitivity")}
}

// record writes the call to the audit record: who, which KG, the hash of the query, the rows and how it went. A failure to write is logged; the call has been
// answered already, as the record of a query of SQL is (queryAudit).
func (d *cypherDesk) record(ctx context.Context, req kgread.CypherRequest, run *graphQueryRun, p *kgread.Problem, elapsed time.Duration) {
	level := run.level
	if level == "" {
		level = model.SensitivityOpen
	}
	d.log.Info("praxium graph query", slog.String("event", "graph_query"), slog.String("account", req.Subject.ID), slog.String("channel", req.Channel),
		slog.String("kg", run.kgName), slog.String("graph", run.graph), slog.String("query_hash", run.hash), slog.Int("rows", run.rows),
		slog.Duration("elapsed", elapsed), slog.String("outcome", run.outcome), slog.String("reason", run.reason))
	if d.audit == nil {
		return
	}
	detail := map[string]any{"channel": req.Channel, "query_hash": run.hash, "rows": run.rows, "truncated": run.truncated, "elapsed_ms": elapsed.Milliseconds(),
		"grade": string(req.Grade), "graph_max_sensitivity": string(level), "applied_seq": run.seq, "graph": run.graph}
	if run.reason != "" {
		detail["reason"] = run.reason
	}
	if p != nil {
		detail["code"] = p.Code
	}
	targetKind, targetID := "kg", run.kgName
	if run.kgID != "" {
		targetID = run.kgID
	}
	if err := d.audit.Append(ctx, access.AuditEntry{At: d.clock.Now(), Actor: req.Subject.ID, ActorKind: string(req.Subject.Kind), Action: access.ActionGraphQuery,
		TargetKind: targetKind, TargetID: targetID, KG: run.kgName, Outcome: run.outcome, TraceID: req.Trace, Detail: detail}); err != nil {
		d.log.Error("praxium could not write a graph query to the audit record", slog.String("error", err.Error()))
	}
}
