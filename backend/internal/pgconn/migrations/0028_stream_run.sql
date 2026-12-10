-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0028: the open run of a stream (ADR-0228).
--
-- A source whose events keep coming applies them in a small run every few seconds (ADR-0227). A run that succeeded and was never held is taken into the
-- open run of its source and removed: stream_run is that open run, one row for a source, with the counts and the waits of its chunks and their reports added
-- up (report). It is let go when it is closed: a run that held more than changes of volatile values then becomes one row of sync_run (kind stream, succeeded),
-- and one that did not makes none. A server that is restarted goes on with the row that is there. The source and the KG are named as sync_run names them, so a
-- row is let go with the source it is of (the foreign key), and the KG by the delete of its source rows. This is an expand step: it adds a table.
CREATE TABLE stream_run (
    window_no       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kg_id           text COLLATE "C" NOT NULL,
    src_no          integer NOT NULL REFERENCES source_state (src_no) ON DELETE CASCADE,
    opened_at       timestamptz NOT NULL,
    last_at         timestamptz NOT NULL,
    chunks          integer NOT NULL DEFAULT 0 CHECK (chunks >= 0),
    loud            integer NOT NULL DEFAULT 0 CHECK (loud >= 0),
    events          integer NOT NULL DEFAULT 0 CHECK (events >= 0),
    volatile_written integer NOT NULL DEFAULT 0 CHECK (volatile_written >= 0),
    from_seq        bigint NOT NULL DEFAULT 0,
    to_seq          bigint NOT NULL DEFAULT 0,
    lag_max_ms      bigint NOT NULL DEFAULT 0,
    lag_sum_ms      bigint NOT NULL DEFAULT 0,
    set_no          bigint NOT NULL DEFAULT 0,
    set_hash        bytea,
    report          jsonb NOT NULL DEFAULT '{}',
    UNIQUE (kg_id, src_no)
);
CREATE INDEX stream_run_opened ON stream_run (opened_at);
