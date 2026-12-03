-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0014: the definition set a run of a source took when it was opened (ADR-0156).
--
-- A run reads by one definition set D-n of the definition store from its opening to its end, and asks the lease of its KG with the
-- effective hash of that set, so that the KG writes with that set while the run applies (ADR-0142 decisions 11 and 17). The row says
-- which set: its number and its effective hash. It is written when the run is opened, in the same transaction, and goes with the run.
-- The hash of sync_run.definition_set_hash is another one and stays as it is: the hash of the plans of the sources of the KG and their
-- model, which a run that is taken over is held to (ADR-0129). This is an expand step: it only adds a table beside sync_run, and a run
-- without a row is a run opened before the runs kept their set, or by a caller that holds none.
CREATE TABLE sync_run_definitions (
    run_no              bigint NOT NULL REFERENCES sync_run (run_no) ON DELETE CASCADE,
    definition_set_no   bigint NOT NULL CHECK (definition_set_no >= 0),
    definition_set_hash bytea  NOT NULL CHECK (octet_length(definition_set_hash) = 32),
    PRIMARY KEY (run_no)
);
