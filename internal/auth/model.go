package auth

import (
	"errors"
	"time"
)

type Role string

const (
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

func (r Role) Valid() bool { return r == RoleAdmin || r == RoleMember }

type User struct {
	ID                 int64
	Email              string
	Name               string
	Role               Role
	Locale             string
	PasswordHash       string
	TOTPSecret         string
	MustChangePassword bool
	Active             bool
	FailedLogins       int
	LockedUntil        *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (u *User) IsAdmin() bool { return u != nil && u.Role == RoleAdmin }

type Session struct {
	ID         int64
	UserID     int64
	TokenHash  string
	UserAgent  string
	IP         string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

type Invite struct {
	ID        int64
	TokenHash string
	Name      string
	Role      Role
	CreatedBy int64
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
	UsedBy    *int64
	RevokedAt *time.Time
}

func (i *Invite) Usable(now time.Time) bool {
	return i.UsedAt == nil && i.RevokedAt == nil && now.Before(i.ExpiresAt)
}

type Household struct {
	Name              string
	Currency          string
	DefaultSizeSystem string
	DefaultLocale     string
	Timezone          string
	Latitude          *float64
	Longitude         *float64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

var (
	ErrNotFound           = errors.New("not found")
	ErrSetupDone          = errors.New("setup already completed")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrLocked             = errors.New("account locked")
	ErrInactive           = errors.New("account inactive")
	ErrEmailTaken         = errors.New("email already registered")
	ErrInviteInvalid      = errors.New("invite invalid")
	ErrLastAdmin          = errors.New("cannot remove the last admin")
	ErrSelf               = errors.New("cannot apply to yourself")
	ErrInvalidRole        = errors.New("invalid role")
	ErrWrongPassword      = errors.New("current password incorrect")
)
