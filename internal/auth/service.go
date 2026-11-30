package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/susaluj/wardrobe/internal/clock"
)

const (
	DefaultSessionTTL = 30 * 24 * time.Hour
	DefaultInviteTTL  = 7 * 24 * time.Hour
	DefaultLockout    = 15 * time.Minute
	DefaultMaxFailed  = 10

	// Sliding expiry is written at most this often to keep reads cheap.
	sessionTouchInterval = time.Hour
)

type Service struct {
	store      store
	clock      clock.Clock
	SessionTTL time.Duration
	InviteTTL  time.Duration
	Lockout    time.Duration
	MaxFailed  int
}

func NewService(db *sql.DB, clk clock.Clock) *Service {
	return &Service{
		store:      store{db: db},
		clock:      clk,
		SessionTTL: DefaultSessionTTL,
		InviteTTL:  DefaultInviteTTL,
		Lockout:    DefaultLockout,
		MaxFailed:  DefaultMaxFailed,
	}
}

func (s *Service) HasUsers(ctx context.Context) (bool, error) {
	n, err := s.store.countUsers(ctx)
	return n > 0, err
}

func (s *Service) Household(ctx context.Context) (*Household, error) { return s.store.household(ctx) }

func (s *Service) UpdateHousehold(ctx context.Context, h Household) error {
	h.Name = strings.TrimSpace(h.Name)
	if h.Name == "" || len(h.Name) > 80 {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	if len(h.Currency) != 3 || strings.ToUpper(h.Currency) != h.Currency {
		return fmt.Errorf("%w: currency", ErrInvalidInput)
	}
	if _, err := time.LoadLocation(h.Timezone); err != nil || h.Timezone == "" {
		return fmt.Errorf("%w: timezone", ErrInvalidInput)
	}
	if (h.Latitude == nil) != (h.Longitude == nil) || (h.Latitude != nil && (*h.Latitude < -90 || *h.Latitude > 90 || *h.Longitude < -180 || *h.Longitude > 180)) {
		return fmt.Errorf("%w: coordinates", ErrInvalidInput)
	}
	res, err := s.store.db.ExecContext(ctx, `UPDATE household SET name = ?, currency = ?, default_size_system = ?, default_locale = ?, timezone = ?, latitude = ?, longitude = ?, updated_at = ? WHERE id = 1`,
		h.Name, h.Currency, h.DefaultSizeSystem, h.DefaultLocale, h.Timezone, h.Latitude, h.Longitude, ts(s.clock.Now()))
	if err != nil {
		return err
	}
	return affected(res)
}

type SetupInput struct {
	HouseholdName string
	Currency      string
	SizeSystem    string
	Locale        string
	Timezone      string
	AdminName     string
	AdminEmail    string
	AdminPassword string
}

func (s *Service) Setup(ctx context.Context, in SetupInput) (*User, error) {
	email, err := NormalizeEmail(in.AdminEmail)
	if err != nil {
		return nil, err
	}
	hash, err := HashPassword(in.AdminPassword)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	u := &User{Email: email, Name: strings.TrimSpace(in.AdminName), Role: RoleAdmin, PasswordHash: hash, Active: true, CreatedAt: now, UpdatedAt: now}
	h := &Household{Name: strings.TrimSpace(in.HouseholdName), Currency: in.Currency, DefaultSizeSystem: in.SizeSystem, DefaultLocale: in.Locale, Timezone: in.Timezone, CreatedAt: now, UpdatedAt: now}

	err = s.tx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrSetupDone
		}
		if err := s.store.insertHousehold(ctx, tx, h); err != nil {
			return err
		}
		return s.store.insertUser(ctx, tx, u)
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Service) Login(ctx context.Context, email, password, userAgent, ip string) (*User, string, error) {
	email, err := NormalizeEmail(email)
	if err != nil {
		VerifyPassword(dummyHash, password)
		return nil, "", ErrInvalidCredentials
	}
	u, err := s.store.userByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		VerifyPassword(dummyHash, password)
		return nil, "", ErrInvalidCredentials
	}
	if err != nil {
		return nil, "", err
	}
	now := s.clock.Now()
	if !u.Active {
		VerifyPassword(dummyHash, password)
		return nil, "", ErrInvalidCredentials
	}
	if u.LockedUntil != nil && now.Before(*u.LockedUntil) {
		return nil, "", ErrLocked
	}
	if !VerifyPassword(u.PasswordHash, password) {
		failed := u.FailedLogins + 1
		if failed >= s.MaxFailed {
			until := now.Add(s.Lockout)
			if err := s.store.updateUser(ctx, s.store.db, u.ID, now, `failed_logins = 0, locked_until = ?`, ts(until)); err != nil {
				return nil, "", err
			}
			return nil, "", ErrLocked
		}
		if err := s.store.updateUser(ctx, s.store.db, u.ID, now, `failed_logins = ?`, failed); err != nil {
			return nil, "", err
		}
		return nil, "", ErrInvalidCredentials
	}
	if u.FailedLogins != 0 || u.LockedUntil != nil {
		if err := s.store.updateUser(ctx, s.store.db, u.ID, now, `failed_logins = 0, locked_until = NULL`); err != nil {
			return nil, "", err
		}
		u.FailedLogins, u.LockedUntil = 0, nil
	}
	token, err := s.createSession(ctx, u.ID, userAgent, ip)
	if err != nil {
		return nil, "", err
	}
	return u, token, nil
}

func (s *Service) createSession(ctx context.Context, userID int64, userAgent, ip string) (string, error) {
	raw, hash, err := NewToken()
	if err != nil {
		return "", err
	}
	now := s.clock.Now()
	sess := &Session{UserID: userID, TokenHash: hash, UserAgent: truncate(userAgent, 256), IP: truncate(ip, 64), CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(s.SessionTTL)}
	if err := s.store.insertSession(ctx, sess); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Service) Authenticate(ctx context.Context, rawToken string) (*User, *Session, error) {
	if rawToken == "" {
		return nil, nil, ErrNotFound
	}
	sess, err := s.store.sessionByHash(ctx, HashToken(rawToken))
	if err != nil {
		return nil, nil, err
	}
	now := s.clock.Now()
	if !now.Before(sess.ExpiresAt) {
		_ = s.store.deleteSession(ctx, `id = ?`, sess.ID)
		return nil, nil, ErrNotFound
	}
	u, err := s.store.userByID(ctx, s.store.db, sess.UserID)
	if err != nil {
		return nil, nil, err
	}
	if !u.Active {
		_ = s.store.deleteSession(ctx, `user_id = ?`, u.ID)
		return nil, nil, ErrInactive
	}
	if now.Sub(sess.LastSeenAt) >= sessionTouchInterval {
		sess.LastSeenAt = now
		sess.ExpiresAt = now.Add(s.SessionTTL)
		if err := s.store.touchSession(ctx, sess.ID, sess.LastSeenAt, sess.ExpiresAt); err != nil {
			return nil, nil, err
		}
	}
	return u, sess, nil
}

func (s *Service) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	return s.store.deleteSession(ctx, `token_hash = ?`, HashToken(rawToken))
}

func (s *Service) Sessions(ctx context.Context, userID int64) ([]Session, error) {
	return s.store.sessionsByUser(ctx, userID, s.clock.Now())
}

func (s *Service) RevokeSession(ctx context.Context, userID, sessionID int64) error {
	return s.store.deleteSession(ctx, `id = ? AND user_id = ?`, sessionID, userID)
}

func (s *Service) RevokeOtherSessions(ctx context.Context, userID, keepSessionID int64) error {
	return s.store.deleteSession(ctx, `user_id = ? AND id != ?`, userID, keepSessionID)
}

func (s *Service) PurgeExpiredSessions(ctx context.Context) (int64, error) {
	return s.store.deleteExpiredSessions(ctx, s.clock.Now())
}

func (s *Service) UpdateProfile(ctx context.Context, userID int64, name, locale string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: name", ErrInvalidInput)
	}
	return s.store.updateUser(ctx, s.store.db, userID, s.clock.Now(), `name = ?, locale = ?`, name, locale)
}

var ErrInvalidInput = errors.New("invalid input")

func (s *Service) ChangePassword(ctx context.Context, userID, keepSessionID int64, current, next string) error {
	u, err := s.store.userByID(ctx, s.store.db, userID)
	if err != nil {
		return err
	}
	if !VerifyPassword(u.PasswordHash, current) {
		return ErrWrongPassword
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	if err := s.store.updateUser(ctx, s.store.db, userID, s.clock.Now(), `password_hash = ?, must_change_password = 0`, hash); err != nil {
		return err
	}
	return s.RevokeOtherSessions(ctx, userID, keepSessionID)
}

func (s *Service) Users(ctx context.Context) ([]User, error) { return s.store.users(ctx) }

func (s *Service) UserByID(ctx context.Context, id int64) (*User, error) {
	return s.store.userByID(ctx, s.store.db, id)
}

func (s *Service) CreateInvite(ctx context.Context, adminID int64, name string, role Role) (string, *Invite, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, fmt.Errorf("%w: name", ErrInvalidInput)
	}
	if !role.Valid() {
		return "", nil, ErrInvalidRole
	}
	raw, hash, err := NewToken()
	if err != nil {
		return "", nil, err
	}
	now := s.clock.Now()
	inv := &Invite{TokenHash: hash, Name: name, Role: role, CreatedBy: adminID, CreatedAt: now, ExpiresAt: now.Add(s.InviteTTL)}
	if err := s.store.insertInvite(ctx, inv); err != nil {
		return "", nil, err
	}
	return raw, inv, nil
}

func (s *Service) PendingInvites(ctx context.Context) ([]Invite, error) {
	return s.store.pendingInvites(ctx, s.clock.Now())
}

func (s *Service) RevokeInvite(ctx context.Context, id int64) error {
	return s.store.revokeInvite(ctx, id, s.clock.Now())
}

func (s *Service) InviteByToken(ctx context.Context, raw string) (*Invite, error) {
	inv, err := s.store.inviteByHash(ctx, HashToken(raw))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInviteInvalid
	}
	if err != nil {
		return nil, err
	}
	if !inv.Usable(s.clock.Now()) {
		return nil, ErrInviteInvalid
	}
	return inv, nil
}

func (s *Service) AcceptInvite(ctx context.Context, raw, email, password, userAgent, ip string) (*User, string, error) {
	inv, err := s.InviteByToken(ctx, raw)
	if err != nil {
		return nil, "", err
	}
	email, err = NormalizeEmail(email)
	if err != nil {
		return nil, "", err
	}
	hash, err := HashPassword(password)
	if err != nil {
		return nil, "", err
	}
	now := s.clock.Now()
	u := &User{Email: email, Name: inv.Name, Role: inv.Role, PasswordHash: hash, Active: true, CreatedAt: now, UpdatedAt: now}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.store.insertUser(ctx, tx, u); err != nil {
			return err
		}
		return s.store.consumeInvite(ctx, tx, inv.ID, u.ID, now)
	})
	if err != nil {
		return nil, "", err
	}
	token, err := s.createSession(ctx, u.ID, userAgent, ip)
	if err != nil {
		return nil, "", err
	}
	return u, token, nil
}

func (s *Service) SetRole(ctx context.Context, actorID, userID int64, role Role) error {
	if !role.Valid() {
		return ErrInvalidRole
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		u, err := s.store.userByID(ctx, tx, userID)
		if err != nil {
			return err
		}
		if u.Role == RoleAdmin && role != RoleAdmin && u.Active {
			if err := s.guardLastAdmin(ctx, tx); err != nil {
				return err
			}
		}
		return s.store.updateUser(ctx, tx, userID, s.clock.Now(), `role = ?`, role)
	})
}

func (s *Service) SetActive(ctx context.Context, actorID, userID int64, active bool) error {
	if actorID == userID && !active {
		return ErrSelf
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		u, err := s.store.userByID(ctx, tx, userID)
		if err != nil {
			return err
		}
		if !active && u.Role == RoleAdmin && u.Active {
			if err := s.guardLastAdmin(ctx, tx); err != nil {
				return err
			}
		}
		return s.store.updateUser(ctx, tx, userID, s.clock.Now(), `active = ?`, active)
	})
	if err != nil {
		return err
	}
	if !active {
		return s.store.deleteSession(ctx, `user_id = ?`, userID)
	}
	return nil
}

func (s *Service) ResetPassword(ctx context.Context, actorID, userID int64) (string, error) {
	if actorID == userID {
		return "", ErrSelf
	}
	temp, err := NewTempPassword()
	if err != nil {
		return "", err
	}
	hash, err := HashPassword(temp)
	if err != nil {
		return "", err
	}
	if err := s.store.updateUser(ctx, s.store.db, userID, s.clock.Now(), `password_hash = ?, must_change_password = 1, failed_logins = 0, locked_until = NULL`, hash); err != nil {
		return "", err
	}
	if err := s.store.deleteSession(ctx, `user_id = ?`, userID); err != nil {
		return "", err
	}
	return temp, nil
}

func (s *Service) guardLastAdmin(ctx context.Context, tx *sql.Tx) error {
	n, err := s.store.countActiveAdmins(ctx, tx)
	if err != nil {
		return err
	}
	if n <= 1 {
		return ErrLastAdmin
	}
	return nil
}

func (s *Service) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

var ErrInvalidEmail = errors.New("invalid email")

func NormalizeEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s || len(s) > 254 {
		return "", ErrInvalidEmail
	}
	return s, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
