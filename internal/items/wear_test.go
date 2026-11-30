package items

import (
	"context"
	"errors"
	"testing"
	"time"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestLogWear(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	it := sample("Tee")
	it.PriceCents = ptr(int64(3000))
	if err := s.Create(ctx, it); err != nil {
		t.Fatal(err)
	}
	today := day(2026, 3, 1)

	if _, err := s.LogWear(ctx, 999, 1, today, today); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing item: %v", err)
	}
	if _, err := s.LogWear(ctx, it.ID, 1, today.AddDate(0, 0, 1), today); !errors.Is(err, ErrFutureDate) {
		t.Errorf("future: %v", err)
	}
	added, err := s.LogWear(ctx, it.ID, 1, today, today)
	if err != nil || !added {
		t.Fatalf("first wear: %v %v", added, err)
	}
	added, err = s.LogWear(ctx, it.ID, 2, today, today)
	if err != nil || added {
		t.Errorf("same-day repeat should be ignored: %v %v", added, err)
	}
	clk.Advance(24 * time.Hour)
	if _, err := s.LogWear(ctx, it.ID, 1, today.AddDate(0, 0, -10), today); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LogWear(ctx, it.ID, 1, today.AddDate(0, 0, 1), today.AddDate(0, 0, 1)); err != nil {
		t.Fatal(err)
	}

	got, _ := s.Get(ctx, it.ID)
	if got.WearCount != 3 || got.LastWorn == nil || !got.LastWorn.Equal(today.AddDate(0, 0, 1)) {
		t.Errorf("stats = %d %v", got.WearCount, got.LastWorn)
	}
	if cpw := got.CostPerWear(); cpw == nil || *cpw != 1000 {
		t.Errorf("cost per wear = %v", cpw)
	}
	if (&Item{PriceCents: ptr(int64(100))}).CostPerWear() != nil || (&Item{WearCount: 3}).CostPerWear() != nil {
		t.Error("cost per wear without price or wears should be nil")
	}

	wears, err := s.Wears(ctx, it.ID, 0)
	if err != nil || len(wears) != 3 || !wears[0].WornOn.Equal(today.AddDate(0, 0, 1)) || wears[2].UserID != 1 || !wears[1].CreatedAt.Equal(t0) {
		t.Errorf("wears = %+v %v", wears, err)
	}
	wears, _ = s.Wears(ctx, it.ID, 2)
	if len(wears) != 2 {
		t.Error("limit ignored")
	}

	if err := s.DeleteWear(ctx, it.ID+1, wears[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error("delete via wrong item")
	}
	if err := s.DeleteWear(ctx, it.ID, wears[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWear(ctx, it.ID, wears[0].ID); !errors.Is(err, ErrNotFound) {
		t.Error("double delete")
	}
	got, _ = s.Get(ctx, it.ID)
	if got.WearCount != 2 || !got.LastWorn.Equal(today) {
		t.Errorf("after delete = %d %v", got.WearCount, got.LastWorn)
	}
}

func TestList_wearSortsAndFilters(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	today := day(2026, 3, 1)
	mk := func(name string, price *int64) *Item {
		it := sample(name)
		it.PriceCents = price
		if err := s.Create(ctx, it); err != nil {
			t.Fatal(err)
		}
		return it
	}
	often := mk("Often", ptr(int64(9000)))
	once := mk("Once", ptr(int64(1000)))
	never := mk("Never", ptr(int64(500)))
	old := mk("Old", nil)
	for i := 0; i < 3; i++ {
		s.LogWear(ctx, often.ID, 1, today.AddDate(0, 0, -i), today)
	}
	s.LogWear(ctx, once.ID, 1, today.AddDate(0, 0, -2), today)
	s.LogWear(ctx, old.ID, 1, today.AddDate(0, -8, 0), today)

	cases := []struct {
		name string
		f    Filter
		want []string
	}{
		{"last worn", Filter{Sort: "last_worn"}, []string{"Often", "Once", "Old", "Never"}},
		{"most worn", Filter{Sort: "most_worn"}, []string{"Often", "Once", "Old", "Never"}},
		{"cost per wear", Filter{Sort: "cost_per_wear"}, []string{"Often", "Once", "Never", "Old"}},
		{"worn only", Filter{Sort: "name", WornOnly: true}, []string{"Often", "Old", "Once"}},
		{"unworn 6 months", Filter{Sort: "name", UnwornSince: ptr(today.AddDate(0, -6, 0))}, []string{"Never", "Old"}},
		{"unworn 1 day", Filter{Sort: "name", UnwornSince: ptr(today)}, []string{"Never", "Old", "Once"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			list, _, err := s.List(ctx, tc.f)
			if err != nil {
				t.Fatal(err)
			}
			got := names(list)
			if len(got) != len(tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v want %v", got, tc.want)
				}
			}
		})
	}
	_ = never
}

func TestSetStatus(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	a, b, c := sample("a"), sample("b"), sample("c")
	for _, it := range []*Item{a, b, c} {
		if err := s.Create(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.SetStatus(ctx, []int64{a.ID}, "gone"); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad status")
	}
	if n, err := s.SetStatus(ctx, nil, "laundry"); err != nil || n != 0 {
		t.Error("empty ids")
	}
	_ = s.Delete(ctx, c.ID)
	clk.Advance(time.Hour)
	n, err := s.SetStatus(ctx, []int64{a.ID, b.ID, c.ID, 999}, "laundry")
	if err != nil || n != 2 {
		t.Fatalf("set status = %d %v", n, err)
	}
	got, _ := s.Get(ctx, a.ID)
	if got.Status != "laundry" || !got.UpdatedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("a = %+v", got)
	}
	list, _, _ := s.List(ctx, Filter{Status: "laundry"})
	if len(list) != 2 {
		t.Error("laundry filter")
	}
	big := make([]int64, 600)
	for i := range big {
		big[i] = a.ID
	}
	if _, err := s.SetStatus(ctx, big, "active"); err != nil {
		t.Error(err)
	}
}

func TestSummary(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	empty, err := s.Summary(ctx, t0, t0)
	if err != nil || empty.Items != 0 || empty.InLaundry != 0 {
		t.Fatalf("empty summary: %+v %v", empty, err)
	}
	seed(t, s)
	today := day(2026, 3, 1)
	list, _, _ := s.List(ctx, Filter{Sort: "oldest"})
	s.LogWear(ctx, list[0].ID, 1, today.AddDate(0, 0, -1), today)
	s.LogWear(ctx, list[0].ID, 1, today.AddDate(0, 0, -3), today)
	s.LogWear(ctx, list[1].ID, 1, today.AddDate(0, -7, 0), today)
	s.LogWear(ctx, list[2].ID, 2, today.AddDate(0, 0, -9), today)

	sum, err := s.Summary(ctx, today.AddDate(0, -6, 0), today)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Items != 5 || sum.ValueCents != 11000 || sum.InLaundry != 1 || sum.WornLast7Days != 1 {
		t.Errorf("totals = %+v", sum)
	}
	if sum.Unworn != 1 {
		t.Errorf("unworn = %d, want 1 (only the never-worn active umbrella)", sum.Unworn)
	}
	if len(sum.ByOwner) != 3 || sum.ByOwner[0].ID == nil || *sum.ByOwner[0].ID != 1 || sum.ByOwner[0].Count != 2 || sum.ByOwner[2].ID != nil {
		t.Errorf("by owner = %+v", sum.ByOwner)
	}
	if len(sum.ByStatus) != 3 || sum.ByStatus[0].Key != "active" || sum.ByStatus[0].Count != 3 {
		t.Errorf("by status = %+v", sum.ByStatus)
	}
	if len(sum.ByTopCategory) == 0 || sum.ByTopCategory[0].Key == "" {
		t.Errorf("by category = %+v", sum.ByTopCategory)
	}
	for _, c := range sum.ByTopCategory {
		if c.Key == "category.tops.tshirt" {
			t.Error("leaf category not rolled up to parent")
		}
	}
	if len(sum.RecentlyWorn) != 3 || sum.RecentlyWorn[0].ID != list[0].ID {
		t.Errorf("recently worn = %v", names(sum.RecentlyWorn))
	}
	if len(sum.UnwornCandidate) != 1 || sum.UnwornCandidate[0].Name != "Shared umbrella" {
		t.Errorf("unworn candidates = %v", names(sum.UnwornCandidate))
	}

	_ = conn.Close()
	if _, err := s.Summary(ctx, today, today); err == nil {
		t.Error("closed db")
	}
	if _, err := s.Wears(ctx, 1, 0); err == nil {
		t.Error("wears closed")
	}
	if _, err := s.LogWear(ctx, 1, 1, today, today); err == nil {
		t.Error("log closed")
	}
}

func TestWears_badTimestamp(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	it := sample("x")
	_ = s.Create(ctx, it)
	today := day(2026, 3, 1)
	s.LogWear(ctx, it.ID, 1, today, today)
	conn.Exec(`UPDATE wear_log SET worn_on = 'bad'`)
	if _, err := s.Wears(ctx, it.ID, 0); err == nil {
		t.Error("bad worn_on in wears")
	}
	if _, err := s.Get(ctx, it.ID); err == nil {
		t.Error("bad worn_on in item")
	}
	conn.Exec(`UPDATE wear_log SET worn_on = '2026-03-01', created_at = 'bad'`)
	if _, err := s.Wears(ctx, it.ID, 0); err == nil {
		t.Error("bad created_at")
	}
}
