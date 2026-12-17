package models

import (
	"go.laravel.com/model"
	"time"
	"uuid"
)

type TransferKind string

const (
	TransferCompanies   TransferKind = "companies"
	TransferContacts    TransferKind = "contacts"
	TransferPartners    TransferKind = "partners"
	TransferProducts    TransferKind = "products"
	TransferDeals       TransferKind = "deals"
	TransferActivities  TransferKind = "activities"
	TransferObjects     TransferKind = "objects"
	TransferCommissions TransferKind = "commissions"
)

var TransferKinds = []TransferKind{
	TransferCompanies, TransferContacts, TransferPartners, TransferProducts,
	TransferDeals, TransferActivities, TransferObjects, TransferCommissions,
}

func (kind TransferKind) Importable() bool {
	return kind != TransferCommissions
}

func (kind TransferKind) Label() string {
	switch kind {
	case TransferActivities:
		return "timeline"
	case TransferObjects:
		return "records"
	}
	return string(kind)
}

func TransferKindLabelled(label string) (TransferKind, bool) {
	for _, kind := range TransferKinds {
		if kind.Label() == label {
			return kind, true
		}
	}
	return "", false
}

type Import struct {
	model.Model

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
