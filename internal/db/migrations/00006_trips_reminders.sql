-- +goose Up
CREATE TABLE trips (
    id          INTEGER PRIMARY KEY,
    name        TEXT    NOT NULL,
    starts_on   TEXT,
    ends_on     TEXT,
    location_id INTEGER REFERENCES locations(id) ON DELETE SET NULL,
    notes       TEXT    NOT NULL DEFAULT '',
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  TEXT    NOT NULL,
    archived_at TEXT
);
CREATE TABLE trip_items (
    trip_id          INTEGER NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
    item_id          INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    packed           INTEGER NOT NULL DEFAULT 0,
    unpacked         INTEGER NOT NULL DEFAULT 0,
    prev_location_id INTEGER,
    sort             INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (trip_id, item_id)
);

CREATE TABLE notify_channels (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('bark','ntfy')),
    url        TEXT    NOT NULL,
    created_at TEXT    NOT NULL
);
CREATE INDEX notify_channels_user ON notify_channels(user_id);

CREATE TABLE reminders (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER REFERENCES users(id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('custom','return','loan','season','trip')),
    ref_id     INTEGER NOT NULL DEFAULT 0,
    due_on     TEXT    NOT NULL,
    title      TEXT    NOT NULL,
    link       TEXT    NOT NULL DEFAULT '',
    repeat     TEXT    NOT NULL DEFAULT '' CHECK (repeat IN ('', 'yearly')),
    sent_at    TEXT,
    done_at    TEXT,
    created_at TEXT    NOT NULL,
    UNIQUE (kind, ref_id, due_on)
);
CREATE INDEX reminders_due ON reminders(done_at, due_on);

-- +goose Down
DROP TABLE reminders;
DROP TABLE notify_channels;
DROP TABLE trip_items;
DROP TABLE trips;
