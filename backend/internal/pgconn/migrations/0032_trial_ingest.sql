-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0032: the trial ingests (ADR-0245, ADR-0241 decision 3).
--
-- A trial ingest reads a source with a definition that is not stored and shows what a run would make of it. It writes nothing to a KG and nothing to
-- the state of a source. trial_ingest keeps the state and the result of each trial, so that a server that did not start it can read it and a server that
-- starts again can find what it left open. The work of a trial is in a schema of its own (trial_<trial_no>), made when the trial starts and dropped when
-- it ends; this table does not hold it. A row is let go when expires_at has passed, a day after the trial started. This is an expand step: it adds a table.
CREATE TABLE trial_ingest (
    trial_no     bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kg_id        text COLLATE "C" NOT NULL,
    source_id    text COLLATE "C" NOT NULL,
    created_by   text COLLATE "C" NOT NULL,
    owner        text COLLATE "C" NOT NULL,
    stage        text NOT NULL CHECK (stage IN ('receiving', 'computing', 'succeeded', 'failed', 'canceled')),
    read_mode    text NOT NULL CHECK (read_mode IN ('incremental', 'full')),
    candidate    jsonb NOT NULL,
    limits       jsonb NOT NULL,
    used         jsonb NOT NULL DEFAULT '{}',
    result       jsonb NOT NULL DEFAULT '{}',
    cancel_asked boolean NOT NULL DEFAULT false,
    started_at   timestamptz NOT NULL,
    ended_at     timestamptz,
    expires_at   timestamptz NOT NULL
);
CREATE INDEX trial_ingest_open ON trial_ingest (kg_id, source_id) WHERE ended_at IS NULL;
CREATE INDEX trial_ingest_expires ON trial_ingest (expires_at);

-- A trial reads the tables of a KG through views in its own schema, so that a statement that would write one of them stops. This is the trigger function of those
-- views (an INSTEAD OF trigger: the view is not updatable by itself then, and a read of it is the read of the table).
CREATE FUNCTION trial_ingest_refuse_write() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'a trial ingest only reads the tables of a KG (%)', TG_TABLE_NAME USING ERRCODE = '25006';
END;
$$;
