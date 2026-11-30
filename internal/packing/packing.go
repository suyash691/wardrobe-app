package packing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
)

const (
	timeLayout = time.RFC3339Nano
	dateLayout = "2006-01-02"
)

type Trip struct {
	ID         int64
	Name       string
	StartsOn   *time.Time
	EndsOn     *time.Time
	LocationID *int64
	Notes      string
	CreatedBy  int64
	CreatedAt  time.Time
	ArchivedAt *time.Time
	Total      int
	Packed     int
	Unpacked   int
}

type Entry struct {
	TripID         int64
	ItemID         int64
	Packed         bool
	Unpacked       bool
	PrevLocationID *int64
}

type Service struct {
	db    *sql.DB
	clock clock.Clock
}

func NewService(db *sql.DB, clk clock.Clock) *Service { return &Service{db: db, clock: clk} }

func datePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Format(dateLayout)
}

func parseDatePtr(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := time.Parse(dateLayout, s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func validate(t *Trip) error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len(t.Name) > 80 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	if t.StartsOn != nil && t.EndsOn != nil && t.EndsOn.Before(*t.StartsOn) {
		return fmt.Errorf("%w: dates", ErrInvalidInput)
	}
	return nil
}

func (s *Service) Create(ctx context.Context, t *Trip) error {
	if err := validate(t); err != nil {
		return err
	}
	t.CreatedAt = s.clock.Now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO trips (name, starts_on, ends_on, location_id, notes, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.Name, datePtr(t.StartsOn), datePtr(t.EndsOn), t.LocationID, strings.TrimSpace(t.Notes), t.CreatedBy, t.CreatedAt.UTC().Format(timeLayout))
	if err != nil {
		return err
	}
	t.ID, err = res.LastInsertId()
	return err
}

func (s *Service) Update(ctx context.Context, t *Trip) error {
	if err := validate(t); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE trips SET name=?, starts_on=?, ends_on=?, location_id=?, notes=? WHERE id = ?`,
		t.Name, datePtr(t.StartsOn), datePtr(t.EndsOn), t.LocationID, strings.TrimSpace(t.Notes), t.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const cols = `t.id, t.name, t.starts_on, t.ends_on, t.location_id, t.notes, t.created_by, t.created_at, t.archived_at,
	(SELECT COUNT(*) FROM trip_items ti JOIN items i ON i.id = ti.item_id WHERE ti.trip_id = t.id AND i.deleted_at IS NULL),
	(SELECT COUNT(*) FROM trip_items ti JOIN items i ON i.id = ti.item_id WHERE ti.trip_id = t.id AND i.deleted_at IS NULL AND ti.packed = 1),
	(SELECT COUNT(*) FROM trip_items ti JOIN items i ON i.id = ti.item_id WHERE ti.trip_id = t.id AND i.deleted_at IS NULL AND ti.unpacked = 1)`

type scanner interface{ Scan(...any) error }

func scan(r scanner) (*Trip, error) {
	var t Trip
	var starts, ends, archived sql.NullString
	var loc sql.NullInt64
	var created string
	if err := r.Scan(&t.ID, &t.Name, &starts, &ends, &loc, &t.Notes, &t.CreatedBy, &created, &archived, &t.Total, &t.Packed, &t.Unpacked); err != nil {
		return nil, err
	}
	var err error
	if t.StartsOn, err = parseDatePtr(starts); err != nil {
		return nil, err
	}
	if t.EndsOn, err = parseDatePtr(ends); err != nil {
		return nil, err
	}
	if loc.Valid {
		t.LocationID = &loc.Int64
	}
	if t.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	if archived.Valid {
		at, err := time.Parse(timeLayout, archived.String)
		if err != nil {
			return nil, err
		}
		t.ArchivedAt = &at
	}
	return &t, nil
}

func (s *Service) Get(ctx context.Context, id int64) (*Trip, error) {
	t, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM trips t WHERE t.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return t, err
}

func (s *Service) List(ctx context.Context, archived bool) ([]Trip, error) {
	cond := "t.archived_at IS NULL"
	if archived {
		cond = "t.archived_at IS NOT NULL"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM trips t WHERE `+cond+` ORDER BY COALESCE(t.starts_on, '9999'), t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trip
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (s *Service) Archive(ctx context.Context, id int64, archived bool) error {
	var at any
	if archived {
		at = s.clock.Now().UTC().Format(timeLayout)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE trips SET archived_at = ? WHERE id = ?`, at, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM trips WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Entries(ctx context.Context, tripID int64) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ti.trip_id, ti.item_id, ti.packed, ti.unpacked, ti.prev_location_id FROM trip_items ti JOIN items i ON i.id = ti.item_id
		WHERE ti.trip_id = ? AND i.deleted_at IS NULL ORDER BY ti.sort, i.name COLLATE NOCASE`, tripID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var prev sql.NullInt64
		if err := rows.Scan(&e.TripID, &e.ItemID, &e.Packed, &e.Unpacked, &prev); err != nil {
			return nil, err
		}
		if prev.Valid {
			e.PrevLocationID = &prev.Int64
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) AddItems(ctx context.Context, tripID int64, itemIDs []int64) error {
	if _, err := s.Get(ctx, tripID); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM trip_items WHERE trip_id = ?`, tripID).Scan(&n); err != nil {
			return err
		}
		for _, id := range itemIDs {
			n++
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO trip_items (trip_id, item_id, sort) SELECT ?, id, ? FROM items WHERE id = ? AND deleted_at IS NULL`, tripID, n, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Service) RemoveItem(ctx context.Context, tripID, itemID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM trip_items WHERE trip_id = ? AND item_id = ?`, tripID, itemID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetPacked marks an item packed. When the trip has a location (the
// suitcase), the item moves there and remembers where it came from.
func (s *Service) SetPacked(ctx context.Context, tripID, itemID int64, packed bool) error {
	trip, err := s.Get(ctx, tripID)
	if err != nil {
		return err
	}
	now := s.clock.Now().UTC().Format(timeLayout)
	return s.tx(ctx, func(tx *sql.Tx) error {
		var cur Entry
		var prev sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT packed, unpacked, prev_location_id FROM trip_items WHERE trip_id = ? AND item_id = ?`, tripID, itemID).Scan(&cur.Packed, &cur.Unpacked, &prev)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if packed == cur.Packed {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE trip_items SET packed = ?, unpacked = 0 WHERE trip_id = ? AND item_id = ?`, packed, tripID, itemID); err != nil {
			return err
		}
		if trip.LocationID == nil {
			return nil
		}
		if packed {
			var loc sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT location_id FROM items WHERE id = ?`, itemID).Scan(&loc); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE trip_items SET prev_location_id = ? WHERE trip_id = ? AND item_id = ?`, loc, tripID, itemID); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE items SET location_id = ?, updated_at = ? WHERE id = ?`, *trip.LocationID, now, itemID)
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE items SET location_id = ?, updated_at = ? WHERE id = ? AND location_id = ?`, prev, now, itemID, *trip.LocationID)
		return err
	})
}

// SetUnpacked marks a packed item unpacked after the trip and returns it
// to its previous location.
func (s *Service) SetUnpacked(ctx context.Context, tripID, itemID int64, unpacked bool) error {
	trip, err := s.Get(ctx, tripID)
	if err != nil {
		return err
	}
	now := s.clock.Now().UTC().Format(timeLayout)
	return s.tx(ctx, func(tx *sql.Tx) error {
		var prev sql.NullInt64
		var packed bool
		err := tx.QueryRowContext(ctx, `SELECT packed, prev_location_id FROM trip_items WHERE trip_id = ? AND item_id = ?`, tripID, itemID).Scan(&packed, &prev)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE trip_items SET unpacked = ? WHERE trip_id = ? AND item_id = ?`, unpacked && packed, tripID, itemID); err != nil {
			return err
		}
		if trip.LocationID == nil || !packed {
			return nil
		}
		if unpacked {
			_, err = tx.ExecContext(ctx, `UPDATE items SET location_id = ?, updated_at = ? WHERE id = ? AND location_id = ?`, prev, now, itemID, *trip.LocationID)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE items SET location_id = ?, updated_at = ? WHERE id = ?`, *trip.LocationID, now, itemID)
		}
		return err
	})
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
