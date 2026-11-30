package items

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

type Bucket struct {
	Key   string
	Label string
	Count int
	Cents int64
}

type Insights struct {
	Items         int
	ValueCents    int64
	ByOwnerValue  []Bucket
	ByColor       []Bucket
	ByBrand       []Bucket
	ByCondition   []Bucket
	SpendByMonth  []Bucket
	SpendByOwner  []Bucket
	RepairsCents  int64
	SoldCents     int64
	WearsByMonth  []Bucket
	MostWorn      []Item
	BestValue     []Item
	WorstValue    []Item
	NeverWorn     int
	OwnerNameByID map[int64]string
}

// Insights computes the report page. months bounds the time series.
func (s *Service) Insights(ctx context.Context, today time.Time, months int) (*Insights, error) {
	if months <= 0 || months > 60 {
		months = 12
	}
	var in Insights
	var value sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), SUM(price_cents * quantity) FROM items WHERE deleted_at IS NULL`).Scan(&in.Items, &value); err != nil {
		return nil, err
	}
	in.ValueCents = value.Int64

	var err error
	if in.ByOwnerValue, err = s.buckets(ctx, `SELECT COALESCE(CAST(owner_id AS TEXT), ''), COUNT(*), COALESCE(SUM(price_cents * quantity), 0) FROM items WHERE deleted_at IS NULL GROUP BY owner_id ORDER BY owner_id NULLS LAST`); err != nil {
		return nil, err
	}
	if in.ByColor, err = s.colorBuckets(ctx); err != nil {
		return nil, err
	}
	if in.ByBrand, err = s.buckets(ctx, `SELECT brand, COUNT(*), COALESCE(SUM(price_cents * quantity), 0) FROM items WHERE deleted_at IS NULL AND brand != '' GROUP BY brand COLLATE NOCASE ORDER BY COUNT(*) DESC, brand LIMIT 12`); err != nil {
		return nil, err
	}
	if in.ByCondition, err = s.buckets(ctx, `SELECT condition, COUNT(*), 0 FROM items WHERE deleted_at IS NULL GROUP BY condition ORDER BY COUNT(*) DESC`); err != nil {
		return nil, err
	}
	since := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -(months - 1), 0)
	if in.SpendByMonth, err = s.buckets(ctx, `SELECT substr(purchased_at, 1, 7), COUNT(*), COALESCE(SUM(price_cents * quantity), 0) FROM items
		WHERE deleted_at IS NULL AND purchased_at IS NOT NULL AND purchased_at >= ? GROUP BY 1 ORDER BY 1`, since.Format(timeLayout)); err != nil {
		return nil, err
	}
	in.SpendByMonth = fillMonths(in.SpendByMonth, since, months)
	if in.SpendByOwner, err = s.buckets(ctx, `SELECT COALESCE(CAST(owner_id AS TEXT), ''), COUNT(*), COALESCE(SUM(price_cents * quantity), 0) FROM items
		WHERE deleted_at IS NULL AND purchased_at IS NOT NULL AND purchased_at >= ? GROUP BY owner_id ORDER BY owner_id NULLS LAST`, since.Format(timeLayout)); err != nil {
		return nil, err
	}
	var repairs, sold sql.NullInt64
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT SUM(r.cost_cents) FROM repairs r JOIN items i ON i.id = r.item_id WHERE i.deleted_at IS NULL),
		(SELECT SUM(d.amount_cents) FROM disposals d WHERE d.kind = 'sold')`).Scan(&repairs, &sold); err != nil {
		return nil, err
	}
	in.RepairsCents, in.SoldCents = repairs.Int64, sold.Int64
	if in.WearsByMonth, err = s.buckets(ctx, `SELECT substr(worn_on, 1, 7), COUNT(*), 0 FROM wear_log WHERE worn_on >= ? GROUP BY 1 ORDER BY 1`, since.Format(dateLayout)); err != nil {
		return nil, err
	}
	in.WearsByMonth = fillMonths(in.WearsByMonth, since, months)
	if in.MostWorn, _, err = s.List(ctx, Filter{Sort: "most_worn", WornOnly: true, Limit: 5}); err != nil {
		return nil, err
	}
	if in.BestValue, err = s.byCostPerWear(ctx, "ASC", 5); err != nil {
		return nil, err
	}
	if in.WorstValue, err = s.byCostPerWear(ctx, "DESC", 5); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM items i WHERE i.deleted_at IS NULL AND i.status = 'active' AND NOT EXISTS (SELECT 1 FROM wear_log w WHERE w.item_id = i.id)`).Scan(&in.NeverWorn); err != nil {
		return nil, err
	}
	return &in, nil
}

func (s *Service) buckets(ctx context.Context, q string, args ...any) ([]Bucket, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bucket
	for rows.Next() {
		var b Bucket
		if err := rows.Scan(&b.Key, &b.Count, &b.Cents); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// colorBuckets splits the comma list in Go; the palette is short.
func (s *Service) colorBuckets(ctx context.Context) ([]Bucket, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT colors FROM items WHERE deleted_at IS NULL AND colors != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		for _, col := range strings.Split(c, ",") {
			counts[col]++
		}
	}
	var out []Bucket
	for _, col := range Colors {
		if n := counts[col]; n > 0 {
			out = append(out, Bucket{Key: col, Count: n})
		}
	}
	return out, rows.Err()
}

func (s *Service) byCostPerWear(ctx context.Context, dir string, limit int) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.deleted_at IS NULL AND i.price_cents IS NOT NULL
		AND (SELECT COUNT(*) FROM wear_log w WHERE w.item_id = i.id) > 0
		ORDER BY i.price_cents / (SELECT COUNT(*) FROM wear_log w WHERE w.item_id = i.id) `+dir+`, i.id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *it)
	}
	return out, rows.Err()
}

// fillMonths adds zero buckets so a chart has one bar per month.
func fillMonths(have []Bucket, since time.Time, months int) []Bucket {
	if months <= 0 || months > 60 {
		months = 12
	}
	byKey := map[string]Bucket{}
	for _, b := range have {
		byKey[b.Key] = b
	}
	out := make([]Bucket, 0, months)
	for i := 0; i < months; i++ {
		m := since.AddDate(0, i, 0)
		key := m.Format("2006-01")
		b, ok := byKey[key]
		if !ok {
			b = Bucket{Key: key}
		}
		b.Label = m.Format("Jan")
		if m.Month() == time.January || i == 0 {
			b.Label = m.Format("Jan 06")
		}
		out = append(out, b)
	}
	return out
}

func MaxCents(b []Bucket) int64 {
	var m int64
	for _, x := range b {
		if x.Cents > m {
			m = x.Cents
		}
	}
	return m
}

func MaxCount(b []Bucket) int {
	m := 0
	for _, x := range b {
		if x.Count > m {
			m = x.Count
		}
	}
	return m
}

// InsuranceRow is one line of the inventory export.
type InsuranceRow struct {
	Item      Item
	Category  string
	Owner     string
	Location  string
	PhotoPath string
}

func (s *Service) BulkEdit(ctx context.Context, ids []int64, set map[string]any) (int64, error) {
	if len(ids) == 0 || len(set) == 0 {
		return 0, nil
	}
	if len(ids) > 500 {
		ids = ids[:500]
	}
	var cols []string
	var args []any
	for _, col := range []string{"status", "location_id", "owner_id", "category_id", "condition", "seasons"} {
		v, ok := set[col]
		if !ok {
			continue
		}
		switch col {
		case "status":
			if !contains(Statuses, fmt.Sprint(v)) {
				return 0, fmt.Errorf("%w: status", ErrInvalidInput)
			}
		case "condition":
			if !contains(Conditions, fmt.Sprint(v)) {
				return 0, fmt.Errorf("%w: condition", ErrInvalidInput)
			}
		}
		cols = append(cols, col+" = ?")
		args = append(args, v)
	}
	if len(cols) == 0 {
		return 0, nil
	}
	args = append(args, ts(s.clock.Now()))
	marks := make([]string, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args = append(args, id)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE items SET `+strings.Join(cols, ", ")+`, updated_at = ? WHERE deleted_at IS NULL AND id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// AddTags appends tags to many items without removing existing ones.
func (s *Service) AddTags(ctx context.Context, ids []int64, tags []string) error {
	if len(ids) == 0 || len(tags) == 0 {
		return nil
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			it, err := scanItem(tx.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.id = ? AND i.deleted_at IS NULL`, id))
			if err != nil {
				continue
			}
			for _, t := range tags {
				if !contains(it.Tags, t) {
					it.Tags = append(it.Tags, t)
				}
			}
			if err := s.syncTagsAndIndex(ctx, tx, it); err != nil {
				return err
			}
		}
		return nil
	})
}

type SavedFilter struct {
	ID        int64
	UserID    int64
	Name      string
	Query     string
	CreatedAt time.Time
}

func (f SavedFilter) URL() string { return "/items?" + f.Query }

func (s *Service) SaveFilter(ctx context.Context, userID int64, name, query string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	query = strings.TrimPrefix(strings.TrimSpace(query), "?")
	if query == "" || len(query) > 500 {
		return fmt.Errorf("%w: query", ErrInvalidInput)
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO saved_filters (user_id, name, query, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, name) DO UPDATE SET query = excluded.query`, userID, name, query, ts(s.clock.Now()))
	return err
}

func (s *Service) SavedFilters(ctx context.Context, userID int64) ([]SavedFilter, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, name, query, created_at FROM saved_filters WHERE user_id = ? ORDER BY sort, name COLLATE NOCASE`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SavedFilter
	for rows.Next() {
		var f SavedFilter
		var created string
		if err := rows.Scan(&f.ID, &f.UserID, &f.Name, &f.Query, &created); err != nil {
			return nil, err
		}
		if f.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Service) DeleteFilter(ctx context.Context, userID, id int64) error {
	return s.deleteRow(ctx, `DELETE FROM saved_filters WHERE id = ? AND user_id = ?`, id, userID)
}

// InsuranceInventory lists every active item with resolved labels and its
// cover photo path, most valuable first.
func (s *Service) InsuranceInventory(ctx context.Context, cat, owner, loc func(int64) string) ([]InsuranceRow, int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+`, COALESCE((SELECT p.path FROM item_photos p WHERE p.item_id = i.id ORDER BY p.is_cover DESC, p.sort, p.id LIMIT 1), '')
		FROM items i WHERE i.deleted_at IS NULL AND i.status IN ('active','laundry','storage','lent') ORDER BY i.price_cents DESC NULLS LAST, i.name COLLATE NOCASE`)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []InsuranceRow
	var total int64
	for rows.Next() {
		var r InsuranceRow
		it, err := scanItemWith(rows, &r.PhotoPath)
		if err != nil {
			return nil, 0, err
		}
		r.Item = *it
		r.Category = cat(it.CategoryID)
		if it.OwnerID != nil {
			r.Owner = owner(*it.OwnerID)
		}
		if it.LocationID != nil {
			r.Location = loc(*it.LocationID)
		}
		if it.PriceCents != nil {
			total += *it.PriceCents * int64(it.Quantity)
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}
