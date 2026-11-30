package http

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/susaluj/wardrobe/internal/auth"
)

type accountData struct {
	Form    form
	Locales []string
}

func (s *Server) handleAccountForm(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	f := form{Values: map[string]string{"name": u.Name, "locale": u.Locale}, Errors: map[string]string{}}
	s.render(w, r, http.StatusOK, "account", accountData{Form: f, Locales: s.supportedLocales()})
}

func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	f := newForm(r, "name", "locale")
	requireFields(&f, "name")
	if f.Value("locale") != "" && !s.validLocale(f.Value("locale")) {
		f.fail("locale", "form.error.locale")
	}
	if f.HasErrors() {
		s.render(w, r, http.StatusUnprocessableEntity, "account", accountData{Form: f, Locales: s.supportedLocales()})
		return
	}
	if err := s.deps.Auth.UpdateProfile(r.Context(), u.ID, f.Value("name"), f.Value("locale")); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.saved")
	http.Redirect(w, r, "/account", http.StatusSeeOther)
}

type passwordData struct {
	Form   form
	Forced bool
}

func (s *Server) handlePasswordForm(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "password", passwordData{Form: newForm(r), Forced: currentUser(r.Context()).MustChangePassword})
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	f := newForm(r)
	if r.PostFormValue("current") == "" {
		f.fail("current", "form.error.required")
	}
	if r.PostFormValue("password") == "" {
		f.fail("password", "form.error.required")
	}
	validatePasswordPair(&f, r)
	if !f.HasErrors() {
		err := s.deps.Auth.ChangePassword(r.Context(), u.ID, currentSession(r.Context()).ID, r.PostFormValue("current"), r.PostFormValue("password"))
		switch {
		case errors.Is(err, auth.ErrWrongPassword):
			f.fail("current", "form.error.wrong_password")
		case errors.Is(err, auth.ErrWeakPassword):
			f.fail("password", "form.error.password_weak")
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			s.setFlash(w, "flash.password_changed")
			http.Redirect(w, r, "/account", http.StatusSeeOther)
			return
		}
	}
	s.render(w, r, http.StatusUnprocessableEntity, "password", passwordData{Form: f, Forced: u.MustChangePassword})
}

type sessionsData struct {
	Sessions  []auth.Session
	CurrentID int64
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Auth.Sessions(r.Context(), currentUser(r.Context()).ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "sessions", sessionsData{Sessions: list, CurrentID: currentSession(r.Context()).ID})
}

func (s *Server) handleRevokeSession(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	if err := s.deps.Auth.RevokeSession(r.Context(), currentUser(r.Context()).ID, id); err != nil {
		s.serverError(w, r, err)
		return
	}
	if id == currentSession(r.Context()).ID {
		s.clearSessionCookie(w)
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.setFlash(w, "flash.session_revoked")
	http.Redirect(w, r, "/account/sessions", http.StatusSeeOther)
}

func (s *Server) handleRevokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Auth.RevokeOtherSessions(r.Context(), currentUser(r.Context()).ID, currentSession(r.Context()).ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.setFlash(w, "flash.sessions_revoked")
	http.Redirect(w, r, "/account/sessions", http.StatusSeeOther)
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}
