package httpapi

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// KGAcceptance is the port of POST /v1/kgs/{kg}/definitions:accept (ADR-0142 decision 20, ADR-0164): it takes a KG back to the
// definitions the server holds when the server is behind the definitions the KG writes with, or with dryRun says what it would do. The
// composition root implements it over the PostgreSQL store. A refusal of the storage carries its reason (MismatchReason, as a read's);
// one of the state of the KG says its reason by the method AcceptState (lease_held, apply_in_progress, restoring); a KG that is not
// there is graph.CodeKGNotFound.
type KGAcceptance interface {
	AcceptKGDefinitions(ctx context.Context, kg string, dryRun bool) (KGAccepted, error)
}

// KGAccepted is what an acceptance found and did.
type KGAccepted struct {
	// KG is the id of the KG.
	KG string
	// Outcome is AcceptDone, AcceptWould or AcceptNothing.
	Outcome string
	// From is what the KG writes with, To what the server holds.
	From, To KGDefinitionSide
	// FromSeq is the first change written with the server's definitions; 0 unless the outcome is AcceptDone.
	FromSeq int64
	Leaving []KGLeaving
}

// The outcomes of an acceptance.
const (
	AcceptDone    = "accepted"
	AcceptWould   = "would_accept"
	AcceptNothing = "nothing_to_do"
)

// KGDefinitionSide is a definition set as a KG writes with it or the server holds it. Standard is "" when the record does not say.
type KGDefinitionSide struct {
	SetNo                        int64
	SetHash, ModelHash, Standard string
}

// KGLeaving is what of one type of the shape the server's model has not. Type is "" for a type the model has not.
type KGLeaving struct {
	TypeNo    int
	Type      string
	Attrs     []int
	Whole     bool
	Objects   int64
	Estimated bool
}

// acceptState is a refusal for the state of the KG, which says its reason.
type acceptState interface{ AcceptState() string }

// acceptBody is the body of the request.
type acceptBody struct {
	DryRun bool `json:"dry_run"`
}

// acceptDefinitions serves POST /v1/kgs/{kg}/definitions:accept. A server whose store keeps no record of the definitions of its KGs
// (memory, file) has no port: its KGs always write with what it holds.
func (c *call) acceptDefinitions() {
	kg := c.r.PathValue("kg")
	var body acceptBody
	if !c.readIdempotent(&body) {
		return
	}
	if c.s.accept == nil {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "kg", "id": kg, "reason": "no_definitions_record"})
		return
	}
	got, err := c.s.accept.AcceptKGDefinitions(c.r.Context(), kg, body.DryRun)
	if err != nil {
		c.acceptRefused(kg, err)
		return
	}
	if got.Outcome == AcceptDone {
		c.audit("kg_definitions_accepted", "kg", got.KG, "definition_set_no", got.To.SetNo, "from_change_seq", got.FromSeq)
	}
	c.ok(acceptView(got, body.DryRun), nil)
}

// acceptRefused answers a refusal: the state of the KG, else the mapping of the reads (the storage's reason, a KG that is not there).
func (c *call) acceptRefused(kg string, err error) {
	var st acceptState
	if errors.As(err, &st) {
		c.fail("conflict.state_not_allowed", map[string]any{"resource": "kg", "id": kg, "reason": st.AcceptState()})
		return
	}
	if kernel.CodeOf(err) == graph.CodeKGNotFound {
		c.fail("not_found.resource", map[string]any{"resource": "kg", "id": kg})
		return
	}
	c.failErr(err)
}

// acceptView is the data of the answer.
func acceptView(a KGAccepted, dryRun bool) map[string]any {
	var from any
	if a.Outcome == AcceptDone {
		from = a.FromSeq
	}
	leaving := make([]map[string]any, 0, len(a.Leaving))
	for _, l := range a.Leaving {
		attrs := append([]int{}, l.Attrs...)
		leaving = append(leaving, map[string]any{"type_no": l.TypeNo, "object_type": nullable(l.Type), "attribute_nos": attrs, "whole_type": l.Whole,
			"objects": l.Objects, "estimated": l.Estimated})
	}
	return map[string]any{"kg": a.KG, "dry_run": dryRun, "outcome": a.Outcome, "from": sideView(a.From), "to": sideView(a.To),
		"from_change_seq": from, "leaving": leaving}
}

func sideView(s KGDefinitionSide) map[string]any {
	return map[string]any{"definition_set_no": s.SetNo, "definition_set_hash": s.SetHash, "model_hash": s.ModelHash, "standard_model_hash": nullable(s.Standard)}
}

// nullable is nil for "", the text otherwise.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
