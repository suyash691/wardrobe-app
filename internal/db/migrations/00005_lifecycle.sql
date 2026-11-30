-- +goose Up
CREATE TABLE outfits (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL,
    owner_id   INTEGER REFERENCES users(id),
    occasions  TEXT    NOT NULL DEFAULT '',
    notes      TEXT    NOT NULL DEFAULT '',
    photo_path TEXT    NOT NULL DEFAULT '',
    thumb_path TEXT    NOT NULL DEFAULT '',
    created_by INTEGER NOT NULL REFERENCES users(id),
    created_at TEXT    NOT NULL,
    updated_at TEXT    NOT NULL,
    deleted_at TEXT
);
CREATE TABLE outfit_items (
    outfit_id INTEGER NOT NULL REFERENCES outfits(id) ON DELETE CASCADE,
    item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    sort      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (outfit_id, item_id)
);
CREATE TABLE outfit_wears (
    id        INTEGER PRIMARY KEY,
    outfit_id INTEGER NOT NULL REFERENCES outfits(id) ON DELETE CASCADE,
    user_id   INTEGER NOT NULL REFERENCES users(id),
    worn_on   TEXT    NOT NULL,
    UNIQUE (outfit_id, worn_on)
);

CREATE TABLE care (
    item_id    INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
    wash       TEXT NOT NULL DEFAULT '',
    bleach     TEXT NOT NULL DEFAULT '',
    dry        TEXT NOT NULL DEFAULT '',
    iron       TEXT NOT NULL DEFAULT '',
    dry_clean  TEXT NOT NULL DEFAULT '',
    notes      TEXT NOT NULL DEFAULT ''
);

CREATE TABLE repairs (
    id          INTEGER PRIMARY KEY,
    item_id     INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    done_on     TEXT    NOT NULL,
    description TEXT    NOT NULL,
    cost_cents  INTEGER,
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  TEXT    NOT NULL
);
CREATE INDEX repairs_item ON repairs(item_id);

CREATE TABLE loans (
    id          INTEGER PRIMARY KEY,
    item_id     INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    borrower    TEXT    NOT NULL,
    lent_on     TEXT    NOT NULL,
    due_on      TEXT,
    returned_on TEXT,
    notes       TEXT    NOT NULL DEFAULT '',
    created_by  INTEGER NOT NULL REFERENCES users(id),
    created_at  TEXT    NOT NULL
);
CREATE INDEX loans_item ON loans(item_id);
CREATE INDEX loans_open ON loans(returned_on) WHERE returned_on IS NULL;

CREATE TABLE wishlist (
    id          INTEGER PRIMARY KEY,
    user_id     INTEGER NOT NULL REFERENCES users(id),
    name        TEXT    NOT NULL,
    url         TEXT    NOT NULL DEFAULT '',
    price_cents INTEGER,
    priority    INTEGER NOT NULL DEFAULT 2 CHECK (priority BETWEEN 1 AND 3),
    notes       TEXT    NOT NULL DEFAULT '',
    replaces_item_id INTEGER REFERENCES items(id) ON DELETE SET NULL,
    bought_item_id   INTEGER REFERENCES items(id) ON DELETE SET NULL,
    created_at  TEXT    NOT NULL,
    bought_at   TEXT
);
CREATE INDEX wishlist_user ON wishlist(user_id, bought_at);

CREATE TABLE purchases (
    id            INTEGER PRIMARY KEY,
    item_id       INTEGER NOT NULL UNIQUE REFERENCES items(id) ON DELETE CASCADE,
    receipt_path  TEXT    NOT NULL DEFAULT '',
    receipt_thumb TEXT    NOT NULL DEFAULT '',
    return_by     TEXT,
    warranty_until TEXT,
    notes         TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE disposals (
    id           INTEGER PRIMARY KEY,
    item_id      INTEGER NOT NULL UNIQUE REFERENCES items(id) ON DELETE CASCADE,
    kind         TEXT    NOT NULL CHECK (kind IN ('sold','donated','discarded','lost')),
    done_on      TEXT    NOT NULL,
    amount_cents INTEGER,
    recipient    TEXT    NOT NULL DEFAULT '',
    notes        TEXT    NOT NULL DEFAULT '',
    created_by   INTEGER NOT NULL REFERENCES users(id),
    created_at   TEXT    NOT NULL
);

-- +goose Down
DROP TABLE disposals;
DROP TABLE purchases;
DROP TABLE wishlist;
DROP TABLE loans;
DROP TABLE repairs;
DROP TABLE care;
DROP TABLE outfit_wears;
DROP TABLE outfit_items;
DROP TABLE outfits;
