package outfits

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

//i18n:keys occasion.work occasion.casual occasion.sport occasion.evening occasion.formal occasion.travel occasion.home
var Occasions = []string{"work", "casual", "sport", "evening", "formal", "travel", "home"}

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
)

const (
	timeLayout = time.RFC3339Nano
	dateLayout = "2006-01-02"
)

type Outfit struct {
	ID        int64
	Name      string
	OwnerID   *int64
	Occasions []string
	Notes     string
	PhotoPath string
	ThumbPath string
	CreatedBy int64
	CreatedAt time.Time
	UpdatedAt time.Time
	ItemIDs   []int64
	WearCount int
	LastWorn  *time.Time
}

type Service struct {
	db    *sql.DB
	clock clock.Clock
}

func NewService(db *sql.DB, clk clock.Clock) *Service { return &Service{db: db, clock: clk} }

func ts(t time.Time) string { return t.UTC().Format(timeLayout) }

func validate(o *Outfit) error {
	o.Name = strings.TrimSpace(o.Name)
	if o.Name == "" || len(o.Name) > 80 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	for _, oc := range o.Occasions {
		found := false
		for _, v := range Occasions {
			if v == oc {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%w: occasion", ErrInvalidInput)
		}
	}
	if len(o.ItemIDs) == 0 {
		return fmt.Errorf("%w: items", ErrInvalidInput)
	}
	return nil
}

func (s *Service) Create(ctx context.Context, o *Outfit) error {
	if err := validate(o); err != nil {
		return err
	}
	now := s.clock.Now()
	o.CreatedAt, o.UpdatedAt = now, now
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO outfits (name, owner_id, occasions, notes, created_by, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			o.Name, o.OwnerID, strings.Join(o.Occasions, ","), strings.TrimSpace(o.Notes), o.CreatedBy, ts(now), ts(now))
		if err != nil {
			return err
		}
		if o.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		return s.setItems(ctx, tx, o)
	})
}

func (s *Service) Update(ctx context.Context, o *Outfit) error {
	if err := validate(o); err != nil {
		return err
	}
	o.UpdatedAt = s.clock.Now()
	return s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE outfits SET name=?, owner_id=?, occasions=?, notes=?, updated_at=? WHERE id = ? AND deleted_at IS NULL`,
			o.Name, o.OwnerID, strings.Join(o.Occasions, ","), strings.TrimSpace(o.Notes), ts(o.UpdatedAt), o.ID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return s.setItems(ctx, tx, o)
	})
}

// setItems replaces the membership; unknown or deleted items are dropped
// silently and the outfit must keep at least one.
func (s *Service) setItems(ctx context.Context, tx *sql.Tx, o *Outfit) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM outfit_items WHERE outfit_id = ?`, o.ID); err != nil {
		return err
	}
	kept := 0
	seen := map[int64]bool{}
	for i, id := range o.ItemIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		res, err := tx.ExecContext(ctx, `INSERT INTO outfit_items (outfit_id, item_id, sort) SELECT ?, id, ? FROM items WHERE id = ? AND deleted_at IS NULL`, o.ID, i, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			kept++
		}
	}
	if kept == 0 {
		return fmt.Errorf("%w: items", ErrInvalidInput)
	}
	return nil
}

func (s *Service) SetPhoto(ctx context.Context, id int64, path, thumb string) (oldPath, oldThumb string, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT photo_path, thumb_path FROM outfits WHERE id = ? AND deleted_at IS NULL`, id).Scan(&oldPath, &oldThumb); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE outfits SET photo_path = ?, thumb_path = ?, updated_at = ? WHERE id = ?`, path, thumb, ts(s.clock.Now()), id)
		return err
	})
	return
}

const cols = `o.id, o.name, o.owner_id, o.occasions, o.notes, o.photo_path, o.thumb_path, o.created_by, o.created_at, o.updated_at,
	(SELECT GROUP_CONCAT(item_id) FROM (SELECT item_id FROM outfit_items oi WHERE oi.outfit_id = o.id ORDER BY oi.sort, oi.item_id)),
	(SELECT COUNT(*) FROM outfit_wears w WHERE w.outfit_id = o.id),
	(SELECT MAX(worn_on) FROM outfit_wears w WHERE w.outfit_id = o.id)`

type scanner interface{ Scan(...any) error }

func scan(r scanner) (*Outfit, error) {
	var o Outfit
	var owner sql.NullInt64
	var occ, created, updated string
	var ids, last sql.NullString
	if err := r.Scan(&o.ID, &o.Name, &owner, &occ, &o.Notes, &o.PhotoPath, &o.ThumbPath, &o.CreatedBy, &created, &updated, &ids, &o.WearCount, &last); err != nil {
		return nil, err
	}
	if owner.Valid {
		o.OwnerID = &owner.Int64
	}
	if occ != "" {
		o.Occasions = strings.Split(occ, ",")
	}
	var err error
	if o.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	if o.UpdatedAt, err = time.Parse(timeLayout, updated); err != nil {
		return nil, err
	}
	if ids.Valid && ids.String != "" {
		for _, part := range strings.Split(ids.String, ",") {
			var id int64
			if _, err := fmt.Sscan(part, &id); err == nil {
				o.ItemIDs = append(o.ItemIDs, id)
			}
		}
	}
	if last.Valid {
		t, err := time.Parse(dateLayout, last.String)
		if err != nil {
			return nil, err
		}
		o.LastWorn = &t
	}
	return &o, nil
}

func (s *Service) Get(ctx context.Context, id int64) (*Outfit, error) {
	o, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM outfits o WHERE o.id = ? AND o.deleted_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return o, err
}

type Filter struct {
	OwnerID  *int64
	Occasion string
	ItemID   *int64
}

func (s *Service) List(ctx context.Context, f Filter) ([]Outfit, error) {
	where := []string{"o.deleted_at IS NULL"}
	var args []any
	if f.OwnerID != nil {
		where = append(where, "o.owner_id = ?")
		args = append(args, *f.OwnerID)
	}
	if f.Occasion != "" {
		where = append(where, "(',' || o.occasions || ',') LIKE ?")
		args = append(args, "%,"+f.Occasion+",%")
	}
	if f.ItemID != nil {
		where = append(where, "o.id IN (SELECT outfit_id FROM outfit_items WHERE item_id = ?)")
		args = append(args, *f.ItemID)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM outfits o WHERE `+strings.Join(where, " AND ")+` ORDER BY o.updated_at DESC, o.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outfit
	for rows.Next() {
		o, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE outfits SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL`, ts(s.clock.Now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Wear logs the outfit and every item in it for the day; items already
// logged that day are left alone. Returns how many item wears were added.
func (s *Service) Wear(ctx context.Context, id, userID int64, wornOn time.Time) (int64, error) {
	o, err := s.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	day := wornOn.Format(dateLayout)
	now := ts(s.clock.Now())
	var added int64
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO outfit_wears (outfit_id, user_id, worn_on) VALUES (?, ?, ?)`, id, userID, day); err != nil {
			return err
		}
		for _, itemID := range o.ItemIDs {
			res, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO wear_log (item_id, user_id, worn_on, created_at) SELECT ?, ?, ?, ? FROM items WHERE id = ? AND deleted_at IS NULL`,
				itemID, userID, day, now, itemID)
			if err != nil {
				return err
			}
			n, _ := res.RowsAffected()
			added += n
		}
		return nil
	})
	return added, err
}

// Suggest returns outfits for an occasion ordered by least recently worn,
// so the same thing is not proposed twice in a row.
func (s *Service) Suggest(ctx context.Context, occasion string, limit int) ([]Outfit, error) {
	if limit <= 0 {
		limit = 3
	}
	where := "o.deleted_at IS NULL"
	var args []any
	if occasion != "" {
		where += " AND (',' || o.occasions || ',') LIKE ?"
		args = append(args, "%,"+occasion+",%")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM outfits o WHERE `+where+
		` AND NOT EXISTS (SELECT 1 FROM outfit_items oi JOIN items i ON i.id = oi.item_id WHERE oi.outfit_id = o.id AND (i.deleted_at IS NOT NULL OR i.status != 'active'))
		ORDER BY (SELECT MAX(worn_on) FROM outfit_wears w WHERE w.outfit_id = o.id) NULLS FIRST, o.id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Outfit
	for rows.Next() {
		o, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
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
