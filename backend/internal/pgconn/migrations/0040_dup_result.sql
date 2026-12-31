-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0040: what the computation of each KG made of the decisions of people about duplicates (ADR-0266 decision 6).
--
-- dup_result keeps, for a pair of objects a decision is about, which row of the decisions the KG was computed under (the hash of the row, empty while it is not computed)
-- and what came of it. A row of the definitions whose hash is not the one here, and a pair here that no row decides any more, are what the next run of the KG computes again.
-- This is an expand step: it adds a table. The tables of the earlier way of applying a decision (dup_merge, dup_apply) are dropped by a later step.
CREATE TABLE dup_result (
    kg_id      text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    type_id    text COLLATE "C" NOT NULL,
    obj_a      text COLLATE "C" NOT NULL,
    obj_b      text COLLATE "C" NOT NULL,
    row_hash   text NOT NULL,
    -- the number of the definition set the row was read from: a run of an older set writes nothing over it
    set_no     bigint NOT NULL,
    state      text NOT NULL CHECK (state IN ('applying', 'applied', 'blocked', 'decision_contradicted')),
    -- [{"kind": "merge_value_differs", "location": "<property>", "grade": "fact"}]: what was found, as places and grades
    problems   jsonb NOT NULL DEFAULT '[]',
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (kg_id, obj_a, obj_b),
    CHECK (obj_a < obj_b)
);
