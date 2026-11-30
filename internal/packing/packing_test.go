package packing

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
	"github.com/susaluj/wardrobe/internal/items"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func setup(t *testing.T) (*Service, *items.Service, *sql.DB, []int64, *items.Location, *items.Location) {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES ('a@x.io', 'Ana', 'member', 'x', ?, ?)`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	clk := clock.NewFake(t0)
	is := items.NewService(conn, clk)
	ctx := context.Background()
	wardrobe, _ := is.CreateLocation(ctx, "Wardrobe", "wardrobe")
	suitcase, _ := is.CreateLocation(ctx, "Suitcase", "suitcase")
	var ids []int64
	for _, n := range []string{"Tee", "Jeans", "Shoes"} {
		it := &items.Item{Name: n, CategoryID: 11, Condition: "good", Quantity: 1, Status: "active", CreatedBy: 1, LocationID: &wardrobe.ID}
		if err := is.Create(ctx, it); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, it.ID)
	}
	return NewService(conn, clk), is, conn, ids, wardrobe, suitcase
}

func TestTrips(t *testing.T) {
	s, _, _, _, _, suitcase := setup(t)
	ctx := context.Background()
	d := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)

	if err := s.Create(ctx, &Trip{Name: " ", CreatedBy: 1}); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank name")
	}
	if err := s.Create(ctx, &Trip{Name: "x", StartsOn: &d, EndsOn: ptr(d.AddDate(0, 0, -1)), CreatedBy: 1}); !errors.Is(err, ErrInvalidInput) {
		t.Error("ends before starts")
	}
	tr := &Trip{Name: " Lisbon ", StartsOn: &d, EndsOn: ptr(d.AddDate(0, 0, 5)), LocationID: &suitcase.ID, Notes: "x", CreatedBy: 1}
	if err := s.Create(ctx, tr); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, tr.ID)
	if err != nil || got.Name != "Lisbon" || !got.StartsOn.Equal(d) || *got.LocationID != suitcase.ID || got.Total != 0 {
		t.Fatalf("get = %+v %v", got, err)
	}
	got.Name = "Lisbon 2"
	got.EndsOn = nil
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, &Trip{ID: 999, Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Error("update missing")
	}
	got, _ = s.Get(ctx, tr.ID)
	if got.Name != "Lisbon 2" || got.EndsOn != nil {
		t.Error("update")
	}
	later := &Trip{Name: "Later", StartsOn: ptr(d.AddDate(0, 1, 0)), CreatedBy: 1}
	_ = s.Create(ctx, later)
	open, _ := s.List(ctx, false)
	if len(open) != 2 || open[0].ID != tr.ID {
		t.Errorf("list = %+v", open)
	}
	if err := s.Archive(ctx, later.ID, true); err != nil {
		t.Fatal(err)
	}
	if open, _ := s.List(ctx, false); len(open) != 1 {
		t.Error("archived still open")
	}
	if arch, _ := s.List(ctx, true); len(arch) != 1 || arch[0].ArchivedAt == nil {
		t.Error("archived list")
	}
	if err := s.Archive(ctx, later.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := s.Archive(ctx, 999, true); !errors.Is(err, ErrNotFound) {
		t.Error("archive missing")
	}
	if err := s.Delete(ctx, later.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, later.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double delete")
	}
	if _, err := s.Get(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Error("get missing")
	}
}

func TestPacking(t *testing.T) {
	s, is, _, ids, wardrobe, suitcase := setup(t)
	ctx := context.Background()
	tr := &Trip{Name: "Trip", LocationID: &suitcase.ID, CreatedBy: 1}
	_ = s.Create(ctx, tr)

	if err := s.AddItems(ctx, 999, ids); !errors.Is(err, ErrNotFound) {
		t.Error("add to missing trip")
	}
	if err := s.AddItems(ctx, tr.ID, []int64{ids[0], ids[1], 999, ids[0]}); err != nil {
		t.Fatal(err)
	}
	entries, _ := s.Entries(ctx, tr.ID)
	if len(entries) != 2 || entries[0].ItemID != ids[0] || entries[1].ItemID != ids[1] {
		t.Errorf("entries = %+v (insertion order, duplicates and unknown ids dropped)", entries)
	}
	got, _ := s.Get(ctx, tr.ID)
	if got.Total != 2 || got.Packed != 0 {
		t.Errorf("counts = %+v", got)
	}

	if err := s.SetPacked(ctx, tr.ID, ids[2], true); !errors.Is(err, ErrNotFound) {
		t.Error("pack item not on trip")
	}
	if err := s.SetPacked(ctx, 999, ids[0], true); !errors.Is(err, ErrNotFound) {
		t.Error("pack on missing trip")
	}
	if err := s.SetPacked(ctx, tr.ID, ids[0], true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPacked(ctx, tr.ID, ids[0], true); err != nil {
		t.Fatal("idempotent pack")
	}
	tee, _ := is.Get(ctx, ids[0])
	if *tee.LocationID != suitcase.ID {
		t.Error("packed item not moved to suitcase")
	}
	got, _ = s.Get(ctx, tr.ID)
	if got.Packed != 1 {
		t.Error("packed count")
	}
	if err := s.SetPacked(ctx, tr.ID, ids[0], false); err != nil {
		t.Fatal(err)
	}
	tee, _ = is.Get(ctx, ids[0])
	if *tee.LocationID != wardrobe.ID {
		t.Error("unpacking before trip should restore location")
	}

	_ = s.SetPacked(ctx, tr.ID, ids[0], true)
	if err := s.SetUnpacked(ctx, tr.ID, ids[1], true); err != nil {
		t.Fatal(err)
	}
	entries, _ = s.Entries(ctx, tr.ID)
	for _, e := range entries {
		if e.ItemID == ids[1] && e.Unpacked {
			t.Error("unpacking a never-packed item should be a no-op")
		}
	}
	if err := s.SetUnpacked(ctx, tr.ID, ids[0], true); err != nil {
		t.Fatal(err)
	}
	tee, _ = is.Get(ctx, ids[0])
	if *tee.LocationID != wardrobe.ID {
		t.Error("unpacked item not returned home")
	}
	got, _ = s.Get(ctx, tr.ID)
	if got.Unpacked != 1 {
		t.Error("unpacked count")
	}
	if err := s.SetUnpacked(ctx, tr.ID, ids[0], false); err != nil {
		t.Fatal(err)
	}
	tee, _ = is.Get(ctx, ids[0])
	if *tee.LocationID != suitcase.ID {
		t.Error("re-packing should move back to suitcase")
	}
	if err := s.SetUnpacked(ctx, tr.ID, 999, true); !errors.Is(err, ErrNotFound) {
		t.Error("unpack missing")
	}
	if err := s.SetUnpacked(ctx, 999, ids[0], true); !errors.Is(err, ErrNotFound) {
		t.Error("unpack missing trip")
	}

	if err := s.RemoveItem(ctx, tr.ID, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveItem(ctx, tr.ID, ids[1]); !errors.Is(err, ErrNotFound) {
		t.Error("double remove")
	}

	noLoc := &Trip{Name: "No suitcase", CreatedBy: 1}
	if err := s.Create(ctx, noLoc); err != nil {
		t.Fatal(err)
	}
	if err := s.AddItems(ctx, noLoc.ID, []int64{ids[2]}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPacked(ctx, noLoc.ID, ids[2], true); err != nil {
		t.Fatal(err)
	}
	shoes, err := is.Get(ctx, ids[2])
	if err != nil {
		t.Fatal(err)
	}
	if shoes.LocationID == nil || *shoes.LocationID != wardrobe.ID {
		t.Errorf("trip without location should not move items: %v", shoes.LocationID)
	}
	_ = s.SetUnpacked(ctx, noLoc.ID, ids[2], true)

	_ = is.Delete(ctx, ids[0])
	got, _ = s.Get(ctx, tr.ID)
	if got.Total != 0 {
		t.Error("deleted items should not count")
	}
}

func TestBadDataAndClosed(t *testing.T) {
	s, _, conn, ids, _, _ := setup(t)
	ctx := context.Background()
	tr := &Trip{Name: "x", CreatedBy: 1}
	_ = s.Create(ctx, tr)
	_ = s.AddItems(ctx, tr.ID, ids)
	for _, col := range []string{"starts_on", "ends_on", "created_at", "archived_at"} {
		conn.Exec(`UPDATE trips SET ` + col + ` = 'bad'`)
		if _, err := s.Get(ctx, tr.ID); err == nil {
			t.Errorf("bad %s", col)
		}
		conn.Exec(`UPDATE trips SET `+col+` = ?`, map[bool]any{true: t0.Format(timeLayout), false: nil}[col == "created_at"])
	}
	_ = conn.Close()
	for name, fn := range map[string]func() error{
		"Create":  func() error { return s.Create(ctx, &Trip{Name: "y", CreatedBy: 1}) },
		"Update":  func() error { return s.Update(ctx, tr) },
		"List":    func() error { _, err := s.List(ctx, false); return err },
		"Entries": func() error { _, err := s.Entries(ctx, tr.ID); return err },
		"Add":     func() error { return s.AddItems(ctx, tr.ID, ids) },
		"Remove":  func() error { return s.RemoveItem(ctx, tr.ID, ids[0]) },
		"Pack":    func() error { return s.SetPacked(ctx, tr.ID, ids[0], true) },
		"Unpack":  func() error { return s.SetUnpacked(ctx, tr.ID, ids[0], true) },
		"Archive": func() error { return s.Archive(ctx, tr.ID, true) },
		"Delete":  func() error { return s.Delete(ctx, tr.ID) },
	} {
		if fn() == nil {
			t.Errorf("%s on closed db", name)
		}
	}
}
