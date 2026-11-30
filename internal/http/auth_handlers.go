package http

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/text/language"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/i18n"
)

type form struct {
	Values map[string]string
	Errors map[string]string
}

func newForm(r *http.Request, fields ...string) form {
	f := form{Values: map[string]string{}, Errors: map[string]string{}}
	for _, name := range fields {
		f.Values[name] = strings.TrimSpace(r.PostFormValue(name))
	}
	return f
}

func (f form) Error(field string) string { return f.Errors[field] }
func (f form) Value(field string) string { return f.Values[field] }
func (f form) HasErrors() bool           { return len(f.Errors) > 0 }

func (f *form) fail(field, key string) {
	if _, dup := f.Errors[field]; !dup {
		f.Errors[field] = key
	}
}

var (
	sizeSystems = []string{"EU", "UK", "US", "IT", "FR", "JP"}
	currencyRE  = regexp.MustCompile(`^[A-Z]{3}$`)
)

type setupData struct {
	Form        form
	SizeSystems []string
	Timezones   []string
	Locales     []string
}

var commonTimezones = []string{
	"UTC", "Europe/Dublin", "Europe/London", "Europe/Berlin", "Europe/Paris", "Europe/Madrid", "Europe/Rome",
	"Europe/Amsterdam", "Europe/Stockholm", "Europe/Warsaw", "Europe/Athens", "Europe/Istanbul", "Europe/Moscow",
	"Asia/Kolkata", "Asia/Dubai", "Asia/Singapore", "Asia/Hong_Kong", "Asia/Tokyo", "Asia/Seoul", "Asia/Shanghai",
	"Australia/Sydney", "Pacific/Auckland", "America/Sao_Paulo", "America/New_York", "America/Chicago",
	"America/Denver", "America/Los_Angeles", "America/Toronto", "America/Mexico_City", "Africa/Johannesburg",
}

func (s *Server) supportedLocales() []string {
	var out []string
	for _, t := range s.deps.Bundle.Tags() {
		if t != i18n.PseudoLocale {
			out = append(out, t.String())
		}
	}
	return out
}

func (s *Server) validLocale(code string) bool {
	tag, err := language.Parse(code)
	if err != nil {
		return false
	}
	for _, t := range s.deps.Bundle.Tags() {
		if t == tag {
			return true
		}
	}
	return false
}

func (s *Server) setupPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	s.render(w, r, status, "setup", setupData{Form: f, SizeSystems: sizeSystems, Timezones: commonTimezones, Locales: s.supportedLocales()})
}

func (s *Server) handleSetupForm(w http.ResponseWriter, r *http.Request) {
	f := form{Values: map[string]string{"currency": "EUR", "size_system": "EU", "timezone": "UTC", "locale": s.deps.DefaultLocale.String()}, Errors: map[string]string{}}
	s.setupPage(w, r, http.StatusOK, f)
}

//i18n:keys form.error.required form.error.currency form.error.size_system form.error.timezone form.error.locale form.error.email form.error.email_taken form.error.password_weak form.error.password_mismatch form.error.invalid_credentials form.error.locked form.error.wrong_password
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "household_name", "currency", "size_system", "timezone", "locale", "admin_name", "email", "password", "password_confirm")
	requireFields(&f, "household_name", "admin_name", "email", "password")
	if !currencyRE.MatchString(f.Value("currency")) {
		f.fail("currency", "form.error.currency")
	}
	if !contains(sizeSystems, f.Value("size_system")) {
		f.fail("size_system", "form.error.size_system")
	}
	if _, err := time.LoadLocation(f.Value("timezone")); err != nil || f.Value("timezone") == "" {
		f.fail("timezone", "form.error.timezone")
	}
	if !s.validLocale(f.Value("locale")) {
		f.fail("locale", "form.error.locale")
	}
	validateEmail(&f)
	validatePasswordPair(&f, r)
	if f.HasErrors() {
		s.setupPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}

	u, err := s.deps.Auth.Setup(r.Context(), auth.SetupInput{
		HouseholdName: f.Value("household_name"), Currency: f.Value("currency"), SizeSystem: f.Value("size_system"),
		Locale: f.Value("locale"), Timezone: f.Value("timezone"),
		AdminName: f.Value("admin_name"), AdminEmail: f.Value("email"), AdminPassword: r.PostFormValue("password"),
	})
	switch {
	case errors.Is(err, auth.ErrInvalidEmail):
		f.fail("email", "form.error.email")
	case errors.Is(err, auth.ErrWeakPassword):
		f.fail("password", "form.error.password_weak")
	case errors.Is(err, auth.ErrSetupDone):
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if f.HasErrors() {
		s.setupPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	s.hasUsers.Store(true)
	s.refreshHousehold()
	_, token, err := s.deps.Auth.Login(r.Context(), u.Email, r.PostFormValue("password"), r.UserAgent(), clientIP(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setSessionCookie(w, token)
	s.setFlash(w, "flash.welcome")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type loginData struct {
	Form   form
	Next   string
	Forgot bool
}

func (s *Server) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	if currentUser(r.Context()) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "login", loginData{Form: newForm(r), Next: safeNext(r.URL.Query().Get("next")), Forgot: s.deps.Mail != nil})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "email")
	next := safeNext(r.PostFormValue("next"))
	u, err := s.deps.Auth.LoginStart(r.Context(), f.Value("email"), r.PostFormValue("password"))
	switch {
	case errors.Is(err, auth.ErrTOTPRequired):
		s.startPending(w, r, u)
		return
	case errors.Is(err, auth.ErrInvalidCredentials):
		f.fail("password", "form.error.invalid_credentials")
	case errors.Is(err, auth.ErrLocked):
		f.fail("password", "form.error.locked")
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if f.HasErrors() {
		s.render(w, r, http.StatusUnprocessableEntity, "login", loginData{Form: f, Next: next, Forgot: s.deps.Mail != nil})
		return
	}
	token, err := s.deps.Auth.LoginFinish(r.Context(), u.ID, r.UserAgent(), clientIP(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.deps.Limiter.Reset("login:" + clientIP(r))
	s.setSessionCookie(w, token)
	if u.MustChangePassword {
		next = "/account/password"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.deps.Auth.Logout(r.Context(), c.Value); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.clearSessionCookie(w)
	s.setFlash(w, "flash.logged_out")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

type joinData struct {
	Form   form
	Invite *auth.Invite
	Token  string
}

//i18n:keys error.invite_invalid.title error.invite_invalid.body
func (s *Server) handleJoinForm(w http.ResponseWriter, r *http.Request) {
	inv, err := s.deps.Auth.InviteByToken(r.Context(), chi.URLParam(r, "token"))
	if errors.Is(err, auth.ErrInviteInvalid) {
		s.render(w, r, http.StatusNotFound, "error", errorData{"error.invite_invalid.title", "error.invite_invalid.body"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "join", joinData{Form: newForm(r), Invite: inv, Token: chi.URLParam(r, "token")})
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	inv, err := s.deps.Auth.InviteByToken(r.Context(), token)
	if errors.Is(err, auth.ErrInviteInvalid) {
		s.render(w, r, http.StatusNotFound, "error", errorData{"error.invite_invalid.title", "error.invite_invalid.body"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f := newForm(r, "email", "password", "password_confirm")
	requireFields(&f, "email", "password")
	validateEmail(&f)
	validatePasswordPair(&f, r)
	if !f.HasErrors() {
		_, sessionToken, err := s.deps.Auth.AcceptInvite(r.Context(), token, f.Value("email"), r.PostFormValue("password"), r.UserAgent(), clientIP(r))
		switch {
		case errors.Is(err, auth.ErrInvalidEmail):
			f.fail("email", "form.error.email")
		case errors.Is(err, auth.ErrEmailTaken):
			f.fail("email", "form.error.email_taken")
		case errors.Is(err, auth.ErrWeakPassword):
			f.fail("password", "form.error.password_weak")
		case errors.Is(err, auth.ErrInviteInvalid):
			s.render(w, r, http.StatusNotFound, "error", errorData{"error.invite_invalid.title", "error.invite_invalid.body"})
			return
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			s.deps.Limiter.Reset("join:" + clientIP(r))
			s.record(r, "create", "user", inv.ID, inv.Name)
			s.setSessionCookie(w, sessionToken)
			s.setFlash(w, "flash.welcome")
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}
	s.render(w, r, http.StatusUnprocessableEntity, "join", joinData{Form: f, Invite: inv, Token: token})
}

func requireFields(f *form, fields ...string) {
	for _, name := range fields {
		if f.Value(name) == "" {
			f.fail(name, "form.error.required")
		}
	}
}

func validateEmail(f *form) {
	if f.Value("email") == "" {
		return
	}
	if _, err := auth.NormalizeEmail(f.Value("email")); err != nil {
		f.fail("email", "form.error.email")
	}
}

func validatePasswordPair(f *form, r *http.Request) {
	pw := r.PostFormValue("password")
	if pw == "" {
		return
	}
	if err := auth.ValidatePassword(pw); err != nil {
		f.fail("password", "form.error.password_weak")
	}
	if pw != r.PostFormValue("password_confirm") {
		f.fail("password_confirm", "form.error.password_mismatch")
	}
	delete(f.Values, "password")
	delete(f.Values, "password_confirm")
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
