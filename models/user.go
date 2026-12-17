package models

import (
	"context"
	"regexp"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/auth"
	"go.laravel.com/crypt"
	"go.laravel.com/model"
)

type User struct {
	model.Model

	ID              uuid.UUID  `json:"id"`
	Name            string     `json:"name"`
	Email           string     `json:"email"`
	EmailVerifiedAt *time.Time `json:"email_verified_at"`
	Phone           *string    `json:"phone"`
	TelegramChat    *string    `json:"-" db:"telegram_chat"`
	WhatsAppPhone   *string    `json:"-" db:"whatsapp_phone"`
	AvatarPath      *string    `json:"avatar"`
	Password        *string    `json:"-"`
	RememberToken   *string    `json:"-"`

	TwoFactorSecret        *crypt.Encrypted[string]   `json:"-"`
	TwoFactorRecoveryCodes *crypt.Encrypted[[]string] `json:"-"`
	TwoFactorConfirmedAt   *time.Time                 `json:"two_factor_confirmed_at"`
	TwoFactorLastStep      *int64                     `json:"-"`

	PlatformRole *PlatformRole `json:"platform_role"`
	RetiredAt    *time.Time    `json:"-"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

func (u User) AuthIdentifier() string {
	return u.ID.String()
}

func (u User) AuthPassword() string {
	if u.Password == nil {
		return ""
	}

	return *u.Password
}

func (u User) AuthRememberToken() string {
	if u.RememberToken == nil {
		return ""
	}

	return *u.RememberToken
}

func (u User) HasVerifiedEmail() bool {
	return u.EmailVerifiedAt != nil
}

func (u User) EmailForVerification() string {
	return u.Email
}

func CurrentUser(ctx context.Context) *User {
	return auth.User[User](ctx)
}

func (u User) IsPlatformOwner() bool {
	return u.PlatformRole != nil && *u.PlatformRole == PlatformOwner && u.RetiredAt == nil
}

type PlatformRole string

const PlatformOwner PlatformRole = "owner"

var PlatformRoles = []PlatformRole{PlatformOwner}

var phoneSeparators = strings.NewReplacer(" ", "", "-", "", ".", "", "(", "", ")", "")

var e164 = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

func NormalizePhone(raw string) (string, bool) {
	phone := phoneSeparators.Replace(strings.TrimSpace(raw))
	if strings.HasPrefix(phone, "00") {
		phone = "+" + phone[2:]
	}

	return phone, e164.MatchString(phone)
}

type UserIdentity struct {
	model.Model

	ID        uuid.UUID `json:"id"`
	UserID    uuid.UUID `json:"user_id"`
	Provider  string    `json:"provider"`
	Subject   string    `json:"-"`
	Email     *string   `json:"email"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (UserIdentity) TableName() string {
	return "user_identities"
}

func (u User) HasTwoFactor() bool {
	return u.TwoFactorConfirmedAt != nil && u.TwoFactorSecret != nil
}

type Passkey struct {
	model.Model

	ID           uuid.UUID  `json:"id"`
	UserID       uuid.UUID  `json:"user_id"`
	Name         string     `json:"name"`
	CredentialID string     `json:"-"`
	PublicKey    string     `json:"-"`
	Algorithm    int32      `json:"algorithm"`
	SignCount    int64      `json:"-" db:",default"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type Notification struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	UserID      uuid.UUID  `json:"user_id"`
	Kind        string     `json:"kind"`
	Title       string     `json:"title"`
	Body        *string    `json:"body"`
	URL         string     `json:"url" db:"url"`
	ReadAt      *time.Time `json:"read_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func UnreadNotifications(q *model.Builder[Notification]) *model.Builder[Notification] {
	return q.WhereNull("read_at")
}

type NotificationPreference struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	UserID      uuid.UUID `json:"user_id"`
	Kind        string    `json:"kind"`
	InApp       bool      `json:"in_app" db:"in_app"`
	Email       bool      `json:"email"`
	SMS         bool      `json:"sms" db:"sms,default"`
	WhatsApp    bool      `json:"whatsapp" db:"whatsapp,default"`
	Telegram    bool      `json:"telegram" db:"telegram,default"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
