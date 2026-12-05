package products

import (
	"context"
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
	"app/models"
	"app/money"
	"app/tenancy"
	"app/transfer"
)

type ProductFilters struct {
	Q             string `json:"q"`
	Archived      bool   `json:"archived"`
	lookups.Table `json:",inline"`
}

var productSorting = lookups.Sorting{
	Table: "products",
	Columns: map[string]string{
		"name":    "lower(products.name)",
		"code":    "products.code",
		"billed":  "products.billing_period",
		"price":   "products.price_minor",
		"created": "products.created_at",
	},
	Fallback: "name",
}

type ProductForm struct {
	Name          string               `json:"name"`
	Code          string               `json:"code" transform:"uppercase"`
	Description   *string              `json:"description"`
	Price         numeric.Decimal      `json:"price"`
	BillingPeriod models.BillingPeriod `json:"billing_period"`
}

func (f *ProductForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Code, rule.Required, rule.Max(32), lookups.Matches(`\A[A-Z0-9][A-Z0-9._-]*\z`)),
		rule.Field(&f.Description, rule.Max(4000)),
		rule.Field(&f.Price, rule.Required, rule.Min(0)),
		rule.Field(&f.BillingPeriod, rule.Required, rule.In(models.BillingPeriods...)),
	)
}

func Index(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	products, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (*pagination.Paginator[models.Product], error) {
		return listing(tenant, filters).
			Scope(func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
				return lookups.Sorted(q, filters.Table, productSorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("products/Index", inertia.Props{
		"products": products,
		"filters":  filters,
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

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Product, error) {
		return listing(tenant, filters).Limit(transfer.MaxExportRows).Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return transfer.Download(r, tenant, models.TransferProducts, export.Format, transfer.NewExporter(tenant).Products(records))
}

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ProductForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Create(r, tenant, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" added to the catalog.")

	return web.Back()
}

func Create(ctx context.Context, tenant tenancy.Tenant, form ProductForm) (models.Product, error) {
	if err := tenant.RequireManager(); err != nil {
		return models.Product{}, err
	}

	price, err := priceOf(form, tenant)
	if err != nil {
		return models.Product{}, err
	}

	product := models.Product{
		WorkspaceID:   tenant.WorkspaceID,
		Name:          form.Name,
		Code:          form.Code,
		Description:   form.Description,
		PriceMinor:    price.Minor,
		Currency:      price.Currency,
		BillingPeriod: form.BillingPeriod,
	}
	err = tenant.Scope(ctx, func(ctx context.Context) error {
		return model.Create(ctx, &product)
	})

	return product, rejectTakenCode(err)
}

func Update(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "product")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ProductForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Product saved.")

	return web.Back()
}

func Edit(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form ProductForm) (models.Product, error) {
	if err := tenant.RequireManager(); err != nil {
		return models.Product{}, err
	}

	price, err := priceOf(form, tenant)
	if err != nil {
		return models.Product{}, err
	}

	product, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Product, error) {
		product, err := find(ctx, tenant, id)
		if err != nil {
			return product, err
		}

		return product, model.Update(ctx, &product, db.Values{
			"name":           form.Name,
			"code":           form.Code,
			"description":    form.Description,
			"price_minor":    price.Minor,
			"billing_period": form.BillingPeriod,
		})
	})

	return product, rejectTakenCode(err)
}

func Archive(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, archived bool) (models.Product, error) {
	if err := tenant.RequireManager(); err != nil {
		return models.Product{}, err
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Product, error) {
		product, err := find(ctx, tenant, id)
		if err != nil {
			return product, err
		}

		var at any
		if archived {
			if product.ArchivedAt != nil {
				return product, nil
			}
			at = date.Now(ctx)
		}

		return product, model.Update(ctx, &product, db.Values{"archived_at": at})
	})
}

func Find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Product, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Product, error) {
		return find(ctx, tenant, id)
	})
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "product")
	if err != nil {
		return web.Fail(err)
	}

	current, err := Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Archive(r, tenant, id, current.ArchivedAt == nil); err != nil {
		return web.Fail(err)
	}

	message := "Product archived. Deals that sold it keep it."
	if current.ArchivedAt != nil {
		message = "Product restored to the catalog."
	}
	inertia.Flash(r, "toast", message)

	return web.Back()
}

func tenantAndFilters(r *web.Request) (tenancy.Tenant, ProductFilters, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, ProductFilters{}, err
	}

	var filters ProductFilters
	err = r.QueryInto(&filters)

	return tenant, filters, err
}

func listing(tenant tenancy.Tenant, filters ProductFilters) *model.Builder[models.Product] {
	return model.Query[models.Product]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		When(filters.Archived, func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
			return q.WhereNotNull("archived_at")
		}).
		When(!filters.Archived, func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
			return q.Scope(models.ActiveProducts)
		}).
		When(filters.Q != "", func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
			return lookups.MatchingEveryWord[models.Product](filters.Q, "products.name", "products.code", "products.description")(q)
		}).
		OrderBy("name").
		OrderBy("id")
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Product, error) {
	return model.Query[models.Product]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		First(ctx)
}

func priceOf(form ProductForm, tenant tenancy.Tenant) (money.Money, error) {
	price, ok := money.FromDecimal(form.Price, tenant.Currency)
	if !ok {
		return price, lookups.Invalid("price", "Enter a price with at most two decimal places.")
	}

	return price, nil
}

func rejectTakenCode(err error) error {
	if db.IsUniqueViolation(err) {
		return lookups.Invalid("code", "Another product already uses this code.")
	}

	return err
}
