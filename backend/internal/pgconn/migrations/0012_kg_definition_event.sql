-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0012: the record of the definitions a KG writes with (ADR-0142 decision 7, ADR-0144).
--
-- A KG writes with one definition set D-n at a time, and moves to another under its lease only: a row here says from which
-- change number (from_seq) the KG writes with which set, by its number, its effective hash and the hash of its model, in
-- which generation of the KG and why (follow: a server follows the head of the main branch; accept: a person takes the KG
-- back to the set of an older program). The last row of a KG is what it writes with now; a KG without a row writes with
-- kg_catalog.definition_set_hash, what it was made with, which does not change. A restore or an abandon does not take rows
-- away, and the rows go with the row of the list. This is an expand step: it only adds a table beside kg_catalog, the
-- tables of the KGs are not touched (so the generator version stays), and a build before it reads every KG as it did.
CREATE TABLE kg_definition_event (
    kg_id               text COLLATE "C" NOT NULL REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    ordinal             integer     NOT NULL CHECK (ordinal >= 1),
    definition_set_no   bigint      NOT NULL CHECK (definition_set_no >= 0),
    definition_set_hash bytea       NOT NULL CHECK (octet_length(definition_set_hash) = 32),
    model_hash          bytea       NOT NULL CHECK (octet_length(model_hash) = 32),
    from_seq            bigint      NOT NULL CHECK (from_seq >= 1),
    generation          integer     NOT NULL CHECK (generation >= 1),
    cause               text        NOT NULL CHECK (cause IN ('follow', 'accept')),
    at                  timestamptz NOT NULL,
    PRIMARY KEY (kg_id, ordinal)
);
