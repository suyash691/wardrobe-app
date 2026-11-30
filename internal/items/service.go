package items

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

type Service struct {
	db    *sql.DB
	clock clock.Clock
}

func NewService(db *sql.DB, clk clock.Clock) *Service { return &Service{db: db, clock: clk} }

const timeLayout = time.RFC3339Nano

func ts(t time.Time) string { return t.UTC().Format(timeLayout) }

func tsPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}

func parseTS(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := time.Parse(timeLayout, s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (s *Service) Validate(it *Item) error {
	it.Name = strings.TrimSpace(it.Name)
	if it.Name == "" || len(it.Name) > 120 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	if it.CategoryID == 0 {
		return fmt.Errorf("%w: category", ErrInvalidInput)
	}
	if !contains(Statuses, it.Status) {
		return fmt.Errorf("%w: status", ErrInvalidInput)
	}
	if !contains(Conditions, it.Condition) {
		return fmt.Errorf("%w: condition", ErrInvalidInput)
	}
	if it.Quantity < 1 || it.Quantity > 999 {
		return fmt.Errorf("%w: quantity", ErrInvalidInput)
	}
	if it.PriceCents != nil && *it.PriceCents < 0 {
		return fmt.Errorf("%w: price", ErrInvalidInput)
	}
	for _, c := range it.Colors {
		if !contains(Colors, c) {
			return fmt.Errorf("%w: color", ErrInvalidInput)
		}
	}
	for _, c := range it.Seasons {
		if !contains(Seasons, c) {
			return fmt.Errorf("%w: season", ErrInvalidInput)
		}
	}
	return nil
}

const itemCols = `i.id, i.name, i.category_id, i.owner_id, i.brand, i.size, i.material, i.colors, i.seasons, i.condition, i.quantity,
	i.price_cents, i.purchased_at, i.store, i.location_id, i.status, i.notes, i.created_by, i.created_at, i.updated_at, i.deleted_at,
	(SELECT id FROM item_photos p WHERE p.item_id = i.id ORDER BY p.is_cover DESC, p.sort, p.id LIMIT 1),
	(SELECT COUNT(*) FROM item_photos p WHERE p.item_id = i.id),
	(SELECT GROUP_CONCAT(t.name, ',') FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE it.item_id = i.id),
	(SELECT COUNT(*) FROM wear_log w WHERE w.item_id = i.id),
	(SELECT MAX(worn_on) FROM wear_log w WHERE w.item_id = i.id)`

type scanner interface{ Scan(...any) error }

func scanItem(r scanner) (*Item, error) { return scanItemWith(r) }

// scanItemWith scans itemCols followed by any extra columns into extra.
func scanItemWith(r scanner, extra ...any) (*Item, error) {
	var it Item
	var colors, seasons, created, updated string
	var purchased, deleted, tags, lastWorn sql.NullString
	var owner, location, price, cover sql.NullInt64
	dest := []any{&it.ID, &it.Name, &it.CategoryID, &owner, &it.Brand, &it.Size, &it.Material, &colors, &seasons, &it.Condition, &it.Quantity,
		&price, &purchased, &it.Store, &location, &it.Status, &it.Notes, &it.CreatedBy, &created, &updated, &deleted, &cover, &it.PhotoCount, &tags,
		&it.WearCount, &lastWorn}
	err := r.Scan(append(dest, extra...)...)
	if err != nil {
		return nil, err
	}
	if lastWorn.Valid {
		t, err := time.Parse(dateLayout, lastWorn.String)
		if err != nil {
			return nil, err
		}
		it.LastWorn = &t
	}
	it.Colors, it.Seasons = splitList(colors), splitList(seasons)
	if owner.Valid {
		it.OwnerID = &owner.Int64
	}
	if location.Valid {
		it.LocationID = &location.Int64
	}
	if price.Valid {
		it.PriceCents = &price.Int64
	}
	if cover.Valid {
		it.CoverPhotoID = &cover.Int64
	}
	if tags.Valid && tags.String != "" {
		it.Tags = strings.Split(tags.String, ",")
	}
	if it.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	if it.UpdatedAt, err = time.Parse(timeLayout, updated); err != nil {
		return nil, err
	}
	if it.PurchasedAt, err = parseTS(purchased); err != nil {
		return nil, err
	}
	if it.DeletedAt, err = parseTS(deleted); err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Service) Create(ctx context.Context, it *Item) error {
	if err := s.Validate(it); err != nil {
		return err
	}
	now := s.clock.Now()
	it.CreatedAt, it.UpdatedAt = now, now
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO items (name, category_id, owner_id, brand, size, material, colors, seasons, condition, quantity,
			price_cents, purchased_at, store, location_id, status, notes, created_by, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			it.Name, it.CategoryID, it.OwnerID, it.Brand, it.Size, it.Material, joinList(it.Colors), joinList(it.Seasons), it.Condition, it.Quantity,
			it.PriceCents, tsPtr(it.PurchasedAt), it.Store, it.LocationID, it.Status, it.Notes, it.CreatedBy, ts(now), ts(now))
		if err != nil {
			return err
		}
		if it.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		return s.syncTagsAndIndex(ctx, tx, it)
	})
}

func (s *Service) Update(ctx context.Context, it *Item) error {
	if err := s.Validate(it); err != nil {
		return err
	}
	now := s.clock.Now()
	it.UpdatedAt = now
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE items SET name=?, category_id=?, owner_id=?, brand=?, size=?, material=?, colors=?, seasons=?, condition=?, quantity=?,
			price_cents=?, purchased_at=?, store=?, location_id=?, status=?, notes=?, updated_at=? WHERE id = ? AND deleted_at IS NULL`,
			it.Name, it.CategoryID, it.OwnerID, it.Brand, it.Size, it.Material, joinList(it.Colors), joinList(it.Seasons), it.Condition, it.Quantity,
			it.PriceCents, tsPtr(it.PurchasedAt), it.Store, it.LocationID, it.Status, it.Notes, ts(now), it.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return s.syncTagsAndIndex(ctx, tx, it)
	})
}

func (s *Service) syncTagsAndIndex(ctx context.Context, tx *sql.Tx, it *Item) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM item_tags WHERE item_id = ?`, it.ID); err != nil {
		return err
	}
	for _, name := range it.Tags {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO tags (name) VALUES (?)`, name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_tags (item_id, tag_id) SELECT ?, id FROM tags WHERE name = ?`, it.ID, name); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM items_fts WHERE rowid = ?`, it.ID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO items_fts (rowid, name, brand, notes, store, tags) VALUES (?, ?, ?, ?, ?, ?)`,
		it.ID, it.Name, it.Brand, it.Notes, it.Store, strings.Join(it.Tags, " "))
	return err
}

func (s *Service) Get(ctx context.Context, id int64) (*Item, error) {
	it, err := scanItem(s.db.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.id = ? AND i.deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return it, err
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE items SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`, ts(s.clock.Now()), ts(s.clock.Now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM items_fts WHERE rowid = ?`, id)
	return err
}

func (s *Service) Duplicate(ctx context.Context, id, byUser int64) (*Item, error) {
	src, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	dup := *src
	dup.ID, dup.CoverPhotoID, dup.PhotoCount = 0, nil, 0
	dup.CreatedBy = byUser
	if err := s.Create(ctx, &dup); err != nil {
		return nil, err
	}
	return &dup, nil
}

// ftsQuery turns free text into a prefix-matching FTS5 query, quoting each
// token so user input cannot inject FTS syntax.
func ftsQuery(q string) string {
	var parts []string
	for _, tok := range strings.Fields(q) {
		tok = strings.ReplaceAll(tok, `"`, `""`)
		parts = append(parts, `"`+tok+`"*`)
	}
	return strings.Join(parts, " ")
}

func (s *Service) List(ctx context.Context, f Filter) ([]Item, int, error) {
	where := []string{"i.deleted_at IS NULL"}
	var args []any
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "i.id IN (SELECT rowid FROM items_fts WHERE items_fts MATCH ?)")
		args = append(args, ftsQuery(q))
	}
	if f.OwnerID != nil {
		where = append(where, "i.owner_id = ?")
		args = append(args, *f.OwnerID)
	} else if f.Shared {
		where = append(where, "i.owner_id IS NULL")
	}
	if f.CategoryID != nil {
		where = append(where, "(i.category_id = ? OR i.category_id IN (SELECT id FROM categories WHERE parent_id = ?))")
		args = append(args, *f.CategoryID, *f.CategoryID)
	}
	if f.Color != "" {
		where = append(where, "(',' || i.colors || ',') LIKE ?")
		args = append(args, "%,"+f.Color+",%")
	}
	if f.Season != "" {
		where = append(where, "(',' || i.seasons || ',') LIKE ?")
		args = append(args, "%,"+f.Season+",%")
	}
	if f.LocationID != nil {
		where = append(where, "i.location_id = ?")
		args = append(args, *f.LocationID)
	}
	if f.Status != "" {
		where = append(where, "i.status = ?")
		args = append(args, f.Status)
	}
	if f.Tag != "" {
		where = append(where, "i.id IN (SELECT item_id FROM item_tags it JOIN tags t ON t.id = it.tag_id WHERE t.name = ?)")
		args = append(args, f.Tag)
	}
	const lastWorn = "(SELECT MAX(worn_on) FROM wear_log w WHERE w.item_id = i.id)"
	const wears = "(SELECT COUNT(*) FROM wear_log w WHERE w.item_id = i.id)"
	if f.UnwornSince != nil {
		where = append(where, "COALESCE("+lastWorn+", '') < ?")
		args = append(args, f.UnwornSince.Format(dateLayout))
	}
	if f.WornOnly {
		where = append(where, wears+" > 0")
	}
	order := map[string]string{
		"newest": "i.created_at DESC, i.id DESC", "oldest": "i.created_at, i.id", "name": "i.name COLLATE NOCASE, i.id",
		"price_desc": "i.price_cents DESC NULLS LAST, i.id", "price_asc": "i.price_cents ASC NULLS LAST, i.id",
		"last_worn": lastWorn + " DESC NULLS LAST, i.id", "most_worn": wears + " DESC, i.id",
		"cost_per_wear": "CASE WHEN i.price_cents IS NULL OR " + wears + " = 0 THEN NULL ELSE i.price_cents / " + wears + " END DESC NULLS LAST, i.id",
	}[f.Sort]
	if order == "" {
		order = "i.created_at DESC, i.id DESC"
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 60
	}
	w := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items i WHERE `+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items i WHERE `+w+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, limit, f.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, *it)
	}
	return out, total, rows.Err()
}

func (s *Service) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE deleted_at IS NULL`).Scan(&n)
	return n, err
}

func (s *Service) Tags(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT t.name FROM tags t JOIN item_tags it ON it.tag_id = t.id JOIN items i ON i.id = it.item_id WHERE i.deleted_at IS NULL ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Service) Categories(ctx context.Context) ([]Category, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, parent_id, key, name, sort FROM categories ORDER BY parent_id NULLS FIRST, sort, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Category
	for rows.Next() {
		var c Category
		var parent sql.NullInt64
		if err := rows.Scan(&c.ID, &parent, &c.Key, &c.Name, &c.Sort); err != nil {
			return nil, err
		}
		if parent.Valid {
			c.ParentID = &parent.Int64
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) Locations(ctx context.Context) ([]Location, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.id, l.name, l.kind, l.sort, l.created_at,
		(SELECT COUNT(*) FROM items i WHERE i.location_id = l.id AND i.deleted_at IS NULL) FROM locations l ORDER BY l.sort, l.name COLLATE NOCASE, l.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Location
	for rows.Next() {
		var l Location
		var created string
		if err := rows.Scan(&l.ID, &l.Name, &l.Kind, &l.Sort, &created, &l.ItemCount); err != nil {
			return nil, err
		}
		if l.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *Service) CreateLocation(ctx context.Context, name, kind string) (*Location, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return nil, fmt.Errorf("%w: name", ErrInvalidInput)
	}
	if !contains(LocationKinds, kind) {
		return nil, fmt.Errorf("%w: kind", ErrInvalidInput)
	}
	now := s.clock.Now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO locations (name, kind, created_at) VALUES (?, ?, ?)`, name, kind, ts(now))
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Location{ID: id, Name: name, Kind: kind, CreatedAt: now}, nil
}

func (s *Service) UpdateLocation(ctx context.Context, id int64, name, kind string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	if !contains(LocationKinds, kind) {
		return fmt.Errorf("%w: kind", ErrInvalidInput)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE locations SET name = ?, kind = ? WHERE id = ?`, name, kind, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) DeleteLocation(ctx context.Context, id int64) error {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items WHERE location_id = ? AND deleted_at IS NULL`, id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrInUse
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM locations WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Photos(ctx context.Context, itemID int64) ([]Photo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, item_id, path, thumb_path, width, height, is_cover, sort, created_at FROM item_photos WHERE item_id = ? ORDER BY is_cover DESC, sort, id`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Photo
	for rows.Next() {
		p, err := scanPhoto(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

func scanPhoto(r scanner) (*Photo, error) {
	var p Photo
	var created string
	if err := r.Scan(&p.ID, &p.ItemID, &p.Path, &p.ThumbPath, &p.Width, &p.Height, &p.IsCover, &p.Sort, &created); err != nil {
		return nil, err
	}
	var err error
	p.CreatedAt, err = time.Parse(timeLayout, created)
	return &p, err
}

func (s *Service) Photo(ctx context.Context, id int64) (*Photo, error) {
	p, err := scanPhoto(s.db.QueryRowContext(ctx, `SELECT id, item_id, path, thumb_path, width, height, is_cover, sort, created_at FROM item_photos WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *Service) AddPhoto(ctx context.Context, p *Photo) error {
	if _, err := s.Get(ctx, p.ItemID); err != nil {
		return err
	}
	p.CreatedAt = s.clock.Now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_photos WHERE item_id = ?`, p.ItemID).Scan(&n); err != nil {
			return err
		}
		p.IsCover, p.Sort = n == 0, n
		res, err := tx.ExecContext(ctx, `INSERT INTO item_photos (item_id, path, thumb_path, width, height, is_cover, sort, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			p.ItemID, p.Path, p.ThumbPath, p.Width, p.Height, p.IsCover, p.Sort, ts(p.CreatedAt))
		if err != nil {
			return err
		}
		p.ID, err = res.LastInsertId()
		return err
	})
}

func (s *Service) SetCover(ctx context.Context, itemID, photoID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE item_photos SET is_cover = 1 WHERE id = ? AND item_id = ?`, photoID, itemID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `UPDATE item_photos SET is_cover = 0 WHERE item_id = ? AND id != ?`, itemID, photoID)
		return err
	})
}

// DeletePhoto removes the row and returns it so the caller can unlink files.
func (s *Service) DeletePhoto(ctx context.Context, itemID, photoID int64) (*Photo, error) {
	p, err := s.Photo(ctx, photoID)
	if err != nil {
		return nil, err
	}
	if p.ItemID != itemID {
		return nil, ErrNotFound
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM item_photos WHERE id = ?`, photoID); err != nil {
			return err
		}
		if p.IsCover {
			_, err := tx.ExecContext(ctx, `UPDATE item_photos SET is_cover = 1 WHERE id = (SELECT id FROM item_photos WHERE item_id = ? ORDER BY sort, id LIMIT 1)`, itemID)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Service) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
