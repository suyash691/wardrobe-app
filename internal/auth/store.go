package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type store struct{ db *sql.DB }

const timeLayout = time.RFC3339Nano

func ts(t time.Time) string { return t.UTC().Format(timeLayout) }

func tsPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}

func parseTS(s string) (time.Time, error) { return time.Parse(timeLayout, s) }

func parseTSPtr(s sql.NullString) (*time.Time, error) {
	if !s.Valid {
		return nil, nil
	}
	t, err := parseTS(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

const userCols = `id, email, name, role, locale, password_hash, totp_secret, must_change_password, active, failed_logins, locked_until, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanUser(r rowScanner) (*User, error) {
	var u User
	var locked sql.NullString
	var created, updated string
	err := r.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Locale, &u.PasswordHash, &u.TOTPSecret, &u.MustChangePassword, &u.Active, &u.FailedLogins, &locked, &created, &updated)
	if err != nil {
		return nil, err
	}
	if u.LockedUntil, err = parseTSPtr(locked); err != nil {
		return nil, err
	}
	if u.CreatedAt, err = parseTS(created); err != nil {
		return nil, err
	}
	if u.UpdatedAt, err = parseTS(updated); err != nil {
		return nil, err
	}
	return &u, nil
}

func (s store) countUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s store) countActiveAdmins(ctx context.Context, tx *sql.Tx) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin' AND active = 1`).Scan(&n)
	return n, err
}

func (s store) insertUser(ctx context.Context, tx *sql.Tx, u *User) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO users (email, name, role, locale, password_hash, must_change_password, active, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.Email, u.Name, u.Role, u.Locale, u.PasswordHash, u.MustChangePassword, u.Active, ts(u.CreatedAt), ts(u.UpdatedAt))
	if isUnique(err) {
		return ErrEmailTaken
	}
	if err != nil {
		return err
	}
	u.ID, err = res.LastInsertId()
	return err
}

func (s store) userByEmail(ctx context.Context, email string) (*User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE email = ?`, email))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s store) userByID(ctx context.Context, q querier, id int64) (*User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s store) users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

func (s store) updateUser(ctx context.Context, exec execer, id int64, now time.Time, set string, args ...any) error {
	args = append(args, ts(now), id)
	res, err := exec.ExecContext(ctx, `UPDATE users SET `+set+`, updated_at = ? WHERE id = ?`, args...)
	if isUnique(err) {
		return ErrEmailTaken
	}
	if err != nil {
		return err
	}
	return affected(res)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func affected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s store) insertSession(ctx context.Context, sess *Session) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO sessions (user_id, token_hash, user_agent, ip, created_at, last_seen_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		sess.UserID, sess.TokenHash, sess.UserAgent, sess.IP, ts(sess.CreatedAt), ts(sess.LastSeenAt), ts(sess.ExpiresAt))
	if err != nil {
		return err
	}
	sess.ID, err = res.LastInsertId()
	return err
}

const sessionCols = `id, user_id, token_hash, user_agent, ip, created_at, last_seen_at, expires_at`

func scanSession(r rowScanner) (*Session, error) {
	var sess Session
	var created, seen, expires string
	if err := r.Scan(&sess.ID, &sess.UserID, &sess.TokenHash, &sess.UserAgent, &sess.IP, &created, &seen, &expires); err != nil {
		return nil, err
	}
	var err error
	if sess.CreatedAt, err = parseTS(created); err != nil {
		return nil, err
	}
	if sess.LastSeenAt, err = parseTS(seen); err != nil {
		return nil, err
	}
	if sess.ExpiresAt, err = parseTS(expires); err != nil {
		return nil, err
	}
	return &sess, nil
}

func (s store) sessionByHash(ctx context.Context, hash string) (*Session, error) {
	sess, err := scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE token_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return sess, err
}

func (s store) sessionsByUser(ctx context.Context, userID int64, now time.Time) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE user_id = ? AND expires_at > ? ORDER BY last_seen_at DESC`, userID, ts(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sess)
	}
	return out, rows.Err()
}

func (s store) touchSession(ctx context.Context, id int64, seen, expires time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ?, expires_at = ? WHERE id = ?`, ts(seen), ts(expires), id)
	return err
}

func (s store) deleteSession(ctx context.Context, where string, args ...any) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE `+where, args...)
	return err
}

func (s store) deleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, ts(now))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

const inviteCols = `id, token_hash, name, role, created_by, created_at, expires_at, used_at, used_by, revoked_at`

func scanInvite(r rowScanner) (*Invite, error) {
	var inv Invite
	var created, expires string
	var used, revoked sql.NullString
	var usedBy sql.NullInt64
	if err := r.Scan(&inv.ID, &inv.TokenHash, &inv.Name, &inv.Role, &inv.CreatedBy, &created, &expires, &used, &usedBy, &revoked); err != nil {
		return nil, err
	}
	var err error
	if inv.CreatedAt, err = parseTS(created); err != nil {
		return nil, err
	}
	if inv.ExpiresAt, err = parseTS(expires); err != nil {
		return nil, err
	}
	if inv.UsedAt, err = parseTSPtr(used); err != nil {
		return nil, err
	}
	if inv.RevokedAt, err = parseTSPtr(revoked); err != nil {
		return nil, err
	}
	if usedBy.Valid {
		inv.UsedBy = &usedBy.Int64
	}
	return &inv, nil
}

func (s store) insertInvite(ctx context.Context, inv *Invite) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO invites (token_hash, name, role, created_by, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		inv.TokenHash, inv.Name, inv.Role, inv.CreatedBy, ts(inv.CreatedAt), ts(inv.ExpiresAt))
	if err != nil {
		return err
	}
	inv.ID, err = res.LastInsertId()
	return err
}

func (s store) inviteByHash(ctx context.Context, hash string) (*Invite, error) {
	inv, err := scanInvite(s.db.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE token_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return inv, err
}

func (s store) pendingInvites(ctx context.Context, now time.Time) ([]Invite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE used_at IS NULL AND revoked_at IS NULL AND expires_at > ? ORDER BY created_at DESC`, ts(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		inv, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *inv)
	}
	return out, rows.Err()
}

func (s store) revokeInvite(ctx context.Context, id int64, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE invites SET revoked_at = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL`, ts(now), id)
	if err != nil {
		return err
	}
	return affected(res)
}

// Marks the invite used only if still unused, so two concurrent accepts
// cannot both succeed.
func (s store) consumeInvite(ctx context.Context, tx *sql.Tx, id, userID int64, now time.Time) error {
	res, err := tx.ExecContext(ctx, `UPDATE invites SET used_at = ?, used_by = ? WHERE id = ? AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?`,
		ts(now), userID, id, ts(now))
	if err != nil {
		return err
	}
	if err := affected(res); err != nil {
		return ErrInviteInvalid
	}
	return nil
}

func (s store) insertHousehold(ctx context.Context, tx *sql.Tx, h *Household) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO household (id, name, currency, default_size_system, default_locale, timezone, created_at, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?)`, h.Name, h.Currency, h.DefaultSizeSystem, h.DefaultLocale, h.Timezone, ts(h.CreatedAt), ts(h.UpdatedAt))
	return err
}

func (s store) household(ctx context.Context) (*Household, error) {
	var h Household
	var created, updated string
	var lat, lon sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `SELECT name, currency, default_size_system, default_locale, timezone, latitude, longitude, created_at, updated_at FROM household WHERE id = 1`).
		Scan(&h.Name, &h.Currency, &h.DefaultSizeSystem, &h.DefaultLocale, &h.Timezone, &lat, &lon, &created, &updated)
	if lat.Valid {
		h.Latitude = &lat.Float64
	}
	if lon.Valid {
		h.Longitude = &lon.Float64
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if h.CreatedAt, err = parseTS(created); err != nil {
		return nil, fmt.Errorf("household created_at: %w", err)
	}
	if h.UpdatedAt, err = parseTS(updated); err != nil {
		return nil, fmt.Errorf("household updated_at: %w", err)
	}
	return &h, nil
}
