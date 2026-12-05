package feature_test

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/mails"
	"app/models"
	"app/pdf"
	"app/tests"
)

func draftQuote(t *testing.T, client *laraveltest.Client, owner models.User, workspace models.Workspace, deal models.Deal) models.Quote {
	t.Helper()

	client.ActingAs(&owner).Post(tests.Path(workspace, "/deals/"+deal.ID.String()+"/quotes"), nil).
		AssertRedirectContains(tests.Path(workspace, "/quotes/"))

	return latestQuote(t, client, workspace)
}

func latestQuote(t *testing.T, client *laraveltest.Client, workspace models.Workspace) models.Quote {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Quote, error) {
		return model.Query[models.Quote]().With("lines").WhereEq("workspace_id", workspace.ID).OrderByDesc("number").First(ctx)
	})
}

func TestAQuoteIsDraftedFromTheDealsProductsAndTotalled(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 0, nil)
	product := tests.Product(t, client, workspace, "PAY", 10_000)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())
	client.ActingAs(&owner).From(page).Post(page+"/products", url.Values{
		"product_id": {product.ID.String()}, "quantity": {"3"}, "discount_percent": {"10"},
	}).AssertRedirectBack()

	quote := draftQuote(t, client, owner, workspace, deal)
	if quote.Number != 1 || len(quote.Lines) != 1 || quote.Lines[0].TotalMinor != 27_000 || quote.SubtotalMinor != 27_000 {
		t.Fatalf("quote = #%d %d lines subtotal %d", quote.Number, len(quote.Lines), quote.SubtotalMinor)
	}

	editor := tests.Path(workspace, "/quotes/"+quote.ID.String())
	client.ActingAs(&owner).From(editor).Put(editor, url.Values{
		"title": {"Payroll for Acme"}, "valid_until": {"2027-01-31"}, "tax_percent": {"16"}, "discount": {"2000"},
	}).AssertRedirectBack()
	client.ActingAs(&owner).From(editor).Post(editor+"/lines", url.Values{
		"name": {"Setup"}, "quantity": {"1"}, "unit_price": {"5000"},
	}).AssertRedirectBack()

	quote = latestQuote(t, client, workspace)
	if quote.SubtotalMinor != 32_000 || quote.DiscountMinor != 2_000 || quote.TaxMinor != 4_800 || quote.TotalMinor != 34_800 {
		t.Errorf("totals = %d - %d + %d = %d", quote.SubtotalMinor, quote.DiscountMinor, quote.TaxMinor, quote.TotalMinor)
	}

	second := draftQuote(t, client, owner, workspace, deal)
	if second.Number != 2 {
		t.Errorf("second quote number = %d, want 2", second.Number)
	}
}

func TestASentQuoteIsAnsweredOnItsPublicPage(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 15_000, nil)
	quote := draftQuote(t, client, owner, workspace, deal)
	editor := tests.Path(workspace, "/quotes/"+quote.ID.String())

	client.ActingAs(&owner).From(editor).Post(editor+"/sending", url.Values{"email": {"buyer@client.co.ke"}}).AssertRedirectBack()

	var link string
	emails.AssertQueued(func(m mails.QuoteEmail, email mail.QueuedEmail) bool {
		link = m.URL
		return email.HasTo("buyer@client.co.ke") && m.Total == "Ksh 15,000"
	})
	path := strings.TrimPrefix(link, "https://crm.example.com")
	if !strings.HasPrefix(path, "/q/") {
		t.Fatalf("link = %q", link)
	}

	client.ActingAs(&owner).From(editor).Put(editor, url.Values{"title": {"Changed"}, "valid_until": {"2027-01-31"}}).AssertInvalid("quote")

	visitor := client.NewBrowser()
	visitor.Get(path).AssertOK().AssertInertia("quotes/Public").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("document.reference", "Q-0001").Equals("document.workspace", "Acme").Count("document.quote.lines", 1)
	})
	visitor.Get("/q/not-a-real-token").AssertNotFound()

	visitor.From(path).Post(path, url.Values{"decision": {"accept"}}).AssertInvalid("name", "email")
	visitor.From(path).Post(path, url.Values{"decision": {"accept"}, "name": {"Jane Buyer"}, "email": {"jane@client.co.ke"}}).AssertInvalid("agree")
	visitor.From(path).Post(path, url.Values{"decision": {"accept"}, "name": {"Jane Buyer"}, "email": {"jane@client.co.ke"}, "agree": {"1"}}).AssertRedirectBack()
	visitor.From(path).Post(path, url.Values{"decision": {"decline"}}).AssertInvalid("decision")

	accepted := latestQuote(t, client, workspace)
	if accepted.Status != models.QuoteAccepted || accepted.AcceptedName == nil || *accepted.AcceptedName != "Jane Buyer" || accepted.ViewedAt == nil {
		t.Errorf("quote = %s by %v viewed %v", accepted.Status, accepted.AcceptedName, accepted.ViewedAt)
	}
	emails.AssertQueued(func(m mails.QuoteAcceptedEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner.Email) && m.Signer == "Jane Buyer"
	})

	history := tests.Events(t, client, workspace, quote.ID)
	if history[len(history)-1].Type != "quote.accepted" {
		t.Errorf("last event = %s, want quote.accepted", history[len(history)-1].Type)
	}
}

func TestAnExpiredQuoteCannotBeAccepted(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 15_000, nil)
	quote := draftQuote(t, client, owner, workspace, deal)
	editor := tests.Path(workspace, "/quotes/"+quote.ID.String())
	client.ActingAs(&owner).From(editor).Post(editor+"/sending", nil).AssertRedirectBack()

	sent := latestQuote(t, client, workspace)
	path := "/q/" + sent.PublicToken.Value
	client.Travel(31 * 24 * time.Hour)

	client.NewBrowser().From(path).Post(path, url.Values{"decision": {"accept"}, "name": {"Late"}, "email": {"late@client.co.ke"}, "agree": {"1"}}).
		AssertInvalid("decision")

	client.ActingAs(&owner).Post(editor+"/revision", nil).AssertRedirectContains(tests.Path(workspace, "/quotes/"))
	revised := latestQuote(t, client, workspace)
	if revised.Number != 2 || revised.Status != models.QuoteDraft || len(revised.Lines) != 1 {
		t.Errorf("revision = #%d %s with %d lines", revised.Number, revised.Status, len(revised.Lines))
	}
}

func TestOnlyOneBuyerAnswerWinsAndOnlyItNotifies(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 15_000, nil)
	quote := draftQuote(t, client, owner, workspace, deal)
	editor := tests.Path(workspace, "/quotes/"+quote.ID.String())
	client.ActingAs(&owner).From(editor).Post(editor+"/sending", nil).AssertRedirectBack()
	path := "/q/" + latestQuote(t, client, workspace).PublicToken.Value

	buyer, colleague := client.NewBrowser(), client.NewBrowser()
	buyer.From(path).Post(path, url.Values{"decision": {"decline"}, "reason": {"Too dear"}}).AssertRedirectBack()
	colleague.From(path).Post(path, url.Values{"decision": {"accept"}, "name": {"Jane"}, "email": {"jane@client.co.ke"}, "agree": {"1"}}).
		AssertInvalid("decision")
	buyer.From(path).Post(path, url.Values{"decision": {"decline"}}).AssertInvalid("decision")

	answered := latestQuote(t, client, workspace)
	if answered.Status != models.QuoteDeclined || answered.AcceptedAt != nil || answered.AcceptedName != nil {
		t.Errorf("the decline should stand alone: %s accepted %v by %v", answered.Status, answered.AcceptedAt, answered.AcceptedName)
	}
	if told := notificationsOf(t, client, workspace, owner, "quote_answered"); len(told) != 1 {
		t.Errorf("the owner should hear one answer, got %d", len(told))
	}

	client.ActingAs(&owner).From(editor).Post(editor+"/sending", nil).AssertInvalid("quote")
	client.ActingAs(&owner).From(editor).Put(editor, url.Values{"title": {"Changed"}, "valid_until": {"2027-01-31"}}).AssertInvalid("quote")
	client.ActingAs(&owner).From(editor).Post(editor+"/lines", url.Values{"name": {"Extra"}, "quantity": {"1"}, "unit_price": {"1"}}).AssertInvalid("quote")
	if after := latestQuote(t, client, workspace); after.TotalMinor != answered.TotalMinor || len(after.Lines) != len(answered.Lines) {
		t.Errorf("an answered quote changed: total %d lines %d", after.TotalMinor, len(after.Lines))
	}
}

func TestAMemberReachesOnlyTheQuotesOfDealsTheyCanSee(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	theirs := tests.Deal(t, client, workspace, owner, "Theirs", 15_000, nil)
	mine := tests.Deal(t, client, workspace, member, "Mine", 9_000, nil)
	hidden := draftQuote(t, client, owner, workspace, theirs)
	editor := tests.Path(workspace, "/quotes/"+hidden.ID.String())
	client.ActingAs(&owner).From(editor).Post(editor+"/sending", nil).AssertRedirectBack()
	visible := draftQuote(t, client, member, workspace, mine)
	setVisibility(t, client, workspace, models.VisibleToOwner)

	client.ActingAs(&member).Get(editor).AssertNotFound()
	client.ActingAs(&member).Get(editor + "/print").AssertNotFound()
	client.ActingAs(&member).Get(editor + "/pdf").AssertNotFound()
	client.ActingAs(&member).From(editor).Put(editor, url.Values{"title": {"Mine now"}, "valid_until": {"2027-01-31"}}).AssertNotFound()
	client.ActingAs(&member).From(editor).Post(editor+"/lines", url.Values{"name": {"Extra"}, "quantity": {"1"}, "unit_price": {"1"}}).AssertNotFound()
	client.ActingAs(&member).From(editor).Post(editor+"/revision", nil).AssertNotFound()
	client.ActingAs(&member).From(editor).Delete(editor).AssertNotFound()
	client.ActingAs(&member).Get(tests.Path(workspace, "/quotes/"+visible.ID.String()+"/pdf")).AssertOK()

	api := client.WithToken(apiToken(t, client, workspace, member, models.AbilityWrite))
	api.GetJSON("/api/v1/quotes").AssertOK().AssertJSONCount("data", 1).AssertJSONPath("data.0.id", visible.ID.String())
	api.GetJSON("/api/v1/quotes/" + hidden.ID.String()).AssertNotFound()
	api.PatchJSON("/api/v1/quotes/"+hidden.ID.String(), map[string]any{"title": "Mine now"}).AssertNotFound()
	api.PostJSON("/api/v1/quotes/"+hidden.ID.String()+"/lines", map[string]any{"name": "Extra", "quantity": 1, "unit_price": "1"}).AssertNotFound()
	if quote := quoteByID(t, client, workspace, hidden.ID); quote.Title != hidden.Title || quote.DeletedAt != nil || len(quote.Lines) != len(hidden.Lines) {
		t.Errorf("a member changed a quote they cannot see: %+v", quote)
	}

	path := "/q/" + quoteByID(t, client, workspace, hidden.ID).PublicToken.Value
	visitor := client.NewBrowser()
	visitor.Get(path).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("document.reference", hidden.Reference()).Count("document.quote.lines", len(hidden.Lines))
	})
	assertWellFormedPDF(t, visitor.Get(path+"/pdf").AssertOK().Body)
	visitor.From(path).Post(path, url.Values{"decision": {"accept"}, "name": {"Jane"}, "email": {"jane@client.co.ke"}, "agree": {"1"}}).AssertRedirectBack()
	if accepted := quoteByID(t, client, workspace, hidden.ID); accepted.Status != models.QuoteAccepted {
		t.Errorf("the buyer's link should still answer the quote, status = %s", accepted.Status)
	}

	latest := draftQuote(t, client, owner, workspace, theirs)
	memberDraft := draftQuote(t, client, member, workspace, mine)
	if memberDraft.Number != latest.Number+1 {
		t.Errorf("member quote number = %d, want %d", memberDraft.Number, latest.Number+1)
	}
}

func quoteByID(t *testing.T, client *laraveltest.Client, workspace models.Workspace, id uuid.UUID) models.Quote {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Quote, error) {
		return model.Query[models.Quote]().With("lines").WhereEq("workspace_id", workspace.ID).WhereEq("id", id).First(ctx)
	})
}

func TestTheForecastCountsWinsCategoriesAndQuotas(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	month := date.Today(client.Context())
	monthText := month.Format("2006-01")
	close := func(deal models.Deal) {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
			return deal, model.Update(ctx, &deal, db.Values{"expected_close_on": month})
		})
	}

	committed := tests.Deal(t, client, workspace, owner, "Committed", 10_000, nil)
	close(committed)
	pipeline := tests.Deal(t, client, workspace, owner, "Early", 4_000, nil)
	close(pipeline)
	won := tests.Deal(t, client, workspace, owner, "Won", 7_000, nil)
	page := tests.Path(workspace, "/deals/"+won.ID.String())
	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()

	client.ActingAs(&owner).From(tests.Path(workspace, "/forecast")).
		Put(tests.Path(workspace, "/deals/"+committed.ID.String()+"/forecast"), url.Values{"category": {"commit"}}).AssertRedirectBack()
	client.ActingAs(&member).Put(tests.Path(workspace, "/quotas"), url.Values{"user_id": {owner.ID.String()}, "month": {monthText}, "amount": {"50000"}}).
		AssertForbidden()
	client.ActingAs(&owner).From(tests.Path(workspace, "/forecast")).
		Put(tests.Path(workspace, "/quotas"), url.Values{"user_id": {owner.ID.String()}, "month": {monthText}, "amount": {"50000"}}).AssertRedirectBack()

	client.ActingAs(&owner).Get(tests.Path(workspace, "/forecast?month="+monthText)).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("rows", func(rows []map[string]any) bool {
			for _, row := range rows {
				if row["user_id"] == owner.ID.String() {
					return row["quota_minor"] == float64(50_000) && row["won_minor"] == float64(7_000) &&
						row["commit_minor"] == float64(10_000) && row["pipeline_minor"] == float64(4_000)
				}
			}
			return false
		})
	})
}

func assertWellFormedPDF(t *testing.T, body string) {
	t.Helper()

	if !strings.HasPrefix(body, "%PDF-1.4") || !strings.HasSuffix(body, "%%EOF\n") {
		t.Fatalf("not a PDF: %.40q", body)
	}
	at := strings.LastIndex(body, "startxref\n")
	var xref int
	if _, err := fmt.Sscanf(body[at+len("startxref\n"):], "%d", &xref); err != nil || !strings.HasPrefix(body[xref:], "xref\n") {
		t.Fatalf("startxref does not point at the cross-reference table")
	}
	lines := strings.Split(body[xref:], "\n")
	var count int
	fmt.Sscanf(lines[1], "0 %d", &count)
	for number := 1; number < count; number++ {
		var offset int
		fmt.Sscanf(lines[2+number], "%d", &offset)
		if want := fmt.Sprintf("%d 0 obj", number); !strings.HasPrefix(body[offset:], want) {
			t.Fatalf("object %d is not at offset %d", number, offset)
		}
	}
	for _, part := range []string{"/Subtype /Type0", "/Encoding /Identity-H", "/FontFile2", "/ToUnicode"} {
		if !strings.Contains(body, part) {
			t.Errorf("the PDF does not embed its fonts: no %s", part)
		}
	}
}

func TestAQuoteDownloadsAsAPDFAndTravelsWithItsEmail(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	company := tests.Company(t, client, workspace, "Café Kilimo")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 0, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return deal, model.Update(ctx, &deal, db.Values{"company_id": company.ID})
	})
	quote := draftQuote(t, client, owner, workspace, deal)
	editor := "/quotes/" + quote.ID.String()
	client.ActingAs(&owner).From(editor).Put(editor, url.Values{
		"title": {"Payroll for Café Kilimo, Пейролл «Привет»"}, "valid_until": {"2027-01-31"}, "tax_percent": {"16"}, "terms": {"Paid within 30 days (net). 中文 falls back."},
	}).AssertRedirectBack()
	client.ActingAs(&owner).From(editor).Post(editor+"/lines", url.Values{
		"name": {"Setup – onsite"}, "description": {"Two days of configuration and training"}, "quantity": {"2"}, "unit_price": {"25000"},
	}).AssertRedirectBack()

	download := client.ActingAs(&owner).Get(editor + "/pdf").AssertOK().AssertDownload("Q-0001.pdf")
	assertWellFormedPDF(t, download.Body)
	text := pdf.Text([]byte(download.Body))
	for _, want := range []string{"Quote Q-0001", "Ksh 58,000", "Setup – onsite", "Café Kilimo", "Пейролл «Привет»", "Paid within 30 days (net).", "Tax 16%"} {
		if !strings.Contains(text, want) {
			t.Errorf("the PDF is missing %q in:\n%s", want, text)
		}
	}
	if !strings.Contains(text, "?? falls back") {
		t.Errorf("text outside the fonts should print as question marks:\n%s", text)
	}
	client.ActingAs(&owner).Get(editor + "/print").AssertOK()

	client.ActingAs(&owner).From(editor).Post(editor+"/sending", url.Values{"email": {"buyer@client.co.ke"}}).AssertRedirectBack()
	var link string
	emails.AssertQueued(func(m mails.QuoteEmail, email mail.QueuedEmail) bool {
		link = m.URL
		return strings.HasPrefix(string(m.PDF), "%PDF-1.4") && strings.Contains(pdf.Text(m.PDF), "Accept or decline online")
	})
	path := strings.TrimPrefix(link, "https://crm.example.com")
	public := client.NewBrowser().Get(path + "/pdf").AssertOK().AssertDownload("Q-0001.pdf")
	assertWellFormedPDF(t, public.Body)
	client.NewBrowser().Get("/q/not-a-token/pdf").AssertNotFound()

	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	stranger := tests.MemberOf(t, client, other, models.RoleOwner)
	client.ActingAs(&stranger).Get(editor + "/pdf").AssertNotFound()
}

func TestALongQuoteRunsOntoMorePages(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Fleet", 0, nil)
	quote := draftQuote(t, client, owner, workspace, deal)
	editor := "/quotes/" + quote.ID.String()
	for index := range 60 {
		client.ActingAs(&owner).From(editor).Post(editor+"/lines", url.Values{
			"name": {fmt.Sprintf("Vehicle tracker %d", index+1)}, "quantity": {"1"}, "unit_price": {"1000"},
		}).AssertRedirectBack()
	}

	body := client.ActingAs(&owner).Get(editor + "/pdf").AssertOK().Body
	assertWellFormedPDF(t, body)
	if !strings.Contains(body, "/Count 2") && !strings.Contains(body, "/Count 3") {
		t.Errorf("60 lines should take more than one page")
	}
	if text := pdf.Text([]byte(body)); !strings.Contains(text, "Vehicle tracker 60") || !strings.Contains(text, "Ksh 60,000") {
		t.Error("the last line or the total is missing")
	}
}

func TestBigDiscountsWaitForAManagersApproval(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/settings/workspace", map[string]any{"name": "Acme", "timezone": "Africa/Nairobi", "quote_approval_percent": "150"}).
		AssertInvalid("quote_approval_percent")
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/settings/workspace", map[string]any{"name": "Acme", "timezone": "Africa/Nairobi", "quote_approval_percent": "10"}).
		AssertRedirect("/settings/workspace")

	deal := tests.Deal(t, client, workspace, member, "Payroll", 10_000, nil)
	quote := draftQuote(t, client, member, workspace, deal)
	editor := tests.Path(workspace, "/quotes/"+quote.ID.String())
	discount := func(user models.User, amount string) {
		client.ActingAs(&user).From(editor).PutJSON(editor, map[string]any{"title": "Payroll", "valid_until": "2027-01-31", "discount": amount}).AssertRedirect(editor)
	}

	discount(member, "500")
	client.ActingAs(&member).Get(editor).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("approval.needed", false).Equals("approval.discount_bps", float64(500))
	})
	discount(member, "2000")
	client.ActingAs(&member).From(editor).PostJSON(editor+"/sending", map[string]any{}).AssertInvalid("quote")
	client.ActingAs(&member).From(editor).PostJSON(editor+"/approval", map[string]any{}).AssertForbidden()
	client.ActingAs(&owner).From(editor).PostJSON(editor+"/approval", map[string]any{}).AssertInvalid("quote")

	client.ActingAs(&member).From(editor).PostJSON(editor+"/approval-request", map[string]any{}).AssertRedirect(editor)
	if asked := notificationsOf(t, client, workspace, owner, "quote_approval"); len(asked) != 1 || !strings.Contains(asked[0].Title, "needs your approval") {
		t.Fatalf("the owner is asked to approve: %+v", asked)
	}
	client.ActingAs(&owner).From(editor).PostJSON(editor+"/approval", map[string]any{}).AssertRedirect(editor)
	if told := notificationsOf(t, client, workspace, member, "quote_approval"); len(told) != 1 || !strings.Contains(told[0].Title, "was approved") {
		t.Errorf("the requester hears back: %+v", told)
	}

	discount(member, "3000")
	client.ActingAs(&member).Get(editor).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("approval.needed", true).Equals("quote.approved_discount_bps", float64(2000))
	})
	discount(member, "2000")
	client.ActingAs(&member).From(editor).PostJSON(editor+"/sending", map[string]any{}).AssertRedirect(editor)

	other := draftQuote(t, client, member, workspace, deal)
	otherEditor := tests.Path(workspace, "/quotes/"+other.ID.String())
	client.ActingAs(&member).From(otherEditor).PutJSON(otherEditor, map[string]any{"title": "Payroll", "valid_until": "2027-01-31", "discount": "4000"}).AssertRedirect(otherEditor)
	client.ActingAs(&owner).From(otherEditor).PostJSON(otherEditor+"/sending", map[string]any{}).AssertRedirect(otherEditor)
	sent := latestQuote(t, client, workspace)
	if sent.Status != models.QuoteSent || sent.ApproverID == nil || *sent.ApproverID != owner.ID || sent.ApprovedDiscountBps == nil || *sent.ApprovedDiscountBps != 4000 {
		t.Errorf("a manager sending a big discount approves it: %+v", sent)
	}
}

func TestTheForecastPredictsFromHowDealsInEachStageHaveClosed(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stage := tests.Stages(t, client, workspace)[0]
	month := date.Today(client.Context())
	for index, outcome := range []string{"won", "won", "won", "won", "lost"} {
		closed := tests.Deal(t, client, workspace, owner, fmt.Sprintf("Closed %d", index), 1_000, nil)
		page := tests.Path(workspace, "/deals/"+closed.ID.String())
		client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {outcome}}).AssertRedirectBack()
	}
	healthy := tests.Deal(t, client, workspace, owner, "Healthy", 10_000, nil)
	sick := tests.Deal(t, client, workspace, owner, "Sick", 10_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		if err := model.Update(ctx, &healthy, db.Values{"expected_close_on": month}); err != nil {
			return healthy, err
		}
		return sick, model.Update(ctx, &sick, db.Values{"expected_close_on": month, "health_score": 30})
	})

	rate := (4 + 5*float64(stage.Probability)/100) / 10
	want := map[string]float64{"Healthy": math.Round(rate * 100), "Sick": math.Round(rate * 0.55 * 100)}
	client.ActingAs(&owner).Get(tests.Path(workspace, "/forecast?month="+month.Format("2006-01"))).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("deals", func(deals []map[string]any) bool {
			for _, deal := range deals {
				title := deal["title"].(string)
				if deal["predicted"] != want[title] || !strings.Contains(deal["predicted_why"].(string), "closed won 4 of 5") {
					t.Errorf("%s predicted %v (%v), want %v", title, deal["predicted"], deal["predicted_why"], want[title])
				}
			}
			return len(deals) == 2
		})
		props.Where("rows", func(rows []map[string]any) bool {
			return rows[0]["predicted_minor"] == float64(int64(want["Healthy"])*100+int64(want["Sick"])*100)
		})
	})
}
