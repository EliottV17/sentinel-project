-- Baseline schema for Sentinel. Replaces the former Prisma migrations; databases created
-- by Prisma must be reset (`make clean`) before applying it.

-- +goose Up
CREATE TABLE users (
    id          SERIAL PRIMARY KEY,
    name        VARCHAR NOT NULL,
    last_name   VARCHAR NOT NULL,
    username    VARCHAR NOT NULL,
    email       VARCHAR NOT NULL,
    password    VARCHAR NOT NULL,
    phonenumber VARCHAR,
    created_at  TIMESTAMP(6) NOT NULL,
    updated_at  TIMESTAMP(6) NOT NULL,
    status      VARCHAR,
    is_active   BOOLEAN NOT NULL,
    is_demo     BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE UNIQUE INDEX ix_users_username ON users (username);
CREATE UNIQUE INDEX ix_users_email ON users (email);
CREATE INDEX ix_users_last_name ON users (last_name);
CREATE INDEX ix_users_name ON users (name);

CREATE TABLE monitor (
    id                   SERIAL PRIMARY KEY,
    name                 VARCHAR NOT NULL,
    target               VARCHAR NOT NULL,
    frequency            INTEGER NOT NULL,
    state                VARCHAR NOT NULL,
    created_at           TIMESTAMP(6) NOT NULL,
    check_type           VARCHAR NOT NULL,
    check_config         JSON,
    last_state           VARCHAR,
    last_checked_at      TIMESTAMP(6),
    consecutive_failures INTEGER NOT NULL,
    user_id              INTEGER NOT NULL REFERENCES users (id),
    seed_key             VARCHAR,
    is_public            BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX ix_monitor_name ON monitor (name);
CREATE UNIQUE INDEX uq_monitor_user_seed_key ON monitor (user_id, seed_key);

CREATE TABLE check_result (
    id              SERIAL PRIMARY KEY,
    monitor_id      INTEGER NOT NULL REFERENCES monitor (id) ON DELETE CASCADE,
    state           VARCHAR NOT NULL,
    status_code     INTEGER,
    latency_ms      DOUBLE PRECISION,
    response_sample VARCHAR,
    error_message   VARCHAR,
    extra_data      JSON,
    created_at      TIMESTAMP(6) NOT NULL
);
CREATE INDEX ix_check_result_monitor_id_created_at ON check_result (monitor_id, created_at);
CREATE INDEX ix_check_result_created_at ON check_result (created_at);

CREATE TABLE alert (
    id         SERIAL PRIMARY KEY,
    monitor_id INTEGER NOT NULL REFERENCES monitor (id) ON DELETE CASCADE,
    alert_type VARCHAR NOT NULL,
    message    VARCHAR NOT NULL,
    created_at TIMESTAMP(6) NOT NULL
);
CREATE INDEX ix_alert_created_at ON alert (created_at);

-- +goose Down
DROP TABLE alert;
DROP TABLE check_result;
DROP TABLE monitor;
DROP TABLE users;
