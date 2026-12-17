-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0035: the words of why the last copy of a KG into a graph of another store failed (ADR-0250 decision 11).
--
-- kg_export_cursor says how the last try went (ok, and the code of its failure). The words of the cause were kept in the memory of the server only, so a server that started
-- again told a KG whose copy had failed with a code and no words. They are kept in the row now, taken out of the shapes of a secret (ingest.CleanCause) before they are written;
-- a try that goes through writes none. This is an expand step: it adds a column with a default, and a row written before it has no words.
ALTER TABLE kg_export_cursor ADD COLUMN cause text NOT NULL DEFAULT '';
