package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/susaluj/wardrobe/internal/activity"
	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/backup"
	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/config"
	"github.com/susaluj/wardrobe/internal/db"
	whttp "github.com/susaluj/wardrobe/internal/http"
	"github.com/susaluj/wardrobe/internal/i18n"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/jobs"
	"github.com/susaluj/wardrobe/internal/mail"
	"github.com/susaluj/wardrobe/internal/notify"
	"github.com/susaluj/wardrobe/internal/outfits"
	"github.com/susaluj/wardrobe/internal/packing"
	"github.com/susaluj/wardrobe/internal/reminders"
	"github.com/susaluj/wardrobe/internal/version"
	"github.com/susaluj/wardrobe/internal/weather"
	"github.com/susaluj/wardrobe/internal/wishlist"
	"github.com/susaluj/wardrobe/locales"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(args []string, getenv config.Getenv, stdout, stderr io.Writer) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		fmt.Fprintln(stderr, "configuration error:", err)
		return 2
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))

	if len(args) > 0 && args[0] == "healthcheck" {
		return healthcheck(cfg, stdout, stderr)
	}
	if len(args) > 0 && args[0] == "restore" {
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: wardrobe restore <backup.zip>")
			return 2
		}
		if err := backup.Restore(args[1], cfg.DataDir); err != nil {
			fmt.Fprintln(stderr, "restore failed:", err)
			return 1
		}
		fmt.Fprintln(stdout, "restored", args[1], "into", cfg.DataDir)
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, cfg, log); err != nil {
		log.Error("server exited", "err", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	conn, err := db.OpenAndMigrate(ctx, cfg.DBPath())
	if err != nil {
		return err
	}
	defer conn.Close()

	bundle, err := i18n.Load(locales.FS)
	if err != nil {
		return err
	}

	clk := clock.Real{}
	authSvc := auth.NewService(conn, clk)
	authSvc.SessionTTL = cfg.SessionTTL
	if err := bootstrapAdmin(ctx, cfg, authSvc, log); err != nil {
		return err
	}

	itemSvc := items.NewService(conn, clk)
	imgStore := images.Store{Root: cfg.UploadDir(), MaxBytes: cfg.MaxUploadBytes}
	remSvc := reminders.NewService(conn, clk, notify.New())
	remSvc.BaseURL = cfg.BaseURL

	deps := whttp.Deps{
		DB:            conn,
		Bundle:        bundle,
		Log:           log,
		Auth:          authSvc,
		Limiter:       auth.NewLimiter(clk, 10, 15*time.Minute),
		Clock:         clk,
		DefaultLocale: cfg.DefaultLocale,
		BaseURL:       cfg.BaseURL,
		CookieSecure:  cfg.CookieSecure,
		SessionTTL:    cfg.SessionTTL,
		Items:         itemSvc,
		Images:        imgStore,
		Outfits:       outfits.NewService(conn, clk),
		Wishlist:      wishlist.NewService(conn, clk),
		Trips:         packing.NewService(conn, clk),
		Reminders:     remSvc,
		Activity:      activity.NewService(conn, clk),
		BackupDir:     cfg.BackupDir(),
		KeepBackups:   cfg.KeepBackups,
	}
	if cfg.MailEnabled() {
		deps.Mail = mail.New(mail.Config{Host: cfg.SMTPHost, Port: cfg.SMTPPort, Username: cfg.SMTPUsername, Password: cfg.SMTPPassword, From: cfg.SMTPFrom, StartTLS: cfg.SMTPStartTLS})
	}
	if cfg.Weather {
		deps.Weather = weather.New(clk)
	}
	srv, err := whttp.New(deps)
	if err != nil {
		return err
	}

	runner := &jobs.Runner{DB: conn, Clock: clk, Log: log, Auth: authSvc, Items: itemSvc, Images: imgStore, Reminders: remSvc, Activity: activity.NewService(conn, clk),
		Location: srv.Location, BackupDir: cfg.BackupDir(), KeepBaks: cfg.KeepBackups}
	jobsCtx, stopJobs := context.WithCancel(ctx)
	defer stopJobs()
	go runner.Run(jobsCtx, cfg.JobsInterval)

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.Addr, err)
	}
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()
	log.Info("listening", "addr", ln.Addr().String(), "version", version.Version, "data_dir", cfg.DataDir)

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}

func bootstrapAdmin(ctx context.Context, cfg config.Config, svc *auth.Service, log *slog.Logger) error {
	if cfg.AdminEmail == "" {
		return nil
	}
	has, err := svc.HasUsers(ctx)
	if err != nil || has {
		return err
	}
	u, err := svc.Setup(ctx, auth.SetupInput{
		HouseholdName: cfg.AdminName, Currency: "EUR", SizeSystem: "EU",
		Locale: cfg.DefaultLocale.String(), Timezone: "UTC",
		AdminName: cfg.AdminName, AdminEmail: cfg.AdminEmail, AdminPassword: cfg.AdminPassword,
	})
	if err != nil {
		return fmt.Errorf("bootstrap admin: %w", err)
	}
	log.Info("admin created from environment", "email", u.Email)
	return nil
}

func healthcheck(cfg config.Config, stdout, stderr io.Writer) int {
	host, port, _ := net.SplitHostPort(cfg.Addr)
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(stderr, "unhealthy:", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(stdout, resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(stderr, "unhealthy: status", resp.StatusCode)
		return 1
	}
	return 0
}
