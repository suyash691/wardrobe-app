// Package http wires the router, middleware and page handlers.
//
// No user-visible string literal lives in this package: text reaches the
// browser only through i18n keys. tools/i18ncheck enforces this.
package http

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"golang.org/x/text/language"

	"github.com/susaluj/wardrobe/internal/activity"
	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
	"github.com/susaluj/wardrobe/internal/i18n"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/mail"
	"github.com/susaluj/wardrobe/internal/outfits"
	"github.com/susaluj/wardrobe/internal/packing"
	"github.com/susaluj/wardrobe/internal/reminders"
	"github.com/susaluj/wardrobe/internal/version"
	"github.com/susaluj/wardrobe/internal/weather"
	"github.com/susaluj/wardrobe/internal/wishlist"
	"github.com/susaluj/wardrobe/static"
)

//go:embed templates/*.html
var templateFS embed.FS

type Deps struct {
	DB            *sql.DB
	Bundle        *i18n.Bundle
	Log           *slog.Logger
	Auth          *auth.Service
	Limiter       *auth.Limiter
	Clock         clock.Clock
	DefaultLocale language.Tag
	BaseURL       string
	CookieSecure  bool
	SessionTTL    time.Duration
	Items         *items.Service
	Images        images.Store
	Outfits       *outfits.Service
	Wishlist      *wishlist.Service
	Trips         *packing.Service
	Reminders     *reminders.Service
	Activity      *activity.Service
	BackupDir     string
	KeepBackups   int
	// Mail is nil when SMTP is not configured; the forgot-password flow is
	// then hidden and admins reset passwords instead.
	Mail mail.Sender
	// Weather is nil when the household has no coordinates.
	Weather *weather.Client
}

type Server struct {
	deps      Deps
	pages     map[string]*template.Template
	router    chi.Router
	hasUsers  atomic.Bool
	household atomic.Pointer[householdInfo]
	// pending holds half-finished two-factor logins keyed by cookie token.
	pending sync.Map
}

type householdInfo struct {
	auth.Household
	loc *time.Location
	tag language.Tag
}

func New(deps Deps) (*Server, error) {
	if deps.DB == nil || deps.Bundle == nil || deps.Log == nil || deps.Auth == nil || deps.Limiter == nil || deps.Clock == nil || deps.Items == nil || deps.Images.Root == "" || deps.Outfits == nil || deps.Wishlist == nil || deps.Trips == nil || deps.Reminders == nil || deps.Activity == nil || deps.BackupDir == "" {
		return nil, errors.New("http: all Deps fields are required")
	}
	if deps.Images.MaxBytes <= 0 {
		deps.Images.MaxBytes = 2 << 20
	}
	if deps.KeepBackups <= 0 {
		deps.KeepBackups = 7
	}
	if deps.SessionTTL <= 0 {
		deps.SessionTTL = auth.DefaultSessionTTL
	}
	pages, err := compileTemplates()
	if err != nil {
		return nil, err
	}
	s := &Server{deps: deps, pages: pages}
	s.router = s.routes()
	return s, nil
}

func (s *Server) Handler() http.Handler { return s.router }

func (s *Server) routes() chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger(s.deps.Log))
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))
	r.Use(securityHeaders)

	r.Get("/healthz", s.handleHealth)
	r.Get("/version", s.handleVersion)
	r.Handle("/static/*", http.StripPrefix("/static/", cacheControl(http.FileServerFS(static.FS))))
	r.Get("/sw.js", s.handleServiceWorker)
	r.Get("/manifest.json", s.handleManifest)

	r.Route("/api/v1", func(r chi.Router) {
		r.Use(s.apiAuth)
		r.Get("/me", s.apiMe)
		r.Get("/summary", s.apiSummary)
		r.Get("/items", s.apiItems)
		r.Get("/items/{id}", s.apiItem)
		r.Post("/items/{id}/wear", s.apiWear)
		r.Post("/items/{id}/status", s.apiStatus)
	})

	r.Group(func(r chi.Router) {
		r.Use(s.csrf)
		r.Use(s.loadSession)
		r.Use(s.deps.Bundle.Middleware(s.householdLocale, userLocale))
		r.Use(s.setupGate)

		r.Get("/setup", s.handleSetupForm)
		r.Post("/setup", s.handleSetup)
		r.Get("/login", s.handleLoginForm)
		r.With(s.rateLimit("login")).Post("/login", s.handleLogin)
		r.Get("/login/2fa", s.handleTwoFactorForm)
		r.With(s.rateLimit("login")).Post("/login/2fa", s.handleTwoFactor)
		r.Get("/forgot", s.handleForgotForm)
		r.With(s.rateLimit("login")).Post("/forgot", s.handleForgot)
		r.Get("/reset/{token}", s.handleResetForm)
		r.With(s.rateLimit("login")).Post("/reset/{token}", s.handleReset)
		r.Get("/offline", s.handleOffline)
		r.Post("/logout", s.handleLogout)
		r.Get("/join/{token}", s.handleJoinForm)
		r.With(s.rateLimit("join")).Post("/join/{token}", s.handleJoin)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth)
			r.Get("/", s.handleHome)
			r.Get("/account", s.handleAccountForm)
			r.Post("/account", s.handleAccount)
			r.Get("/account/password", s.handlePasswordForm)
			r.Post("/account/password", s.handlePassword)
			r.Get("/account/sessions", s.handleSessions)
			r.Post("/account/sessions/{id}/revoke", s.handleRevokeSession)
			r.Post("/account/sessions/revoke-others", s.handleRevokeOtherSessions)

			r.Get("/items", s.handleItems)
			r.Get("/items/new", s.handleItemNew)
			r.Post("/items", s.handleItemCreate)
			r.Get("/items/{id}", s.handleItem)
			r.Get("/items/{id}/edit", s.handleItemEdit)
			r.Post("/items/{id}", s.handleItemUpdate)
			r.Post("/items/{id}/delete", s.handleItemDelete)
			r.Post("/items/{id}/duplicate", s.handleItemDuplicate)
			r.Post("/items/{id}/photos", s.handlePhotoUpload)
			r.Post("/items/{id}/photos/{pid}/cover", s.handlePhotoCover)
			r.Post("/items/{id}/photos/{pid}/delete", s.handlePhotoDelete)
			r.Post("/items/{id}/wear", s.handleWear)
			r.Post("/items/{id}/wear/{wid}/delete", s.handleWearDelete)
			r.Post("/items/bulk", s.handleBulkStatus)
			r.Get("/laundry", s.handleLaundry)
			r.Post("/items/{id}/care", s.handleCare)
			r.Post("/items/{id}/repairs", s.handleRepairAdd)
			r.Post("/items/{id}/repairs/{rid}/delete", s.handleRepairDelete)
			r.Post("/items/{id}/lend", s.handleLend)
			r.Post("/items/{id}/return", s.handleReturn)
			r.Post("/items/{id}/dispose", s.handleDispose)
			r.Post("/items/{id}/dispose/undo", s.handleUndoDisposal)
			r.Post("/items/{id}/purchase", s.handlePurchase)
			r.Get("/items/{id}/receipt", s.handleReceipt)
			r.Get("/loans", s.handleLoans)
			r.Get("/trash", s.handleTrash)
			r.Post("/trash/{id}/restore", s.handleRestore)
			r.Post("/trash/{id}/purge", s.handlePurge)
			r.Post("/trash/empty", s.handleEmptyTrash)
			r.Get("/outfits", s.handleOutfits)
			r.Get("/outfits/new", s.handleOutfitNew)
			r.Post("/outfits", s.handleOutfitCreate)
			r.Get("/outfits/{id}", s.handleOutfit)
			r.Get("/outfits/{id}/edit", s.handleOutfitEdit)
			r.Post("/outfits/{id}", s.handleOutfitUpdate)
			r.Post("/outfits/{id}/delete", s.handleOutfitDelete)
			r.Post("/outfits/{id}/wear", s.handleOutfitWear)
			r.Post("/outfits/{id}/photo", s.handleOutfitPhoto)
			r.Get("/outfits/{id}/photo", s.handleOutfitPhotoGet)
			r.Get("/wishlist", s.handleWishlist)
			r.Post("/wishlist", s.handleWishCreate)
			r.Post("/wishlist/{id}", s.handleWishUpdate)
			r.Post("/wishlist/{id}/bought", s.handleWishBought)
			r.Post("/wishlist/{id}/delete", s.handleWishDelete)
			r.Get("/trips", s.handleTrips)
			r.Post("/trips", s.handleTripCreate)
			r.Get("/trips/{id}", s.handleTrip)
			r.Post("/trips/{id}", s.handleTripUpdate)
			r.Post("/trips/{id}/archive", s.handleTripArchive)
			r.Post("/trips/{id}/delete", s.handleTripDelete)
			r.Post("/trips/{id}/items", s.handleTripAddItems)
			r.Post("/trips/{id}/items/{iid}/remove", s.handleTripRemoveItem)
			r.Post("/trips/{id}/items/{iid}/pack", s.handleTripPack)
			r.Get("/reminders", s.handleReminders)
			r.Post("/reminders", s.handleReminderCreate)
			r.Post("/reminders/{id}/done", s.handleReminderDone)
			r.Post("/reminders/{id}/delete", s.handleReminderDelete)
			r.Get("/account/notifications", s.handleChannels)
			r.Post("/account/notifications", s.handleChannelCreate)
			r.Post("/account/notifications/{id}/delete", s.handleChannelDelete)
			r.Post("/account/notifications/{id}/test", s.handleChannelTest)
			r.Get("/account/security", s.handleSecurity)
			r.Post("/account/security/totp/begin", s.handleTOTPBegin)
			r.Post("/account/security/totp/confirm", s.handleTOTPConfirm)
			r.Post("/account/security/totp/disable", s.handleTOTPDisable)
			r.Post("/account/security/recovery", s.handleRecoveryRegenerate)
			r.Post("/account/security/tokens", s.handleTokenCreate)
			r.Post("/account/security/tokens/{id}/revoke", s.handleTokenRevoke)
			r.Get("/insights", s.handleInsights)
			r.Get("/insights/insurance", s.handleInsurance)
			r.Get("/activity", s.handleActivity)
			r.Get("/labels", s.handleLabels)
			r.Post("/items/bulk-edit", s.handleBulkEdit)
			r.Post("/filters", s.handleSaveFilter)
			r.Post("/filters/{id}/delete", s.handleDeleteFilter)
			r.Get("/photos/{pid}", s.handlePhoto)
			r.Get("/locations", s.handleLocations)
			r.Post("/locations", s.handleLocationCreate)
			r.Post("/locations/{id}", s.handleLocationUpdate)
			r.Post("/locations/{id}/delete", s.handleLocationDelete)
		})

		r.Group(func(r chi.Router) {
			r.Use(s.requireAuth, s.requireAdmin)
			r.Get("/admin/users", s.handleUsers)
			r.Post("/admin/invites", s.handleCreateInvite)
			r.Post("/admin/invites/{id}/revoke", s.handleRevokeInvite)
			r.Post("/admin/users/{id}/role", s.handleSetRole)
			r.Post("/admin/users/{id}/active", s.handleSetActive)
			r.Post("/admin/users/{id}/reset-password", s.handleResetPassword)
			r.Get("/admin/backup", s.handleBackupPage)
			r.Get("/admin/backup/download", s.handleBackupDownload)
			r.Get("/admin/backup/file", s.handleBackupFile)
			r.Post("/admin/backup/now", s.handleBackupNow)
			r.Get("/admin/export.csv", s.handleCSVExport)
			r.Post("/admin/import", s.handleCSVImport)
			r.Get("/admin/settings", s.handleSettings)
			r.Post("/admin/settings", s.handleSettingsSave)
		})

		r.NotFound(s.handleNotFound)
	})
	return r
}

type healthResponse struct {
	Status  string `json:"status"`
	Schema  int64  `json:"schema"`
	Version string `json:"version"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	resp := healthResponse{Status: "ok", Version: version.Version}
	code := http.StatusOK
	if err := db.Ping(ctx, s.deps.DB); err != nil {
		resp.Status = "degraded"
		code = http.StatusServiceUnavailable
		s.deps.Log.ErrorContext(ctx, "health check failed", "err", err)
	} else if v, err := db.Version(ctx, s.deps.DB); err == nil {
		resp.Schema = v
	}
	writeJSON(w, code, resp)
}

// The service worker must be served from the root scope, not /static/.
func (s *Server) handleServiceWorker(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Service-Worker-Allowed", "/")
	http.ServeFileFS(w, r, static.FS, "sw.js")
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/manifest+json")
	http.ServeFileFS(w, r, static.FS, "manifest.json")
}

//i18n:keys offline.title offline.body
func (s *Server) handleOffline(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "error", errorData{"offline.title", "offline.body"})
}

func (s *Server) handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"version":   version.Version,
		"commit":    version.Commit,
		"buildTime": version.BuildTime,
	})
}

//i18n:keys error.not_found.title error.not_found.body error.server.title error.server.body error.forbidden.title error.forbidden.body error.csrf.title error.csrf.body error.rate_limited.title error.rate_limited.body error.upload.title error.upload.body
type errorData struct {
	TitleKey string
	BodyKey  string
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusNotFound, "error", errorData{"error.not_found.title", "error.not_found.body"})
}

func (s *Server) forbidden(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusForbidden, "error", errorData{"error.forbidden.title", "error.forbidden.body"})
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.deps.Log.ErrorContext(r.Context(), "request failed", "err", err, "path", r.URL.Path)
	s.render(w, r, http.StatusInternalServerError, "error", errorData{"error.server.title", "error.server.body"})
}

// householdLocale is the fallback language before any user preference. It
// reads the household row once and caches it; setup refreshes the cache.
func (s *Server) householdLocale() language.Tag {
	if h := s.loadHousehold(); h != nil {
		return h.tag
	}
	return s.deps.DefaultLocale
}

func (s *Server) loadHousehold() *householdInfo {
	if h := s.household.Load(); h != nil {
		return h
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h, err := s.deps.Auth.Household(ctx)
	if err != nil {
		return nil
	}
	info := &householdInfo{Household: *h, loc: time.UTC, tag: s.deps.DefaultLocale}
	if loc, err := time.LoadLocation(h.Timezone); err == nil {
		info.loc = loc
	}
	if tag, err := language.Parse(h.DefaultLocale); err == nil {
		info.tag = tag
	}
	s.household.Store(info)
	return info
}

func (s *Server) refreshHousehold() {
	s.household.Store(nil)
	s.loadHousehold()
}

// Location is the household timezone, exported for the jobs runner.
func (s *Server) Location() *time.Location { return s.location() }

func (s *Server) location() *time.Location {
	if h := s.loadHousehold(); h != nil {
		return h.loc
	}
	return time.UTC
}

type pageData struct {
	Loc   *i18n.Localizer
	Lang  string
	Dir   string
	Langs []string
	User  *auth.User
	CSRF  string
	Flash string
	Path  string
	Data  any
	loc   *time.Location
}

func (p pageData) Time(t time.Time) string {
	return p.Loc.FormatTime("format.datetime", t.In(p.loc))
}

func (p pageData) Date(t time.Time) string {
	return p.Loc.FormatTime("format.date", t.In(p.loc))
}

func (p pageData) DatePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return p.Date(*t)
}

func (p pageData) Money(cents *int64, currency string) string {
	if cents == nil {
		return ""
	}
	return p.Loc.Money(*cents, currency)
}

func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, data any) {
	loc := i18n.FromContext(r.Context())
	if loc == nil {
		loc = s.deps.Bundle.Localizer(s.deps.Bundle.Match(r.URL.Query().Get(i18n.QueryParam), r.Header.Get("Accept-Language"), s.householdLocale().String()))
	}
	tags := s.deps.Bundle.Tags()
	langs := make([]string, len(tags))
	for i, t := range tags {
		langs[i] = t.String()
	}
	pd := pageData{
		Loc: loc, Lang: loc.Tag().String(), Dir: textDirection(loc.Tag()), Langs: langs,
		User: currentUser(r.Context()), CSRF: csrfToken(r.Context()), Flash: s.takeFlash(w, r),
		Path: r.URL.Path, Data: data, loc: s.location(),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages[page].ExecuteTemplate(w, "layout", pd); err != nil {
		s.deps.Log.ErrorContext(r.Context(), "template failed", "page", page, "err", err)
	}
}

func textDirection(tag language.Tag) string {
	base, _ := tag.Base()
	switch base.String() {
	case "ar", "he", "fa", "ur", "yi", "ps", "dv":
		return "rtl"
	}
	return "ltr"
}

func argsFunc(kv ...any) (i18n.Args, error) {
	if len(kv)%2 != 0 {
		return nil, errors.New("args: odd number of arguments")
	}
	a := i18n.Args{}
	for i := 0; i < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			return nil, fmt.Errorf("args: key %v is not a string", kv[i])
		}
		a[k] = kv[i+1]
	}
	return a, nil
}

func compileTemplates() (map[string]*template.Template, error) {
	funcs := template.FuncMap{
		"args": argsFunc,
		"deref": func(p *int64) int64 {
			if p == nil {
				return 0
			}
			return *p
		},
		"add":  func(a, b int) int { return a + b },
		"sub":  func(a, b int) int { return a - b },
		"div":  func(a, b int64) int64 { return a / b },
		"ptr":  func(v int64) *int64 { return &v },
		"list": func(v ...string) []string { return v },
		"dict": func(kv ...any) (map[string]any, error) {
			if len(kv)%2 != 0 {
				return nil, errors.New("dict: odd number of arguments")
			}
			m := map[string]any{}
			for i := 0; i < len(kv); i += 2 {
				k, ok := kv[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict: key %v is not a string", kv[i])
				}
				m[k] = kv[i+1]
			}
			return m, nil
		},
	}
	layout, err := template.New("layout").Funcs(funcs).ParseFS(templateFS, "templates/layout.html")
	if err != nil {
		return nil, fmt.Errorf("parse layout: %w", err)
	}
	pages := map[string]*template.Template{}
	entries, err := fs.ReadDir(templateFS, "templates")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if name == "layout.html" {
			continue
		}
		clone, err := layout.Clone()
		if err != nil {
			return nil, err
		}
		page, err := clone.ParseFS(templateFS, "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		pages[name[:len(name)-len(".html")]] = page
	}
	return pages, nil
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(self), geolocation=()")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self'; script-src 'self'; worker-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'self'")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func cacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=3600")
		next.ServeHTTP(w, r)
	})
}

func requestLogger(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			log.InfoContext(r.Context(), "request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration", time.Since(start),
				"request_id", middleware.GetReqID(r.Context()),
			)
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
