package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

const (
	RecoveryCodeCount = 8
	ResetTokenTTL     = time.Hour
	Issuer            = "Wardrobe"
)

var (
	ErrTOTPRequired = errors.New("second factor required")
	ErrTOTPInvalid  = errors.New("invalid code")
	ErrTOTPEnabled  = errors.New("two-factor already enabled")
	ErrResetInvalid = errors.New("reset link invalid")
)

func (s *Service) BeginTOTP(ctx context.Context, userID int64) (secret, url string, err error) {
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return "", "", err
	}
	if u.TOTPSecret != "" {
		return "", "", ErrTOTPEnabled
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: Issuer, AccountName: u.Email, Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		return "", "", err
	}
	return key.Secret(), key.URL(), nil
}

// ConfirmTOTP validates code against secret, stores the secret and returns
// freshly minted recovery codes (shown once).
func (s *Service) ConfirmTOTP(ctx context.Context, userID int64, secret, code string) ([]string, error) {
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return nil, err
	}
	if u.TOTPSecret != "" {
		return nil, ErrTOTPEnabled
	}
	if !totp.Validate(strings.ReplaceAll(code, " ", ""), secret) {
		return nil, ErrTOTPInvalid
	}
	codes, err := s.newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.store.updateUser(ctx, tx, userID, s.clock.Now(), `totp_secret = ?`, secret); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		for _, c := range codes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`, userID, HashToken(normalizeCode(c))); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

func (s *Service) DisableTOTP(ctx context.Context, userID int64, password string) error {
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return err
	}
	if !VerifyPassword(u.PasswordHash, password) {
		return ErrWrongPassword
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.store.updateUser(ctx, tx, userID, s.clock.Now(), `totp_secret = ''`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID)
		return err
	})
}

// RegenerateRecoveryCodes replaces the user's codes; TOTP must be enabled.
func (s *Service) RegenerateRecoveryCodes(ctx context.Context, userID int64) ([]string, error) {
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return nil, err
	}
	if u.TOTPSecret == "" {
		return nil, ErrNotFound
	}
	codes, err := s.newRecoveryCodes()
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
			return err
		}
		for _, c := range codes {
			if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`, userID, HashToken(normalizeCode(c))); err != nil {
				return err
			}
		}
		return nil
	})
	return codes, err
}

func (s *Service) RecoveryCodesLeft(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.store.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&n)
	return n, err
}

const recoveryAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func (s *Service) newRecoveryCodes() ([]string, error) {
	out := make([]string, RecoveryCodeCount)
	max := big.NewInt(int64(len(recoveryAlphabet)))
	for i := range out {
		b := make([]byte, 10)
		for j := range b {
			n, err := rand.Int(rand.Reader, max)
			if err != nil {
				return nil, err
			}
			b[j] = recoveryAlphabet[n.Int64()]
		}
		out[i] = string(b[:5]) + "-" + string(b[5:])
	}
	return out, nil
}

func normalizeCode(c string) string {
	return strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(c)))
}

// LoginStart verifies email and password like Login but stops before
// creating a session when the user has TOTP enabled; the caller then asks
// for a code and finishes with LoginFinish.
func (s *Service) LoginStart(ctx context.Context, email, password string) (*User, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		VerifyPassword(dummyHash, password)
		return nil, ErrInvalidCredentials
	}
	u, err := s.store.userByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		VerifyPassword(dummyHash, password)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	if !u.Active {
		VerifyPassword(dummyHash, password)
		return nil, ErrInvalidCredentials
	}
	if u.LockedUntil != nil && now.Before(*u.LockedUntil) {
		return nil, ErrLocked
	}
	if !VerifyPassword(u.PasswordHash, password) {
		return nil, s.recordFailure(ctx, u, now)
	}
	if u.FailedLogins != 0 || u.LockedUntil != nil {
		if err := s.store.updateUser(ctx, s.store.db, u.ID, now, `failed_logins = 0, locked_until = NULL`); err != nil {
			return nil, err
		}
		u.FailedLogins, u.LockedUntil = 0, nil
	}
	if u.TOTPSecret != "" {
		return u, ErrTOTPRequired
	}
	return u, nil
}

func (s *Service) recordFailure(ctx context.Context, u *User, now time.Time) error {
	failed := u.FailedLogins + 1
	if failed >= s.MaxFailed {
		if err := s.store.updateUser(ctx, s.store.db, u.ID, now, `failed_logins = 0, locked_until = ?`, ts(now.Add(s.Lockout))); err != nil {
			return err
		}
		return ErrLocked
	}
	if err := s.store.updateUser(ctx, s.store.db, u.ID, now, `failed_logins = ?`, failed); err != nil {
		return err
	}
	return ErrInvalidCredentials
}

// VerifySecondFactor accepts a TOTP code or an unused recovery code. A
// wrong code counts as a failed login so brute force locks the account.
func (s *Service) VerifySecondFactor(ctx context.Context, userID int64, code string) error {
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	if u.LockedUntil != nil && now.Before(*u.LockedUntil) {
		return ErrLocked
	}
	if u.TOTPSecret != "" && totp.Validate(strings.ReplaceAll(code, " ", ""), u.TOTPSecret) {
		return nil
	}
	res, err := s.store.db.ExecContext(ctx, `UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`, ts(now), userID, HashToken(normalizeCode(code)))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if err := s.recordFailure(ctx, u, now); errors.Is(err, ErrLocked) {
		return err
	}
	return ErrTOTPInvalid
}

// LoginFinish creates the session after both factors passed.
func (s *Service) LoginFinish(ctx context.Context, userID int64, userAgent, ip string) (string, error) {
	return s.createSession(ctx, userID, userAgent, ip)
}

// CreateReset mints a one-hour reset token for the email. Unknown emails
// return ErrNotFound so the handler can still show a neutral message.
func (s *Service) CreateReset(ctx context.Context, email string) (*User, string, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		return nil, "", ErrNotFound
	}
	u, err := s.store.userByEmail(ctx, email)
	if err != nil {
		return nil, "", err
	}
	if !u.Active {
		return nil, "", ErrNotFound
	}
	raw, hash, err := NewToken()
	if err != nil {
		return nil, "", err
	}
	now := s.clock.Now()
	if _, err := s.store.db.ExecContext(ctx, `INSERT INTO password_resets (user_id, token_hash, expires_at) VALUES (?, ?, ?)`, u.ID, hash, ts(now.Add(ResetTokenTTL))); err != nil {
		return nil, "", err
	}
	return u, raw, nil
}

func (s *Service) ResetByToken(ctx context.Context, raw string) (*User, error) {
	var userID int64
	var expires string
	var used sql.NullString
	err := s.store.db.QueryRowContext(ctx, `SELECT user_id, expires_at, used_at FROM password_resets WHERE token_hash = ?`, HashToken(raw)).Scan(&userID, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrResetInvalid
	}
	if err != nil {
		return nil, err
	}
	exp, err := parseTS(expires)
	if err != nil {
		return nil, err
	}
	if used.Valid || !s.clock.Now().Before(exp) {
		return nil, ErrResetInvalid
	}
	return s.store.userByID(ctx, s.store.db, userID)
}

// CompleteReset sets the new password, burns the token and signs the user
// out everywhere.
func (s *Service) CompleteReset(ctx context.Context, raw, password string) (*User, error) {
	u, err := s.ResetByToken(ctx, raw)
	if err != nil {
		return nil, err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	err = s.tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE password_resets SET used_at = ? WHERE token_hash = ? AND used_at IS NULL`, ts(now), HashToken(raw))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrResetInvalid
		}
		if err := s.store.updateUser(ctx, tx, u.ID, now, `password_hash = ?, must_change_password = 0, failed_logins = 0, locked_until = NULL`, hash); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, u.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

type APIToken struct {
	ID         int64
	UserID     int64
	Name       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

func (s *Service) CreateAPIToken(ctx context.Context, userID int64, name string) (string, *APIToken, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 60 {
		return "", nil, fmt.Errorf("%w: name", ErrInvalidInput)
	}
	raw, hash, err := NewToken()
	if err != nil {
		return "", nil, err
	}
	t := &APIToken{UserID: userID, Name: name, CreatedAt: s.clock.Now()}
	res, err := s.store.db.ExecContext(ctx, `INSERT INTO api_tokens (user_id, name, token_hash, created_at) VALUES (?, ?, ?, ?)`, userID, name, hash, ts(t.CreatedAt))
	if err != nil {
		return "", nil, err
	}
	t.ID, _ = res.LastInsertId()
	return "wt_" + raw, t, nil
}

func (s *Service) APITokens(ctx context.Context, userID int64) ([]APIToken, error) {
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, user_id, name, created_at, last_used_at FROM api_tokens WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		var created string
		var used sql.NullString
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &created, &used); err != nil {
			return nil, err
		}
		if t.CreatedAt, err = parseTS(created); err != nil {
			return nil, err
		}
		if t.LastUsedAt, err = parseTSPtr(used); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) RevokeAPIToken(ctx context.Context, userID, id int64) error {
	res, err := s.store.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	return affected(res)
}

// AuthenticateAPI resolves a bearer token to its active user and stamps
// last_used_at (at most once per hour to keep reads cheap).
func (s *Service) AuthenticateAPI(ctx context.Context, bearer string) (*User, error) {
	raw := strings.TrimPrefix(strings.TrimSpace(bearer), "wt_")
	if raw == "" {
		return nil, ErrNotFound
	}
	var id, userID int64
	var used sql.NullString
	err := s.store.db.QueryRowContext(ctx, `SELECT id, user_id, last_used_at FROM api_tokens WHERE token_hash = ?`, HashToken(raw)).Scan(&id, &userID, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return nil, err
	}
	if !u.Active {
		return nil, ErrInactive
	}
	now := s.clock.Now()
	last, _ := parseTSPtr(used)
	if last == nil || now.Sub(*last) >= time.Hour {
		if _, err := s.store.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, ts(now), id); err != nil {
			return nil, err
		}
	}
	return u, nil
}
