// Package proposalcheck judges a proposal of definitions before it is approved and merged (ADR-0187): the risk grade R0 to R3
// that is computed from the change and not claimed by its author (REQ-220), what the grade asks of the approvals, the dry run
// that sets what the author declared against what the change does (REQ-219), and the reuse of a dry run and the budget of
// one principal for it (REQ-221). It reads the bodies of the sources, the mappings and the organization properties; it stores
// nothing and reaches no store.
package proposalcheck
