package pgschema

import "strings"

// The columns of the shared tables of the runs (migration 0006 of adapter.pgconn). The migration is a file of
// SQL that this package cannot read, so a test of the executor holds the two to each other: the columns here are
// the columns of the tables the migration made.
const (
	ColRunNo      = "run_no"
	ColKGID       = "kg_id"
	ColSourceID   = "source_id"
	ColDatasetID  = "dataset_id"
	ColStage      = "stage"
	ColTrigger    = "trigger_kind"
	ColApplyMode  = "apply_mode"
	ColRecvData   = "recv_dataset_no"
	ColRecvPage   = "recv_page"
	ColRecvToken  = "recv_token"
	ColCalcJob    = "calc_job"
	ColCalcPart   = "calc_part"
	ColVolPart    = "volatile_part"
	ColSettleJob  = "settle_job"
	ColSettlePart = "settle_part"
	ColCounts     = "counts"
	ColApplyID    = "apply_id"
	ColDefSetHash = "definition_set_hash"
	ColFingerpr   = "change_fingerprint"
	ColOwner      = "owner"
	ColAttempt    = "attempt"
	ColLeaseUntil = "lease_until"
	ColStartedAt  = "started_at"
	ColUpdatedAt  = "updated_at"
	ColEndedAt    = "ended_at"
	ColEndClass   = "end_class"
	ColEndCode    = "end_code"
	ColEndReason  = "end_reason"
	// ColSignalPending is the time of the first signal of a receiving webhook that has not been taken (migration 0007).
	ColSignalPending = "signal_pending_at"
	// ColSignalRef is the webhook and the Webhook-Id of that signal ("<webhook>/<message>"), and ColSignalRefusedCode, ColSignalRefusedReason and ColSignalRefusedAt the last cause that
	// refused the run of the signal (migration 0037).
	ColSignalRef           = "signal_ref"
	ColSignalRefusedCode   = "signal_refused_code"
	ColSignalRefusedReason = "signal_refused_reason"
	ColSignalRefusedAt     = "signal_refused_at"
	// ColAccept and ColCancelAsked are the safeguards a run accepted and the time a person asked to cancel it (migration 0011,
	// TableSyncRunRequest).
	ColAccept      = "accept"
	ColCancelAsked = "cancel_requested_at"
	// ColAppliedRules is the number of the rules of the computation a source applied last by, 0 for none known (migration 0013).
	ColAppliedRules = "applied_computation_rules"
	// ColDefSetNo is the number D-n of the definition set a run took when it was opened (migration 0014, TableSyncRunDefinitions); its
	// effective hash is ColDefSetHash, a name that means a hash of definitions in every table.
	ColDefSetNo = "definition_set_no"
)

// SyncRunRequestColumns lists the columns of sync_run_request in the order the table has them.
func SyncRunRequestColumns() []string { return []string{ColRunNo, ColAccept, ColCancelAsked} }

// SyncRunDefinitionsColumns lists the columns of sync_run_definitions in the order the table has them.
func SyncRunDefinitionsColumns() []string { return []string{ColRunNo, ColDefSetNo, ColDefSetHash} }

// The names of the two partial unique indexes that make the gate of the runs.
const (
	IndexOneOpenRunPerSource = "sync_run_one_open_per_source"
	IndexOneWorkingRunPerKG  = "sync_run_one_working_per_kg"
)

// SyncRunColumns lists the columns of sync_run in the order the table has them.
func SyncRunColumns() []string {
	return []string{
		ColRunNo, ColKGID, ColSrcNo, ColKind, ColTrigger, ColApplyMode, ColStage, ColRecvData, ColRecvPage, ColRecvToken,
		ColCalcJob, ColCalcPart, ColVolPart, ColSettleJob, ColSettlePart, ColCounts, ColApplyID, ColDefSetHash, ColFingerpr,
		ColOwner, ColAttempt, ColLeaseUntil, ColStartedAt, ColUpdatedAt, ColEndedAt, ColEndClass, ColEndCode, ColEndReason,
	}
}

// SourceStateColumns lists the columns of source_state.
func SourceStateColumns() []string {
	return []string{ColSrcNo, ColKGID, ColSourceID, "full_receive", "full_compute", "applied_definition_set", "created_at", ColSignalPending, ColAppliedRules,
		ColSignalRef, ColSignalRefusedCode, ColSignalRefusedReason, ColSignalRefusedAt}
}

// RunSourceSetSQL is the expression of the definition set of the source of a run (ADR-0235): what the run kept in its counts when it was opened
// (counts.source_set, in hex), NULL for a run opened without one. alias is the name of the run's table in the statement.
func RunSourceSetSQL(alias string) string {
	return "decode(" + alias + "." + ColCounts + " ->> 'source_set', 'hex')"
}

// AppliedSourceSetSQL is the expression of the definition set the source numbered srcNo applied last (ADR-0235): the set of the source of the
// newest run of it that the cleaning wrote as applied (counts.applied_set), NULL when no run of it is kept that did.
func AppliedSourceSetSQL(srcNo string) string {
	return "(SELECT decode(a." + ColCounts + " ->> 'applied_set', 'hex') FROM " + TableSyncRun + " a WHERE a." + ColSrcNo + " = " + srcNo + " AND a." + ColCounts +
		" ? 'applied_set' ORDER BY a." + ColRunNo + " DESC LIMIT 1)"
}

// RunOfApplySQL is the expression of the number of the run of the new ingestion flow that an apply id names, or NULL for an apply id that is
// not a run's: a run applies its difference as the apply "run-<number>" (ingest.ApplyIDOf; a test of adapter.pgingest holds the two to each
// other). The store of the KG, which does not know the ingestion, finds by it the run whose apply a change number is of (ADR-0130).
func RunOfApplySQL(applyID string) string {
	return "(CASE WHEN " + applyID + " ~ '^run-[0-9]{1,18}$' THEN substr(" + applyID + ", 5)::bigint END)"
}

// MarkRestoredSourcesSQL marks the sources of a KG that is restored to a change number (ADR-0130, decision 8 of I-7): the next run of the KG
// computes everything (full_compute), and a source whose last applied definition set is not the one the KG had at that change number (the set of
// the last run applied at or before it; none is known when no run was) is received whole too (full_receive). $1 is the KG and $2 the change
// number; the change batches are the table of the storage schema of the KG given.
func MarkRestoredSourcesSQL(changeBatch string) string {
	return "WITH at AS (SELECT r." + ColDefSetHash + " AS set FROM " + changeBatch + " b JOIN " + TableSyncRun + " r ON r." + ColRunNo + " = " +
		RunOfApplySQL("b.apply_id") + " WHERE b.change_seq <= $2 AND r." + ColKGID + " = $1 ORDER BY b.change_seq DESC LIMIT 1) UPDATE " + TableSourceState +
		" s SET full_compute = true, full_receive = s.full_receive OR NOT EXISTS (SELECT 1 FROM at WHERE at.set = s.applied_definition_set) WHERE s." + ColKGID + " = $1"
}

// NewSourceFullComputeSQL is the value of the mark full_compute that a source gets when it is put to a KG (ADR-0098, ADR-0259): the expression
// is true when no source of the KG has applied a definition set, so that the first run of the KG computes everything (as the first run of
// a KG does), and false when one has, so that the first run of a new source reads its own records and the ones that wait, as every run does.
// state is the table of the states of the sources, and kg the expression of the id of the KG.
func NewSourceFullComputeSQL(state, kg string) string {
	return "NOT EXISTS (SELECT 1 FROM " + state + " o WHERE o." + ColKGID + " = " + kg + " AND o.applied_definition_set IS NOT NULL)"
}

// kgDefinitionsLock is the prefix of the key of the lock of the definitions of a KG (LockKGDefinitionsSQL); the key is the prefix and the
// id of the KG.
const kgDefinitionsLock = "praxium-kg-definitions:"

// LockKGDefinitionsSQL takes, until the end of the transaction, the lock of the definitions of the KG $1 (its id) (ADR-0162): exclusive
// for a move of the definitions the KG writes with (adapter.pgstore), shared for the opening of a run of the KG (adapter.pgingest). A
// move then sees every run opened before it, and an opening every move before it, so that a run of another set is never opened between
// the check of a move and its write.
func LockKGDefinitionsSQL(exclusive bool) string {
	fn := "pg_advisory_xact_lock_shared"
	if exclusive {
		fn = "pg_advisory_xact_lock"
	}
	return "SELECT " + fn + "(hashtextextended('" + kgDefinitionsLock + "' || $1, 0))"
}

// RunOfOtherSetSQL finds a run of the KG $1 that is not over, is not waiting for a person and reads by another definition set than the one of the effective
// hash $2, the number of which is not above the number $3 the KG moves to: the lowest number, or no row. A run that keeps no set (no row of sync_run_definitions)
// counts as another (ADR-0156). A run that waits for a person is not one: when it is confirmed it takes the newest set (ADR-0260). A run of a set above the one the KG
// moves to is not one either: it brings the KG on to its own set when it comes to the gate, which it does after the runs of the sets before it (ADR-0156).
func RunOfOtherSetSQL() string {
	return "SELECT r." + ColRunNo + " FROM " + TableSyncRun + " r LEFT JOIN " + TableSyncRunDefinitions + " d ON d." + ColRunNo + " = r." + ColRunNo +
		" WHERE r." + ColKGID + " = $1 AND r." + ColStage + " NOT IN " + quotedList(RunOver()) + " AND r." + ColStage + " <> '" + RunAwaitingConfirmation + "' AND (d." +
		ColRunNo + " IS NULL OR d." + ColDefSetHash + " <> $2) AND (d." + ColRunNo + " IS NULL OR d." + ColDefSetNo + " <= $3) ORDER BY r." + ColRunNo + " LIMIT 1"
}

// KGSetNoSQL reads the number of the definition set the KG $1 writes with: that of the last row of its record of definitions
// (kg_definition_event, ADR-0144), or no row for a KG that has none (it writes with the set 0, what it was made with).
func KGSetNoSQL() string {
	return "SELECT " + ColDefSetNo + " FROM kg_definition_event WHERE " + ColKGID + " = $1 ORDER BY ordinal DESC LIMIT 1"
}

// quotedList is the words as the text of an SQL list of literals.
func quotedList(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = "'" + w + "'"
	}
	return "(" + strings.Join(quoted, ", ") + ")"
}

// SourceDatasetColumns lists the columns of source_dataset.
func SourceDatasetColumns() []string {
	return []string{ColDatasetNo, ColSrcNo, ColDatasetID, "capture_hash", ColDeclRev, "cursor", "captured_at", ColDeclHash}
}

// ColumnsOf lists the columns of a table of the ingestion in the storage schema of a KG, in the order they are
// made. A name that is not one of the tables gives nil.
func ColumnsOf(table string) []string {
	for _, d := range ingestTableDefs() {
		if d.Name != table {
			continue
		}
		var out []string
		for _, c := range d.Cols {
			if name := columnName(c); name != "" {
				out = append(out, name)
			}
		}
		return out
	}
	return nil
}

// columnName is the name that starts a line of a table definition, or "" for a line that is a constraint.
func columnName(line string) string {
	name, _, found := strings.Cut(line, " ")
	if !found || name == "PRIMARY" {
		return ""
	}
	return name
}
