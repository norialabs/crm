package models

import (
	"strings"
	"time"
	"uuid"

	"go.laravel.com/model"
)

type Workspace struct {
	ID           uuid.UUID `json:"id"`
	Name         string    `json:"name"`
	Slug         string    `json:"slug"`
	Currency     string    `json:"currency"`
	Timezone     string    `json:"timezone" db:",default"`
	TelegramChat *string   `json:"telegram_chat"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

func (w Workspace) TelegramRoute() string {
	if w.TelegramChat == nil || strings.TrimSpace(*w.TelegramChat) == "" {
		return ""
	}

	return *w.TelegramChat
}

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

var Roles = []Role{RoleOwner, RoleAdmin, RoleMember}

func (role Role) CanManageWorkspace() bool {
	return role == RoleOwner || role == RoleAdmin
}

func (role Role) CanGrant(granted Role) bool {
	switch role {
	case RoleOwner:
		return true
	case RoleAdmin:
		return granted != RoleOwner
	}

	return false
}

type Membership struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	UserID      uuid.UUID  `json:"user_id"`
	Role        Role       `json:"role"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	User      *User      `json:"user,omitzero" model:"belongs_to"`
	Workspace *Workspace `json:"workspace,omitzero" model:"belongs_to"`
}

func LiveMemberships(q *model.Builder[Membership]) *model.Builder[Membership] {
	return q.WhereNull("deleted_at")
}

type Invitation struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Email       string     `json:"email"`
	Role        Role       `json:"role"`
	TokenHash   string     `json:"-"`
	InviterID   uuid.UUID  `json:"inviter_id"`
	ExpiresAt   time.Time  `json:"expires_at"`
	AcceptedAt  *time.Time `json:"accepted_at"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Inviter   *User      `json:"inviter,omitzero" model:"belongs_to,foreign_key=inviter_id"`
	Workspace *Workspace `json:"workspace,omitzero" model:"belongs_to"`
}

func PendingInvitations(q *model.Builder[Invitation]) *model.Builder[Invitation] {
	return q.WhereNull("deleted_at").WhereNull("accepted_at").WhereFuture("expires_at")
}
