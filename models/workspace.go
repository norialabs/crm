package models

import (
	"strings"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/model"
)

type Workspace struct {
	ID                   uuid.UUID                `json:"id"`
	Name                 string                   `json:"name"`
	Slug                 string                   `json:"slug"`
	Currency             string                   `json:"currency"`
	Timezone             string                   `json:"timezone" db:",default"`
	TelegramChat         *string                  `json:"telegram_chat"`
	Visibility           Visibility               `json:"member_visibility" db:"member_visibility,default"`
	QuoteTerms           *string                  `json:"quote_terms"`
	TaxBps               int32                    `json:"tax_bps" db:",default"`
	ReachSigningSecret   *crypt.Encrypted[string] `json:"-"`
	AIEnabled            bool                     `json:"ai_enabled" db:"ai_enabled,default"`
	AIModel              *string                  `json:"ai_model" db:"ai_model"`
	MessageRetentionDays *int32                   `json:"message_retention_days"`
	OutreachNeedsConsent bool                     `json:"outreach_needs_consent" db:",default"`
	CreatedAt            time.Time                `json:"created_at"`
	UpdatedAt            time.Time                `json:"updated_at"`
}

func (w Workspace) TelegramRoute() string {
	if w.TelegramChat == nil || strings.TrimSpace(*w.TelegramChat) == "" {
		return ""
	}

	return *w.TelegramChat
}

type Visibility string

const (
	VisibleToEveryone Visibility = "everyone"
	VisibleToTeam     Visibility = "team"
	VisibleToOwner    Visibility = "own"
)

var Visibilities = []Visibility{VisibleToEveryone, VisibleToTeam, VisibleToOwner}

type Team struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Members []TeamMember `json:"members,omitzero" model:"has_many"`
}

func LiveTeams(q *model.Builder[Team]) *model.Builder[Team] {
	return q.WhereNull("deleted_at")
}

type TeamMember struct {
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	TeamID      uuid.UUID `json:"team_id"`
	UserID      uuid.UUID `json:"user_id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	User *User `json:"user,omitzero" model:"belongs_to"`
}

type TokenAbility string

const (
	AbilityRead  TokenAbility = "read"
	AbilityWrite TokenAbility = "write"
	AbilitySCIM  TokenAbility = "scim"
)

type APIToken struct {
	ID          uuid.UUID    `json:"id"`
	WorkspaceID uuid.UUID    `json:"workspace_id"`
	UserID      uuid.UUID    `json:"user_id"`
	Name        string       `json:"name"`
	Prefix      string       `json:"prefix"`
	TokenHash   string       `json:"-"`
	Ability     TokenAbility `json:"ability"`
	LastUsedAt  *time.Time   `json:"last_used_at"`
	ExpiresAt   *time.Time   `json:"expires_at"`
	RevokedAt   *time.Time   `json:"revoked_at"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`

	User *User `json:"user,omitzero" model:"belongs_to"`
}

func (APIToken) TableName() string {
	return "api_tokens"
}

func LiveTokens(q *model.Builder[APIToken]) *model.Builder[APIToken] {
	return q.WhereNull("revoked_at")
}

type WebhookEndpoint struct {
	ID          uuid.UUID               `json:"id"`
	WorkspaceID uuid.UUID               `json:"workspace_id"`
	URL         string                  `json:"url"`
	Description *string                 `json:"description"`
	Events      string                  `json:"events"`
	Secret      crypt.Encrypted[string] `json:"-"`
	CreatorID   uuid.UUID               `json:"creator_id"`
	DisabledAt  *time.Time              `json:"disabled_at"`
	DeletedAt   *time.Time              `json:"deleted_at"`
	CreatedAt   time.Time               `json:"created_at"`
	UpdatedAt   time.Time               `json:"updated_at"`
}

func LiveWebhooks(q *model.Builder[WebhookEndpoint]) *model.Builder[WebhookEndpoint] {
	return q.WhereNull("deleted_at")
}

func (w WebhookEndpoint) Wants(eventType string) bool {
	for _, wanted := range strings.Split(w.Events, ",") {
		wanted = strings.TrimSpace(wanted)
		if wanted == "*" || wanted == eventType {
			return true
		}
		if prefix, ok := strings.CutSuffix(wanted, ".*"); ok && strings.HasPrefix(eventType, prefix+".") {
			return true
		}
	}

	return false
}

type DeliveryStatus string

const (
	DeliveryPending   DeliveryStatus = "pending"
	DeliveryDelivered DeliveryStatus = "delivered"
	DeliveryFailed    DeliveryStatus = "failed"
)

type WebhookDelivery struct {
	ID                uuid.UUID      `json:"id"`
	WorkspaceID       uuid.UUID      `json:"workspace_id"`
	WebhookEndpointID uuid.UUID      `json:"webhook_endpoint_id"`
	RecordEventID     uuid.UUID      `json:"record_event_id"`
	EventType         string         `json:"event_type"`
	Payload           string         `json:"payload"`
	Status            DeliveryStatus `json:"status" db:",default"`
	Attempts          int32          `json:"attempts" db:",default"`
	ResponseStatus    *int32         `json:"response_status"`
	LastError         *string        `json:"last_error"`
	DeliveredAt       *time.Time     `json:"delivered_at"`
	FailedAt          *time.Time     `json:"failed_at"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

func (WebhookDelivery) TableName() string {
	return "webhook_deliveries"
}

type SSOConnection struct {
	ID           uuid.UUID               `json:"id"`
	WorkspaceID  uuid.UUID               `json:"workspace_id"`
	Issuer       string                  `json:"issuer"`
	ClientID     string                  `json:"client_id"`
	ClientSecret crypt.Encrypted[string] `json:"-"`
	EmailDomain  string                  `json:"email_domain"`
	DefaultRole  Role                    `json:"default_role" db:",default"`
	Enforced     bool                    `json:"enforced" db:",default"`
	CreatedAt    time.Time               `json:"created_at"`
	UpdatedAt    time.Time               `json:"updated_at"`
}

func (SSOConnection) TableName() string {
	return "sso_connections"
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
