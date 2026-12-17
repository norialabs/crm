package models

import (
	"fmt"
	"time"
	"uuid"

	"go.laravel.com/crypt"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

type ForecastCategory string

const (
	ForecastPipeline ForecastCategory = "pipeline"
	ForecastBestCase ForecastCategory = "best_case"
	ForecastCommit   ForecastCategory = "commit"
	ForecastOmitted  ForecastCategory = "omitted"
)

var ForecastCategories = []ForecastCategory{ForecastPipeline, ForecastBestCase, ForecastCommit, ForecastOmitted}

func CategoryFor(deal Deal, probability int16) ForecastCategory {
	if deal.ForecastCategory != nil {
		return *deal.ForecastCategory
	}

	switch {
	case probability >= 80:
		return ForecastCommit
	case probability >= 50:
		return ForecastBestCase
	}

	return ForecastPipeline
}

type QuoteStatus string

const (
	QuoteDraft    QuoteStatus = "draft"
	QuoteSent     QuoteStatus = "sent"
	QuoteAccepted QuoteStatus = "accepted"
	QuoteDeclined QuoteStatus = "declined"
)

type Quote struct {
	model.Model

	ID                  uuid.UUID                `json:"id"`
	WorkspaceID         uuid.UUID                `json:"workspace_id"`
	DealID              uuid.UUID                `json:"deal_id"`
	Number              int32                    `json:"number"`
	Title               string                   `json:"title"`
	Status              QuoteStatus              `json:"status" db:",default"`
	Currency            string                   `json:"currency"`
	SubtotalMinor       int64                    `json:"subtotal_minor" db:",default"`
	DiscountMinor       int64                    `json:"discount_minor" db:",default"`
	TaxBps              int32                    `json:"tax_bps" db:",default"`
	TaxMinor            int64                    `json:"tax_minor" db:",default"`
	TotalMinor          int64                    `json:"total_minor" db:",default"`
	ValidUntil          date.Date                `json:"valid_until"`
	Notes               *string                  `json:"notes"`
	Terms               *string                  `json:"terms"`
	PublicToken         *crypt.Encrypted[string] `json:"-"`
	TokenHash           *string                  `json:"-"`
	CreatorID           uuid.UUID                `json:"creator_id"`
	SentAt              *time.Time               `json:"sent_at"`
	ViewedAt            *time.Time               `json:"viewed_at"`
	AcceptedAt          *time.Time               `json:"accepted_at"`
	AcceptedName        *string                  `json:"accepted_name"`
	AcceptedEmail       *string                  `json:"accepted_email"`
	AcceptedIP          *string                  `json:"-" db:"accepted_ip"`
	DeclinedAt          *time.Time               `json:"declined_at"`
	DeclinedReason      *string                  `json:"declined_reason"`
	ApprovalRequestedAt *time.Time               `json:"approval_requested_at"`
	ApprovalRequesterID *uuid.UUID               `json:"approval_requester_id"`
	ApprovedAt          *time.Time               `json:"approved_at"`
	ApproverID          *uuid.UUID               `json:"approver_id"`
	ApprovedDiscountBps *int32                   `json:"approved_discount_bps"`
	Metadata            db.JSON[JSONObject]      `json:"metadata,omitzero" db:",default"`
	DeletedAt           *time.Time               `json:"deleted_at"`
	CreatedAt           time.Time                `json:"created_at"`
	UpdatedAt           time.Time                `json:"updated_at"`

	Deal    *Deal       `json:"deal,omitzero" model:"belongs_to"`
	Creator *User       `json:"creator,omitzero" model:"belongs_to,foreign_key=creator_id"`
	Lines   []QuoteLine `json:"lines,omitzero" model:"has_many"`
}

func LiveQuotes(q *model.Builder[Quote]) *model.Builder[Quote] {
	return q.WhereNull("deleted_at")
}

func (q Quote) Reference() string {
	return fmt.Sprintf("Q-%04d", q.Number)
}

func (q Quote) Expired(today date.Date) bool {
	return q.Status == QuoteSent && today.After(q.ValidUntil)
}

type QuoteLine struct {
	model.Model

	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	QuoteID        uuid.UUID  `json:"quote_id"`
	ProductID      *uuid.UUID `json:"product_id"`
	Name           string     `json:"name"`
	Description    *string    `json:"description"`
	Quantity       int32      `json:"quantity" db:",default"`
	UnitPriceMinor int64      `json:"unit_price_minor"`
	Currency       string     `json:"currency"`
	DiscountBps    int32      `json:"discount_bps" db:",default"`
	TotalMinor     int64      `json:"total_minor"`
	Position       int32      `json:"position" db:",default"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

func LineTotal(quantity int32, unitPriceMinor int64, discountBps int32) int64 {
	return DealProduct{Quantity: quantity, UnitPriceMinor: unitPriceMinor, DiscountBps: discountBps}.TotalMinor()
}

type Quota struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	UserID      uuid.UUID `json:"user_id"`
	PeriodOn    date.Date `json:"period_on"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
