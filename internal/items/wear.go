package items

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const dateLayout = "2006-01-02"

type Wear struct {
	ID        int64
	ItemID    int64
	UserID    int64
	WornOn    time.Time
	CreatedAt time.Time
}

var ErrFutureDate = errors.New("date in the future")

// LogWear records one wear per item per day; a repeat for the same day is a
// no-op and returns false.
func (s *Service) LogWear(ctx context.Context, itemID, userID int64, wornOn, today time.Time) (bool, error) {
	if wornOn.After(today) {
		return false, ErrFutureDate
	}
	if _, err := s.Get(ctx, itemID); err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO wear_log (item_id, user_id, worn_on, created_at) VALUES (?, ?, ?, ?)`,
		itemID, userID, wornOn.Format(dateLayout), ts(s.clock.Now()))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Service) DeleteWear(ctx context.Context, itemID, wearID int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM wear_log WHERE id = ? AND item_id = ?`, wearID, itemID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Wears(ctx context.Context, itemID int64, limit int) ([]Wear, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, item_id, user_id, worn_on, created_at FROM wear_log WHERE item_id = ? ORDER BY worn_on DESC, id DESC LIMIT ?`, itemID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Wear
	for rows.Next() {
		var w Wear
		var worn, created string
		if err := rows.Scan(&w.ID, &w.ItemID, &w.UserID, &worn, &created); err != nil {
			return nil, err
		}
		if w.WornOn, err = time.Parse(dateLayout, worn); err != nil {
			return nil, err
		}
		if w.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// CostPerWear is price divided by wears; nil without a price or any wear.
func (it *Item) CostPerWear() *int64 {
	if it.PriceCents == nil || it.WearCount == 0 {
		return nil
	}
	v := *it.PriceCents / int64(it.WearCount)
	return &v
}

func (s *Service) SetStatus(ctx context.Context, ids []int64, status string) (int64, error) {
	if !contains(Statuses, status) {
		return 0, fmt.Errorf("%w: status", ErrInvalidInput)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if len(ids) > 500 {
		ids = ids[:500]
	}
	args := []any{status, ts(s.clock.Now())}
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE items SET status = ?, updated_at = ? WHERE deleted_at IS NULL AND id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type Count struct {
	Key   string
	ID    *int64
	Count int
}

type Summary struct {
	Items           int
	ValueCents      int64
	InLaundry       int
	Unworn          int
	WornLast7Days   int
	ByOwner         []Count
	ByStatus        []Count
	ByTopCategory   []Count
	RecentlyWorn    []Item
	UnwornCandidate []Item
}

// Summary powers the dashboard. unwornSince is the cutoff date for "not
// worn recently"; today bounds the recent-wear window.
func (s *Service) Summary(ctx context.Context, unwornSince, today time.Time) (*Summary, error) {
	var sum Summary
	var value sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(price_cents * quantity), 0),
		COALESCE(SUM(CASE WHEN status = 'laundry' THEN 1 ELSE 0 END), 0) FROM items WHERE deleted_at IS NULL`).Scan(&sum.Items, &value, &sum.InLaundry)
	if err != nil {
		return nil, err
	}
	sum.ValueCents = value.Int64

	since := unwornSince.Format(dateLayout)
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items i WHERE i.deleted_at IS NULL AND i.status = 'active'
		AND COALESCE((SELECT MAX(worn_on) FROM wear_log w WHERE w.item_id = i.id), '') < ?`, since).Scan(&sum.Unworn); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT item_id) FROM wear_log WHERE worn_on > ? AND worn_on <= ?`,
		today.AddDate(0, 0, -7).Format(dateLayout), today.Format(dateLayout)).Scan(&sum.WornLast7Days); err != nil {
		return nil, err
	}

	if sum.ByOwner, err = s.counts(ctx, `SELECT COALESCE(CAST(owner_id AS TEXT), ''), owner_id, COUNT(*) FROM items WHERE deleted_at IS NULL GROUP BY owner_id ORDER BY owner_id NULLS LAST`); err != nil {
		return nil, err
	}
	if sum.ByStatus, err = s.counts(ctx, `SELECT status, NULL, COUNT(*) FROM items WHERE deleted_at IS NULL GROUP BY status ORDER BY COUNT(*) DESC`); err != nil {
		return nil, err
	}
	if sum.ByTopCategory, err = s.counts(ctx, `SELECT COALESCE(p.key, c.key), COALESCE(p.id, c.id), COUNT(*) FROM items i
		JOIN categories c ON c.id = i.category_id LEFT JOIN categories p ON p.id = c.parent_id
		WHERE i.deleted_at IS NULL GROUP BY COALESCE(p.id, c.id) ORDER BY COUNT(*) DESC, COALESCE(p.sort, c.sort)`); err != nil {
		return nil, err
	}
	if sum.RecentlyWorn, _, err = s.List(ctx, Filter{Sort: "last_worn", Limit: 6, WornOnly: true}); err != nil {
		return nil, err
	}
	if sum.UnwornCandidate, _, err = s.List(ctx, Filter{Status: "active", UnwornSince: &unwornSince, Sort: "oldest", Limit: 6}); err != nil {
		return nil, err
	}
	return &sum, nil
}

func (s *Service) counts(ctx context.Context, query string) ([]Count, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Count
	for rows.Next() {
		var c Count
		var id sql.NullInt64
		if err := rows.Scan(&c.Key, &id, &c.Count); err != nil {
			return nil, err
		}
		if id.Valid {
			c.ID = &id.Int64
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
