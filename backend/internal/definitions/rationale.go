package definitions

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The reason of a proposal (REQ-219): what made the author change the definitions, what they looked at, what they expect of
// the change and what they weighed against it. It is a record for the one who approves; it never changes what is merged, so
// it is not part of the content hash of the branch.

// The effects on the KG an author may declare.
const (
	// KGEffectNone declares that the results in the KG stay as they are (a display name, a description, a schedule).
	KGEffectNone = "none"
	// KGEffectChange declares that objects, links or values in the KG change.
	KGEffectChange = "change"
)

// Evidence is what the author looked at: a KG version and the query that was asked of it.
type Evidence struct {
	KGVersion string `json:"kg_version,omitempty"`
	Query     string `json:"query,omitempty"`
	Note      string `json:"note,omitempty"`
}

// Intent is the declared effect of a change, in a form that can be compared with the dry run. A count that is left out (nil) is
// not declared. Affects names the object types and link types the author expects the change to reach.
type Intent struct {
	Summary  string   `json:"summary,omitempty"`
	KGEffect string   `json:"kg_effect,omitempty"`
	Adds     *int     `json:"adds,omitempty"`
	Modifies *int     `json:"modifies,omitempty"`
	Removes  *int     `json:"removes,omitempty"`
	Affects  []string `json:"affects,omitempty"`
	// ObjectsDelta and LinksDelta are the net change of the number of objects and links in the KG the author expects: what the candidate KG of the dry run
	// is set against (REQ-219). Left out, nothing is declared.
	ObjectsDelta *int `json:"objects_delta,omitempty"`
	LinksDelta   *int `json:"links_delta,omitempty"`
}

// Migration is how the author says the KG goes from what the definitions made to what the proposal makes, for a change that breaks compatibility (REQ-109): a
// property that is gone or has another name, the identity rule of a feed, a feed that is removed. The dry run on the stored records is what confirms it.
type Migration struct {
	Summary string   `json:"summary"`
	Steps   []string `json:"steps,omitempty"`
}

// Alternative is a way the author weighed and did not take.
type Alternative struct {
	Option string `json:"option"`
	WhyNot string `json:"why_not,omitempty"`
}

// Rationale is the reason of a proposal.
type Rationale struct {
	// TriggerRef is what set the change off: an ID of a problem, a gap of a competency question, an alert or a diagnosis.
	TriggerRef   string        `json:"trigger_ref,omitempty"`
	Evidence     []Evidence    `json:"evidence,omitempty"`
	Intent       *Intent       `json:"intent,omitempty"`
	Alternatives []Alternative `json:"alternatives,omitempty"`
	// Migration is written for a change that breaks compatibility; the proposal is not merged without it.
	Migration *Migration `json:"migration,omitempty"`
}

// The most entries of the lists of a rationale.
const maxRationaleList = 20

// SetRationaleInput records the reason of a proposal.
type SetRationaleInput struct {
	ProposalID string
	Rationale  Rationale
	Actor      Actor
}

// SetRationale records the reason of a proposal that is a draft or in review; it replaces the one there was. Approvals
// that were given are voided when the reason changes, because an approver looked at the other one.
func (s *Service) SetRationale(ctx context.Context, in SetRationaleInput) (Proposal, error) {
	if err := s.checkActor(in.Actor); err != nil {
		return Proposal{}, err
	}
	if err := s.checkRationale(in.Rationale); err != nil {
		return Proposal{}, err
	}
	p, err := s.store.Proposal(ctx, in.ProposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.State != ProposalDraft && p.State != ProposalInReview {
		return Proposal{}, kernel.Errorf(kernel.CodeConflict, "the proposal %q is %s; the reason is written while it is a draft or in review", p.ID, p.State)
	}
	r := in.Rationale
	return s.saveProposal(ctx, p, func(p *Proposal) {
		changed := !sameRationale(p.Rationale, &r)
		if r.empty() {
			p.Rationale = nil
		} else {
			p.Rationale = &r
		}
		if changed && len(p.Approvals) > 0 {
			p.Approvals = nil
			if p.State == ProposalApproved {
				p.State = ProposalInReview
			}
		}
	})
}

func (r Rationale) empty() bool {
	return r.TriggerRef == "" && len(r.Evidence) == 0 && r.Intent == nil && len(r.Alternatives) == 0 && r.Migration == nil
}

func sameRationale(a, b *Rationale) bool {
	if a == nil {
		return b == nil || b.empty()
	}
	if b == nil {
		return a.empty()
	}
	return rationaleKey(*a) == rationaleKey(*b)
}

func rationaleKey(r Rationale) string {
	var sb strings.Builder
	sb.WriteString(r.TriggerRef)
	for _, e := range r.Evidence {
		sb.WriteString("\x00e" + e.KGVersion + "\x01" + e.Query + "\x01" + e.Note)
	}
	if in := r.Intent; in != nil {
		sb.WriteString("\x00i" + in.Summary + "\x01" + in.KGEffect)
		for _, n := range []*int{in.Adds, in.Modifies, in.Removes, in.ObjectsDelta, in.LinksDelta} {
			if n == nil {
				sb.WriteString("\x01-")
			} else {
				sb.WriteString("\x01" + strconv.Itoa(*n))
			}
		}
		sb.WriteString("\x01" + strings.Join(in.Affects, "\x02"))
	}
	for _, a := range r.Alternatives {
		sb.WriteString("\x00a" + a.Option + "\x01" + a.WhyNot)
	}
	if m := r.Migration; m != nil {
		sb.WriteString("\x00m" + m.Summary + "\x01" + strings.Join(m.Steps, "\x02"))
	}
	return sb.String()
}

func (s *Service) checkRationale(r Rationale) error {
	if err := s.checkText("a trigger reference", r.TriggerRef, s.limits.MaxMessageLen, "max_message_len", false); err != nil {
		return err
	}
	if err := overLimit("rationale_evidence", maxRationaleList, len(r.Evidence)); err != nil {
		return err
	}
	if err := overLimit("rationale_alternatives", maxRationaleList, len(r.Alternatives)); err != nil {
		return err
	}
	if err := s.checkEvidence(r.Evidence); err != nil {
		return err
	}
	if err := s.checkAlternatives(r.Alternatives); err != nil {
		return err
	}
	if err := s.checkMigration(r.Migration); err != nil {
		return err
	}
	return s.checkIntent(r.Intent)
}

func (s *Service) checkMigration(m *Migration) error {
	if m == nil {
		return nil
	}
	if strings.TrimSpace(m.Summary) == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "a migration says in a sentence how the KG goes from what it is to what the change makes")
	}
	if err := overLimit("rationale_migration_steps", maxRationaleList, len(m.Steps)); err != nil {
		return err
	}
	return s.checkText("a migration", m.Summary+strings.Join(m.Steps, ""), s.limits.MaxMessageLen, "max_message_len", false)
}

func (s *Service) checkEvidence(list []Evidence) error {
	for _, e := range list {
		if e.KGVersion == "" && e.Query == "" && e.Note == "" {
			return kernel.Errorf(kernel.CodeInvalidValue, "an evidence names a KG version, a query or a note")
		}
		if err := s.checkText("evidence", e.KGVersion+e.Query+e.Note, s.limits.MaxMessageLen, "max_message_len", false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) checkAlternatives(list []Alternative) error {
	for _, a := range list {
		if strings.TrimSpace(a.Option) == "" {
			return kernel.Errorf(kernel.CodeInvalidValue, "an alternative names the option that was weighed")
		}
		if err := s.checkText("an alternative", a.Option+a.WhyNot, s.limits.MaxMessageLen, "max_message_len", false); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) checkIntent(in *Intent) error {
	if in == nil {
		return nil
	}
	if err := s.checkText("an intent", in.Summary, s.limits.MaxMessageLen, "max_message_len", false); err != nil {
		return err
	}
	if in.KGEffect != "" && in.KGEffect != KGEffectNone && in.KGEffect != KGEffectChange {
		return kernel.Errorf(kernel.CodeInvalidValue, "the effect on the KG is %q or %q, not %q", KGEffectNone, KGEffectChange, in.KGEffect)
	}
	for _, n := range []*int{in.Adds, in.Modifies, in.Removes} {
		if n != nil && *n < 0 {
			return kernel.Errorf(kernel.CodeInvalidValue, "a declared count of items is zero or more")
		}
	}
	if err := overLimit("rationale_affects", maxRationaleList*5, len(in.Affects)); err != nil {
		return err
	}
	if slices.ContainsFunc(in.Affects, func(a string) bool { return strings.TrimSpace(a) == "" }) {
		return kernel.Errorf(kernel.CodeInvalidValue, "a type an intent says it reaches has a name")
	}
	return nil
}
