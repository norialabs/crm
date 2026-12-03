package models

import (
	"time"
	"uuid"
)

type TransferKind string

const (
	TransferOrganizations TransferKind = "organizations"
	TransferContacts      TransferKind = "contacts"
	TransferPartners      TransferKind = "partners"
	TransferProducts      TransferKind = "products"
	TransferDeals         TransferKind = "deals"
	TransferActivities    TransferKind = "activities"
	TransferCommissions   TransferKind = "commissions"
)

var TransferKinds = []TransferKind{
	TransferOrganizations, TransferContacts, TransferPartners, TransferProducts,
	TransferDeals, TransferActivities, TransferCommissions,
}

func (kind TransferKind) Importable() bool {
	return kind != TransferCommissions
}

func (kind TransferKind) Label() string {
	return string(kind)
}

type Import struct {
	ID           uuid.UUID    `json:"id"`
	WorkspaceID  uuid.UUID    `json:"workspace_id"`
	Kind         TransferKind `json:"kind"`
	FileName     string       `json:"file_name"`
	ImporterID   uuid.UUID    `json:"importer_id"`
	CreatedCount int32        `json:"created_count" db:",default"`
	UpdatedCount int32        `json:"updated_count" db:",default"`
	SkippedCount int32        `json:"skipped_count" db:",default"`
	UndoneAt     *time.Time   `json:"undone_at"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`

	Importer *User `json:"importer,omitzero" model:"belongs_to,foreign_key=importer_id"`
}
