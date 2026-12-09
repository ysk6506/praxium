-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0020: the first apply of a definition set that was merged with a high risk grade waits for a person (REQ-220, REQ-418, ADR-0195).
--
-- When a proposal of grade R2 or R3 is merged, the sources its change reaches (by the lineage) get a row here for the new set: the first run of
-- each of them that uses the set waits in awaiting_confirmation, even if it was started to apply by itself, until a person confirms it. The sources
-- the change does not reach go on with the new set as they were. A row ends when a person confirms a run of the source (it applies the newest set, which holds the older ones' changes); a run that is discarded leaves the wait as it was.
-- This is an expand step: it only adds a table.
CREATE TABLE definition_first_apply (
    set_no       bigint      NOT NULL CHECK (set_no >= 1),
    source_id    text COLLATE "C" NOT NULL,
    grade        text        NOT NULL CHECK (grade IN ('R2', 'R3')),
    proposal_id  text        NOT NULL DEFAULT '',
    state        text        NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'confirmed')),
    created_at   timestamptz NOT NULL,
    confirmed_at timestamptz,
    confirmed_by text        NOT NULL DEFAULT '',
    PRIMARY KEY (set_no, source_id)
);
CREATE INDEX definition_first_apply_pending ON definition_first_apply (source_id) WHERE state = 'pending';
