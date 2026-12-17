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
	model.Model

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
	model.Model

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
	model.Model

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

type PortalUser struct {
	model.Model

	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	PartnerID      uuid.UUID  `json:"partner_id"`
	Email          string     `json:"email"`
	Name           string     `json:"name"`
	InviterID      uuid.UUID  `json:"inviter_id"`
	LastSignedInAt *time.Time `json:"last_signed_in_at"`
	DeletedAt      *time.Time `json:"deleted_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`

	Partner *Partner `json:"partner,omitzero" model:"belongs_to"`
}

func LivePortalUsers(q *model.Builder[PortalUser]) *model.Builder[PortalUser] {
	return q.WhereNull("deleted_at")
}

type RegistrationStatus string

const (
	RegistrationPending  RegistrationStatus = "pending"
	RegistrationApproved RegistrationStatus = "approved"
	RegistrationRejected RegistrationStatus = "rejected"
)

type DealRegistration struct {
	model.Model

	ID                  uuid.UUID          `json:"id"`
	WorkspaceID         uuid.UUID          `json:"workspace_id"`
	PartnerID           uuid.UUID          `json:"partner_id"`
	PortalUserID        uuid.UUID          `json:"portal_user_id"`
	CompanyName         string             `json:"company_name"`
	ContactName         string             `json:"contact_name"`
	ContactEmail        *string            `json:"contact_email"`
	ContactPhone        *string            `json:"contact_phone"`
	EstimatedValueMinor int64              `json:"estimated_value_minor" db:",default"`
	Currency            string             `json:"currency"`
	ExpectedCloseOn     *date.Date         `json:"expected_close_on"`
	Notes               *string            `json:"notes"`
	Status              RegistrationStatus `json:"status" db:",default"`
	DeciderID           *uuid.UUID         `json:"decider_id"`
	DecidedAt           *time.Time         `json:"decided_at"`
	DecisionNote        *string            `json:"decision_note"`
	DealID              *uuid.UUID         `json:"deal_id"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`

	PortalUser *PortalUser `json:"portal_user,omitzero" model:"belongs_to"`
}
