-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0015: the standard model of the build that wrote a row of the record of the definitions a KG writes with (ADR-0164).
--
-- A release of the program may change the standard model by its labels alone: the hash of the model changes and the shape of the
-- KGs does not. With the same definition set, which of two builds is ahead is then told by the standard model the row was written
-- with: this build's, one of a release before it (the build holds their records), or one it does not know (a newer build wrote the
-- row). The column is the hash of the registry of that standard model. A row written before this step has none and is judged as it
-- was before (by the shape and the hash of its record). This is an expand step: it only adds a column that may be null, a build
-- before it writes its rows without one and reads the columns it knows, and the tables of the KGs are not touched.
ALTER TABLE kg_definition_event
    ADD COLUMN standard_hash bytea CHECK (octet_length(standard_hash) = 32);
