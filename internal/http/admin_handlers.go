package http

import (
	"bytes"
	"encoding/base64"
	"errors"
	"html/template"
	"io"
	"net/http"

	"github.com/yeqown/go-qrcode/v2"
	"github.com/yeqown/go-qrcode/writer/standard"

	"github.com/susaluj/wardrobe/internal/auth"
)

type usersData struct {
	Users   []auth.User
	Invites []auth.Invite
	Form    form
	Roles   []auth.Role
	Self    int64
}

//i18n:keys role.admin role.member
var roles = []auth.Role{auth.RoleMember, auth.RoleAdmin}

func (s *Server) usersPage(w http.ResponseWriter, r *http.Request, status int, f form) {
	users, err := s.deps.Auth.Users(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	invites, err := s.deps.Auth.PendingInvites(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, "users", usersData{Users: users, Invites: invites, Form: f, Roles: roles, Self: currentUser(r.Context()).ID})
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	s.usersPage(w, r, http.StatusOK, form{Values: map[string]string{"role": string(auth.RoleMember)}, Errors: map[string]string{}})
}

type inviteCreatedData struct {
	Invite *auth.Invite
	URL    string
	QR     template.URL
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	f := newForm(r, "name", "role")
	requireFields(&f, "name")
	role := auth.Role(f.Value("role"))
	if !role.Valid() {
		f.fail("role", "form.error.required")
	}
	if f.HasErrors() {
		s.usersPage(w, r, http.StatusUnprocessableEntity, f)
		return
	}
	token, inv, err := s.deps.Auth.CreateInvite(r.Context(), currentUser(r.Context()).ID, f.Value("name"), role)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	url := s.absoluteURL(r, "/join/"+token)
	qr, err := qrDataURI(url)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "invite_created", inviteCreatedData{Invite: inv, URL: url, QR: qr})
}

func (s *Server) absoluteURL(r *http.Request, path string) string {
	if s.deps.BaseURL != "" {
		return s.deps.BaseURL + path
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + path
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

func qrDataURI(content string) (template.URL, error) {
	code, err := qrcode.New(content)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	wr := standard.NewWithWriter(nopCloser{&buf}, standard.WithQRWidth(8), standard.WithBorderWidth(16))
	if err := code.Save(wr); err != nil {
		return "", err
	}
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())), nil
}

func (s *Server) handleRevokeInvite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Auth.RevokeInvite(r.Context(), id)
	switch {
	case errors.Is(err, auth.ErrNotFound):
		s.setFlash(w, "flash.error.not_found")
	case err != nil:
		s.serverError(w, r, err)
		return
	default:
		s.setFlash(w, "flash.invite_revoked")
	}
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

func (s *Server) handleSetRole(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	err := s.deps.Auth.SetRole(r.Context(), currentUser(r.Context()).ID, id, auth.Role(r.PostFormValue("role")))
	s.adminOutcome(w, r, err, "flash.role_updated")
}

func (s *Server) handleSetActive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	active := r.PostFormValue("active") == "1"
	err := s.deps.Auth.SetActive(r.Context(), currentUser(r.Context()).ID, id, active)
	key := "flash.user_deactivated"
	if active {
		key = "flash.user_reactivated"
	}
	s.adminOutcome(w, r, err, key)
}

type passwordResetData struct {
	User     *auth.User
	Password string
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.handleNotFound(w, r)
		return
	}
	temp, err := s.deps.Auth.ResetPassword(r.Context(), currentUser(r.Context()).ID, id)
	if err != nil {
		s.adminOutcome(w, r, err, "")
		return
	}
	u, err := s.deps.Auth.UserByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "password_reset", passwordResetData{User: u, Password: temp})
}

func (s *Server) adminOutcome(w http.ResponseWriter, r *http.Request, err error, okKey string) {
	switch {
	case errors.Is(err, auth.ErrLastAdmin):
		s.setFlash(w, "flash.error.last_admin")
	case errors.Is(err, auth.ErrSelf):
		s.setFlash(w, "flash.error.self")
	case errors.Is(err, auth.ErrNotFound), errors.Is(err, auth.ErrInvalidRole):
		s.setFlash(w, "flash.error.not_found")
	case err != nil:
		s.serverError(w, r, err)
		return
	default:
		s.setFlash(w, okKey)
	}
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}
