-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0024: what a server keeps across a restart (ADR-0212).
--
-- sync_run_input holds the rows of a run that was started by an envelope or a refresh, which the run reads from here and not from a source: the
-- row is written before the sender is told the run is accepted, so that a server that is restarted still has them. It goes with its run (the
-- service deletes it when the run is over, and the foreign key does it when the run is deleted). event_log_state is the one row that keeps
-- the key the ids of events are made with and the number of the start of the server they were made in. This is an expand step: it only adds two tables.
CREATE TABLE sync_run_input (
    run_no     bigint      PRIMARY KEY REFERENCES sync_run (run_no) ON DELETE CASCADE,
    kind       text        NOT NULL CHECK (kind IN ('envelope', 'refresh')),
    payload    bytea       NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE event_log_state (
    only_row smallint PRIMARY KEY CHECK (only_row = 1),
    id_key   bytea    NOT NULL CHECK (octet_length(id_key) = 16),
    epoch    bigint   NOT NULL CHECK (epoch >= 1)
);
