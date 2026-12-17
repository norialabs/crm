package deals

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/queue"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/notifications"
	"app/tenancy"
	"app/transfer"
)

type DealView string

const (
	Board DealView = "board"
	List  DealView = "list"
)

type Outcome string

const (
	Won  Outcome = "won"
	Lost Outcome = "lost"
)

const typeMismatch = "The :attribute field is invalid."

type DealFilters struct {
	View          *DealView          `json:"view"`
	Pipeline      *uuid.UUID         `json:"pipeline"`
	Owner         *uuid.UUID         `json:"owner"`
	Partner       *uuid.UUID         `json:"partner"`
	Status        *models.DealStatus `json:"status"`
	Q             *string            `json:"q"`
	Tag           *uuid.UUID         `json:"tag"`
	Field         *uuid.UUID         `json:"field"`
	Value         *string            `json:"value"`
	Page          int                `json:"page"`
	lookups.Table `json:",inline"`
}

var dealSorting = lookups.Sorting{
	Table: "deals",
	Columns: map[string]string{
		"title":   "lower(deals.title)",
		"company": "(SELECT lower(o.name) FROM companies o WHERE o.workspace_id = deals.workspace_id AND o.id = deals.company_id)",
		"stage":   "(SELECT s.position FROM pipeline_stages s WHERE s.workspace_id = deals.workspace_id AND s.id = deals.pipeline_stage_id)",
		"status":  "deals.status",
		"owner":   "(SELECT lower(u.name) FROM users u WHERE u.id = deals.owner_id)",
		"close":   "deals.expected_close_on",
		"value":   "deals.base_value_minor",
		"updated": "deals.updated_at",
		"created": "deals.created_at",
	},
	Fallback: "updated",
	Desc:     true,
}

func (f *DealFilters) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.View, rule.In(Board, List)),
		rule.Field(&f.Status, rule.In(models.DealOpen, models.DealWon, models.DealLost)),
		rule.Field(&f.Q, rule.Max(128)),
		rule.Field(&f.Value, rule.Max(128)),
		rule.Field(&f.Page, rule.Min(1)),
	)
}

type NewDeal struct {
	Title           string           `json:"title"`
	PipelineStageID uuid.UUID        `json:"pipeline_stage_id"`
	CompanyID       *uuid.UUID       `json:"company_id"`
	ContactID       *uuid.UUID       `json:"contact_id"`
	PartnerID       *uuid.UUID       `json:"partner_id"`
	OwnerID         *uuid.UUID       `json:"owner_id"`
	Value           *numeric.Decimal `json:"value"`
	Currency        *string          `json:"currency" transform:"uppercase"`
	ExpectedCloseOn *date.Date       `json:"expected_close_on"`
	Description     *string          `json:"description"`
	Stay            bool             `json:"stay"`
}

func (f *NewDeal) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(256)),
		rule.Field(&f.PipelineStageID, rule.Required),
		rule.Field(&f.Value, rule.Min(0)).Invalid(typeMismatch),
		rule.Field(&f.ExpectedCloseOn).Invalid(typeMismatch),
		rule.Field(&f.Description, rule.Max(10000)),
	)
}

type DealDetails struct {
	Title           string           `json:"title"`
	CompanyID       *uuid.UUID       `json:"company_id"`
	ContactID       *uuid.UUID       `json:"contact_id"`
	PartnerID       *uuid.UUID       `json:"partner_id"`
	OwnerID         uuid.UUID        `json:"owner_id"`
	Value           *numeric.Decimal `json:"value"`
	Currency        *string          `json:"currency" transform:"uppercase"`
	ExpectedCloseOn *date.Date       `json:"expected_close_on"`
	Description     *string          `json:"description"`
}

func (f *DealDetails) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(256)),
		rule.Field(&f.OwnerID, rule.Required),
		rule.Field(&f.Value, rule.Min(0)).Invalid(typeMismatch),
		rule.Field(&f.ExpectedCloseOn).Invalid(typeMismatch),
		rule.Field(&f.Description, rule.Max(10000)),
	)
}

type StageMove struct {
	PipelineStageID uuid.UUID `json:"pipeline_stage_id"`
}

func (f *StageMove) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.PipelineStageID, rule.Required),
	)
}

type Closing struct {
	Outcome    Outcome `json:"outcome"`
	LostReason *string `json:"lost_reason"`
	WonReason  *string `json:"won_reason"`
}

func (f *Closing) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Outcome, rule.Required, rule.In(Won, Lost)),
		rule.Field(&f.LostReason, rule.Max(256)),
		rule.Field(&f.WonReason, rule.Max(256)),
	)
}

type Line struct {
	ProductID       uuid.UUID        `json:"product_id"`
	Quantity        int32            `json:"quantity"`
	UnitPrice       *numeric.Decimal `json:"unit_price"`
	DiscountPercent *numeric.Decimal `json:"discount_percent"`
}

func (f *Line) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.ProductID, rule.Required),
		rule.Field(&f.Quantity, rule.Required, rule.Min(1), rule.Max(1000000)),
		rule.Field(&f.UnitPrice, rule.Min(0)).Invalid(typeMismatch),
		rule.Field(&f.DiscountPercent, rule.Min(0), rule.Max(100)).Label("discount").Invalid(typeMismatch),
	)
}

func Export(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	filters := DealFilters{Page: 1}
	if err := r.QueryInto(&filters); err != nil {
		return web.Fail(err)
	}
	if !tenant.Partners {
		filters.Partner = nil
	}

	export := transfer.ExportQuery{Format: transfer.FormatCSV}
	if err := r.QueryInto(&export); err != nil {
		return web.Fail(err)
	}

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Deal, error) {
		return listing(tenant, filters).
			With("pipeline", "pipeline_stage", "company", "contact", "partner", "owner").
			When(filters.Status != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return q.WhereEq("status", *filters.Status)
			}).
			When(filters.Pipeline != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return q.WhereEq("pipeline_id", *filters.Pipeline)
			}).
			OrderByDesc("updated_at").
			OrderByDesc("id").
			Limit(transfer.MaxExportRows).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	HidePartners(tenant, records)

	return transfer.Download(r, tenant, models.TransferDeals, export.Format, transfer.NewExporter(tenant).Deals(records))
}

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	filters := DealFilters{Page: 1}
	if err := r.QueryInto(&filters); err != nil {
		return web.Fail(err)
	}
	if !tenant.Partners {
		filters.Partner = nil
	}

	view := Board
	if filters.View != nil {
		view = *filters.View
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return nil, err
		}

		pipelineID := chosenPipeline(filters.Pipeline, choices.Pipelines)

		base := func() *model.Builder[models.Deal] {
			return listing(tenant, filters).With("company", "owner", "partner", "pipeline_stage", "contact")
		}

		if view == Board {
			deals, err := base().
				WhereEq("status", models.DealOpen).
				When(pipelineID != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
					return q.WhereEq("pipeline_id", *pipelineID)
				}).
				OrderBy("stage_entered_at").
				OrderBy("id").
				Get(ctx)
			if err != nil {
				return nil, err
			}
			HidePartners(tenant, deals)

			tasks, err := nextTasks(ctx, tenant, model.Keys(deals))
			if err != nil {
				return nil, err
			}

			extras, err := records.LoadList(ctx, tenant, models.EntityDeal, dealIDs(deals))
			if err != nil {
				return nil, err
			}

			return inertia.Props{
				"view":        view,
				"pipeline_id": pipelineID,
				"deals":       deals,
				"next_tasks":  tasks,
				"lookups":     choices,
				"filters":     filters,
				"extras":      extras,
			}, nil
		}

		deals, err := base().
			When(filters.Status != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return q.WhereEq("status", *filters.Status)
			}).
			When(filters.Pipeline != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return q.WhereEq("pipeline_id", *filters.Pipeline)
			}).
			Scope(func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return lookups.Sorted(q, filters.Table, dealSorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
		if err != nil {
			return nil, err
		}
		HidePartners(tenant, deals.Items())

		extras, err := records.LoadList(ctx, tenant, models.EntityDeal, dealIDs(deals.Items()))
		if err != nil {
			return nil, err
		}

		return inertia.Props{
			"view":        view,
			"pipeline_id": pipelineID,
			"deals":       deals.Appends(filters.query()),
			"lookups":     choices,
			"filters":     filters,
			"extras":      extras,
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("deals/Index", props)
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return nil, err
		}

		relations := []string{"company", "contact", "owner", "pipeline", "pipeline_stage"}
		if tenant.Partners {
			relations = append(relations, "partner")
		}
		err = model.Load(ctx, &deal, relations...)
		if err != nil {
			return nil, err
		}
		if !tenant.Partners {
			deal.ForgetPartner()
		}

		lines, err := model.Query[models.DealProduct]().
			With("product").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("deal_id", deal.ID).
			Scope(models.LiveDealProducts).
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		history, err := model.Query[models.DealStageChange]().
			With("changer").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("deal_id", deal.ID).
			OrderByDesc("changed_at").
			OrderByDesc("id").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		stageIDs := make([]uuid.UUID, 0, len(history)*2)
		for _, change := range history {
			stageIDs = append(stageIDs, change.ToStageID)
			if change.FromStageID != nil {
				stageIDs = append(stageIDs, *change.FromStageID)
			}
		}

		stages, err := model.Query[models.PipelineStage]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereIn("id", stageIDs).
			Get(ctx)
		if err != nil {
			return nil, err
		}

		stageNames := make(map[string]string, len(stages))
		for _, stage := range stages {
			stageNames[stage.ID.String()] = stage.Name
		}

		activities, err := model.Query[models.Activity]().
			With("creator", "assignee").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("deal_id", deal.ID).
			Scope(models.LiveActivities).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		commissions := []models.Commission{}
		if tenant.Partners {
			commissions, err = model.Query[models.Commission]().
				With("partner").
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("deal_id", deal.ID).
				OrderByDesc("created_at").
				OrderByDesc("id").
				Get(ctx)
			if err != nil {
				return nil, err
			}
		}

		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return nil, err
		}

		extras, err := records.Load(ctx, tenant, models.EntityDeal, deal.ID)
		if err != nil {
			return nil, err
		}

		quotes, err := model.Query[models.Quote]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("deal_id", deal.ID).
			Scope(models.LiveQuotes).
			OrderByDesc("number").
			Get(ctx)
		if err != nil {
			return nil, err
		}

		return inertia.Props{
			"deal":        deal,
			"extras":      extras,
			"quotes":      quotes,
			"lines":       lines,
			"history":     history,
			"stage_names": stageNames,
			"activities":  activities,
			"commissions": commissions,
			"lookups":     choices,
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("deals/Show", props)
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewDeal]()
	if err != nil {
		return web.Fail(err)
	}

	deal, err := Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", deal.Title+" added to the pipeline.")

	if form.Stay {
		return web.Back()
	}

	return web.Redirect(tenant.Path("/deals/" + deal.ID.String()))
}

func Create(ctx context.Context, tenant tenancy.Tenant, form NewDeal) (models.Deal, error) {
	deal, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Deal, error) {
		currency, err := Priceable(ctx, tenant, form.Currency)
		if err != nil {
			return models.Deal{}, err
		}
		value, err := amount(form.Value, currency)
		if err != nil {
			return models.Deal{}, err
		}
		stage, err := findStage(ctx, tenant, form.PipelineStageID)
		if err != nil {
			return models.Deal{}, err
		}

		ownerID := tenant.UserID
		if form.OwnerID != nil {
			ownerID = *form.OwnerID
		}

		err = ensureReferences(ctx, tenant, ownerID, form.CompanyID, form.ContactID, form.PartnerID)
		if err != nil {
			return models.Deal{}, err
		}

		deal := models.Deal{
			WorkspaceID:     tenant.WorkspaceID,
			PipelineID:      stage.PipelineID,
			PipelineStageID: stage.ID,
			Title:           form.Title,
			CompanyID:       form.CompanyID,
			ContactID:       form.ContactID,
			PartnerID:       form.PartnerID,
			OwnerID:         ownerID,
			ValueMinor:      value.Minor,
			Currency:        value.Currency,
			ExpectedCloseOn: form.ExpectedCloseOn,
			StageEnteredAt:  date.Now(ctx),
			Description:     form.Description,
		}
		if err := model.Create(ctx, &deal); err != nil {
			return deal, err
		}

		return deal, actions.RecordOpening(ctx, deal, tenant.UserID)
	})
	if err != nil {
		return deal, err
	}

	notifications.Settle(ctx, notifications.DealCreated(ctx, tenant.WorkspaceID, deal.ID, tenant.UserID))

	return deal, nil
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[DealDetails]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Deal saved.")

	return web.Back()
}

func Edit(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form DealDetails) (models.Deal, error) {
	var reassigned bool
	deal, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Deal, error) {
		partnerID := form.PartnerID
		if !tenant.Partners {
			partnerID = nil
		}
		err := ensureReferences(ctx, tenant, form.OwnerID, form.CompanyID, form.ContactID, partnerID)
		if err != nil {
			return models.Deal{}, err
		}

		deal, err := find(ctx, tenant, id)
		if err != nil {
			return deal, err
		}
		reassigned = deal.OwnerID != form.OwnerID
		currency := deal.Currency
		if form.Currency != nil {
			if currency, err = Priceable(ctx, tenant, form.Currency); err != nil {
				return deal, err
			}
		}
		value, err := amount(form.Value, currency)
		if err != nil {
			return deal, err
		}

		hasLines, err := model.Query[models.DealProduct]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("deal_id", deal.ID).
			Scope(models.LiveDealProducts).
			Exists(ctx)
		if err != nil {
			return deal, err
		}

		change := db.Values{
			"title":             form.Title,
			"company_id":        form.CompanyID,
			"contact_id":        form.ContactID,
			"partner_id":        form.PartnerID,
			"owner_id":          form.OwnerID,
			"expected_close_on": form.ExpectedCloseOn,
			"description":       form.Description,
		}
		if !hasLines {
			change["value_minor"], change["currency"] = value.Minor, currency
		} else if currency != deal.Currency {
			return deal, lookups.Invalid("currency", "This deal's value comes from its products. Remove them to price it in another currency.")
		}
		if !tenant.Partners {
			delete(change, "partner_id")
		}

		return deal, model.Update(ctx, &deal, change)
	})
	if err != nil {
		return deal, err
	}

	if reassigned {
		notifications.Settle(ctx, notifications.DealReassigned(ctx, tenant.WorkspaceID, id, tenant.UserID))
	}

	return deal, nil
}

type DealField struct {
	Value           validation.Sometimes[*numeric.Decimal] `json:"value"`
	ExpectedCloseOn validation.Sometimes[*date.Date]       `json:"expected_close_on"`
}

func (f *DealField) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Value, rule.Min(0)).Invalid(typeMismatch),
		rule.Field(&f.ExpectedCloseOn).Invalid(typeMismatch),
	)
}

func Patch(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[DealField]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}
		change := db.Values{}
		if closeOn, sent := form.ExpectedCloseOn.Get(); sent {
			change["expected_close_on"] = closeOn
		}
		if raw, sent := form.Value.Get(); sent {
			hasLines, err := model.Query[models.DealProduct]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("deal_id", deal.ID).
				Scope(models.LiveDealProducts).Exists(ctx)
			if err != nil {
				return err
			}
			if hasLines {
				return lookups.Invalid("value", "This deal's value comes from its products.")
			}
			value, err := amount(raw, deal.Currency)
			if err != nil {
				return err
			}
			change["value_minor"] = value.Minor
		}
		if len(change) == 0 {
			return nil
		}
		return model.Update(ctx, &deal, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Deal saved.")

	return web.Back()
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	if err := Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityDeal, id, "Deal deleted.")

	return web.Redirect(tenant.Path("/deals"))
}

func Remove(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}

		now := date.Now(ctx)
		if err := actions.VoidUnpaidCommissions(ctx, deal, now); err != nil {
			return err
		}

		return model.Update(ctx, &deal, db.Values{"deleted_at": now})
	})
}

func UpdateStage(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[StageMove]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Move(r, tenant, id, form.PipelineStageID); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func Move(ctx context.Context, tenant tenancy.Tenant, id, stageID uuid.UUID) (models.Deal, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Deal, error) {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return deal, err
		}

		if deal.Status != models.DealOpen {
			return deal, lookups.Invalid("pipeline_stage_id", "Reopen the deal before moving it.")
		}

		stage, err := findStage(ctx, tenant, stageID)
		if err != nil {
			return deal, err
		}

		return actions.MoveToStage(ctx, deal, stage, tenant.UserID)
	})
}

func StoreOutcome(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Closing]()
	if err != nil {
		return web.Fail(err)
	}

	deal, err := Close(r, tenant, id, form)
	if err != nil {
		return web.Fail(err)
	}

	if deal.Status == models.DealWon {
		inertia.Flash(r, "toast", deal.Title+" won.")
	} else {
		inertia.Flash(r, "toast", deal.Title+" marked lost.")
	}

	return web.Back()
}

func Close(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form Closing) (models.Deal, error) {
	deal, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Deal, error) {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return deal, err
		}

		if deal.Status != models.DealOpen {
			return deal, lookups.Invalid("outcome", "This deal is already closed.")
		}

		if form.Outcome == Won {
			return actions.Win(ctx, deal, form.WonReason, tenant.UserID)
		}

		return actions.Lose(ctx, deal, form.LostReason, tenant.UserID)
	})
	if err != nil {
		return deal, err
	}

	if deal.Status == models.DealWon {
		notifications.Settle(ctx, notifications.DealWon(ctx, tenant.WorkspaceID, deal.ID, tenant.UserID))
	} else {
		notifications.Settle(ctx, notifications.DealLost(ctx, tenant.WorkspaceID, deal.ID))
	}
	if ai.Ready(ctx, tenant.WorkspaceID) == nil {
		if _, err := queue.Dispatch(ctx, ai.RetroJob{WorkspaceID: tenant.WorkspaceID, DealID: deal.ID, UserID: tenant.UserID}); err != nil {
			slog.WarnContext(ctx, "the deal review could not be queued", "deal", deal.ID, "error", err)
		}
	}

	return deal, nil
}

func DestroyOutcome(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Reopen(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Deal reopened.")

	return web.Back()
}

func Reopen(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Deal, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Deal, error) {
		deal, err := find(ctx, tenant, id)
		if err != nil || deal.Status == models.DealOpen {
			return deal, err
		}

		return actions.Reopen(ctx, deal, tenant.UserID)
	})
}

func Find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Deal, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Deal, error) {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return deal, err
		}
		relations := []string{"company", "contact", "owner", "pipeline", "pipeline_stage"}
		if tenant.Partners {
			relations = append(relations, "partner")
		}
		if err := model.Load(ctx, &deal, relations...); err != nil {
			return deal, err
		}
		if !tenant.Partners {
			deal.ForgetPartner()
		}

		return deal, nil
	})
}

func HidePartners(tenant tenancy.Tenant, deals []models.Deal) {
	if tenant.Partners {
		return
	}
	for index := range deals {
		deals[index].ForgetPartner()
	}
}

func Listing(tenant tenancy.Tenant, filters DealFilters) *model.Builder[models.Deal] {
	return listing(tenant, filters).
		When(filters.Status != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			return q.WhereEq("status", *filters.Status)
		}).
		When(filters.Pipeline != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			return q.WhereEq("pipeline_id", *filters.Pipeline)
		})
}

func StoreLine(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := routeID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Line]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := AddLine(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Line added.")

	return web.Back()
}

func AddLine(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form Line) (models.DealProduct, error) {
	var line models.DealProduct
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		deal, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}
		discountBps, unitPrice, err := pricing(form, deal.Currency)
		if err != nil {
			return err
		}

		product, err := findProduct(ctx, tenant, form.ProductID)
		if err != nil {
			return err
		}
		price, err := unitPriceMinor(unitPrice, product, deal.Currency)
		if err != nil {
			return err
		}

		line = models.DealProduct{
			WorkspaceID:    tenant.WorkspaceID,
			DealID:         deal.ID,
			ProductID:      product.ID,
			Quantity:       form.Quantity,
			UnitPriceMinor: price,
			Currency:       deal.Currency,
			DiscountBps:    discountBps,
		}
		if err := model.Create(ctx, &line); err != nil {
			return err
		}

		_, err = actions.SyncValue(ctx, deal)

		return err
	})

	return line, err
}

func UpdateLine(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	dealID, lineID, err := lineParams(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Line]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := EditLine(r, tenant, dealID, lineID, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Line saved.")

	return web.Back()
}

func EditLine(ctx context.Context, tenant tenancy.Tenant, dealID, lineID uuid.UUID, form Line) (models.DealProduct, error) {
	var line models.DealProduct
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		deal, err := find(ctx, tenant, dealID)
		if err != nil {
			return err
		}
		discountBps, unitPrice, err := pricing(form, deal.Currency)
		if err != nil {
			return err
		}

		line, err = findLine(ctx, tenant, dealID, lineID)
		if err != nil {
			return err
		}

		product, err := findProduct(ctx, tenant, form.ProductID)
		if err != nil {
			return err
		}

		price, err := unitPriceMinor(unitPrice, product, deal.Currency)
		if err != nil {
			return err
		}
		err = model.Update(ctx, &line, db.Values{
			"product_id":       product.ID,
			"quantity":         form.Quantity,
			"unit_price_minor": price,
			"discount_bps":     discountBps,
		})
		if err != nil {
			return err
		}

		_, err = actions.SyncValue(ctx, deal)

		return err
	})

	return line, err
}

func DestroyLine(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	dealID, lineID, err := lineParams(r)
	if err != nil {
		return web.Fail(err)
	}

	if err := RemoveLine(r, tenant, dealID, lineID); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Line removed.")

	return web.Back()
}

func RemoveLine(ctx context.Context, tenant tenancy.Tenant, dealID, lineID uuid.UUID) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		deal, err := find(ctx, tenant, dealID)
		if err != nil {
			return err
		}

		line, err := findLine(ctx, tenant, dealID, lineID)
		if err != nil {
			return err
		}

		if err := model.Update(ctx, &line, db.Values{"deleted_at": date.Now(ctx)}); err != nil {
			return err
		}

		_, err = actions.SyncValue(ctx, deal)

		return err
	})
}

func Lines(ctx context.Context, tenant tenancy.Tenant, dealID uuid.UUID) ([]models.DealProduct, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]models.DealProduct, error) {
		if _, err := find(ctx, tenant, dealID); err != nil {
			return nil, err
		}

		return model.Query[models.DealProduct]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("deal_id", dealID).
			WhereNull("deleted_at").
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
	})
}

func listing(tenant tenancy.Tenant, filters DealFilters) *model.Builder[models.Deal] {
	return model.Query[models.Deal]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveDeals).
		When(filters.Owner != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			return q.WhereEq("owner_id", *filters.Owner)
		}).
		When(filters.Partner != nil && tenant.Partners, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			return q.WhereEq("partner_id", *filters.Partner)
		}).
		When(filters.Q != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
			return lookups.MatchingEveryWord[models.Deal](*filters.Q,
				"deals.title",
				"(SELECT o.name FROM companies o WHERE o.workspace_id = deals.workspace_id AND o.id = deals.company_id)",
				"(SELECT c.first_name || ' ' || coalesce(c.last_name, '') FROM contacts c WHERE c.workspace_id = deals.workspace_id AND c.id = deals.contact_id)")(q)
		}).
		Scope(records.Narrowed[models.Deal](models.EntityDeal, tenant.WorkspaceID, filters.Tag, filters.Field, filters.Value))
}

func (f DealFilters) query() url.Values {
	values := f.Table.Append(url.Values{})
	if f.View != nil {
		values.Set("view", string(*f.View))
	}
	if f.Pipeline != nil {
		values.Set("pipeline", f.Pipeline.String())
	}
	if f.Owner != nil {
		values.Set("owner", f.Owner.String())
	}
	if f.Partner != nil {
		values.Set("partner", f.Partner.String())
	}
	if f.Status != nil {
		values.Set("status", string(*f.Status))
	}
	if f.Q != nil {
		values.Set("q", *f.Q)
	}
	if f.Tag != nil {
		values.Set("tag", f.Tag.String())
	}
	if f.Field != nil && f.Value != nil {
		values.Set("field", f.Field.String())
		values.Set("value", *f.Value)
	}

	return values
}

func chosenPipeline(requested *uuid.UUID, pipelines []lookups.PipelineChoice) *uuid.UUID {
	if requested != nil {
		for _, pipeline := range pipelines {
			if pipeline.ID == *requested {
				return requested
			}
		}
	}

	if len(pipelines) == 0 {
		return nil
	}

	return &pipelines[0].ID
}

func nextTasks(ctx context.Context, tenant tenancy.Tenant, dealIDs []any) (map[string]models.Activity, error) {
	tasks, err := model.Query[models.Activity]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.OpenTasks).
		WhereIn("deal_id", dealIDs).
		OrderBy("due_at").
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return nil, err
	}

	next := make(map[string]models.Activity)
	for _, task := range tasks {
		if task.DealID == nil {
			continue
		}
		if _, seen := next[task.DealID.String()]; !seen {
			next[task.DealID.String()] = task
		}
	}

	return next, nil
}

func ensureReferences(ctx context.Context, tenant tenancy.Tenant, ownerID uuid.UUID, companyID, contactID, partnerID *uuid.UUID) error {
	if err := lookups.EnsureOwner(ctx, tenant, &ownerID, "owner_id"); err != nil {
		return err
	}
	if err := lookups.EnsureCompany(ctx, tenant, companyID); err != nil {
		return err
	}
	if err := lookups.EnsurePartner(ctx, tenant, partnerID); err != nil {
		return err
	}

	if contactID == nil {
		return nil
	}

	found, err := model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", *contactID).
		Scope(models.LiveContacts).
		Exists(ctx)
	if err != nil {
		return err
	}
	if !found {
		return lookups.Invalid("contact_id", "Pick a contact in this workspace.")
	}

	return nil
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Deal, error) {
	return model.Query[models.Deal]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveDeals).
		First(ctx)
}

func findStage(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.PipelineStage, error) {
	stage, err := model.Query[models.PipelineStage]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.ActiveStages).
		First(ctx)
	if db.IsNotFound(err) {
		return stage, lookups.Invalid("pipeline_stage_id", "Pick a stage in this workspace.")
	}

	return stage, err
}

func findLine(ctx context.Context, tenant tenancy.Tenant, dealID, lineID uuid.UUID) (models.DealProduct, error) {
	return model.Query[models.DealProduct]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("deal_id", dealID).
		WhereEq("id", lineID).
		Scope(models.LiveDealProducts).
		First(ctx)
}

func findProduct(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Product, error) {
	product, err := model.Query[models.Product]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		First(ctx)
	if db.IsNotFound(err) {
		return product, lookups.Invalid("product_id", "Pick a product from the catalog.")
	}

	return product, err
}

func Priceable(ctx context.Context, tenant tenancy.Tenant, currency *string) (string, error) {
	if currency == nil || *currency == "" || *currency == tenant.Currency {
		return tenant.Currency, nil
	}
	rated, err := model.Query[models.ExchangeRate]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("currency", *currency).Exists(ctx)
	if err != nil {
		return "", err
	}
	if !rated {
		return "", lookups.Invalid("currency", "Add an exchange rate for "+*currency+" under Settings before pricing deals in it.")
	}

	return *currency, nil
}

func amount(value *numeric.Decimal, currency string) (money.Money, error) {
	if value == nil {
		return money.New(0, currency), nil
	}

	parsed, ok := money.FromDecimal(*value, currency)
	if !ok {
		return parsed, lookups.Invalid("value", "Enter an amount with at most two decimal places.")
	}

	return parsed, nil
}

func pricing(form Line, currency string) (int32, *money.Money, error) {
	var discountBps int32
	if form.DiscountPercent != nil {
		bps, ok := money.BpsFromPercent(*form.DiscountPercent)
		if !ok {
			return 0, nil, lookups.Invalid("discount_percent", "Enter a discount between 0 and 100.")
		}
		discountBps = bps
	}

	if form.UnitPrice == nil {
		return discountBps, nil, nil
	}

	price, err := amount(form.UnitPrice, currency)
	if err != nil {
		return 0, nil, lookups.Invalid("unit_price", "Enter a price with at most "+strconv.Itoa(money.Exponent(currency))+" decimal places.")
	}

	return discountBps, &price, nil
}

func unitPriceMinor(price *money.Money, product models.Product, currency string) (int64, error) {
	if price != nil {
		return price.Minor, nil
	}
	if product.Currency != currency {
		return 0, lookups.Invalid("unit_price", product.Name+" is priced in "+product.Currency+". Enter its price in "+currency+".")
	}

	return product.PriceMinor, nil
}

func routeID(r *web.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return id, &web.Error{Status: http.StatusNotFound}
	}

	return id, nil
}

func lineParams(r *web.Request) (uuid.UUID, uuid.UUID, error) {
	dealID, err := routeID(r, "deal")
	if err != nil {
		return dealID, uuid.UUID{}, err
	}

	lineID, err := routeID(r, "line")

	return dealID, lineID, err
}

func dealIDs(deals []models.Deal) []uuid.UUID {
	keys := make([]uuid.UUID, 0, len(deals))
	for _, deal := range deals {
		keys = append(keys, deal.ID)
	}

	return keys
}
