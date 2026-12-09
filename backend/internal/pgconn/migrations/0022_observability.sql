-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0022: the observability of the data (REQ-180, REQ-181, REQ-150, REQ-182, ADR-0203).
--
-- metric_point keeps the signals of the runs and the points of the quality of a KG, each under a metric of the closed list of the product and
-- the id of a definition (a source, a dataset, a feed, a type, an attribute); the quality points carry the change number they were measured at
-- (change_seq) and the sealed version when the head was one (kg_version). The key has the run, so a run told twice replaces its own points.
-- health_state is the health of each resource as the last evaluation judged it, with since (when the state became what it is); health_transition
-- keeps every change of state in the order it was made, which the alerts that come later read from. objective_judgement is one judgement of an
-- objective (a definition item of the kind objective): met, missed or unknown, with the number it was judged by.
-- Nothing here holds a value of a source: the text columns are ids of the definitions, codes and names of the model, which the program checks
-- against a closed pattern before it writes them.
-- This is an expand step: it only adds tables and indexes.
CREATE TABLE metric_point (
    kg_id         text COLLATE "C" NOT NULL,
    resource_kind text COLLATE "C" NOT NULL CHECK (resource_kind IN ('source', 'dataset', 'feed', 'pipeline', 'object_type', 'attribute', 'link_type', 'kg')),
    resource_id   text COLLATE "C" NOT NULL CHECK (resource_id <> ''),
    detail_key    text COLLATE "C" NOT NULL DEFAULT '',
    metric        text COLLATE "C" NOT NULL CHECK (metric <> ''),
    window_kind   text COLLATE "C" NOT NULL CHECK (window_kind IN ('run', 'version', 'eval')),
    window_start  timestamptz NOT NULL,
    run_no        bigint NOT NULL DEFAULT 0,
    value         double precision NOT NULL,
    numerator     bigint NOT NULL DEFAULT 0,
    denominator   bigint NOT NULL DEFAULT 0,
    definition_set bigint NOT NULL DEFAULT 0,
    kg_version    text COLLATE "C" NOT NULL DEFAULT '',
    change_seq    bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (kg_id, resource_kind, resource_id, detail_key, metric, window_kind, window_start, run_no)
);
CREATE INDEX metric_point_newest ON metric_point (kg_id, metric, resource_kind, window_start DESC);
CREATE INDEX metric_point_at ON metric_point (kg_id, window_start DESC);

CREATE TABLE health_state (
    kg_id          text COLLATE "C" NOT NULL,
    resource_kind  text COLLATE "C" NOT NULL,
    resource_id    text COLLATE "C" NOT NULL,
    health_state   text COLLATE "C" NOT NULL CHECK (health_state IN ('healthy', 'degraded', 'failing', 'paused', 'unknown', 'affected_upstream')),
    own_state      text COLLATE "C" NOT NULL CHECK (own_state IN ('healthy', 'degraded', 'failing', 'paused', 'unknown')),
    checks         jsonb NOT NULL DEFAULT '[]',
    cause_refs     jsonb NOT NULL DEFAULT '[]',
    since          timestamptz NOT NULL,
    evaluated_at   timestamptz NOT NULL,
    definition_set bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (kg_id, resource_kind, resource_id)
);

CREATE TABLE health_transition (
    seq           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kg_id         text COLLATE "C" NOT NULL,
    resource_kind text COLLATE "C" NOT NULL,
    resource_id   text COLLATE "C" NOT NULL,
    from_state    text COLLATE "C" NOT NULL DEFAULT '',
    to_state      text COLLATE "C" NOT NULL,
    at            timestamptz NOT NULL,
    cause_refs    jsonb NOT NULL DEFAULT '[]'
);
CREATE INDEX health_transition_kg ON health_transition (kg_id, seq);

CREATE TABLE objective_judgement (
    kg_id        text COLLATE "C" NOT NULL,
    objective_id text COLLATE "C" NOT NULL,
    at           timestamptz NOT NULL,
    outcome      text COLLATE "C" NOT NULL CHECK (outcome IN ('met', 'missed', 'unknown')),
    observed     double precision NOT NULL DEFAULT 0,
    PRIMARY KEY (kg_id, objective_id, at)
);
