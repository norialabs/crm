package accounts

import (
	"context"
	"fmt"
	"net/url"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/pagination"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/handlers/automations"
	"app/handlers/lookups"
	"app/handlers/privacy"
	"app/handlers/records"
	"app/models"
	"app/tenancy"
	"app/transfer"
)

type AccountFilters struct {
	Q             *string    `json:"q"`
	Owner         *uuid.UUID `json:"owner"`
	Tag           *uuid.UUID `json:"tag"`
	Field         *uuid.UUID `json:"field"`
	Value         *string    `json:"value"`
	Hot           bool       `json:"hot"`
	NoDeal        bool       `json:"no_deal"`
	Page          int        `json:"page"`
	lookups.Table `json:",inline"`
}

var organizationSorting = lookups.Sorting{
	Table: "organizations",
	Columns: map[string]string{
		"name":    "lower(organizations.name)",
		"city":    "lower(organizations.city)",
		"contact": "lower(coalesce(organizations.email, organizations.phone))",
		"owner":   "(SELECT lower(u.name) FROM users u WHERE u.id = organizations.owner_id)",
		"score":   "coalesce(organizations.score, -1)",
		"updated": "organizations.updated_at",
		"created": "organizations.created_at",
	},
	Fallback: "name",
}

var contactSorting = lookups.Sorting{
	Table: "contacts",
	Columns: map[string]string{
		"name":         "lower(contacts.first_name || ' ' || coalesce(contacts.last_name, ''))",
		"organization": "(SELECT lower(o.name) FROM organizations o WHERE o.workspace_id = contacts.workspace_id AND o.id = contacts.organization_id)",
		"email":        "lower(contacts.email)",
		"phone":        "contacts.phone",
		"owner":        "(SELECT lower(u.name) FROM users u WHERE u.id = contacts.owner_id)",
		"score":        "coalesce(contacts.score, -1)",
		"updated":      "contacts.updated_at",
		"created":      "contacts.created_at",
	},
	Fallback: "name",
}

func (f *AccountFilters) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Q, rule.Max(128)),
		rule.Field(&f.Value, rule.Max(128)),
		rule.Field(&f.Page, rule.Min(1)),
	)
}

func (f AccountFilters) appended() url.Values {
	values := f.Table.Append(url.Values{})
	if f.Q != nil {
		values.Set("q", *f.Q)
	}
	if f.Owner != nil {
		values.Set("owner", f.Owner.String())
	}
	if f.Tag != nil {
		values.Set("tag", f.Tag.String())
	}
	if f.Field != nil && f.Value != nil {
		values.Set("field", f.Field.String())
		values.Set("value", *f.Value)
	}
	if f.NoDeal {
		values.Set("no_deal", "true")
	}

	return values
}

type OrganizationForm struct {
	Name    string     `json:"name"`
	Website *string    `json:"website"`
	Email   *string    `json:"email" transform:"lowercase"`
	Phone   *string    `json:"phone"`
	City    *string    `json:"city"`
	Country *string    `json:"country" transform:"uppercase"`
	OwnerID *uuid.UUID `json:"owner_id"`
	Notes   *string    `json:"notes"`
}

func (f *OrganizationForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(256)),
		rule.Field(&f.Website, rule.URL, rule.Max(256)),
		rule.Field(&f.Email, rule.Email, rule.Max(256)),
		rule.Field(&f.Phone, rule.Max(16), rule.Regex(`\A\+?[0-9 ]{6,16}\z`)),
		rule.Field(&f.City, rule.Max(128)),
		rule.Field(&f.Country, lookups.Matches(`\A[A-Z]{2}\z`)),
		rule.Field(&f.Notes, rule.Max(10000)),
	)
}

func (f OrganizationForm) values() db.Values {
	return db.Values{
		"name":     f.Name,
		"website":  f.Website,
		"email":    f.Email,
		"phone":    f.Phone,
		"city":     f.City,
		"country":  f.Country,
		"owner_id": f.OwnerID,
		"notes":    f.Notes,
	}
}

type ContactForm struct {
	FirstName      string     `json:"first_name"`
	LastName       *string    `json:"last_name"`
	JobTitle       *string    `json:"job_title"`
	Email          *string    `json:"email" transform:"lowercase"`
	Phone          *string    `json:"phone"`
	OrganizationID *uuid.UUID `json:"organization_id"`
	PartnerID      *uuid.UUID `json:"partner_id"`
	OwnerID        *uuid.UUID `json:"owner_id"`
	Notes          *string    `json:"notes"`
}

func (f *ContactForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.FirstName, rule.Required, rule.Max(128)),
		rule.Field(&f.LastName, rule.Max(128)),
		rule.Field(&f.JobTitle, rule.Max(128)),
		rule.Field(&f.Email, rule.Email, rule.Max(256)),
		rule.Field(&f.Phone, rule.Max(16), rule.Regex(`\A\+?[0-9 ]{6,16}\z`)),
		rule.Field(&f.Notes, rule.Max(10000)),
	)
}

func (f ContactForm) values() db.Values {
	return db.Values{
		"first_name":      f.FirstName,
		"last_name":       f.LastName,
		"job_title":       f.JobTitle,
		"email":           f.Email,
		"phone":           f.Phone,
		"organization_id": f.OrganizationID,
		"partner_id":      f.PartnerID,
		"owner_id":        f.OwnerID,
		"notes":           f.Notes,
	}
}

func IndexOrganizations(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	var organizations *pagination.Paginator[models.Organization]
	var members []lookups.Choice
	var extras records.ListExtras
	err = tenant.Scope(r, func(ctx context.Context) error {
		page, err := organizationListing(tenant, filters).
			With("owner").
			Scope(func(q *model.Builder[models.Organization]) *model.Builder[models.Organization] {
				return lookups.Sorted(q, filters.Table, organizationSorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
		if err != nil {
			return err
		}
		organizations = page.Appends(filters.appended())

		if members, err = lookups.Members(ctx, tenant); err != nil {
			return err
		}

		extras, err = records.LoadList(ctx, tenant, models.EntityOrganization, ids(organizations.Items(), func(o models.Organization) uuid.UUID { return o.ID }))

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("organizations/Index", inertia.Props{
		"organizations": organizations,
		"members":       members,
		"filters":       filters,
		"extras":        extras,
	})
}

func ExportOrganizations(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	export := transfer.ExportQuery{Format: transfer.FormatCSV}
	if err := r.QueryInto(&export); err != nil {
		return web.Fail(err)
	}

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Organization, error) {
		return organizationListing(tenant, filters).With("owner").Limit(transfer.MaxExportRows).Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return transfer.Download(r, tenant, models.TransferOrganizations, export.Format, transfer.NewExporter(tenant).Organizations(records))
}

func ShowOrganization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "organization")
	if err != nil {
		return web.Fail(err)
	}

	props := inertia.Props{}
	err = tenant.Scope(r, func(ctx context.Context) error {
		organization, err := findOrganization(ctx, tenant, id)
		if err != nil {
			return err
		}
		if err := model.Load(ctx, &organization, "owner"); err != nil {
			return err
		}

		contacts, err := model.Query[models.Contact]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("organization_id", organization.ID).
			Scope(models.LiveContacts).
			OrderBy("first_name").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return err
		}

		deals, err := model.Query[models.Deal]().
			With("pipeline_stage", "owner").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("organization_id", organization.ID).
			Scope(models.LiveDeals).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Get(ctx)
		if err != nil {
			return err
		}

		dealIDs := make([]uuid.UUID, 0, len(deals))
		for _, deal := range deals {
			dealIDs = append(dealIDs, deal.ID)
		}

		activities, err := model.Query[models.Activity]().
			With("creator", "assignee", "deal").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveActivities).
			WhereGroup(func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
				return q.WhereEq("organization_id", organization.ID).
					OrWhereGroup(func(q *model.Builder[models.Activity]) *model.Builder[models.Activity] {
						return q.WhereIn("deal_id", dealIDs)
					})
			}).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(100).
			Get(ctx)
		if err != nil {
			return err
		}

		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return err
		}

		extras, err := records.Load(ctx, tenant, models.EntityOrganization, organization.ID)
		if err != nil {
			return err
		}

		props["organization"] = organization
		props["extras"] = extras
		props["contacts"] = contacts
		props["deals"] = deals
		props["activities"] = activities
		props["lookups"] = choices

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("organizations/Show", props)
}

func StoreOrganization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[OrganizationForm]()
	if err != nil {
		return web.Fail(err)
	}

	organization, err := CreateOrganization(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", organization.Name+" added.")

	return web.Redirect(tenant.Path("/organizations/" + organization.ID.String()))
}

func CreateOrganization(ctx context.Context, tenant tenancy.Tenant, form OrganizationForm) (models.Organization, error) {
	organization := models.Organization{
		WorkspaceID: tenant.WorkspaceID,
		Name:        form.Name,
		Website:     form.Website,
		Email:       form.Email,
		Phone:       form.Phone,
		City:        form.City,
		Country:     form.Country,
		OwnerID:     form.OwnerID,
		Notes:       form.Notes,
	}

	return organization, tenant.Scope(ctx, func(ctx context.Context) error {
		if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
			return err
		}

		return model.Create(ctx, &organization)
	})
}

func UpdateOrganization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "organization")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[OrganizationForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := EditOrganization(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Organization saved.")

	return web.Back()
}

func EditOrganization(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form OrganizationForm) (models.Organization, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Organization, error) {
		if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
			return models.Organization{}, err
		}

		organization, err := findOrganization(ctx, tenant, id)
		if err != nil {
			return organization, err
		}

		return organization, model.Update(ctx, &organization, form.values())
	})
}

func FindOrganization(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Organization, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Organization, error) {
		return findOrganization(ctx, tenant, id)
	})
}

func OrganizationListing(tenant tenancy.Tenant, filters AccountFilters) *model.Builder[models.Organization] {
	return organizationListing(tenant, filters)
}

func DestroyOrganization(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "organization")
	if err != nil {
		return web.Fail(err)
	}

	if err := RemoveOrganization(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityOrganization, id, "Organization deleted.")

	return web.Redirect(tenant.Path("/organizations"))
}

func RemoveOrganization(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		organization, err := findOrganization(ctx, tenant, id)
		if err != nil {
			return err
		}

		open, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("organization_id", organization.ID).
			Scope(models.OpenDeals).
			Count(ctx)
		if err != nil {
			return err
		}
		if open > 0 {
			return lookups.Invalid("organization", fmt.Sprintf("Close or move its %d open deals first.", open))
		}

		return model.Update(ctx, &organization, db.Values{"deleted_at": date.Now(ctx)})
	})
}

func IndexContacts(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	var contacts *pagination.Paginator[models.Contact]
	var choices lookups.Lookups
	var extras records.ListExtras
	err = tenant.Scope(r, func(ctx context.Context) error {
		page, err := contactListing(tenant, filters).
			With("organization", "partner", "owner").
			Scope(func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
				return lookups.Sorted(q, filters.Table, contactSorting)
			}).
			Paginate(ctx, r.Page(filters.Size()))
		if err != nil {
			return err
		}
		HideContactPartners(tenant, page.Items())
		contacts = page.Appends(filters.appended())

		if choices, err = lookups.Load(ctx, tenant); err != nil {
			return err
		}

		extras, err = records.LoadList(ctx, tenant, models.EntityContact, ids(contacts.Items(), func(c models.Contact) uuid.UUID { return c.ID }))

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("contacts/Index", inertia.Props{
		"contacts": contacts,
		"lookups":  choices,
		"filters":  filters,
		"extras":   extras,
	})
}

func ExportContacts(r *web.Request) *web.Response {
	tenant, filters, err := tenantAndFilters(r)
	if err != nil {
		return web.Fail(err)
	}

	export := transfer.ExportQuery{Format: transfer.FormatCSV}
	if err := r.QueryInto(&export); err != nil {
		return web.Fail(err)
	}

	records, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.Contact, error) {
		return contactListing(tenant, filters).
			With("organization", "partner", "owner").
			Limit(transfer.MaxExportRows).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	HideContactPartners(tenant, records)

	return transfer.Download(r, tenant, models.TransferContacts, export.Format, transfer.NewExporter(tenant).Contacts(records))
}

func ShowContact(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "contact")
	if err != nil {
		return web.Fail(err)
	}

	props := inertia.Props{}
	err = tenant.Scope(r, func(ctx context.Context) error {
		contact, err := findContact(ctx, tenant, id)
		if err != nil {
			return err
		}
		if err := model.Load(ctx, &contact, "organization", "partner", "owner"); err != nil {
			return err
		}
		if !tenant.Partners {
			contact.ForgetPartner()
		}

		deals, err := model.Query[models.Deal]().
			With("pipeline_stage", "owner", "organization").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("contact_id", contact.ID).
			Scope(models.LiveDeals).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Get(ctx)
		if err != nil {
			return err
		}

		activities, err := model.Query[models.Activity]().
			With("creator", "assignee", "deal").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveActivities).
			WhereEq("contact_id", contact.ID).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(100).
			Get(ctx)
		if err != nil {
			return err
		}

		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return err
		}

		extras, err := records.Load(ctx, tenant, models.EntityContact, contact.ID)
		if err != nil {
			return err
		}

		sequences, enrollments, err := automations.ForContact(ctx, tenant, contact.ID)
		if err != nil {
			return err
		}

		props["contact"] = contact
		props["extras"] = extras
		consents, consentHistory, err := privacy.ForContact(ctx, tenant, contact.ID)
		if err != nil {
			return err
		}

		props["sequences"] = sequences
		props["enrollments"] = enrollments
		props["consents"] = consents
		props["consent_history"] = consentHistory
		props["deals"] = deals
		props["activities"] = activities
		props["lookups"] = choices

		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("contacts/Show", props)
}

func StoreContact(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ContactForm]()
	if err != nil {
		return web.Fail(err)
	}

	contact, err := CreateContact(r, tenant, form)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", contact.FullName()+" added.")

	return web.Back()
}

func CreateContact(ctx context.Context, tenant tenancy.Tenant, form ContactForm) (models.Contact, error) {
	contact := models.Contact{
		WorkspaceID:    tenant.WorkspaceID,
		OrganizationID: form.OrganizationID,
		PartnerID:      form.PartnerID,
		FirstName:      form.FirstName,
		LastName:       form.LastName,
		JobTitle:       form.JobTitle,
		Email:          form.Email,
		Phone:          form.Phone,
		OwnerID:        form.OwnerID,
		Notes:          form.Notes,
	}

	return contact, tenant.Scope(ctx, func(ctx context.Context) error {
		if err := ensureContactReferences(ctx, tenant, form); err != nil {
			return err
		}

		return model.Create(ctx, &contact)
	})
}

func UpdateContact(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "contact")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[ContactForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := EditContact(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Contact saved.")

	return web.Back()
}

func EditContact(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form ContactForm) (models.Contact, error) {
	if !tenant.Partners {
		form.PartnerID = nil
	}

	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Contact, error) {
		if err := ensureContactReferences(ctx, tenant, form); err != nil {
			return models.Contact{}, err
		}

		contact, err := findContact(ctx, tenant, id)
		if err != nil {
			return contact, err
		}

		change := form.values()
		if !tenant.Partners {
			delete(change, "partner_id")
		}

		return contact, model.Update(ctx, &contact, change)
	})
}

func FindContact(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Contact, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Contact, error) {
		contact, err := findContact(ctx, tenant, id)
		if err != nil {
			return contact, err
		}

		if err := model.Load(ctx, &contact, "organization", "partner", "owner"); err != nil {
			return contact, err
		}
		if !tenant.Partners {
			contact.ForgetPartner()
		}

		return contact, nil
	})
}

func HideContactPartners(tenant tenancy.Tenant, contacts []models.Contact) {
	if tenant.Partners {
		return
	}
	for index := range contacts {
		contacts[index].ForgetPartner()
	}
}

func ContactListing(tenant tenancy.Tenant, filters AccountFilters) *model.Builder[models.Contact] {
	return contactListing(tenant, filters)
}

func DestroyContact(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "contact")
	if err != nil {
		return web.Fail(err)
	}

	if err := RemoveContact(r, tenant, id); err != nil {
		return web.Fail(err)
	}

	lookups.Deleted(r, models.EntityContact, id, "Contact deleted.")

	return web.Redirect(tenant.Path("/contacts"))
}

func RemoveContact(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) error {
	return tenant.Scope(ctx, func(ctx context.Context) error {
		contact, err := findContact(ctx, tenant, id)
		if err != nil {
			return err
		}

		open, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("contact_id", contact.ID).
			Scope(models.OpenDeals).
			Count(ctx)
		if err != nil {
			return err
		}
		if open > 0 {
			return lookups.Invalid("contact", fmt.Sprintf("They are the contact on %d open deals. Change those first.", open))
		}

		return model.Update(ctx, &contact, db.Values{"deleted_at": date.Now(ctx)})
	})
}

func tenantAndFilters(r *web.Request) (tenancy.Tenant, AccountFilters, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, AccountFilters{}, err
	}

	filters := AccountFilters{Page: 1}
	err = r.QueryInto(&filters)

	return tenant, filters, err
}

func organizationListing(tenant tenancy.Tenant, filters AccountFilters) *model.Builder[models.Organization] {
	return model.Query[models.Organization]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveOrganizations).
		When(filters.Q != nil, func(q *model.Builder[models.Organization]) *model.Builder[models.Organization] {
			return lookups.MatchingEveryWord[models.Organization](*filters.Q,
				"organizations.name", "organizations.city", "organizations.email", "organizations.phone", "organizations.website")(q)
		}).
		When(filters.Owner != nil, func(q *model.Builder[models.Organization]) *model.Builder[models.Organization] {
			return q.WhereEq("owner_id", *filters.Owner)
		}).
		When(filters.Hot, func(q *model.Builder[models.Organization]) *model.Builder[models.Organization] {
			return q.WhereGe("score", 60)
		}).
		When(filters.NoDeal, func(q *model.Builder[models.Organization]) *model.Builder[models.Organization] {
			return q.WhereRaw(`NOT EXISTS (SELECT 1 FROM deals d WHERE d.workspace_id = organizations.workspace_id
                AND d.organization_id = organizations.id AND d.deleted_at IS NULL)`)
		}).
		Scope(records.Narrowed[models.Organization](models.EntityOrganization, tenant.WorkspaceID, filters.Tag, filters.Field, filters.Value)).
		OrderBy("name").
		OrderBy("id")
}

func contactListing(tenant tenancy.Tenant, filters AccountFilters) *model.Builder[models.Contact] {
	return model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		Scope(models.LiveContacts).
		When(filters.Q != nil, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
			return lookups.MatchingEveryWord[models.Contact](*filters.Q,
				"contacts.first_name", "contacts.last_name", "contacts.email", "contacts.phone", "contacts.job_title",
				"(SELECT o.name FROM organizations o WHERE o.workspace_id = contacts.workspace_id AND o.id = contacts.organization_id)")(q)
		}).
		When(filters.Owner != nil, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
			return q.WhereEq("owner_id", *filters.Owner)
		}).
		When(filters.Hot, func(q *model.Builder[models.Contact]) *model.Builder[models.Contact] {
			return q.WhereGe("score", 60)
		}).
		Scope(records.Narrowed[models.Contact](models.EntityContact, tenant.WorkspaceID, filters.Tag, filters.Field, filters.Value)).
		OrderBy("first_name").
		OrderBy("id")
}

func ensureContactReferences(ctx context.Context, tenant tenancy.Tenant, form ContactForm) error {
	if err := lookups.EnsureOwner(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
		return err
	}
	if err := lookups.EnsureOrganization(ctx, tenant, form.OrganizationID); err != nil {
		return err
	}

	return lookups.EnsurePartner(ctx, tenant, form.PartnerID)
}

func findOrganization(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Organization, error) {
	return model.Query[models.Organization]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveOrganizations).
		First(ctx)
}

func findContact(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Contact, error) {
	return model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveContacts).
		First(ctx)
}

func ids[T any](rows []T, key func(T) uuid.UUID) []uuid.UUID {
	keys := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, key(row))
	}

	return keys
}
