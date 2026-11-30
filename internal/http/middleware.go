package http

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/susaluj/wardrobe/internal/auth"
)

type ctxKey int

const (
	ctxUser ctxKey = iota
	ctxSession
	ctxCSRF
)

const (
	sessionCookie = "session"
	csrfCookie    = "csrf"
	flashCookie   = "flash"
	csrfField     = "csrf"
	maxFormBytes  = 64 << 10

	maxPhotosPerRequest = 10
)

func currentUser(ctx context.Context) *auth.User {
	u, _ := ctx.Value(ctxUser).(*auth.User)
	return u
}

func currentSession(ctx context.Context) *auth.Session {
	s, _ := ctx.Value(ctxSession).(*auth.Session)
	return s
}

func csrfToken(ctx context.Context) string {
	t, _ := ctx.Value(ctxCSRF).(string)
	return t
}

func userLocale(r *http.Request) string {
	if u := currentUser(r.Context()); u != nil {
		return u.Locale
	}
	return ""
}

func (s *Server) cookie(name, value string, maxAge int, sameSite http.SameSite) *http.Cookie {
	return &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: s.deps.CookieSecure, SameSite: sameSite,
	}
}

// Double-submit CSRF: the token lives in an HttpOnly cookie and is echoed
// into every form by the server; a cross-site POST cannot read it.
func (s *Server) csrf(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ""
		if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) == 43 {
			token = c.Value
		}
		if token == "" {
			raw, _, err := auth.NewToken()
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			token = raw
			http.SetCookie(w, s.cookie(csrfCookie, token, 0, http.SameSiteStrictMode))
		}
		ctx := context.WithValue(r.Context(), ctxCSRF, token)
		r = r.WithContext(ctx)

		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			r.Body = http.MaxBytesReader(w, r.Body, maxPhotosPerRequest*s.deps.Images.MaxBytes+maxFormBytes)
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				s.render(w, r, http.StatusBadRequest, "error", errorData{"error.upload.title", "error.upload.body"})
				return
			}
		} else {
			r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
			if err := r.ParseForm(); err != nil {
				s.render(w, r, http.StatusBadRequest, "error", errorData{"error.csrf.title", "error.csrf.body"})
				return
			}
		}
		if subtle.ConstantTimeCompare([]byte(r.PostFormValue(csrfField)), []byte(token)) != 1 {
			s.render(w, r, http.StatusForbidden, "error", errorData{"error.csrf.title", "error.csrf.body"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		u, sess, err := s.deps.Auth.Authenticate(r.Context(), c.Value)
		if err != nil {
			if !errors.Is(err, auth.ErrNotFound) && !errors.Is(err, auth.ErrInactive) {
				s.serverError(w, r, err)
				return
			}
			http.SetCookie(w, s.cookie(sessionCookie, "", -1, http.SameSiteLaxMode))
			next.ServeHTTP(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), ctxUser, u)
		ctx = context.WithValue(ctx, ctxSession, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, s.cookie(sessionCookie, token, int(s.deps.SessionTTL.Seconds()), http.SameSiteLaxMode))
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, s.cookie(sessionCookie, "", -1, http.SameSiteLaxMode))
}

// Until the first user exists every page is the setup wizard; afterwards
// the wizard is gone for good.
func (s *Server) setupGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		has := s.hasUsers.Load()
		if !has {
			ok, err := s.deps.Auth.HasUsers(r.Context())
			if err != nil {
				s.serverError(w, r, err)
				return
			}
			if ok {
				s.hasUsers.Store(true)
			}
			has = ok
		}
		isSetup := r.URL.Path == "/setup"
		switch {
		case !has && !isSetup:
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
		case has && isSetup:
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r.Context())
		if u == nil {
			next := "/login"
			if r.Method == http.MethodGet && r.URL.Path != "/" {
				next += "?next=" + r.URL.EscapedPath()
			}
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		if u.MustChangePassword && r.URL.Path != "/account/password" && r.URL.Path != "/logout" {
			http.Redirect(w, r, "/account/password", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !currentUser(r.Context()).IsAdmin() {
			s.forbidden(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) rateLimit(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !s.deps.Limiter.Allow(scope + ":" + clientIP(r)) {
				s.render(w, r, http.StatusTooManyRequests, "error", errorData{"error.rate_limited.title", "error.rate_limited.body"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func clientIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	return strings.Trim(host, "[]")
}

// safeNext accepts only same-origin absolute paths for post-login redirects.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") {
		return "/"
	}
	if len(next) > 1 && (next[1] == '/' || next[1] == '\\') {
		return "/"
	}
	if strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	return next
}

//i18n:keys flash.saved flash.password_changed flash.session_revoked flash.sessions_revoked flash.invite_revoked flash.role_updated flash.user_deactivated flash.user_reactivated flash.logged_out flash.welcome flash.error.last_admin flash.error.self flash.error.not_found
func (s *Server) setFlash(w http.ResponseWriter, key string) {
	http.SetCookie(w, s.cookie(flashCookie, key, 60, http.SameSiteStrictMode))
}

func (s *Server) takeFlash(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(flashCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	http.SetCookie(w, s.cookie(flashCookie, "", -1, http.SameSiteStrictMode))
	if !strings.HasPrefix(c.Value, "flash.") {
		return ""
	}
	for _, k := range s.deps.Bundle.Keys() {
		if k == c.Value {
			return k
		}
	}
	return ""
}
