-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0027: the events a stream gathers are kept in the database before the sender is told they were taken in (ADR-0227, ADR-0212).
--
-- stream_event is the buffer of the changes of the records of a source that arrive as events (REQ-125, REQ-127): a row for each event, in the order it
-- came (seq). The key (kg_ref, source_id, event_id) is the id the sender gave, so an event sent again is kept once. A run that applies events claims its
-- rows (run_no) in the same transaction that writes its input (sync_run_input, kind 'stream'), so that a server that takes the run over reads them from
-- here. When the run is over the rows are settled: a run that succeeded leaves the id and drops the record (applied_at, the id is remembered for the
-- window of the repeats), a run that failed gives the rows back to the buffer for a few tries, and one that was canceled or discarded deletes them.
-- The record is the record as the sender gave it, so it is kept only while the event waits; nothing of it stays once it is applied.
-- This is an expand step: it adds a table and one value to the kinds of input of a run.
CREATE TABLE stream_event (
    seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kg_ref      text COLLATE "C" NOT NULL,
    source_id   text COLLATE "C" NOT NULL,
    event_id    text COLLATE "C" NOT NULL,
    dataset_id  text COLLATE "C" NOT NULL,
    record      jsonb,
    observed_at timestamptz NOT NULL,
    received_at timestamptz NOT NULL,
    run_no      bigint REFERENCES sync_run (run_no) ON DELETE SET NULL,
    applied_at  timestamptz,
    attempts    integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    UNIQUE (kg_ref, source_id, event_id),
    CHECK ((applied_at IS NULL) = (record IS NOT NULL))
);
CREATE INDEX stream_event_waiting ON stream_event (kg_ref, source_id, seq) WHERE applied_at IS NULL;
CREATE INDEX stream_event_of_run ON stream_event (run_no) WHERE run_no IS NOT NULL;
CREATE INDEX stream_event_applied ON stream_event (applied_at) WHERE applied_at IS NOT NULL;

ALTER TABLE sync_run_input DROP CONSTRAINT sync_run_input_kind_check;
ALTER TABLE sync_run_input ADD CONSTRAINT sync_run_input_kind_check CHECK (kind IN ('envelope', 'refresh', 'stream'));
