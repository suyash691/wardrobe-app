package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

func TestTOTPFlow(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)

	secret, url, err := s.BeginTOTP(ctx, admin.ID)
	if err != nil || secret == "" || !strings.Contains(url, "otpauth://totp/Wardrobe:ana@example.com") {
		t.Fatalf("begin: %q %q %v", secret, url, err)
	}
	if _, err := s.ConfirmTOTP(ctx, admin.ID, secret, "000000"); !errors.Is(err, ErrTOTPInvalid) {
		t.Error("wrong code accepted")
	}
	code, _ := totp.GenerateCode(secret, time.Now())
	codes, err := s.ConfirmTOTP(ctx, admin.ID, secret, code[:3]+" "+code[3:])
	if err != nil || len(codes) != RecoveryCodeCount || !strings.Contains(codes[0], "-") {
		t.Fatalf("confirm: %v %v", codes, err)
	}
	if _, _, err := s.BeginTOTP(ctx, admin.ID); !errors.Is(err, ErrTOTPEnabled) {
		t.Error("begin while enabled")
	}
	if _, err := s.ConfirmTOTP(ctx, admin.ID, secret, code); !errors.Is(err, ErrTOTPEnabled) {
		t.Error("confirm while enabled")
	}
	if n, _ := s.RecoveryCodesLeft(ctx, admin.ID); n != RecoveryCodeCount {
		t.Errorf("codes left %d", n)
	}

	u, err := s.LoginStart(ctx, "ana@example.com", pw)
	if !errors.Is(err, ErrTOTPRequired) || u == nil {
		t.Fatalf("login start: %v", err)
	}
	if _, err := s.LoginStart(ctx, "ana@example.com", "wrong password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("wrong password")
	}
	if _, err := s.LoginStart(ctx, "nobody@example.com", pw); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("unknown")
	}
	if _, err := s.LoginStart(ctx, "bad", pw); !errors.Is(err, ErrInvalidCredentials) {
		t.Error("bad email")
	}
	if err := s.VerifySecondFactor(ctx, u.ID, "123 456"); !errors.Is(err, ErrTOTPInvalid) {
		t.Error("bad totp accepted")
	}
	code, _ = totp.GenerateCode(secret, time.Now())
	if err := s.VerifySecondFactor(ctx, u.ID, code); err != nil {
		t.Fatalf("good totp: %v", err)
	}
	if err := s.VerifySecondFactor(ctx, u.ID, strings.ToUpper(codes[0])); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if err := s.VerifySecondFactor(ctx, u.ID, codes[0]); !errors.Is(err, ErrTOTPInvalid) {
		t.Error("recovery code reused")
	}
	if n, _ := s.RecoveryCodesLeft(ctx, admin.ID); n != RecoveryCodeCount-1 {
		t.Errorf("codes left %d", n)
	}
	token, err := s.LoginFinish(ctx, u.ID, "ua", "ip")
	if err != nil || token == "" {
		t.Fatal(err)
	}
	if _, _, err := s.Authenticate(ctx, token); err != nil {
		t.Error("session after 2fa")
	}

	s.MaxFailed = 2
	s.VerifySecondFactor(ctx, u.ID, "000000")
	if err := s.VerifySecondFactor(ctx, u.ID, "000000"); !errors.Is(err, ErrLocked) {
		t.Errorf("lockout on 2fa: %v", err)
	}
	if err := s.VerifySecondFactor(ctx, u.ID, codes[1]); !errors.Is(err, ErrLocked) {
		t.Error("locked should refuse even a good code")
	}
	if _, err := s.LoginStart(ctx, "ana@example.com", pw); !errors.Is(err, ErrLocked) {
		t.Error("login start while locked")
	}
	clk.Advance(DefaultLockout + time.Second)
	if _, err := s.LoginStart(ctx, "ana@example.com", pw); !errors.Is(err, ErrTOTPRequired) {
		t.Errorf("after lockout: %v", err)
	}

	fresh, err := s.RegenerateRecoveryCodes(ctx, admin.ID)
	if err != nil || len(fresh) != RecoveryCodeCount || fresh[0] == codes[0] {
		t.Fatal("regenerate")
	}
	if err := s.VerifySecondFactor(ctx, u.ID, codes[2]); !errors.Is(err, ErrTOTPInvalid) {
		t.Error("old recovery code still valid")
	}

	if err := s.DisableTOTP(ctx, admin.ID, "wrong"); !errors.Is(err, ErrWrongPassword) {
		t.Error("disable with wrong password")
	}
	if err := s.DisableTOTP(ctx, admin.ID, pw); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RegenerateRecoveryCodes(ctx, admin.ID); !errors.Is(err, ErrNotFound) {
		t.Error("regenerate without totp")
	}
	if _, err := s.LoginStart(ctx, "ana@example.com", pw); err != nil {
		t.Errorf("login after disable: %v", err)
	}
	if n, _ := s.RecoveryCodesLeft(ctx, admin.ID); n != 0 {
		t.Error("codes should be gone")
	}
	if _, _, err := s.BeginTOTP(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Error("missing user")
	}
}

func TestPasswordReset(t *testing.T) {
	s, clk, _ := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)
	_, tokenA, _ := s.Login(ctx, "ana@example.com", pw, "", "")

	if _, _, err := s.CreateReset(ctx, "nobody@example.com"); !errors.Is(err, ErrNotFound) {
		t.Error("unknown email")
	}
	if _, _, err := s.CreateReset(ctx, "bad"); !errors.Is(err, ErrNotFound) {
		t.Error("bad email")
	}
	u, raw, err := s.CreateReset(ctx, "ANA@example.com")
	if err != nil || u.ID != admin.ID || raw == "" {
		t.Fatal(err)
	}
	if got, err := s.ResetByToken(ctx, raw); err != nil || got.ID != admin.ID {
		t.Fatal(err)
	}
	if _, err := s.ResetByToken(ctx, "nope"); !errors.Is(err, ErrResetInvalid) {
		t.Error("unknown token")
	}
	if _, err := s.CompleteReset(ctx, raw, "short"); !errors.Is(err, ErrWeakPassword) {
		t.Error("weak")
	}
	if _, err := s.CompleteReset(ctx, raw, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteReset(ctx, raw, "another new password"); !errors.Is(err, ErrResetInvalid) {
		t.Error("token reuse")
	}
	if _, _, err := s.Login(ctx, "ana@example.com", "a brand new password", "", ""); err != nil {
		t.Error("new password")
	}
	if _, _, err := s.Authenticate(ctx, tokenA); !errors.Is(err, ErrNotFound) {
		t.Error("old sessions should be revoked")
	}

	_, raw2, _ := s.CreateReset(ctx, "ana@example.com")
	clk.Advance(ResetTokenTTL + time.Second)
	if _, err := s.ResetByToken(ctx, raw2); !errors.Is(err, ErrResetInvalid) {
		t.Error("expired token")
	}

	bo := invitedUser(t, s, admin)
	_ = s.SetActive(ctx, admin.ID, bo.ID, false)
	if _, _, err := s.CreateReset(ctx, "bo@example.com"); !errors.Is(err, ErrNotFound) {
		t.Error("inactive user reset")
	}
}

func invitedUser(t *testing.T, s *Service, admin *User) *User {
	t.Helper()
	_, u := invite(t, s, admin, "Bo", RoleMember)
	return u
}

func TestAPITokens(t *testing.T) {
	s, clk, conn := newService(t)
	ctx := context.Background()
	admin := setupAdmin(t, s)

	if _, _, err := s.CreateAPIToken(ctx, admin.ID, " "); !errors.Is(err, ErrInvalidInput) {
		t.Error("blank name")
	}
	raw, tok, err := s.CreateAPIToken(ctx, admin.ID, " Home Assistant ")
	if err != nil || !strings.HasPrefix(raw, "wt_") || tok.Name != "Home Assistant" {
		t.Fatalf("%q %+v %v", raw, tok, err)
	}
	u, err := s.AuthenticateAPI(ctx, raw)
	if err != nil || u.ID != admin.ID {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateAPI(ctx, "Bearer "+raw); err == nil {
		t.Error("prefix handled by caller, not here")
	}
	if _, err := s.AuthenticateAPI(ctx, ""); !errors.Is(err, ErrNotFound) {
		t.Error("empty")
	}
	if _, err := s.AuthenticateAPI(ctx, "wt_nope"); !errors.Is(err, ErrNotFound) {
		t.Error("unknown")
	}
	list, _ := s.APITokens(ctx, admin.ID)
	if len(list) != 1 || list[0].LastUsedAt == nil {
		t.Errorf("tokens = %+v", list)
	}
	first := *list[0].LastUsedAt
	clk.Advance(30 * time.Minute)
	_, _ = s.AuthenticateAPI(ctx, raw)
	list, _ = s.APITokens(ctx, admin.ID)
	if !list[0].LastUsedAt.Equal(first) {
		t.Error("last_used should not update within the hour")
	}
	clk.Advance(time.Hour)
	_, _ = s.AuthenticateAPI(ctx, raw)
	list, _ = s.APITokens(ctx, admin.ID)
	if list[0].LastUsedAt.Equal(first) {
		t.Error("last_used should update after an hour")
	}

	bo := invitedUser(t, s, admin)
	if err := s.RevokeAPIToken(ctx, bo.ID, tok.ID); !errors.Is(err, ErrNotFound) {
		t.Error("revoke another user's token")
	}
	_ = s.SetActive(ctx, admin.ID, bo.ID, false)
	rawBo, _, _ := s.CreateAPIToken(ctx, bo.ID, "x")
	if _, err := s.AuthenticateAPI(ctx, rawBo); !errors.Is(err, ErrInactive) {
		t.Error("inactive user token")
	}
	if err := s.RevokeAPIToken(ctx, admin.ID, tok.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AuthenticateAPI(ctx, raw); !errors.Is(err, ErrNotFound) {
		t.Error("revoked token")
	}
	conn.Exec(`UPDATE api_tokens SET created_at = 'bad'`)
	if _, err := s.APITokens(ctx, bo.ID); err == nil {
		t.Error("bad created_at")
	}
	_ = conn.Close()
	if _, _, err := s.CreateAPIToken(ctx, admin.ID, "x"); err == nil {
		t.Error("closed")
	}
	if _, err := s.AuthenticateAPI(ctx, raw); err == nil {
		t.Error("closed auth")
	}
	if _, _, err := s.CreateReset(ctx, "ana@example.com"); err == nil {
		t.Error("closed reset")
	}
	if _, _, err := s.BeginTOTP(ctx, admin.ID); err == nil {
		t.Error("closed totp")
	}
	if _, err := s.RecoveryCodesLeft(ctx, admin.ID); err == nil {
		t.Error("closed codes")
	}
}
