-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0042: the sources whose KG has still to be computed whole because it was upgraded (ADR-0266 decision 6).
--
-- A release before this one kept the identity of an object as it came out of the order its records were read in. The first run of such a KG computes everything
-- once, by the records and the decisions: the merges it makes are told with the cause upgrade. A row says that the KG of the source has not been computed so yet;
-- the run that computes it takes the rows of the KG away. Only a source that has applied once has anything to compute.
CREATE TABLE identity_upgrade (
    src_no integer PRIMARY KEY REFERENCES source_state (src_no) ON DELETE CASCADE
);
INSERT INTO identity_upgrade (src_no) SELECT src_no FROM source_state WHERE applied_definition_set IS NOT NULL;
