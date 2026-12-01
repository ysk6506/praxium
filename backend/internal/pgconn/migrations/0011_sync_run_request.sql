-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0011: what a person asked of a run of a source (ADR-0134).
--
-- A run is started with the safeguards the person accepts (accept: the reason codes of the safeguards that do not stop the run), and a
-- person may ask to cancel it. The cancel is written here, so that every server sees it: the server that holds the run reads it while the
-- run goes on and ends the run where a cancel is taken (ADR-0129). The row is written when the run is opened, in the same transaction, and
-- goes with the run. This is an expand step: it only adds a table beside sync_run, and a run without a row is a run that accepted nothing
-- and was not asked to cancel.
CREATE TABLE sync_run_request (
    run_no              bigint      NOT NULL REFERENCES sync_run (run_no) ON DELETE CASCADE,
    accept              text[]      NOT NULL DEFAULT '{}',
    cancel_requested_at timestamptz,
    PRIMARY KEY (run_no)
);
