-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0019: the saved queries and the edge definitions as kinds of the definition store (REQ-592, REQ-600, ADR-0195).
--
-- What a person writes of a saved query is an item of the definition store from now on (it goes through branches, proposals, approvals and revisions
-- like any other definition); this table keeps what the server worked out of the item it holds, as before: the columns, the lowest grade, the state.
-- item_id and content_hash say which item and which content the row was prepared from; a row with no content_hash was written before the kind
-- existed, and the server moves it into the store the first time it starts with the kind (the revision is then the revision of the item).
-- An edge definition is a SELECT that gives src and dst. It becomes a view in the query schemas of every KG, and where the view cannot be made the
-- definition is "unusable" in that KG with the reason; edge_view keeps that, one row for each KG and each definition. This is an expand step.
ALTER TABLE saved_query ADD COLUMN item_id text NOT NULL DEFAULT '', ADD COLUMN content_hash text NOT NULL DEFAULT '';

CREATE TABLE edge_view (
    kg_no        bigint      NOT NULL,
    edge_id      text COLLATE "C" NOT NULL CHECK (edge_id ~ '^[a-z][a-z0-9_-]{0,63}$'),
    content_hash text        NOT NULL,
    state        text        NOT NULL CHECK (state IN ('ok', 'unusable')),
    min_grade    text        NOT NULL DEFAULT '' CHECK (min_grade IN ('', 'open', 'restricted', 'confidential')),
    reason       text        NOT NULL DEFAULT '',
    checked_at   timestamptz NOT NULL,
    PRIMARY KEY (kg_no, edge_id)
);
