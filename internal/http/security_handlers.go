package http

import (
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/auth"
	"github.com/susaluj/wardrobe/internal/mail"
)

const (
	pendingCookie    = "pending2fa"
	totpSetupCookie  = "totpsetup"
	pendingTTL       = 5 * time.Minute
	pendingSeparator = "."
)

// Two-factor login: LoginStart succeeded on the password, so we park the
// user id in a short-lived signed-by-random-token cookie and ask for a code.
func (s *Server) startPending(w http.ResponseWriter, r *http.Request, u *auth.User) {
	raw, _, err := auth.NewToken()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.pending.Store(raw, pendingLogin{userID: u.ID, expires: s.deps.Clock.Now().Add(pendingTTL)})
	http.SetCookie(w, s.cookie(pendingCookie, raw, int(pendingTTL.Seconds()), http.SameSiteStrictMode))
	http.Redirect(w, r, "/login/2fa", http.StatusSeeOther)
}

type pendingLogin struct {
	userID  int64
	expires time.Time
}

func (s *Server) takePending(r *http.Request) (int64, string, bool) {
	c, err := r.Cookie(pendingCookie)
	if err != nil || c.Value == "" {
		return 0, "", false
	}
	v, ok := s.pending.Load(c.Value)
	if !ok {
		return 0, "", false
	}
	p := v.(pendingLogin)
	if s.deps.Clock.Now().After(p.expires) {
		s.pending.Delete(c.Value)
		return 0, "", false
	}
	return p.userID, c.Value, true
}

type twoFactorData struct {
	Form form
	Next string
}

//i18n:keys form.error.totp form.error.totp_required
func (s *Server) handleTwoFactorForm(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.takePending(r); !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, "twofactor", twoFactorData{Form: newForm(r), Next: safeNext(r.URL.Query().Get("next"))})
}

func (s *Server) handleTwoFactor(w http.ResponseWriter, r *http.Request) {
	userID, key, ok := s.takePending(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	f := newForm(r, "code")
	next := safeNext(r.PostFormValue("next"))
	if f.Value("code") == "" {
		f.fail("code", "form.error.totp_required")
	} else {
		err := s.deps.Auth.VerifySecondFactor(r.Context(), userID, f.Value("code"))
		switch {
		case errors.Is(err, auth.ErrTOTPInvalid):
			f.fail("code", "form.error.totp")
		case errors.Is(err, auth.ErrLocked):
			s.pending.Delete(key)
			http.SetCookie(w, s.cookie(pendingCookie, "", -1, http.SameSiteStrictMode))
			f2 := newForm(r)
			f2.fail("password", "form.error.locked")
			s.render(w, r, http.StatusUnprocessableEntity, "login", loginData{Form: f2, Next: next})
			return
		case err != nil:
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.render(w, r, http.StatusUnprocessableEntity, "twofactor", twoFactorData{Form: f, Next: next})
		return
	}
	s.pending.Delete(key)
	http.SetCookie(w, s.cookie(pendingCookie, "", -1, http.SameSiteStrictMode))
	token, err := s.deps.Auth.LoginFinish(r.Context(), userID, r.UserAgent(), clientIP(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.deps.Limiter.Reset("login:" + clientIP(r))
	s.setSessionCookie(w, token)
	u, _ := s.deps.Auth.UserByID(r.Context(), userID)
	if u != nil && u.MustChangePassword {
		next = "/account/password"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

type securityData struct {
	Enabled   bool
	CodesLeft int
	Secret    string
	OTPURL    string
	QR        template.URL
	Codes     []string
	Form      form
	Tokens    []auth.APIToken
	NewToken  string
}

//i18n:keys flash.totp_enabled flash.totp_disabled flash.codes_regenerated flash.token_created flash.token_revoked
func (s *Server) securityPage(w http.ResponseWriter, r *http.Request, status int, d securityData) {
	u := currentUser(r.Context())
	d.Enabled = u.TOTPSecret != ""
	var err error
	if d.CodesLeft, err = s.deps.Auth.RecoveryCodesLeft(r.Context(), u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Tokens, err = s.deps.Auth.APITokens(r.Context(), u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Form.Values == nil {
		d.Form = form{Values: map[string]string{}, Errors: map[string]string{}}
	}
	s.render(w, r, status, "security", d)
}

func (s *Server) handleSecurity(w http.ResponseWriter, r *http.Request) {
	s.securityPage(w, r, http.StatusOK, securityData{})
}

func (s *Server) handleTOTPBegin(w http.ResponseWriter, r *http.Request) {
	secret, otpURL, err := s.deps.Auth.BeginTOTP(r.Context(), currentUser(r.Context()).ID)
	switch {
	case errors.Is(err, auth.ErrTOTPEnabled):
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	qr, err := qrDataURI(otpURL)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	http.SetCookie(w, s.cookie(totpSetupCookie, secret, int(pendingTTL.Seconds())*2, http.SameSiteStrictMode))
	s.securityPage(w, r, http.StatusOK, securityData{Secret: secret, OTPURL: otpURL, QR: qr})
}

func (s *Server) handleTOTPConfirm(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(totpSetupCookie)
	if err != nil || c.Value == "" {
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	}
	f := newForm(r, "code")
	codes, err := s.deps.Auth.ConfirmTOTP(r.Context(), currentUser(r.Context()).ID, c.Value, f.Value("code"))
	switch {
	case errors.Is(err, auth.ErrTOTPInvalid):
		f.fail("code", "form.error.totp")
		qr, _ := qrDataURI("otpauth://totp/" + auth.Issuer + ":" + currentUser(r.Context()).Email + "?secret=" + c.Value + "&issuer=" + auth.Issuer)
		s.securityPage(w, r, http.StatusUnprocessableEntity, securityData{Secret: c.Value, QR: qr, Form: f})
		return
	case errors.Is(err, auth.ErrTOTPEnabled):
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	http.SetCookie(w, s.cookie(totpSetupCookie, "", -1, http.SameSiteStrictMode))
	s.record(r, "update", "user", currentUser(r.Context()).ID, "2fa on")
	s.setFlash(w, "flash.totp_enabled")
	s.securityPage(w, r, http.StatusOK, securityData{Codes: codes})
}

func (s *Server) handleTOTPDisable(w http.ResponseWriter, r *http.Request) {
	f := newForm(r)
	err := s.deps.Auth.DisableTOTP(r.Context(), currentUser(r.Context()).ID, r.PostFormValue("password"))
	switch {
	case errors.Is(err, auth.ErrWrongPassword):
		f.fail("password", "form.error.wrong_password")
		s.securityPage(w, r, http.StatusUnprocessableEntity, securityData{Form: f})
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.record(r, "update", "user", currentUser(r.Context()).ID, "2fa off")
	s.setFlash(w, "flash.totp_disabled")
	http.Redirect(w, r, "/account/security", http.StatusSeeOther)
}

func (s *Server) handleRecoveryRegenerate(w http.ResponseWriter, r *http.Request) {
	codes, err := s.deps.Auth.RegenerateRecoveryCodes(r.Context(), currentUser(r.Context()).ID)
	switch {
	case errors.Is(err, auth.ErrNotFound):
		http.Redirect(w, r, "/account/security", http.StatusSeeOther)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.codes_regenerated")
	s.securityPage(w, r, http.StatusOK, securityData{Codes: codes})
}

func (s *Server) handleTokenCreate(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "token_name")
	requireFields(&f, "token_name")
	if f.HasErrors() {
		s.securityPage(w, r, http.StatusUnprocessableEntity, securityData{Form: f})
		return
	}
	raw, tok, err := s.deps.Auth.CreateAPIToken(r.Context(), currentUser(r.Context()).ID, f.Value("token_name"))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidInput) {
			f.fail("token_name", "form.error.required")
			s.securityPage(w, r, http.StatusUnprocessableEntity, securityData{Form: f})
			return
		}
		s.serverError(w, r, err)
		return
	}
	s.record(r, "create", "user", currentUser(r.Context()).ID, "token "+tok.Name)
	s.setFlash(w, "flash.token_created")
	s.securityPage(w, r, http.StatusOK, securityData{NewToken: raw})
}

func (s *Server) handleTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.handleNotFound(w, r)
		return
	}
	err = s.deps.Auth.RevokeAPIToken(r.Context(), currentUser(r.Context()).ID, id)
	switch {
	case errors.Is(err, auth.ErrNotFound):
		s.handleNotFound(w, r)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.token_revoked")
	http.Redirect(w, r, "/account/security", http.StatusSeeOther)
}

type forgotData struct {
	Form    form
	Sent    bool
	Enabled bool
}

//i18n:keys reset.mail.subject reset.mail.body flash.reset_done
func (s *Server) handleForgotForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "forgot", forgotData{Form: newForm(r), Enabled: s.deps.Mail != nil})
}

// handleForgot always shows the same confirmation so the page cannot be
// used to probe which emails exist.
func (s *Server) handleForgot(w http.ResponseWriter, r *http.Request) {
	if s.deps.Mail == nil {
		s.handleNotFound(w, r)
		return
	}
	f := newForm(r, "email")
	requireFields(&f, "email")
	if f.HasErrors() {
		s.render(w, r, http.StatusUnprocessableEntity, "forgot", forgotData{Form: f, Enabled: true})
		return
	}
	u, raw, err := s.deps.Auth.CreateReset(r.Context(), f.Value("email"))
	if err == nil {
		loc := s.deps.Bundle.Localizer(s.deps.Bundle.Match(u.Locale, r.Header.Get("Accept-Language"), s.householdLocale().String()))
		link := s.absoluteURL(r, "/reset/"+raw)
		msg := mail.Message{To: u.Email, Subject: loc.T("reset.mail.subject"), Body: loc.T("reset.mail.body", map[string]any{"name": u.Name, "link": link, "hours": int(auth.ResetTokenTTL.Hours())})}
		if err := s.deps.Mail.Send(r.Context(), msg); err != nil {
			s.deps.Log.ErrorContext(r.Context(), "reset mail", "err", err)
		}
	} else if !errors.Is(err, auth.ErrNotFound) {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "forgot", forgotData{Form: newForm(r), Sent: true, Enabled: true})
}

type resetData struct {
	Form  form
	Token string
}

//i18n:keys error.reset_invalid.title error.reset_invalid.body
func (s *Server) handleResetForm(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if _, err := s.deps.Auth.ResetByToken(r.Context(), token); err != nil {
		if errors.Is(err, auth.ErrResetInvalid) {
			s.render(w, r, http.StatusNotFound, "error", errorData{"error.reset_invalid.title", "error.reset_invalid.body"})
			return
		}
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "reset", resetData{Form: newForm(r), Token: token})
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	f := newForm(r)
	if r.PostFormValue("password") == "" {
		f.fail("password", "form.error.required")
	}
	validatePasswordPair(&f, r)
	if !f.HasErrors() {
		_, err := s.deps.Auth.CompleteReset(r.Context(), token, r.PostFormValue("password"))
		switch {
		case errors.Is(err, auth.ErrResetInvalid):
			s.render(w, r, http.StatusNotFound, "error", errorData{"error.reset_invalid.title", "error.reset_invalid.body"})
			return
		case errors.Is(err, auth.ErrWeakPassword):
			f.fail("password", "form.error.password_weak")
		case err != nil:
			s.serverError(w, r, err)
			return
		}
	}
	if f.HasErrors() {
		s.render(w, r, http.StatusUnprocessableEntity, "reset", resetData{Form: f, Token: token})
		return
	}
	s.setFlash(w, "flash.reset_done")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
