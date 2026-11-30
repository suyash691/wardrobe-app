package activity

import (
	"context"
	"database/sql"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

var Actions = []string{"create", "update", "delete", "restore", "wear", "status", "lend", "return", "dispose", "photo", "import"}

var Entities = []string{"item", "outfit", "trip", "location", "wish", "user", "household"}

type Entry struct {
	ID        int64
	UserID    *int64
	Action    string
	Entity    string
	EntityID  int64
	Label     string
	CreatedAt time.Time
}

func (e Entry) Link() string {
	switch e.Entity {
	case "item":
		return "/items/" + itoa(e.EntityID)
	case "outfit":
		return "/outfits/" + itoa(e.EntityID)
	case "trip":
		return "/trips/" + itoa(e.EntityID)
	case "location":
		return "/locations"
	case "wish":
		return "/wishlist"
	case "user":
		return "/admin/users"
	}
	return ""
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

type Service struct {
	db    *sql.DB
	clock clock.Clock
}

func NewService(db *sql.DB, clk clock.Clock) *Service { return &Service{db: db, clock: clk} }

func (s *Service) Record(ctx context.Context, userID int64, action, entity string, entityID int64, label string) error {
	if len(label) > 120 {
		label = label[:120]
	}
	var uid any
	if userID > 0 {
		uid = userID
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO activity (user_id, action, entity, entity_id, label, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		uid, action, entity, entityID, label, s.clock.Now().UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Service) Recent(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, user_id, action, entity, entity_id, label, created_at FROM activity ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var uid sql.NullInt64
		var created string
		if err := rows.Scan(&e.ID, &uid, &e.Action, &e.Entity, &e.EntityID, &e.Label, &created); err != nil {
			return nil, err
		}
		if uid.Valid {
			e.UserID = &uid.Int64
		}
		if e.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) Prune(ctx context.Context, keep time.Duration) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM activity WHERE created_at < ?`, s.clock.Now().Add(-keep).UTC().Format(time.RFC3339Nano))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
