-- +goose Up
CREATE TABLE categories (
    id        INTEGER PRIMARY KEY,
    parent_id INTEGER REFERENCES categories(id),
    key       TEXT    NOT NULL DEFAULT '',
    name      TEXT    NOT NULL DEFAULT '',
    sort      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX categories_parent ON categories(parent_id);

INSERT INTO categories (id, parent_id, key, sort) VALUES
    (1,  NULL, 'category.tops', 1),
    (2,  NULL, 'category.bottoms', 2),
    (3,  NULL, 'category.dresses', 3),
    (4,  NULL, 'category.outerwear', 4),
    (5,  NULL, 'category.shoes', 5),
    (6,  NULL, 'category.accessories', 6),
    (7,  NULL, 'category.underwear', 7),
    (8,  NULL, 'category.sportswear', 8),
    (9,  NULL, 'category.sleepwear', 9),
    (10, NULL, 'category.other', 10),
    (11, 1, 'category.tops.tshirt', 1),
    (12, 1, 'category.tops.shirt', 2),
    (13, 1, 'category.tops.blouse', 3),
    (14, 1, 'category.tops.sweater', 4),
    (15, 1, 'category.tops.hoodie', 5),
    (16, 1, 'category.tops.top', 6),
    (17, 2, 'category.bottoms.jeans', 1),
    (18, 2, 'category.bottoms.trousers', 2),
    (19, 2, 'category.bottoms.shorts', 3),
    (20, 2, 'category.bottoms.skirt', 4),
    (21, 2, 'category.bottoms.leggings', 5),
    (22, 4, 'category.outerwear.jacket', 1),
    (23, 4, 'category.outerwear.coat', 2),
    (24, 4, 'category.outerwear.blazer', 3),
    (25, 4, 'category.outerwear.vest', 4),
    (26, 5, 'category.shoes.sneakers', 1),
    (27, 5, 'category.shoes.boots', 2),
    (28, 5, 'category.shoes.heels', 3),
    (29, 5, 'category.shoes.flats', 4),
    (30, 5, 'category.shoes.sandals', 5),
    (31, 6, 'category.accessories.bag', 1),
    (32, 6, 'category.accessories.belt', 2),
    (33, 6, 'category.accessories.hat', 3),
    (34, 6, 'category.accessories.scarf', 4),
    (35, 6, 'category.accessories.jewellery', 5),
    (36, 6, 'category.accessories.glasses', 6),
    (37, 7, 'category.underwear.socks', 1),
    (38, 7, 'category.underwear.underwear', 2),
    (39, 7, 'category.underwear.bra', 3);

CREATE TABLE locations (
    id        INTEGER PRIMARY KEY,
    name      TEXT    NOT NULL,
    kind      TEXT    NOT NULL CHECK (kind IN ('wardrobe','drawer','shelf','box','suitcase','laundry','external')),
    sort      INTEGER NOT NULL DEFAULT 0,
    created_at TEXT   NOT NULL
);

CREATE TABLE items (
    id           INTEGER PRIMARY KEY,
    name         TEXT    NOT NULL,
    category_id  INTEGER NOT NULL REFERENCES categories(id),
    owner_id     INTEGER REFERENCES users(id),
    brand        TEXT    NOT NULL DEFAULT '',
    size         TEXT    NOT NULL DEFAULT '',
    material     TEXT    NOT NULL DEFAULT '',
    colors       TEXT    NOT NULL DEFAULT '',
    seasons      TEXT    NOT NULL DEFAULT '',
    condition    TEXT    NOT NULL DEFAULT 'good' CHECK (condition IN ('new','good','worn','repair')),
    quantity     INTEGER NOT NULL DEFAULT 1 CHECK (quantity >= 1),
    price_cents  INTEGER,
    purchased_at TEXT,
    store        TEXT    NOT NULL DEFAULT '',
    location_id  INTEGER REFERENCES locations(id) ON DELETE SET NULL,
    status       TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active','laundry','storage','lent','for_sale','donated','discarded','lost')),
    notes        TEXT    NOT NULL DEFAULT '',
    created_by   INTEGER NOT NULL REFERENCES users(id),
    created_at   TEXT    NOT NULL,
    updated_at   TEXT    NOT NULL,
    deleted_at   TEXT
);
CREATE INDEX items_owner ON items(owner_id);
CREATE INDEX items_category ON items(category_id);
CREATE INDEX items_location ON items(location_id);
CREATE INDEX items_status ON items(status);
CREATE INDEX items_deleted ON items(deleted_at);

CREATE TABLE item_photos (
    id         INTEGER PRIMARY KEY,
    item_id    INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    path       TEXT    NOT NULL,
    thumb_path TEXT    NOT NULL,
    width      INTEGER NOT NULL,
    height     INTEGER NOT NULL,
    is_cover   INTEGER NOT NULL DEFAULT 0,
    sort       INTEGER NOT NULL DEFAULT 0,
    created_at TEXT    NOT NULL
);
CREATE INDEX item_photos_item ON item_photos(item_id);

CREATE TABLE tags (
    id   INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);
CREATE TABLE item_tags (
    item_id INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (item_id, tag_id)
);

CREATE VIRTUAL TABLE items_fts USING fts5(name, brand, notes, store, tags, tokenize='unicode61 remove_diacritics 2');

-- +goose Down
DROP TABLE items_fts;
DROP TABLE item_tags;
DROP TABLE tags;
DROP TABLE item_photos;
DROP TABLE items;
DROP TABLE locations;
DROP TABLE categories;
