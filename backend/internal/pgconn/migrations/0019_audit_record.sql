-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0019: the audit record (ADR-0194): who did what to which target and how it came out, kept for the time the deployment sets.
--
-- A line is only added. The database refuses to change one and refuses to delete one, so that "only added to" is a property of the table and
-- not a promise of the program: a program that is wrong, or a hand in a console, cannot rewrite what happened. The one way a line leaves is the
-- retention, which deletes the lines older than the retention in a transaction that says so (praxium.audit_purge) and which the program writes
-- down as a line of its own. A person who owns the database can still turn the triggers off: this is a guard against mistakes and against the
-- program, and the owner of the database is the boundary of trust (access-control.md 12).
-- detail holds ids and counts and never a value: the program cuts a secret out of it before it writes (access.CleanDetail).
-- This is an expand step: it only adds a table, two functions and their triggers.
CREATE TABLE audit_record (
    seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at          timestamptz NOT NULL,
    actor       text COLLATE "C" NOT NULL,
    actor_kind  text COLLATE "C" NOT NULL DEFAULT '',
    action      text COLLATE "C" NOT NULL CHECK (action <> ''),
    target_kind text COLLATE "C" NOT NULL DEFAULT '',
    target_id   text COLLATE "C" NOT NULL DEFAULT '',
    kg          text COLLATE "C" NOT NULL DEFAULT '',
    outcome     text COLLATE "C" NOT NULL CHECK (outcome IN ('allowed', 'denied', 'ok', 'refused', 'failed')),
    trace_id    text COLLATE "C" NOT NULL DEFAULT '',
    detail      jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX audit_record_at ON audit_record (at);
CREATE INDEX audit_record_action ON audit_record (action, seq DESC);
CREATE INDEX audit_record_target ON audit_record (target_id, seq DESC) WHERE target_id <> '';
CREATE INDEX audit_record_actor ON audit_record (actor, seq DESC);

CREATE FUNCTION public.audit_record_guard() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' AND current_setting('praxium.audit_purge', true) = 'on' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'the audit record is only added to (% refused)', TG_OP USING ERRCODE = 'insufficient_privilege';
END
$$;

CREATE TRIGGER audit_record_no_change BEFORE UPDATE OR DELETE ON audit_record
    FOR EACH ROW EXECUTE FUNCTION public.audit_record_guard();
CREATE TRIGGER audit_record_no_truncate BEFORE TRUNCATE ON audit_record
    FOR EACH STATEMENT EXECUTE FUNCTION public.audit_record_guard();
