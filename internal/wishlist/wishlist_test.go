package wishlist

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func setup(t *testing.T) (*Service, *clock.Fake, *sql.DB) {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES ('a@x.io', 'Ana', 'member', 'x', ?, ?)`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	conn.Exec(`INSERT INTO items (name, category_id, condition, quantity, status, created_by, created_at, updated_at) VALUES ('Old', 11, 'good', 1, 'active', 1, ?, ?)`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	clk := clock.NewFake(t0)
	return NewService(conn, clk), clk, conn
}

func TestWishlist(t *testing.T) {
	s, clk, _ := setup(t)
	ctx := context.Background()

	bad := []*Wish{
		{UserID: 1, Name: " ", Priority: 2},
		{UserID: 1, Name: "x", URL: "ftp://x.io", Priority: 2},
		{UserID: 1, Name: "x", URL: "not a url", Priority: 2},
		{UserID: 1, Name: "x", Priority: 0},
		{UserID: 1, Name: "x", Priority: 2, PriceCents: ptr(int64(-1))},
	}
	for _, w := range bad {
		if err := s.Create(ctx, w); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v: %v", w, err)
		}
	}

	a := &Wish{UserID: 1, Name: " Linen shirt ", URL: " https://shop.example/x ", PriceCents: ptr(int64(4500)), Priority: 1, Notes: " blue ", ReplacesItemID: ptr(int64(1))}
	b := &Wish{UserID: 1, Name: "Socks", Priority: 3}
	for _, w := range []*Wish{a, b} {
		if err := s.Create(ctx, w); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(ctx, a.ID)
	if err != nil || got.Name != "Linen shirt" || got.URL != "https://shop.example/x" || got.Notes != "blue" || *got.ReplacesItemID != 1 || !got.CreatedAt.Equal(t0) {
		t.Fatalf("get = %+v %v", got, err)
	}
	if _, err := s.Get(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Error("missing")
	}
	open, _ := s.List(ctx, false)
	if len(open) != 2 || open[0].ID != a.ID {
		t.Errorf("open = %+v", open)
	}
	if total, _ := s.Total(ctx); total != 4500 {
		t.Errorf("total = %d", total)
	}

	got.Priority = 2
	got.URL = ""
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, a.ID)
	if got.Priority != 2 || got.URL != "" {
		t.Error("update")
	}

	clk.Advance(time.Hour)
	if err := s.MarkBought(ctx, a.ID, ptr(int64(1))); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkBought(ctx, a.ID, nil); !errors.Is(err, ErrNotFound) {
		t.Error("double bought")
	}
	if err := s.Update(ctx, got); !errors.Is(err, ErrNotFound) {
		t.Error("update bought wish")
	}
	bought, _ := s.List(ctx, true)
	if len(bought) != 1 || bought[0].BoughtAt == nil || !bought[0].BoughtAt.Equal(t0.Add(time.Hour)) || *bought[0].BoughtItemID != 1 {
		t.Errorf("bought = %+v", bought)
	}
	if total, _ := s.Total(ctx); total != 0 {
		t.Error("total after bought")
	}
	if err := s.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, b.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double delete")
	}
}

func TestBadDataAndClosed(t *testing.T) {
	s, _, conn := setup(t)
	ctx := context.Background()
	w := &Wish{UserID: 1, Name: "x", Priority: 2}
	_ = s.Create(ctx, w)
	conn.Exec(`UPDATE wishlist SET created_at = 'bad'`)
	if _, err := s.Get(ctx, w.ID); err == nil {
		t.Error("bad created_at")
	}
	conn.Exec(`UPDATE wishlist SET created_at = ?, bought_at = 'bad'`, t0.Format(timeLayout))
	if _, err := s.List(ctx, true); err == nil {
		t.Error("bad bought_at")
	}
	_ = conn.Close()
	for name, fn := range map[string]func() error{
		"Create": func() error { return s.Create(ctx, &Wish{UserID: 1, Name: "y", Priority: 2}) },
		"Update": func() error { return s.Update(ctx, w) },
		"Get":    func() error { _, err := s.Get(ctx, w.ID); return err },
		"List":   func() error { _, err := s.List(ctx, false); return err },
		"Bought": func() error { return s.MarkBought(ctx, w.ID, nil) },
		"Delete": func() error { return s.Delete(ctx, w.ID) },
		"Total":  func() error { _, err := s.Total(ctx); return err },
	} {
		if fn() == nil {
			t.Errorf("%s on closed db", name)
		}
	}
}
