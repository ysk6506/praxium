-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0041: the tables of the earlier way of applying a decision about duplicates go (ADR-0266).
--
-- dup_merge and dup_apply (0034, 0038, 0039) are read by no code now: a merge is computed again from the records and the decisions, and what came of it is in dup_result
-- (0040). Nothing is moved from them. No release has had these tables (the last release ends at 0028), so no upgrade from a release has anything in them to read, and this
-- narrowing does not wait for a version after the code stops using them (ADR-0085 decision 15); the only databases that hold them are those of development builds.
--
-- A candidate that such a build marked as merged with no decision asking for it is open again, or goes when it was never found by the scan.
DROP TABLE dup_merge;
DROP TABLE dup_apply;
DELETE FROM dup_candidate WHERE state = 'merged_without_decision' AND verdict = 'none';
UPDATE dup_candidate SET state = 'open', stale_at = NULL WHERE state = 'merged_without_decision';
