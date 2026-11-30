package http

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/susaluj/wardrobe/internal/mail"
	"github.com/susaluj/wardrobe/internal/weather"
)

var (
	secretRe = regexp.MustCompile(`<code class="secret">([A-Z2-7]{16,})</code>`)
	codesRe  = regexp.MustCompile(`<code class="secret">([a-z0-9]{5}-[a-z0-9]{5})</code>`)
	tokenRe  = regexp.MustCompile(`<code class="secret">(wt_[A-Za-z0-9_-]+)</code>`)
	resetRe  = regexp.MustCompile(`/reset/([A-Za-z0-9_-]+)`)
)

func (e *env) logout() {
	e.t.Helper()
	e.expect(e.post("/logout"), http.StatusSeeOther, "/login")
}

func TestTwoFactorFlow(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.get("/account/security")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, "/account/security/totp/begin") {
			t.Fatal("begin button missing")
		}
		e.expect(e.post("/account/security/totp/confirm", "code", "123456"), http.StatusSeeOther, "/account/security")
		e.expect(e.post("/account/security/recovery"), http.StatusSeeOther, "/account/security")
		e.expect(e.post("/account/security/totp/disable", "password", pw), http.StatusSeeOther, "/account/security")

		r = e.post("/account/security/totp/begin")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		m := secretRe.FindStringSubmatch(r.body)
		if m == nil || !strings.Contains(r.body, `src="data:image/png;base64,`) {
			t.Fatalf("secret or QR missing:\n%s", r.body)
		}
		secret := m[1]

		r = e.post("/account/security/totp/confirm", "code", "000000")
		e.expect(r, http.StatusUnprocessableEntity, "")
		if !strings.Contains(r.body, secret) || !strings.Contains(r.body, `class="error"`) {
			t.Error("retry keeps the secret and shows the error")
		}
		code, _ := totp.GenerateCode(secret, time.Now())
		r = e.post("/account/security/totp/confirm", "code", code)
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		codes := codesRe.FindAllStringSubmatch(r.body, -1)
		if len(codes) != 8 {
			t.Fatalf("want 8 recovery codes, got %d:\n%s", len(codes), r.body)
		}
		e.expect(e.post("/account/security/totp/begin"), http.StatusSeeOther, "/account/security")
		e.expect(e.post("/account/security/totp/confirm", "code", code), http.StatusSeeOther, "/account/security")

		r = e.get("/account/security")
		e.expect(r, http.StatusOK, "")
		if !strings.Contains(r.body, "/account/security/totp/disable") || !strings.Contains(r.body, ">8<") && e.lang == "en" && !strings.Contains(r.body, "8 recovery codes") {
			t.Errorf("enabled state:\n%s", r.body)
		}

		e.logout()
		e.expect(e.get("/login/2fa"), http.StatusSeeOther, "/login")
		e.expect(e.post("/login/2fa", "code", code), http.StatusSeeOther, "/login")

		r = e.login("ana@example.com", pw)
		e.expect(r, http.StatusSeeOther, "/login/2fa")
		if e.sessionCookie() != "" {
			t.Fatal("session before second factor")
		}
		r = e.get("/login/2fa?next=/items")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.post("/login/2fa", "code", "", "next", "/items")
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post("/login/2fa", "code", "000000", "next", "/items")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		code, _ = totp.GenerateCode(secret, time.Now())
		e.expect(e.post("/login/2fa", "code", code, "next", "/items"), http.StatusSeeOther, "/items")
		if e.sessionCookie() == "" {
			t.Fatal("no session after second factor")
		}
		e.expect(e.get("/items"), http.StatusOK, "")

		e.logout()
		e.clk.Advance(2 * time.Minute)
		e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/login/2fa")
		e.expect(e.post("/login/2fa", "code", strings.ToUpper(codes[0][1])), http.StatusSeeOther, "/")
		e.logout()
		e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/login/2fa")
		e.expect(e.post("/login/2fa", "code", codes[0][1]), http.StatusUnprocessableEntity, "")
		e.expect(e.post("/login/2fa", "code", codes[1][1]), http.StatusSeeOther, "/")

		r = e.post("/account/security/recovery")
		e.expect(r, http.StatusOK, "")
		fresh := codesRe.FindAllStringSubmatch(r.body, -1)
		if len(fresh) != 8 || fresh[0][1] == codes[2][1] {
			t.Fatal("regenerate")
		}
		e.logout()
		e.clk.Advance(2 * time.Minute)
		e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/login/2fa")
		e.expect(e.post("/login/2fa", "code", codes[2][1]), http.StatusUnprocessableEntity, "")
		e.expect(e.post("/login/2fa", "code", fresh[0][1]), http.StatusSeeOther, "/")

		r = e.post("/account/security/totp/disable", "password", "wrong")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		e.expect(e.post("/account/security/totp/disable", "password", pw), http.StatusSeeOther, "/account/security")
		e.logout()
		e.clk.Advance(2 * time.Minute)
		e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/")
	})
}

func TestTwoFactor_expiryAndLockout(t *testing.T) {
	e := newEnv(t)
	e.setup()
	r := e.post("/account/security/totp/begin")
	secret := secretRe.FindStringSubmatch(r.body)[1]
	code, _ := totp.GenerateCode(secret, time.Now())
	e.expect(e.post("/account/security/totp/confirm", "code", code), http.StatusOK, "")
	e.logout()

	e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/login/2fa")
	e.clk.Advance(pendingTTL + time.Second)
	e.expect(e.get("/login/2fa"), http.StatusSeeOther, "/login")

	e.auth.MaxFailed = 2
	e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/login/2fa")
	e.expect(e.post("/login/2fa", "code", "000000"), http.StatusUnprocessableEntity, "")
	r = e.post("/login/2fa", "code", "000000")
	e.expect(r, http.StatusUnprocessableEntity, "")
	if !strings.Contains(r.body, `action="/login"`) {
		t.Errorf("locked account should fall back to the login page:\n%s", r.body)
	}
	e.expect(e.get("/login/2fa"), http.StatusSeeOther, "/login")
	r = e.login("ana@example.com", pw)
	e.expect(r, http.StatusUnprocessableEntity, "")
}

type fakeMail struct {
	mu   sync.Mutex
	sent []mail.Message
	err  error
}

func (f *fakeMail) Send(_ context.Context, m mail.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, m)
	return f.err
}

func TestForgotAndReset(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		e.logout()
		r := e.get("/login")
		if strings.Contains(r.body, "/forgot") {
			t.Error("forgot link shown without mail")
		}
		r = e.get("/forgot")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if strings.Contains(r.body, `name="email"`) {
			t.Error("form shown without mail")
		}
		e.expect(e.post("/forgot", "email", "ana@example.com"), http.StatusNotFound, "")

		fm := &fakeMail{}
		e.srv.deps.Mail = fm
		e.clk.Advance(2 * time.Minute)
		r = e.get("/login")
		if !strings.Contains(r.body, "/forgot") {
			t.Error("forgot link missing")
		}
		r = e.get("/forgot")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.post("/forgot", "email", "")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		r = e.post("/forgot", "email", "nobody@example.com")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if len(fm.sent) != 0 {
			t.Fatal("mail sent for unknown address")
		}
		r = e.post("/forgot", "email", "ANA@example.com")
		e.expect(r, http.StatusOK, "")
		if len(fm.sent) != 1 || fm.sent[0].To != "ana@example.com" || fm.sent[0].Subject == "" {
			t.Fatalf("mail: %+v", fm.sent)
		}
		m := resetRe.FindStringSubmatch(fm.sent[0].Body)
		if m == nil || !strings.Contains(fm.sent[0].Body, e.ts.URL) || !strings.Contains(fm.sent[0].Body, "Ana") {
			t.Fatalf("mail body:\n%s", fm.sent[0].Body)
		}
		link := "/reset/" + m[1]

		fm.err = io.ErrClosedPipe
		e.expect(e.post("/forgot", "email", "ana@example.com"), http.StatusOK, "")
		fm.err = nil
		e.clk.Advance(2 * time.Minute)

		r = e.get("/reset/not-a-token")
		e.expect(r, http.StatusNotFound, "")
		e.noLeaks(r.body)
		e.expect(e.post("/reset/not-a-token", "password", "Another strong one 1", "password_confirm", "Another strong one 1"), http.StatusNotFound, "")
		r = e.get(link)
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		r = e.post(link, "password", "", "password_confirm", "")
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post(link, "password", "short", "password_confirm", "short")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		e.clk.Advance(2 * time.Minute)
		r = e.post(link, "password", "Another strong one 1", "password_confirm", "different")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.clk.Advance(2 * time.Minute)
		e.expect(e.post(link, "password", "Another strong one 1", "password_confirm", "Another strong one 1"), http.StatusSeeOther, "/login")
		r = e.get("/login")
		e.noLeaks(r.body)
		if !strings.Contains(r.body, `class="flash"`) {
			t.Error("flash after reset")
		}
		e.expect(e.get(link), http.StatusNotFound, "")
		e.expect(e.login("ana@example.com", pw), http.StatusUnprocessableEntity, "")
		e.expect(e.login("ana@example.com", "Another strong one 1"), http.StatusSeeOther, "/")
	})
}

type apiResp struct {
	code int
	body map[string]any
	raw  string
}

func (e *env) api(method, path, token, body string) apiResp {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept-Language", e.lang)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := apiResp{code: res.StatusCode, raw: string(raw)}
	if ct := res.Header.Get("Content-Type"); ct != "application/json" {
		e.t.Errorf("content type %q", ct)
	}
	_ = json.Unmarshal(raw, &out.body)
	return out
}

func (e *env) apiExpect(r apiResp, code int, errCode string) {
	e.t.Helper()
	if r.code != code || (errCode != "" && r.body["error"] != errCode) {
		e.t.Fatalf("got %d %s, want %d %q", r.code, r.raw, code, errCode)
	}
	if errCode != "" {
		msg, _ := r.body["message"].(string)
		if msg == "" || strings.Contains(msg, "api.error") {
			e.t.Errorf("message %q", msg)
		}
	}
}

func TestAPITokensAndEndpoints(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		r := e.post("/account/security/tokens", "token_name", "")
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		r = e.post("/account/security/tokens", "token_name", strings.Repeat("x", 61))
		e.expect(r, http.StatusUnprocessableEntity, "")
		r = e.post("/account/security/tokens", "token_name", "Home Assistant")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		m := tokenRe.FindStringSubmatch(r.body)
		if m == nil {
			t.Fatalf("token not shown:\n%s", r.body)
		}
		token := m[1]
		r = e.get("/account/security")
		if !strings.Contains(r.body, "Home Assistant") || strings.Contains(r.body, token) {
			t.Error("token list")
		}

		e.apiExpect(e.api("GET", "/api/v1/me", "", ""), http.StatusUnauthorized, "no_token")
		e.apiExpect(e.api("GET", "/api/v1/me", "wt_nope", ""), http.StatusUnauthorized, "bad_token")
		me := e.api("GET", "/api/v1/me", token, "")
		e.apiExpect(me, http.StatusOK, "")
		if me.body["email"] != "ana@example.com" || me.body["role"] != "admin" {
			t.Errorf("me: %s", me.raw)
		}

		loc := e.createItem(map[string]string{"name": "Tee", "price": "20", "seasons": "summer"}, filePart{"photos", "a.png", pngFile(t, 40, 40)})
		id := strings.TrimPrefix(loc, "/items/")
		list := e.api("GET", "/api/v1/items?q=tee", token, "")
		e.apiExpect(list, http.StatusOK, "")
		if list.body["total"] != float64(1) || list.body["page"] != float64(1) {
			t.Errorf("list: %s", list.raw)
		}
		one := e.api("GET", "/api/v1/items/"+id, token, "")
		e.apiExpect(one, http.StatusOK, "")
		if one.body["name"] != "Tee" || one.body["category"] == "" || one.body["price_cents"] != float64(2000) || !strings.Contains(one.body["photo_url"].(string), "/photos/") {
			t.Errorf("item: %s", one.raw)
		}
		if cs, _ := one.body["colors"].([]any); len(cs) == 0 {
			t.Errorf("auto-detected colours missing: %s", one.raw)
		}
		e.apiExpect(e.api("GET", "/api/v1/items/abc", token, ""), http.StatusNotFound, "not_found")
		e.apiExpect(e.api("GET", "/api/v1/items/999", token, ""), http.StatusNotFound, "not_found")

		e.apiExpect(e.api("POST", "/api/v1/items/"+id+"/wear", token, `{"date":"yesterday"}`), http.StatusBadRequest, "date_format")
		e.apiExpect(e.api("POST", "/api/v1/items/"+id+"/wear", token, `{"date":"2027-01-01"}`), http.StatusBadRequest, "date_future")
		e.apiExpect(e.api("POST", "/api/v1/items/999/wear", token, ""), http.StatusNotFound, "not_found")
		e.apiExpect(e.api("POST", "/api/v1/items/x/wear", token, ""), http.StatusNotFound, "not_found")
		w := e.api("POST", "/api/v1/items/"+id+"/wear", token, "")
		e.apiExpect(w, http.StatusOK, "")
		if w.body["added"] != true || w.body["date"] != "2026-03-01" {
			t.Errorf("wear: %s", w.raw)
		}
		w = e.api("POST", "/api/v1/items/"+id+"/wear", token, `{"date":"2026-03-01"}`)
		if w.body["added"] != false {
			t.Errorf("duplicate wear: %s", w.raw)
		}

		e.apiExpect(e.api("POST", "/api/v1/items/"+id+"/status", token, `{"status":"bogus"}`), http.StatusBadRequest, "status")
		e.apiExpect(e.api("POST", "/api/v1/items/"+id+"/status", token, `nope`), http.StatusBadRequest, "status")
		e.apiExpect(e.api("POST", "/api/v1/items/x/status", token, `{"status":"laundry"}`), http.StatusNotFound, "not_found")
		e.apiExpect(e.api("POST", "/api/v1/items/999/status", token, `{"status":"laundry"}`), http.StatusNotFound, "not_found")
		st := e.api("POST", "/api/v1/items/"+id+"/status", token, `{"status":"laundry"}`)
		e.apiExpect(st, http.StatusOK, "")
		if st.body["status"] != "laundry" {
			t.Errorf("status: %s", st.raw)
		}

		sum := e.api("GET", "/api/v1/summary", token, "")
		e.apiExpect(sum, http.StatusOK, "")
		if sum.body["items"] != float64(1) || sum.body["in_laundry"] != float64(1) || sum.body["worn_last_7_days"] != float64(1) {
			t.Errorf("summary: %s", sum.raw)
		}

		r = e.get("/account/security")
		if e.lang == "en" && !strings.Contains(r.body, "Mar") {
			t.Error("last used not shown")
		}
		revoke := regexp.MustCompile(`/account/security/tokens/(\d+)/revoke`).FindStringSubmatch(r.body)
		if revoke == nil {
			t.Fatal("revoke form missing")
		}
		e.expect(e.post("/account/security/tokens/999/revoke"), http.StatusNotFound, "")
		e.expect(e.post("/account/security/tokens/x/revoke"), http.StatusNotFound, "")
		e.expect(e.post(revoke[0]), http.StatusSeeOther, "/account/security")
		e.apiExpect(e.api("GET", "/api/v1/me", token, ""), http.StatusUnauthorized, "bad_token")
		r = e.get("/account/security")
		e.noLeaks(r.body)
		if strings.Contains(r.body, "Home Assistant") {
			t.Error("revoked token still listed")
		}
	})
}

func TestAPI_inactiveUserAndServerErrors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	r := e.post("/account/security/tokens", "token_name", "t")
	token := tokenRe.FindStringSubmatch(r.body)[1]
	if _, err := e.conn.Exec(`UPDATE users SET active = 0`); err != nil {
		t.Fatal(err)
	}
	e.apiExpect(e.api("GET", "/api/v1/me", token, ""), http.StatusUnauthorized, "bad_token")
	if _, err := e.conn.Exec(`UPDATE users SET active = 1`); err != nil {
		t.Fatal(err)
	}
	e.conn.Close()
	e.apiExpect(e.api("GET", "/api/v1/me", token, ""), http.StatusInternalServerError, "server")
}

func TestPWAAssets(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		r := e.get("/sw.js")
		e.expect(r, http.StatusOK, "")
		if !strings.Contains(r.header.Get("Content-Type"), "javascript") || !strings.Contains(r.body, "wear-queue") {
			t.Errorf("sw: %q\n%s", r.header.Get("Content-Type"), r.body[:min(200, len(r.body))])
		}
		r = e.get("/manifest.json")
		e.expect(r, http.StatusOK, "")
		if r.header.Get("Content-Type") != "application/manifest+json" || !strings.Contains(r.body, `"start_url"`) {
			t.Errorf("manifest: %q", r.header.Get("Content-Type"))
		}
		e.expect(e.get("/static/icon.svg"), http.StatusOK, "")
		e.setup()
		r = e.get("/offline")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if !strings.Contains(r.header.Get("Content-Security-Policy"), "worker-src 'self'") || !strings.Contains(r.body, `rel="manifest"`) {
			t.Error("pwa headers")
		}
		r = e.get("/")
		if !strings.Contains(r.body, `href="/account/security"`) {
			t.Error("security nav link")
		}
	})
}

func TestSettingsCoordsAndWeather(t *testing.T) {
	forLocales(t, func(t *testing.T, e *env) {
		e.setup()
		base := []string{"household_name", "Home", "currency", "EUR", "size_system", "EU", "timezone", "Europe/Dublin", "locale", "en"}
		r := e.post("/admin/settings", append(base, "latitude", "91", "longitude", "0")...)
		e.expect(r, http.StatusUnprocessableEntity, "")
		e.noLeaks(r.body)
		e.expect(e.post("/admin/settings", append(base, "latitude", "53.3", "longitude", "")...), http.StatusUnprocessableEntity, "")
		e.expect(e.post("/admin/settings", append(base, "latitude", "53,35", "longitude", "-6.26")...), http.StatusSeeOther, "/admin/settings")
		r = e.get("/admin/settings")
		if !strings.Contains(r.body, `value="53.3500"`) || !strings.Contains(r.body, `value="-6.2600"`) {
			t.Errorf("coords not saved:\n%s", r.body)
		}

		var calls int
		wx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			calls++
			if !strings.Contains(req.URL.RawQuery, "latitude=53.3500") || !strings.Contains(req.URL.RawQuery, "timezone=Europe/Dublin") {
				t.Errorf("query %s", req.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"daily":{"time":["2026-03-01"],"temperature_2m_max":[6.0],"temperature_2m_min":[-1.0],"precipitation_sum":[4.0]}}`))
		}))
		defer wx.Close()
		c := weather.New(e.clk)
		c.BaseURL = wx.URL
		e.srv.deps.Weather = c

		coat := e.createItem(map[string]string{"name": "Wool coat", "seasons": "winter", "category_id": "23"})
		shorts := e.createItem(map[string]string{"name": "Linen shorts", "seasons": "summer"})
		scarf := e.createItem(map[string]string{"name": "Scarf"})
		for _, o := range [][2]string{{"Winter walk", coat}, {"Beach", shorts}, {"Any", scarf}} {
			e.expect(e.postMultipart("/outfits", map[string]string{"name": o[0], "owner": "1", "occasions": "casual", "item_ids": strings.TrimPrefix(o[1], "/items/")}), http.StatusSeeOther, "")
		}
		r = e.get("/outfits")
		e.expect(r, http.StatusOK, "")
		e.noLeaks(r.body)
		if e.lang == "en" && (!strings.Contains(r.body, "-1° to 6°") || !strings.Contains(r.body, "Winter") || !strings.Contains(r.body, "Rain likely")) {
			t.Errorf("weather hint:\n%s", r.body)
		}
		sug := r.body[strings.Index(r.body, `<ul class="grid">`):]
		sug = sug[:strings.Index(sug, "</ul>")]
		if !strings.Contains(sug, "Winter walk") || !strings.Contains(sug, ">Any<") || strings.Contains(sug, "Beach") {
			t.Errorf("suggestions not filtered by season:\n%s", sug)
		}
		e.get("/outfits")
		if calls != 1 {
			t.Errorf("forecast not cached: %d calls", calls)
		}

		e.clk.Advance(4 * time.Hour)
		wx.Close()
		r = e.get("/outfits")
		e.expect(r, http.StatusOK, "")
		if strings.Contains(r.body, "Rain likely") {
			t.Error("stale hint shown after fetch failure")
		}

		e.expect(e.post("/admin/settings", base...), http.StatusSeeOther, "/admin/settings")
		r = e.get("/admin/settings")
		if strings.Contains(r.body, `value="53.3500"`) {
			t.Error("coords not cleared")
		}
	})
}

func (e *env) drop(table string) {
	e.t.Helper()
	if _, err := e.conn.Exec("DROP TABLE " + table); err != nil {
		e.t.Fatal(err)
	}
}

func TestPhase7_serverErrors(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.srv.deps.Mail = &fakeMail{}
	r := e.post("/account/security/tokens", "token_name", "t")
	token := tokenRe.FindStringSubmatch(r.body)[1]
	loc := e.createItem(map[string]string{"name": "Tee"})
	id := strings.TrimPrefix(loc, "/items/")
	r = e.post("/account/security/totp/begin")
	secret := secretRe.FindStringSubmatch(r.body)[1]
	code, _ := totp.GenerateCode(secret, time.Now())

	e.drop("password_resets")
	e.expect(e.get("/reset/x"), http.StatusInternalServerError, "")
	e.expect(e.post("/reset/x", "password", "Another strong one 1", "password_confirm", "Another strong one 1"), http.StatusInternalServerError, "")
	e.expect(e.post("/forgot", "email", "ana@example.com"), http.StatusInternalServerError, "")

	e.drop("wear_log")
	e.apiExpect(e.api("POST", "/api/v1/items/"+id+"/wear", token, ""), http.StatusInternalServerError, "server")
	e.drop("items")
	e.apiExpect(e.api("GET", "/api/v1/items", token, ""), http.StatusInternalServerError, "server")
	e.apiExpect(e.api("GET", "/api/v1/items/"+id, token, ""), http.StatusInternalServerError, "server")
	e.apiExpect(e.api("GET", "/api/v1/summary", token, ""), http.StatusInternalServerError, "server")
	e.apiExpect(e.api("POST", "/api/v1/items/"+id+"/status", token, `{"status":"laundry"}`), http.StatusInternalServerError, "server")

	e.drop("api_tokens")
	e.clk.Advance(2 * time.Minute)
	e.expect(e.get("/account/security"), http.StatusInternalServerError, "")
	e.expect(e.post("/account/security/tokens", "token_name", "t"), http.StatusInternalServerError, "")
	e.expect(e.post("/account/security/tokens/1/revoke"), http.StatusInternalServerError, "")
	e.apiExpect(e.api("GET", "/api/v1/me", token, ""), http.StatusInternalServerError, "server")

	e.drop("recovery_codes")
	e.expect(e.post("/account/security/totp/confirm", "code", code), http.StatusInternalServerError, "")
	if _, err := e.conn.Exec(`UPDATE users SET totp_secret = ?`, secret); err != nil {
		t.Fatal(err)
	}
	e.expect(e.post("/account/security/recovery"), http.StatusInternalServerError, "")
	e.expect(e.post("/account/security/totp/disable", "password", pw), http.StatusInternalServerError, "")
	e.logout()
	e.expect(e.login("ana@example.com", pw), http.StatusSeeOther, "/login/2fa")
	e.expect(e.post("/login/2fa", "code", "000000"), http.StatusInternalServerError, "")
}
