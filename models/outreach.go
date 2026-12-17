package models

import (
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

type OutreachEntry struct {
	model.Model

	ID               uuid.UUID  `json:"id"`
	WorkspaceID      uuid.UUID  `json:"workspace_id"`
	CompanyID        uuid.UUID  `json:"company_id"`
	OwnerID          uuid.UUID  `json:"owner_id"`
	TaskID           *uuid.UUID `json:"task_id"`
	DealID           *uuid.UUID `json:"deal_id"`
	FirstStageID     *uuid.UUID `json:"first_stage_id"`
	ReplyStageID     *uuid.UUID `json:"reply_stage_id"`
	Channel          Channel    `json:"channel"`
	RecipientPhone   *string    `json:"-"`
	Draft            string     `json:"draft"`
	Segment          *string    `json:"segment"`
	Priority         int32      `json:"priority" db:",default"`
	NeedsSiteProblem bool       `json:"needs_site_problem" db:",default"`
	DueAt            time.Time  `json:"due_at"`
	SentAt           *time.Time `json:"sent_at"`
	FollowedUpAt     *time.Time `json:"followed_up_at"`
	RepliedAt        *time.Time `json:"replied_at"`
	FinishedAt       *time.Time `json:"finished_at"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`

	Company *Company `json:"company,omitzero" model:"belongs_to"`
}

type SiteFilter string

const (
	SitesAny             SiteFilter = "any"
	SitesMissing         SiteFilter = "missing"
	SitesBroken          SiteFilter = "broken"
	SitesMissingOrBroken SiteFilter = "missing_or_broken"
)

var SiteFilters = []SiteFilter{SitesAny, SitesMissing, SitesBroken, SitesMissingOrBroken}

func (f SiteFilter) Allows(hasWebsite bool, status string) bool {
	broken := hasWebsite && status != "" && status != "working"
	switch f {
	case SitesMissing:
		return !hasWebsite
	case SitesBroken:
		return broken
	case SitesMissingOrBroken:
		return !hasWebsite || broken
	}
	return true
}

type DiscoverySearch struct {
	model.Model

	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	OwnerID     uuid.UUID  `json:"owner_id"`
	Town        string     `json:"town"`
	Keyword     string     `json:"keyword"`
	EveryDays   int32      `json:"every_days" db:",default"`
	SiteFilter  SiteFilter `json:"site_filter" db:",default"`
	AutoAdd     bool       `json:"auto_add" db:",default"`
	AutoQueue   bool       `json:"auto_queue" db:",default"`
	Channel     Channel    `json:"channel" db:",default"`
	NextRunAt   time.Time  `json:"next_run_at"`
	LastRunAt   *time.Time `json:"last_run_at"`
	LastFound   int32      `json:"last_found" db:",default"`
	LastError   *string    `json:"last_error"`
	DeletedAt   *time.Time `json:"deleted_at"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

func LiveDiscoverySearches(q *model.Builder[DiscoverySearch]) *model.Builder[DiscoverySearch] {
	return q.WhereNull("deleted_at")
}

type DiscoveryStatus string

const (
	DiscoveryNew       DiscoveryStatus = "new"
	DiscoveryAdded     DiscoveryStatus = "added"
	DiscoveryDismissed DiscoveryStatus = "dismissed"
)

type Discovery struct {
	model.Model

	ID              uuid.UUID           `json:"id"`
	WorkspaceID     uuid.UUID           `json:"workspace_id"`
	SearchID        *uuid.UUID          `json:"search_id"`
	SourceURL       string              `json:"source_url"`
	Name            string              `json:"name"`
	Category        *string             `json:"category"`
	Website         *string             `json:"website"`
	WebsiteStatus   *string             `json:"website_status"`
	Phone           *string             `json:"phone"`
	City            *string             `json:"city"`
	Status          DiscoveryStatus     `json:"status" db:",default"`
	CompanyID       *uuid.UUID          `json:"company_id"`
	OutreachPending bool                `json:"-" db:",default"`
	Metadata        db.JSON[JSONObject] `json:"metadata,omitzero" db:",default"`
	DecidedBy       *uuid.UUID          `json:"decided_by"`
	DecidedAt       *time.Time          `json:"decided_at"`
	CreatedAt       time.Time           `json:"created_at"`
	UpdatedAt       time.Time           `json:"updated_at"`
}
