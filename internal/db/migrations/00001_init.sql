-- +goose Up
-- Single-row table holding household-wide settings. The CHECK keeps it to
-- one row so the setup wizard and settings page never race on identity.
CREATE TABLE household (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    name                TEXT    NOT NULL,
    currency            TEXT    NOT NULL DEFAULT 'EUR',
    default_size_system TEXT    NOT NULL DEFAULT 'EU',
    default_locale      TEXT    NOT NULL DEFAULT 'en',
    timezone            TEXT    NOT NULL DEFAULT 'UTC',
    created_at          TEXT    NOT NULL,
    updated_at          TEXT    NOT NULL
);

-- +goose Down
DROP TABLE household;
