-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0039: a merge, a split and the mending of a release before this one end with the range they touch computed again from the records (ADR-0265).
--
-- dup_merge.recomputed says the range of the record was computed again after the decision was applied. It is null while that is still to do: for a merge or a split at the moment
-- it is applied, and for every record of a release before this one, so that an upgrade computes each of them once. dup_merge.cause is the absorbed object of the merge of the
-- parents that made this merge of two children with one key (null for a merge a decision asked for). dup_merge.collisions lists the pairs of children a merge of parents found
-- with one key and has to merge, as [[under the survivor, under the absorbed], ...]. dup_apply gets the state 'applying' for a decision that is applied and not computed again
-- yet. dup_merge.born says the merge was made by the identification of a run, which made one object of the two keys a decision of same joins (graph.KeyJoin): no object was moved
-- into another, so a split computes the objects of both again instead of giving back what a merge moved. The columns are nullable and the constraint only takes one more value: this is an expand step.
ALTER TABLE dup_merge ADD COLUMN recomputed boolean;
ALTER TABLE dup_merge ADD COLUMN cause text;
ALTER TABLE dup_merge ADD COLUMN collisions jsonb;
ALTER TABLE dup_merge ADD COLUMN born boolean;
ALTER TABLE dup_apply DROP CONSTRAINT dup_apply_state_check;
ALTER TABLE dup_apply ADD CONSTRAINT dup_apply_state_check CHECK (state IN ('waiting_for_lease', 'applied', 'applying', 'too_large', 'blocked', 'decision_contradicted'));

-- A closed object has no identifier. A release before this one left the identifiers of an object it closed open (ADR-0265): they are closed at the change number the object was
-- closed at, or at their own when the release opened them on a closed object.
DO $$
DECLARE
    kg record;
BEGIN
    FOR kg IN SELECT kg_no FROM kg_catalog LOOP
        IF to_regclass(format('s_%s.object_identifier', kg.kg_no)) IS NOT NULL THEN
            EXECUTE format('UPDATE s_%1$s.object_identifier i SET seq_to = GREATEST(o.retired_seq, i.seq_from) FROM s_%1$s.object o
                WHERE o.obj_no = i.obj_no AND o.retired_seq IS NOT NULL AND i.seq_to IS NULL', kg.kg_no);
        END IF;
    END LOOP;
END
$$;

-- A release before this one kept what stood on an object it closed: a child whose parent's records were gone (ADR-0265). The records of the live objects that have a closed object
-- in a key, or had a link to one, are marked as not solved (record_ref: role 1 is the identity, state 0 solved and 1 not solved), so that the next run reads them and closes what
-- finds no parent. A record that finds its parent again is bound as it was. A parent that a merge absorbed does not count: its children are found under the survivor. A record
-- whose row is not kept under the declaration its dataset has now cannot be read, so it is left as it is.
DO $$
DECLARE
    kg record;
BEGIN
    FOR kg IN SELECT kg_no, kg_id FROM kg_catalog LOOP
        IF to_regclass(format('s_%s.record_ref', kg.kg_no)) IS NOT NULL THEN
            EXECUTE format('UPDATE s_%1$s.record_ref x SET state = 1 WHERE x.role = 1 AND x.state = 0 AND x.target_no IN (
                    SELECT c.obj_no FROM s_%1$s.object c WHERE c.retired_seq IS NULL AND c.obj_no IN (
                        SELECT k.obj_no FROM s_%1$s.object p JOIN s_%1$s.object_key k ON k.ctx_no = p.obj_no WHERE p.retired_seq IS NOT NULL
                            AND NOT EXISTS (SELECT 1 FROM dup_merge m WHERE m.kg_id = %2$L AND m.absorbed = p.ref AND m.state = ''merged'')
                        UNION SELECT h.src FROM s_%1$s.object p JOIN s_%1$s.link_hist h ON h.dst = p.obj_no WHERE p.retired_seq IS NOT NULL
                            AND NOT EXISTS (SELECT 1 FROM dup_merge m WHERE m.kg_id = %2$L AND m.absorbed = p.ref AND m.state = ''merged'')))
                AND EXISTS (SELECT 1 FROM s_%1$s.raw_record w JOIN source_dataset d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev
                    WHERE w.src_no = x.src_no AND w.dataset_no = x.dataset_no AND w.key = x.key)', kg.kg_no, kg.kg_id);
        END IF;
    END LOOP;
END
$$;
