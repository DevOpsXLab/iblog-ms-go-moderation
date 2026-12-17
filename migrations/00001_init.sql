-- +goose Up
CREATE SEQUENCE reports_id_seq;

CREATE TABLE reports (
    id          BIGINT PRIMARY KEY,
    reporter_id BIGINT      NOT NULL,
    target_type TEXT        NOT NULL,
    target_id   BIGINT      NOT NULL,
    owner_id    BIGINT      NOT NULL,
    reason      TEXT        NOT NULL,
    note        TEXT        NOT NULL DEFAULT '',
    status      TEXT        NOT NULL,
    resolution  TEXT        NOT NULL DEFAULT '',
    resolved_by BIGINT      NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ,
    version     BIGINT      NOT NULL
);
-- One open report per reader per target.
CREATE UNIQUE INDEX reports_open_once ON reports (reporter_id, target_type, target_id)
    WHERE status = 'open' AND reporter_id <> 0;
CREATE INDEX reports_queue_idx ON reports (status, created_at, id);
CREATE INDEX reports_owner_idx ON reports (owner_id, created_at, id);
CREATE INDEX reports_reporter_idx ON reports (reporter_id) WHERE status = 'open';

CREATE TABLE sanctions (
    user_id    BIGINT PRIMARY KEY,
    actor_id   BIGINT      NOT NULL,
    reason     TEXT        NOT NULL,
    until      TIMESTAMPTZ,
    active     BOOLEAN     NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    version    BIGINT      NOT NULL
);
CREATE INDEX sanctions_expiry_idx ON sanctions (until) WHERE active AND until IS NOT NULL;

-- Who wrote what (from content.post.v1 and engagement.v1).
CREATE TABLE post_refs (
    id        BIGINT PRIMARY KEY,
    author_id BIGINT NOT NULL
);
CREATE TABLE comment_refs (
    id        BIGINT PRIMARY KEY,
    author_id BIGINT NOT NULL
);

CREATE TABLE outbox (
    id           UUID PRIMARY KEY,
    topic        TEXT        NOT NULL,
    key          TEXT        NOT NULL,
    payload      BYTEA       NOT NULL,
    event_type   TEXT        NOT NULL,
    trace_parent TEXT        NOT NULL DEFAULT '',
    available_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX outbox_available_idx ON outbox (available_at);

-- +goose Down
DROP TABLE outbox;
DROP TABLE comment_refs;
DROP TABLE post_refs;
DROP TABLE sanctions;
DROP TABLE reports;
DROP SEQUENCE reports_id_seq;
