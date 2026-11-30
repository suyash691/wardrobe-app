package reminders

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/notify"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func setup(t *testing.T) (*Service, *items.Service, *sql.DB, *clock.Fake, *int32) {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	for _, u := range []string{"a", "b"} {
		conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES (?, ?, 'member', 'x', ?, ?)`, u+"@x.io", u, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	}
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if r.URL.Path == "/fail" {
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(srv.Close)
	clk := clock.NewFake(t0)
	s := NewService(conn, clk, notify.New())
	s.BaseURL = "https://w.example"
	if _, err := s.AddChannel(context.Background(), 1, "ntfy", srv.URL+"/a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddChannel(context.Background(), 2, "ntfy", srv.URL+"/fail"); err != nil {
		t.Fatal(err)
	}
	return s, items.NewService(conn, clk), conn, clk, &hits
}

func TestCustomReminders(t *testing.T) {
	s, _, _, clk, _ := setup(t)
	ctx := context.Background()
	today := day(2026, 3, 1)
	if err := s.Create(ctx, &Reminder{Title: " ", DueOn: today}); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank title")
	}
	if err := s.Create(ctx, &Reminder{Title: "x", DueOn: today, Repeat: "weekly"}); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad repeat")
	}
	swap := &Reminder{UserID: ptr(int64(1)), Title: "Spring swap", DueOn: day(2026, 4, 1), Repeat: "yearly"}
	if err := s.Create(ctx, swap); err != nil || swap.ID == 0 || swap.Kind != "custom" {
		t.Fatalf("%+v %v", swap, err)
	}
	clk.Advance(time.Millisecond)
	late := &Reminder{Title: "Overdue thing", DueOn: day(2026, 2, 1)}
	_ = s.Create(ctx, late)

	open, err := s.Open(ctx, today, 7)
	if err != nil || len(open) != 1 || open[0].ID != late.ID || !open[0].Overdue(today) {
		t.Errorf("open = %+v %v", open, err)
	}
	up, _ := s.Upcoming(ctx, today)
	if len(up) != 1 || up[0].ID != swap.ID || up[0].Overdue(today) {
		t.Errorf("upcoming = %+v", up)
	}

	if err := s.Done(ctx, swap.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Done(ctx, swap.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double done")
	}
	up, _ = s.Upcoming(ctx, today)
	if len(up) != 1 || !up[0].DueOn.Equal(day(2027, 4, 1)) || up[0].Repeat != "yearly" {
		t.Errorf("yearly not re-created: %+v", up)
	}
	if err := s.Delete(ctx, late.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, late.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double delete")
	}
}

func TestSyncAndPush(t *testing.T) {
	s, is, conn, clk, hits := setup(t)
	ctx := context.Background()
	today := day(2026, 3, 1)
	coat := &items.Item{Name: "Coat", CategoryID: 23, Condition: "good", Quantity: 1, Status: "active", CreatedBy: 1}
	tee := &items.Item{Name: "Tee", CategoryID: 11, Condition: "good", Quantity: 1, Status: "active", CreatedBy: 1}
	_ = is.Create(ctx, coat)
	_ = is.Create(ctx, tee)
	_ = is.SetPurchase(ctx, items.Purchase{ItemID: coat.ID, ReturnBy: ptr(today.AddDate(0, 0, 3))})
	_ = is.Lend(ctx, &items.Loan{ItemID: tee.ID, Borrower: "Cy", LentOn: today, DueOn: ptr(today.AddDate(0, 0, 10)), CreatedBy: 1})
	conn.Exec(`INSERT INTO trips (name, starts_on, created_by, created_at) VALUES ('Lisbon', ?, 1, ?)`, today.AddDate(0, 0, 2).Format(dateLayout), t0.Format(timeLayout))

	if err := s.Sync(ctx, today); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(ctx, today); err != nil {
		t.Fatal("sync should be idempotent")
	}
	open, _ := s.Open(ctx, today, 0)
	if len(open) != 2 {
		t.Fatalf("due today: return (3-3) and trip (2-2): %+v", open)
	}
	up, _ := s.Upcoming(ctx, today)
	if len(up) != 1 || up[0].Kind != "loan" || up[0].Title != "Tee · Cy" || up[0].Link != "/items/"+itoa(tee.ID) {
		t.Errorf("upcoming = %+v", up)
	}

	n, err := s.Push(ctx, today)
	if n != 2 || err == nil {
		t.Errorf("push n=%d err=%v (user 2 channel fails, household reminders go to both)", n, err)
	}
	if atomic.LoadInt32(hits) != 4 {
		t.Errorf("hits = %d, want 2 reminders x 2 channels", *hits)
	}
	n, err = s.Push(ctx, today)
	if n != 0 || err != nil {
		t.Error("second push should send nothing")
	}

	_ = is.Return(ctx, tee.ID, today)
	if err := s.Sync(ctx, today); err != nil {
		t.Fatal(err)
	}
	if up, _ := s.Upcoming(ctx, today); len(up) != 0 {
		t.Errorf("loan reminder should close after return: %+v", up)
	}

	own := &Reminder{UserID: ptr(int64(1)), Title: "Mine", DueOn: today}
	_ = s.Create(ctx, own)
	clk.Advance(time.Second)
	before := atomic.LoadInt32(hits)
	if n, err := s.Push(ctx, today); n != 1 || err != nil {
		t.Errorf("own push n=%d err=%v", n, err)
	}
	if atomic.LoadInt32(hits) != before+1 {
		t.Error("user reminder should go only to that user's channel")
	}
}

func TestChannels(t *testing.T) {
	s, _, conn, _, _ := setup(t)
	ctx := context.Background()
	if _, err := s.AddChannel(ctx, 1, "sms", "https://x/y"); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad kind")
	}
	if _, err := s.AddChannel(ctx, 1, "bark", "nope"); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad url")
	}
	mine, _ := s.Channels(ctx, ptr(int64(1)))
	all, _ := s.Channels(ctx, nil)
	if len(mine) != 1 || len(all) != 2 {
		t.Errorf("channels %d %d", len(mine), len(all))
	}
	if err := s.Test(ctx, 1, mine[0].ID, notify.Message{Title: "t"}); err != nil {
		t.Errorf("test ok channel: %v", err)
	}
	if err := s.Test(ctx, 2, mine[0].ID, notify.Message{}); !errors.Is(err, ErrNotFound) {
		t.Error("test another user's channel")
	}
	if err := s.RemoveChannel(ctx, 2, mine[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error("remove another user's channel")
	}
	if err := s.RemoveChannel(ctx, 1, mine[0].ID); err != nil {
		t.Fatal(err)
	}
	conn.Exec(`UPDATE notify_channels SET created_at = 'bad'`)
	if _, err := s.Channels(ctx, nil); err == nil {
		t.Error("bad created_at")
	}
}

func TestBadDataAndClosed(t *testing.T) {
	s, _, conn, _, _ := setup(t)
	ctx := context.Background()
	today := day(2026, 3, 1)
	r := &Reminder{Title: "x", DueOn: today}
	_ = s.Create(ctx, r)
	for _, col := range []string{"due_on", "created_at", "sent_at"} {
		conn.Exec(`UPDATE reminders SET ` + col + ` = 'bad'`)
		if _, err := s.Upcoming(ctx, day(2000, 1, 1)); err == nil {
			t.Errorf("bad %s", col)
		}
		conn.Exec(`UPDATE reminders SET `+col+` = ?`, map[string]any{"due_on": "2026-03-01", "created_at": t0.Format(timeLayout), "sent_at": nil}[col])
	}
	_ = conn.Close()
	for name, fn := range map[string]func() error{
		"Create":   func() error { return s.Create(ctx, &Reminder{Title: "y", DueOn: today}) },
		"Open":     func() error { _, err := s.Open(ctx, today, 1); return err },
		"Upcoming": func() error { _, err := s.Upcoming(ctx, today); return err },
		"Done":     func() error { return s.Done(ctx, r.ID) },
		"Delete":   func() error { return s.Delete(ctx, r.ID) },
		"Sync":     func() error { return s.Sync(ctx, today) },
		"Push":     func() error { _, err := s.Push(ctx, today); return err },
		"Channels": func() error { _, err := s.Channels(ctx, nil); return err },
		"AddCh":    func() error { _, err := s.AddChannel(ctx, 1, "ntfy", "https://x/y"); return err },
		"Test":     func() error { return s.Test(ctx, 1, 1, notify.Message{}) },
	} {
		if fn() == nil {
			t.Errorf("%s on closed db", name)
		}
	}
}
