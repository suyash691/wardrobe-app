package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
	"github.com/susaluj/wardrobe/internal/db"
)

var t0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

const pw = "correct horse battery"

func newService(t *testing.T) (*Service, *clock.Fake, *sql.DB) {
	t.Helper()
	conn, err := db.OpenAndMigrate(context.Background(), db.MemoryDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	clk := clock.NewFake(t0)
	return NewService(conn, clk), clk, conn
}

func setupAdmin(t *testing.T, s *Service) *User {
	t.Helper()
	u, err := s.Setup(context.Background(), SetupInput{
		HouseholdName: "Home", Currency: "EUR", SizeSystem: "EU", Locale: "en", Timezone: "Europe/Dublin",
		AdminName: "Ana", AdminEmail: "Ana@Example.com", AdminPassword: pw,
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func invite(t *testing.T, s *Service, admin *User, name string, role Role) (string, *User) {
	t.Helper()
	ctx := context.Background()
	raw, _, err := s.CreateInvite(ctx, admin.ID, name, role)
	if err != nil {
		t.Fatal(err)
	}
	u, token, err := s.AcceptInvite(ctx, raw, strings.ToLower(name)+"@example.com", pw, "ua", "ip")
	if err != nil {
		t.Fatal(err)
	}
	return token, u
}

func TestSetup(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()

	has, err := s.HasUsers(ctx)
	if err != nil || has {
		t.Fatalf("HasUsers before setup = %v, %v", has, err)
	}
	if _, err := s.Household(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Household before setup: %v", err)
	}

	u := setupAdmin(t, s)
	if u.ID == 0 || u.Email != "ana@example.com" || u.Role != RoleAdmin || !u.Active || u.Locale != "" {
		t.Errorf("admin = %+v", u)
	}
	has, _ = s.HasUsers(ctx)
	if !has {
		t.Error("HasUsers after setup = false")
	}
	h, err := s.Household(ctx)
	if err != nil || h.Name != "Home" || h.Timezone != "Europe/Dublin" || !h.CreatedAt.Equal(t0) {
		t.Errorf("household = %+v, %v", h, err)
	}

	_, err = s.Setup(ctx, SetupInput{AdminEmail: "b@example.com", AdminPassword: pw})
	if !errors.Is(err, ErrSetupDone) {
		t.Errorf("second setup: %v", err)
	}
}

func TestSetup_validation(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	if _, err := s.Setup(ctx, SetupInput{AdminEmail: "nope", AdminPassword: pw}); !errors.Is(err, ErrInvalidEmail) {
		t.Errorf("bad email: %v", err)
	}
	if _, err := s.Setup(ctx, SetupInput{AdminEmail: "a@example.com", AdminPassword: "short"}); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("weak password: %v", err)
	}
	if has, _ := s.HasUsers(ctx); has {
		t.Error("failed setup created a user")
	}
}

func TestLogin(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)

	u, token, err := s.Login(ctx, " ANA@example.com ", pw, "Mozilla", "10.0.0.1")
	if err != nil || u.ID != admin.ID || token == "" {
		t.Fatalf("login: %v", err)
	}

	got, sess, err := s.Authenticate(ctx, token)
	if err != nil || got.ID != admin.ID || sess.UserAgent != "Mozilla" || sess.IP != "10.0.0.1" {
		t.Fatalf("authenticate: %+v %v", sess, err)
	}
	if !sess.ExpiresAt.Equal(t0.Add(DefaultSessionTTL)) {
		t.Errorf("expires = %v", sess.ExpiresAt)
	}

	cases := map[string]struct {
		email, pw string
		want      error
	}{
		"wrong password": {"ana@example.com", "wrong password here", ErrInvalidCredentials},
		"unknown email":  {"zed@example.com", pw, ErrInvalidCredentials},
		"bad email":      {"not-an-email", pw, ErrInvalidCredentials},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := s.Login(ctx, tc.email, tc.pw, "", ""); !errors.Is(err, tc.want) {
				t.Errorf("got %v, want %v", err, tc.want)
			}
		})
	}

	clk.Advance(time.Minute)
	u, _, err = s.Login(ctx, "ana@example.com", pw, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if u.FailedLogins != 0 {
		t.Errorf("failed logins not reset: %d", u.FailedLogins)
	}
}

func TestLogin_lockout(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	setupAdmin(t, s)
	s.MaxFailed = 3

	for i := 0; i < 2; i++ {
		if _, _, err := s.Login(ctx, "ana@example.com", "wrong password", "", ""); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, _, err := s.Login(ctx, "ana@example.com", "wrong password", "", ""); !errors.Is(err, ErrLocked) {
		t.Fatalf("third failure should lock: %v", err)
	}
	if _, _, err := s.Login(ctx, "ana@example.com", pw, "", ""); !errors.Is(err, ErrLocked) {
		t.Fatalf("correct password while locked: %v", err)
	}
	clk.Advance(DefaultLockout - time.Second)
	if _, _, err := s.Login(ctx, "ana@example.com", pw, "", ""); !errors.Is(err, ErrLocked) {
		t.Fatalf("still locked expected: %v", err)
	}
	clk.Advance(2 * time.Second)
	u, _, err := s.Login(ctx, "ana@example.com", pw, "", "")
	if err != nil {
		t.Fatalf("after lockout: %v", err)
	}
	u, _ = s.UserByID(ctx, u.ID)
	if u.LockedUntil != nil || u.FailedLogins != 0 {
		t.Errorf("lock not cleared: %+v", u)
	}
}

func TestLogin_inactiveUser(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	token, bo := invite(t, s, admin, "Bo", RoleMember)

	if err := s.SetActive(ctx, admin.ID, bo.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "bo@example.com", pw, "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("inactive login: %v", err)
	}
	if _, _, err := s.Authenticate(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Errorf("session should be gone after deactivation: %v", err)
	}
	if err := s.SetActive(ctx, admin.ID, bo.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "bo@example.com", pw, "", ""); err != nil {
		t.Errorf("reactivated login: %v", err)
	}
}

func TestAuthenticate_inactiveWithLiveSession(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	token, bo := invite(t, s, admin, "Bo", RoleMember)
	if _, err := conn.ExecContext(ctx, `UPDATE users SET active = 0 WHERE id = ?`, bo.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, token); !errors.Is(err, ErrInactive) {
		t.Errorf("got %v", err)
	}
	if _, _, err := s.Authenticate(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Errorf("sessions should be deleted: %v", err)
	}
}

func TestSessions_slidingExpiryAndRevocation(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	s.SessionTTL = 2 * time.Hour

	_, tokenA, _ := s.Login(ctx, "ana@example.com", pw, "phone", "")
	clk.Advance(time.Minute)
	_, tokenB, _ := s.Login(ctx, "ana@example.com", pw, "laptop", "")

	_, sessA, err := s.Authenticate(ctx, tokenA)
	if err != nil {
		t.Fatal(err)
	}
	if !sessA.LastSeenAt.Equal(t0) {
		t.Errorf("touched too early: %v", sessA.LastSeenAt)
	}

	clk.Advance(sessionTouchInterval)
	_, sessA, _ = s.Authenticate(ctx, tokenA)
	if !sessA.LastSeenAt.Equal(clk.Now()) || !sessA.ExpiresAt.Equal(clk.Now().Add(s.SessionTTL)) {
		t.Errorf("sliding expiry not applied: %+v", sessA)
	}

	list, err := s.Sessions(ctx, admin.ID)
	if err != nil || len(list) != 2 || list[0].UserAgent != "phone" {
		t.Fatalf("sessions = %+v, %v", list, err)
	}

	clk.Advance(s.SessionTTL - time.Minute)
	if _, _, err := s.Authenticate(ctx, tokenB); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired session accepted: %v", err)
	}
	list, _ = s.Sessions(ctx, admin.ID)
	if len(list) != 1 {
		t.Errorf("expired session still listed: %+v", list)
	}
	if _, _, err := s.Authenticate(ctx, tokenA); err != nil {
		t.Errorf("slid session rejected: %v", err)
	}

	_, tokenC, _ := s.Login(ctx, "ana@example.com", pw, "tablet", "")
	_, sessC, _ := s.Authenticate(ctx, tokenC)
	if err := s.RevokeSession(ctx, admin.ID+99, sessC.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, tokenC); err != nil {
		t.Error("revoke by another user succeeded")
	}
	if err := s.RevokeSession(ctx, admin.ID, sessC.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, tokenC); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoked session accepted: %v", err)
	}

	_, tokenD, _ := s.Login(ctx, "ana@example.com", pw, "", "")
	_, sessD, _ := s.Authenticate(ctx, tokenD)
	if err := s.RevokeOtherSessions(ctx, admin.ID, sessD.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, tokenA); !errors.Is(err, ErrNotFound) {
		t.Error("other session survived revoke-all")
	}
	if _, _, err := s.Authenticate(ctx, tokenD); err != nil {
		t.Error("current session revoked")
	}

	if err := s.Logout(ctx, tokenD); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, tokenD); !errors.Is(err, ErrNotFound) {
		t.Error("logout did not revoke")
	}
	if err := s.Logout(ctx, ""); err != nil {
		t.Error(err)
	}
	if _, _, err := s.Authenticate(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Error("empty token accepted")
	}
	if _, _, err := s.Authenticate(ctx, "garbage"); !errors.Is(err, ErrNotFound) {
		t.Error("garbage token accepted")
	}
}

func TestPurgeExpiredSessions(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	setupAdmin(t, s)
	s.SessionTTL = time.Hour
	s.Login(ctx, "ana@example.com", pw, "", "")
	s.Login(ctx, "ana@example.com", pw, "", "")
	clk.Advance(2 * time.Hour)
	s.Login(ctx, "ana@example.com", pw, "", "")
	n, err := s.PurgeExpiredSessions(ctx)
	if err != nil || n != 2 {
		t.Errorf("purged %d, %v", n, err)
	}
}

func TestInvites(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)

	if _, _, err := s.CreateInvite(ctx, admin.ID, "  ", RoleMember); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("blank name: %v", err)
	}
	if _, _, err := s.CreateInvite(ctx, admin.ID, "Bo", Role("owner")); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("bad role: %v", err)
	}

	raw, inv, err := s.CreateInvite(ctx, admin.ID, " Bo ", RoleMember)
	if err != nil || inv.Name != "Bo" || !inv.ExpiresAt.Equal(t0.Add(DefaultInviteTTL)) {
		t.Fatalf("create: %+v %v", inv, err)
	}
	pending, _ := s.PendingInvites(ctx)
	if len(pending) != 1 || pending[0].ID != inv.ID {
		t.Errorf("pending = %+v", pending)
	}
	got, err := s.InviteByToken(ctx, raw)
	if err != nil || got.ID != inv.ID {
		t.Fatalf("by token: %v", err)
	}
	if _, err := s.InviteByToken(ctx, "nope"); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("unknown token: %v", err)
	}

	if _, _, err := s.AcceptInvite(ctx, raw, "bad", pw, "", ""); !errors.Is(err, ErrInvalidEmail) {
		t.Errorf("bad email: %v", err)
	}
	if _, _, err := s.AcceptInvite(ctx, raw, "bo@example.com", "short", "", ""); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("weak pw: %v", err)
	}
	if _, _, err := s.AcceptInvite(ctx, raw, "ana@example.com", pw, "", ""); !errors.Is(err, ErrEmailTaken) {
		t.Errorf("taken email: %v", err)
	}
	if got, _ := s.InviteByToken(ctx, raw); got == nil {
		t.Fatal("failed accepts consumed the invite")
	}

	u, token, err := s.AcceptInvite(ctx, raw, "Bo@Example.com", pw, "ua", "1.2.3.4")
	if err != nil || u.Email != "bo@example.com" || u.Name != "Bo" || u.Role != RoleMember || token == "" {
		t.Fatalf("accept: %+v %v", u, err)
	}
	if _, _, err := s.Authenticate(ctx, token); err != nil {
		t.Errorf("session from accept: %v", err)
	}
	if _, _, err := s.AcceptInvite(ctx, raw, "cy@example.com", pw, "", ""); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("reuse: %v", err)
	}
	if pending, _ := s.PendingInvites(ctx); len(pending) != 0 {
		t.Errorf("used invite still pending: %+v", pending)
	}

	raw2, inv2, _ := s.CreateInvite(ctx, admin.ID, "Cy", RoleAdmin)
	if err := s.RevokeInvite(ctx, inv2.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeInvite(ctx, inv2.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("double revoke: %v", err)
	}
	if _, err := s.InviteByToken(ctx, raw2); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("revoked: %v", err)
	}

	raw3, _, _ := s.CreateInvite(ctx, admin.ID, "Di", RoleAdmin)
	clk.Advance(DefaultInviteTTL)
	if _, err := s.InviteByToken(ctx, raw3); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("expired: %v", err)
	}
	if pending, _ := s.PendingInvites(ctx); len(pending) != 0 {
		t.Errorf("expired invite pending: %+v", pending)
	}
}

func TestAcceptInvite_raceLoser(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	raw, inv, _ := s.CreateInvite(ctx, admin.ID, "Bo", RoleMember)

	got, _ := s.InviteByToken(ctx, raw)
	if _, err := conn.ExecContext(ctx, `UPDATE invites SET used_at = ? WHERE id = ?`, ts(t0), inv.ID); err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("precondition")
	}
	if _, _, err := s.AcceptInvite(ctx, raw, "bo@example.com", pw, "", ""); !errors.Is(err, ErrInviteInvalid) {
		t.Errorf("got %v", err)
	}
	if _, err := s.store.userByEmail(ctx, "bo@example.com"); !errors.Is(err, ErrNotFound) {
		t.Error("user created despite consumed invite")
	}
}

func TestProfileAndPassword(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)

	if err := s.UpdateProfile(ctx, admin.ID, " ", "de"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("blank name: %v", err)
	}
	if err := s.UpdateProfile(ctx, admin.ID, " Ana B ", "de"); err != nil {
		t.Fatal(err)
	}
	u, _ := s.UserByID(ctx, admin.ID)
	if u.Name != "Ana B" || u.Locale != "de" {
		t.Errorf("profile = %+v", u)
	}
	if err := s.UpdateProfile(ctx, 999, "x", "en"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing user: %v", err)
	}

	_, tokenA, _ := s.Login(ctx, "ana@example.com", pw, "", "")
	_, tokenB, _ := s.Login(ctx, "ana@example.com", pw, "", "")
	_, sessA, _ := s.Authenticate(ctx, tokenA)

	if err := s.ChangePassword(ctx, admin.ID, sessA.ID, "wrong", "new password long"); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("wrong current: %v", err)
	}
	if err := s.ChangePassword(ctx, admin.ID, sessA.ID, pw, "short"); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("weak: %v", err)
	}
	if err := s.ChangePassword(ctx, 999, sessA.ID, pw, "new password long"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if err := s.ChangePassword(ctx, admin.ID, sessA.ID, pw, "new password long"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Login(ctx, "ana@example.com", pw, "", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("old password still works")
	}
	if _, _, err := s.Login(ctx, "ana@example.com", "new password long", "", ""); err != nil {
		t.Error("new password rejected")
	}
	if _, _, err := s.Authenticate(ctx, tokenA); err != nil {
		t.Error("current session revoked on password change")
	}
	if _, _, err := s.Authenticate(ctx, tokenB); !errors.Is(err, ErrNotFound) {
		t.Error("other session survived password change")
	}
}

func TestAdminUserManagement(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	boToken, bo := invite(t, s, admin, "Bo", RoleMember)

	users, err := s.Users(ctx)
	if err != nil || len(users) != 2 || users[0].ID != admin.ID || users[1].ID != bo.ID {
		t.Fatalf("users = %+v %v", users, err)
	}

	if err := s.SetRole(ctx, admin.ID, admin.ID, RoleMember); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("demote last admin: %v", err)
	}
	if err := s.SetActive(ctx, bo.ID, admin.ID, false); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("deactivate last admin: %v", err)
	}
	if err := s.SetActive(ctx, admin.ID, admin.ID, false); !errors.Is(err, ErrSelf) {
		t.Errorf("self deactivate: %v", err)
	}
	if err := s.SetRole(ctx, admin.ID, bo.ID, Role("god")); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("bad role: %v", err)
	}
	if err := s.SetRole(ctx, admin.ID, 999, RoleAdmin); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing user role: %v", err)
	}
	if err := s.SetActive(ctx, admin.ID, 999, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing user active: %v", err)
	}

	if err := s.SetRole(ctx, admin.ID, bo.ID, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRole(ctx, bo.ID, admin.ID, RoleMember); err != nil {
		t.Fatalf("demote with two admins: %v", err)
	}
	if err := s.SetRole(ctx, admin.ID, bo.ID, RoleMember); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("demote new last admin: %v", err)
	}
	if err := s.SetRole(ctx, bo.ID, admin.ID, RoleAdmin); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ResetPassword(ctx, admin.ID, admin.ID); !errors.Is(err, ErrSelf) {
		t.Errorf("self reset: %v", err)
	}
	if _, err := s.ResetPassword(ctx, admin.ID, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing reset: %v", err)
	}
	temp, err := s.ResetPassword(ctx, admin.ID, bo.ID)
	if err != nil || len(temp) < 12 {
		t.Fatalf("reset: %q %v", temp, err)
	}
	if _, _, err := s.Authenticate(ctx, boToken); !errors.Is(err, ErrNotFound) {
		t.Error("sessions survived reset")
	}
	u, _, err := s.Login(ctx, "bo@example.com", temp, "", "")
	if err != nil || !u.MustChangePassword {
		t.Fatalf("login with temp: %+v %v", u, err)
	}
	_, tok, _ := s.Login(ctx, "bo@example.com", temp, "", "")
	_, sess, _ := s.Authenticate(ctx, tok)
	if err := s.ChangePassword(ctx, bo.ID, sess.ID, temp, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	u, _ = s.UserByID(ctx, bo.ID)
	if u.MustChangePassword {
		t.Error("must_change not cleared")
	}
}

func TestUpdateHousehold(t *testing.T) {
	s, clk, conn := newService(t)
	ctx := context.Background()
	setupAdmin(t, s)
	bad := []Household{
		{Name: " ", Currency: "EUR", Timezone: "UTC"},
		{Name: "x", Currency: "eur", Timezone: "UTC"},
		{Name: "x", Currency: "EURO", Timezone: "UTC"},
		{Name: "x", Currency: "EUR", Timezone: "Mars/Olympus"},
	}
	for _, h := range bad {
		if err := s.UpdateHousehold(ctx, h); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%+v: %v", h, err)
		}
	}
	clk.Advance(time.Hour)
	if err := s.UpdateHousehold(ctx, Household{Name: " Casa ", Currency: "GBP", DefaultSizeSystem: "UK", DefaultLocale: "en", Timezone: "Europe/London"}); err != nil {
		t.Fatal(err)
	}
	h, _ := s.Household(ctx)
	if h.Name != "Casa" || h.Currency != "GBP" || h.Timezone != "Europe/London" || !h.UpdatedAt.Equal(t0.Add(time.Hour)) || !h.CreatedAt.Equal(t0) {
		t.Errorf("household = %+v", h)
	}
	conn.Exec(`DELETE FROM household`)
	if err := s.UpdateHousehold(ctx, Household{Name: "x", Currency: "EUR", Timezone: "UTC"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("no row: %v", err)
	}
	_ = conn.Close()
	if err := s.UpdateHousehold(ctx, Household{Name: "x", Currency: "EUR", Timezone: "UTC"}); err == nil {
		t.Error("closed")
	}
}

func TestNormalizeEmail(t *testing.T) {
	ok := map[string]string{" Ana@Example.COM ": "ana@example.com", "a.b+c@d.io": "a.b+c@d.io"}
	for in, want := range ok {
		if got, err := NormalizeEmail(in); err != nil || got != want {
			t.Errorf("%q -> %q, %v", in, got, err)
		}
	}
	bad := []string{"", "x", "a@", "@b", "Ana <ana@example.com>", "a@b c", strings.Repeat("a", 250) + "@x.io"}
	for _, in := range bad {
		if _, err := NormalizeEmail(in); !errors.Is(err, ErrInvalidEmail) {
			t.Errorf("%q accepted: %v", in, err)
		}
	}
}

func TestPassword(t *testing.T) {
	h, err := HashPassword(pw)
	if err != nil || !strings.HasPrefix(h, "$argon2id$v=19$") {
		t.Fatalf("%q %v", h, err)
	}
	h2, _ := HashPassword(pw)
	if h == h2 {
		t.Error("salt not random")
	}
	if !VerifyPassword(h, pw) || VerifyPassword(h, pw+"x") {
		t.Error("verify")
	}
	if _, err := HashPassword("short"); !errors.Is(err, ErrWeakPassword) {
		t.Error("short accepted")
	}
	if _, err := HashPassword(strings.Repeat("x", MaxPasswordLen+1)); !errors.Is(err, ErrWeakPassword) {
		t.Error("too long accepted")
	}
	malformed := []string{"", "$argon2i$v=19$m=1,t=1,p=1$c2FsdA$aGFzaA", "$argon2id$v=18$m=1,t=1,p=1$c2FsdA$aGFzaA",
		"$argon2id$v=19$m=x$c2FsdA$aGFzaA", "$argon2id$v=19$m=1,t=1,p=1$!!$aGFzaA", "$argon2id$v=19$m=1,t=1,p=1$c2FsdA$!!"}
	for _, m := range malformed {
		if VerifyPassword(m, pw) {
			t.Errorf("malformed hash %q verified", m)
		}
	}
}

func TestTokens(t *testing.T) {
	raw, hash, err := NewToken()
	if err != nil || len(raw) != 43 || hash != HashToken(raw) || len(hash) != 64 {
		t.Errorf("%q %q %v", raw, hash, err)
	}
	raw2, _, _ := NewToken()
	if raw == raw2 {
		t.Error("tokens repeat")
	}
	tp, err := NewTempPassword()
	if err != nil || len(tp) != 14 || strings.ContainsAny(tp, "0O1lI") {
		t.Errorf("%q %v", tp, err)
	}
	if err := ValidatePassword(tp); err != nil {
		t.Error("temp password fails own policy")
	}
}

func TestRole(t *testing.T) {
	if !RoleAdmin.Valid() || !RoleMember.Valid() || Role("x").Valid() {
		t.Error("Valid")
	}
	if (&User{Role: RoleMember}).IsAdmin() || !(&User{Role: RoleAdmin}).IsAdmin() || (*User)(nil).IsAdmin() {
		t.Error("IsAdmin")
	}
}

func TestLimiter(t *testing.T) {
	clk := clock.NewFake(t0)
	l := NewLimiter(clk, 3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.Allow("a") {
			t.Fatalf("attempt %d denied", i)
		}
	}
	if l.Allow("a") {
		t.Error("4th allowed")
	}
	if !l.Allow("b") {
		t.Error("other key denied")
	}
	clk.Advance(time.Minute + time.Second)
	if !l.Allow("a") {
		t.Error("not allowed after window")
	}
	l.Reset("a")
	for i := 0; i < 3; i++ {
		l.Allow("a")
	}
	if l.Allow("a") {
		t.Error("reset did not restart window")
	}
	for i := 0; i < 2000; i++ {
		l.Allow("prune")
	}
	if len(l.hits) > 3 {
		t.Errorf("prune left %d keys", len(l.hits))
	}
}

func TestStore_closedDB(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	_ = conn.Close()
	if _, err := s.HasUsers(ctx); err == nil {
		t.Error("HasUsers")
	}
	if _, _, err := s.Login(ctx, "ana@example.com", pw, "", ""); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("Login: %v", err)
	}
	if _, err := s.Users(ctx); err == nil {
		t.Error("Users")
	}
	if _, err := s.Sessions(ctx, admin.ID); err == nil {
		t.Error("Sessions")
	}
	if _, err := s.PendingInvites(ctx); err == nil {
		t.Error("PendingInvites")
	}
	if _, _, err := s.CreateInvite(ctx, admin.ID, "x", RoleMember); err == nil {
		t.Error("CreateInvite")
	}
	if _, err := s.InviteByToken(ctx, "x"); err == nil || errors.Is(err, ErrInviteInvalid) {
		t.Errorf("InviteByToken: %v", err)
	}
	if err := s.SetRole(ctx, admin.ID, admin.ID, RoleAdmin); err == nil {
		t.Error("SetRole")
	}
	if _, err := s.Household(ctx); err == nil {
		t.Error("Household")
	}
	if _, err := s.Setup(ctx, SetupInput{AdminEmail: "x@y.io", AdminPassword: pw}); err == nil {
		t.Error("Setup")
	}
	if _, err := s.ResetPassword(ctx, admin.ID, admin.ID+1); err == nil {
		t.Error("ResetPassword")
	}
	if _, err := s.PurgeExpiredSessions(ctx); err == nil {
		t.Error("Purge")
	}
}

func TestStore_badTimestamps(t *testing.T) {
	s, _, conn := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	_, token, _ := s.Login(ctx, "ana@example.com", pw, "", "")
	raw, _, _ := s.CreateInvite(ctx, admin.ID, "Bo", RoleMember)

	conn.ExecContext(ctx, `UPDATE users SET created_at = 'bad'`)
	if _, err := s.UserByID(ctx, admin.ID); err == nil {
		t.Error("user bad created_at")
	}
	conn.ExecContext(ctx, `UPDATE users SET created_at = ?, locked_until = 'bad'`, ts(t0))
	if _, err := s.UserByID(ctx, admin.ID); err == nil {
		t.Error("user bad locked_until")
	}
	conn.ExecContext(ctx, `UPDATE users SET locked_until = NULL, updated_at = 'bad'`)
	if _, err := s.UserByID(ctx, admin.ID); err == nil {
		t.Error("user bad updated_at")
	}
	conn.ExecContext(ctx, `UPDATE users SET updated_at = ?`, ts(t0))

	for _, col := range []string{"created_at", "last_seen_at", "expires_at"} {
		conn.ExecContext(ctx, `UPDATE sessions SET `+col+` = 'bad'`)
		if _, _, err := s.Authenticate(ctx, token); err == nil {
			t.Errorf("session bad %s", col)
		}
		conn.ExecContext(ctx, `UPDATE sessions SET `+col+` = ?`, ts(t0.Add(time.Hour)))
	}
	for _, col := range []string{"created_at", "expires_at", "used_at", "revoked_at"} {
		conn.ExecContext(ctx, `UPDATE invites SET `+col+` = 'bad'`)
		if _, err := s.InviteByToken(ctx, raw); err == nil || errors.Is(err, ErrInviteInvalid) {
			t.Errorf("invite bad %s: %v", col, err)
		}
		conn.ExecContext(ctx, `UPDATE invites SET `+col+` = NULL`)
	}
	conn.ExecContext(ctx, `UPDATE household SET created_at = 'bad'`)
	if _, err := s.Household(ctx); err == nil {
		t.Error("household bad created_at")
	}
	conn.ExecContext(ctx, `UPDATE household SET created_at = ?, updated_at = 'bad'`, ts(t0))
	if _, err := s.Household(ctx); err == nil {
		t.Error("household bad updated_at")
	}
}
