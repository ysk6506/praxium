-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0031: the generation of the key a KG hashes its confidential values with (ADR-0244).
--
-- The content hash of a row that holds a confidential value has a keyed hash of the value in it. Until now every KG used one fixed key, which is
-- public (generation 1). A KG of generation 2 uses a key of the installation, derived for the KG, that is not in the database. A row says, for a KG,
-- which generation its rows have and from which change number (from_seq): it is written when the first run of a new KG starts, or when
-- `praxium ingest rekey` moves a KG from 1 to 2. A KG that has no row has generation 1, so this step changes nothing for a KG that is there: no
-- hash changes and no run sees a change that is none. The row goes with the row of the list. This is an expand step: it only adds a table
-- beside kg_catalog.
CREATE TABLE kg_hash_key (
    kg_id    text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    gen      smallint    NOT NULL CHECK (gen IN (1, 2)),
    from_seq bigint      NOT NULL DEFAULT 0 CHECK (from_seq >= 0),
    moved_at timestamptz NOT NULL,
    PRIMARY KEY (kg_id)
);
