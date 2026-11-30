package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
	"github.com/susaluj/wardrobe/internal/items"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func ptr[T any](v T) *T { return &v }

func openData(t *testing.T) (string, *sql.DB, *items.Service) {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.OpenAndMigrate(context.Background(), filepath.Join(dir, "wardrobe.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	conn.Exec(`INSERT INTO users (email, name, role, password_hash, created_at, updated_at) VALUES ('a@x.io', 'Ana', 'member', 'x', ?, ?)`, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z")
	return dir, conn, items.NewService(conn, clock.NewFake(t0))
}

func TestWriteAndRestore(t *testing.T) {
	dir, conn, svc := openData(t)
	ctx := context.Background()
	it := &items.Item{Name: "Tee", CategoryID: 11, Condition: "good", Quantity: 1, Status: "active", CreatedBy: 1}
	if err := svc.Create(ctx, it); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(dir, "uploads", "items", "1")
	_ = os.MkdirAll(up, 0o750)
	_ = os.WriteFile(filepath.Join(up, "a.jpg"), []byte("jpeg"), 0o640)

	var buf bytes.Buffer
	if err := Write(ctx, conn, filepath.Join(dir, "uploads"), &buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["wardrobe.db"] || !names["uploads/items/1/a.jpg"] {
		t.Errorf("entries = %v", names)
	}

	zipPath := filepath.Join(t.TempDir(), "b.zip")
	_ = os.WriteFile(zipPath, buf.Bytes(), 0o640)
	target := t.TempDir()
	_ = os.WriteFile(filepath.Join(target, "wardrobe.db"), []byte("old"), 0o640)
	_ = os.MkdirAll(filepath.Join(target, "uploads", "stale"), 0o750)
	if err := Restore(zipPath, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "uploads", "stale")); !errors.Is(err, os.ErrNotExist) {
		t.Error("stale uploads kept")
	}
	if b, _ := os.ReadFile(filepath.Join(target, "uploads", "items", "1", "a.jpg")); string(b) != "jpeg" {
		t.Error("upload not restored")
	}
	conn2, err := db.OpenAndMigrate(ctx, filepath.Join(target, "wardrobe.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()
	var n int
	if err := conn2.QueryRow(`SELECT COUNT(*) FROM items WHERE name = 'Tee'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("restored db items = %d %v", n, err)
	}

	empty := filepath.Join(t.TempDir(), "e.zip")
	f, _ := os.Create(empty)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("uploads/x.jpg")
	w.Write([]byte("x"))
	zw.Close()
	f.Close()
	if err := Restore(empty, t.TempDir()); err == nil {
		t.Error("zip without db accepted")
	}
	if err := Restore(filepath.Join(dir, "missing.zip"), target); err == nil {
		t.Error("missing zip")
	}
	if err := Write(ctx, conn, filepath.Join(dir, "no-uploads"), &buf); err != nil {
		t.Errorf("missing uploads dir should be fine: %v", err)
	}
}

func TestRotate(t *testing.T) {
	dir, conn, _ := openData(t)
	ctx := context.Background()
	bdir := filepath.Join(dir, "backups")
	for i := 0; i < 4; i++ {
		if _, err := Rotate(ctx, conn, filepath.Join(dir, "uploads"), bdir, t0.Add(time.Duration(i)*time.Hour), 3); err != nil {
			t.Fatal(err)
		}
	}
	list, err := List(bdir)
	if err != nil || len(list) != 3 || !strings.HasPrefix(list[0].Name(), "wardrobe-20260301-150000") {
		t.Errorf("list = %d %v", len(list), err)
	}
	if l, err := List(filepath.Join(dir, "nope")); err != nil || l != nil {
		t.Error("missing dir")
	}
	if _, err := Rotate(ctx, conn, "", bdir, t0.Add(3*time.Hour), 3); err == nil {
		t.Error("duplicate timestamp should fail with O_EXCL")
	}
	_ = conn.Close()
	if _, err := Rotate(ctx, conn, "", bdir, t0.Add(time.Hour*9), 3); err == nil {
		t.Error("closed db")
	}
}

func TestCSVRoundTrip(t *testing.T) {
	_, conn, svc := openData(t)
	ctx := context.Background()
	loc, _ := svc.CreateLocation(ctx, "Shelf", "shelf")
	src := &items.Item{Name: "Red dress, silk", CategoryID: 3, OwnerID: ptr(int64(1)), Brand: "Zara", Colors: []string{"red"}, Seasons: []string{"summer"},
		Condition: "good", Quantity: 2, PriceCents: ptr(int64(4999)), PurchasedAt: ptr(time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)), Store: "Zara", LocationID: &loc.ID,
		Status: "active", Tags: []string{"party", "summer"}, Notes: `line "quoted"`, CreatedBy: 1}
	if err := svc.Create(ctx, src); err != nil {
		t.Fatal(err)
	}
	lk := Lookup{CategoryKey: map[int64]string{3: "category.dresses"}, CategoryByID: map[string]int64{"category.dresses": 3, "category.other": 10},
		UserEmail: map[int64]string{1: "a@x.io"}, UserByEmail: map[string]int64{"a@x.io": 1},
		LocationName: map[int64]string{loc.ID: "Shelf"}, LocationByNm: map[string]int64{"shelf": loc.ID}}
	list, _, _ := svc.List(ctx, items.Filter{})
	var buf bytes.Buffer
	if err := WriteCSV(&buf, list, lk); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "category.dresses") || !strings.Contains(buf.String(), "49.99") || !strings.Contains(buf.String(), "party|summer") {
		t.Errorf("csv:\n%s", buf.String())
	}

	res, err := ReadCSV(ctx, &buf, lk, 1, svc.Create)
	if err != nil || res.Created != 1 || len(res.Errors) != 0 {
		t.Fatalf("import = %+v %v", res, err)
	}
	list, _, _ = svc.List(ctx, items.Filter{Sort: "oldest"})
	got := list[1]
	if got.Name != src.Name || *got.PriceCents != 4999 || got.Quantity != 2 || *got.OwnerID != 1 || *got.LocationID != loc.ID || got.Notes != src.Notes || len(got.Tags) != 2 || !got.PurchasedAt.Equal(*src.PurchasedAt) || got.Colors[0] != "red" {
		t.Errorf("round trip = %+v", got)
	}
	_ = conn
}

func TestReadCSV_errors(t *testing.T) {
	_, _, svc := openData(t)
	ctx := context.Background()
	lk := Lookup{CategoryByID: map[string]int64{"category.other": 10}, UserByEmail: map[string]int64{}, LocationByNm: map[string]int64{}}
	if _, err := ReadCSV(ctx, strings.NewReader("brand,size\nx,y\n"), lk, 1, svc.Create); !errors.Is(err, ErrBadHeader) {
		t.Error("missing name header")
	}
	if _, err := ReadCSV(ctx, strings.NewReader(""), lk, 1, svc.Create); err == nil {
		t.Error("empty")
	}
	in := "name,category,owner_email,price,purchased_on,quantity,status,colors\n" +
		"OK,category.zzz,nobody@x.io,10,2026-01-01,3,laundry,BLUE|red\n" +
		"BadPrice,,,abc,,,,\n" +
		"BadDate,,,1,yesterday,,,\n" +
		",,,,,,,\n" +
		"BadColor,,,,,,,teal\n" +
		"\"unterminated\n"
	res, err := ReadCSV(ctx, strings.NewReader(in), lk, 1, svc.Create)
	if err != nil {
		t.Fatal(err)
	}
	if res.Created != 1 || len(res.Errors) != 5 {
		t.Errorf("result = %+v", res)
	}
	list, _, _ := svc.List(ctx, items.Filter{})
	if len(list) != 1 || list[0].CategoryID != 10 || list[0].OwnerID != nil || list[0].Quantity != 3 || list[0].Status != "laundry" || list[0].Colors[0] != "blue" {
		t.Errorf("imported = %+v", list[0])
	}
}
