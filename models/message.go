package models

import (
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/model"
)

type Channel string

const (
	ChannelEmail    Channel = "email"
	ChannelWhatsApp Channel = "whatsapp"
	ChannelSMS      Channel = "sms"
)

var Channels = []Channel{ChannelEmail, ChannelWhatsApp, ChannelSMS}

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
	ID                  uuid.UUID     `json:"id"`
	WorkspaceID         uuid.UUID     `json:"workspace_id"`
	Channel             Channel       `json:"channel"`
	Direction           string        `json:"direction"`
	Provider            string        `json:"provider"`
	ExternalID          *string       `json:"-"`
	ThreadKey           *string       `json:"thread_key"`
	FromAddress         *string       `json:"from_address"`
	FromName            *string       `json:"from_name"`
	ToAddresses         *string       `json:"to_addresses"`
	CcAddresses         *string       `json:"cc_addresses"`
	Subject             *string       `json:"subject"`
	BodyText            *string       `json:"body_text"`
	Snippet             *string       `json:"snippet"`
	Status              MessageStatus `json:"status"`
	Error               *string       `json:"error"`
	SentAt              time.Time     `json:"sent_at"`
	ContactID           *uuid.UUID    `json:"contact_id"`
	OrganizationID      *uuid.UUID    `json:"organization_id"`
	DealID              *uuid.UUID    `json:"deal_id"`
	PartnerID           *uuid.UUID    `json:"partner_id"`
	MailboxConnectionID *uuid.UUID    `json:"mailbox_connection_id"`
	UserID              *uuid.UUID    `json:"user_id"`
	AIIntent            *string       `json:"ai_intent" db:"ai_intent"`
	AISentiment         *string       `json:"ai_sentiment" db:"ai_sentiment"`
	AISummary           *string       `json:"ai_summary" db:"ai_summary"`
	DeletedAt           *time.Time    `json:"deleted_at"`
	CreatedAt           time.Time     `json:"created_at"`
	UpdatedAt           time.Time     `json:"updated_at"`

	Contact *Contact `json:"contact,omitzero" model:"belongs_to"`
	Deal    *Deal    `json:"deal,omitzero" model:"belongs_to"`
	User    *User    `json:"user,omitzero" model:"belongs_to"`
}

func LiveMessages(q *model.Builder[Message]) *model.Builder[Message] {
	return q.WhereNull("deleted_at")
}

type MailboxConnection struct {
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
