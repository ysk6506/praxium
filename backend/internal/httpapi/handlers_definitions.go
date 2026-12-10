package httpapi

import (
	"context"
	"errors"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"log/slog"
	"time"
)

// The routes of the definitions a server holds (ADR-0162): a reload asks the server to follow the head of the definitions now and says
// what came of it, and the status says what the server holds, the head it read last and the set each KG writes with. They are the
// transport of the following of the server (cmd/praxium); they never read the definitions or the store themselves.

// DefinitionsService is what the routes need of the following of the server.
type DefinitionsService interface {
	// Reload follows the head now (a head read after the call came, ADR-0162) and gives the status after it.
	Reload(ctx context.Context) (DefinitionsStatus, error)
	// Status gives what the server holds and what each KG writes with now.
	Status(ctx context.Context) (DefinitionsStatus, error)
	// Summary is what the readiness probe says of it, read without a store: it costs nothing.
	Summary() DefinitionsSummary
}

// DefinitionsStatus is the answer of the routes.
type DefinitionsStatus struct {
	// Store is where the server reads the definitions: "file" (the file of its data folder) or "none" (it reads none and holds the
	// standard model alone).
	Store string
	// Held is the set the server holds; Head is the set it read last, nil when it read none it could put together.
	Held DefinitionSetRef
	Head *DefinitionSetRef
	// Failure is why the server does not hold the head it read last; nil when it does.
	Failure *DefinitionsFailure
	// KGs are the KGs that follow the set the server holds, by id: an empty list for a store that has no physical shape (memory, file).
	KGs []KGDefinitions
	// CheckedAt is when the server last followed the head; zero when it never did.
	CheckedAt time.Time
}

// DefinitionSetRef is a definition set D-n by its number and its effective hash.
type DefinitionSetRef struct {
	No   int64
	Hash string
}

// DefinitionsFailure is why a head was not held: a code and what to do next.
type DefinitionsFailure struct {
	Code, Message string
}

// KGDefinitions is the set one KG writes with and where it stands against the set the server holds.
type KGDefinitions struct {
	KG, Name string
	Applied  DefinitionSetRef
	// FromSeq is the change number the KG writes with its set from; 0 for a KG that writes with what it was made with.
	FromSeq int64
	// State is followed, follow_pending, server_behind, not_additive, generator_ahead, generator_behind or unavailable; Reason says why
	// for every state but followed.
	State, Reason string
}

// DefinitionsSummary is what the readiness probe says of the definitions.
type DefinitionsSummary struct {
	HeldNo         int64
	HeadFollowed   bool
	KGsNotFollowed int
}

func definitionsRoutes() []routeSpec {
	return []routeSpec{
		get("/v1/definitions-status", reader, (*call).definitionsStatus),
		post("/v1/definitions:reload", operators, (*call).reloadDefinitions),
	}
}

// definitionsStatus serves GET /v1/definitions-status.
func (c *call) definitionsStatus() {
	if _, ok := c.getQuery(nil); !ok {
		return
	}
	st, err := c.definitionsOf(func(svc DefinitionsService) (DefinitionsStatus, error) { return svc.Status(c.r.Context()) })
	if err != nil {
		c.definitionsFailed(err)
		return
	}
	// the KGs a caller reads nothing of are not in the list: what set a KG is at says that the KG is there (REQ-1230)
	kept := st.KGs[:0:0]
	for _, k := range st.KGs {
		if c.v().read.CheckKG(c.r.Context(), kgread.Request{Subject: c.subject, KG: k.KG}) == nil {
			kept = append(kept, k)
		}
	}
	st.KGs = kept
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(definitionsView(st), nil)
}

// reloadDefinitions serves POST /v1/definitions:reload: the server follows the head now and says what it holds then. A reload that is
// sent twice with the same Idempotency-Key gives the first answer again; any other reload follows once more.
func (c *call) reloadDefinitions() {
	if !c.readIdempotent(&struct{}{}) {
		return
	}
	st, err := c.definitionsOf(func(svc DefinitionsService) (DefinitionsStatus, error) { return svc.Reload(c.r.Context()) })
	if err != nil {
		c.definitionsFailed(err)
		return
	}
	c.audit("definitions_reloaded", "held_set_no", st.Held.No, "followed", st.Failure == nil)
	c.w.Header().Set("Cache-Control", "no-store")
	c.ok(definitionsView(st), nil)
}

// definitionsOf asks the service of the server. A server put together without one holds its model as it is: it reads no definitions
// and its model is the set 0, which nothing follows.
func (c *call) definitionsOf(ask func(DefinitionsService) (DefinitionsStatus, error)) (DefinitionsStatus, error) {
	if c.s.defs == nil {
		held := DefinitionSetRef{Hash: c.v().reg.Hash().String()}
		return DefinitionsStatus{Store: "none", Held: held, Head: &held, KGs: []KGDefinitions{}}, nil
	}
	return ask(c.s.defs)
}

// definitionsFailed answers a service that could not answer: a caller that went away or a deadline, or a failure of the server.
func (c *call) definitionsFailed(err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		c.fail("server.unavailable", map[string]any{"reason": "the following of the definitions did not end in time"})
		return
	}
	c.s.log.Error("praxium could not say what it holds of the definitions", slog.String("error", err.Error()), slog.String("trace_id", c.trace))
	c.fail("server.internal", nil)
}

// definitionsView is the data of an answer of the routes.
func definitionsView(st DefinitionsStatus) map[string]any {
	kgs := make([]map[string]any, 0, len(st.KGs))
	for _, k := range st.KGs {
		kgs = append(kgs, map[string]any{"kg": k.KG, "name": k.Name, "applied_set_no": k.Applied.No, "applied_set_hash": k.Applied.Hash,
			"from_seq": k.FromSeq, "state": k.State, "reason": textOrNil(k.Reason)})
	}
	out := map[string]any{"definition_store": st.Store, "held": setView(st.Held), "head": nil, "failure": nil, "kgs": kgs, "checked_at": nil}
	if st.Head != nil {
		out["head"] = setView(*st.Head)
	}
	if st.Failure != nil {
		out["failure"] = map[string]any{"code": st.Failure.Code, "message": st.Failure.Message}
	}
	if !st.CheckedAt.IsZero() {
		out["checked_at"] = st.CheckedAt.UTC().Format(time.RFC3339)
	}
	return out
}

func setView(s DefinitionSetRef) map[string]any {
	return map[string]any{"set_no": s.No, "set_hash": s.Hash}
}
