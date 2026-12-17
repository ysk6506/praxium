-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0037: where the signal that waits came from and why its run was refused, kept in the row of the source (ADR-0256 decision 8).
--
-- source_state keeps the time of the first signal of a receiving webhook that no run has answered (signal_pending_at, migration 0007). The webhook and the Webhook-Id of that signal
-- (signal_ref, "<webhook>/<message>"; the run it starts says them as its trigger_ref) and the last cause that refused the run of the signal (its code, its words taken out of the
-- shapes of a secret before they are written, and when) were kept in the memory of the server that took the signal, so a server that started again, or another server, did not say them.
-- They are in the row now, beside the mark: signal_ref is set with the mark and goes with it when a run takes it, and the refusal stays until a run starts or a later refusal has another code.
-- This is an expand step: it adds four columns that may be empty, and a row written before it has none.
ALTER TABLE source_state ADD COLUMN signal_ref text COLLATE "C";
ALTER TABLE source_state ADD COLUMN signal_refused_code text COLLATE "C";
ALTER TABLE source_state ADD COLUMN signal_refused_reason text;
ALTER TABLE source_state ADD COLUMN signal_refused_at timestamptz;
