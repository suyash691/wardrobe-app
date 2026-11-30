package items

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestInsights(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	today := day(2026, 3, 15)
	seed(t, s)
	list, _, _ := s.List(ctx, Filter{Sort: "oldest"})
	tee, jeans := list[0], list[1]
	conn.Exec(`UPDATE items SET purchased_at = ? WHERE id = ?`, ts(day(2026, 1, 10)), tee.ID)
	conn.Exec(`UPDATE items SET purchased_at = ? WHERE id = ?`, ts(day(2025, 12, 1)), jeans.ID)
	for i := 0; i < 5; i++ {
		s.LogWear(ctx, tee.ID, 1, today.AddDate(0, 0, -i), today)
	}
	s.LogWear(ctx, jeans.ID, 1, today.AddDate(0, -1, 0), today)
	_ = s.AddRepair(ctx, &Repair{ItemID: tee.ID, DoneOn: today, Description: "x", CostCents: ptr(int64(500)), CreatedBy: 1})
	_ = s.Dispose(ctx, &Disposal{ItemID: list[4].ID, Kind: "sold", DoneOn: today, AmountCents: ptr(int64(300)), CreatedBy: 1})

	in, err := s.Insights(ctx, today, 3)
	if err != nil {
		t.Fatal(err)
	}
	if in.Items != 5 || in.ValueCents != 11000 || in.RepairsCents != 500 || in.SoldCents != 300 || in.NeverWorn != 2 {
		t.Errorf("totals = %+v", in)
	}
	if len(in.ByOwnerValue) != 3 || in.ByOwnerValue[0].Cents != 10500 {
		t.Errorf("by owner = %+v", in.ByOwnerValue)
	}
	if len(in.ByColor) != 4 || in.ByColor[0].Key != "black" || in.ByColor[0].Count != 2 {
		t.Errorf("by color = %+v", in.ByColor)
	}
	if len(in.ByBrand) != 3 || in.ByBrand[0].Count != 1 {
		t.Errorf("by brand = %+v", in.ByBrand)
	}
	if len(in.SpendByMonth) != 3 || in.SpendByMonth[0].Key != "2026-01" || in.SpendByMonth[0].Cents != 1500 || in.SpendByMonth[2].Cents != 0 || in.SpendByMonth[0].Label != "Jan 26" || in.SpendByMonth[1].Label != "Feb" {
		t.Errorf("spend by month = %+v", in.SpendByMonth)
	}
	if len(in.WearsByMonth) != 3 || in.WearsByMonth[1].Count != 1 || in.WearsByMonth[2].Count != 5 {
		t.Errorf("wears by month = %+v", in.WearsByMonth)
	}
	if len(in.MostWorn) != 2 || in.MostWorn[0].ID != tee.ID {
		t.Errorf("most worn = %v", names(in.MostWorn))
	}
	if len(in.BestValue) != 2 || in.BestValue[0].ID != tee.ID || in.WorstValue[0].ID != jeans.ID {
		t.Errorf("value = %v / %v", names(in.BestValue), names(in.WorstValue))
	}
	if MaxCents(in.SpendByMonth) != 1500 || MaxCount(in.WearsByMonth) != 5 || MaxCents(nil) != 0 || MaxCount(nil) != 0 {
		t.Error("max helpers")
	}
	if _, err := s.Insights(ctx, today, 0); err != nil {
		t.Error("default months")
	}

	rows, total, err := s.InsuranceInventory(ctx, func(int64) string { return "C" }, func(int64) string { return "O" }, func(int64) string { return "L" })
	if err != nil || len(rows) != 4 || total != 10500 || rows[0].Item.ID != jeans.ID || rows[0].Category != "C" || rows[0].Owner != "O" {
		t.Errorf("insurance = %d %d %v", len(rows), total, err)
	}

	_ = conn.Close()
	if _, err := s.Insights(ctx, today, 3); err == nil {
		t.Error("closed insights")
	}
	if _, _, err := s.InsuranceInventory(ctx, nil, nil, nil); err == nil {
		t.Error("closed insurance")
	}
}

func TestBulkEditAndTags(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	a, b := sample("a"), sample("b")
	_ = s.Create(ctx, a)
	_ = s.Create(ctx, b)
	loc, _ := s.CreateLocation(ctx, "Box", "box")

	if n, err := s.BulkEdit(ctx, nil, map[string]any{"status": "laundry"}); err != nil || n != 0 {
		t.Error("empty ids")
	}
	if n, err := s.BulkEdit(ctx, []int64{a.ID}, map[string]any{"brand": "x"}); err != nil || n != 0 {
		t.Error("unknown column ignored")
	}
	if _, err := s.BulkEdit(ctx, []int64{a.ID}, map[string]any{"status": "gone"}); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad status")
	}
	if _, err := s.BulkEdit(ctx, []int64{a.ID}, map[string]any{"condition": "meh"}); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad condition")
	}
	n, err := s.BulkEdit(ctx, []int64{a.ID, b.ID, 999}, map[string]any{"status": "storage", "location_id": loc.ID, "owner_id": nil, "condition": "worn", "seasons": "winter", "category_id": int64(17)})
	if err != nil || n != 2 {
		t.Fatalf("bulk = %d %v", n, err)
	}
	got, _ := s.Get(ctx, a.ID)
	if got.Status != "storage" || *got.LocationID != loc.ID || got.OwnerID != nil || got.Condition != "worn" || got.Seasons[0] != "winter" || got.CategoryID != 17 {
		t.Errorf("after bulk = %+v", got)
	}

	if err := s.AddTags(ctx, []int64{a.ID, b.ID, 999}, []string{"basic", "sale"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, a.ID)
	if len(got.Tags) != 2 || got.Tags[1] != "sale" {
		t.Errorf("tags = %v", got.Tags)
	}
	if err := s.AddTags(ctx, nil, nil); err != nil {
		t.Error("noop")
	}
	list, _, _ := s.List(ctx, Filter{Query: "sale"})
	if len(list) != 2 {
		t.Error("tags not indexed")
	}
}

func TestSavedFilters(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	if err := s.SaveFilter(ctx, 1, " ", "q=x"); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank name")
	}
	if err := s.SaveFilter(ctx, 1, "x", "?"); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank query")
	}
	if err := s.SaveFilter(ctx, 1, " Summer ", "?season=summer&owner=1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveFilter(ctx, 1, "Summer", "season=summer"); err != nil {
		t.Fatal("upsert")
	}
	if err := s.SaveFilter(ctx, 2, "Summer", "season=winter"); err != nil {
		t.Fatal("other user same name")
	}
	list, err := s.SavedFilters(ctx, 1)
	if err != nil || len(list) != 1 || list[0].Query != "season=summer" || !list[0].CreatedAt.Equal(t0) {
		t.Errorf("filters = %+v %v", list, err)
	}
	if err := s.DeleteFilter(ctx, 2, list[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error("delete other user's")
	}
	if err := s.DeleteFilter(ctx, 1, list[0].ID); err != nil {
		t.Fatal(err)
	}
	conn.Exec(`UPDATE saved_filters SET created_at = 'bad'`)
	if _, err := s.SavedFilters(ctx, 2); err == nil {
		t.Error("bad created_at")
	}
	_ = conn.Close()
	if _, err := s.SavedFilters(ctx, 1); err == nil {
		t.Error("closed")
	}
	if _, err := s.BulkEdit(ctx, []int64{1}, map[string]any{"status": "active"}); err == nil {
		t.Error("closed bulk")
	}
	if err := s.AddTags(ctx, []int64{1}, []string{"x"}); err == nil {
		t.Error("closed tags")
	}
	_ = time.Now
}
