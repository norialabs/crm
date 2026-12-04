package partners

import (
	"context"
	"net/url"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/pagination"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/lookups"
	"app/handlers/portal"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/notifications"
	"app/tenancy"
	"app/transfer"
)

type PartnerFilters struct {
	Q             *string               `json:"q"`
	Status        *models.PartnerStatus `json:"status"`
	Tag           *uuid.UUID            `json:"tag"`
	Field         *uuid.UUID            `json:"field"`
	Value         *string               `json:"value"`
	lookups.Table `json:",inline"`
}

var partnerSorting = lookups.Sorting{
	Table: "partners",
	Columns: map[string]string{
		"name":    "lower(partners.name)",
		"status":  "partners.status",
		"rate":    "partners.commission_bps",
		"manager": "(SELECT lower(u.name) FROM users u WHERE u.id = partners.owner_id)",
		"open": "(SELECT coalesce(sum(d.base_value_minor), 0) FROM deals d WHERE d.workspace_id = partners.workspace_id " +
			"AND d.partner_id = partners.id AND d.status = 'open' AND d.deleted_at IS NULL)",
		"won": "(SELECT coalesce(sum(d.base_value_minor), 0) FROM deals d WHERE d.workspace_id = partners.workspace_id " +
			"AND d.partner_id = partners.id AND d.status = 'won' AND d.deleted_at IS NULL)",
		"owed": "(SELECT coalesce(sum(c.amount_minor), 0) FROM commissions c WHERE c.workspace_id = partners.workspace_id " +
			"AND c.partner_id = partners.id AND c.status IN ('accrued', 'approved'))",
		"joined":  "partners.joined_on",
		"created": "partners.created_at",
	},
	Fallback: "name",
}

func (f *PartnerFilters) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Q, rule.Max(128)),
		rule.Field(&f.Value, rule.Max(128)),
		rule.Field(&f.Status, rule.In(models.PartnerStatuses...)),
	)
}

type PartnerForm struct {
	Name              string               `json:"name"`
	Status            models.PartnerStatus `json:"status"`
	CommissionPercent numeric.Decimal      `json:"commission_percent"`
	Website           *string              `json:"website"`
	Email             *string              `json:"email" transform:"lowercase"`
	Phone             *string              `json:"phone"`
	City              *string              `json:"city"`
	Country           *string              `json:"country" transform:"uppercase"`
	OwnerID           *uuid.UUID           `json:"owner_id"`
	JoinedOn          *date.Date           `json:"joined_on"`
	Notes             *string              `json:"notes"`
}

func (f *PartnerForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(256)),
		rule.Field(&f.Status, rule.Required, rule.In(models.PartnerStatuses...)),
		rule.Field(&f.CommissionPercent, rule.Required, rule.Min(0), rule.Max(100)).Label("commission"),
		rule.Field(&f.Website, rule.URL, rule.Max(256)),
		rule.Field(&f.Email, rule.Email, rule.Max(256)),
		rule.Field(&f.Phone, rule.Max(16), rule.Regex(`\A\+?[0-9 ]{6,16}\z`)),
		rule.Field(&f.City, rule.Max(128)),
		rule.Field(&f.Country, lookups.Matches(`\A[A-Z]{2}\z`)),
		rule.Field(&f.Notes, rule.Max(10000)),
	)
}

type Authorization struct {
	ProductID         uuid.UUID        `json:"product_id"`
	CommissionPercent *numeric.Decimal `json:"commission_percent"`
}

func (f *Authorization) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.ProductID, rule.Required),
		rule.Field(&f.CommissionPercent, rule.Min(0), rule.Max(100)).Label("commission"),
	)
}

type CommissionFilters struct {
	Status        *models.CommissionStatus `json:"status"`
	Partner       *uuid.UUID               `json:"partner"`
	lookups.Table `json:",inline"`
}

var commissionSorting = lookups.Sorting{
	Table: "commissions",
	Columns: map[string]string{
		"deal":    "(SELECT lower(d.title) FROM deals d WHERE d.workspace_id = commissions.workspace_id AND d.id = commissions.deal_id)",
		"partner": "(SELECT lower(p.name) FROM partners p WHERE p.workspace_id = commissions.workspace_id AND p.id = commissions.partner_id)",
		"status":  "commissions.status",
		"rate":    "commissions.rate_bps",
		"amount":  "commissions.amount_minor",
		"created": "commissions.created_at",
	},
	Fallback: "created",
	Desc:     true,
}

func (f *CommissionFilters) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Status, rule.In(commissionStatuses...)),
	)
}

type Transition struct {
	Status    models.CommissionStatus `json:"status"`
	Reference *string                 `json:"reference"`
}

func (f *Transition) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Status, rule.Required, rule.In(commissionStatuses...)),
		rule.Field(&f.Reference, rule.Max(128)),
	)
}

var commissionStatuses = []models.CommissionStatus{
	models.CommissionAccrued,
	models.CommissionApproved,
	models.CommissionPaid,
	models.CommissionVoid,
}

type partnerFigures struct {
	OpenDeals             int   `json:"open_deals"`
	OpenValueMinor        int64 `json:"open_value_minor"`
	WonDeals              int   `json:"won_deals"`
	WonValueMinor         int64 `json:"won_value_minor"`
	UnpaidCommissionMinor int64 `json:"unpaid_commission_minor"`
	PaidCommissionMinor   int64 `json:"paid_commission_minor"`
}

type partnerRow struct {
	models.Partner `json:",inline"`
	Figures        partnerFigures `json:"figures"`
}

type commissionTotals struct {
	AccruedMinor  int64 `json:"accrued_minor"`
	ApprovedMinor int64 `json:"approved_minor"`
	PaidMinor     int64 `json:"paid_minor"`
}

func Index(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	var page *pagination.Paginator[partnerRow]
	var members []lookups.Choice
	var extras records.ListExtras
	err = tenant.Scope(r, func(ctx context.Context) error {
		found, err := listing(tenant, filters).
			With("owner").
			Scope(func(q *model.Builder[models.Partner]) *model.Builder[models.Partner] {
				return lookups.Sorted(q, filters.Table, partnerSorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
		if err != nil {
			return err
		}
		partners := found.Items()

		rows := make([]partnerRow, 0, len(partners))
		partnerIDs := make([]uuid.UUID, 0, len(partners))
		for _, partner := range partners {
			figures, err := figuresOf(ctx, tenant, partner.ID)
			if err != nil {
				return err
			}
			rows = append(rows, partnerRow{Partner: partner, Figures: figures})
			partnerIDs = append(partnerIDs, partner.ID)
		}
		page = pagination.New(rows, found.Total(), r.Page(filters.Size())).Appends(filters.Table.Append(url.Values{}))

		if members, err = lookups.Members(ctx, tenant); err != nil {
			return err
		}

		extras, err = records.LoadList(ctx, tenant, models.EntityPartner, partnerIDs)

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("partners/Index", inertia.Props{
		"partners": page,
		"members":  members,
		"filters":  filters,
		"extras":   extras,
	})
}

func Export(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	export := transfer.ExportQuery{Format: transfer.FormatCSV}
	if err := r.QueryInto(&export); err != nil {
		return web.Fail(err)
	}

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Partner, error) {
		return listing(tenant, filters).With("owner").Limit(transfer.MaxExportRows).Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return transfer.Download(r, tenant, models.TransferPartners, export.Format, transfer.NewExporter(tenant).Partners(records))
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	props := inertia.Props{}
	err = tenant.Scope(r, func(ctx context.Context) error {
		partner, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}
		if err := model.Load(ctx, &partner, "owner"); err != nil {
			return err
		}

		authorized, err := model.Query[models.PartnerProduct]().
			With("product").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.LivePartnerProducts).
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return err
		}

		deals, err := model.Query[models.Deal]().
			With("pipeline_stage", "owner", "organization").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.LiveDeals).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Get(ctx)
		if err != nil {
			return err
		}

		commissions, err := model.Query[models.Commission]().
			With("deal").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partner.ID).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Get(ctx)
		if err != nil {
			return err
		}

		contacts, err := model.Query[models.Contact]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.LiveContacts).
			OrderBy("first_name").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return err
		}

		activities, err := model.Query[models.Activity]().
			With("creator", "assignee", "deal").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveActivities).
			WhereEq("partner_id", partner.ID).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(100).
			Get(ctx)
		if err != nil {
			return err
		}

		figures, err := figuresOf(ctx, tenant, partner.ID)
		if err != nil {
			return err
		}

		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return err
		}

		extras, err := records.Load(ctx, tenant, models.EntityPartner, partner.ID)
		if err != nil {
			return err
		}

		portalUsers, registrations, err := portal.ForPartner(ctx, tenant, partner.ID)
		if err != nil {
			return err
		}

		props["partner"] = partner
		props["extras"] = extras
		props["portal_users"] = portalUsers
		props["registrations"] = registrations
		props["figures"] = figures
		props["authorized"] = authorized
		props["deals"] = deals
		props["commissions"] = commissions
		props["contacts"] = contacts
		props["activities"] = activities
		props["lookups"] = choices

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("partners/Show", props)
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[PartnerForm]()
	if err != nil {
		return web.Fail(err)
	}

	partner, err := Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", partner.Name+" added as a partner.")

	return web.Redirect(tenant.Path("/partners/" + partner.ID.String()))
}

func Create(ctx context.Context, tenant tenancy.Tenant, form PartnerForm) (models.Partner, error) {
	commissionBps, err := commissionBpsOf(form.CommissionPercent)
	if err != nil {
		return models.Partner{}, err
	}

	partner := models.Partner{
		WorkspaceID:   tenant.WorkspaceID,
		Name:          form.Name,
		Status:        form.Status,
		CommissionBps: commissionBps,
		Website:       form.Website,
		Email:         form.Email,
		Phone:         form.Phone,
		City:          form.City,
		Country:       form.Country,
		OwnerID:       form.OwnerID,
		JoinedOn:      form.JoinedOn,
		Notes:         form.Notes,
	}

	return partner, tenant.Scope(ctx, func(ctx context.Context) error {
		if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
			return err
		}

		return model.Create(ctx, &partner)
	})
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[PartnerForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Partner saved.")

	return web.Back()
}

func Edit(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form PartnerForm) (models.Partner, error) {
	commissionBps, err := commissionBpsOf(form.CommissionPercent)
	if err != nil {
		return models.Partner{}, err
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Partner, error) {
		if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
			return models.Partner{}, err
		}

		partner, err := find(ctx, tenant, id)
		if err != nil {
			return partner, err
		}

		return partner, model.Update(ctx, &partner, db.Values{
			"name":           form.Name,
			"status":         form.Status,
			"commission_bps": commissionBps,
			"website":        form.Website,
			"email":          form.Email,
			"phone":          form.Phone,
			"city":           form.City,
			"country":        form.Country,
			"owner_id":       form.OwnerID,
			"joined_on":      form.JoinedOn,
			"notes":          form.Notes,
		})
	})
}

func Find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Partner, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Partner, error) {
		return find(ctx, tenant, id)
	})
}

func Listing(tenant tenancy.Tenant, filters PartnerFilters) *model.Builder[models.Partner] {
	return listing(tenant, filters)
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	if err := Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityPartner, id, "Partner deleted.")

	return web.Redirect(tenant.Path("/partners"))
}

func Remove(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		partner, err := find(ctx, tenant, id)
		if err != nil {
			return err
		}

		open, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.OpenDeals).
			Count(ctx)
		if err != nil {
			return err
		}

		unpaid, err := model.Query[models.Commission]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partner.ID).
			Scope(models.UnpaidCommissions).
			Count(ctx)
		if err != nil {
			return err
		}

		if open > 0 || unpaid > 0 {
			return lookups.Invalid("partner", "This partner still has open deals or unpaid commission. Set them to Ended instead.")
		}

		return model.Update(ctx, &partner, db.Values{"deleted_at": date.Now(ctx)})
	})
}

func StoreAuthorization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	partnerID, err := lookups.RouteID(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Authorization]()
	if err != nil {
		return web.Fail(err)
	}

	overrideBps, err := overrideBpsOf(form.CommissionPercent)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		partner, err := find(ctx, tenant, partnerID)
		if err != nil {
			return err
		}

		productExists, err := model.Query[models.Product]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", form.ProductID).
			Scope(models.ActiveProducts).
			Exists(ctx)
		if err != nil {
			return err
		}
		if !productExists {
			return lookups.Invalid("product_id", "Pick a product from the catalog.")
		}

		authorization := models.PartnerProduct{
			WorkspaceID:   tenant.WorkspaceID,
			PartnerID:     partner.ID,
			ProductID:     form.ProductID,
			CommissionBps: overrideBps,
		}

		return model.Create(ctx, &authorization)
	})
	if db.IsUniqueViolation(err) {
		return web.Invalid("product_id", "This partner already resells that product.")
	}
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Product authorized for this partner.")

	return web.Back()
}

func UpdateAuthorization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	partnerID, authorizationID, err := authorizationIDs(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Authorization]()
	if err != nil {
		return web.Fail(err)
	}

	overrideBps, err := overrideBpsOf(form.CommissionPercent)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		authorization, err := findAuthorization(ctx, tenant, partnerID, authorizationID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &authorization, db.Values{"commission_bps": overrideBps})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Commission override saved.")

	return web.Back()
}

func DestroyAuthorization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	partnerID, authorizationID, err := authorizationIDs(r)
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		authorization, err := findAuthorization(ctx, tenant, partnerID, authorizationID)
		if err != nil {
			return err
		}

		return model.Update(ctx, &authorization, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Product removed from this partner.")

	return web.Back()
}

func IndexCommissions(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndCommissionFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	var commissions *pagination.Paginator[models.Commission]
	var totals commissionTotals
	var partners []lookups.Choice
	err = tenant.Scope(r, func(ctx context.Context) error {
		scoped := func() *model.Builder[models.Commission] {
			return model.Query[models.Commission]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				When(filters.Partner != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
					return q.WhereEq("partner_id", *filters.Partner)
				})
		}

		var err error
		commissions, err = scoped().
			With("partner", "deal").
			When(filters.Status != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("status", *filters.Status)
			}).
			Scope(func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return lookups.Sorted(q, filters.Table, commissionSorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
		if err != nil {
			return err
		}

		sum := func(status models.CommissionStatus) (int64, error) {
			return scoped().WhereEq("status", status).Sum[int64](ctx, "amount_minor")
		}
		if totals.AccruedMinor, err = sum(models.CommissionAccrued); err != nil {
			return err
		}
		if totals.ApprovedMinor, err = sum(models.CommissionApproved); err != nil {
			return err
		}
		if totals.PaidMinor, err = sum(models.CommissionPaid); err != nil {
			return err
		}

		choices, err := lookups.Load(ctx, tenant)
		partners = choices.Partners

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("commissions/Index", inertia.Props{
		"commissions": commissions,
		"totals":      totals,
		"partners":    partners,
		"filters":     filters,
	})
}

func ExportCommissions(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndCommissionFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	export := transfer.ExportQuery{Format: transfer.FormatCSV}
	if err := r.QueryInto(&export); err != nil {
		return web.Fail(err)
	}

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Commission, error) {
		return model.Query[models.Commission]().
			With("partner", "deal").
			WhereEq("workspace_id", tenant.WorkspaceID).
			When(filters.Partner != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("partner_id", *filters.Partner)
			}).
			When(filters.Status != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("status", *filters.Status)
			}).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(transfer.MaxExportRows).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return transfer.Download(r, tenant, models.TransferCommissions, export.Format, transfer.NewExporter(tenant).Commissions(records))
}

func Settle(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form Transition) (models.Commission, error) {
	if err := tenant.RequireManager(); err != nil {
		return models.Commission{}, err
	}

	var commission models.Commission
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		var err error
		commission, err = model.Query[models.Commission]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", id).
			First(ctx)
		if err != nil {
			return err
		}

		if !isAllowedTransition(commission.Status, form.Status) {
			return lookups.Invalid("status", "That change is not allowed for this commission.")
		}

		change := db.Values{"status": form.Status}
		switch form.Status {
		case models.CommissionApproved:
			change["approved_at"] = date.Now(ctx)
		case models.CommissionPaid:
			change["paid_at"] = date.Now(ctx)
			change["reference"] = form.Reference
		case models.CommissionVoid:
			change["voided_at"] = date.Now(ctx)
		}

		return model.Update(ctx, &commission, change)
	})
	if err != nil {
		return commission, err
	}

	if form.Status == models.CommissionPaid {
		notifications.Settle(ctx, notifications.CommissionPaid(ctx, tenant.WorkspaceID, id))
	}

	return commission, nil
}

func UpdateCommission(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "commission")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Transition]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Settle(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Commission updated.")

	return web.Back()
}

func tenantAndFilters(r *web.Request) (tenancy.Tenant, PartnerFilters, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, PartnerFilters{}, err
	}

	var filters PartnerFilters
	err = r.QueryInto(&filters)

	return tenant, filters, err
}

func tenantAndCommissionFilters(r *web.Request) (tenancy.Tenant, CommissionFilters, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, CommissionFilters{}, err
	}

	var filters CommissionFilters
	err = r.QueryInto(&filters)

	return tenant, filters, err
}

func listing(tenant tenancy.Tenant, filters PartnerFilters) *model.Builder[models.Partner] {
	return model.Query[models.Partner]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LivePartners).
		When(filters.Q != nil, func(q *model.Builder[models.Partner]) *model.Builder[models.Partner] {
			return lookups.MatchingEveryWord[models.Partner](*filters.Q,
				"partners.name", "partners.city", "partners.email", "partners.phone")(q)
		}).
		When(filters.Status != nil, func(q *model.Builder[models.Partner]) *model.Builder[models.Partner] {
			return q.WhereEq("status", *filters.Status)
		}).
		Scope(records.Narrowed[models.Partner](models.EntityPartner, tenant.WorkspaceID, filters.Tag, filters.Field, filters.Value)).
		OrderBy("name").
		OrderBy("id")
}

func figuresOf(ctx context.Context, tenant tenancy.Tenant, partnerID uuid.UUID) (partnerFigures, error) {
	var figures partnerFigures
	var err error

	deals := func(status models.DealStatus) *model.Builder[models.Deal] {
		return model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partnerID).
			Scope(models.LiveDeals).
			WhereEq("status", status)
	}
	commissions := func() *model.Builder[models.Commission] {
		return model.Query[models.Commission]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("partner_id", partnerID)
	}

	if figures.OpenDeals, err = deals(models.DealOpen).Count(ctx); err != nil {
		return figures, err
	}
	if figures.OpenValueMinor, err = deals(models.DealOpen).Sum[int64](ctx, "base_value_minor"); err != nil {
		return figures, err
	}
	if figures.WonDeals, err = deals(models.DealWon).Count(ctx); err != nil {
		return figures, err
	}
	if figures.WonValueMinor, err = deals(models.DealWon).Sum[int64](ctx, "base_value_minor"); err != nil {
		return figures, err
	}
	if figures.UnpaidCommissionMinor, err = commissions().Scope(models.UnpaidCommissions).Sum[int64](ctx, "amount_minor"); err != nil {
		return figures, err
	}
	figures.PaidCommissionMinor, err = commissions().WhereEq("status", models.CommissionPaid).Sum[int64](ctx, "amount_minor")

	return figures, err
}

func isAllowedTransition(from, to models.CommissionStatus) bool {
	unpaid := from == models.CommissionAccrued || from == models.CommissionApproved

	switch to {
	case models.CommissionApproved:
		return from == models.CommissionAccrued
	case models.CommissionPaid, models.CommissionVoid:
		return unpaid
	}

	return false
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Partner, error) {
	return model.Query[models.Partner]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LivePartners).
		First(ctx)
}

func authorizationIDs(r *web.Request) (partnerID, authorizationID uuid.UUID, err error) {
	if partnerID, err = lookups.RouteID(r, "partner"); err != nil {
		return partnerID, authorizationID, err
	}
	authorizationID, err = lookups.RouteID(r, "authorization")

	return partnerID, authorizationID, err
}

func findAuthorization(ctx context.Context, tenant tenancy.Tenant, partnerID, id uuid.UUID) (models.PartnerProduct, error) {
	return model.Query[models.PartnerProduct]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("partner_id", partnerID).
		WhereEq("id", id).
		Scope(models.LivePartnerProducts).
		First(ctx)
}

func commissionBpsOf(percent numeric.Decimal) (int32, error) {
	bps, ok := money.BpsFromPercent(percent)
	if !ok {
		return 0, lookups.Invalid("commission_percent", "Enter a percentage between 0 and 100 with at most two decimals.")
	}

	return bps, nil
}

func overrideBpsOf(percent *numeric.Decimal) (*int32, error) {
	if percent == nil {
		return nil, nil
	}

	bps, err := commissionBpsOf(*percent)

	return &bps, err
}
