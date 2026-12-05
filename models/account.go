package models

import (
	"time"
	"uuid"

	"go.laravel.com/model"
)

type Organization struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Name        string     `json:"name"`
	Website     *string    `json:"website"`
	Email       *string    `json:"email"`
	Phone       *string    `json:"phone"`
	City        *string    `json:"city"`
	Country     *string    `json:"country"`
	OwnerID     *uuid.UUID `json:"owner_id"`
	Notes       *string    `json:"notes"`
	Score       *int16     `json:"score"`
	ScoreWhy    *string    `json:"score_reasons" db:"score_reasons"`
	ImportID    *uuid.UUID `json:"import_id"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`

	Owner *User `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
}

func LiveOrganizations(q *model.Builder[Organization]) *model.Builder[Organization] {
	return q.WhereNull("deleted_at")
}

type Contact struct {
	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	OrganizationID *uuid.UUID `json:"organization_id"`
	PartnerID      *uuid.UUID `json:"partner_id"`
	FirstName      string     `json:"first_name"`
	LastName       *string    `json:"last_name"`
	JobTitle       *string    `json:"job_title"`
	Email          *string    `json:"email"`
	Phone          *string    `json:"phone"`
	OwnerID        *uuid.UUID `json:"owner_id"`
	Notes          *string    `json:"notes"`
	Score          *int16     `json:"score"`
	ScoreWhy       *string    `json:"score_reasons" db:"score_reasons"`
	ImportID       *uuid.UUID `json:"import_id"`
	DeletedAt      *time.Time `json:"deleted_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`

	Organization *Organization `json:"organization,omitzero" model:"belongs_to"`
	Partner      *Partner      `json:"partner,omitzero" model:"belongs_to"`
	Owner        *User         `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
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
	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	ContactID   uuid.UUID `json:"contact_id"`
	Kind        string    `json:"kind"`
	HandlerID   uuid.UUID `json:"handler_id"`
	Note        *string   `json:"note"`
	CompletedAt time.Time `json:"completed_at"`

	Handler *User `json:"handler,omitzero" model:"belongs_to,foreign_key=handler_id"`
}
