package quotes

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"uuid"

	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/rate"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/events"
	"app/handlers/access"
	"app/handlers/lookups"
	"app/mails"
	"app/models"
	"app/money"
	"app/notifications"
	"app/pdf"
	"app/tenancy"
)

func Store(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	dealID, err := lookups.RouteID(r, "deal")
	if err != nil {
		return web.Fail(err)
	}

	quote, err := Draft(r, tenant, dealID)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", quote.Reference()+" drafted. Check the lines, then send it.")

	return web.Redirect(tenant.Path("/quotes/" + quote.ID.String()))
}

func Draft(ctx context.Context, tenant tenancy.Tenant, dealID uuid.UUID) (models.Quote, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Quote, error) {
		deal, err := model.Query[models.Deal]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", dealID).
			Scope(models.LiveDeals).
			First(ctx)
		if err != nil {
			return models.Quote{}, err
		}

		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return models.Quote{}, err
		}

		if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext(?))", "quotes:"+tenant.WorkspaceID.String()); err != nil {
			return models.Quote{}, err
		}
		number, err := db.SelectOne[int32](ctx,
			"SELECT coalesce(max(number), 0) + 1 FROM quotes WHERE workspace_id = ?", tenant.WorkspaceID)
		if err != nil {
			return models.Quote{}, err
		}

		quote := models.Quote{
			WorkspaceID: tenant.WorkspaceID,
			DealID:      deal.ID,
			Number:      number,
			Title:       deal.Title,
			Currency:    deal.Currency,
			TaxBps:      workspace.TaxBps,
			ValidUntil:  date.Of(date.Now(ctx).AddDate(0, 0, 30)),
			Terms:       workspace.QuoteTerms,
			CreatorID:   tenant.UserID,
		}
		if err := model.Create(ctx, &quote); err != nil {
			return quote, err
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
			return quote, err
		}

		for position, line := range lines {
			copied := models.QuoteLine{
				WorkspaceID:    tenant.WorkspaceID,
				QuoteID:        quote.ID,
				ProductID:      &line.ProductID,
				Name:           line.Product.Name,
				Description:    line.Product.Description,
				Quantity:       line.Quantity,
				UnitPriceMinor: line.UnitPriceMinor,
				Currency:       quote.Currency,
				DiscountBps:    line.DiscountBps,
				TotalMinor:     line.TotalMinor(),
				Position:       int32(position),
			}
			if err := model.Create(ctx, &copied); err != nil {
				return quote, err
			}
		}

		if len(lines) == 0 && deal.ValueMinor > 0 {
			single := models.QuoteLine{
				WorkspaceID:    tenant.WorkspaceID,
				QuoteID:        quote.ID,
				Name:           deal.Title,
				Quantity:       1,
				UnitPriceMinor: deal.ValueMinor,
				Currency:       quote.Currency,
				TotalMinor:     deal.ValueMinor,
			}
			if err := model.Create(ctx, &single); err != nil {
				return quote, err
			}
		}

		return recompute(ctx, quote)
	})
}

func Show(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	props, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (inertia.Props, error) {
		quote, err := find(ctx, tenant, id)
		if err != nil {
			return nil, err
		}
		if err := model.Load(ctx, &quote, "deal", "creator"); err != nil {
			return nil, err
		}
		if quote.Deal != nil && !tenant.Partners {
			quote.Deal.ForgetPartner()
		}
		if err := loadLines(ctx, &quote); err != nil {
			return nil, err
		}

		choices, err := lookups.Load(ctx, tenant)
		if err != nil {
			return nil, err
		}

		contact, err := dealContact(ctx, tenant, quote.Deal)
		if err != nil {
			return nil, err
		}
		approval, err := approvalFor(ctx, tenant, quote)
		if err != nil {
			return nil, err
		}

		return inertia.Props{
			"approval":  approval,
			"quote":     quote,
			"reference": quote.Reference(),
			"link":      publicLink(ctx, quote),
			"expired":   quote.Expired(date.Today(ctx)),
			"products":  choices.Products,
			"contact":   contact,
		}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("quotes/Show", props)
}

type QuoteDetails struct {
	Title      string           `json:"title"`
	ValidUntil date.Date        `json:"valid_until"`
	TaxPercent *numeric.Decimal `json:"tax_percent"`
	Discount   *numeric.Decimal `json:"discount"`
	Notes      *string          `json:"notes"`
	Terms      *string          `json:"terms"`
}

func (f *QuoteDetails) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Title, rule.Required, rule.Max(256)),
		rule.Field(&f.ValidUntil, rule.Required),
		rule.Field(&f.TaxPercent, rule.Min(0), rule.Max(100)),
		rule.Field(&f.Discount, rule.Min(0)),
		rule.Field(&f.Notes, rule.Max(10000)),
		rule.Field(&f.Terms, rule.Max(20000)),
	)
}

func Update(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[QuoteDetails]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := Edit(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Quote saved.")

	return web.Back()
}

func Edit(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form QuoteDetails) (models.Quote, error) {
	var saved models.Quote
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		quote, err := editable(ctx, tenant, id)
		if err != nil {
			return err
		}

		change := db.Values{"title": form.Title, "valid_until": form.ValidUntil, "notes": form.Notes, "terms": form.Terms}
		if form.TaxPercent != nil {
			bps, ok := money.BpsFromPercent(*form.TaxPercent)
			if !ok {
				return lookups.Invalid("tax_percent", "Enter a tax rate between 0 and 100.")
			}
			change["tax_bps"] = bps
		}
		if form.Discount != nil {
			discount, ok := money.FromDecimal(*form.Discount, quote.Currency)
			if !ok {
				return lookups.Invalid("discount", "Enter a valid amount.")
			}
			change["discount_minor"] = discount.Minor
		} else {
			change["discount_minor"] = int64(0)
		}
		if err := model.Update(ctx, &quote, change); err != nil {
			return err
		}

		saved, err = recompute(ctx, quote)

		return err
	})

	return saved, err
}

type LineForm struct {
	ProductID       *uuid.UUID       `json:"product_id"`
	Name            *string          `json:"name"`
	Description     *string          `json:"description"`
	Quantity        int32            `json:"quantity"`
	UnitPrice       *numeric.Decimal `json:"unit_price"`
	DiscountPercent *numeric.Decimal `json:"discount_percent"`
}

func (f *LineForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Max(256)),
		rule.Field(&f.Description, rule.Max(5000)),
		rule.Field(&f.Quantity, rule.Required, rule.Min(1), rule.Max(1000000)),
		rule.Field(&f.UnitPrice, rule.Min(0)),
		rule.Field(&f.DiscountPercent, rule.Min(0), rule.Max(100)),
	)
}

func StoreLine(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[LineForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := AddLine(r, tenant, id, form); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func AddLine(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID, form LineForm) (models.Quote, error) {
	var saved models.Quote
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		quote, err := editable(ctx, tenant, id)
		if err != nil {
			return err
		}

		line, err := lineFrom(ctx, tenant, quote, form, models.QuoteLine{WorkspaceID: tenant.WorkspaceID, QuoteID: quote.ID})
		if err != nil {
			return err
		}
		count, err := model.Query[models.QuoteLine]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("quote_id", quote.ID).Count(ctx)
		if err != nil {
			return err
		}
		line.Position = int32(count)
		if err := model.Create(ctx, &line); err != nil {
			return err
		}

		saved, err = recompute(ctx, quote)

		return err
	})

	return saved, err
}

func UpdateLine(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}
	lineID, err := lookups.RouteID(r, "line")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[LineForm]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := EditLine(r, tenant, id, lineID, form); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func EditLine(ctx context.Context, tenant tenancy.Tenant, id, lineID uuid.UUID, form LineForm) (models.Quote, error) {
	var saved models.Quote
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		quote, err := editable(ctx, tenant, id)
		if err != nil {
			return err
		}

		line, err := findLine(ctx, tenant, quote, lineID)
		if err != nil {
			return err
		}
		updated, err := lineFrom(ctx, tenant, quote, form, line)
		if err != nil {
			return err
		}
		err = model.Update(ctx, &line, db.Values{
			"product_id":       updated.ProductID,
			"name":             updated.Name,
			"description":      updated.Description,
			"quantity":         updated.Quantity,
			"unit_price_minor": updated.UnitPriceMinor,
			"discount_bps":     updated.DiscountBps,
			"total_minor":      updated.TotalMinor,
		})
		if err != nil {
			return err
		}

		saved, err = recompute(ctx, quote)

		return err
	})

	return saved, err
}

func DestroyLine(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}
	lineID, err := lookups.RouteID(r, "line")
	if err != nil {
		return web.Fail(err)
	}

	if _, err := RemoveLine(r, tenant, id, lineID); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

func RemoveLine(ctx context.Context, tenant tenancy.Tenant, id, lineID uuid.UUID) (models.Quote, error) {
	var saved models.Quote
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		quote, err := editable(ctx, tenant, id)
		if err != nil {
			return err
		}
		line, err := findLine(ctx, tenant, quote, lineID)
		if err != nil {
			return err
		}
		if err := model.Delete(ctx, &line); err != nil {
			return err
		}

		saved, err = recompute(ctx, quote)

		return err
	})

	return saved, err
}

type Sending struct {
	Email   *string `json:"email" transform:"lowercase"`
	Message *string `json:"message"`
}

func (f *Sending) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Email, rule.Max(256)),
		rule.Field(&f.Message, rule.Max(5000)),
	)
}

func Send(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Sending]()
	if err != nil {
		return web.Fail(err)
	}

	quote, link, err := Publish(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	if form.Email != nil {
		if err := Mail(r, tenant, quote, link, *models.CurrentUser(r), *form.Email, form.Message); err != nil {
			return web.Fail(err)
		}
		inertia.Flash(r, "toast", quote.Reference()+" sent to "+*form.Email+".")
	} else {
		inertia.Flash(r, "toast", quote.Reference()+" is ready to share.")
	}

	return web.Back()
}

func Mail(ctx context.Context, tenant tenancy.Tenant, quote models.Quote, link string, sender models.User, to string, message *string) error {
	workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
	if err != nil {
		return err
	}
	document, _, err := Document(ctx, tenant.WorkspaceID, quote.ID)
	if err != nil {
		return err
	}

	notifications.Settle(ctx, mail.To(mail.Addr(to)).Queue(ctx, mails.QuoteEmail{
		PDF:       document,
		Workspace: workspace.Name,
		Sender:    sender.Name,
		Reference: quote.Reference(),
		Title:     quote.Title,
		Total:     money.Display(quote.TotalMinor, quote.Currency),
		ValidOn:   quote.ValidUntil.Format("2 January 2006"),
		Message:   valueOr(message),
		URL:       link,
		ReplyName: sender.Name,
		ReplyTo:   sender.Email,
	}))

	return nil
}

func Publish(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, string, error) {
	quote, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Quote, error) {
		quote, err := lock(ctx, tenant, id)
		if err != nil {
			return quote, err
		}
		if quote.Status == models.QuoteAccepted || quote.Status == models.QuoteDeclined {
			return quote, lookups.Invalid("quote", "This quote already has an answer. Revise it to send a new one.")
		}

		lines, err := model.Query[models.QuoteLine]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("quote_id", quote.ID).Exists(ctx)
		if err != nil {
			return quote, err
		}
		if !lines {
			return quote, lookups.Invalid("quote", "Add at least one line before sending.")
		}

		change := db.Values{"status": models.QuoteSent}
		approval, err := approvalFor(ctx, tenant, quote)
		if err != nil {
			return quote, err
		}
		if approval.Needed {
			if !tenant.Role.CanManageWorkspace() {
				return quote, lookups.Invalid("quote", fmt.Sprintf("A %s discount needs a manager's approval before this quote goes out.", money.DisplayBps(approval.DiscountBps)))
			}
			change["approved_at"], change["approver_id"], change["approved_discount_bps"] = date.Now(ctx), tenant.UserID, approval.DiscountBps
			change["approval_requested_at"], change["approval_requester_id"] = nil, nil
		}
		if quote.SentAt == nil {
			change["sent_at"] = date.Now(ctx)
		}
		if quote.PublicToken == nil {
			token := newToken()
			change["public_token"] = token
			change["token_hash"] = access.HashToken(token)
		}

		return quote, model.Update(ctx, &quote, change)
	})
	if err != nil {
		return quote, "", err
	}

	link := publicLink(ctx, quote)
	if link == nil {
		return quote, "", nil
	}

	return quote, *link, nil
}

func Revise(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	revised, err := Redraft(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", revised.Reference()+" drafted from the earlier quote.")

	return web.Redirect(tenant.Path("/quotes/" + revised.ID.String()))
}

func Destroy(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	dealID, err := Remove(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Quote deleted.")

	return web.Redirect(tenant.Path("/deals/" + dealID.String()))
}

func Redraft(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Quote, error) {
		original, err := lock(ctx, tenant, id)
		if err != nil {
			return original, err
		}
		if err := loadLines(ctx, &original); err != nil {
			return original, err
		}

		if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext(?))", "quotes:"+tenant.WorkspaceID.String()); err != nil {
			return original, err
		}
		number, err := db.SelectOne[int32](ctx, "SELECT coalesce(max(number), 0) + 1 FROM quotes WHERE workspace_id = ?", tenant.WorkspaceID)
		if err != nil {
			return original, err
		}

		copy := models.Quote{
			WorkspaceID:   tenant.WorkspaceID,
			DealID:        original.DealID,
			Number:        number,
			Title:         original.Title,
			Currency:      original.Currency,
			DiscountMinor: original.DiscountMinor,
			TaxBps:        original.TaxBps,
			ValidUntil:    date.Of(date.Now(ctx).AddDate(0, 0, 30)),
			Notes:         original.Notes,
			Terms:         original.Terms,
			CreatorID:     tenant.UserID,
		}
		if err := model.Create(ctx, &copy); err != nil {
			return copy, err
		}
		for _, line := range original.Lines {
			line.ID = uuid.UUID{}
			line.QuoteID = copy.ID
			line.Currency = copy.Currency
			if err := model.Create(ctx, &line); err != nil {
				return copy, err
			}
		}

		return recompute(ctx, copy)
	})
}

func Remove(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (uuid.UUID, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (uuid.UUID, error) {
		quote, err := lock(ctx, tenant, id)
		if err != nil {
			return uuid.UUID{}, err
		}
		if quote.Status == models.QuoteAccepted {
			return quote.DealID, lookups.Invalid("quote", "An accepted quote is kept as a record.")
		}

		return quote.DealID, model.Update(ctx, &quote, db.Values{"deleted_at": date.Now(ctx)})
	})
}

func Load(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (models.Quote, error) {
		quote, err := find(ctx, tenant, id)
		if err != nil {
			return quote, err
		}

		return quote, loadLines(ctx, &quote)
	})
}

type document struct {
	Quote     models.Quote `json:"quote"`
	Reference string       `json:"reference"`
	Workspace string       `json:"workspace"`
	Expired   bool         `json:"expired"`
	Token     string       `json:"token"`
	Brand     models.Brand `json:"brand"`
}

func ShowPublic(r *web.Request) *web.Response {
	view, err := publicDocument(r, r.PathValue("token"))
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("quotes/Public", inertia.Props{"document": view})
}

func Print(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	view, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (document, error) {
		quote, err := find(ctx, tenant, id)
		if err != nil {
			return document{}, err
		}
		if err := loadLines(ctx, &quote); err != nil {
			return document{}, err
		}

		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return document{}, err
		}

		return document{Quote: quote, Reference: quote.Reference(), Workspace: tenant.Name, Expired: quote.Expired(date.Today(ctx)), Brand: workspace.Brand()}, nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("quotes/Public", inertia.Props{"document": view, "printing": true})
}

type Answer struct {
	Decision string  `json:"decision"`
	Name     *string `json:"name"`
	Email    *string `json:"email" transform:"lowercase"`
	Agree    bool    `json:"agree"`
	Reason   *string `json:"reason"`
}

func (f *Answer) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Decision, rule.Required, rule.In("accept", "decline")),
		rule.Field(&f.Name, rule.When(f.Decision == "accept", rule.Required), rule.Max(128)),
		rule.Field(&f.Email, rule.When(f.Decision == "accept", rule.Required), rule.Email, rule.Max(256)),
		rule.Field(&f.Agree, rule.When(f.Decision == "accept", rule.Accepted)).Label("Agreement"),
		rule.Field(&f.Reason, rule.Max(256)),
	)
}

func AnswerPublic(r *web.Request) *web.Response {
	form, err := r.Validate[Answer]()
	if err != nil {
		return web.Fail(err)
	}

	if _, err := rate.Attempt(r, "quote-answer:"+r.IP(), rate.PerMinute(10)); err != nil {
		return web.Fail(err)
	}

	found, err := byToken(r, r.PathValue("token"))
	if err != nil {
		return web.Fail(err)
	}

	quote, err := tenancy.RunValue(events.As(r, nil, events.SourcePublic), found.WorkspaceID, func(ctx context.Context) (models.Quote, error) {
		quote, err := model.Query[models.Quote]().
			WhereEq("workspace_id", found.WorkspaceID).
			WhereEq("id", found.ID).
			WhereEq("token_hash", *found.TokenHash).
			Scope(models.LiveQuotes).
			LockForUpdate().
			First(ctx)
		if err != nil {
			return quote, err
		}
		if quote.Status != models.QuoteSent {
			return quote, lookups.Invalid("decision", "This quote already has an answer.")
		}
		if quote.Expired(date.Today(ctx)) {
			return quote, lookups.Invalid("decision", "This quote has expired. Ask for a fresh one.")
		}

		change := db.Values{"status": models.QuoteDeclined, "declined_at": date.Now(ctx), "declined_reason": form.Reason}
		if form.Decision == "accept" {
			change = db.Values{
				"status":         models.QuoteAccepted,
				"accepted_at":    date.Now(ctx),
				"accepted_name":  strings.TrimSpace(*form.Name),
				"accepted_email": *form.Email,
				"accepted_ip":    r.IP(),
			}
		}

		return quote, model.Update(ctx, &quote, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	switch quote.Status {
	case models.QuoteAccepted:
		notifications.Settle(r, notifications.QuoteAccepted(r, quote.WorkspaceID, quote.ID))
	case models.QuoteDeclined:
		notifications.Settle(r, notifications.QuoteDeclined(r, quote.WorkspaceID, quote.ID))
	}

	return web.Back()
}

func byToken(ctx context.Context, token string) (models.Quote, error) {
	hash := access.HashToken(token)

	quote, err := tenancy.ByTokenHash(ctx, hash, func(ctx context.Context) (models.Quote, error) {
		return model.Query[models.Quote]().WhereEq("token_hash", hash).Scope(models.LiveQuotes).First(ctx)
	})
	if err == nil && quote.Status == models.QuoteDraft {
		return quote, &web.Error{Status: http.StatusNotFound}
	}

	return quote, err
}

func publicDocument(ctx context.Context, token string) (document, error) {
	found, err := byToken(ctx, token)
	if err != nil {
		return document{}, err
	}

	return tenancy.RunValue(events.As(ctx, nil, events.SourcePublic), found.WorkspaceID, func(ctx context.Context) (document, error) {
		quote, err := model.Query[models.Quote]().WhereEq("workspace_id", found.WorkspaceID).WhereEq("id", found.ID).First(ctx)
		if err != nil {
			return document{}, err
		}
		if err := loadLines(ctx, &quote); err != nil {
			return document{}, err
		}

		if quote.ViewedAt == nil {
			if err := model.Update(ctx, &quote, db.Values{"viewed_at": date.Now(ctx)}); err != nil {
				return document{}, err
			}
		}

		workspace, err := model.Find[models.Workspace](ctx, quote.WorkspaceID)
		if err != nil {
			return document{}, err
		}
		if !workspace.Available() {
			return document{}, &web.Error{Status: http.StatusNotFound}
		}

		return document{Quote: quote, Reference: quote.Reference(), Workspace: workspace.Name, Expired: quote.Expired(date.Today(ctx)), Token: token, Brand: workspace.Brand()}, nil
	})
}

func recompute(ctx context.Context, quote models.Quote) (models.Quote, error) {
	subtotal, err := db.SelectOne[int64](ctx,
		"SELECT coalesce(sum(total_minor), 0) FROM quote_lines WHERE workspace_id = ? AND quote_id = ?", quote.WorkspaceID, quote.ID)
	if err != nil {
		return quote, err
	}

	discount := min(quote.DiscountMinor, subtotal)
	taxable := subtotal - discount
	taxAmount := new(big.Int).Mul(big.NewInt(taxable), big.NewInt(int64(quote.TaxBps)))
	tax := models.QuoRounded(taxAmount, big.NewInt(10_000)).Int64()

	return quote, model.Update(ctx, &quote, db.Values{
		"subtotal_minor": subtotal,
		"discount_minor": discount,
		"tax_minor":      tax,
		"total_minor":    taxable + tax,
	})
}

func lineFrom(ctx context.Context, tenant tenancy.Tenant, quote models.Quote, form LineForm, line models.QuoteLine) (models.QuoteLine, error) {
	line.ProductID = form.ProductID
	line.Currency = quote.Currency
	line.Quantity = form.Quantity
	line.Description = form.Description
	line.DiscountBps = 0

	if form.ProductID != nil {
		product, err := model.Query[models.Product]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", *form.ProductID).
			First(ctx)
		if err != nil {
			return line, lookups.Invalid("product_id", "Pick a product in this workspace.")
		}
		if product.Currency != quote.Currency && form.UnitPrice == nil {
			return line, lookups.Invalid("unit_price", product.Name+" is priced in "+product.Currency+". Enter its price in "+quote.Currency+".")
		}
		line.Name = product.Name
		line.UnitPriceMinor = product.PriceMinor
		if line.Description == nil {
			line.Description = product.Description
		}
	}
	if form.Name != nil && strings.TrimSpace(*form.Name) != "" {
		line.Name = strings.TrimSpace(*form.Name)
	}
	if line.Name == "" {
		return line, lookups.Invalid("name", "Name the line or pick a product.")
	}
	if form.UnitPrice != nil {
		price, ok := money.FromDecimal(*form.UnitPrice, quote.Currency)
		if !ok {
			return line, lookups.Invalid("unit_price", "Enter a valid price.")
		}
		line.UnitPriceMinor = price.Minor
	}
	if form.DiscountPercent != nil {
		bps, ok := money.BpsFromPercent(*form.DiscountPercent)
		if !ok {
			return line, lookups.Invalid("discount_percent", "Enter a discount between 0 and 100.")
		}
		line.DiscountBps = bps
	}
	line.TotalMinor = models.LineTotal(line.Quantity, line.UnitPriceMinor, line.DiscountBps)

	return line, nil
}

func subject(r *web.Request, name string) (tenancy.Tenant, uuid.UUID, error) {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return tenant, uuid.UUID{}, err
	}

	id, err := lookups.RouteID(r, name)

	return tenant, id, err
}

func find(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, error) {
	return model.Query[models.Quote]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveQuotes).
		First(ctx)
}

// Every change to a quote takes this row lock first, so a send, an approval or an answer sees exactly the terms it checks.
func lock(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, error) {
	return model.Query[models.Quote]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveQuotes).
		LockForUpdate().
		First(ctx)
}

func editable(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, error) {
	quote, err := lock(ctx, tenant, id)
	if err != nil {
		return quote, err
	}
	if quote.Status != models.QuoteDraft {
		return quote, lookups.Invalid("quote", "Sent quotes are fixed. Revise it to make changes.")
	}

	return quote, nil
}

func findLine(ctx context.Context, tenant tenancy.Tenant, quote models.Quote, id uuid.UUID) (models.QuoteLine, error) {
	return model.Query[models.QuoteLine]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("quote_id", quote.ID).
		WhereEq("id", id).
		First(ctx)
}

func loadLines(ctx context.Context, quote *models.Quote) error {
	lines, err := model.Query[models.QuoteLine]().
		WhereEq("workspace_id", quote.WorkspaceID).
		WhereEq("quote_id", quote.ID).
		OrderBy("position").
		OrderBy("id").
		Get(ctx)
	quote.Lines = lines
	if quote.Lines == nil {
		quote.Lines = []models.QuoteLine{}
	}

	return err
}

func dealContact(ctx context.Context, tenant tenancy.Tenant, deal *models.Deal) (*models.Contact, error) {
	if deal == nil || deal.ContactID == nil {
		return nil, nil
	}

	contact, err := model.Query[models.Contact]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", *deal.ContactID).
		First(ctx)
	if db.IsNotFound(err) {
		return nil, nil
	}

	return &contact, err
}

func publicLink(ctx context.Context, quote models.Quote) *string {
	if quote.PublicToken == nil {
		return nil
	}
	link := config.From(ctx).App.URL + "/q/" + quote.PublicToken.Value

	return &link
}

func newToken() string {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)

	return base64.RawURLEncoding.EncodeToString(raw)
}

func valueOr(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

const (
	pageMargin = 48.0
	pageBottom = pdf.PageHeight - 56
)

func Document(ctx context.Context, workspaceID, quoteID uuid.UUID) ([]byte, string, error) {
	type loaded struct {
		quote     models.Quote
		workspace models.Workspace
		buyer     []string
	}

	found, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (loaded, error) {
		var found loaded
		var err error
		if found.workspace, err = model.Find[models.Workspace](ctx, workspaceID); err != nil {
			return found, err
		}
		found.quote, err = model.Query[models.Quote]().
			With("deal", "deal.organization", "deal.contact").
			WhereEq("workspace_id", workspaceID).
			WhereEq("id", quoteID).
			Scope(models.LiveQuotes).
			First(ctx)
		if err != nil {
			return found, err
		}
		if err := loadLines(ctx, &found.quote); err != nil {
			return found, err
		}
		if deal := found.quote.Deal; deal != nil {
			if deal.Organization != nil {
				found.buyer = append(found.buyer, deal.Organization.Name)
			}
			if deal.Contact != nil {
				found.buyer = append(found.buyer, deal.Contact.FullName())
				if deal.Contact.Email != nil {
					found.buyer = append(found.buyer, *deal.Contact.Email)
				}
			}
		}

		return found, nil
	})
	if err != nil {
		return nil, "", err
	}

	return renderQuote(ctx, found.quote, found.workspace, found.buyer), found.quote.Reference() + ".pdf", nil
}

func renderQuote(ctx context.Context, quote models.Quote, workspace models.Workspace, buyer []string) []byte {
	document := pdf.New()
	page := document.AddPage()
	right := pdf.PageWidth - pageMargin
	y := pageMargin + 10.0
	amount := func(minor int64) string { return money.Display(minor, quote.Currency) }
	room := func(needed float64) {
		if y+needed > pageBottom {
			page = document.AddPage()
			y = pageMargin + 10
		}
	}

	page.Text(pageMargin, y, pdf.Bold, 18, workspace.Name)
	page.TextRight(right, y, pdf.Bold, 18, "Quote "+quote.Reference())
	y += 22
	page.Text(pageMargin, y, pdf.Regular, 11, quote.Title)
	issued := quote.CreatedAt
	if quote.SentAt != nil {
		issued = *quote.SentAt
	}
	page.TextRight(right, y, pdf.Regular, 10, "Issued "+issued.Format("2 January 2006"))
	y += 15
	page.TextRight(right, y, pdf.Regular, 10, "Valid until "+quote.ValidUntil.Format("2 January 2006"))
	if len(buyer) > 0 {
		y += 12
		page.Text(pageMargin, y, pdf.Bold, 9, "PREPARED FOR")
		for _, line := range buyer {
			y += 13
			page.Text(pageMargin, y, pdf.Regular, 10, line)
		}
	}
	y += 28

	columns := []struct {
		label string
		right float64
	}{{"Qty", 340}, {"Unit price", 425}, {"Discount", 480}, {"Total", right}}
	page.Fill(pageMargin, y-12, right-pageMargin, 18, 0.94)
	page.Text(pageMargin+6, y, pdf.Bold, 9, "ITEM")
	for _, column := range columns {
		page.TextRight(column.right-6, y, pdf.Bold, 9, strings.ToUpper(column.label))
	}
	y += 20

	for _, line := range quote.Lines {
		description := []string{}
		if line.Description != nil && strings.TrimSpace(*line.Description) != "" {
			description = pdf.Wrap(*line.Description, pdf.Regular, 8.5, 260)
		}
		room(16 + float64(len(description))*11)
		for index, name := range pdf.Wrap(line.Name, pdf.Regular, 10, 260) {
			page.Text(pageMargin+6, y, pdf.Regular, 10, name)
			if index == 0 {
				discount := ""
				if line.DiscountBps > 0 {
					discount = money.DisplayBps(line.DiscountBps)
				}
				for column, value := range []string{fmt.Sprint(line.Quantity), amount(line.UnitPriceMinor), discount, amount(line.TotalMinor)} {
					page.TextRight(columns[column].right-6, y, pdf.Regular, 10, value)
				}
			}
			y += 13
		}
		for _, text := range description {
			page.Text(pageMargin+6, y, pdf.Regular, 8.5, text)
			y += 11
		}
		y += 4
		page.Line(pageMargin, y-8, right, y-8, 0.5, 0.85)
	}

	room(90)
	y += 8
	totals := [][2]string{{"Subtotal", amount(quote.SubtotalMinor)}}
	if quote.DiscountMinor > 0 {
		totals = append(totals, [2]string{"Discount", "-" + amount(quote.DiscountMinor)})
	}
	if quote.TaxBps > 0 {
		totals = append(totals, [2]string{"Tax " + money.DisplayBps(quote.TaxBps), amount(quote.TaxMinor)})
	}
	for _, total := range totals {
		page.Text(360, y, pdf.Regular, 10, total[0])
		page.TextRight(right-6, y, pdf.Regular, 10, total[1])
		y += 15
	}
	page.Line(360, y-9, right, y-9, 0.8, 0.2)
	y += 4
	page.Text(360, y, pdf.Bold, 12, "Total")
	page.TextRight(right-6, y, pdf.Bold, 12, amount(quote.TotalMinor))
	y += 30

	for _, section := range []struct {
		title string
		text  *string
	}{{"NOTES", quote.Notes}, {"TERMS", quote.Terms}} {
		if section.text == nil || strings.TrimSpace(*section.text) == "" {
			continue
		}
		room(30)
		page.Text(pageMargin, y, pdf.Bold, 9, section.title)
		y += 14
		for _, text := range pdf.Wrap(*section.text, pdf.Regular, 9.5, right-pageMargin) {
			room(13)
			page.Text(pageMargin, y, pdf.Regular, 9.5, text)
			y += 13
		}
		y += 12
	}

	if link := publicLink(ctx, quote); link != nil {
		room(20)
		page.Text(pageMargin, y, pdf.Regular, 9, "Accept or decline online: "+*link)
	}

	return document.Bytes()
}

func DownloadDocument(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	body, name, err := Document(r, tenant.WorkspaceID, id)
	if err != nil {
		return web.Fail(err)
	}

	return pdfResponse(body, name)
}

func DownloadPublicDocument(r *web.Request) *web.Response {
	view, err := publicDocument(r, r.PathValue("token"))
	if err != nil {
		return web.Fail(err)
	}

	body, name, err := Document(r, view.Quote.WorkspaceID, view.Quote.ID)
	if err != nil {
		return web.Fail(err)
	}

	return pdfResponse(body, name)
}

func pdfResponse(body []byte, name string) *web.Response {
	return web.StreamDownload(name, func(w io.Writer) error {
		_, err := w.Write(body)
		return err
	})
}

type Approval struct {
	DiscountBps  int32  `json:"discount_bps"`
	ThresholdBps *int32 `json:"threshold_bps"`
	Needed       bool   `json:"needed"`
}

func approvalFor(ctx context.Context, tenant tenancy.Tenant, quote models.Quote) (Approval, error) {
	var approval Approval
	workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
	if err != nil {
		return approval, err
	}
	approval.ThresholdBps = workspace.QuoteApprovalBps

	gross, err := db.SelectOne[int64](ctx, "SELECT coalesce(sum(unit_price_minor * quantity), 0) FROM quote_lines WHERE workspace_id = ? AND quote_id = ?",
		tenant.WorkspaceID, quote.ID)
	if err != nil {
		return approval, err
	}
	if net := quote.SubtotalMinor - quote.DiscountMinor; gross > 0 && net < gross {
		approval.DiscountBps = int32((gross - net) * 10_000 / gross)
	}
	approved := quote.ApprovedAt != nil && quote.ApprovedDiscountBps != nil && approval.DiscountBps <= *quote.ApprovedDiscountBps
	approval.Needed = approval.ThresholdBps != nil && approval.DiscountBps > *approval.ThresholdBps && !approved

	return approval, nil
}

func RequestApproval(r *web.Request) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}

	var reference string
	var discount int32
	err = tenant.Scope(r, func(ctx context.Context) error {
		quote, err := editableOrSent(ctx, tenant, id)
		if err != nil {
			return err
		}
		approval, err := approvalFor(ctx, tenant, quote)
		if err != nil {
			return err
		}
		if !approval.Needed {
			return lookups.Invalid("quote", "This quote does not need approval.")
		}
		reference, discount = quote.Reference(), approval.DiscountBps
		return model.Update(ctx, &quote, db.Values{"approval_requested_at": date.Now(ctx), "approval_requester_id": tenant.UserID})
	})
	if err != nil {
		return web.Fail(err)
	}

	requester := models.CurrentUser(r)
	notifications.Settle(r, notifications.QuoteApproval(r, tenant.WorkspaceID, id, nil,
		reference+" needs your approval", requester.Name+" asks to send it with a "+money.DisplayBps(discount)+" discount."))
	inertia.Flash(r, "toast", "Approval requested. Managers have been told.")

	return web.Back()
}

func Approve(r *web.Request) *web.Response {
	return answerApproval(r, true)
}

func DeclineApproval(r *web.Request) *web.Response {
	return answerApproval(r, false)
}

func answerApproval(r *web.Request, approve bool) *web.Response {
	tenant, id, err := subject(r, "quote")
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	var quote models.Quote
	err = tenant.Scope(r, func(ctx context.Context) error {
		if quote, err = editableOrSent(ctx, tenant, id); err != nil {
			return err
		}
		if quote.ApprovalRequestedAt == nil {
			return lookups.Invalid("quote", "Nobody has asked to approve this quote.")
		}
		change := db.Values{"approval_requested_at": nil}
		if approve {
			approval, err := approvalFor(ctx, tenant, quote)
			if err != nil {
				return err
			}
			change["approved_at"], change["approver_id"], change["approved_discount_bps"] = date.Now(ctx), tenant.UserID, approval.DiscountBps
		}
		requester := quote.ApprovalRequesterID
		if err := model.Update(ctx, &quote, change); err != nil {
			return err
		}
		quote.ApprovalRequesterID = requester
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	approver := models.CurrentUser(r)
	if quote.ApprovalRequesterID != nil && *quote.ApprovalRequesterID != tenant.UserID {
		title, body := quote.Reference()+" was approved", approver.Name+" approved the discount. You can send it now."
		if !approve {
			title, body = quote.Reference()+" was not approved", approver.Name+" declined the discount. Change it and ask again."
		}
		notifications.Settle(r, notifications.QuoteApproval(r, tenant.WorkspaceID, id, quote.ApprovalRequesterID, title, body))
	}
	if approve {
		inertia.Flash(r, "toast", quote.Reference()+" approved.")
	} else {
		inertia.Flash(r, "toast", quote.Reference()+" sent back.")
	}

	return web.Back()
}

func editableOrSent(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Quote, error) {
	quote, err := lock(ctx, tenant, id)
	if err == nil && quote.Status != models.QuoteDraft && quote.Status != models.QuoteSent {
		return quote, lookups.Invalid("quote", "This quote already has an answer.")
	}

	return quote, err
}
