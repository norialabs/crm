package models

import (
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

type Channel string

const (
	ChannelEmail    Channel = "email"
	ChannelWhatsApp Channel = "whatsapp"
	ChannelSMS      Channel = "sms"
	ChannelTelegram Channel = "telegram"
)

var Channels = []Channel{ChannelEmail, ChannelWhatsApp, ChannelSMS}
var ConnectionChannels = []Channel{ChannelEmail, ChannelSMS, ChannelWhatsApp, ChannelTelegram}

type ChannelConnection struct {
	model.Model

	ID          uuid.UUID                          `json:"id"`
	WorkspaceID uuid.UUID                          `json:"workspace_id"`
	Channel     Channel                            `json:"channel"`
	Provider    string                             `json:"provider" db:",default"`
	Name        string                             `json:"name" db:",default"`
	IsDefault   bool                               `json:"is_default" db:",default"`
	Enabled     bool                               `json:"enabled" db:",default"`
	Status      string                             `json:"status" db:",default"`
	Sender      string                             `json:"sender"`
	Config      db.JSON[JSONObject]                `json:"config,omitzero" db:",default"`
	Credentials crypt.Encrypted[map[string]string] `json:"-"`
	VerifiedAt  *time.Time                         `json:"verified_at"`
	LastError   *string                            `json:"last_error"`
	CreatedAt   time.Time                          `json:"created_at"`
	UpdatedAt   time.Time                          `json:"updated_at"`
}

type MessageStatus string

const (
	MessageQueued    MessageStatus = "queued"
	MessageSent      MessageStatus = "sent"
	MessageDelivered MessageStatus = "delivered"
	MessageRead      MessageStatus = "read"
	MessageFailed    MessageStatus = "failed"
	MessageReceived  MessageStatus = "received"
)

type Message struct {
	model.Model

	ID                  uuid.UUID           `json:"id"`
	WorkspaceID         uuid.UUID           `json:"workspace_id"`
	Channel             Channel             `json:"channel"`
	Direction           string              `json:"direction"`
	Provider            string              `json:"provider"`
	ExternalID          *string             `json:"-"`
	ThreadKey           *string             `json:"thread_key"`
	FromAddress         *string             `json:"from_address"`
	FromName            *string             `json:"from_name"`
	ToAddresses         *string             `json:"to_addresses"`
	CcAddresses         *string             `json:"cc_addresses"`
	Subject             *string             `json:"subject"`
	BodyText            *string             `json:"body_text"`
	Snippet             *string             `json:"snippet"`
	Status              MessageStatus       `json:"status"`
	Error               *string             `json:"error"`
	SentAt              time.Time           `json:"sent_at"`
	ContactID           *uuid.UUID          `json:"contact_id"`
	CompanyID           *uuid.UUID          `json:"company_id"`
	DealID              *uuid.UUID          `json:"deal_id"`
	PartnerID           *uuid.UUID          `json:"partner_id"`
	MailboxConnectionID *uuid.UUID          `json:"mailbox_connection_id"`
	ChannelConnectionID *uuid.UUID          `json:"channel_connection_id"`
	UserID              *uuid.UUID          `json:"user_id"`
	AIIntent            *string             `json:"ai_intent" db:"ai_intent"`
	TrackingToken       *string             `json:"-" db:"tracking_token"`
	Opens               int32               `json:"opens" db:",default"`
	Clicks              int32               `json:"clicks" db:",default"`
	OpenedAt            *time.Time          `json:"opened_at"`
	ClickedAt           *time.Time          `json:"clicked_at"`
	AISentiment         *string             `json:"ai_sentiment" db:"ai_sentiment"`
	AISummary           *string             `json:"ai_summary" db:"ai_summary"`
	Metadata            db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	DeletedAt           *time.Time          `json:"deleted_at"`
	CreatedAt           time.Time           `json:"created_at"`
	UpdatedAt           time.Time           `json:"updated_at"`

	Contact *Contact `json:"contact,omitzero" model:"belongs_to"`
	Deal    *Deal    `json:"deal,omitzero" model:"belongs_to"`
	User    *User    `json:"user,omitzero" model:"belongs_to"`
}

func LiveMessages(q *model.Builder[Message]) *model.Builder[Message] {
	return q.WhereNull("deleted_at")
}

func WithoutPartnerOnlyMessages(q *model.Builder[Message]) *model.Builder[Message] {
	return q.WhereRaw("(partner_id IS NULL OR deal_id IS NOT NULL OR contact_id IS NOT NULL OR company_id IS NOT NULL)")
}

func HideMessagePartners(rows []Message) {
	for i := range rows {
		row := &rows[i]
		row.PartnerID = nil
		if row.Deal != nil {
			row.Deal.PartnerID, row.Deal.Partner = nil, nil
		}
		if row.Contact != nil {
			row.Contact.PartnerID, row.Contact.Partner = nil, nil
		}
	}
}

const (
	ThreadOpen   = "open"
	ThreadClosed = "closed"

	AIStateActive  = "active"
	AIStatePaused  = "paused"
	AIStateHandoff = "handoff"

	QualNew          = "new"
	QualQualifying   = "qualifying"
	QualQualified    = "qualified"
	QualDisqualified = "disqualified"
)

var QualificationStatuses = []string{QualNew, QualQualifying, QualQualified, QualDisqualified}
var HandoffUrgencies = []string{"low", "normal", "high", "urgent"}

type WhatsAppThread struct {
	model.Model

	ID                   uuid.UUID               `json:"id"`
	WorkspaceID          uuid.UUID               `json:"workspace_id"`
	ChannelConnectionID  *uuid.UUID              `json:"channel_connection_id"`
	ContactID            *uuid.UUID              `json:"contact_id"`
	DealID               *uuid.UUID              `json:"deal_id"`
	ContactPhone         string                  `json:"contact_phone"`
	ContactName          *string                 `json:"contact_name"`
	Status               string                  `json:"status" db:",default"`
	AIState              string                  `json:"ai_state" db:"ai_state,default"`
	AIPausedUntil        *time.Time              `json:"ai_paused_until" db:"ai_paused_until"`
	AINote               *string                 `json:"ai_note" db:"ai_note"`
	HandoffUrgency       *string                 `json:"handoff_urgency"`
	HandoffAt            *time.Time              `json:"handoff_at"`
	Intake               db.JSON[WhatsAppIntake] `json:"-" db:",default"`
	QualificationStatus  string                  `json:"qualification_status" db:",default"`
	QualificationScore   *int32                  `json:"qualification_score"`
	QualificationSummary *string                 `json:"qualification_summary"`
	AssigneeID           *uuid.UUID              `json:"assignee_id"`
	LastInboundAt        *time.Time              `json:"last_inbound_at"`
	LastOutboundAt       *time.Time              `json:"last_outbound_at"`
	LastMessageAt        *time.Time              `json:"last_message_at"`
	UnreadCount          int32                   `json:"unread_count" db:",default"`
	CreatedAt            time.Time               `json:"created_at"`
	UpdatedAt            time.Time               `json:"updated_at"`

	Contact *Contact `json:"contact,omitzero" model:"belongs_to"`
	Deal    *Deal    `json:"deal,omitzero" model:"belongs_to"`
}

func (WhatsAppThread) TableName() string { return "whatsapp_threads" }

type WhatsAppIntake struct {
	Token     string                 `json:"token,omitempty"`
	StartedAt time.Time              `json:"started_at,omitempty"`
	Accept    string                 `json:"accept,omitempty"`
	Decline   string                 `json:"decline,omitempty"`
	Steps     []WhatsAppPlaybookStep `json:"steps,omitempty"`
	Step      int                    `json:"step,omitempty"`
	AskedAt   *time.Time             `json:"asked_at,omitempty"`
	Attempts  int                    `json:"attempts,omitempty"`
	Answers   []string               `json:"answers,omitempty"`
}

func (t WhatsAppThread) WindowOpen(now time.Time) bool {
	return t.LastInboundAt != nil && now.Sub(*t.LastInboundAt) < 24*time.Hour
}

func (t WhatsAppThread) AIActive(now time.Time) bool {
	switch t.AIState {
	case AIStateActive:
		return true
	case AIStatePaused:
		return t.AIPausedUntil != nil && !now.Before(*t.AIPausedUntil)
	default:
		return false
	}
}

type WhatsAppCampaign struct {
	model.Model

	ID                  uuid.UUID  `json:"id"`
	WorkspaceID         uuid.UUID  `json:"workspace_id"`
	ChannelConnectionID *uuid.UUID `json:"channel_connection_id"`
	CreatorID           *uuid.UUID `json:"creator_id"`
	SenderPhoneID       string     `json:"-"`
	SenderBusinessID    string     `json:"-"`
	Name                string     `json:"name"`
	TemplateName        string     `json:"template_name"`
	TemplateLanguage    string     `json:"template_language"`
	TemplateBody        string     `json:"template_body"`
	TemplateFingerprint string     `json:"-"`
	ParameterCount      int        `json:"parameter_count" db:",default"`
	Status              string     `json:"status" db:",default"`
	Revision            int        `json:"revision" db:",default"`
	Excluded            int        `json:"excluded" db:",default"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type WhatsAppCampaignRecipient struct {
	model.Model

	ID          uuid.UUID         `json:"id"`
	WorkspaceID uuid.UUID         `json:"workspace_id"`
	CampaignID  uuid.UUID         `json:"campaign_id"`
	ContactID   uuid.UUID         `json:"contact_id"`
	MessageID   *uuid.UUID        `json:"message_id"`
	Phone       *string           `json:"-"`
	Parameters  db.JSON[[]string] `json:"-" db:",default"`
	Status      string            `json:"status" db:",default"`
	Attempts    int               `json:"attempts" db:",default"`
	RepliedAt   *time.Time        `json:"replied_at"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

func (WhatsAppCampaign) TableName() string { return "whatsapp_campaigns" }

func (WhatsAppCampaignRecipient) TableName() string { return "whatsapp_campaign_recipients" }

type MailboxConnection struct {
	model.Model

	ID               uuid.UUID                `json:"id"`
	WorkspaceID      uuid.UUID                `json:"workspace_id"`
	UserID           uuid.UUID                `json:"user_id"`
	Provider         string                   `json:"provider"`
	Email            string                   `json:"email"`
	AccessToken      crypt.Encrypted[string]  `json:"-"`
	RefreshToken     *crypt.Encrypted[string] `json:"-"`
	ExpiresAt        *time.Time               `json:"-"`
	MailSyncedUntil  *time.Time               `json:"mail_synced_until"`
	CalendarSyncedAt *time.Time               `json:"calendar_synced_at"`
	Status           string                   `json:"status" db:",default"`
	LastError        *string                  `json:"last_error"`
	DeletedAt        *time.Time               `json:"deleted_at"`
	CreatedAt        time.Time                `json:"created_at"`
	UpdatedAt        time.Time                `json:"updated_at"`
}

func LiveMailboxes(q *model.Builder[MailboxConnection]) *model.Builder[MailboxConnection] {
	return q.WhereNull("deleted_at")
}

type BookingConnection struct {
	model.Model

	ID            uuid.UUID               `json:"id"`
	WorkspaceID   uuid.UUID               `json:"workspace_id"`
	UserID        uuid.UUID               `json:"user_id"`
	Provider      string                  `json:"provider"`
	BaseURL       string                  `json:"base_url" db:"base_url"`
	APIKey        crypt.Encrypted[string] `json:"-" db:"api_key"`
	Username      *string                 `json:"username"`
	WebhookID     *string                 `json:"-"`
	WebhookSecret crypt.Encrypted[string] `json:"-"`
	Status        string                  `json:"status" db:",default"`
	LastError     *string                 `json:"last_error"`
	LastBookingAt *time.Time              `json:"last_booking_at"`
	DeletedAt     *time.Time              `json:"deleted_at"`
	CreatedAt     time.Time               `json:"created_at"`
	UpdatedAt     time.Time               `json:"updated_at"`
}

func LiveBookingConnections(q *model.Builder[BookingConnection]) *model.Builder[BookingConnection] {
	return q.WhereNull("deleted_at")
}

type MessageTemplate struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	Channel     Channel    `json:"channel"`
	Subject     *string    `json:"subject"`
	Body        string     `json:"body"`
	CreatorID   uuid.UUID  `json:"creator_id"`
	Shared      bool       `json:"shared" db:",default"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Creator *User `json:"creator,omitzero" model:"belongs_to,foreign_key=creator_id"`
}

func LiveTemplates(q *model.Builder[MessageTemplate]) *model.Builder[MessageTemplate] {
	return q.WhereNull("deleted_at")
}
