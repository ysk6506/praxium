-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0022: the highest sensitivity a graph store may hold (ADR-0207).
--
-- The graph has no access control of the KG's, so what goes into it is cut by this level: a property above it is not copied. The default is the
-- lowest level (open), the cautious one, so that a store that was registered before this change copies no more than it did. This is an expand
-- step: it only adds a column with a default.
ALTER TABLE graph_store ADD COLUMN max_sensitivity text NOT NULL DEFAULT 'open' CHECK (max_sensitivity IN ('open', 'restricted', 'confidential'));
