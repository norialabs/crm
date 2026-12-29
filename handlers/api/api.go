package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/rate"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/events"
	"app/handlers/access"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/deals"
	"app/handlers/lookups"
	"app/handlers/messages"
	"app/handlers/objects"
	"app/handlers/partners"
	"app/handlers/products"
	"app/handlers/quotes"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/tenancy"
)

type tokenKey struct{}

func Token(ctx context.Context) (models.APIToken, bool) {
	token, ok := ctx.Value(tokenKey{}).(models.APIToken)

	return token, ok
}

func Authenticate(source events.Source, abilities ...models.TokenAbility) web.Middleware {
	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		plain := r.BearerToken()
		if plain == "" {
			return unauthorized(r, source)
		}

		token, err := tenancy.ByTokenHash(r, access.HashToken(plain), func(ctx context.Context) (models.APIToken, error) {
			return model.Query[models.APIToken]().
				WhereEq("token_hash", access.HashToken(plain)).
				Scope(models.LiveTokens).
				First(ctx)
		})
		if db.IsNotFound(err) {
			return unauthorized(r, source)
		}
		if err != nil {
			return web.Fail(err)
		}
		if token.ExpiresAt != nil && token.ExpiresAt.Before(date.Now(r)) {
			return unauthorized(r, source)
		}
		if token.OAuthClientID != nil && (source != events.SourceMCP ||
			token.OAuthResource != nil && *token.OAuthResource != access.MCPResource(r)) {
			return unauthorized(r, source)
		}
		if !containsAbility(abilities, token.Ability) {
			return web.Abort(http.StatusForbidden)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && token.Ability == models.AbilityRead && source != events.SourceMCP {
			return web.Abort(http.StatusForbidden)
		}

		limit := rate.PerMinute(600)
		if _, err := rate.Attempt(r, "api:"+token.ID.String(), limit); err != nil {
			return web.Fail(err)
		}

		tenant, user, err := tenantOf(r, token)
		if err != nil {
			return unauthorized(r, source)
		}
		if (source == events.SourceAPI && !tenant.Capabilities.RESTAPI) || (source == events.SourceMCP && !tenant.Capabilities.MCPConnector) {
			return web.JSON(map[string]string{"message": "This workspace's plan does not include API or MCP access. Upgrade to Scale or Enterprise."}).WithStatus(http.StatusForbidden)
		}

		if token.LastUsedAt == nil || token.LastUsedAt.Before(date.Now(r).Add(-time.Minute)) {
			_ = tenancy.Run(r, token.WorkspaceID, func(ctx context.Context) error {
				return model.Update(ctx, &token, db.Values{"last_used_at": date.Now(ctx)})
			})
		}

		ctx := tenancy.ActAs(r.Context(), tenant, &user, source)
		ctx = context.WithValue(ctx, tokenKey{}, token)

		return next(r.WithContext(ctx))
	})
}

func tenantOf(ctx context.Context, token models.APIToken) (tenancy.Tenant, models.User, error) {
	return tenancy.Member(ctx, token.WorkspaceID, token.UserID)
}

func containsAbility(abilities []models.TokenAbility, ability models.TokenAbility) bool {
	for _, allowed := range abilities {
		if allowed == ability {
			return true
		}
	}

	return false
}

func unauthorized(ctx context.Context, source events.Source) *web.Response {
	response := web.JSON(map[string]string{"message": "Send a valid API token as a Bearer token."}).WithStatus(http.StatusUnauthorized)
	if source == events.SourceMCP {
		return response.WithHeader("WWW-Authenticate", `Bearer resource_metadata="`+access.ResourceMetadataURL(ctx)+`"`)
	}

	return response
}

func Me(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	token, _ := Token(r)

	return web.JSON(map[string]any{
		"workspace": map[string]string{"id": tenant.WorkspaceID.String(), "slug": tenant.Slug, "name": tenant.Name, "currency": tenant.Currency, "timezone": tenant.Timezone},
		"user":      models.CurrentUser(r),
		"role":      tenant.Role,
		"ability":   token.Ability,
	})
}

type Page struct {
	Page          int        `json:"page"`
	PerPage       int        `json:"per_page"`
	UpdatedSince  *time.Time `json:"updated_since"`
	Q             *string    `json:"q"`
	Owner         *uuid.UUID `json:"owner_id"`
	Status        *string    `json:"status"`
	Pipeline      *uuid.UUID `json:"pipeline_id"`
	Company       *uuid.UUID `json:"company_id"`
	ObjectType    *uuid.UUID `json:"object_type_id"`
	Object        *uuid.UUID `json:"object_id"`
	Contact       *uuid.UUID `json:"contact_id"`
	Partner       *uuid.UUID `json:"partner_id"`
	Deal          *uuid.UUID `json:"deal_id"`
	Tag           *uuid.UUID `json:"tag_id"`
	Open          *bool      `json:"open"`
	IncludeClosed bool       `json:"include_archived"`
}

func (f *Page) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Page, rule.Min(1)),
		rule.Field(&f.PerPage, rule.Min(1), rule.Max(100)),
		rule.Field(&f.Q, rule.Max(128)),
		rule.Field(&f.Status, rule.Max(16)),
	)
}

func page(r *web.Request) (tenancy.Tenant, Page, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, Page{}, err
	}

	query := Page{Page: 1, PerPage: 50}
	err = r.QueryInto(&query)

	return tenant, query, err
}

func since[T any](q *model.Builder[T], query Page) *model.Builder[T] {
	if query.UpdatedSince == nil {
		return q
	}

	return q.WhereGt("updated_at", *query.UpdatedSince)
}

func ListDeals(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	filters := deals.DealFilters{Q: query.Q, Owner: query.Owner, Partner: query.Partner, Pipeline: query.Pipeline, Tag: query.Tag}
	if query.Status != nil {
		status := models.DealStatus(*query.Status)
		filters.Status = &status
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		found, err := since(deals.Listing(tenant, filters), query).
			When(query.Company != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return q.WhereEq("company_id", *query.Company)
			}).
			When(query.Contact != nil, func(q *model.Builder[models.Deal]) *model.Builder[models.Deal] {
				return q.WhereEq("contact_id", *query.Contact)
			}).
			OrderByDesc("updated_at").
			OrderByDesc("id").
			Paginate(ctx, r.Page(query.PerPage))
		if err != nil {
			return nil, err
		}
		deals.HidePartners(tenant, found.Items())

		return found, nil
	})
}

type DealInput struct {
	deals.NewDeal
	Fields map[string][]string `json:"fields"`
	Tags   []string            `json:"tags"`
}

func (f *DealInput) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Fields, rule.Max(200)),
		rule.Field(&f.Tags, rule.Max(50), rule.Each(rule.Max(64))),
	)
}

func CreateDeal(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[DealInput]()
	if err != nil {
		return web.Fail(err)
	}

	deal, err := deals.Create(r, tenant, form.NewDeal)
	if err != nil {
		return web.Fail(err)
	}
	if err := decorate(r, tenant, models.EntityDeal, deal.ID, form.Fields, form.Tags); err != nil {
		return web.Fail(err)
	}

	return showDeal(r, tenant, deal.ID, http.StatusCreated)
}

func ShowDeal(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	return showDeal(r, tenant, id, http.StatusOK)
}

func showDeal(r *web.Request, tenant tenancy.Tenant, id uuid.UUID, status int) *web.Response {
	deal, err := deals.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return withExtras(r, tenant, models.EntityDeal, id, deal, status)
}

type DealPatch struct {
	deals.DealDetails
	Fields map[string][]string `json:"fields"`
	Tags   []string            `json:"tags"`
}

func (f *DealPatch) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Fields, rule.Max(200)),
		rule.Field(&f.Tags, rule.Max(50), rule.Each(rule.Max(64))),
	)
}

func UpdateDeal(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	current, err := deals.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	form := DealPatch{DealDetails: deals.DealDetails{
		Title: current.Title, CompanyID: current.CompanyID, ContactID: current.ContactID,
		PartnerID: current.PartnerID, OwnerID: current.OwnerID, ExpectedCloseOn: current.ExpectedCloseOn,
		Description: current.Description,
	}}
	value := majorOf(current.ValueMinor, current.Currency)
	form.Value = &value
	form, sentTags, err := merged(r, form)
	if err != nil {
		return web.Fail(err)
	}
	if !sentTags {
		form.Tags = nil
	}

	if _, err := deals.Edit(r, tenant, id, form.DealDetails); err != nil {
		return web.Fail(err)
	}
	if err := decorate(r, tenant, models.EntityDeal, id, form.Fields, form.Tags); err != nil {
		return web.Fail(err)
	}

	return showDeal(r, tenant, id, http.StatusOK)
}

func DeleteDeal(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}
	if err := deals.Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func MoveDeal(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[deals.StageMove]()
	if err != nil {
		return web.Fail(err)
	}
	if _, err := deals.Move(r, tenant, id, form.PipelineStageID); err != nil {
		return web.Fail(err)
	}

	return showDeal(r, tenant, id, http.StatusOK)
}

type Outcome struct {
	Outcome    string  `json:"outcome"`
	LostReason *string `json:"lost_reason"`
}

func (f *Outcome) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Outcome, rule.Required, rule.In("won", "lost", "open")),
		rule.Field(&f.LostReason, rule.Max(256)),
	)
}

func CloseDeal(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Outcome]()
	if err != nil {
		return web.Fail(err)
	}

	if form.Outcome == "open" {
		_, err = deals.Reopen(r, tenant, id)
	} else {
		_, err = deals.Close(r, tenant, id, deals.Closing{Outcome: deals.Outcome(form.Outcome), LostReason: form.LostReason})
	}
	if err != nil {
		return web.Fail(err)
	}

	return showDeal(r, tenant, id, http.StatusOK)
}

func ListCompanies(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	filters := accounts.AccountFilters{Q: query.Q, Owner: query.Owner, Tag: query.Tag}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		return since(accounts.CompanyListing(tenant, filters), query).Paginate(ctx, r.Page(query.PerPage))
	})
}

type CompanyInput struct {
	accounts.CompanyForm
	Fields map[string][]string `json:"fields"`
	Tags   []string            `json:"tags"`
}

func (f *CompanyInput) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Fields, rule.Max(200)), rule.Field(&f.Tags, rule.Max(50), rule.Each(rule.Max(64))))
}

func CreateCompany(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[CompanyInput]()
	if err != nil {
		return web.Fail(err)
	}

	company, err := accounts.CreateCompany(r, tenant, form.CompanyForm)
	if err != nil {
		return web.Fail(err)
	}
	if err := decorate(r, tenant, models.EntityCompany, company.ID, form.Fields, form.Tags); err != nil {
		return web.Fail(err)
	}

	return showCompany(r, tenant, company.ID, http.StatusCreated)
}

func ShowCompany(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "company")
	if err != nil {
		return web.Fail(err)
	}

	return showCompany(r, tenant, id, http.StatusOK)
}

func showCompany(r *web.Request, tenant tenancy.Tenant, id uuid.UUID, status int) *web.Response {
	company, err := accounts.FindCompany(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return withExtras(r, tenant, models.EntityCompany, id, company, status)
}

func UpdateCompany(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "company")
	if err != nil {
		return web.Fail(err)
	}

	current, err := accounts.FindCompany(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	form := CompanyInput{CompanyForm: accounts.CompanyForm{
		Name: current.Name, Website: current.Website, Email: current.Email, Phone: current.Phone,
		City: current.City, Country: current.Country, OwnerID: current.OwnerID, Notes: current.Notes,
	}}
	form, sentTags, err := merged(r, form)
	if err != nil {
		return web.Fail(err)
	}
	if !sentTags {
		form.Tags = nil
	}

	if _, err := accounts.EditCompany(r, tenant, id, form.CompanyForm); err != nil {
		return web.Fail(err)
	}
	if err := decorate(r, tenant, models.EntityCompany, id, form.Fields, form.Tags); err != nil {
		return web.Fail(err)
	}

	return showCompany(r, tenant, id, http.StatusOK)
}

func DeleteCompany(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "company")
	if err != nil {
		return web.Fail(err)
	}
	if err := accounts.RemoveCompany(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ListContacts(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	filters := accounts.AccountFilters{Q: query.Q, Owner: query.Owner, Tag: query.Tag}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		found, err := since(accounts.ContactListing(tenant, filters), query).
			When(query.Company != nil, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
				return q.WhereEq("company_id", *query.Company)
			}).
			Paginate(ctx, r.Page(query.PerPage))
		if err != nil {
			return nil, err
		}
		accounts.HideContactPartners(tenant, found.Items())

		return found, nil
	})
}

type ContactInput struct {
	accounts.ContactForm
	Fields map[string][]string `json:"fields"`
	Tags   []string            `json:"tags"`
}

func (f *ContactInput) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Fields, rule.Max(200)), rule.Field(&f.Tags, rule.Max(50), rule.Each(rule.Max(64))))
}

func CreateContact(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ContactInput]()
	if err != nil {
		return web.Fail(err)
	}

	contact, err := accounts.CreateContact(r, tenant, form.ContactForm)
	if err != nil {
		return web.Fail(err)
	}
	if err := decorate(r, tenant, models.EntityContact, contact.ID, form.Fields, form.Tags); err != nil {
		return web.Fail(err)
	}

	return showContact(r, tenant, contact.ID, http.StatusCreated)
}

func ShowContact(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "contact")
	if err != nil {
		return web.Fail(err)
	}

	return showContact(r, tenant, id, http.StatusOK)
}

func showContact(r *web.Request, tenant tenancy.Tenant, id uuid.UUID, status int) *web.Response {
	contact, err := accounts.FindContact(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return withExtras(r, tenant, models.EntityContact, id, contact, status)
}

func UpdateContact(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "contact")
	if err != nil {
		return web.Fail(err)
	}

	current, err := accounts.FindContact(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	form := ContactInput{ContactForm: accounts.ContactForm{
		FirstName: current.FirstName, LastName: current.LastName, JobTitle: current.JobTitle, Email: current.Email,
		Phone: current.Phone, CompanyID: current.CompanyID, PartnerID: current.PartnerID,
		OwnerID: current.OwnerID, Notes: current.Notes,
	}}
	form, sentTags, err := merged(r, form)
	if err != nil {
		return web.Fail(err)
	}
	if !sentTags {
		form.Tags = nil
	}

	if _, err := accounts.EditContact(r, tenant, id, form.ContactForm); err != nil {
		return web.Fail(err)
	}
	if err := decorate(r, tenant, models.EntityContact, id, form.Fields, form.Tags); err != nil {
		return web.Fail(err)
	}

	return showContact(r, tenant, id, http.StatusOK)
}

func DeleteContact(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "contact")
	if err != nil {
		return web.Fail(err)
	}
	if err := accounts.RemoveContact(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ListPartners(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	filters := partners.PartnerFilters{Q: query.Q, Tag: query.Tag}
	if query.Status != nil {
		status := models.PartnerStatus(*query.Status)
		filters.Status = &status
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		return since(partners.Listing(tenant, filters), query).Paginate(ctx, r.Page(query.PerPage))
	})
}

func CreatePartner(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[partners.PartnerForm]()
	if err != nil {
		return web.Fail(err)
	}

	partner, err := partners.Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	return withExtras(r, tenant, models.EntityPartner, partner.ID, partner, http.StatusCreated)
}

func ShowPartner(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	partner, err := partners.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return withExtras(r, tenant, models.EntityPartner, id, partner, http.StatusOK)
}

func UpdatePartner(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	current, err := partners.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	form := partners.PartnerForm{
		Name: current.Name, Status: current.Status, CommissionPercent: percentOf(current.CommissionBps),
		Website: current.Website, Email: current.Email, Phone: current.Phone, City: current.City,
		Country: current.Country, OwnerID: current.OwnerID, JoinedOn: current.JoinedOn, Notes: current.Notes,
	}
	form, _, err = merged(r, form)
	if err != nil {
		return web.Fail(err)
	}

	partner, err := partners.Edit(r, tenant, id, form)
	if err != nil {
		return web.Fail(err)
	}

	return withExtras(r, tenant, models.EntityPartner, id, partner, http.StatusOK)
}

func DeletePartner(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "partner")
	if err != nil {
		return web.Fail(err)
	}
	if err := partners.Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ListProducts(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		return since(model.Query[models.Product]().WhereEq("workspace_id", tenant.WorkspaceID), query).
			When(!query.IncludeClosed, func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
				return q.Scope(models.ActiveProducts)
			}).
			When(query.Q != nil, func(q *model.Builder[models.Product]) *model.Builder[models.Product] {
				return q.WhereRaw("(name || ' ' || code) ILIKE ?", lookups.Containing(*query.Q))
			}).
			OrderBy("name").
			OrderBy("id").
			Paginate(ctx, r.Page(query.PerPage))
	})
}

func CreateProduct(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[products.ProductForm]()
	if err != nil {
		return web.Fail(err)
	}

	product, err := products.Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": product}).WithStatus(http.StatusCreated)
}

func ShowProduct(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "product")
	if err != nil {
		return web.Fail(err)
	}

	product, err := products.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": product})
}

func UpdateProduct(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "product")
	if err != nil {
		return web.Fail(err)
	}

	current, err := products.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	form := products.ProductForm{
		Name: current.Name, Code: current.Code, Description: current.Description,
		Price: majorOf(current.PriceMinor, current.Currency), BillingPeriod: current.BillingPeriod,
	}
	form, _, err = merged(r, form)
	if err != nil {
		return web.Fail(err)
	}

	product, err := products.Edit(r, tenant, id, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": product})
}

func ListObjectTypes(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}
	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		return since(model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.ActiveObjectTypes), query).
			OrderBy("position").OrderBy("id").Paginate(ctx, r.Page(query.PerPage))
	})
}

func ListObjects(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}
	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		list := since(model.Query[models.Object]().With("type").WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveObjects), query)
		if query.ObjectType != nil {
			list = list.WhereEq("object_type_id", *query.ObjectType)
		}
		if query.Q != nil && *query.Q != "" {
			list = list.Scope(lookups.MatchingEveryWord[models.Object](*query.Q, "objects.name", "objects.notes"))
		}
		return list.OrderByDesc("updated_at").OrderBy("id").Paginate(ctx, r.Page(query.PerPage))
	})
}

type ObjectInput struct {
	objects.ObjectForm
	Fields map[string][]string `json:"fields"`
	Tags   []string            `json:"tags"`
}

func (f *ObjectInput) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Fields, rule.Max(200)), rule.Field(&f.Tags, rule.Max(50), rule.Each(rule.Max(64))))
}

func CreateObject(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ObjectInput]()
	if err != nil {
		return web.Fail(err)
	}
	object, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Object, error) {
		object, err := objects.Create(ctx, tenant, form.ObjectForm)
		if err != nil {
			return object, err
		}
		return object, decorate(ctx, tenant, models.EntityObject, object.ID, form.Fields, form.Tags)
	})
	if err != nil {
		return web.Fail(err)
	}
	return withExtras(r, tenant, models.EntityObject, object.ID, object, http.StatusCreated)
}

func ShowObject(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "object")
	if err != nil {
		return web.Fail(err)
	}
	object, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Object, error) {
		return objects.Find(ctx, tenant, id)
	})
	if err != nil {
		return web.Fail(err)
	}
	return withExtras(r, tenant, models.EntityObject, id, object, http.StatusOK)
}

func UpdateObject(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "object")
	if err != nil {
		return web.Fail(err)
	}
	object, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Object, error) {
		current, err := objects.Find(ctx, tenant, id)
		if err != nil {
			return current, err
		}
		form, sentTags, err := merged(r, ObjectInput{ObjectForm: objects.ObjectForm{
			ObjectTypeID: current.ObjectTypeID, Name: current.Name, OwnerID: current.OwnerID, CompanyID: current.CompanyID,
			ContactID: current.ContactID, DealID: current.DealID, Notes: current.Notes,
		}})
		if err != nil {
			return current, err
		}
		if form.ObjectTypeID != current.ObjectTypeID {
			return current, lookups.Invalid("object_type_id", "The kind of an existing record cannot change.")
		}
		if !sentTags {
			form.Tags = nil
		}
		object, err := objects.Edit(ctx, tenant, id, form.ObjectForm)
		if err != nil {
			return object, err
		}
		return object, decorate(ctx, tenant, models.EntityObject, id, form.Fields, form.Tags)
	})
	if err != nil {
		return web.Fail(err)
	}
	return withExtras(r, tenant, models.EntityObject, id, object, http.StatusOK)
}

func DeleteObject(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "object")
	if err != nil {
		return web.Fail(err)
	}
	if _, err := objects.Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}
	return web.NoContent()
}

func ListActivities(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		found, err := since(model.Query[models.Activity]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveActivities), query).
			When(query.Deal != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("deal_id", *query.Deal)
			}).
			When(query.Company != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("company_id", *query.Company)
			}).
			When(query.Contact != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("contact_id", *query.Contact)
			}).
			When(query.Partner != nil && tenant.Partners, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("partner_id", *query.Partner)
			}).
			When(query.Owner != nil, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("assignee_id", *query.Owner)
			}).
			When(query.Open != nil && *query.Open, func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.Scope(models.OpenTasks)
			}).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Paginate(ctx, r.Page(query.PerPage))
		if err != nil {
			return nil, err
		}
		if !tenant.Partners {
			for index := range found.Items() {
				found.Items()[index].ForgetPartner()
			}
		}

		return found, nil
	})
}

func CreateActivity(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[activities.ActivityForm]()
	if err != nil {
		return web.Fail(err)
	}

	activity, err := activities.Create(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": activity}).WithStatus(http.StatusCreated)
}

func ShowActivity(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	activity, err := activities.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}
	if !tenant.Partners {
		activity.ForgetPartner()
	}

	return web.JSON(map[string]any{"data": activity})
}

func CompleteActivity(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	activity, err := activities.Complete(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": activity})
}

func DeleteActivity(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "activity")
	if err != nil {
		return web.Fail(err)
	}
	if err := activities.Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ListPipelines(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	pipelines, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]lookups.PipelineChoice, error) {
		return lookups.Pipelines(ctx, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": pipelines})
}

func ListMembers(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	members, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]lookups.Choice, error) {
		return lookups.Members(ctx, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": members})
}

func ListFields(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	fields, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.CustomField, error) {
		all := []models.CustomField{}
		for _, entity := range models.LinkableEntities {
			found, err := records.ActiveFields(ctx, tenant, entity)
			if err != nil {
				return nil, err
			}
			all = append(all, found...)
		}

		return all, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": fields})
}

func Search(r *web.Request) *web.Response {
	return records.Search(r)
}

func merged[T any](r *web.Request, current T) (T, bool, error) {
	sent, err := r.JSON[map[string]json.RawMessage]()
	if err != nil {
		return current, false, err
	}

	base, err := json.Marshal(current)
	if err != nil {
		return current, false, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(base, &fields); err != nil {
		return current, false, err
	}
	for key, value := range sent {
		fields[key] = value
	}

	combined, err := json.Marshal(fields)
	if err != nil {
		return current, false, err
	}
	var form T
	if err := json.Unmarshal(combined, &form); err != nil {
		return form, false, &web.Error{Status: http.StatusBadRequest, Message: "The body could not be read: " + err.Error()}
	}
	_, sentTags := sent["tags"]

	failed, err := validation.Validate(r, &form)
	if err != nil {
		return form, sentTags, err
	}
	if len(failed) > 0 {
		return form, sentTags, &web.InputError{Fields: failed}
	}

	return form, sentTags, nil
}

func subject(r *web.Request, name string) (tenancy.Tenant, uuid.UUID, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, uuid.UUID{}, err
	}

	id, err := lookups.RouteID(r, name)

	return tenant, id, err
}

func majorOf(minor int64, currency string) numeric.Decimal {
	parsed, _ := numeric.Parse(money.Major(minor, currency))

	return parsed
}

func percentOf(bps int32) numeric.Decimal {
	return numeric.New(int64(bps), 2)
}

func paginate(r *web.Request, tenant tenancy.Tenant, query Page, list func(ctx context.Context) (any, error)) *web.Response {
	result, err := tenancy.RunValue(r, tenant.WorkspaceID, list)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(result)
}

type withFields struct {
	Data   any                  `json:"data"`
	Fields []records.FieldEntry `json:"fields"`
	Tags   []models.Tag         `json:"tags"`
}

func withExtras(r *web.Request, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, record any, status int) *web.Response {
	extras, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (records.Extras, error) {
		return records.Load(ctx, tenant, entity, id)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(withFields{Data: record, Fields: extras.Fields, Tags: extras.Tags}).WithStatus(status)
}

func decorate(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, fields map[string][]string, tags []string) error {
	if len(fields) == 0 && tags == nil {
		return nil
	}

	return tenant.Scope(ctx, func(ctx context.Context) error {
		if len(fields) > 0 {
			keyed, err := fieldIDs(ctx, tenant, entity, id, fields)
			if err != nil {
				return err
			}
			if err := records.SaveValues(ctx, tenant, entity, id, keyed); err != nil {
				return err
			}
		}
		if tags == nil {
			return nil
		}

		wanted := make([]uuid.UUID, 0, len(tags))
		for _, name := range tags {
			if strings.TrimSpace(name) == "" {
				continue
			}
			tag, err := records.EnsureTag(ctx, tenant, name)
			if err != nil {
				return err
			}
			wanted = append(wanted, tag.ID)
		}

		return records.SetTags(ctx, tenant, entity, id, wanted)
	})
}

func fieldIDs(ctx context.Context, tenant tenancy.Tenant, entity models.Entity, id uuid.UUID, fields map[string][]string) (map[string][]string, error) {
	var active []models.CustomField
	var err error
	if entity == models.EntityObject {
		object, findErr := objects.Find(ctx, tenant, id)
		if findErr != nil {
			return nil, findErr
		}
		active, err = records.ObjectFields(ctx, tenant, object.ObjectTypeID)
	} else {
		active, err = records.ActiveFields(ctx, tenant, entity)
	}
	if err != nil {
		return nil, err
	}

	keyed := make(map[string][]string, len(fields))
	for key, values := range fields {
		matched := false
		for _, field := range active {
			if field.Key == key || field.ID.String() == key {
				keyed[field.ID.String()] = values
				matched = true
			}
		}
		if !matched {
			return nil, lookups.Invalid("fields."+key, "There is no field with this key.")
		}
	}

	return keyed, nil
}

func UpdateActivity(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "activity")
	if err != nil {
		return web.Fail(err)
	}

	current, err := activities.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	form := activities.ActivityForm{
		Kind: current.Kind, Subject: current.Subject, Body: current.Body, AssigneeID: current.AssigneeID,
		DealID: current.DealID, CompanyID: current.CompanyID, ContactID: current.ContactID, PartnerID: current.PartnerID,
		Done: current.CompletedAt != nil, ObjectID: current.ObjectID,
		CallDirection: current.CallDirection, CallOutcome: current.CallOutcome, InviteContact: current.InviteContact,
	}
	if current.DueAt != nil {
		due := activities.LocalAt(*current.DueAt, tenant.Timezone)
		form.DueAt = &due
	}
	if current.EndsAt != nil {
		ends := activities.LocalAt(*current.EndsAt, tenant.Timezone)
		form.EndsAt = &ends
	}
	form, _, err = merged(r, form)
	if err != nil {
		return web.Fail(err)
	}

	activity, err := activities.Edit(r, tenant, id, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": activity})
}

func DeleteProduct(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "product")
	if err != nil {
		return web.Fail(err)
	}
	if _, err := products.Archive(r, tenant, id, true); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ListDealProducts(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	lines, err := deals.Lines(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": lines})
}

func CreateDealProduct(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[deals.Line]()
	if err != nil {
		return web.Fail(err)
	}

	line, err := deals.AddLine(r, tenant, id, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": line}).WithStatus(http.StatusCreated)
}

func UpdateDealProduct(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}
	lineID, err := lookups.RouteID(r, "line")
	if err != nil {
		return web.Fail(err)
	}

	lines, err := deals.Lines(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}
	index := slices.IndexFunc(lines, func(line models.DealProduct) bool { return line.ID == lineID })
	if index < 0 {
		return web.Abort(http.StatusNotFound)
	}
	current := lines[index]

	price := majorOf(current.UnitPriceMinor, current.Currency)
	discount := percentOf(current.DiscountBps)
	form, _, err := merged(r, deals.Line{ProductID: current.ProductID, Quantity: current.Quantity, UnitPrice: &price, DiscountPercent: &discount})
	if err != nil {
		return web.Fail(err)
	}

	line, err := deals.EditLine(r, tenant, id, lineID, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": line})
}

func DeleteDealProduct(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}
	lineID, err := lookups.RouteID(r, "line")
	if err != nil {
		return web.Fail(err)
	}
	if err := deals.RemoveLine(r, tenant, id, lineID); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func ListQuotes(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		return since(model.Query[models.Quote]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveQuotes), query).
			When(query.Deal != nil, func(q *model.Builder[models.Quote]) *model.Builder[models.Quote] {
				return q.WhereEq("deal_id", *query.Deal)
			}).
			When(query.Status != nil, func(q *model.Builder[models.Quote]) *model.Builder[models.Quote] {
				return q.WhereEq("status", *query.Status)
			}).
			OrderByDesc("number").
			OrderByDesc("id").
			Paginate(ctx, r.Page(query.PerPage))
	})
}

func showQuote(r *web.Request, tenant tenancy.Tenant, id uuid.UUID, status int) *web.Response {
	quote, err := quotes.Load(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": quote, "reference": quote.Reference()}).WithStatus(status)
}

func ShowQuote(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, id, http.StatusOK)
}

func CreateQuote(r *web.Request) *web.Response {
	tenant, dealID, err := subject(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	quote, err := quotes.Draft(r, tenant, dealID)
	if err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, quote.ID, http.StatusCreated)
}

func UpdateQuote(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	current, err := quotes.Load(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}
	tax := percentOf(current.TaxBps)
	discount := majorOf(current.DiscountMinor, current.Currency)
	form, _, err := merged(r, quotes.QuoteDetails{
		Title: current.Title, ValidUntil: current.ValidUntil, TaxPercent: &tax, Discount: &discount, Notes: current.Notes, Terms: current.Terms,
	})
	if err != nil {
		return web.Fail(err)
	}

	if _, err := quotes.Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, id, http.StatusOK)
}

func DeleteQuote(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}
	if _, err := quotes.Remove(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func CreateQuoteLine(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[quotes.LineForm]()
	if err != nil {
		return web.Fail(err)
	}
	if _, err := quotes.AddLine(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, id, http.StatusCreated)
}

func UpdateQuoteLine(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}
	lineID, err := lookups.RouteID(r, "line")
	if err != nil {
		return web.Fail(err)
	}

	current, err := quotes.Load(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}
	index := slices.IndexFunc(current.Lines, func(line models.QuoteLine) bool { return line.ID == lineID })
	if index < 0 {
		return web.Abort(http.StatusNotFound)
	}
	line := current.Lines[index]
	price := majorOf(line.UnitPriceMinor, line.Currency)
	discount := percentOf(line.DiscountBps)
	form, _, err := merged(r, quotes.LineForm{
		ProductID: line.ProductID, Name: &line.Name, Description: line.Description, Quantity: line.Quantity,
		UnitPrice: &price, DiscountPercent: &discount,
	})
	if err != nil {
		return web.Fail(err)
	}

	if _, err := quotes.EditLine(r, tenant, id, lineID, form); err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, id, http.StatusOK)
}

func DeleteQuoteLine(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}
	lineID, err := lookups.RouteID(r, "line")
	if err != nil {
		return web.Fail(err)
	}
	if _, err := quotes.RemoveLine(r, tenant, id, lineID); err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, id, http.StatusOK)
}

func SendQuote(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[quotes.Sending]()
	if err != nil {
		return web.Fail(err)
	}

	quote, link, err := quotes.Publish(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}
	if form.Email != nil {
		if err := quotes.Mail(r, tenant, quote, link, *models.CurrentUser(r), *form.Email, form.Message); err != nil {
			return web.Fail(err)
		}
	}

	return web.JSON(map[string]any{"data": quote, "reference": quote.Reference(), "link": link})
}

func ReviseQuote(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	revised, err := quotes.Redraft(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	return showQuote(r, tenant, revised.ID, http.StatusCreated)
}

func ListCommissions(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		return since(model.Query[models.Commission]().WhereEq("workspace_id", tenant.WorkspaceID), query).
			When(query.Partner != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("partner_id", *query.Partner)
			}).
			When(query.Deal != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("deal_id", *query.Deal)
			}).
			When(query.Status != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("status", *query.Status)
			}).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Paginate(ctx, r.Page(query.PerPage))
	})
}

func UpdateCommission(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "commission")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[partners.Transition]()
	if err != nil {
		return web.Fail(err)
	}

	commission, err := partners.Settle(r, tenant, id, form)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": commission})
}

func ListMessages(r *web.Request) *web.Response {
	tenant, query, err := page(r)
	if err != nil {
		return web.Fail(err)
	}

	return paginate(r, tenant, query, func(ctx context.Context) (any, error) {
		filtered := since(model.Query[models.Message]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveMessages), query)
		if !tenant.Partners {
			filtered = filtered.Scope(models.WithoutPartnerOnlyMessages)
			query.Partner = nil
		}
		for column, value := range map[string]*uuid.UUID{
			"deal_id": query.Deal, "contact_id": query.Contact, "company_id": query.Company, "partner_id": query.Partner,
		} {
			if value != nil {
				filtered = filtered.WhereEq(column, *value)
			}
		}

		found, err := filtered.OrderByDesc("sent_at").OrderByDesc("id").Paginate(ctx, r.Page(query.PerPage))
		if err == nil && !tenant.Partners {
			models.HideMessagePartners(found.Items())
		}
		return found, err
	})
}

func SendMessage(entity models.Entity) func(*web.Request) *web.Response {
	return func(r *web.Request) *web.Response {
		tenant, id, err := subject(r, "record")
		if err != nil {
			return web.Fail(err)
		}

		form, err := r.Validate[messages.Outgoing]()
		if err != nil {
			return web.Fail(err)
		}

		message, err := messages.Send(r, tenant, entity, id, form)
		if _, undelivered := errors.AsType[*messages.Undelivered](err); err != nil && !undelivered {
			return web.Fail(err)
		}

		return web.JSON(map[string]any{"data": message}).WithStatus(http.StatusCreated)
	}
}

func Restore(entity models.Entity) func(*web.Request) *web.Response {
	return func(r *web.Request) *web.Response {
		tenant, id, err := subject(r, "record")
		if err != nil {
			return web.Fail(err)
		}

		err = tenant.Scope(r, func(ctx context.Context) error {
			return actions.Restore(ctx, tenant.WorkspaceID, entity, id, tenant.UserID, tenant.Role.CanManageWorkspace())
		})
		if err != nil {
			return web.Fail(err)
		}

		return web.NoContent()
	}
}

func ListTags(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	tags, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Tag, error) {
		return records.Tags(ctx, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]any{"data": tags})
}
