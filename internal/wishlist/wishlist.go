package wishlist

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
)

const timeLayout = time.RFC3339Nano

type Wish struct {
	ID             int64
	UserID         int64
	Name           string
	URL            string
	PriceCents     *int64
	Priority       int
	Notes          string
	ReplacesItemID *int64
	BoughtItemID   *int64
	CreatedAt      time.Time
	BoughtAt       *time.Time
}

type Service struct {
	db    *sql.DB
	clock clock.Clock
}

func NewService(db *sql.DB, clk clock.Clock) *Service { return &Service{db: db, clock: clk} }

func validate(w *Wish) error {
	w.Name = strings.TrimSpace(w.Name)
	if w.Name == "" || len(w.Name) > 120 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	w.URL = strings.TrimSpace(w.URL)
	if w.URL != "" {
		u, err := url.Parse(w.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%w: url", ErrInvalidInput)
		}
	}
	if w.Priority < 1 || w.Priority > 3 {
		return fmt.Errorf("%w: priority", ErrInvalidInput)
	}
	if w.PriceCents != nil && *w.PriceCents < 0 {
		return fmt.Errorf("%w: price", ErrInvalidInput)
	}
	return nil
}

func (s *Service) Create(ctx context.Context, w *Wish) error {
	if err := validate(w); err != nil {
		return err
	}
	w.CreatedAt = s.clock.Now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO wishlist (user_id, name, url, price_cents, priority, notes, replaces_item_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		w.UserID, w.Name, w.URL, w.PriceCents, w.Priority, strings.TrimSpace(w.Notes), w.ReplacesItemID, w.CreatedAt.UTC().Format(timeLayout))
	if err != nil {
		return err
	}
	w.ID, err = res.LastInsertId()
	return err
}

func (s *Service) Update(ctx context.Context, w *Wish) error {
	if err := validate(w); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE wishlist SET name=?, url=?, price_cents=?, priority=?, notes=?, replaces_item_id=? WHERE id = ? AND bought_at IS NULL`,
		w.Name, w.URL, w.PriceCents, w.Priority, strings.TrimSpace(w.Notes), w.ReplacesItemID, w.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

const cols = `id, user_id, name, url, price_cents, priority, notes, replaces_item_id, bought_item_id, created_at, bought_at`

type scanner interface{ Scan(...any) error }

func scan(r scanner) (*Wish, error) {
	var w Wish
	var price, replaces, bought sql.NullInt64
	var created string
	var boughtAt sql.NullString
	if err := r.Scan(&w.ID, &w.UserID, &w.Name, &w.URL, &price, &w.Priority, &w.Notes, &replaces, &bought, &created, &boughtAt); err != nil {
		return nil, err
	}
	if price.Valid {
		w.PriceCents = &price.Int64
	}
	if replaces.Valid {
		w.ReplacesItemID = &replaces.Int64
	}
	if bought.Valid {
		w.BoughtItemID = &bought.Int64
	}
	var err error
	if w.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	if boughtAt.Valid {
		t, err := time.Parse(timeLayout, boughtAt.String)
		if err != nil {
			return nil, err
		}
		w.BoughtAt = &t
	}
	return &w, nil
}

func (s *Service) Get(ctx context.Context, id int64) (*Wish, error) {
	w, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM wishlist WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return w, err
}

// List returns open wishes (bought=false) or bought ones, highest
// priority first.
func (s *Service) List(ctx context.Context, bought bool) ([]Wish, error) {
	cond := "bought_at IS NULL"
	order := "priority, created_at"
	if bought {
		cond = "bought_at IS NOT NULL"
		order = "bought_at DESC"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM wishlist WHERE `+cond+` ORDER BY `+order+`, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Wish
	for rows.Next() {
		w, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	return out, rows.Err()
}

// MarkBought closes the wish, optionally linking the item it became.
func (s *Service) MarkBought(ctx context.Context, id int64, itemID *int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE wishlist SET bought_at = ?, bought_item_id = ? WHERE id = ? AND bought_at IS NULL`, s.clock.Now().UTC().Format(timeLayout), itemID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM wishlist WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Total(ctx context.Context) (int64, error) {
	var total sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT SUM(price_cents) FROM wishlist WHERE bought_at IS NULL`).Scan(&total)
	return total.Int64, err
}
