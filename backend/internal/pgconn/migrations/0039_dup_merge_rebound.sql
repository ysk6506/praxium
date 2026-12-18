-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0039: the records that stood under the absorbed object of a merge stand under the survivor (ADR-0264 decision 9, REQ-1996).
--
-- dup_merge.rebound says the references of the records of the absorbed object (the identity and the identifier claims) have been given to the survivor, the object that holds what was
-- merged. It is true for a merge this release made. It is null for a merge of a release before this one and for a merge at the moment between the record and the work: the pass of
-- the duplicates reads every merged record whose rebound is null, does the work once, and writes true. This is an expand step: it adds a nullable column and writes nothing.
ALTER TABLE dup_merge ADD COLUMN rebound boolean;
