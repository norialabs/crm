package portal

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/rate"
	"go.laravel.com/urls"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/events"
	"app/handlers/lookups"
	"app/mails"
	"app/models"
	"app/money"
	"app/notifications"
	"app/telegram"
	"app/tenancy"
)

const (
	sessionKey  = "portal_seat"
	codeMinutes = 15
)

type seat struct {
	WorkspaceID  uuid.UUID `json:"workspace_id"`
	PortalUserID uuid.UUID `json:"portal_user_id"`
}

type Visitor struct {
	Workspace models.Workspace
	User      models.PortalUser
	Partner   models.Partner
}

type visitorKey struct{}

func current(ctx context.Context) Visitor {
	visitor, _ := ctx.Value(visitorKey{}).(Visitor)

	return visitor
}

func workspaceOf(r *web.Request) (models.Workspace, error) {
	workspace, err := model.Query[models.Workspace]().WhereEq("slug", r.PathValue("workspace")).First(r)
	if db.IsNotFound(err) || (err == nil && (!workspace.Available() || !workspace.PartnersEnabled)) {
		return workspace, &web.Error{Status: http.StatusNotFound}
	}

	return workspace, err
}

func Resolve(r *web.Request, next web.Next) *web.Response {
	workspace, err := workspaceOf(r)
	if err != nil {
		return web.Fail(err)
	}

	saved, ok := r.Session().Value[seat](sessionKey)
	if !ok || saved.WorkspaceID != workspace.ID {
		return web.Redirect(urls.To(r, "/p/"+workspace.Slug+"/login"))
	}

	visitor, err := tenancy.RunValue(tenancy.Without(r), workspace.ID, func(ctx context.Context) (Visitor, error) {
		user, err := model.Query[models.PortalUser]().
			With("partner").
			WhereEq("workspace_id", workspace.ID).
			WhereEq("id", saved.PortalUserID).
			Scope(models.LivePortalUsers).
			First(ctx)
		if err != nil {
			return Visitor{}, err
		}

		return Visitor{Workspace: workspace, User: user, Partner: *user.Partner}, nil
	})
	if db.IsNotFound(err) || (err == nil && visitor.Partner.DeletedAt != nil) {
		r.Session().Forget(sessionKey)
		return web.Redirect(urls.To(r, "/p/"+workspace.Slug+"/login"))
	}
	if err != nil {
		return web.Fail(err)
	}

	inertia.Share(r, "portal", map[string]string{
		"workspace": workspace.Name, "slug": workspace.Slug, "partner": visitor.Partner.Name,
		"name": visitor.User.Name, "currency": workspace.Currency,
	})
	inertia.Share(r, "portal_brand", workspace.Brand())

	ctx := events.As(tenancy.Without(r.Context()), nil, events.SourcePortal)

	return next(r.WithContext(contextWith(ctx, visitor)))
}

func contextWith(ctx context.Context, visitor Visitor) context.Context {
	return context.WithValue(ctx, visitorKey{}, visitor)
}

func ShowLogin(r *web.Request) *web.Response {
	workspace, err := workspaceOf(r)
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("portal/Login", inertia.Props{"workspace": workspace.Name, "slug": workspace.Slug, "brand": workspace.Brand()})
}

type CodeRequest struct {
	Email string `json:"email" transform:"lowercase"`
}

func (f *CodeRequest) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(256)))
}

func SendCode(r *web.Request) *web.Response {
	workspace, err := workspaceOf(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[CodeRequest]()
	if err != nil {
		return web.Fail(err)
	}

	for _, attempt := range []struct {
		key   string
		limit rate.Limit
	}{
		{"portal-code:" + workspace.ID.String() + ":" + form.Email, rate.Per(3, 10*time.Minute)},
		{"portal-code-ip:" + r.IP(), rate.PerHour(30)},
	} {
		if _, err := rate.Attempt(r, attempt.key, attempt.limit); err != nil {
			return web.Invalid("email", "Too many codes asked for. Wait a few minutes, then try again.")
		}
	}

	exists, err := tenancy.RunValue(tenancy.Without(r), workspace.ID, func(ctx context.Context) (bool, error) {
		return model.Query[models.PortalUser]().
			WhereEq("workspace_id", workspace.ID).
			WhereRaw("lower(email) = ?", form.Email).
			Scope(models.LivePortalUsers).
			Exists(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	if exists {
		code := sixDigits()
		if err := cache.Put(r, codeKey(workspace.ID, form.Email), actions.HashToken(code), codeMinutes*time.Minute); err != nil {
			return web.Fail(err)
		}
		if err := mail.Use("secure").To(mail.Addr(form.Email)).Queue(r, mails.PortalCodeEmail{From: mails.From(r, workspace.Name), Code: code, Minutes: codeMinutes, Workspace: workspace.Name}); err != nil {
			return web.Fail(err)
		}
	}

	r.Session().Put("portal_email", form.Email)

	return web.Redirect(urls.To(r, "/p/"+workspace.Slug+"/login/code"))
}

func ShowCode(r *web.Request) *web.Response {
	workspace, err := workspaceOf(r)
	if err != nil {
		return web.Fail(err)
	}
	email, ok := r.Session().Value[string]("portal_email")
	if !ok {
		return web.Redirect(urls.To(r, "/p/"+workspace.Slug+"/login"))
	}

	return inertia.Render("portal/Code", inertia.Props{"workspace": workspace.Name, "slug": workspace.Slug, "email": email, "brand": workspace.Brand()})
}

type CodeAttempt struct {
	Code string `json:"code"`
}

func (f *CodeAttempt) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Code, rule.Required, rule.Max(12)))
}

func VerifyCode(r *web.Request) *web.Response {
	workspace, err := workspaceOf(r)
	if err != nil {
		return web.Fail(err)
	}
	email, ok := r.Session().Value[string]("portal_email")
	if !ok {
		return web.Redirect(urls.To(r, "/p/"+workspace.Slug+"/login"))
	}

	form, err := r.Validate[CodeAttempt]()
	if err != nil {
		return web.Fail(err)
	}

	attempts := "portal-verify:" + workspace.ID.String() + ":" + email
	limit := rate.Per(5, 10*time.Minute)
	if _, err := rate.Attempt(r, attempts, limit); err != nil {
		if _, over := errors.AsType[*rate.TooManyAttemptsError](err); over {
			return web.Invalid("code", "Too many wrong codes. Ask for a new one in a few minutes.")
		}

		return web.Fail(err)
	}

	expected, found, err := cache.Get[string](r, codeKey(workspace.ID, email))
	if err != nil {
		return web.Fail(err)
	}
	if !found || expected != actions.HashToken(strings.TrimSpace(form.Code)) {
		return web.Invalid("code", "That code is wrong or has expired.")
	}
	_ = cache.Forget(r, codeKey(workspace.ID, email))
	_ = rate.Clear(r, attempts)

	user, err := tenancy.RunValue(tenancy.Without(r), workspace.ID, func(ctx context.Context) (models.PortalUser, error) {
		user, err := model.Query[models.PortalUser]().
			WhereEq("workspace_id", workspace.ID).
			WhereRaw("lower(email) = ?", email).
			Scope(models.LivePortalUsers).
			First(ctx)
		if err != nil {
			return user, err
		}

		return user, model.Update(ctx, &user, db.Values{"last_signed_in_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	r.Session().Regenerate()
	r.Session().Forget("portal_email")
	r.Session().Put(sessionKey, seat{WorkspaceID: workspace.ID, PortalUserID: user.ID})

	return web.Redirect(urls.To(r, "/p/"+workspace.Slug))
}

func Logout(r *web.Request) *web.Response {
	r.Session().Forget(sessionKey)

	return web.Redirect(urls.To(r, "/p/"+r.PathValue("workspace")+"/login"))
}

type dealRow struct {
	ID              uuid.UUID  `json:"id"`
	Title           string     `json:"title"`
	Company         *string    `json:"company"`
	Stage           string     `json:"stage"`
	Status          string     `json:"status"`
	ValueMinor      int64      `json:"value_minor"`
	Currency        string     `json:"currency"`
	BaseValueMinor  int64      `json:"base_value_minor"`
	ExpectedCloseOn *date.Date `json:"expected_close_on"`
	ClosedAt        *time.Time `json:"closed_at"`
}

type commissionRow struct {
	ID          uuid.UUID  `json:"id"`
	Deal        string     `json:"deal"`
	BaseMinor   int64      `json:"base_minor"`
	RateBps     int32      `json:"rate_bps"`
	AmountMinor int64      `json:"amount_minor"`
	Currency    string     `json:"currency"`
	Status      string     `json:"status"`
	Reference   *string    `json:"reference"`
	CreatedAt   time.Time  `json:"created_at"`
	PaidAt      *time.Time `json:"paid_at"`
}

func Home(r *web.Request) *web.Response {
	visitor := current(r)

	props, err := tenancy.RunValue(r, visitor.Workspace.ID, func(ctx context.Context) (inertia.Props, error) {
		dealRows, err := partnerDeals(ctx, visitor)
		if err != nil {
			return nil, err
		}
		commissions, err := partnerCommissions(ctx, visitor)
		if err != nil {
			return nil, err
		}
		registrations, err := model.Query[models.DealRegistration]().
			WhereEq("workspace_id", visitor.Workspace.ID).
			WhereEq("partner_id", visitor.Partner.ID).
			OrderByDesc("created_at").
			Limit(50).
			Get(ctx)
		if err != nil {
			return nil, err
		}

		totals := map[string]int64{}
		for _, commission := range commissions {
			totals[commission.Status] += commission.AmountMinor
		}

		return inertia.Props{"deals": dealRows, "commissions": commissions, "totals": totals, "registrations": registrations}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("portal/Home", props)
}

func partnerDeals(ctx context.Context, visitor Visitor) ([]dealRow, error) {
	return db.Select[dealRow](ctx, `SELECT d.id, d.title, o.name AS company, s.name AS stage, d.status, d.value_minor, d.currency, d.base_value_minor,
            d.expected_close_on, d.closed_at
        FROM deals d JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
        LEFT JOIN companies o ON o.workspace_id = d.workspace_id AND o.id = d.company_id
        WHERE d.workspace_id = ? AND d.partner_id = ? AND d.deleted_at IS NULL
        ORDER BY d.status = 'open' DESC, d.updated_at DESC LIMIT 200`, visitor.Workspace.ID, visitor.Partner.ID)
}

func partnerCommissions(ctx context.Context, visitor Visitor) ([]commissionRow, error) {
	return db.Select[commissionRow](ctx, `SELECT c.id, d.title AS deal, c.base_minor, c.rate_bps, c.amount_minor, c.currency, c.status,
            c.reference, c.created_at, c.paid_at
        FROM commissions c JOIN deals d ON d.workspace_id = c.workspace_id AND d.id = c.deal_id
        WHERE c.workspace_id = ? AND c.partner_id = ? AND c.status <> 'void'
        ORDER BY c.created_at DESC LIMIT 500`, visitor.Workspace.ID, visitor.Partner.ID)
}

func Statement(r *web.Request) *web.Response {
	visitor := current(r)

	commissions, err := tenancy.RunValue(r, visitor.Workspace.ID, func(ctx context.Context) ([]commissionRow, error) {
		return partnerCommissions(ctx, visitor)
	})
	if err != nil {
		return web.Fail(err)
	}

	var out strings.Builder
	writer := csv.NewWriter(&out)
	_ = writer.Write([]string{"Deal", "Base", "Rate", "Commission", "Currency", "Status", "Reference", "Accrued", "Paid"})
	for _, row := range commissions {
		paid := ""
		if row.PaidAt != nil {
			paid = row.PaidAt.Format("2006-01-02")
		}
		reference := ""
		if row.Reference != nil {
			reference = *row.Reference
		}
		_ = writer.Write([]string{
			row.Deal, money.Major(row.BaseMinor, row.Currency), money.DisplayBps(row.RateBps), money.Major(row.AmountMinor, row.Currency),
			row.Currency, row.Status, reference, row.CreatedAt.Format("2006-01-02"), paid,
		})
	}
	writer.Flush()

	name := fmt.Sprintf("commission-statement-%s.csv", date.Now(r).Format("2006-01-02"))

	return web.Text(out.String()).
		WithHeader("Content-Type", "text/csv; charset=utf-8").
		WithHeader("Content-Disposition", `attachment; filename="`+name+`"`)
}

type Registration struct {
	CompanyName     string           `json:"company_name"`
	ContactName     string           `json:"contact_name"`
	ContactEmail    *string          `json:"contact_email" transform:"lowercase"`
	ContactPhone    *string          `json:"contact_phone"`
	EstimatedValue  *numeric.Decimal `json:"estimated_value"`
	ExpectedCloseOn *date.Date       `json:"expected_close_on"`
	Notes           *string          `json:"notes"`
}

func (f *Registration) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.CompanyName, rule.Required, rule.Max(256)),
		rule.Field(&f.ContactName, rule.Required, rule.Max(256)),
		rule.Field(&f.ContactEmail, rule.Email, rule.Max(256)),
		rule.Field(&f.ContactPhone, rule.Max(16), rule.Regex(`\A\+?[0-9 ]{6,16}\z`)),
		rule.Field(&f.EstimatedValue, rule.Min(0)),
		rule.Field(&f.Notes, rule.Max(5000)),
	)
}

func Register(r *web.Request) *web.Response {
	visitor := current(r)

	form, err := r.Validate[Registration]()
	if err != nil {
		return web.Fail(err)
	}

	value := int64(0)
	if form.EstimatedValue != nil {
		amount, ok := money.FromDecimal(*form.EstimatedValue, visitor.Workspace.Currency)
		if !ok {
			return web.Fail(lookups.Invalid("estimated_value", "Enter a valid amount."))
		}
		value = amount.Minor
	}

	registration, err := tenancy.RunValue(r, visitor.Workspace.ID, func(ctx context.Context) (models.DealRegistration, error) {
		duplicate, err := model.Query[models.DealRegistration]().
			WhereEq("workspace_id", visitor.Workspace.ID).
			WhereEq("status", models.RegistrationPending).
			WhereRaw("lower(company_name) = lower(?)", strings.TrimSpace(form.CompanyName)).
			Exists(ctx)
		if err != nil {
			return models.DealRegistration{}, err
		}
		if duplicate {
			return models.DealRegistration{}, lookups.Invalid("company_name", "This company already has a registration waiting for review.")
		}

		registration := models.DealRegistration{
			WorkspaceID: visitor.Workspace.ID, PartnerID: visitor.Partner.ID, PortalUserID: visitor.User.ID,
			CompanyName: strings.TrimSpace(form.CompanyName), ContactName: strings.TrimSpace(form.ContactName),
			ContactEmail: form.ContactEmail, ContactPhone: form.ContactPhone, EstimatedValueMinor: value,
			Currency: visitor.Workspace.Currency, ExpectedCloseOn: form.ExpectedCloseOn, Notes: form.Notes,
		}
		if err := model.Create(ctx, &registration); err != nil {
			return registration, err
		}

		company := registration.CompanyName
		return registration, events.Record(ctx, visitor.Workspace.ID, models.EntityPartner, visitor.Partner.ID, "registration_submitted",
			events.Change{Field: "company", After: &company})
	})
	if err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, announce(r, visitor, registration))
	inertia.Flash(r, "toast", "Registration sent. You'll hear back by email.")

	return web.Back()
}

func announce(ctx context.Context, visitor Visitor, registration models.DealRegistration) error {
	url := urls.To(ctx, tenancy.Link(visitor.Workspace.ID, "/partners/"+visitor.Partner.ID.String()))
	value := ""
	if registration.EstimatedValueMinor > 0 {
		value = money.Display(registration.EstimatedValueMinor, registration.Currency)
	}

	if visitor.Partner.OwnerID != nil {
		owner, err := model.Find[models.User](ctx, *visitor.Partner.OwnerID)
		if err == nil {
			err = mail.To(mail.Address{Name: owner.Name, Email: owner.Email}).Queue(ctx, mails.RegistrationReceivedEmail{
				From: mails.From(ctx, visitor.Workspace.Name), Name: strings.Fields(owner.Name + " ")[0], Partner: visitor.Partner.Name, Company: registration.CompanyName,
				Value: value, Workspace: visitor.Workspace.Name, URL: url,
			})
		}
		if err != nil {
			return err
		}
	}

	message := telegram.Titled("🤝", "New deal registration").Headline(registration.CompanyName).Field("Partner", visitor.Partner.Name)
	if value != "" {
		message = message.Figure("Estimated", value)
	}

	return notifications.Alert(ctx, visitor.Workspace, models.AlertPartners, message.Button("Review", url))
}

type Invitation struct {
	Email string `json:"email" transform:"lowercase"`
	Name  string `json:"name"`
}

func (f *Invitation) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(256)),
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
	)
}

func Invite(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	partnerID, err := lookups.RouteID(r, "partner")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Invitation]()
	if err != nil {
		return web.Fail(err)
	}

	partner, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Partner, error) {
		partner, err := model.Query[models.Partner]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", partnerID).Scope(models.LivePartners).First(ctx)
		if err != nil {
			return partner, err
		}

		taken, err := model.Query[models.PortalUser]().
			WhereEq("workspace_id", tenant.WorkspaceID).WhereRaw("lower(email) = ?", form.Email).Scope(models.LivePortalUsers).Exists(ctx)
		if err != nil {
			return partner, err
		}
		if taken {
			return partner, lookups.Invalid("email", "This address already has portal access.")
		}

		user := models.PortalUser{WorkspaceID: tenant.WorkspaceID, PartnerID: partner.ID, Email: form.Email, Name: strings.TrimSpace(form.Name), InviterID: tenant.UserID}

		return partner, model.Create(ctx, &user)
	})
	if err != nil {
		return web.Fail(err)
	}

	inviter := models.CurrentUser(r)
	err = mail.To(mail.Address{Name: form.Name, Email: form.Email}).Queue(r, mails.PortalInvitationEmail{
		From: mails.From(r, tenant.Name), Name: strings.Fields(form.Name + " ")[0], Partner: partner.Name, Workspace: tenant.Name, Inviter: inviter.Name,
		URL: urls.To(r, "/p/"+tenant.Slug+"/login"),
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" can now use the partner portal.")

	return web.Back()
}

func Revoke(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "portal_user")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		user, err := model.Query[models.PortalUser]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LivePortalUsers).First(ctx)
		if err != nil {
			return err
		}

		return model.Update(ctx, &user, db.Values{"deleted_at": date.Now(ctx)})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Portal access removed.")

	return web.Back()
}

type Decision struct {
	Decision string     `json:"decision"`
	Note     *string    `json:"note"`
	StageID  *uuid.UUID `json:"stage_id"`
}

func (f *Decision) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Decision, rule.Required, rule.In("approve", "reject")),
		rule.Field(&f.Note, rule.Max(1024)),
	)
}

func Decide(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "registration")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Decision]()
	if err != nil {
		return web.Fail(err)
	}

	registration, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.DealRegistration, error) {
		registration, err := model.Query[models.DealRegistration]().
			With("portal_user").
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).First(ctx)
		if err != nil {
			return registration, err
		}
		if registration.Status != models.RegistrationPending {
			return registration, lookups.Invalid("decision", "This registration was already decided.")
		}

		change := db.Values{"status": models.RegistrationRejected, "decider_id": tenant.UserID, "decided_at": date.Now(ctx), "decision_note": form.Note}
		if form.Decision == "approve" {
			dealID, err := approve(ctx, tenant, registration, form.StageID)
			if err != nil {
				return registration, err
			}
			change["status"], change["deal_id"] = models.RegistrationApproved, dealID
		}

		return registration, model.Update(ctx, &registration, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	note := ""
	if form.Note != nil {
		note = *form.Note
	}
	if registration.PortalUser != nil {
		notifications.Settle(r, mail.To(mail.Address{Name: registration.PortalUser.Name, Email: registration.PortalUser.Email}).Queue(r, mails.RegistrationDecisionEmail{
			From: mails.From(r, tenant.Name), Name: strings.Fields(registration.PortalUser.Name + " ")[0], Company: registration.CompanyName,
			Approved: registration.Status == models.RegistrationApproved, Note: note, Workspace: tenant.Name,
			URL: urls.To(r, "/p/"+tenant.Slug),
		}))
	}

	if registration.Status == models.RegistrationApproved {
		inertia.Flash(r, "toast", "Approved. "+registration.CompanyName+" is now a deal.")
	} else {
		inertia.Flash(r, "toast", "Registration declined.")
	}

	return web.Back()
}

func approve(ctx context.Context, tenant tenancy.Tenant, registration models.DealRegistration, stageID *uuid.UUID) (uuid.UUID, error) {
	partner, err := model.Query[models.Partner]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", registration.PartnerID).First(ctx)
	if err != nil {
		return uuid.UUID{}, err
	}

	query := model.Query[models.PipelineStage]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.ActiveStages)
	if stageID != nil {
		query = query.WhereEq("id", *stageID)
	} else {
		query = query.OrderBy("position").OrderBy("id")
	}
	stage, err := query.First(ctx)
	if err != nil {
		return uuid.UUID{}, lookups.Invalid("stage_id", "Pick a stage for the new deal.")
	}

	company, err := model.Query[models.Company]().
		WhereEq("workspace_id", tenant.WorkspaceID).WhereRaw("lower(name) = lower(?)", registration.CompanyName).Scope(models.LiveCompanies).First(ctx)
	if db.IsNotFound(err) {
		company = models.Company{WorkspaceID: tenant.WorkspaceID, Name: registration.CompanyName, OwnerID: partner.OwnerID}
		err = model.Create(ctx, &company)
	}
	if err != nil {
		return uuid.UUID{}, err
	}

	first, last, _ := strings.Cut(registration.ContactName, " ")
	contact := models.Contact{
		WorkspaceID: tenant.WorkspaceID, CompanyID: &company.ID, FirstName: first,
		Email: registration.ContactEmail, Phone: registration.ContactPhone,
	}
	if last != "" {
		contact.LastName = &last
	}
	if err := model.Create(ctx, &contact); err != nil {
		return uuid.UUID{}, err
	}

	owner := tenant.UserID
	if partner.OwnerID != nil {
		owner = *partner.OwnerID
	}
	deal := models.Deal{
		WorkspaceID: tenant.WorkspaceID, PipelineID: stage.PipelineID, PipelineStageID: stage.ID,
		Title: registration.CompanyName, CompanyID: &company.ID, ContactID: &contact.ID, PartnerID: &partner.ID,
		OwnerID: owner, ValueMinor: registration.EstimatedValueMinor, Currency: registration.Currency,
		ExpectedCloseOn: registration.ExpectedCloseOn, StageEnteredAt: date.Now(ctx), Description: registration.Notes,
	}
	if err := model.Create(ctx, &deal); err != nil {
		return uuid.UUID{}, err
	}

	return deal.ID, actions.RecordOpening(ctx, deal, tenant.UserID)
}

func ForPartner(ctx context.Context, tenant tenancy.Tenant, partnerID uuid.UUID) ([]models.PortalUser, []models.DealRegistration, error) {
	users, err := model.Query[models.PortalUser]().
		WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("partner_id", partnerID).Scope(models.LivePortalUsers).OrderBy("created_at").Get(ctx)
	if err != nil {
		return nil, nil, err
	}

	registrations, err := model.Query[models.DealRegistration]().
		With("portal_user").
		WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("partner_id", partnerID).
		OrderByRaw("status = 'pending' DESC").OrderByDesc("created_at").Limit(50).Get(ctx)

	return users, registrations, err
}

func codeKey(workspaceID uuid.UUID, email string) string {
	return "portal-code:" + workspaceID.String() + ":" + email
}

func sixDigits() string {
	number, _ := rand.Int(rand.Reader, big.NewInt(1_000_000))

	return fmt.Sprintf("%06d", number.Int64())
}
