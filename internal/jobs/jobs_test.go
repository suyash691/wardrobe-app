package jobs

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/backup"
	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/notify"
	"github.com/susaluj/wardrobe/internal/reminders"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

func TestRunOnce(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	conn, err := db.OpenAndMigrate(ctx, filepath.Join(dir, "wardrobe.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	clk := clock.NewFake(t0)
	authSvc := auth.NewService(conn, clk)
	admin, err := authSvc.Setup(ctx, auth.SetupInput{HouseholdName: "H", AdminName: "A", AdminEmail: "a@x.io", AdminPassword: "correct horse battery"})
	if err != nil {
		t.Fatal(err)
	}
	is := items.NewService(conn, clk)
	it := &items.Item{Name: "Gone", CategoryID: 11, Condition: "good", Quantity: 1, Status: "active", CreatedBy: admin.ID}
	_ = is.Create(ctx, it)
	_ = is.Delete(ctx, it.ID)
	authSvc.SessionTTL = time.Hour
	_, _, _ = authSvc.Login(ctx, "a@x.io", "correct horse battery", "", "")
	rem := reminders.NewService(conn, clk, notify.New())
	_ = rem.Create(ctx, &reminders.Reminder{Title: "Due", DueOn: t0})

	r := &Runner{DB: conn, Clock: clk, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: authSvc, Items: is,
		Images: images.Store{Root: filepath.Join(dir, "uploads")}, Reminders: rem, BackupDir: filepath.Join(dir, "backups"), KeepBaks: 2}

	r.RunOnce(ctx)
	if list, _ := backup.List(r.BackupDir); len(list) != 1 {
		t.Errorf("backups after first run = %d", len(list))
	}
	if sessions, _ := authSvc.Sessions(ctx, admin.ID); len(sessions) != 1 {
		t.Error("live session purged")
	}
	if trash, _ := is.Trash(ctx); len(trash) != 1 {
		t.Error("fresh trash purged")
	}
	open, _ := rem.Open(ctx, r.Today(), 0)
	if len(open) != 1 || open[0].SentAt == nil {
		t.Errorf("reminder not pushed: %+v", open)
	}

	clk.Advance(2 * time.Hour)
	r.RunOnce(ctx)
	if list, _ := backup.List(r.BackupDir); len(list) != 1 {
		t.Error("second backup on the same day")
	}
	if sessions, _ := authSvc.Sessions(ctx, admin.ID); len(sessions) != 0 {
		t.Error("expired session kept")
	}

	clk.Advance(items.TrashRetention)
	r.RunOnce(ctx)
	if trash, _ := is.Trash(ctx); len(trash) != 0 {
		t.Error("expired trash kept")
	}
	if list, _ := backup.List(r.BackupDir); len(list) != 2 {
		t.Error("new day should add a backup")
	}
	if r.Today().Hour() != 0 {
		t.Error("Today should be midnight")
	}

	r.Location = func() *time.Location { return time.FixedZone("x", 14*3600) }
	clk.Set(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	if r.Today().Day() != 2 {
		t.Errorf("Today in +14 zone = %v", r.Today())
	}

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { r.Run(runCtx, time.Millisecond); close(done) }()
	time.Sleep(5 * time.Millisecond)
	cancel()
	<-done

	_ = conn.Close()
	r.RunOnce(ctx)
}
