-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0016: how far the copy of a KG into a graph of another store has come (ADR-0172).
--
-- The KG is kept in PostgreSQL (ADR-0006); a copy of its current state can be kept in a FalkorDB graph that a person chose. A row says,
-- for a KG and a target (where the copy goes), the generation and the change number the copy holds (applied_seq, loaded once a whole load
-- went through), and how the last try went (ok, or the code of its failure; what it wrote). The next try writes the changes after
-- applied_seq, or the KG whole when there is no row, the KG was restored (another generation) or a person asks for it. A failed try keeps
-- applied_seq where it was. The rows go with the row of the list. This is an expand step: it only adds a table beside kg_catalog.
CREATE TABLE kg_export_cursor (
    kg_id         text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    target        text COLLATE "C" NOT NULL CHECK (target <> ''),
    loaded        boolean     NOT NULL,
    generation    integer     NOT NULL CHECK (generation >= 0),
    applied_seq   bigint      NOT NULL CHECK (applied_seq >= 0),
    ok            boolean     NOT NULL,
    code          text        NOT NULL DEFAULT '',
    full_load     boolean     NOT NULL,
    nodes         bigint      NOT NULL CHECK (nodes >= 0),
    relationships bigint      NOT NULL CHECK (relationships >= 0),
    removed       bigint      NOT NULL CHECK (removed >= 0),
    graph_name    text        NOT NULL,
    at            timestamptz NOT NULL,
    PRIMARY KEY (kg_id, target)
);
