package models

import (
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

type Company struct {
	model.Model

	DiscoverySourceURL *string             `json:"discovery_source_url"`
	DiscoveredAt       *time.Time          `json:"discovered_at"`
	PhoneSourceURL     *string             `json:"phone_source_url"`
	PhoneSourceAt      *time.Time          `json:"phone_source_at"`
	EmailSourceURL     *string             `json:"email_source_url"`
	EmailSourceAt      *time.Time          `json:"email_source_at"`
	ID                 uuid.UUID           `json:"id"`
	WorkspaceID        uuid.UUID           `json:"workspace_id"`
	Name               string              `json:"name"`
	Website            *string             `json:"website"`
	WebsiteStatus      *string             `json:"website_status"`
	WebsiteCheckedAt   *time.Time          `json:"website_checked_at"`
	WebsiteCheckedURL  *string             `json:"website_checked_url"`
	OutreachOptedOutAt *time.Time          `json:"outreach_opted_out_at"`
	Email              *string             `json:"email"`
	Phone              *string             `json:"phone"`
	City               *string             `json:"city"`
	Country            *string             `json:"country"`
	OwnerID            *uuid.UUID          `json:"owner_id"`
	Notes              *string             `json:"notes"`
	Score              *int16              `json:"score"`
	ScoreWhy           *string             `json:"score_reasons" db:"score_reasons"`
	Metadata           db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	ImportID           *uuid.UUID          `json:"import_id"`
	DeletedAt          *time.Time          `json:"deleted_at"`
	CreatedAt          time.Time           `json:"created_at"`
	UpdatedAt          time.Time           `json:"updated_at"`

	Owner *User `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
}

func LiveCompanies(q *model.Builder[Company]) *model.Builder[Company] {
	return q.WhereNull("deleted_at")
}

type Contact struct {
	model.Model

	ID          uuid.UUID           `json:"id"`
	WorkspaceID uuid.UUID           `json:"workspace_id"`
	CompanyID   *uuid.UUID          `json:"company_id"`
	PartnerID   *uuid.UUID          `json:"partner_id"`
	FirstName   string              `json:"first_name"`
	LastName    *string             `json:"last_name"`
	JobTitle    *string             `json:"job_title"`
	Email       *string             `json:"email"`
	Phone       *string             `json:"phone"`
	OwnerID     *uuid.UUID          `json:"owner_id"`
	Notes       *string             `json:"notes"`
	Score       *int16              `json:"score"`
	ScoreWhy    *string             `json:"score_reasons" db:"score_reasons"`
	Metadata    db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	ImportID    *uuid.UUID          `json:"import_id"`
	DeletedAt   *time.Time          `json:"deleted_at"`
	CreatedAt   time.Time           `json:"created_at"`
	UpdatedAt   time.Time           `json:"updated_at"`

	Company *Company `json:"company,omitzero" model:"belongs_to"`
	Partner *Partner `json:"partner,omitzero" model:"belongs_to"`
	Owner   *User    `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
}

func LiveContacts(q *model.Builder[Contact]) *model.Builder[Contact] {
	return q.WhereNull("deleted_at")
}

func (c *Contact) ForgetPartner() {
	c.PartnerID, c.Partner = nil, nil
}

func (c Contact) FullName() string {
	if c.LastName == nil {
		return c.FirstName
	}

	return c.FirstName + " " + *c.LastName
}

type Consent struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	ContactID   uuid.UUID  `json:"contact_id"`
	Channel     string     `json:"channel"`
	Status      string     `json:"status"`
	Basis       string     `json:"basis"`
	Source      string     `json:"source"`
	Note        *string    `json:"note"`
	RecorderID  *uuid.UUID `json:"recorder_id"`
	RecordedAt  time.Time  `json:"recorded_at"`

	Recorder *User `json:"recorder,omitzero" model:"belongs_to,foreign_key=recorder_id"`
}

func (Consent) TableName() string {
	return "contact_consents"
}

var ConsentChannels = []string{"email", "whatsapp", "sms", "phone"}

var ConsentBases = []string{"consent", "contract", "legitimate_interest", "legal_obligation"}

type DataRequest struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	ContactID   uuid.UUID `json:"contact_id"`
	Kind        string    `json:"kind"`
	HandlerID   uuid.UUID `json:"handler_id"`
	Note        *string   `json:"note"`
	CompletedAt time.Time `json:"completed_at"`

	Handler *User `json:"handler,omitzero" model:"belongs_to,foreign_key=handler_id"`
}
