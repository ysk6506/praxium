-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0036: the jobs that move a KG to the hash key of the installation and the requests to delete a KG (ADR-0254).
--
-- kg_rekey_job is one move of a KG to the hash key of the installation (ADR-0244) as a job a caller reads and cancels over REST: its state, how many rows it wrote
-- and the cause of a failure, taken out of the shapes of a secret before it is written. It goes with its KG (the foreign key). At most one job of a KG is running
-- (the partial unique index), so a second start is refused by the database and not only by a look. A job that a stopped server left running is ended as failed by
-- the server of the owner when it starts.
--
-- kg_deletion_request is a request to delete a KG, which waits for the approvals its grade asks for and then deletes the KG at once. It keeps the id and the name of the
-- KG with no foreign key, so that the request outlives the KG it deleted and still says what was deleted, by whom and with whose approval. The approvals are the
-- records of the people who approved (who, the roles they approved with, when), never a value of the KG. graph_copy and graph_name say what became of the copy of the KG in
-- a graph store: removed, or left behind when an operator asked for the KG to go with the copy still there, or not removed (then the KG is not deleted either).
--
-- Each number sequence belongs to its table, so that it goes when the table goes. This is an expand step: it only adds two tables.
CREATE SEQUENCE kg_rekey_job_no;
CREATE TABLE kg_rekey_job (
    job_no           bigint      NOT NULL PRIMARY KEY,
    kg_id            text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    state            text        NOT NULL CHECK (state IN ('running', 'succeeded', 'failed', 'canceled')),
    owner            text        NOT NULL,
    requested_by     text        NOT NULL,
    requested_at     timestamptz NOT NULL,
    ended_at         timestamptz,
    cancel_asked_at  timestamptz,
    objects          bigint      NOT NULL DEFAULT 0 CHECK (objects >= 0),
    links            bigint      NOT NULL DEFAULT 0 CHECK (links >= 0),
    sealed_version   bigint      NOT NULL DEFAULT 0,
    already          boolean     NOT NULL DEFAULT false,
    error_code       text        NOT NULL DEFAULT '',
    error_text       text        NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX kg_rekey_job_running ON kg_rekey_job (kg_id) WHERE state = 'running';
CREATE INDEX kg_rekey_job_kg ON kg_rekey_job (kg_id, job_no DESC);
ALTER SEQUENCE kg_rekey_job_no OWNED BY kg_rekey_job.job_no;

CREATE SEQUENCE kg_deletion_request_no;
CREATE TABLE kg_deletion_request (
    request_no    bigint      NOT NULL PRIMARY KEY,
    kg_id         text COLLATE "C" NOT NULL,
    kg_name       text        NOT NULL,
    state         text        NOT NULL CHECK (state IN ('awaiting_approval', 'deleting', 'deleted', 'canceled', 'failed')),
    requested_by  text        NOT NULL,
    reason        text        NOT NULL DEFAULT '',
    requested_at  timestamptz NOT NULL,
    content_hash  text        NOT NULL,
    approvals     jsonb       NOT NULL DEFAULT '[]',
    solo          boolean     NOT NULL DEFAULT false,
    ended_at      timestamptz,
    error_code    text        NOT NULL DEFAULT '',
    error_text    text        NOT NULL DEFAULT '',
    graph_copy    text        NOT NULL DEFAULT '' CHECK (graph_copy IN ('', 'none', 'removed', 'left', 'not_removed')),
    graph_name    text        NOT NULL DEFAULT ''
);
-- one open request for a KG: a second request for the same KG is the request that is there
CREATE UNIQUE INDEX kg_deletion_request_open ON kg_deletion_request (kg_id) WHERE state IN ('awaiting_approval', 'deleting');
CREATE INDEX kg_deletion_request_kg ON kg_deletion_request (kg_id, request_no DESC);
ALTER SEQUENCE kg_deletion_request_no OWNED BY kg_deletion_request.request_no;
