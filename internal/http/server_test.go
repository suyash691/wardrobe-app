package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/language"

	"github.com/susaluj/wardrobe/internal/activity"
	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
	"github.com/susaluj/wardrobe/internal/i18n"
	"github.com/susaluj/wardrobe/internal/images"
	"github.com/susaluj/wardrobe/internal/items"
	"github.com/susaluj/wardrobe/internal/notify"
	"github.com/susaluj/wardrobe/internal/outfits"
	"github.com/susaluj/wardrobe/internal/packing"
	"github.com/susaluj/wardrobe/internal/reminders"
	"github.com/susaluj/wardrobe/internal/wishlist"
	"github.com/susaluj/wardrobe/locales"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

const pw = "correct horse battery"

type env struct {
	t      *testing.T
	srv    *Server
	ts     *httptest.Server
	client *http.Client
	conn   *sql.DB
	clk    *clock.Fake
	auth   *auth.Service
	lang   string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	bundle, err := i18n.Load(locales.FS)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(t0)
	svc := auth.NewService(conn, clk)
	srv, err := New(Deps{
		DB: conn, Bundle: bundle, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth: svc, Limiter: auth.NewLimiter(clk, 5, time.Minute), Clock: clk,
		DefaultLocale: language.English,
		Items:         items.NewService(conn, clk),
		Images:        images.Store{Root: t.TempDir(), MaxBytes: 200 << 10},
		Outfits:       outfits.NewService(conn, clk),
		Wishlist:      wishlist.NewService(conn, clk),
		Trips:         packing.NewService(conn, clk),
		Reminders:     reminders.NewService(conn, clk, notify.New()),
		Activity:      activity.NewService(conn, clk),
		BackupDir:     t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &env{t: t, srv: srv, ts: ts, client: client, conn: conn, clk: clk, auth: svc, lang: "en"}
}

func (e *env) newClient() *env {
	jar, _ := cookiejar.New(nil)
	c := *e
	c.client = &http.Client{Jar: jar, CheckRedirect: e.client.CheckRedirect}
	return &c
}

type resp struct {
	code     int
	body     string
	location string
	header   http.Header
}

func (e *env) do(req *http.Request) resp {
	e.t.Helper()
	req.Header.Set("Accept-Language", e.lang)
	res, err := e.client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{code: res.StatusCode, body: string(b), location: res.Header.Get("Location"), header: res.Header}
}

func (e *env) get(path string) resp {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.ts.URL+path, nil)
	return e.do(req)
}

func (e *env) csrf() string {
	e.t.Helper()
	u, _ := url.Parse(e.ts.URL)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	e.get("/login")
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	e.t.Fatal("no csrf cookie")
	return ""
}

func (e *env) post(path string, kv ...string) resp {
	e.t.Helper()
	form := url.Values{csrfField: {e.csrf()}}
	for i := 0; i+1 < len(kv); i += 2 {
		form.Add(kv[i], kv[i+1])
	}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return e.do(req)
}

func (e *env) setup() {
	e.t.Helper()
	r := e.post("/setup", "household_name", "Home", "currency", "EUR", "size_system", "EU", "timezone", "Europe/Dublin", "locale", "en",
		"admin_name", "Ana", "email", "ana@example.com", "password", pw, "password_confirm", pw)
	if r.code != http.StatusSeeOther || r.location != "/" {
		e.t.Fatalf("setup: %d %s\n%s", r.code, r.location, r.body)
	}
}

func (e *env) login(email, password string) resp {
	e.t.Helper()
	return e.post("/login", "email", email, "password", password)
}

func (e *env) sessionCookie() string {
	u, _ := url.Parse(e.ts.URL)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == sessionCookie {
			return c.Value
		}
	}
	return ""
}

func (e *env) expect(r resp, code int, location string) {
	e.t.Helper()
	if r.code != code || (location != "" && r.location != location) {
		e.t.Fatalf("got %d -> %q, want %d -> %q\n%s", r.code, r.location, code, location, r.body)
	}
}

func (e *env) noLeaks(body string) {
	e.t.Helper()
	if strings.Contains(body, "⟦") || strings.Contains(body, "<no value>") {
		e.t.Error("missing key or argument rendered")
	}
	for _, key := range e.srv.deps.Bundle.Keys() {
		if strings.Contains(body, key) {
			e.t.Errorf("raw i18n key leaked: %q", key)
		}
	}
	if e.lang == i18n.PseudoLocale.String() {
		if !strings.Contains(body, "[") {
			e.t.Error("pseudo-locale page has no bracketed strings")
		}
		for _, english := range []string{">Sign in<", ">Save<", ">Name<", "Welcome to Wardrobe", "This field is required"} {
			if strings.Contains(body, english) {
				e.t.Errorf("untranslated %q in pseudo-locale page", english)
			}
		}
	}
}

func forLocales(t *testing.T, fn func(t *testing.T, e *env)) {
	for _, lang := range []string{"en", i18n.PseudoLocale.String()} {
		t.Run(lang, func(t *testing.T) {
			e := newEnv(t)
			e.lang = lang
			fn(t, e)
		})
	}
}

func TestNew_requiresDeps(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Error("expected error for empty deps")
	}
}

func TestHealthAndVersion(t *testing.T) {
	e := newEnv(t)
	r := e.get("/healthz")
	e.expect(r, http.StatusOK, "")
	var h healthResponse
	if err := json.Unmarshal([]byte(r.body), &h); err != nil || h.Status != "ok" || h.Schema < 2 {
		t.Errorf("health %+v %v", h, err)
	}
	r = e.get("/version")
	e.expect(r, http.StatusOK, "")
	var m map[string]string
	if err := json.Unmarshal([]byte(r.body), &m); err != nil || m["version"] == "" {
		t.Errorf("version %v %v", m, err)
	}
	_ = e.conn.Close()
	e.expect(e.get("/healthz"), http.StatusServiceUnavailable, "")
}

func TestSetupGate(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		for _, p := range []string{"/", "/login", "/account", "/admin/users", "/nope"} {
			e.expect(e.get(p), http.StatusSeeOther, "/setup")
		}
		r := e.get("/setup")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `name="household_name"`) {
			t.Error("setup form missing")
		}

		r = e.post("/setup", "household_name", "", "currency", "eur", "size_system", "XX", "timezone", "Mars/Olympus", "locale", "xx-YY",
			"admin_name", "", "email", "bad", "password", "short", "password_confirm", "other")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		for _, field := range []string{"household_name", "currency", "size_system", "timezone", "locale", "admin_name", "password", "password_confirm"} {
			if !strings.Contains(r.body, `name="`+field+`"`) {
				t.Errorf("field %s missing from re-rendered form", field)
			}
		}
		if strings.Count(r.body, `class="error"`) < 8 {
			t.Errorf("expected 8 field errors, body:\n%s", r.body)
		}
		if strings.Contains(r.body, `value="short"`) {
			t.Error("password echoed back")
		}

		r = e.post("/setup", "household_name", "Home", "currency", "EUR", "size_system", "EU", "timezone", "UTC", "locale", "en",
			"admin_name", "Ana", "email", "not-an-email@", "password", pw, "password_confirm", pw)
		e.expect(r, http.StatusUnprocessableEntity, "")

		e.setup()
		if e.sessionCookie() == "" {
			t.Fatal("setup did not sign in")
		}
		r = e.get("/")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Ana") && e.lang == "en" {
			t.Error("home missing user")
		}
		e.expect(e.get("/setup"), http.StatusSeeOther, "/login")
		e.expect(e.newClient().post("/setup", "household_name", "X", "email", "b@example.com", "password", pw, "password_confirm", pw), http.StatusSeeOther, "/login")
	})
}

func TestLoginLogout(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		anon := e.newClient()

		e.expect(anon.get("/"), http.StatusSeeOther, "/login")
		e.expect(anon.get("/account/sessions"), http.StatusSeeOther, "/login?next=/account/sessions")
		r := anon.get("/login?next=/account/sessions")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `name="next" value="/account/sessions"`) {
			t.Error("next not carried")
		}

		r = anon.login("ana@example.com", "wrong password!")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `class="error"`) || !strings.Contains(r.body, `value="ana@example.com"`) {
			t.Error("login error not rendered with email kept")
		}

		r = anon.post("/login", "email", "ana@example.com", "password", pw, "next", "/account/sessions")
		e.expect(r, http.StatusSeeOther, "/account/sessions")
		if anon.sessionCookie() == "" {
			t.Fatal("no session cookie")
		}
		e.expect(anon.get("/login"), http.StatusSeeOther, "/")

		r = anon.post("/login", "email", "ana@example.com", "password", pw, "next", "//evil.example")
		e.expect(r, http.StatusSeeOther, "/")

		r = anon.post("/logout")
		e.expect(r, http.StatusSeeOther, "/login")
		if anon.sessionCookie() != "" {
			t.Error("session cookie not cleared")
		}
		r = anon.get("/login")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `class="flash"`) {
			t.Error("logout flash missing")
		}
		if strings.Contains(anon.get("/login").body, `class="flash"`) {
			t.Error("flash shown twice")
		}
		e.expect(anon.get("/"), http.StatusSeeOther, "/login")
	})
}

func TestLogin_lockoutAndRateLimit(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.auth.MaxFailed = 3
	anon := e.newClient()
	for i := 0; i < 2; i++ {
		e.expect(anon.login("ana@example.com", "nope nope nope"), http.StatusUnprocessableEntity, "")
	}
	r := anon.login("ana@example.com", "nope nope nope")
	e.expect(r, http.StatusUnprocessableEntity, "")
	if !strings.Contains(r.body, "locked") {
		t.Errorf("lock message missing:\n%s", r.body)
	}
	e.expect(anon.login("ana@example.com", pw), http.StatusUnprocessableEntity, "")
	e.expect(anon.login("ana@example.com", pw), http.StatusUnprocessableEntity, "")
	e.expect(anon.login("ana@example.com", pw), http.StatusTooManyRequests, "")
	e.clk.Advance(16 * time.Minute)
	e.expect(anon.login("ana@example.com", pw), http.StatusSeeOther, "/")
}

func TestCSRF(t *testing.T) {
	e := newEnv(t)
	e.setup()
	form := url.Values{"email": {"ana@example.com"}, "password": {pw}}
	req, _ := http.NewRequest(http.MethodPost, e.ts.URL+"/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r := e.newClient().do(req)
	e.expect(r, http.StatusForbidden, "")
	e.noLeaks(r.body)

	anon := e.newClient()
	anon.get("/login")
	form.Set(csrfField, "wrong")
	req, _ = http.NewRequest(http.MethodPost, e.ts.URL+"/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.expect(anon.do(req), http.StatusForbidden, "")

	req, _ = http.NewRequest(http.MethodPost, e.ts.URL+"/login", strings.NewReader(strings.Repeat("a", maxFormBytes+1)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	e.expect(anon.do(req), http.StatusBadRequest, "")

	r = e.get("/login")
	if !strings.Contains(r.header.Get("Set-Cookie"), "") {
		t.Fatal()
	}
	u, _ := url.Parse(e.ts.URL)
	for _, c := range e.client.Jar.Cookies(u) {
		if c.Name == csrfCookie && len(c.Value) != 43 {
			t.Errorf("csrf cookie %q", c.Value)
		}
	}
}

func TestCookieFlags(t *testing.T) {
	e := newEnv(t)
	e.srv.deps.CookieSecure = true
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/setup", nil)
	e.srv.Handler().ServeHTTP(rec, req)
	set := strings.Join(rec.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(set, "HttpOnly") || !strings.Contains(set, "Secure") || !strings.Contains(set, "SameSite=Strict") {
		t.Errorf("csrf cookie flags: %s", set)
	}
}

func TestSessionsPage(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		phone := e.newClient()
		e.expect(phone.login("ana@example.com", pw), http.StatusSeeOther, "/")

		r := e.get("/account/sessions")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		ids := regexp.MustCompile(`/account/sessions/(\d+)/revoke`).FindAllStringSubmatch(r.body, -1)
		if len(ids) != 2 {
			t.Errorf("expected 2 sessions:\n%s", r.body)
		}
		_, mine, _ := e.auth.Authenticate(context.Background(), e.sessionCookie())
		var other string
		for _, m := range ids {
			if m[1] != itoa(mine.ID) {
				other = m[1]
			}
		}
		e.expect(e.post("/account/sessions/"+other+"/revoke"), http.StatusSeeOther, "/account/sessions")
		e.expect(phone.get("/"), http.StatusSeeOther, "/login")

		e.expect(e.post("/account/sessions/abc/revoke"), http.StatusNotFound, "")

		e.expect(phone.login("ana@example.com", pw), http.StatusSeeOther, "/")
		e.expect(e.post("/account/sessions/revoke-others"), http.StatusSeeOther, "/account/sessions")
		e.expect(phone.get("/"), http.StatusSeeOther, "/login")
		e.expect(e.get("/"), http.StatusOK, "")

		e.expect(e.post("/account/sessions/"+itoa(mine.ID)+"/revoke"), http.StatusSeeOther, "/login")
		e.expect(e.get("/"), http.StatusSeeOther, "/login")
	})
}

func TestAccountAndPassword(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/account")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `value="Ana"`) {
			t.Error("name not prefilled")
		}

		r = e.post("/account", "name", "", "locale", "zz")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}
		e.expect(e.post("/account", "name", "Ana B", "locale", i18n.PseudoLocale.String()), http.StatusSeeOther, "/account")
		r = e.get("/account")
		if !strings.Contains(r.body, `value="Ana B"`) {
			t.Error("name not saved")
		}
		if e.lang == "en" && !strings.Contains(r.body, "[") {
			t.Error("profile locale not applied over Accept-Language")
		}
		e.expect(e.post("/account", "name", "Ana", "locale", ""), http.StatusSeeOther, "/account")

		r = e.get("/account/password")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)

		r = e.post("/account/password", "current", "", "password", "", "password_confirm", "")
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post("/account/password", "current", "wrong", "password", "new password long", "password_confirm", "new password long")
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post("/account/password", "current", pw, "password", "short", "password_confirm", "short")
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post("/account/password", "current", pw, "password", "new password long", "password_confirm", "different")
		e.expect(r, http.StatusUnprocessableEntity, "")

		other := e.newClient()
		e.expect(other.login("ana@example.com", pw), http.StatusSeeOther, "/")
		e.expect(e.post("/account/password", "current", pw, "password", "new password long", "password_confirm", "new password long"), http.StatusSeeOther, "/account")
		e.expect(e.get("/"), http.StatusOK, "")
		e.expect(other.get("/"), http.StatusSeeOther, "/login")
		e.expect(other.login("ana@example.com", "new password long"), http.StatusSeeOther, "/")
	})
}

func TestInvitesAndJoin(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/admin/users")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)

		r = e.post("/admin/invites", "name", "", "role", "god")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 2 {
			t.Errorf("expected 2 errors:\n%s", r.body)
		}

		r = e.post("/admin/invites", "name", "Bo", "role", "member")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		m := regexp.MustCompile(`href="(http://[^"]+/join/([A-Za-z0-9_-]+))"`).FindStringSubmatch(r.body)
		if m == nil {
			t.Fatalf("invite link missing:\n%s", r.body)
		}
		if !strings.Contains(r.body, "data:image/png;base64,") {
			t.Error("QR missing")
		}
		token := m[2]

		r = e.get("/admin/users")
		if !strings.Contains(r.body, "Bo") || !strings.Contains(r.body, "/admin/invites/") {
			t.Error("pending invite not listed")
		}

		joiner := e.newClient()
		r = joiner.get("/join/" + token)
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "Bo") {
			t.Error("invitee name missing")
		}
		e.expect(joiner.get("/join/garbage"), http.StatusNotFound, "")

		r = joiner.post("/join/"+token, "email", "bad", "password", "short", "password_confirm", "x")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if strings.Count(r.body, `class="error"`) != 3 {
			t.Errorf("expected 3 errors:\n%s", r.body)
		}
		r = joiner.post("/join/"+token, "email", "ana@example.com", "password", pw, "password_confirm", pw)
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = joiner.post("/join/"+token, "email", "a@", "password", pw, "password_confirm", pw)
		e.expect(r, http.StatusUnprocessableEntity, "")

		e.expect(joiner.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw), http.StatusSeeOther, "/")
		r = joiner.get("/")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		e.expect(joiner.get("/admin/users"), http.StatusForbidden, "")
		e.expect(joiner.post("/admin/invites", "name", "X", "role", "member"), http.StatusForbidden, "")

		e.expect(e.newClient().get("/join/"+token), http.StatusNotFound, "")
		e.expect(e.newClient().post("/join/"+token, "email", "cy@example.com", "password", pw, "password_confirm", pw), http.StatusNotFound, "")

		r = e.post("/admin/invites", "name", "Cy", "role", "admin")
		e.expect(r, http.StatusOK, "")
		id := regexp.MustCompile(`/admin/invites/(\d+)/revoke`).FindStringSubmatch(e.get("/admin/users").body)
		if id == nil {
			t.Fatal("no revoke form")
		}
		e.expect(e.post("/admin/invites/"+id[1]+"/revoke"), http.StatusSeeOther, "/admin/users")
		e.expect(e.post("/admin/invites/"+id[1]+"/revoke"), http.StatusSeeOther, "/admin/users")
		e.expect(e.post("/admin/invites/x/revoke"), http.StatusNotFound, "")
		r = e.get("/admin/users")
		if strings.Contains(r.body, "/admin/invites/"+id[1]) {
			t.Error("revoked invite still listed")
		}
	})
}

func TestJoin_rateLimited(t *testing.T) {
	e := newEnv(t)
	e.setup()
	r := e.post("/admin/invites", "name", "Bo", "role", "member")
	token := regexp.MustCompile(`/join/([A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
	joiner := e.newClient()
	for i := 0; i < 5; i++ {
		e.expect(joiner.post("/join/"+token, "email", "bad", "password", pw, "password_confirm", pw), http.StatusUnprocessableEntity, "")
	}
	e.expect(joiner.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw), http.StatusTooManyRequests, "")
}

func TestAdminUserActions(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.post("/admin/invites", "name", "Bo", "role", "member")
		token := regexp.MustCompile(`/join/([A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
		bo := e.newClient()
		e.expect(bo.post("/join/"+token, "email", "bo@example.com", "password", pw, "password_confirm", pw), http.StatusSeeOther, "/")
		ctx := context.Background()
		_, mine, _ := e.auth.Authenticate(ctx, e.sessionCookie())
		_, boSess, _ := e.auth.Authenticate(ctx, bo.sessionCookie())
		me, boID := itoa(mine.UserID), itoa(boSess.UserID)

		e.expect(e.post("/admin/users/"+me+"/role", "role", "member"), http.StatusSeeOther, "/admin/users")
		r = e.get("/admin/users")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `class="flash"`) {
			t.Error("last-admin flash missing")
		}
		e.expect(e.post("/admin/users/"+boID+"/role", "role", "admin"), http.StatusSeeOther, "/admin/users")
		e.expect(e.post("/admin/users/"+boID+"/role", "role", "god"), http.StatusSeeOther, "/admin/users")
		e.expect(e.post("/admin/users/999/role", "role", "admin"), http.StatusSeeOther, "/admin/users")
		e.expect(e.post("/admin/users/x/role", "role", "admin"), http.StatusNotFound, "")
		e.expect(bo.get("/admin/users"), http.StatusOK, "")

		e.expect(e.post("/admin/users/"+me+"/active", "active", "0"), http.StatusSeeOther, "/admin/users")
		e.expect(e.get("/"), http.StatusOK, "")
		e.expect(e.post("/admin/users/"+boID+"/active", "active", "0"), http.StatusSeeOther, "/admin/users")
		e.expect(bo.get("/"), http.StatusSeeOther, "/login")
		e.expect(bo.login("bo@example.com", pw), http.StatusUnprocessableEntity, "")
		e.expect(e.post("/admin/users/"+boID+"/active", "active", "1"), http.StatusSeeOther, "/admin/users")
		e.expect(bo.login("bo@example.com", pw), http.StatusSeeOther, "/")
		e.expect(e.post("/admin/users/x/active", "active", "1"), http.StatusNotFound, "")

		e.expect(e.post("/admin/users/"+me+"/reset-password"), http.StatusSeeOther, "/admin/users")
		e.expect(e.post("/admin/users/x/reset-password"), http.StatusNotFound, "")
		e.expect(e.post("/admin/users/999/reset-password"), http.StatusSeeOther, "/admin/users")
		r = e.post("/admin/users/" + boID + "/reset-password")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		temp := regexp.MustCompile(`<code class="secret">([^<]+)</code>`).FindStringSubmatch(r.body)
		if temp == nil {
			t.Fatalf("temp password missing:\n%s", r.body)
		}
		e.expect(bo.get("/"), http.StatusSeeOther, "/login")
		e.expect(bo.login("bo@example.com", temp[1]), http.StatusSeeOther, "/account/password")
		e.expect(bo.get("/"), http.StatusSeeOther, "/account/password")
		e.expect(bo.get("/account/sessions"), http.StatusSeeOther, "/account/password")
		r = bo.get("/account/password")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		e.expect(bo.post("/account/password", "current", temp[1], "password", "a fresh password", "password_confirm", "a fresh password"), http.StatusSeeOther, "/account")
		e.expect(bo.get("/"), http.StatusOK, "")
	})
}

func TestHousehold_localeAndTimezone(t *testing.T) {
	e := newEnv(t)
	if e.srv.householdLocale() != language.English || e.srv.location() != time.UTC {
		t.Error("defaults before setup")
	}
	e.post("/setup", "household_name", "Home", "currency", "EUR", "size_system", "EU", "timezone", "Asia/Kolkata", "locale", i18n.PseudoLocale.String(),
		"admin_name", "Ana", "email", "ana@example.com", "password", pw, "password_confirm", pw)
	if e.srv.householdLocale() != i18n.PseudoLocale {
		t.Errorf("household locale = %v", e.srv.householdLocale())
	}
	if e.srv.location().String() != "Asia/Kolkata" {
		t.Errorf("location = %v", e.srv.location())
	}
	anon := e.newClient()
	anon.lang = ""
	r := anon.get("/login")
	if !strings.Contains(r.body, "[") {
		t.Error("household default locale not applied to anonymous visitor")
	}
	r = e.get("/account/sessions")
	if !strings.Contains(r.body, "17:30") {
		t.Errorf("last seen not in household timezone:\n%s", r.body)
	}
}

func TestErrorsAndStatic(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/nope")
		e.expect(r, http.StatusNotFound, "")
		e.noLeaks(r.body)
		_ = e.conn.Close()
		r = e.get("/")
		e.expect(r, http.StatusInternalServerError, "")
		e.noLeaks(r.body)
	})
	e := newEnv(t)
	r := e.get("/static/app.css")
	e.expect(r, http.StatusOK, "")
	if !strings.Contains(r.header.Get("Content-Type"), "text/css") || !strings.Contains(r.header.Get("Cache-Control"), "max-age") {
		t.Errorf("static headers %v", r.header)
	}
	e.expect(e.get("/static/missing.css"), http.StatusNotFound, "")
	h := e.get("/setup").header
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "same-origin", "Cache-Control": "no-store"} {
		if h.Get(k) != v {
			t.Errorf("%s = %q", k, h.Get(k))
		}
	}
	if !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Error("CSP")
	}
}

func TestServerErrorPaths(t *testing.T) {
	e := newEnv(t)
	e.setup()
	cookie := e.sessionCookie()
	_ = e.conn.Close()
	e.expect(e.get("/account"), http.StatusInternalServerError, "")
	fresh := newEnv(t)
	req, _ := http.NewRequest(http.MethodGet, fresh.ts.URL+"/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	fresh.expect(fresh.do(req), http.StatusSeeOther, "/setup")
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]string{"": "/", "/a": "/a", "//x": "/", "http://x": "/", "/a\r\n": "/", "\\x": "/"} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{"1.2.3.4:555": "1.2.3.4", "[::1]:80": "::1", "1.2.3.4": "1.2.3.4"} {
		r := &http.Request{RemoteAddr: in}
		if got := clientIP(r); got != want {
			t.Errorf("clientIP(%q) = %q", in, got)
		}
	}
	for tag, want := range map[string]string{"en": "ltr", "ar": "rtl", "he-IL": "rtl"} {
		if got := textDirection(language.MustParse(tag)); got != want {
			t.Errorf("%s = %s", tag, got)
		}
	}
	if _, err := argsFunc("a"); err == nil {
		t.Error("odd args")
	}
	if _, err := argsFunc(1, 2); err == nil {
		t.Error("non-string key")
	}
	if a, err := argsFunc("k", 1); err != nil || a["k"] != 1 {
		t.Error("args")
	}
	if qr, err := qrDataURI("https://example.com/join/x"); err != nil || !strings.HasPrefix(string(qr), "data:image/png;base64,") {
		t.Errorf("qr: %v", err)
	}
	r := &http.Request{Host: "h.local", Header: http.Header{"X-Forwarded-Proto": {"https"}}}
	s := &Server{}
	if got := s.absoluteURL(r, "/x"); got != "https://h.local/x" {
		t.Errorf("absoluteURL = %q", got)
	}
	s.deps.BaseURL = "https://w.example"
	if got := s.absoluteURL(r, "/x"); got != "https://w.example/x" {
		t.Errorf("absoluteURL base = %q", got)
	}
	f := form{Values: map[string]string{}, Errors: map[string]string{}}
	f.fail("a", "k1")
	f.fail("a", "k2")
	if f.Error("a") != "k1" || !f.HasErrors() {
		t.Error("fail should keep first")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
