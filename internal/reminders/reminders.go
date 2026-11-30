// Package reminders stores dated reminders, derives system ones from the
// wardrobe (return deadlines, overdue loans, trips) and pushes due ones to
// each user's notification channels.
package reminders

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/notify"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
)

const (
	timeLayout = time.RFC3339Nano
	dateLayout = "2006-01-02"

	ReturnLeadDays = 3
	TripLeadDays   = 2
)

//i18n:keys reminder.kind.custom reminder.kind.return reminder.kind.loan reminder.kind.season reminder.kind.trip
var Kinds = []string{"custom", "return", "loan", "season", "trip"}

type Reminder struct {
	ID        int64
	UserID    *int64
	Kind      string
	RefID     int64
	DueOn     time.Time
	Title     string
	Link      string
	Repeat    string
	SentAt    *time.Time
	DoneAt    *time.Time
	CreatedAt time.Time
}

func (r Reminder) Overdue(today time.Time) bool { return r.DoneAt == nil && today.After(r.DueOn) }

type Channel struct {
	ID        int64
	UserID    int64
	Kind      string
	URL       string
	CreatedAt time.Time
}

type Service struct {
	db     *sql.DB
	clock  clock.Clock
	sender *notify.Sender
	// BaseURL prefixes reminder links in pushed messages.
	BaseURL string
}

func NewService(db *sql.DB, clk clock.Clock, sender *notify.Sender) *Service {
	return &Service{db: db, clock: clk, sender: sender}
}

func ts(t time.Time) string { return t.UTC().Format(timeLayout) }

func (s *Service) Create(ctx context.Context, r *Reminder) error {
	r.Title = strings.TrimSpace(r.Title)
	if r.Title == "" || len(r.Title) > 120 {
		return fmt.Errorf("%w: title", ErrInvalidInput)
	}
	if r.Kind == "" {
		r.Kind = "custom"
	}
	if r.Repeat != "" && r.Repeat != "yearly" {
		return fmt.Errorf("%w: repeat", ErrInvalidInput)
	}
	r.CreatedAt = s.clock.Now()
	if r.Kind == "custom" {
		r.RefID = r.CreatedAt.UnixNano()
	}
	res, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO reminders (user_id, kind, ref_id, due_on, title, link, repeat, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		r.UserID, r.Kind, r.RefID, r.DueOn.Format(dateLayout), r.Title, r.Link, r.Repeat, ts(r.CreatedAt))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	r.ID, err = res.LastInsertId()
	return err
}

const cols = `id, user_id, kind, ref_id, due_on, title, link, repeat, sent_at, done_at, created_at`

type scanner interface{ Scan(...any) error }

func scan(row scanner) (*Reminder, error) {
	var r Reminder
	var user sql.NullInt64
	var due, created string
	var sent, done sql.NullString
	if err := row.Scan(&r.ID, &user, &r.Kind, &r.RefID, &due, &r.Title, &r.Link, &r.Repeat, &sent, &done, &created); err != nil {
		return nil, err
	}
	if user.Valid {
		r.UserID = &user.Int64
	}
	var err error
	if r.DueOn, err = time.Parse(dateLayout, due); err != nil {
		return nil, err
	}
	if r.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
		return nil, err
	}
	for _, pair := range []struct {
		src sql.NullString
		dst **time.Time
	}{{sent, &r.SentAt}, {done, &r.DoneAt}} {
		if pair.src.Valid {
			t, err := time.Parse(timeLayout, pair.src.String)
			if err != nil {
				return nil, err
			}
			*pair.dst = &t
		}
	}
	return &r, nil
}

// Open lists undone reminders due within horizon days (and all overdue).
func (s *Service) Open(ctx context.Context, today time.Time, horizonDays int) ([]Reminder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM reminders WHERE done_at IS NULL AND due_on <= ? ORDER BY due_on, id`, today.AddDate(0, 0, horizonDays).Format(dateLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reminder
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func (s *Service) Upcoming(ctx context.Context, today time.Time) ([]Reminder, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM reminders WHERE done_at IS NULL AND due_on > ? ORDER BY due_on, id LIMIT 100`, today.Format(dateLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reminder
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// Done closes a reminder; a yearly one is re-created for next year.
func (s *Service) Done(ctx context.Context, id int64) error {
	r, err := scan(s.db.QueryRowContext(ctx, `SELECT `+cols+` FROM reminders WHERE id = ? AND done_at IS NULL`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE reminders SET done_at = ? WHERE id = ?`, ts(s.clock.Now()), id); err != nil {
		return err
	}
	if r.Repeat == "yearly" {
		next := *r
		next.ID, next.SentAt, next.DoneAt = 0, nil, nil
		next.DueOn = r.DueOn.AddDate(1, 0, 0)
		return s.Create(ctx, &next)
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM reminders WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Sync derives system reminders from the current data. Each is keyed by
// (kind, ref, due) so re-running is idempotent; a reminder whose source
// went away (loan returned, trip archived) is closed.
func (s *Service) Sync(ctx context.Context, today time.Time) error {
	now := ts(s.clock.Now())
	type row struct {
		kind  string
		ref   int64
		due   string
		title string
		link  string
	}
	var want []row

	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.name, p.return_by FROM purchases p JOIN items i ON i.id = p.item_id WHERE p.return_by IS NOT NULL AND i.deleted_at IS NULL AND p.return_by >= ?`, today.Format(dateLayout))
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name, by string
		if err := rows.Scan(&id, &name, &by); err != nil {
			rows.Close()
			return err
		}
		due, err := time.Parse(dateLayout, by)
		if err != nil {
			rows.Close()
			return err
		}
		want = append(want, row{"return", id, due.AddDate(0, 0, -ReturnLeadDays).Format(dateLayout), name, "/items/" + itoa(id)})
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx, `SELECT l.id, i.id, i.name, l.borrower, l.due_on FROM loans l JOIN items i ON i.id = l.item_id WHERE l.returned_on IS NULL AND l.due_on IS NOT NULL AND i.deleted_at IS NULL`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var lid, iid int64
		var name, who, due string
		if err := rows.Scan(&lid, &iid, &name, &who, &due); err != nil {
			rows.Close()
			return err
		}
		want = append(want, row{"loan", lid, due, name + " · " + who, "/items/" + itoa(iid)})
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx, `SELECT id, name, starts_on FROM trips WHERE archived_at IS NULL AND starts_on IS NOT NULL AND starts_on >= ?`, today.Format(dateLayout))
	if err != nil {
		return err
	}
	for rows.Next() {
		var id int64
		var name, starts string
		if err := rows.Scan(&id, &name, &starts); err != nil {
			rows.Close()
			return err
		}
		st, err := time.Parse(dateLayout, starts)
		if err != nil {
			rows.Close()
			return err
		}
		want = append(want, row{"trip", id, st.AddDate(0, 0, -TripLeadDays).Format(dateLayout), name, "/trips/" + itoa(id)})
	}
	rows.Close()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `CREATE TEMP TABLE IF NOT EXISTS want (kind TEXT, ref_id INTEGER, due_on TEXT)`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM want`); err != nil {
		return err
	}
	for _, w := range want {
		if _, err := tx.ExecContext(ctx, `INSERT INTO want VALUES (?, ?, ?)`, w.kind, w.ref, w.due); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO reminders (kind, ref_id, due_on, title, link, created_at) VALUES (?, ?, ?, ?, ?, ?)`, w.kind, w.ref, w.due, w.title, w.link, now); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE reminders SET done_at = ? WHERE done_at IS NULL AND kind IN ('return','loan','trip')
		AND NOT EXISTS (SELECT 1 FROM want w WHERE w.kind = reminders.kind AND w.ref_id = reminders.ref_id AND w.due_on = reminders.due_on)`, now); err != nil {
		return err
	}
	return tx.Commit()
}

func itoa(n int64) string { return fmt.Sprintf("%d", n) }

// Push sends every due, unsent reminder to the channels of its user (or of
// all users for household reminders) and marks it sent. Delivery failures
// are returned together but do not stop the loop.
func (s *Service) Push(ctx context.Context, today time.Time) (int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+cols+` FROM reminders WHERE done_at IS NULL AND sent_at IS NULL AND due_on <= ? ORDER BY due_on, id`, today.Format(dateLayout))
	if err != nil {
		return 0, err
	}
	var due []Reminder
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, *r)
	}
	rows.Close()
	if len(due) == 0 {
		return 0, nil
	}
	chans, err := s.Channels(ctx, nil)
	if err != nil {
		return 0, err
	}
	var errs []error
	sent := 0
	for _, r := range due {
		for _, c := range chans {
			if r.UserID != nil && c.UserID != *r.UserID {
				continue
			}
			msg := notify.Message{Title: r.Title, Body: r.DueOn.Format(dateLayout)}
			if r.Link != "" && s.BaseURL != "" {
				msg.URL = s.BaseURL + r.Link
			}
			if err := s.sender.Send(ctx, c.Kind, c.URL, msg); err != nil {
				errs = append(errs, fmt.Errorf("reminder %d via %s: %w", r.ID, c.Kind, err))
			}
		}
		if _, err := s.db.ExecContext(ctx, `UPDATE reminders SET sent_at = ? WHERE id = ?`, ts(s.clock.Now()), r.ID); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, errors.Join(errs...)
}

func (s *Service) Channels(ctx context.Context, userID *int64) ([]Channel, error) {
	q := `SELECT id, user_id, kind, url, created_at FROM notify_channels`
	var args []any
	if userID != nil {
		q += ` WHERE user_id = ?`
		args = append(args, *userID)
	}
	rows, err := s.db.QueryContext(ctx, q+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var c Channel
		var created string
		if err := rows.Scan(&c.ID, &c.UserID, &c.Kind, &c.URL, &created); err != nil {
			return nil, err
		}
		if c.CreatedAt, err = time.Parse(timeLayout, created); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) AddChannel(ctx context.Context, userID int64, kind, raw string) (*Channel, error) {
	u, err := notify.Validate(kind, raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	c := &Channel{UserID: userID, Kind: kind, URL: u, CreatedAt: s.clock.Now()}
	res, err := s.db.ExecContext(ctx, `INSERT INTO notify_channels (user_id, kind, url, created_at) VALUES (?, ?, ?, ?)`, userID, kind, u, ts(c.CreatedAt))
	if err != nil {
		return nil, err
	}
	c.ID, err = res.LastInsertId()
	return c, err
}

func (s *Service) RemoveChannel(ctx context.Context, userID, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM notify_channels WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Service) Test(ctx context.Context, userID, id int64, msg notify.Message) error {
	var kind, u string
	err := s.db.QueryRowContext(ctx, `SELECT kind, url FROM notify_channels WHERE id = ? AND user_id = ?`, id, userID).Scan(&kind, &u)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return s.sender.Send(ctx, kind, u, msg)
}
