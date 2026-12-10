-- praxium:lock_timeout=3s
-- praxium:statement_timeout=60s
--
-- The alerts (REQ-184, REQ-548, REQ-1239 to REQ-1243, ADR-0216).
--
-- alert_cursor is the number of the last transition of the health (health_transition) that the alerts have done; it moves in the same transaction as what the
-- transition made, so that a restart neither misses a transition nor makes an alert twice. alert_issue is an issue: one for each root cause of a KG,
-- whose id follows from the root cause, with the number of the time it came up (recurrence); alert_occurrence is each of those times, with what matched it and who
-- took it; alert_member is what is under an open issue. alert_silence holds an issue back from the hand-over for a time. alert_delivery is what is handed over to
-- the route of an alert: the body, the key (unique: the same alert is never made twice), and where the tries stand. alert_beat is the heartbeat of each route.
-- Nothing here holds a value of a source or a secret: the columns are ids of the definitions, codes, numbers and times. This is an expand step: it only adds tables.
CREATE TABLE alert_cursor (
    only_row smallint PRIMARY KEY CHECK (only_row = 1),
    seq      bigint   NOT NULL CHECK (seq >= 0)
);

CREATE TABLE alert_issue (
    issue_id     text COLLATE "C" PRIMARY KEY,
    kg_id        text COLLATE "C" NOT NULL,
    root_kind    text COLLATE "C" NOT NULL,
    root_id      text COLLATE "C" NOT NULL,
    state        text COLLATE "C" NOT NULL CHECK (state IN ('open', 'resolved')),
    recurrence   integer NOT NULL CHECK (recurrence >= 1),
    first_opened timestamptz NOT NULL
);
CREATE INDEX alert_issue_kg ON alert_issue (kg_id, state);

CREATE TABLE alert_occurrence (
    issue_id    text COLLATE "C" NOT NULL REFERENCES alert_issue (issue_id) ON DELETE CASCADE,
    recurrence  integer NOT NULL CHECK (recurrence >= 1),
    opened_at   timestamptz NOT NULL,
    resolved_at timestamptz,
    severity    text COLLATE "C" NOT NULL CHECK (severity IN ('info', 'warning', 'critical')),
    rule_id     text COLLATE "C" NOT NULL,
    route       text COLLATE "C" NOT NULL,
    check_name  text COLLATE "C" NOT NULL DEFAULT '',
    acked_by    text COLLATE "C" NOT NULL DEFAULT '',
    acked_at    timestamptz,
    PRIMARY KEY (issue_id, recurrence)
);

CREATE TABLE alert_member (
    issue_id      text COLLATE "C" NOT NULL REFERENCES alert_issue (issue_id) ON DELETE CASCADE,
    resource_kind text COLLATE "C" NOT NULL,
    resource_id   text COLLATE "C" NOT NULL,
    health_state  text COLLATE "C" NOT NULL,
    PRIMARY KEY (issue_id, resource_kind, resource_id)
);
CREATE INDEX alert_member_resource ON alert_member (resource_kind, resource_id);

CREATE TABLE alert_silence (
    silence_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    issue_id   text COLLATE "C" NOT NULL REFERENCES alert_issue (issue_id) ON DELETE CASCADE,
    from_at    timestamptz NOT NULL,
    until_at   timestamptz NOT NULL,
    reason     text NOT NULL DEFAULT '',
    by_who     text COLLATE "C" NOT NULL,
    ended_at   timestamptz,
    ended_by   text COLLATE "C" NOT NULL DEFAULT ''
);
CREATE INDEX alert_silence_issue ON alert_silence (issue_id, until_at);

CREATE TABLE alert_delivery (
    delivery_id  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    dedupe_key   text COLLATE "C" NOT NULL UNIQUE,
    kg_id        text COLLATE "C" NOT NULL,
    issue_id     text COLLATE "C" NOT NULL REFERENCES alert_issue (issue_id) ON DELETE CASCADE,
    recurrence   integer NOT NULL,
    event        text COLLATE "C" NOT NULL,
    route        text COLLATE "C" NOT NULL,
    state        text COLLATE "C" NOT NULL CHECK (state IN ('pending', 'sent', 'failed', 'dead', 'silenced')),
    attempts     integer NOT NULL DEFAULT 0,
    next_attempt timestamptz NOT NULL,
    last_attempt timestamptz,
    last_error   text COLLATE "C" NOT NULL DEFAULT '',
    sent_at      timestamptz,
    created_at   timestamptz NOT NULL,
    body         bytea NOT NULL
);
CREATE INDEX alert_delivery_due ON alert_delivery (next_attempt) WHERE state IN ('pending', 'failed');
CREATE INDEX alert_delivery_issue ON alert_delivery (issue_id, delivery_id);

CREATE TABLE alert_beat (
    route      text COLLATE "C" PRIMARY KEY,
    last_beat  timestamptz NOT NULL,
    last_ok    timestamptz,
    last_error text COLLATE "C" NOT NULL DEFAULT '',
    failures   integer NOT NULL DEFAULT 0
);
