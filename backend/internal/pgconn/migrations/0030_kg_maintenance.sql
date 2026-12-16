-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0031: what the retention of the history keeps and deletes, a row for each KG (REQ-1460 to REQ-1470, ADR-0240).
--
-- The history of a KG (the old versions of its objects and links, and the records of its changes) is deleted by age, up to a change number that the head of the KG
-- calls history_floor. The head cannot hold the other number the deletion needs, the floor of the light changes (the short marks of the values that change all the
-- time, which are kept for days and not for a year): a follower that reads the records of change after a number needs it, and a column of the head would mean
-- adjusting the storage schema of every KG. So the row of a KG here holds that floor, when the change of the history floor was applied (to tell a person how far back
-- the history goes), and what the last round of the retention did: when it ran, whether it went through, what it deleted. It goes with the KG (the foreign key).
-- This is an expand step: it only adds a table. A KG without a row has deleted nothing.
CREATE TABLE kg_maintenance (
    kg_id            text COLLATE "C" PRIMARY KEY REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    light_floor      bigint      NOT NULL DEFAULT 0 CHECK (light_floor >= 0),
    history_floor_at timestamptz,
    last_started_at  timestamptz,
    last_finished_at timestamptz,
    last_ok_at       timestamptz,
    last_error       text,
    removed          jsonb       NOT NULL DEFAULT '{}',
    removed_total    bigint      NOT NULL DEFAULT 0 CHECK (removed_total >= 0)
);
