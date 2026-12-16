-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0034: where the decisions of people about duplicates stand (ADR-0242 decision 4, REQ-1703 to REQ-1707).
--
-- dup_apply keeps, for a pair of objects a decision is about, how far the work that puts the definitions and the KG in line with each other has got and what it found
-- (waiting for the lease of the KG, too large, blocked, applied, a decision a strong key now contradicts), with the problems of the merge as places and grades, never values.
-- A candidate that a merge has made but no decision of the definitions asks for is told by a state of its own (merged_without_decision). This is an expand step: it adds a
-- table and widens the states a candidate may have.
CREATE TABLE dup_apply (
    kg_id      text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    type_id    text COLLATE "C" NOT NULL,
    obj_a      text COLLATE "C" NOT NULL,
    obj_b      text COLLATE "C" NOT NULL,
    state      text NOT NULL CHECK (state IN ('waiting_for_lease', 'applied', 'too_large', 'blocked', 'decision_contradicted')),
    -- [{"kind": "merge_value_differs", "location": "<property>", "grade": "fact"}]: what the apply found, as places and grades
    problems   jsonb NOT NULL DEFAULT '[]',
    updated_at timestamptz NOT NULL,
    PRIMARY KEY (kg_id, obj_a, obj_b),
    CHECK (obj_a < obj_b)
);
CREATE INDEX dup_apply_state ON dup_apply (kg_id, state);

ALTER TABLE dup_candidate DROP CONSTRAINT dup_candidate_state_check;
ALTER TABLE dup_candidate ADD CONSTRAINT dup_candidate_state_check CHECK (state IN ('open', 'decided', 'stale', 'merged_without_decision'));
