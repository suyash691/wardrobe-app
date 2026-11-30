package items

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTrash(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	a, b := sample("Keep"), sample("Gone")
	_ = s.Create(ctx, a)
	_ = s.Create(ctx, b)
	_ = s.AddPhoto(ctx, &Photo{ItemID: b.ID, Path: "p.jpg", ThumbPath: "t.jpg"})
	_ = s.SetPurchase(ctx, Purchase{ItemID: b.ID, ReceiptPath: "r.jpg", ReceiptThumb: "rt.jpg"})

	if err := s.Delete(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	trash, err := s.Trash(ctx)
	if err != nil || len(trash) != 1 || trash[0].ID != b.ID || trash[0].DeletedAt == nil {
		t.Fatalf("trash = %+v %v", trash, err)
	}

	if err := s.Restore(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(ctx, b.ID); !errors.Is(err, ErrNotFound) {
		t.Error("restore live item")
	}
	list, n, _ := s.List(ctx, Filter{Query: "gone"})
	if n != 1 || len(list) != 1 {
		t.Error("restored item not searchable again")
	}

	_ = s.Delete(ctx, b.ID)
	if _, err := s.Purge(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Error("purge live item")
	}
	clk.Advance(TrashRetention - time.Hour)
	paths, err := s.PurgeExpired(ctx)
	if err != nil || len(paths) != 0 {
		t.Errorf("purged too early: %v %v", paths, err)
	}
	clk.Advance(2 * time.Hour)
	paths, err = s.PurgeExpired(ctx)
	if err != nil || len(paths) != 4 {
		t.Errorf("purge expired = %v %v", paths, err)
	}
	if trash, _ := s.Trash(ctx); len(trash) != 0 {
		t.Error("trash not empty after purge")
	}
	if _, err := s.Purge(ctx, b.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double purge")
	}
}

func TestCare(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Silk shirt")
	_ = s.Create(ctx, it)

	c, err := s.Care(ctx, it.ID)
	if err != nil || !c.Empty() {
		t.Fatalf("empty care = %+v %v", c, err)
	}
	if err := s.SetCare(ctx, Care{ItemID: it.ID, Wash: "boil"}); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad option")
	}
	if err := s.SetCare(ctx, Care{ItemID: 999, Wash: "cold"}); !errors.Is(err, ErrNotFound) {
		t.Error("missing item")
	}
	if err := s.SetCare(ctx, Care{ItemID: it.ID, Wash: "hand", Dry: "flat", Iron: "no", DryClean: "no", Notes: " gentle "}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCare(ctx, Care{ItemID: it.ID, Wash: "cold", Bleach: "no", Dry: "flat", Iron: "low", DryClean: "no"}); err != nil {
		t.Fatal(err)
	}
	c, _ = s.Care(ctx, it.ID)
	if c.Wash != "cold" || c.Bleach != "no" || c.Notes != "" || c.Get("iron") != "low" || c.Get("zzz") != "" || c.Empty() {
		t.Errorf("care = %+v", c)
	}
}

func TestRepairs(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Coat")
	_ = s.Create(ctx, it)
	d := day(2026, 2, 1)

	bad := []*Repair{
		{ItemID: it.ID, DoneOn: d, Description: "  "},
		{ItemID: it.ID, DoneOn: d, Description: "x", CostCents: ptr(int64(-1))},
	}
	for _, r := range bad {
		if err := s.AddRepair(ctx, r); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v: %v", r, err)
		}
	}
	if err := s.AddRepair(ctx, &Repair{ItemID: 999, DoneOn: d, Description: "x"}); !errors.Is(err, ErrNotFound) {
		t.Error("missing item")
	}
	r1 := &Repair{ItemID: it.ID, DoneOn: d, Description: " New zip ", CostCents: ptr(int64(1500)), CreatedBy: 1}
	r2 := &Repair{ItemID: it.ID, DoneOn: d.AddDate(0, 1, 0), Description: "Button", CreatedBy: 1}
	for _, r := range []*Repair{r1, r2} {
		if err := s.AddRepair(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	list, err := s.Repairs(ctx, it.ID)
	if err != nil || len(list) != 2 || list[0].ID != r2.ID || list[1].Description != "New zip" || *list[1].CostCents != 1500 || list[0].CostCents != nil {
		t.Errorf("repairs = %+v %v", list, err)
	}
	if err := s.DeleteRepair(ctx, it.ID+1, r1.ID); !errors.Is(err, ErrNotFound) {
		t.Error("wrong item")
	}
	if err := s.DeleteRepair(ctx, it.ID, r1.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Repairs(ctx, it.ID); len(list) != 1 {
		t.Error("not deleted")
	}
}

func TestLoans(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Umbrella")
	_ = s.Create(ctx, it)
	d := day(2026, 3, 1)

	if err := s.Lend(ctx, &Loan{ItemID: it.ID, Borrower: " ", LentOn: d}); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank borrower")
	}
	if err := s.Lend(ctx, &Loan{ItemID: it.ID, Borrower: "Cy", LentOn: d, DueOn: ptr(d.AddDate(0, 0, -1))}); !errors.Is(err, ErrInvalidInput) {
		t.Error("due before lent")
	}
	if err := s.Lend(ctx, &Loan{ItemID: 999, Borrower: "Cy", LentOn: d}); !errors.Is(err, ErrNotFound) {
		t.Error("missing item")
	}
	if err := s.Return(ctx, it.ID, d); !errors.Is(err, ErrNotFound) {
		t.Error("return without loan")
	}

	l := &Loan{ItemID: it.ID, Borrower: " Cy ", LentOn: d, DueOn: ptr(d.AddDate(0, 0, 7)), CreatedBy: 1}
	if err := s.Lend(ctx, l); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, it.ID)
	if got.Status != "lent" {
		t.Error("status not lent")
	}
	if err := s.Lend(ctx, &Loan{ItemID: it.ID, Borrower: "Di", LentOn: d}); !errors.Is(err, ErrInUse) {
		t.Error("double lend")
	}
	open, err := s.OpenLoans(ctx)
	if err != nil || len(open) != 1 || open[0].Borrower != "Cy" || open[0].ItemName != "Umbrella" {
		t.Errorf("open = %+v %v", open, err)
	}
	if open[0].Overdue(d.AddDate(0, 0, 7)) || !open[0].Overdue(d.AddDate(0, 0, 8)) {
		t.Error("overdue")
	}

	if err := s.Return(ctx, it.ID, d.AddDate(0, 0, 3)); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, it.ID)
	if got.Status != "active" {
		t.Error("status not restored")
	}
	hist, _ := s.Loans(ctx, it.ID)
	if len(hist) != 1 || hist[0].ReturnedOn == nil || hist[0].Overdue(d.AddDate(1, 0, 0)) {
		t.Errorf("history = %+v", hist)
	}
	if open, _ := s.OpenLoans(ctx); len(open) != 0 {
		t.Error("still open")
	}
	if err := s.Lend(ctx, &Loan{ItemID: it.ID, Borrower: "Di", LentOn: d, CreatedBy: 1}); err != nil {
		t.Error("relend after return")
	}
}

func TestDisposal(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Old shoes")
	loc, _ := s.CreateLocation(ctx, "Shelf", "shelf")
	it.LocationID = &loc.ID
	_ = s.Create(ctx, it)
	d := day(2026, 3, 1)

	if err := s.Dispose(ctx, &Disposal{ItemID: it.ID, Kind: "burned", DoneOn: d}); !errors.Is(err, ErrInvalidInput) {
		t.Error("bad kind")
	}
	if err := s.Dispose(ctx, &Disposal{ItemID: it.ID, Kind: "sold", DoneOn: d, AmountCents: ptr(int64(-5))}); !errors.Is(err, ErrInvalidInput) {
		t.Error("negative amount")
	}
	if err := s.Dispose(ctx, &Disposal{ItemID: 999, Kind: "sold", DoneOn: d}); !errors.Is(err, ErrNotFound) {
		t.Error("missing")
	}
	if _, err := s.Disposal(ctx, it.ID); !errors.Is(err, ErrNotFound) {
		t.Error("no disposal yet")
	}
	if err := s.Dispose(ctx, &Disposal{ItemID: it.ID, Kind: "sold", DoneOn: d, AmountCents: ptr(int64(2000)), Recipient: " Vinted ", CreatedBy: 1}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, it.ID)
	if got.Status != "discarded" || got.LocationID != nil {
		t.Errorf("item = %+v", got)
	}
	dsp, err := s.Disposal(ctx, it.ID)
	if err != nil || dsp.Recipient != "Vinted" || *dsp.AmountCents != 2000 || !dsp.DoneOn.Equal(d) {
		t.Errorf("disposal = %+v %v", dsp, err)
	}
	if err := s.Dispose(ctx, &Disposal{ItemID: it.ID, Kind: "donated", DoneOn: d, CreatedBy: 1}); err != nil {
		t.Fatal(err)
	}
	dsp, _ = s.Disposal(ctx, it.ID)
	if dsp.Kind != "donated" || dsp.AmountCents != nil {
		t.Errorf("updated disposal = %+v", dsp)
	}
	if err := s.UndoDisposal(ctx, it.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.UndoDisposal(ctx, it.ID); !errors.Is(err, ErrNotFound) {
		t.Error("double undo")
	}
	got, _ = s.Get(ctx, it.ID)
	if got.Status != "active" {
		t.Error("undo did not restore status")
	}
}

func TestPurchase(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it := sample("Jacket")
	_ = s.Create(ctx, it)
	d := day(2026, 3, 1)

	p, err := s.Purchase(ctx, it.ID)
	if err != nil || p.ReceiptPath != "" || p.ReturnBy != nil {
		t.Fatalf("empty purchase = %+v %v", p, err)
	}
	if err := s.SetPurchase(ctx, Purchase{ItemID: 999}); !errors.Is(err, ErrNotFound) {
		t.Error("missing item")
	}
	if err := s.SetPurchase(ctx, Purchase{ItemID: it.ID, ReceiptPath: "r.jpg", ReceiptThumb: "rt.jpg", ReturnBy: ptr(d.AddDate(0, 0, 14)), Notes: " gift "}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPurchase(ctx, Purchase{ItemID: it.ID, WarrantyUntil: ptr(d.AddDate(2, 0, 0)), ReturnBy: ptr(d.AddDate(0, 0, 10))}); err != nil {
		t.Fatal(err)
	}
	p, _ = s.Purchase(ctx, it.ID)
	if p.ReceiptPath != "r.jpg" || p.Notes != "" || p.WarrantyUntil == nil || !p.ReturnBy.Equal(d.AddDate(0, 0, 10)) {
		t.Errorf("purchase = %+v", p)
	}
	due, err := s.ReturnDeadlines(ctx, d, 14)
	if err != nil || len(due) != 1 {
		t.Errorf("deadlines within 14d = %v %v", names(due), err)
	}
	if due, _ := s.ReturnDeadlines(ctx, d, 5); len(due) != 0 {
		t.Error("deadline outside window")
	}
	if due, _ := s.ReturnDeadlines(ctx, d.AddDate(0, 0, 11), 30); len(due) != 0 {
		t.Error("past deadline listed")
	}
}

func TestLifecycle_closedDB(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	it := sample("x")
	_ = s.Create(ctx, it)
	_ = conn.Close()
	d := day(2026, 3, 1)
	checks := map[string]func() error{
		"Trash":           func() error { _, err := s.Trash(ctx); return err },
		"Restore":         func() error { return s.Restore(ctx, it.ID) },
		"Purge":           func() error { _, err := s.Purge(ctx, it.ID); return err },
		"PurgeExpired":    func() error { _, err := s.PurgeExpired(ctx); return err },
		"Care":            func() error { _, err := s.Care(ctx, it.ID); return err },
		"SetCare":         func() error { return s.SetCare(ctx, Care{ItemID: it.ID}) },
		"Repairs":         func() error { _, err := s.Repairs(ctx, it.ID); return err },
		"AddRepair":       func() error { return s.AddRepair(ctx, &Repair{ItemID: it.ID, DoneOn: d, Description: "x"}) },
		"Lend":            func() error { return s.Lend(ctx, &Loan{ItemID: it.ID, Borrower: "x", LentOn: d}) },
		"Return":          func() error { return s.Return(ctx, it.ID, d) },
		"OpenLoans":       func() error { _, err := s.OpenLoans(ctx); return err },
		"Dispose":         func() error { return s.Dispose(ctx, &Disposal{ItemID: it.ID, Kind: "sold", DoneOn: d}) },
		"Disposal":        func() error { _, err := s.Disposal(ctx, it.ID); return err },
		"UndoDisposal":    func() error { return s.UndoDisposal(ctx, it.ID) },
		"Purchase":        func() error { _, err := s.Purchase(ctx, it.ID); return err },
		"SetPurchase":     func() error { return s.SetPurchase(ctx, Purchase{ItemID: it.ID}) },
		"ReturnDeadlines": func() error { _, err := s.ReturnDeadlines(ctx, d, 1); return err },
	}
	for name, fn := range checks {
		if fn() == nil {
			t.Errorf("%s succeeded on closed db", name)
		}
	}
}

func TestLifecycle_badDates(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	it := sample("x")
	_ = s.Create(ctx, it)
	d := day(2026, 3, 1)
	_ = s.AddRepair(ctx, &Repair{ItemID: it.ID, DoneOn: d, Description: "x", CreatedBy: 1})
	_ = s.Lend(ctx, &Loan{ItemID: it.ID, Borrower: "x", LentOn: d, DueOn: &d, CreatedBy: 1})
	_ = s.Return(ctx, it.ID, d)
	_ = s.Dispose(ctx, &Disposal{ItemID: it.ID, Kind: "lost", DoneOn: d, CreatedBy: 1})
	_ = s.SetPurchase(ctx, Purchase{ItemID: it.ID, ReturnBy: &d, WarrantyUntil: &d})

	for table, cols := range map[string][]string{
		"repairs":   {"done_on", "created_at"},
		"loans":     {"lent_on", "created_at", "due_on", "returned_on"},
		"disposals": {"done_on", "created_at"},
		"purchases": {"return_by", "warranty_until"},
	} {
		for _, col := range cols {
			conn.Exec(`UPDATE ` + table + ` SET ` + col + ` = 'bad'`)
			var err error
			switch table {
			case "repairs":
				_, err = s.Repairs(ctx, it.ID)
			case "loans":
				_, err = s.Loans(ctx, it.ID)
			case "disposals":
				_, err = s.Disposal(ctx, it.ID)
			case "purchases":
				_, err = s.Purchase(ctx, it.ID)
			}
			if err == nil {
				t.Errorf("%s.%s bad value accepted", table, col)
			}
			conn.Exec(`UPDATE `+table+` SET `+col+` = ?`, map[bool]string{true: ts(t0), false: "2026-03-01"}[col == "created_at"])
		}
	}
}
