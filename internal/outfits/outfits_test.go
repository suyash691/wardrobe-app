package outfits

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

func setup(t *testing.T) (*Service, *items.Service, *sql.DB, []int64) {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES ('a@x.io', 'Ana', 'member', 'x', ?, ?)`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(t0)
	is := items.NewService(conn, clk)
	var ids []int64
	for _, n := range []string{"Tee", "Jeans", "Shoes"} {
		it := &items.Item{Name: n, CategoryID: 11, Condition: "good", Quantity: 1, Status: "active", CreatedBy: 1}
		if err := is.Create(context.Background(), it); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, it.ID)
	}
	return NewService(conn, clk), is, conn, ids
}

func TestCRUD(t *testing.T) {
	s, is, _, ids := setup(t)
	ctx := context.Background()

	bad := []*Outfit{
		{Name: " ", ItemIDs: ids, CreatedBy: 1},
		{Name: "x", Occasions: []string{"party"}, ItemIDs: ids, CreatedBy: 1},
		{Name: "x", CreatedBy: 1},
		{Name: "x", ItemIDs: []int64{999}, CreatedBy: 1},
	}
	for _, o := range bad {
		if err := s.Create(ctx, o); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v: %v", o, err)
		}
	}

	o := &Outfit{Name: " Office ", OwnerID: ptr(int64(1)), Occasions: []string{"work"}, Notes: "x", ItemIDs: []int64{ids[1], ids[0], ids[0], 999}, CreatedBy: 1}
	if err := s.Create(ctx, o); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, o.ID)
	if err != nil || got.Name != "Office" || len(got.ItemIDs) != 2 || got.ItemIDs[0] != ids[1] || got.ItemIDs[1] != ids[0] || got.Occasions[0] != "work" || got.WearCount != 0 {
		t.Fatalf("get = %+v %v", got, err)
	}

	got.Name = "Office 2"
	got.ItemIDs = []int64{ids[2]}
	if err := s.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, o.ID)
	if got.Name != "Office 2" || len(got.ItemIDs) != 1 || got.ItemIDs[0] != ids[2] {
		t.Errorf("update = %+v", got)
	}
	if err := s.Update(ctx, &Outfit{ID: 999, Name: "x", ItemIDs: ids}); !errors.Is(err, ErrNotFound) {
		t.Error("update missing")
	}

	old, oldT, err := s.SetPhoto(ctx, o.ID, "p.jpg", "t.jpg")
	if err != nil || old != "" || oldT != "" {
		t.Fatal(err)
	}
	old, _, _ = s.SetPhoto(ctx, o.ID, "q.jpg", "u.jpg")
	if old != "p.jpg" {
		t.Error("old photo path")
	}
	if _, _, err := s.SetPhoto(ctx, 999, "x", "y"); !errors.Is(err, ErrNotFound) {
		t.Error("photo missing outfit")
	}

	o2 := &Outfit{Name: "Gym", Occasions: []string{"sport"}, ItemIDs: []int64{ids[0]}, CreatedBy: 1}
	_ = s.Create(ctx, o2)
	list, _ := s.List(ctx, Filter{})
	if len(list) != 2 || list[0].ID != o2.ID {
		t.Errorf("list = %+v", list)
	}
	if list, _ := s.List(ctx, Filter{Occasion: "sport"}); len(list) != 1 || list[0].ID != o2.ID {
		t.Error("occasion filter")
	}
	if list, _ := s.List(ctx, Filter{OwnerID: ptr(int64(1))}); len(list) != 1 || list[0].ID != o.ID {
		t.Error("owner filter")
	}
	if list, _ := s.List(ctx, Filter{ItemID: &ids[0]}); len(list) != 1 || list[0].ID != o2.ID {
		t.Error("item filter")
	}

	_ = is.Delete(ctx, ids[2])
	got, _ = s.Get(ctx, o.ID)
	if len(got.ItemIDs) != 1 {
		t.Error("deleted item should still be referenced until outfit is edited")
	}

	if err := s.Delete(ctx, o.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, o.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double delete")
	}
	if _, err := s.Get(ctx, o.ID); !errors.Is(err, ErrNotFound) {
		t.Error("deleted still readable")
	}
}

func TestWearAndSuggest(t *testing.T) {
	s, is, _, ids := setup(t)
	ctx := context.Background()
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	work := &Outfit{Name: "Work", Occasions: []string{"work"}, ItemIDs: []int64{ids[0], ids[1]}, CreatedBy: 1}
	gym := &Outfit{Name: "Gym", Occasions: []string{"sport", "casual"}, ItemIDs: []int64{ids[2]}, CreatedBy: 1}
	_ = s.Create(ctx, work)
	_ = s.Create(ctx, gym)

	if _, err := s.Wear(ctx, 999, 1, d); !errors.Is(err, ErrNotFound) {
		t.Error("wear missing")
	}
	is.LogWear(ctx, ids[0], 1, d, d)
	added, err := s.Wear(ctx, work.ID, 1, d)
	if err != nil || added != 1 {
		t.Fatalf("wear added %d %v (tee already logged today)", added, err)
	}
	added, _ = s.Wear(ctx, work.ID, 1, d)
	if added != 0 {
		t.Error("repeat should add nothing")
	}
	got, _ := s.Get(ctx, work.ID)
	if got.WearCount != 1 || got.LastWorn == nil || !got.LastWorn.Equal(d) {
		t.Errorf("outfit stats = %d %v", got.WearCount, got.LastWorn)
	}
	jeans, _ := is.Get(ctx, ids[1])
	if jeans.WearCount != 1 {
		t.Error("item wear not propagated")
	}

	sug, err := s.Suggest(ctx, "", 0)
	if err != nil || len(sug) != 2 || sug[0].ID != gym.ID {
		t.Errorf("suggest = %v %v", sug, err)
	}
	if sug, _ := s.Suggest(ctx, "work", 5); len(sug) != 1 || sug[0].ID != work.ID {
		t.Error("suggest by occasion")
	}
	is.SetStatus(ctx, []int64{ids[2]}, "laundry")
	if sug, _ := s.Suggest(ctx, "", 5); len(sug) != 1 || sug[0].ID != work.ID {
		t.Error("outfit with item in laundry should not be suggested")
	}
	is.SetStatus(ctx, []int64{ids[2]}, "active")
	_ = is.Delete(ctx, ids[2])
	if sug, _ := s.Suggest(ctx, "", 5); len(sug) != 1 {
		t.Error("outfit with deleted item should not be suggested")
	}
}

func TestClosedAndBadData(t *testing.T) {
	s, _, conn, ids := setup(t)
	ctx := context.Background()
	o := &Outfit{Name: "x", ItemIDs: ids, CreatedBy: 1}
	_ = s.Create(ctx, o)
	_, _ = s.Wear(ctx, o.ID, 1, t0)
	conn.Exec(`UPDATE outfit_wears SET worn_on = 'bad'`)
	if _, err := s.Get(ctx, o.ID); err == nil {
		t.Error("bad worn_on")
	}
	conn.Exec(`UPDATE outfit_wears SET worn_on = '2026-03-01'`)
	conn.Exec(`UPDATE outfits SET created_at = 'bad'`)
	if _, err := s.Get(ctx, o.ID); err == nil {
		t.Error("bad created_at")
	}
	conn.Exec(`UPDATE outfits SET created_at = ?, updated_at = 'bad'`, t0.Format(timeLayout))
	if _, err := s.List(ctx, Filter{}); err == nil {
		t.Error("bad updated_at")
	}
	_ = conn.Close()
	for name, fn := range map[string]func() error{
		"Create":  func() error { return s.Create(ctx, &Outfit{Name: "y", ItemIDs: ids, CreatedBy: 1}) },
		"Update":  func() error { return s.Update(ctx, o) },
		"Get":     func() error { _, err := s.Get(ctx, o.ID); return err },
		"List":    func() error { _, err := s.List(ctx, Filter{}); return err },
		"Delete":  func() error { return s.Delete(ctx, o.ID) },
		"Wear":    func() error { _, err := s.Wear(ctx, o.ID, 1, t0); return err },
		"Suggest": func() error { _, err := s.Suggest(ctx, "", 1); return err },
		"Photo":   func() error { _, _, err := s.SetPhoto(ctx, o.ID, "a", "b"); return err },
	} {
		if fn() == nil {
			t.Errorf("%s on closed db", name)
		}
	}
}
