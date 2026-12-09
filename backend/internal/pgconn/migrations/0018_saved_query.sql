-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0018: the saved queries (saved-queries.md, ADR-0186).
--
-- A saved query is SQL a person wrote, with named values, that the server runs for a caller in the role of the caller's grade. The
-- definition is the document the person wrote (doc); what the server worked out when it prepared the query, and what a later check found,
-- is kept beside it: the columns the database gives it, the lowest grade that can call it, whether it still works (status) and what is
-- wrong when it does not. tool_name is the id with - written _, the name an MCP tool would have; two queries never have the same one.
-- This is an expand step: it only adds a table.
CREATE TABLE saved_query (
    query_id   text COLLATE "C" PRIMARY KEY CHECK (query_id ~ '^[a-z][a-z0-9_-]{0,63}$'),
    tool_name  text COLLATE "C" NOT NULL UNIQUE,
    revision   bigint      NOT NULL CHECK (revision >= 1),
    doc        jsonb       NOT NULL,
    columns    jsonb       NOT NULL DEFAULT '[]',
    min_grade  text        NOT NULL DEFAULT '' CHECK (min_grade IN ('', 'open', 'restricted', 'confidential')),
    status     text        NOT NULL CHECK (status IN ('ok', 'broken')),
    problems   jsonb       NOT NULL DEFAULT '[]',
    estimate   jsonb       NOT NULL DEFAULT '{}',
    checked_kg text        NOT NULL DEFAULT '',
    checked_at timestamptz NOT NULL,
    created_by text        NOT NULL,
    created_at timestamptz NOT NULL,
    updated_by text        NOT NULL,
    updated_at timestamptz NOT NULL
);
