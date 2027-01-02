-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0043: the state merged_without_decision of a duplicate candidate goes (ADR-0266).
--
-- No code writes it: a merge is computed from the records and the decisions, so there is no merge that neither asks for. A row that has it goes as 0041 took such rows:
-- removed when the scan never found the pair (verdict none), open again otherwise. No release has had the table (the last release ends at 0028), so this narrowing does
-- not wait for a version after the code stops using the state (ADR-0085 decision 15).
DELETE FROM dup_candidate WHERE state = 'merged_without_decision' AND verdict = 'none';
UPDATE dup_candidate SET state = 'open', stale_at = NULL WHERE state = 'merged_without_decision';
ALTER TABLE dup_candidate DROP CONSTRAINT dup_candidate_state_check;
ALTER TABLE dup_candidate ADD CONSTRAINT dup_candidate_state_check CHECK (state IN ('open', 'decided', 'stale'));
