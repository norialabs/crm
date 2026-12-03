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

func (c Contact) FullName() string {
	if c.LastName == nil {
		return c.FirstName
	}

	return c.FirstName + " " + *c.LastName
}
