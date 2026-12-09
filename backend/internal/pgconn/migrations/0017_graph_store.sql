-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- 0017: the graph stores a person registered, and which one each KG is copied into (ADR-0172).
--
-- A graph store (FalkorDB) is where it is and how to log in; its password is a secret of the secret store, and only the id of that secret
-- is kept here. A KG is copied into at most one store, under a graph name of its own ('' is praxium_{kg}). A store that a KG is copied into
-- cannot be deleted; the binding goes with the row of the KG. This is an expand step: it only adds two tables.
CREATE TABLE graph_store (
    store_id        text COLLATE "C" PRIMARY KEY CHECK (store_id ~ '^[a-z][a-z0-9_-]{0,62}$'),
    kind            text        NOT NULL CHECK (kind IN ('falkordb')),
    addr            text        NOT NULL CHECK (addr <> ''),
    username        text        NOT NULL DEFAULT '',
    use_tls         boolean     NOT NULL DEFAULT false,
    ca_pem          text        NOT NULL DEFAULT '',
    password_secret text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL,
    updated_at      timestamptz NOT NULL
);

CREATE TABLE kg_graph_store (
    kg_id      text COLLATE "C" PRIMARY KEY REFERENCES kg_catalog (kg_id) ON DELETE CASCADE,
    store_id   text COLLATE "C" NOT NULL REFERENCES graph_store (store_id) ON DELETE RESTRICT,
    graph_name text        NOT NULL DEFAULT ''
);

-- Two KGs never go into one graph: a fixed name (one without {kg}) belongs to one KG of a store; a name with {kg} differs by the KG.
CREATE UNIQUE INDEX kg_graph_store_fixed_name ON kg_graph_store (store_id, graph_name)
    WHERE graph_name <> '' AND position('{kg}' in graph_name) = 0;
