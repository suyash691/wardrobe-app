-- +goose Up
CREATE TABLE wear_log (
    id         INTEGER PRIMARY KEY,
    item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    worn_on    TEXT    NOT NULL,
    created_at TEXT    NOT NULL,
    UNIQUE (item_id, worn_on)
);
CREATE INDEX wear_log_item ON wear_log(item_id, worn_on DESC);
CREATE INDEX wear_log_worn_on ON wear_log(worn_on);

-- +goose Down
DROP TABLE wear_log;
