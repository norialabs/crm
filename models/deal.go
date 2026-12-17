package models

import (
	"math/big"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
)

type DealStatus string

const (
	DealOpen DealStatus = "open"
	DealWon  DealStatus = "won"
	DealLost DealStatus = "lost"
)

type Deal struct {
	model.Model

	ID               uuid.UUID           `json:"id"`
	WorkspaceID      uuid.UUID           `json:"workspace_id"`
	PipelineID       uuid.UUID           `json:"pipeline_id"`
	PipelineStageID  uuid.UUID           `json:"pipeline_stage_id"`
	Title            string              `json:"title"`
	CompanyID        *uuid.UUID          `json:"company_id"`
	ContactID        *uuid.UUID          `json:"contact_id"`
	PartnerID        *uuid.UUID          `json:"partner_id"`
	OwnerID          uuid.UUID           `json:"owner_id"`
	ValueMinor       int64               `json:"value_minor" db:",default"`
	Currency         string              `json:"currency"`
	BaseValueMinor   int64               `json:"base_value_minor" db:",default"`
	ExpectedCloseOn  *date.Date          `json:"expected_close_on"`
	Status           DealStatus          `json:"status" db:",default"`
	StageEnteredAt   time.Time           `json:"stage_entered_at"`
	ClosedAt         *time.Time          `json:"closed_at"`
	LostReason       *string             `json:"lost_reason"`
	WonReason        *string             `json:"won_reason"`
	Description      *string             `json:"description"`
	ForecastCategory *ForecastCategory   `json:"forecast_category"`
	RotAlertedAt     *time.Time          `json:"rot_alerted_at"`
	HealthScore      *int16              `json:"health_score"`
	HealthReasons    *string             `json:"health_reasons"`
	HealthCheckedAt  *time.Time          `json:"health_checked_at"`
	Metadata         db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	ImportID         *uuid.UUID          `json:"import_id"`
	DeletedAt        *time.Time          `json:"deleted_at"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`

	Pipeline      *Pipeline      `json:"pipeline,omitzero" model:"belongs_to"`
	PipelineStage *PipelineStage `json:"pipeline_stage,omitzero" model:"belongs_to"`
	Company       *Company       `json:"company,omitzero" model:"belongs_to"`
	Contact       *Contact       `json:"contact,omitzero" model:"belongs_to"`
	Partner       *Partner       `json:"partner,omitzero" model:"belongs_to"`
	Owner         *User          `json:"owner,omitzero" model:"belongs_to,foreign_key=owner_id"`
	Products      []DealProduct  `json:"products,omitzero" model:"has_many"`
}

func (d *Deal) ForgetPartner() {
	d.PartnerID, d.Partner = nil, nil
}

func LiveDeals(q *model.Builder[Deal]) *model.Builder[Deal] {
	return q.WhereNull("deleted_at")
}

func OpenDeals(q *model.Builder[Deal]) *model.Builder[Deal] {
	return q.WhereNull("deleted_at").WhereEq("status", DealOpen)
}

type DealProduct struct {
	model.Model

	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	DealID         uuid.UUID  `json:"deal_id"`
	ProductID      uuid.UUID  `json:"product_id"`
	Quantity       int32      `json:"quantity" db:",default"`
	UnitPriceMinor int64      `json:"unit_price_minor"`
	Currency       string     `json:"currency"`
	DiscountBps    int32      `json:"discount_bps" db:",default"`
	DeletedAt      *time.Time `json:"deleted_at"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`

	Product *Product `json:"product,omitzero" model:"belongs_to"`
}

func LiveDealProducts(q *model.Builder[DealProduct]) *model.Builder[DealProduct] {
	return q.WhereNull("deleted_at")
}

func (line DealProduct) TotalMinor() int64 {
	gross := new(big.Int).Mul(big.NewInt(line.UnitPriceMinor), big.NewInt(int64(line.Quantity)))
	net := gross.Mul(gross, big.NewInt(int64(10_000-line.DiscountBps)))

	return clampToInt64(QuoRounded(net, big.NewInt(10_000)))
}

func Share(minor int64, bps int32) int64 {
	amount := new(big.Int).Mul(big.NewInt(minor), big.NewInt(int64(bps)))

	return clampToInt64(QuoRounded(amount, big.NewInt(10_000)))
}

func QuoRounded(n, d *big.Int) *big.Int {
	quotient, remainder := new(big.Int).QuoRem(n, d, new(big.Int))
	if twice := new(big.Int).Lsh(new(big.Int).Abs(remainder), 1); twice.CmpAbs(d) >= 0 {
		quotient.Add(quotient, big.NewInt(int64(n.Sign()*d.Sign())))
	}

	return quotient
}

func clampToInt64(n *big.Int) int64 {
	if !n.IsInt64() {
		if n.Sign() < 0 {
			return -1 << 63
		}

		return 1<<63 - 1
	}

	return n.Int64()
}

type DealStageChange struct {
	model.Model

	ID          uuid.UUID   `json:"id"`
	WorkspaceID uuid.UUID   `json:"workspace_id"`
	DealID      uuid.UUID   `json:"deal_id"`
	FromStageID *uuid.UUID  `json:"from_stage_id"`
	ToStageID   uuid.UUID   `json:"to_stage_id"`
	FromStatus  *DealStatus `json:"from_status"`
	ToStatus    DealStatus  `json:"to_status"`
	ChangerID   uuid.UUID   `json:"changer_id"`
	ChangedAt   time.Time   `json:"changed_at"`

	Changer *User `json:"changer,omitzero" model:"belongs_to,foreign_key=changer_id"`
}

type CloseReason struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Outcome     DealStatus `json:"outcome"`
	Label       string     `json:"label"`
	Position    int32      `json:"position" db:",default"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

var DefaultCloseReasons = map[DealStatus][]string{
	DealWon:  {"Price", "Product fit", "Relationship", "Speed", "Referral"},
	DealLost: {"Price", "Went with a competitor", "No budget", "No decision", "Timing", "Not a fit"},
}

type ExchangeRate struct {
	model.Model

	ID          uuid.UUID `json:"id"`
	WorkspaceID uuid.UUID `json:"workspace_id"`
	Currency    string    `json:"currency"`
	MinorRate   string    `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
