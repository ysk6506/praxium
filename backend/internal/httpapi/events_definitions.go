package httpapi

import (
	"log/slog"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/events"
)

// The events of the definitions (ADR-0224): a proposal that was made or came to another state, and a set of the definitions that was made. The definitions
// service tells every write it makes (definitions.Service.Observe), whichever route, the merge queue or revert made it, and this turns what it tells into
// events. The events carry ids, states and numbers; who may read them is judged when they are read (handlers_events_more.go).

// emit appends an event to the log. An event the log refuses is said in the log of the server and does not stop the call.
func (s *Server) emit(kind string, res events.Resource, kg string, data map[string]any) {
	if _, err := s.events.Append(kind, res, kg, data); err != nil {
		s.log.Warn("an event could not be made", slog.String("kind", kind), slog.String("error", err.Error()))
	}
}

// observeDefinitions has the service of the definitions tell the events of the server what it writes.
func (s *Server) observeDefinitions(svc *definitions.Service) {
	if svc != nil {
		svc.Observe(s.tellDefinitions)
	}
}

// tellDefinitions is what the definitions service tells after a write.
func (s *Server) tellDefinitions(n definitions.Notice) {
	for _, p := range n.Proposals {
		data := map[string]any{"proposal_id": p.ID, "branch_id": p.BranchID, "to": string(p.To), "approvals": p.Approvals}
		if p.From != "" {
			data["from"] = string(p.From)
		}
		if p.CloseReason != "" {
			data["close_reason"] = string(p.CloseReason)
		}
		if p.MergedSetNo > 0 {
			data["set_no"] = p.MergedSetNo
		}
		s.emit(events.KindProposalState, events.Resource{Type: "proposals", ID: p.ID}, "", data)
	}
	if n.Set != nil {
		s.tellDefinitionSet(n.Set.No, string(n.Set.Origin), n.Set.ProposalID)
	}
}

// tellDefinitionSet tells that the set of the definitions is a new one (origin is how it came to be).
func (s *Server) tellDefinitionSet(no int64, origin, proposal string) {
	if origin == "" {
		origin = string(definitions.OriginChange)
	}
	data := map[string]any{"set_no": no, "origin": origin}
	if proposal != "" {
		data["proposal_id"] = proposal
	}
	s.emit(events.KindDefinitionMerged, events.Resource{Type: "definition-sets", ID: strconv.FormatInt(no, 10)}, "", data)
}
