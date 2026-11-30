// Package jobs runs the periodic housekeeping: expired sessions, expired
// trash, reminder sync and push, nightly backup.
package jobs

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/susaluj/wardrobe/internal/activity"
	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/backup"
	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/reminders"
)

type Runner struct {
	DB        *sql.DB
	Clock     clock.Clock
	Log       *slog.Logger
	Auth      *auth.Service
	Items     *items.Service
	Images    images.Store
	Reminders *reminders.Service
	Activity  *activity.Service
	Location  func() *time.Location
	BackupDir string
	KeepBaks  int

	lastBackupDay string
}

// Today is the household's calendar date.
func (r *Runner) Today() time.Time {
	loc := time.UTC
	if r.Location != nil {
		loc = r.Location()
	}
	now := r.Clock.Now().In(loc)
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
}

// RunOnce executes every job; errors are logged and never stop the others.
func (r *Runner) RunOnce(ctx context.Context) {
	today := r.Today()
	if n, err := r.Auth.PurgeExpiredSessions(ctx); err != nil {
		r.Log.ErrorContext(ctx, "purge sessions", "err", err)
	} else if n > 0 {
		r.Log.InfoContext(ctx, "purged sessions", "n", n)
	}
	if paths, err := r.Items.PurgeExpired(ctx); err != nil {
		r.Log.ErrorContext(ctx, "purge trash", "err", err)
	} else if len(paths) > 0 {
		r.Images.Remove(paths...)
		r.Log.InfoContext(ctx, "purged trash files", "n", len(paths))
	}
	if r.Activity != nil {
		if n, err := r.Activity.Prune(ctx, 180*24*time.Hour); err != nil {
			r.Log.ErrorContext(ctx, "prune activity", "err", err)
		} else if n > 0 {
			r.Log.InfoContext(ctx, "pruned activity", "n", n)
		}
	}
	if err := r.Reminders.Sync(ctx, today); err != nil {
		r.Log.ErrorContext(ctx, "sync reminders", "err", err)
	}
	if n, err := r.Reminders.Push(ctx, today); err != nil {
		r.Log.WarnContext(ctx, "push reminders", "sent", n, "err", err)
	} else if n > 0 {
		r.Log.InfoContext(ctx, "pushed reminders", "n", n)
	}
	if day := today.Format("2006-01-02"); r.BackupDir != "" && day != r.lastBackupDay {
		if name, err := backup.Rotate(ctx, r.DB, r.Images.Root, r.BackupDir, r.Clock.Now(), r.KeepBaks); err != nil {
			r.Log.ErrorContext(ctx, "backup", "err", err)
		} else {
			r.lastBackupDay = day
			r.Log.InfoContext(ctx, "backup written", "file", name)
		}
	}
}

// Run calls RunOnce immediately and then every interval until ctx ends.
func (r *Runner) Run(ctx context.Context, interval time.Duration) {
	r.RunOnce(ctx)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.RunOnce(ctx)
		}
	}
}
