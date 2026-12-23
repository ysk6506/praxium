-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0039: a merge, a split and the mending of a release before this one end with the range they touch computed again from the records (ADR-0265).
--
-- dup_merge.recomputed says the range of the record was computed again after the decision was applied. It is null while that is still to do: for a merge or a split at the moment
-- it is applied, and for every record of a release before this one, so that an upgrade computes each of them once. dup_merge.cause is the absorbed object of the merge of the
-- parents that made this merge of two children with one key (null for a merge a decision asked for). dup_merge.collisions lists the pairs of children a merge of parents found
-- with one key and has to merge, as [[under the survivor, under the absorbed], ...]. dup_apply gets the state 'applying' for a decision that is applied and not computed again
-- yet. The columns are nullable and the constraint only takes one more value: this is an expand step.
ALTER TABLE dup_merge ADD COLUMN recomputed boolean;
ALTER TABLE dup_merge ADD COLUMN cause text;
ALTER TABLE dup_merge ADD COLUMN collisions jsonb;
ALTER TABLE dup_apply DROP CONSTRAINT dup_apply_state_check;
ALTER TABLE dup_apply ADD CONSTRAINT dup_apply_state_check CHECK (state IN ('waiting_for_lease', 'applied', 'applying', 'too_large', 'blocked', 'decision_contradicted'));
