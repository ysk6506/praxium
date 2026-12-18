-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0038: what a merge gave the children of the absorbed object (ADR-0263, REQ-1988, REQ-1989).
--
-- dup_merge.moves keeps the lines of the identification index that a merge made under the survivor for the children whose key has the absorbed object for a parent, so that a
-- split takes them away again: [{"type_no": 12, "ctx_no": 41, "sig_hash": "<hex>"}]. It is null while the merge has not been given that work: a merge that a release before this
-- one made has it null, and so has a merge at the moment between the record and the work; the pass of the duplicates reads every merged record whose moves is null, does the work
-- once, and writes the list (empty when there was nothing to give). This is an expand step: it adds a nullable column and writes nothing.
ALTER TABLE dup_merge ADD COLUMN moves jsonb;
