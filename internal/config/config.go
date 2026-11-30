package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"
)

// Prefix is prepended to every environment variable name.
const Prefix = "WARDROBE_"

// Config is the fully resolved runtime configuration.
type Config struct {
	// Addr is the host:port the HTTP server listens on. Defaults to loopback
	// so a bare `go run` never exposes the app beyond the machine; the
	// container sets it to 0.0.0.0 inside its own network namespace and
	// compose publishes it on 127.0.0.1 only.
	Addr    string
	DataDir string
	// DefaultLocale is the household fallback when neither the user profile
	// nor the Accept-Language header picks a supported language.
	DefaultLocale   language.Tag
	BaseURL         string
	LogLevel        slog.Level
	ShutdownTimeout time.Duration
	MaxUploadBytes  int64
	// CookieSecure follows BaseURL: https means Secure cookies.
	CookieSecure bool
	SessionTTL   time.Duration
	// AdminEmail and AdminPassword create the first admin on an empty
	// database so scripted deploys can skip the setup wizard.
	AdminEmail    string
	AdminPassword string
	AdminName     string
	JobsInterval  time.Duration
	KeepBackups   int
	// SMTP is optional; with no host, password reset by email is hidden.
	SMTPHost     string
	SMTPPort     int
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
	SMTPStartTLS bool
	// Weather toggles the Open-Meteo lookup used by outfit suggestions.
	Weather bool
}

func (c Config) MailEnabled() bool { return c.SMTPHost != "" }

const (
	DefaultAddr            = "127.0.0.1:8080"
	DefaultDataDir         = "./data"
	DefaultLocale          = "en"
	DefaultLogLevel        = "info"
	DefaultShutdownTimeout = 10 * time.Second
	DefaultMaxUploadBytes  = 2 << 20 // 2 MiB
	DefaultSessionTTL      = 30 * 24 * time.Hour
	DefaultAdminName       = "Admin"
	DefaultJobsInterval    = 15 * time.Minute
	DefaultKeepBackups     = 7
	DefaultSMTPPort        = 587
)

func (c Config) DBPath() string { return filepath.Join(c.DataDir, "wardrobe.db") }

func (c Config) UploadDir() string { return filepath.Join(c.DataDir, "uploads") }

func (c Config) BackupDir() string { return filepath.Join(c.DataDir, "backups") }

// Getenv is the lookup function Load uses, so tests can inject values
// without touching the process environment.
type Getenv func(key string) string

// Load builds a Config from the environment. It returns every validation
// problem at once, joined, so a misconfigured container fails fast with a
// complete message instead of one error per restart.
func Load(getenv Getenv) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	get := func(name, def string) string {
		if v := strings.TrimSpace(getenv(Prefix + name)); v != "" {
			return v
		}
		return def
	}

	var errs []error
	cfg := Config{
		Addr:          get("ADDR", DefaultAddr),
		DataDir:       get("DATA_DIR", DefaultDataDir),
		BaseURL:       strings.TrimRight(get("BASE_URL", ""), "/"),
		AdminEmail:    get("ADMIN_EMAIL", ""),
		AdminPassword: getenv(Prefix + "ADMIN_PASSWORD"),
		AdminName:     get("ADMIN_NAME", DefaultAdminName),
	}
	cfg.CookieSecure = strings.HasPrefix(cfg.BaseURL, "https://")

	if _, _, err := net.SplitHostPort(cfg.Addr); err != nil {
		errs = append(errs, fmt.Errorf("%sADDR %q: %w", Prefix, cfg.Addr, err))
	}

	tag, err := language.Parse(get("DEFAULT_LOCALE", DefaultLocale))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sDEFAULT_LOCALE: %w", Prefix, err))
	}
	cfg.DefaultLocale = tag

	level, err := parseLevel(get("LOG_LEVEL", DefaultLogLevel))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sLOG_LEVEL: %w", Prefix, err))
	}
	cfg.LogLevel = level

	cfg.ShutdownTimeout, err = parseDuration(get("SHUTDOWN_TIMEOUT", DefaultShutdownTimeout.String()))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sSHUTDOWN_TIMEOUT: %w", Prefix, err))
	}

	cfg.SessionTTL, err = parseDuration(get("SESSION_TTL", DefaultSessionTTL.String()))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sSESSION_TTL: %w", Prefix, err))
	}

	cfg.MaxUploadBytes, err = parseBytes(get("MAX_UPLOAD_BYTES", strconv.FormatInt(DefaultMaxUploadBytes, 10)))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sMAX_UPLOAD_BYTES: %w", Prefix, err))
	}
	cfg.JobsInterval, err = parseDuration(get("JOBS_INTERVAL", DefaultJobsInterval.String()))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sJOBS_INTERVAL: %w", Prefix, err))
	}
	keep, err := parseKeepBackups(get("KEEP_BACKUPS", strconv.Itoa(DefaultKeepBackups)))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sKEEP_BACKUPS: %w", Prefix, err))
	}
	cfg.KeepBackups = keep

	cfg.SMTPHost = get("SMTP_HOST", "")
	cfg.SMTPUsername = get("SMTP_USERNAME", "")
	cfg.SMTPPassword = getenv(Prefix + "SMTP_PASSWORD")
	cfg.SMTPFrom = get("SMTP_FROM", "")
	port, err := parsePort(get("SMTP_PORT", strconv.Itoa(DefaultSMTPPort)))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sSMTP_PORT must be a port number", Prefix))
	}
	cfg.SMTPPort = port
	cfg.SMTPStartTLS, err = parseBool(get("SMTP_STARTTLS", "true"))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sSMTP_STARTTLS: %w", Prefix, err))
	}
	if cfg.SMTPHost != "" && cfg.SMTPFrom == "" {
		errs = append(errs, fmt.Errorf("%sSMTP_FROM is required when %sSMTP_HOST is set", Prefix, Prefix))
	}
	cfg.Weather, err = parseBool(get("WEATHER", "true"))
	if err != nil {
		errs = append(errs, fmt.Errorf("%sWEATHER: %w", Prefix, err))
	}

	if cfg.BaseURL != "" && !strings.HasPrefix(cfg.BaseURL, "http://") && !strings.HasPrefix(cfg.BaseURL, "https://") {
		errs = append(errs, fmt.Errorf("%sBASE_URL must start with http:// or https://", Prefix))
	}
	if (cfg.AdminEmail == "") != (cfg.AdminPassword == "") {
		errs = append(errs, fmt.Errorf("%sADMIN_EMAIL and %sADMIN_PASSWORD must be set together", Prefix, Prefix))
	}

	return cfg, errors.Join(errs...)
}

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(strings.ToUpper(s))); err != nil {
		return 0, fmt.Errorf("unknown level %q (want debug, info, warn or error)", s)
	}
	return l, nil
}

func parseDuration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, fmt.Errorf("must be positive, got %s", d)
	}
	return d, nil
}

func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "1", "true", "on", "yes":
		return true, nil
	case "0", "false", "off", "no":
		return false, nil
	}
	return false, fmt.Errorf("want on or off, got %q", s)
}

func parseBytes(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		return 0, fmt.Errorf("must be positive, got %d", n)
	}
	return n, nil
}

func parseKeepBackups(s string) (int, error) {
	n, err := strconv.ParseInt(s, 10, strconv.IntSize)
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		return 0, fmt.Errorf("must be positive, got %d", n)
	}
	return int(n), nil
}

func parsePort(s string) (int, error) {
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0, err
	}
	if n <= 0 || n > 65535 {
		return 0, fmt.Errorf("must be a port number, got %d", n)
	}
	return int(n), nil
}
