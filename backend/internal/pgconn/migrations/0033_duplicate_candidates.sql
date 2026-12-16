-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0033: the duplicates of a KG (ADR-0242, REQ-1700 to REQ-1729).
--
-- dup_candidate keeps the pairs of objects that may be one thing, found by the scan that follows the change number of a KG (the objects are named by their
-- ids; the value a pair matched on is not kept, only a hash of it). A candidate is a guess, so it is not in the KG: nothing here is written to a link or a version
-- of the KG. dup_scan_state is where the scan of each KG has got to and what it did. dup_merge keeps what a merge of two objects moved, so that a split can give it
-- back; the work that writes it is the next step of the same decision. All three go with the KG (the foreign key). This is an expand step: it adds tables.
CREATE TABLE dup_candidate (
    kg_id        text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    candidate_id text COLLATE "C" NOT NULL,
    type_id      text COLLATE "C" NOT NULL,
    obj_a        text COLLATE "C" NOT NULL,
    obj_b        text COLLATE "C" NOT NULL,
    -- none is a pair a person decided that the scan never found
    verdict      text NOT NULL CHECK (verdict IN ('same', 'possibly_same', 'none')),
    score        double precision NOT NULL CHECK (score >= 0 AND score <= 1),
    -- [{"name": "management_address", "value_hash": "..."}]: what matched, never the value
    evidence     jsonb NOT NULL DEFAULT '[]',
    -- the ids of the sources of the references of the two objects
    sources      jsonb NOT NULL DEFAULT '[]',
    first_seq    bigint NOT NULL,
    last_seq     bigint NOT NULL,
    state        text NOT NULL CHECK (state IN ('open', 'decided', 'stale')),
    decision     text NOT NULL DEFAULT '' CHECK (decision IN ('', 'same', 'different')),
    stale_at     timestamptz,
    PRIMARY KEY (kg_id, candidate_id),
    CHECK (obj_a < obj_b)
);
CREATE INDEX dup_candidate_list ON dup_candidate (kg_id, score DESC, candidate_id);
CREATE INDEX dup_candidate_type ON dup_candidate (kg_id, type_id);
CREATE INDEX dup_candidate_a ON dup_candidate (kg_id, obj_a);
CREATE INDEX dup_candidate_b ON dup_candidate (kg_id, obj_b);
CREATE INDEX dup_candidate_sources ON dup_candidate USING gin (sources jsonb_path_ops);
CREATE INDEX dup_candidate_stale ON dup_candidate (kg_id, stale_at) WHERE state = 'stale';

CREATE TABLE dup_scan_state (
    kg_id         text COLLATE "C" PRIMARY KEY REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    watermark_seq bigint NOT NULL DEFAULT 0 CHECK (watermark_seq >= 0),
    passes        bigint NOT NULL DEFAULT 0,
    shared_value  bigint NOT NULL DEFAULT 0,
    conflicts     bigint NOT NULL DEFAULT 0,
    last_pass     jsonb NOT NULL DEFAULT '{}',
    -- the types whose candidates reached their limit
    cap_reached   jsonb NOT NULL DEFAULT '[]',
    -- the types asked to be scanned again, each with the id of the last object read ("" before the first)
    rescans       jsonb NOT NULL DEFAULT '{}'
);

CREATE TABLE dup_merge (
    kg_id       text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    type_id     text COLLATE "C" NOT NULL,
    survivor    text COLLATE "C" NOT NULL,
    absorbed    text COLLATE "C" NOT NULL,
    state       text NOT NULL CHECK (state IN ('merged', 'split')),
    merge_seq   bigint NOT NULL,
    split_seq   bigint,
    -- the lines of the identification index and of the identifiers that moved from the absorbed object to the survivor
    keys        jsonb NOT NULL DEFAULT '[]',
    identifiers jsonb NOT NULL DEFAULT '[]',
    applied_at  timestamptz NOT NULL,
    PRIMARY KEY (kg_id, absorbed)
);
CREATE INDEX dup_merge_survivor ON dup_merge (kg_id, survivor);
