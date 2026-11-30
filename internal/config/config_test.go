package config

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/language"
)

func env(m map[string]string) Getenv {
	return func(k string) string { return m[k] }
}

func TestLoad_defaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Addr != DefaultAddr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, DefaultAddr)
	}
	if cfg.DataDir != DefaultDataDir {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, DefaultDataDir)
	}
	if cfg.DefaultLocale != language.English {
		t.Errorf("DefaultLocale = %v, want en", cfg.DefaultLocale)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.ShutdownTimeout != DefaultShutdownTimeout {
		t.Errorf("ShutdownTimeout = %v", cfg.ShutdownTimeout)
	}
	if cfg.MaxUploadBytes != DefaultMaxUploadBytes {
		t.Errorf("MaxUploadBytes = %d", cfg.MaxUploadBytes)
	}
	if cfg.BaseURL != "" || cfg.CookieSecure {
		t.Errorf("BaseURL = %q secure=%v", cfg.BaseURL, cfg.CookieSecure)
	}
	if cfg.SessionTTL != DefaultSessionTTL || cfg.AdminName != DefaultAdminName || cfg.AdminEmail != "" || cfg.JobsInterval != DefaultJobsInterval || cfg.KeepBackups != DefaultKeepBackups {
		t.Errorf("session/admin defaults: %+v", cfg)
	}
	if cfg.MailEnabled() || cfg.SMTPPort != DefaultSMTPPort || !cfg.SMTPStartTLS || !cfg.Weather {
		t.Errorf("smtp/weather defaults: %+v", cfg)
	}
}

func TestLoad_nilGetenvUsesProcessEnv(t *testing.T) {
	t.Setenv(Prefix+"ADDR", "127.0.0.1:9999")
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:9999" {
		t.Errorf("Addr = %q", cfg.Addr)
	}
}

func TestLoad_overrides(t *testing.T) {
	cfg, err := Load(env(map[string]string{
		Prefix + "ADDR":             " 0.0.0.0:9090 ",
		Prefix + "DATA_DIR":         "/data",
		Prefix + "DEFAULT_LOCALE":   "de-AT",
		Prefix + "LOG_LEVEL":        "debug",
		Prefix + "SHUTDOWN_TIMEOUT": "3s",
		Prefix + "MAX_UPLOAD_BYTES": "1024",
		Prefix + "BASE_URL":         "https://wardrobe.home/",
		Prefix + "SESSION_TTL":      "48h",
		Prefix + "ADMIN_EMAIL":      "a@b.io",
		Prefix + "ADMIN_PASSWORD":   "  spaces kept  ",
		Prefix + "ADMIN_NAME":       "Root",
		Prefix + "JOBS_INTERVAL":    "1m",
		Prefix + "KEEP_BACKUPS":     "3",
		Prefix + "SMTP_HOST":        "smtp.example.com",
		Prefix + "SMTP_PORT":        "465",
		Prefix + "SMTP_USERNAME":    "user",
		Prefix + "SMTP_PASSWORD":    " p w ",
		Prefix + "SMTP_FROM":        "wardrobe@example.com",
		Prefix + "SMTP_STARTTLS":    "off",
		Prefix + "WEATHER":          "no",
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !cfg.MailEnabled() || cfg.SMTPHost != "smtp.example.com" || cfg.SMTPPort != 465 || cfg.SMTPUsername != "user" || cfg.SMTPPassword != " p w " || cfg.SMTPFrom != "wardrobe@example.com" || cfg.SMTPStartTLS || cfg.Weather {
		t.Errorf("smtp/weather: %+v", cfg)
	}
	if cfg.Addr != "0.0.0.0:9090" {
		t.Errorf("Addr not trimmed: %q", cfg.Addr)
	}
	if cfg.DefaultLocale != language.MustParse("de-AT") {
		t.Errorf("DefaultLocale = %v", cfg.DefaultLocale)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %v", cfg.LogLevel)
	}
	if cfg.ShutdownTimeout != 3*time.Second {
		t.Errorf("ShutdownTimeout = %v", cfg.ShutdownTimeout)
	}
	if cfg.MaxUploadBytes != 1024 {
		t.Errorf("MaxUploadBytes = %d", cfg.MaxUploadBytes)
	}
	if cfg.BaseURL != "https://wardrobe.home" || !cfg.CookieSecure {
		t.Errorf("BaseURL = %q secure=%v", cfg.BaseURL, cfg.CookieSecure)
	}
	if cfg.SessionTTL != 48*time.Hour || cfg.AdminEmail != "a@b.io" || cfg.AdminPassword != "  spaces kept  " || cfg.AdminName != "Root" || cfg.JobsInterval != time.Minute || cfg.KeepBackups != 3 {
		t.Errorf("session/admin: %+v", cfg)
	}
	if got := cfg.DBPath(); got != filepath.Join("/data", "wardrobe.db") {
		t.Errorf("DBPath = %q", got)
	}
	if got := cfg.UploadDir(); got != filepath.Join("/data", "uploads") {
		t.Errorf("UploadDir = %q", got)
	}
	if got := cfg.BackupDir(); got != filepath.Join("/data", "backups") {
		t.Errorf("BackupDir = %q", got)
	}
}

func TestLoad_reportsEveryError(t *testing.T) {
	_, err := Load(env(map[string]string{
		Prefix + "ADDR":             "no-port",
		Prefix + "DEFAULT_LOCALE":   "!!",
		Prefix + "LOG_LEVEL":        "loud",
		Prefix + "SHUTDOWN_TIMEOUT": "-1s",
		Prefix + "MAX_UPLOAD_BYTES": "0",
		Prefix + "BASE_URL":         "wardrobe.home",
		Prefix + "SESSION_TTL":      "0s",
		Prefix + "ADMIN_EMAIL":      "a@b.io",
		Prefix + "JOBS_INTERVAL":    "never",
		Prefix + "KEEP_BACKUPS":     "0",
		Prefix + "SMTP_HOST":        "smtp.example.com",
		Prefix + "SMTP_PORT":        "70000",
		Prefix + "SMTP_STARTTLS":    "maybe",
		Prefix + "WEATHER":          "sometimes",
	}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"ADDR", "DEFAULT_LOCALE", "LOG_LEVEL", "SHUTDOWN_TIMEOUT", "MAX_UPLOAD_BYTES", "BASE_URL", "SESSION_TTL", "ADMIN_EMAIL and", "JOBS_INTERVAL", "KEEP_BACKUPS", "SMTP_PORT", "SMTP_STARTTLS", "SMTP_FROM", "WEATHER"} {
		if !strings.Contains(err.Error(), Prefix+want) {
			t.Errorf("error does not mention %s%s: %v", Prefix, want, err)
		}
	}
}

func TestLoad_malformedNumbers(t *testing.T) {
	cases := map[string]map[string]string{
		"duration": {Prefix + "SHUTDOWN_TIMEOUT": "soon"},
		"bytes":    {Prefix + "MAX_UPLOAD_BYTES": "lots"},
	}
	for name, vars := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(env(vars)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}
