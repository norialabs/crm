package models

import (
	"time"
	"uuid"

	"go.laravel.com/model"
)

type BillingPeriod string

const (
	BillingOneOff    BillingPeriod = "one_off"
	BillingMonthly   BillingPeriod = "monthly"
	BillingQuarterly BillingPeriod = "quarterly"
	BillingYearly    BillingPeriod = "yearly"
)

var BillingPeriods = []BillingPeriod{BillingOneOff, BillingMonthly, BillingQuarterly, BillingYearly}

type Product struct {
	model.Model

	ID            uuid.UUID     `json:"id"`
	WorkspaceID   uuid.UUID     `json:"workspace_id"`
	Name          string        `json:"name"`
	Code          string        `json:"code"`
	Description   *string       `json:"description"`
	PriceMinor    int64         `json:"price_minor" db:",default"`
	Currency      string        `json:"currency"`
	BillingPeriod BillingPeriod `json:"billing_period"`
	ImportID      *uuid.UUID    `json:"import_id"`
	ArchivedAt    *time.Time    `json:"archived_at"`
	CreatedAt     time.Time     `json:"created_at"`
	UpdatedAt     time.Time     `json:"updated_at"`
}

func ActiveProducts(q *model.Builder[Product]) *model.Builder[Product] {
	return q.WhereNull("archived_at")
}
