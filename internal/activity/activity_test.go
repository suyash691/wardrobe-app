package activity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func TestRecordRecentPrune(t *testing.T) {
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES ('a@x.io', 'Ana', 'member', 'x', ?, ?)`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	clk := clock.NewFake(t0)
	s := NewService(conn, clk)
	ctx := context.Background()

	if err := s.Record(ctx, 1, "create", "item", 7, strings.Repeat("x", 200)); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if err := s.Record(ctx, 0, "import", "item", 0, "12 rows"); err != nil {
		t.Fatal(err)
	}
	list, err := s.Recent(ctx, 0)
	if err != nil || len(list) != 2 || list[0].Action != "import" || list[0].UserID != nil || list[1].UserID == nil || *list[1].UserID != 1 || len(list[1].Label) != 120 {
		t.Fatalf("recent = %+v %v", list, err)
	}
	if list[1].Link() != "/items/7" || list[0].Link() != "/items/0" || (Entry{Entity: "household"}).Link() != "" || (Entry{Entity: "wish"}).Link() != "/wishlist" || (Entry{Entity: "outfit", EntityID: 3}).Link() != "/outfits/3" {
		t.Error("links")
	}
	if list, _ := s.Recent(ctx, 1); len(list) != 1 {
		t.Error("limit")
	}
	clk.Advance(48 * time.Hour)
	n, err := s.Prune(ctx, 48*time.Hour+30*time.Minute)
	if err != nil || n != 1 {
		t.Errorf("prune = %d %v", n, err)
	}
	conn.Exec(`UPDATE activity SET created_at = 'bad'`)
	if _, err := s.Recent(ctx, 10); err == nil {
		t.Error("bad created_at")
	}
	_ = conn.Close()
	if err := s.Record(ctx, 1, "create", "item", 1, ""); err == nil {
		t.Error("closed")
	}
	if _, err := s.Recent(ctx, 1); err == nil {
		t.Error("closed recent")
	}
	if _, err := s.Prune(ctx, time.Hour); err == nil {
		t.Error("closed prune")
	}
	if itoa(1234567890123) != "1234567890123" {
		t.Error("itoa")
	}
}
