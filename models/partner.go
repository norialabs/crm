package models

import (
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/model"
)

type PartnerStatus string

const (
	PartnerProspect   PartnerStatus = "prospect"
	PartnerOnboarding PartnerStatus = "onboarding"
	PartnerActive     PartnerStatus = "active"
	PartnerPaused     PartnerStatus = "paused"
	PartnerEnded      PartnerStatus = "ended"
)

var PartnerStatuses = []PartnerStatus{PartnerProspect, PartnerOnboarding, PartnerActive, PartnerPaused, PartnerEnded}

type Partner struct {
	ID            uuid.UUID     `json:"id"`
	WorkspaceID   uuid.UUID     `json:"workspace_id"`
	Name          string        `json:"name"`
	Status        PartnerStatus `json:"status"`
	CommissionBps int32         `json:"commission_bps" db:",default"`
	Website       *string       `json:"website"`
	Email         *string       `json:"email"`
	Phone         *string       `json:"phone"`
	City          *string       `json:"city"`
	Country       *string       `json:"country"`
	OwnerID       *uuid.UUID    `json:"owner_id"`
	JoinedOn      *date.Date    `json:"joined_on"`
	Notes         *string       `json:"notes"`
	ImportID      *uuid.UUID    `json:"import_id"`
	DeletedAt     *time.Time    `json:"deleted_at"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`

	Owner *User `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
}

func LivePartners(q *model.Builder[Partner]) *model.Builder[Partner] {
	return q.WhereNull("deleted_at")
}

type PartnerProduct struct {
	ID            uuid.UUID  `json:"id"`
	WorkspaceID   uuid.UUID  `json:"workspace_id"`
	PartnerID     uuid.UUID  `json:"partner_id"`
	ProductID     uuid.UUID  `json:"product_id"`
	CommissionBps *int32     `json:"commission_bps"`
	DeletedAt     *time.Time `json:"deleted_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	Product *Product `json:"product,omitzero" model:"belongs_to"`
}

func LivePartnerProducts(q *model.Builder[PartnerProduct]) *model.Builder[PartnerProduct] {
	return q.WhereNull("deleted_at")
}

type CommissionStatus string

const (
	CommissionAccrued  CommissionStatus = "accrued"
	CommissionApproved CommissionStatus = "approved"
	CommissionPaid     CommissionStatus = "paid"
	CommissionVoid     CommissionStatus = "void"
)

type Commission struct {
	ID          uuid.UUID        `json:"id"`
	WorkspaceID uuid.UUID        `json:"workspace_id"`
	PartnerID   uuid.UUID        `json:"partner_id"`
	DealID      uuid.UUID        `json:"deal_id"`
	BaseMinor   int64            `json:"base_minor"`
	RateBps     int32            `json:"rate_bps"`
	AmountMinor int64            `json:"amount_minor"`
	Currency    string           `json:"currency"`
	Status      CommissionStatus `json:"status" db:",default"`
	Reference   *string          `json:"reference"`
	ApprovedAt  *time.Time       `json:"approved_at"`
	PaidAt      *time.Time       `json:"paid_at"`
	VoidedAt    *time.Time       `json:"voided_at"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`

	Partner *Partner `json:"partner,omitzero" model:"belongs_to"`
	Deal    *Deal    `json:"deal,omitzero" model:"belongs_to"`
}

func LiveCommissions(q *model.Builder[Commission]) *model.Builder[Commission] {
	return q.WhereNe("status", CommissionVoid)
}

func UnpaidCommissions(q *model.Builder[Commission]) *model.Builder[Commission] {
	return q.WhereIn("status", []CommissionStatus{CommissionAccrued, CommissionApproved})
}
