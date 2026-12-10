-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0027: what the observability forgets (R3-14, ADR-0219).
--
-- The rows of the observability grow with time and the KGs, and they are deleted by the age of their time (the retention) and by the KG they are of (when a KG is
-- deleted): the time columns get an index so that a batch of the oldest rows is found without reading the table. The tables have no foreign key to the list of KGs
-- on purpose: a KG is deleted in steps, and a cascade would delete millions of points in the one transaction that ends the delete, which may not take that long;
-- the rows of a KG are forgotten in batches (observe.Keeper) instead. This is an expand step: it only adds indexes.
CREATE INDEX metric_point_start ON metric_point (window_start);
CREATE INDEX health_transition_at ON health_transition (at);
CREATE INDEX objective_judgement_at ON objective_judgement (at);
