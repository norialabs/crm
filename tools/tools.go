package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/assistant"
	"app/handlers/deals"
	"app/handlers/forecast"
	"app/handlers/forms"
	"app/handlers/lookups"
	"app/handlers/messages"
	"app/handlers/objects"
	"app/handlers/partners"
	"app/handlers/products"
	"app/handlers/quotes"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/prospecting"
	"app/reports"
	"app/tenancy"
)

type Effect string

const (
	Read     Effect = "read"
	Change   Effect = "change"
	External Effect = "external"
)

type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema map[string]any
	Effect      Effect
	Partners    bool
	WhatsApp    bool
}

func (t Tool) Writes() bool {
	return t.Effect != "" && t.Effect != Read
}

func Catalog(tenant tenancy.Tenant) []Tool {
	listed := make([]Tool, 0, len(all))
	for _, entry := range all {
		if entry.Partners && !tenant.Partners || entry.WhatsApp && !tenant.Features.Has(models.ModuleWhatsApp) {
			continue
		}
		listed = append(listed, entry)
	}

	return listed
}

func Find(tenant tenancy.Tenant, name string) (Tool, bool) {
	index := slices.IndexFunc(all, func(entry Tool) bool { return entry.Name == name })
	if index < 0 || all[index].Partners && !tenant.Partners || all[index].WhatsApp && !tenant.Features.Has(models.ModuleWhatsApp) {
		return Tool{}, false
	}

	return all[index], true
}

func Run(ctx context.Context, tenant tenancy.Tenant, name string, arguments json.RawMessage) (any, error) {
	if _, ok := Find(tenant, name); !ok {
		return nil, errors.New("there is no tool called " + name)
	}
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}

	return call(ctx, tenant, name, arguments)
}

func object(required []string, properties map[string]any) map[string]any {
	if required == nil {
		required = []string{}
	}

	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func text(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func choice(description string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": description, "enum": values}
}

var all = []Tool{
	{Name: "list_whatsapp_queue", Title: "List WhatsApp conversations", WhatsApp: true, Description: "Read up to 25 WhatsApp conversations by queue and qualification without marking messages read.",
		InputSchema: object(nil, map[string]any{"queue": choice("", "all", "mine", "unassigned", "human", "expiring"),
			"qualification": choice("", models.QualificationStatuses...)})},
	{Name: "read_whatsapp_conversation", Title: "Read a WhatsApp conversation", WhatsApp: true,
		Description: "Read the latest 20 messages on a WhatsApp thread without marking it read.",
		InputSchema: object([]string{"thread_id"}, map[string]any{"thread_id": text("Thread ID from list_whatsapp_queue")})},
	{Name: "search_crm", Title: "Search the CRM", Description: "Find deals, companies, contacts, partners, products, notes and messages by words, and by meaning when the workspace is indexed.",
		InputSchema: object([]string{"query"}, map[string]any{"query": text("Words to look for")})},
	{Name: "list_deals", Title: "List deals", Description: "List deals with filters: status, owner, stage, close dates, minimum value, unhealthy only.",
		InputSchema: object(nil, map[string]any{
			"status": choice("Defaults to open", "open", "won", "lost"), "owner": text("Part of the owner's name"),
			"stage": text("Part of the stage name"), "closing_before": text("YYYY-MM-DD"), "closed_after": text("YYYY-MM-DD"),
			"min_value": map[string]any{"type": "integer", "description": "Minimum value in major currency units"},
			"unhealthy": map[string]any{"type": "boolean"}, "limit": map[string]any{"type": "integer", "maximum": 100},
		})},
	{Name: "get_record", Title: "Read a record", Description: "Read a deal, company, contact or partner in full, with recent activity and messages.",
		InputSchema: object([]string{"entity", "id"}, map[string]any{"entity": choice("", "deal", "company", "contact", "partner", "object"), "id": text("The record's id")})},
	{Name: "pipeline_summary", Title: "Pipeline summary", Description: "Open deals by stage: count, value and weighted value.", InputSchema: object(nil, map[string]any{})},
	{Name: "forecast", Title: "Forecast", Description: "Quota, wins, commit, best case and pipeline per person for a month.",
		InputSchema: object(nil, map[string]any{"month": text("YYYY-MM, defaults to this month")})},
	{Name: "list_tasks", Title: "List tasks", Description: "Open tasks that are overdue, due today or due in the next 7 days.",
		InputSchema: object([]string{"scope"}, map[string]any{"scope": choice("", "overdue", "today", "next_7_days"), "assignee": text("Part of the assignee's name")})},
	{Name: "create_deal", Title: "Create a deal", Effect: Change, Description: "Add a deal to a pipeline stage. Use pipeline_summary or list_deals to see stages; stage is matched by name.",
		InputSchema: object([]string{"title"}, map[string]any{
			"title": text("Deal title"), "stage": text("Stage name, defaults to the first stage"), "value": text("Amount in major units, such as 250000"),
			"company_id": text("Company id from search_crm"), "contact_id": text("Contact id from search_crm"),
			"expected_close_on": text("YYYY-MM-DD"), "description": text(""),
		})},
	{Name: "move_deal", Title: "Move a deal", Effect: Change, Description: "Move an open deal to another stage, matched by name.",
		InputSchema: object([]string{"deal_id", "stage"}, map[string]any{"deal_id": text(""), "stage": text("Stage name")})},
	{Name: "close_deal", Title: "Close a deal", Effect: Change, Description: "Mark an open deal won or lost.",
		InputSchema: object([]string{"deal_id", "outcome"}, map[string]any{"deal_id": text(""), "outcome": choice("", "won", "lost"), "lost_reason": text("")})},
	{Name: "create_company", Title: "Create a company", Effect: Change, Description: "Add a company. Search first to avoid duplicates.",
		InputSchema: object([]string{"name"}, map[string]any{"name": text(""), "website": text("https://..."), "email": text(""), "phone": text("E.164"), "city": text(""), "country": text("ISO 3166-1 alpha-2")})},
	{Name: "create_form", Title: "Create a web form", Effect: Change, Description: "Draft and save a lead capture form from a plain description of who it is for and what to ask. It reuses the workspace's fields and adds new ones only when needed. The form starts switched off so a person can review it before sharing.",
		InputSchema: object([]string{"description"}, map[string]any{"description": text("Who the form is for, where it will be used and what to ask")})},
	{Name: "create_contact", Title: "Create a contact", Effect: Change, Description: "Add a person. Search first to avoid duplicates.",
		InputSchema: object([]string{"first_name"}, map[string]any{"first_name": text(""), "last_name": text(""), "job_title": text(""), "email": text(""), "phone": text("E.164"), "company_id": text("")})},
	{Name: "update_deal", Title: "Change a deal", Effect: Change, Description: "Change a deal's title, value, expected close, description, company or contact; only what you send changes, and null clears a field.",
		InputSchema: object([]string{"deal_id"}, map[string]any{
			"deal_id": text(""), "title": text(""), "value": text("Amount in major units, such as 250000"), "expected_close_on": text("YYYY-MM-DD"),
			"description": text(""), "company_id": text("Company id from search_crm"), "contact_id": text("Contact id from search_crm"),
		})},
	{Name: "update_company", Title: "Change a company", Effect: Change, Description: "Change a company's details; only what you send changes, and null clears a field.",
		InputSchema: object([]string{"company_id"}, map[string]any{
			"company_id": text(""), "name": text(""), "website": text("https://..."), "email": text(""), "phone": text("E.164"),
			"city": text(""), "country": text("ISO 3166-1 alpha-2"), "notes": text(""),
		})},
	{Name: "update_contact", Title: "Change a contact", Effect: Change, Description: "Change a person's details; only what you send changes, and null clears a field.",
		InputSchema: object([]string{"contact_id"}, map[string]any{
			"contact_id": text(""), "first_name": text(""), "last_name": text(""), "job_title": text(""), "email": text(""),
			"phone": text("E.164"), "company_id": text("Company id from search_crm"), "notes": text(""),
		})},
	{Name: "merge_records", Title: "Merge duplicates", Effect: Change, Description: "Merge a duplicate company or contact into the one that stays. The duplicate's deals, people, activity and messages move across, and the duplicate is removed.",
		InputSchema: object([]string{"entity", "survivor_id", "duplicate_id"}, map[string]any{
			"entity": choice("", "company", "contact"), "survivor_id": text("The record that stays"), "duplicate_id": text("The record merged into it"),
		})},
	{Name: "enrich_company", Title: "Fill in a company from its website", Effect: Change, Description: "Read the company's own website and fill in its empty city, country, phone, email and a short description.",
		InputSchema: object([]string{"company_id"}, map[string]any{"company_id": text("")})},
	{Name: "discover_companies", Title: "Find companies in a public directory", Description: "Search OpenStreetMap for businesses by town and keyword. The keyword matches business names and categories, and businesses without a website are included. Results carry their source and stay in the workspace's discovered list until added or dismissed. No ratings are available from this directory.",
		InputSchema: object([]string{"town", "keyword"}, map[string]any{"town": text("Name of the town"), "keyword": text("Business keyword")})},
	{Name: "check_discovered_website", Title: "Verify a discovered business website", Description: "Check the website of a business returned by discover_companies. Supply its exact source link.",
		InputSchema: object([]string{"source"}, map[string]any{"source": text("")})},
	{Name: "add_discovered_company", Title: "Add a researched company", Effect: Change, Description: "Propose a company from discover_companies and optionally queue its drafted opener. Use the source link from the directory result.",
		InputSchema: object([]string{"source"}, map[string]any{"source": text("Exact source link"), "draft": text("Optional personalized opener"),
			"needs_site_problem": map[string]any{"type": "boolean"}})},
	{Name: "outreach_candidates", Title: "Find companies to research", Description: "List companies from this workspace that have a phone number and have not been queued or opted out, 50 per page. Filter by company name, notes or city, and pass the next page number to keep going.",
		InputSchema: object(nil, map[string]any{"query": text("Optional company, city or segment"), "page": map[string]any{"type": "integer", "minimum": 1}})},
	{Name: "check_website", Title: "Check a company's public website", Description: "Check whether the site works, redirects, is parked, or has a DNS, certificate or HTTP problem. Include the check date and address in your findings.",
		InputSchema: object([]string{"company_id"}, map[string]any{"company_id": text("")})},
	{Name: "read_archived_site", Title: "Find an archived company page", Description: "Find publicly listed contact details on a company's archived website, with the page link and date.",
		InputSchema: object([]string{"company_id"}, map[string]any{"company_id": text("")})},
	{Name: "queue_outreach", Title: "Queue a reviewed opener", Effect: Change, Description: "Add a proposed phone opener to the person's outreach queue after approval. The person sends it from their phone.",
		InputSchema: object([]string{"company_id", "channel", "draft"}, map[string]any{
			"company_id": text("Company ID from outreach_candidates or search_crm"), "channel": choice("", "whatsapp", "sms"),
			"draft": text("The opener a person will review"), "segment": text("Optional workspace segment"),
			"first_stage_id": text("Optional outreach pipeline stage"), "reply_stage_id": text("Optional reply stage in the same pipeline"),
			"needs_site_problem": map[string]any{"type": "boolean"},
		})},
	{Name: "search_knowledge", Title: "Search the workspace's documents", Description: "Search the product sheets, price lists, FAQs and pages the workspace uploaded. Use it for questions about products, prices, terms and policies, and name the source in your answer.",
		InputSchema: object([]string{"query"}, map[string]any{"query": text("What to look for")})},
	{Name: "run_report", Title: "Run a report", Description: "Count or total deals, contacts, companies, activities or messages, grouped and over a period. Use it for questions like win rate by owner this quarter, or deals won by month.",
		InputSchema: object([]string{"object"}, map[string]any{
			"object":      choice("", "deals", "contacts", "companies", "activities", "messages", "whatsapp_inquiries"),
			"measure":     choice("Use qualified, booked, direct_bookings, won or won_revenue for WhatsApp inquiries", "count", "value", "average_value", "weighted_value", "win_rate", "qualified", "booked", "direct_bookings", "won", "won_revenue"),
			"group_by":    choice("", "none", "stage", "pipeline", "owner", "status", "month", "week", "company", "forecast", "kind", "channel", "direction", "city", "country", "website_status", "whatsapp_source", "whatsapp_first_touch"),
			"date_field":  choice("Which date the period and month or week grouping use", "created", "closed", "expected_close", "due", "completed", "sent"),
			"period":      choice("", "all", "this_month", "last_month", "this_quarter", "last_quarter", "this_year", "last_year", "last_30_days", "last_90_days", "last_12_months"),
			"status":      choice("Deals only", "any", "open", "won", "lost"),
			"owner_id":    text("A member's id, from list_deals or search, to narrow to"),
			"pipeline_id": text(""),
		})},
	{Name: "list_records", Title: "List custom records", Description: "List the workspace's own kinds of records, or the records of one kind, optionally matching words. Without a kind it lists the kinds there are.",
		InputSchema: object(nil, map[string]any{"kind": text("A kind of record by its name, such as the plural shown in the CRM"), "query": text("Words to look for in names and notes")})},
	{Name: "create_record", Title: "Create a custom record", Effect: Change, Description: "Add a record of one of the workspace's own kinds, optionally linked to a company, contact or deal, with custom field values by field label.",
		InputSchema: object([]string{"kind", "name"}, map[string]any{
			"kind": text("The kind of record, from list_records"), "name": text(""), "notes": text(""),
			"company_id": text(""), "contact_id": text(""), "deal_id": text(""),
			"fields": map[string]any{"type": "object", "description": "Custom field values keyed by field label", "additionalProperties": map[string]any{"type": "string"}},
		})},
	{Name: "update_record", Title: "Change a custom record", Effect: Change, Description: "Change a custom record's name, notes, links or custom field values; only what you send changes.",
		InputSchema: object([]string{"record_id"}, map[string]any{
			"record_id": text(""), "name": text(""), "notes": text(""), "company_id": text(""), "contact_id": text(""), "deal_id": text(""),
			"fields": map[string]any{"type": "object", "description": "Custom field values keyed by field label", "additionalProperties": map[string]any{"type": "string"}},
		})},
	{Name: "log_to_timeline", Title: "Log to the timeline", Effect: Change, Description: "Record a note, call, meeting or email on the timeline of a deal, company, contact or partner.",
		InputSchema: object([]string{"kind", "subject", "entity", "id"}, map[string]any{
			"kind": choice("", "note", "call", "meeting", "email"), "subject": text(""), "body": text(""),
			"entity": choice("", "deal", "company", "contact", "partner", "object"), "id": text("The record's id"),
		})},
	{Name: "create_task", Title: "Create a task", Effect: Change, Description: "Schedule a follow-up task, optionally on a record.",
		InputSchema: object([]string{"subject", "due"}, map[string]any{
			"subject": text(""), "body": text(""), "due": text("Workspace local time, YYYY-MM-DDTHH:MM"),
			"entity": choice("", "deal", "company", "contact", "partner", "object"), "id": text("The record's id"),
		})},
	{Name: "complete_task", Title: "Complete a task", Effect: Change, Description: "Mark a task done.",
		InputSchema: object([]string{"task_id"}, map[string]any{"task_id": text("")})},
	{Name: "update_task", Title: "Change a task", Effect: Change, Description: "Change a task's subject, notes or due time; only what you send changes.",
		InputSchema: object([]string{"task_id"}, map[string]any{"task_id": text(""), "subject": text(""), "body": text(""), "due": text("Workspace local time, YYYY-MM-DDTHH:MM")})},
	{Name: "add_deal_product", Title: "Add a product to a deal", Effect: Change, Description: "Add a catalog product to a deal; the deal's value follows its products.",
		InputSchema: object([]string{"deal_id", "product_id", "quantity"}, map[string]any{
			"deal_id": text(""), "product_id": text("Product id from search_crm"), "quantity": map[string]any{"type": "integer", "minimum": 1},
			"discount_percent": text("0 to 100"),
		})},
	{Name: "draft_quote", Title: "Draft a quote", Effect: Change, Description: "Draft a quote from a deal's products.",
		InputSchema: object([]string{"deal_id"}, map[string]any{"deal_id": text("")})},
	{Name: "send_quote", Title: "Send a quote", Effect: External, Description: "Publish a quote's accept page, and email it when an address is given.",
		InputSchema: object([]string{"quote_id"}, map[string]any{"quote_id": text(""), "email": text("Recipient address"), "message": text("A note above the quote")})},
	{Name: "list_commissions", Partners: true, Title: "List commissions", Description: "Commission owed to partners, newest first.",
		InputSchema: object(nil, map[string]any{"status": choice("", "accrued", "approved", "paid", "void"), "partner_id": text(""), "limit": map[string]any{"type": "integer", "maximum": 100}})},
	{Name: "settle_commission", Partners: true, Title: "Approve or pay a commission", Effect: External, Description: "Move a commission to approved or paid. Managers only.",
		InputSchema: object([]string{"commission_id", "status"}, map[string]any{"commission_id": text(""), "status": choice("", "approved", "paid", "void"), "reference": text("Payment reference")})},
	{Name: "send_message", Title: "Send a message", Effect: External, Description: "Send an email, WhatsApp or SMS to a deal, company, contact or partner.",
		InputSchema: object([]string{"entity", "id", "channel", "body"}, map[string]any{
			"entity": choice("", "deal", "company", "contact", "partner", "object"), "id": text("The record's id"),
			"channel": choice("", "email", "whatsapp", "sms"), "subject": text("Email subject"), "body": text(""),
		})},
	{Name: "archive_product", Title: "Archive or restore a product", Effect: Change, Description: "Take a product out of the catalog, or put it back. Deals that sold it keep it. Managers only.",
		InputSchema: object([]string{"product_id", "archived"}, map[string]any{"product_id": text("Product id from search_crm"), "archived": map[string]any{"type": "boolean"}})},
	{Name: "restore_record", Title: "Restore a deleted record", Effect: Change, Description: "Bring back a deleted deal, company, contact, partner or task.",
		InputSchema: object([]string{"entity", "id"}, map[string]any{"entity": choice("", "deal", "company", "contact", "partner", "activity"), "id": text("")})},
}

func call(ctx context.Context, tenant tenancy.Tenant, name string, arguments json.RawMessage) (any, error) {
	decode := func(into any) error {
		decoder := json.NewDecoder(bytes.NewReader(arguments))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			return fmt.Errorf("the arguments don't fit this tool: %w", err)
		}
		return nil
	}

	switch name {
	case "list_whatsapp_queue":
		var input struct {
			Queue         string `json:"queue"`
			Qualification string `json:"qualification"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return messages.ReadWhatsAppQueue(ctx, tenant, input.Queue, input.Qualification)
	case "read_whatsapp_conversation":
		var input struct {
			ThreadID string `json:"thread_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		id, err := uuid.Parse(input.ThreadID)
		if err != nil {
			return nil, errors.New("give a valid WhatsApp thread ID")
		}
		return messages.ReadWhatsAppConversation(ctx, tenant, id)
	case "search_crm":
		var input struct {
			Query string `json:"query"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]records.Hit, error) {
			return records.Find(ctx, tenant, input.Query, 20)
		})
	case "list_deals":
		var input DealsInput
		if err := decode(&input); err != nil {
			return nil, err
		}
		return ListDeals(ctx, tenant, input)
	case "get_record":
		var input struct {
			Entity models.Entity `json:"entity"`
			ID     string        `json:"id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		id, err := uuid.Parse(input.ID)
		if err != nil || !offered(tenant, input.Entity) {
			return nil, errors.New("give an entity and the record's id")
		}
		brief, err := ai.Brief(ctx, tenant, input.Entity, id)
		return map[string]string{"path": tenant.Path("/" + input.Entity.Path() + "/" + id.String()), "record": brief}, err
	case "pipeline_summary":
		return PipelineSummary(ctx, tenant)
	case "forecast":
		var input struct {
			Month string `json:"month"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return ForecastSummary(ctx, tenant, input.Month)
	case "list_tasks":
		var input TasksInput
		if err := decode(&input); err != nil {
			return nil, err
		}
		return ListTasks(ctx, tenant, input)
	case "create_deal":
		return createDeal(ctx, tenant, decode)
	case "move_deal":
		var input struct {
			DealID uuid.UUID `json:"deal_id"`
			Stage  string    `json:"stage"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		deal, err := deals.Find(ctx, tenant, input.DealID)
		if err != nil {
			return nil, err
		}
		stageID, err := stageNamed(ctx, tenant, &deal.PipelineID, input.Stage)
		if err != nil {
			return nil, err
		}
		moved, err := deals.Move(ctx, tenant, input.DealID, stageID)
		return dealView(tenant, moved), err
	case "close_deal":
		var input struct {
			DealID     uuid.UUID `json:"deal_id"`
			Outcome    string    `json:"outcome"`
			LostReason *string   `json:"lost_reason"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		closing := deals.Closing{Outcome: deals.Outcome(input.Outcome), LostReason: input.LostReason}
		if err := valid(ctx, &closing); err != nil {
			return nil, err
		}
		closed, err := deals.Close(ctx, tenant, input.DealID, closing)
		return dealView(tenant, closed), err
	case "create_company":
		var form accounts.CompanyForm
		if err := decode(&form); err != nil {
			return nil, err
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		company, err := accounts.CreateCompany(ctx, tenant, form)
		return map[string]any{"id": company.ID, "name": company.Name, "path": tenant.Path("/companies/" + company.ID.String())}, err
	case "create_form":
		var input struct {
			Description string `json:"description"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if err := tenant.RequireManager(); err != nil {
			return nil, errors.New("only workspace owners and admins can create forms")
		}
		if strings.TrimSpace(input.Description) == "" {
			return nil, errors.New("say who the form is for and what it should ask")
		}
		draft, err := forms.PlanDraft(ctx, tenant, string([]rune(input.Description)[:min(len([]rune(input.Description)), 2000)]), nil)
		if err != nil {
			return nil, err
		}
		created, err := forms.CreateForm(ctx, tenant, forms.FormFromDraft(draft, tenant.UserID))
		if err != nil {
			return nil, err
		}
		questions := make([]string, 0, len(draft.Fields))
		for _, field := range draft.Fields {
			questions = append(questions, field.Label)
		}
		return map[string]any{
			"id": created.ID, "name": created.Name, "title": created.Title, "questions": questions, "live": false,
			"link": forms.PublicLink(ctx, created), "path": tenant.Path("/settings/forms"),
			"note": "It is switched off. Review it and turn it on under Settings, Forms.",
		}, nil
	case "create_contact":
		var form accounts.ContactForm
		if err := decode(&form); err != nil {
			return nil, err
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		contact, err := accounts.CreateContact(ctx, tenant, form)
		return map[string]any{"id": contact.ID, "name": contact.FullName(), "path": tenant.Path("/contacts/" + contact.ID.String())}, err
	case "update_deal":
		var input struct {
			DealID uuid.UUID `json:"deal_id"`
		}
		if err := json.Unmarshal(arguments, &input); err != nil {
			return nil, fmt.Errorf("the arguments don't fit this tool: %w", err)
		}
		deal, err := deals.Find(ctx, tenant, input.DealID)
		if err != nil {
			return nil, err
		}
		value := money.Major(deal.ValueMinor, deal.Currency)
		current := map[string]any{
			"title": deal.Title, "company_id": deal.CompanyID, "contact_id": deal.ContactID, "partner_id": deal.PartnerID,
			"owner_id": deal.OwnerID, "value": value, "expected_close_on": deal.ExpectedCloseOn, "description": deal.Description,
		}
		var form deals.DealDetails
		if err := overlay(current, withoutCommas(arguments, "value"), "deal_id", &form); err != nil {
			return nil, err
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		saved, err := deals.Edit(ctx, tenant, input.DealID, form)
		return dealView(tenant, saved), err
	case "update_company":
		var input struct {
			CompanyID uuid.UUID `json:"company_id"`
		}
		if err := json.Unmarshal(arguments, &input); err != nil {
			return nil, fmt.Errorf("the arguments don't fit this tool: %w", err)
		}
		company, err := accounts.FindCompany(ctx, tenant, input.CompanyID)
		if err != nil {
			return nil, err
		}
		current := map[string]any{
			"name": company.Name, "website": company.Website, "email": company.Email, "phone": company.Phone,
			"city": company.City, "country": company.Country, "owner_id": company.OwnerID, "notes": company.Notes,
		}
		var form accounts.CompanyForm
		if err := overlay(current, arguments, "company_id", &form); err != nil {
			return nil, err
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		saved, err := accounts.EditCompany(ctx, tenant, input.CompanyID, form)
		return map[string]any{"id": saved.ID, "name": saved.Name, "path": tenant.Path("/companies/" + saved.ID.String())}, err
	case "update_contact":
		var input struct {
			ContactID uuid.UUID `json:"contact_id"`
		}
		if err := json.Unmarshal(arguments, &input); err != nil {
			return nil, fmt.Errorf("the arguments don't fit this tool: %w", err)
		}
		contact, err := accounts.FindContact(ctx, tenant, input.ContactID)
		if err != nil {
			return nil, err
		}
		current := map[string]any{
			"first_name": contact.FirstName, "last_name": contact.LastName, "job_title": contact.JobTitle, "email": contact.Email,
			"phone": contact.Phone, "company_id": contact.CompanyID, "partner_id": contact.PartnerID, "owner_id": contact.OwnerID,
			"notes": contact.Notes,
		}
		var form accounts.ContactForm
		if err := overlay(current, arguments, "contact_id", &form); err != nil {
			return nil, err
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		saved, err := accounts.EditContact(ctx, tenant, input.ContactID, form)
		return map[string]any{"id": saved.ID, "name": saved.FullName(), "path": tenant.Path("/contacts/" + saved.ID.String())}, err
	case "merge_records":
		var input struct {
			Entity      models.Entity `json:"entity"`
			SurvivorID  uuid.UUID     `json:"survivor_id"`
			DuplicateID uuid.UUID     `json:"duplicate_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if input.Entity != models.EntityCompany && input.Entity != models.EntityContact {
			return nil, errors.New("only companies and contacts can be merged")
		}
		if input.SurvivorID == input.DuplicateID {
			return nil, errors.New("pick two different records")
		}
		err := tenant.Scope(ctx, func(ctx context.Context) error {
			return actions.Merge(ctx, tenant.WorkspaceID, input.Entity, input.SurvivorID, input.DuplicateID)
		})
		return map[string]any{"id": input.SurvivorID, "merged": err == nil, "path": tenant.Path("/" + input.Entity.Path() + "/" + input.SurvivorID.String())}, err
	case "enrich_company":
		var input struct {
			CompanyID uuid.UUID `json:"company_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		filled, err := assistant.EnrichCompany(ctx, tenant, input.CompanyID)
		return map[string]any{"id": input.CompanyID, "filled": filled, "path": tenant.Path("/companies/" + input.CompanyID.String())}, err
	case "discover_companies":
		var input struct {
			Town    string `json:"town"`
			Keyword string `json:"keyword"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return prospecting.Discover(ctx, tenant, input.Town, input.Keyword)
	case "check_discovered_website", "add_discovered_company":
		var input struct {
			Source           string `json:"source"`
			Draft            string `json:"draft"`
			NeedsSiteProblem bool   `json:"needs_site_problem"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		found, err := prospecting.Discovered(ctx, tenant, input.Source)
		if err != nil {
			return nil, err
		}
		if name == "check_discovered_website" {
			if found.Website == nil {
				return map[string]string{"status": "no_website", "detail": "The directory lists no website for this business."}, nil
			}
			return prospecting.Check(ctx, *found.Website)
		}
		company, err := prospecting.AcceptDiscovery(ctx, tenant, found, prospecting.Acceptance{Draft: input.Draft, RequireProblem: input.NeedsSiteProblem})
		return map[string]any{"id": company.ID, "path": "/companies/" + company.ID.String(), "name": company.Name}, err
	case "outreach_candidates":
		var input struct {
			Query string `json:"query"`
			Page  int    `json:"page"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		page := max(input.Page, 1)
		return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (map[string]any, error) {
			found, err := model.Query[models.Company]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveCompanies).
				WhereNotNull("phone").WhereNull("outreach_opted_out_at").
				WhereRaw("NOT EXISTS (SELECT 1 FROM outreach_entries e WHERE e.workspace_id = companies.workspace_id AND e.company_id = companies.id)").
				When(input.Query != "", lookups.MatchingEveryWord[models.Company](input.Query, "companies.name", "companies.city", "companies.notes")).
				OrderByDesc("score").OrderBy("id").Offset((page - 1) * 50).Limit(51).Get(ctx)
			if err != nil {
				return nil, err
			}
			result := map[string]any{"companies": found[:min(len(found), 50)]}
			if len(found) > 50 {
				result["next_page"] = page + 1
			}
			return result, nil
		})
	case "check_website", "read_archived_site":
		var input struct {
			CompanyID uuid.UUID `json:"company_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		company, err := prospecting.Company(ctx, tenant, input.CompanyID)
		if err != nil {
			return nil, err
		}
		if company.Website == nil {
			return nil, errors.New("add a company website first")
		}
		if name == "read_archived_site" {
			return prospecting.Archived(ctx, *company.Website)
		}
		return prospecting.Check(ctx, *company.Website)
	case "queue_outreach":
		var input prospecting.QueueInput
		if err := decode(&input); err != nil {
			return nil, err
		}
		entry, err := prospecting.Add(ctx, tenant, input, nil, time.Time{})
		return map[string]any{"id": entry.ID, "path": "/outreach", "queued": err == nil}, err
	case "search_knowledge":
		var input struct {
			Query string `json:"query"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]ai.KnowledgeHit, error) {
			return ai.SearchKnowledge(ctx, tenant, input.Query, 5)
		})
	case "run_report":
		var spec reports.Spec
		if err := decode(&spec); err != nil {
			return nil, err
		}
		result, err := reports.Run(ctx, tenant, spec)
		if err != nil {
			return nil, err
		}
		shown := func(value float64) any {
			switch result.Unit {
			case "money":
				return money.Display(int64(value), tenant.Currency)
			case "percent":
				return fmt.Sprintf("%.1f%%", value)
			}
			return value
		}
		rows := make([]map[string]any, 0, len(result.Rows))
		for _, row := range result.Rows {
			rows = append(rows, map[string]any{"group": row.Label, "value": shown(row.Value)})
		}
		return map[string]any{"report": result.Title, "rows": rows, "total": shown(result.Total), "truncated": result.Truncated, "link": tenant.Path("/reports")}, nil
	case "list_records":
		var input struct {
			Kind  string `json:"kind"`
			Query string `json:"query"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return listRecords(ctx, tenant, input.Kind, input.Query)
	case "create_record", "update_record":
		return saveRecord(ctx, tenant, name == "create_record", arguments)
	case "log_to_timeline", "create_task":
		var input struct {
			Kind    models.ActivityKind `json:"kind"`
			Subject string              `json:"subject"`
			Body    *string             `json:"body"`
			Due     *string             `json:"due"`
			Entity  models.Entity       `json:"entity"`
			ID      *uuid.UUID          `json:"id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		payload := map[string]any{"kind": input.Kind, "subject": input.Subject, "body": input.Body}
		if name == "create_task" {
			payload["kind"] = models.ActivityTask
			payload["due_at"] = input.Due
		}
		if input.ID != nil {
			if !offered(tenant, input.Entity) && input.Entity != models.EntityObject {
				return nil, errors.New("say which kind of record the id belongs to")
			}
			payload[input.Entity.Column()] = input.ID
		}
		encoded, _ := json.Marshal(payload)
		var form activities.ActivityForm
		if err := json.Unmarshal(encoded, &form); err != nil {
			return nil, fmt.Errorf("the arguments don't fit this tool: %w", err)
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		activity, err := activities.Create(ctx, tenant, form)
		return map[string]any{"id": activity.ID, "subject": activity.Subject, "due_at": activity.DueAt}, err
	case "complete_task":
		var input struct {
			TaskID uuid.UUID `json:"task_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		task, err := activities.Complete(ctx, tenant, input.TaskID)
		return map[string]any{"id": task.ID, "subject": task.Subject, "completed": true}, err
	case "update_task":
		var input struct {
			TaskID  uuid.UUID `json:"task_id"`
			Subject *string   `json:"subject"`
			Body    *string   `json:"body"`
			Due     *string   `json:"due"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		task, err := activities.Find(ctx, tenant, input.TaskID)
		if err != nil {
			return nil, err
		}
		form := activities.ActivityForm{
			Kind: task.Kind, Subject: task.Subject, Body: task.Body, AssigneeID: task.AssigneeID, DealID: task.DealID,
			CompanyID: task.CompanyID, ContactID: task.ContactID, PartnerID: task.PartnerID, Done: task.CompletedAt != nil,
		}
		if task.DueAt != nil {
			due := activities.LocalAt(*task.DueAt, tenant.Timezone)
			form.DueAt = &due
		}
		if input.Subject != nil {
			form.Subject = *input.Subject
		}
		if input.Body != nil {
			form.Body = input.Body
		}
		if input.Due != nil {
			var due activities.LocalDateTime
			if err := due.UnmarshalText([]byte(*input.Due)); err != nil {
				return nil, errors.New("give the due time as YYYY-MM-DDTHH:MM")
			}
			form.DueAt = &due
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		saved, err := activities.Edit(ctx, tenant, input.TaskID, form)
		return map[string]any{"id": saved.ID, "subject": saved.Subject, "due_at": saved.DueAt}, err
	case "add_deal_product":
		var input struct {
			DealID uuid.UUID `json:"deal_id"`
			deals.Line
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if err := valid(ctx, &input.Line); err != nil {
			return nil, err
		}
		line, err := deals.AddLine(ctx, tenant, input.DealID, input.Line)
		return map[string]any{"id": line.ID, "deal_id": input.DealID, "quantity": line.Quantity, "unit_price_minor": line.UnitPriceMinor}, err
	case "draft_quote":
		var input struct {
			DealID uuid.UUID `json:"deal_id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		quote, err := quotes.Draft(ctx, tenant, input.DealID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": quote.ID, "reference": quote.Reference(), "total_minor": quote.TotalMinor, "path": tenant.Path("/quotes/" + quote.ID.String())}, nil
	case "send_quote":
		var input struct {
			QuoteID uuid.UUID `json:"quote_id"`
			Email   *string   `json:"email"`
			Message *string   `json:"message"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		sending := quotes.Sending{Email: input.Email, Message: input.Message}
		if input.Email != nil {
			lower := strings.ToLower(strings.TrimSpace(*input.Email))
			sending.Email = &lower
		}
		if err := valid(ctx, &sending); err != nil {
			return nil, err
		}
		quote, link, err := quotes.Publish(ctx, tenant, input.QuoteID)
		if err != nil {
			return nil, err
		}
		if sending.Email != nil {
			sender, err := memberUser(ctx)
			if err != nil {
				return nil, err
			}
			if err := quotes.Mail(ctx, tenant, quote, link, sender, *sending.Email, sending.Message); err != nil {
				return nil, err
			}
		}
		return map[string]any{"id": quote.ID, "reference": quote.Reference(), "link": link, "emailed": sending.Email != nil}, nil
	case "list_commissions":
		var input struct {
			Status    *string    `json:"status"`
			PartnerID *uuid.UUID `json:"partner_id"`
			Limit     int        `json:"limit"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return commissionList(ctx, tenant, input.Status, input.PartnerID, min(max(input.Limit, 1), 100))
	case "settle_commission":
		var input struct {
			CommissionID uuid.UUID `json:"commission_id"`
			partners.Transition
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if err := valid(ctx, &input.Transition); err != nil {
			return nil, err
		}
		commission, err := partners.Settle(ctx, tenant, input.CommissionID, input.Transition)
		return map[string]any{"id": commission.ID, "status": commission.Status, "amount_minor": commission.AmountMinor, "currency": commission.Currency}, err
	case "send_message":
		var input struct {
			Entity models.Entity `json:"entity"`
			ID     uuid.UUID     `json:"id"`
			messages.Outgoing
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if !offered(tenant, input.Entity) {
			return nil, errors.New("say which kind of record the id belongs to")
		}
		if err := valid(ctx, &input.Outgoing); err != nil {
			return nil, err
		}
		message, err := messages.Send(ctx, tenant, input.Entity, input.ID, input.Outgoing)
		return map[string]any{"id": message.ID, "channel": message.Channel, "status": message.Status}, err
	case "archive_product":
		var input struct {
			ProductID uuid.UUID `json:"product_id"`
			Archived  bool      `json:"archived"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		product, err := products.Archive(ctx, tenant, input.ProductID, input.Archived)
		return map[string]any{"id": product.ID, "name": product.Name, "archived": input.Archived}, err
	case "restore_record":
		var input struct {
			Entity models.Entity `json:"entity"`
			ID     uuid.UUID     `json:"id"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		if !offered(tenant, input.Entity) && input.Entity != models.EntityActivity {
			return nil, errors.New("only deals, companies, contacts, partners and tasks can be restored here")
		}
		err := tenant.Scope(ctx, func(ctx context.Context) error {
			return actions.Restore(ctx, tenant.WorkspaceID, input.Entity, input.ID, tenant.UserID, tenant.Role.CanManageWorkspace())
		})
		return map[string]any{"entity": input.Entity, "id": input.ID, "restored": err == nil}, err
	}

	return nil, errors.New("unknown tool")
}

func withoutCommas(arguments json.RawMessage, key string) json.RawMessage {
	var sent map[string]any
	if json.Unmarshal(arguments, &sent) != nil {
		return arguments
	}
	if text, ok := sent[key].(string); ok {
		sent[key] = strings.ReplaceAll(text, ",", "")
	}
	cleaned, err := json.Marshal(sent)
	if err != nil {
		return arguments
	}

	return cleaned
}

func kindNamed(ctx context.Context, tenant tenancy.Tenant, name string) (models.ObjectType, error) {
	kinds, err := model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.ActiveObjectTypes).Get(ctx)
	if err != nil {
		return models.ObjectType{}, err
	}
	var names []string
	for _, kind := range kinds {
		for _, candidate := range []string{kind.Key, kind.Singular, kind.Plural} {
			if strings.EqualFold(strings.TrimSpace(name), candidate) {
				return kind, nil
			}
		}
		names = append(names, kind.Plural)
	}

	return models.ObjectType{}, fmt.Errorf("there is no kind of record called %q; the kinds are: %s", name, strings.Join(names, ", "))
}

func listRecords(ctx context.Context, tenant tenancy.Tenant, kindName, query string) (any, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) (any, error) {
		if strings.TrimSpace(kindName) == "" {
			kinds, err := model.Query[models.ObjectType]().WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.ActiveObjectTypes).OrderBy("position").Get(ctx)
			if err != nil {
				return nil, err
			}
			listed := make([]map[string]any, 0, len(kinds))
			for _, kind := range kinds {
				fields, err := records.ObjectFields(ctx, tenant, kind.ID)
				if err != nil {
					return nil, err
				}
				labels := make([]string, 0, len(fields))
				for _, field := range fields {
					labels = append(labels, field.Label)
				}
				listed = append(listed, map[string]any{"kind": kind.Plural, "singular": kind.Singular, "fields": labels})
			}
			return map[string]any{"kinds": listed}, nil
		}

		kind, err := kindNamed(ctx, tenant, kindName)
		if err != nil {
			return nil, err
		}
		rows, err := model.Query[models.Object]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("object_type_id", kind.ID).
			Scope(models.LiveObjects).
			When(strings.TrimSpace(query) != "", lookups.MatchingEveryWord[models.Object](query, "objects.name", "objects.notes")).
			OrderByDesc("updated_at").OrderByDesc("id").Limit(50).Get(ctx)
		if err != nil {
			return nil, err
		}
		listed := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			listed = append(listed, map[string]any{"id": row.ID, "name": row.Name, "kind": kind.Singular, "path": tenant.Path("/records/" + row.ID.String())})
		}
		return listed, nil
	})
}

func saveRecord(ctx context.Context, tenant tenancy.Tenant, creating bool, arguments json.RawMessage) (any, error) {
	var input struct {
		Kind      string            `json:"kind"`
		RecordID  *uuid.UUID        `json:"record_id"`
		Name      *string           `json:"name"`
		Notes     *string           `json:"notes"`
		CompanyID *uuid.UUID        `json:"company_id"`
		ContactID *uuid.UUID        `json:"contact_id"`
		DealID    *uuid.UUID        `json:"deal_id"`
		Fields    map[string]string `json:"fields"`
	}
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return nil, fmt.Errorf("the arguments don't fit this tool: %w", err)
	}

	var saved models.Object
	err := tenant.Scope(ctx, func(ctx context.Context) error {
		var form objects.ObjectForm
		if creating {
			kind, err := kindNamed(ctx, tenant, input.Kind)
			if err != nil {
				return err
			}
			form = objects.ObjectForm{ObjectTypeID: kind.ID}
		} else {
			if input.RecordID == nil {
				return errors.New("give the record_id")
			}
			current, err := objects.Find(ctx, tenant, *input.RecordID)
			if err != nil {
				return err
			}
			form = objects.ObjectForm{ObjectTypeID: current.ObjectTypeID, Name: current.Name, OwnerID: current.OwnerID,
				CompanyID: current.CompanyID, ContactID: current.ContactID, DealID: current.DealID, Notes: current.Notes}
		}
		if input.Name != nil {
			form.Name = *input.Name
		}
		for target, value := range map[**uuid.UUID]*uuid.UUID{&form.CompanyID: input.CompanyID, &form.ContactID: input.ContactID, &form.DealID: input.DealID} {
			if value != nil {
				*target = value
			}
		}
		if input.Notes != nil {
			form.Notes = input.Notes
		}
		if err := valid(ctx, &form); err != nil {
			return err
		}

		var err error
		if creating {
			saved, err = objects.Create(ctx, tenant, form)
		} else {
			saved, err = objects.Edit(ctx, tenant, *input.RecordID, form)
		}
		if err != nil || len(input.Fields) == 0 {
			return err
		}

		fields, err := records.ObjectFields(ctx, tenant, saved.ObjectTypeID)
		if err != nil {
			return err
		}
		submitted := map[string][]string{}
		for label, value := range input.Fields {
			index := slices.IndexFunc(fields, func(field models.CustomField) bool {
				return strings.EqualFold(field.Label, label) || field.Key == label
			})
			if index < 0 {
				return fmt.Errorf("there is no field called %q on this kind of record", label)
			}
			submitted[fields[index].ID.String()] = []string{value}
		}
		return records.SaveValues(ctx, tenant, models.EntityObject, saved.ID, submitted)
	})

	return map[string]any{"id": saved.ID, "name": saved.Name, "path": tenant.Path("/records/" + saved.ID.String())}, err
}

func overlay(current map[string]any, arguments json.RawMessage, key string, into any) error {
	var sent map[string]json.RawMessage
	if err := json.Unmarshal(arguments, &sent); err != nil {
		return fmt.Errorf("the arguments don't fit this tool: %w", err)
	}
	merged := map[string]json.RawMessage{}
	for field, value := range current {
		encoded, err := json.Marshal(value)
		if err != nil {
			return err
		}
		merged[field] = encoded
	}
	for field, value := range sent {
		if field == key {
			continue
		}
		if _, known := current[field]; !known || field == "owner_id" || field == "partner_id" {
			return fmt.Errorf("the arguments don't fit this tool: %s is not a field it changes", field)
		}
		merged[field] = value
	}

	encoded, err := json.Marshal(merged)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(encoded, into); err != nil {
		return fmt.Errorf("the arguments don't fit this tool: %w", err)
	}

	return nil
}

func Previous(ctx context.Context, tenant tenancy.Tenant, name string, arguments json.RawMessage) (json.RawMessage, bool) {
	keys := map[string]string{"update_deal": "deal_id", "update_company": "company_id", "update_contact": "contact_id"}
	key, ok := keys[name]
	if !ok {
		return nil, false
	}
	var sent map[string]json.RawMessage
	if json.Unmarshal(arguments, &sent) != nil {
		return nil, false
	}
	var id uuid.UUID
	if json.Unmarshal(sent[key], &id) != nil {
		return nil, false
	}

	var current map[string]any
	switch name {
	case "update_deal":
		deal, err := deals.Find(ctx, tenant, id)
		if err != nil {
			return nil, false
		}
		current = map[string]any{"title": deal.Title, "value": money.Major(deal.ValueMinor, deal.Currency), "expected_close_on": deal.ExpectedCloseOn,
			"description": deal.Description, "company_id": deal.CompanyID, "contact_id": deal.ContactID}
	case "update_company":
		company, err := accounts.FindCompany(ctx, tenant, id)
		if err != nil {
			return nil, false
		}
		current = map[string]any{"name": company.Name, "website": company.Website, "email": company.Email, "phone": company.Phone,
			"city": company.City, "country": company.Country, "notes": company.Notes}
	case "update_contact":
		contact, err := accounts.FindContact(ctx, tenant, id)
		if err != nil {
			return nil, false
		}
		current = map[string]any{"first_name": contact.FirstName, "last_name": contact.LastName, "job_title": contact.JobTitle, "email": contact.Email,
			"phone": contact.Phone, "company_id": contact.CompanyID, "notes": contact.Notes}
	}

	restore := map[string]any{key: id}
	for field := range sent {
		if value, ok := current[field]; ok {
			restore[field] = value
		}
	}
	encoded, err := json.Marshal(restore)

	return encoded, err == nil
}

func memberUser(ctx context.Context) (models.User, error) {
	user := models.CurrentUser(ctx)
	if user == nil {
		return models.User{}, errors.New("this token has no person behind it")
	}

	return *user, nil
}

func commissionList(ctx context.Context, tenant tenancy.Tenant, status *string, partnerID *uuid.UUID, limit int) (any, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]map[string]any, error) {
		rows, err := model.Query[models.Commission]().
			With("partner", "deal").
			WhereEq("workspace_id", tenant.WorkspaceID).
			When(status != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("status", *status)
			}).
			When(partnerID != nil, func(q *model.Builder[models.Commission]) *model.Builder[models.Commission] {
				return q.WhereEq("partner_id", *partnerID)
			}).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(limit).
			Get(ctx)
		if err != nil {
			return nil, err
		}

		list := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			entry := map[string]any{"id": row.ID, "status": row.Status, "amount": money.Display(row.AmountMinor, row.Currency)}
			if row.Partner != nil {
				entry["partner"] = row.Partner.Name
			}
			if row.Deal != nil {
				entry["deal"] = row.Deal.Title
			}
			list = append(list, entry)
		}

		return list, nil
	})
}

func createDeal(ctx context.Context, tenant tenancy.Tenant, decode func(any) error) (any, error) {
	var input struct {
		Title           string     `json:"title"`
		Stage           string     `json:"stage"`
		Value           *string    `json:"value"`
		CompanyID       *uuid.UUID `json:"company_id"`
		ContactID       *uuid.UUID `json:"contact_id"`
		ExpectedCloseOn *string    `json:"expected_close_on"`
		Description     *string    `json:"description"`
	}
	if err := decode(&input); err != nil {
		return nil, err
	}

	stageID, err := stageNamed(ctx, tenant, nil, input.Stage)
	if err != nil {
		return nil, err
	}

	payload := map[string]any{
		"title": input.Title, "pipeline_stage_id": stageID, "company_id": input.CompanyID,
		"contact_id": input.ContactID, "expected_close_on": input.ExpectedCloseOn, "description": input.Description,
	}
	if input.Value != nil {
		payload["value"] = strings.ReplaceAll(*input.Value, ",", "")
	}
	encoded, _ := json.Marshal(payload)
	var form deals.NewDeal
	if err := json.Unmarshal(encoded, &form); err != nil {
		return nil, fmt.Errorf("the arguments don't fit this tool: %w", err)
	}
	if err := valid(ctx, &form); err != nil {
		return nil, err
	}

	deal, err := deals.Create(ctx, tenant, form)

	return dealView(tenant, deal), err
}

func stageNamed(ctx context.Context, tenant tenancy.Tenant, pipelineID *uuid.UUID, name string) (uuid.UUID, error) {
	pipelines, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]lookups.PipelineChoice, error) {
		return lookups.Pipelines(ctx, tenant)
	})
	if err != nil {
		return uuid.UUID{}, err
	}

	var names []string
	for _, pipeline := range pipelines {
		if pipelineID != nil && pipeline.ID != *pipelineID {
			continue
		}
		for _, stage := range pipeline.Stages {
			if name == "" || strings.EqualFold(stage.Name, strings.TrimSpace(name)) {
				return stage.ID, nil
			}
			names = append(names, stage.Name)
		}
	}

	return uuid.UUID{}, fmt.Errorf("there is no stage called %q; stages are: %s", name, strings.Join(names, ", "))
}

func dealView(tenant tenancy.Tenant, deal models.Deal) map[string]any {
	return map[string]any{
		"id": deal.ID, "title": deal.Title, "status": deal.Status, "value_minor": deal.ValueMinor,
		"stage_id": deal.PipelineStageID, "path": tenant.Path("/deals/" + deal.ID.String()),
	}
}

func valid[T any](ctx context.Context, form *T) error {
	failed, err := validation.Validate(ctx, form)
	if err != nil {
		return err
	}
	if len(failed) > 0 {
		return &web.InputError{Fields: failed}
	}

	return nil
}

func Describe(err error) string {
	var invalid *web.InputError
	if errors.As(err, &invalid) {
		var parts []string
		for _, field := range invalid.Fields {
			parts = append(parts, field.Field+": "+strings.Join(field.Messages, " "))
		}
		return "Invalid input. " + strings.Join(parts, "; ")
	}
	var status *web.Error
	if errors.As(err, &status) && status.Status == http.StatusNotFound {
		return "That record was not found in this workspace."
	}
	if strings.Contains(err.Error(), "not found") {
		return "That record was not found in this workspace."
	}

	return err.Error()
}

func offered(tenant tenancy.Tenant, entity models.Entity) bool {
	return entity.Linkable() && tenant.Offers(entity)
}

type DealsInput struct {
	Status        string `json:"status,omitempty" description:"Defaults to open" ai:"enum=open|won|lost"`
	Owner         string `json:"owner,omitempty" description:"Part of the owner's name"`
	Stage         string `json:"stage,omitempty" description:"Part of the stage name"`
	ClosingBefore string `json:"closing_before,omitempty" description:"Expected close on or before this date, YYYY-MM-DD"`
	ClosedAfter   string `json:"closed_after,omitempty" description:"For won or lost deals, closed on or after this date, YYYY-MM-DD"`
	MinValue      int64  `json:"min_value,omitempty" description:"Minimum value in major currency units"`
	Unhealthy     bool   `json:"unhealthy,omitempty" description:"Only deals with a health score under 60"`
	Limit         int    `json:"limit,omitempty" description:"At most this many, default 25"`
}

type TasksInput struct {
	Scope    string `json:"scope" ai:"required,enum=overdue|today|next_7_days"`
	Assignee string `json:"assignee,omitempty" description:"Part of the assignee's name"`
}

func ListDeals(ctx context.Context, tenant tenancy.Tenant, input DealsInput) ([]map[string]any, error) {
	type row struct {
		ID              uuid.UUID  `json:"id"`
		Title           string     `json:"title"`
		ValueMinor      int64      `json:"value_minor"`
		Currency        string     `json:"currency"`
		Stage           string     `json:"stage"`
		Owner           string     `json:"owner"`
		Status          string     `json:"status"`
		ExpectedCloseOn *date.Date `json:"expected_close_on"`
		HealthScore     *int16     `json:"health_score"`
		HealthReasons   *string    `json:"health_reasons"`
	}

	status := input.Status
	if status == "" {
		status = "open"
	}
	limit := input.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}

	sql := `SELECT d.id, d.title, d.value_minor, d.currency, s.name AS stage, u.name AS owner, d.status, d.expected_close_on, d.health_score, d.health_reasons
        FROM deals d JOIN pipeline_stages s ON s.workspace_id = d.workspace_id AND s.id = d.pipeline_stage_id
        JOIN users u ON u.id = d.owner_id
        WHERE d.workspace_id = ? AND d.deleted_at IS NULL AND d.status = ?`
	args := []any{tenant.WorkspaceID, status}
	if input.Owner != "" {
		sql += " AND u.name ILIKE ?"
		args = append(args, lookups.Containing(input.Owner))
	}
	if input.Stage != "" {
		sql += " AND s.name ILIKE ?"
		args = append(args, lookups.Containing(input.Stage))
	}
	if day, err := date.Parse(input.ClosingBefore); err == nil {
		sql += " AND d.expected_close_on <= ?"
		args = append(args, day)
	}
	if day, err := date.Parse(input.ClosedAfter); err == nil {
		sql += " AND d.closed_at >= ?"
		args = append(args, day)
	}
	if input.MinValue > 0 {
		sql += " AND d.base_value_minor >= ?"
		args = append(args, input.MinValue*unit(tenant.Currency))
	}
	if input.Unhealthy {
		sql += " AND d.health_score < 60"
	}
	sql += " ORDER BY d.base_value_minor DESC, d.id LIMIT ?"
	args = append(args, limit)

	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]row, error) {
		return db.Select[row](ctx, sql, args...)
	})
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, 0, len(rows))
	for _, deal := range rows {
		entry := map[string]any{
			"title": deal.Title, "value": money.Display(deal.ValueMinor, tenant.Currency), "stage": deal.Stage,
			"owner": deal.Owner, "status": deal.Status, "path": tenant.Path("/deals/" + deal.ID.String()), "id": deal.ID,
		}
		if deal.ExpectedCloseOn != nil {
			entry["expected_close"] = deal.ExpectedCloseOn.String()
		}
		if deal.HealthScore != nil {
			entry["health"] = *deal.HealthScore
			entry["health_reasons"] = deal.HealthReasons
		}
		out = append(out, entry)
	}

	return out, nil
}

func ListTasks(ctx context.Context, tenant tenancy.Tenant, input TasksInput) ([]map[string]any, error) {
	zone, err := time.LoadLocation(tenant.Timezone)
	if err != nil {
		zone = time.UTC
	}
	now := date.Now(ctx).In(zone)
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, zone)

	sql := `SELECT a.id, a.subject, a.due_at, coalesce(u.name, '') AS assignee, a.deal_id FROM activities a
        LEFT JOIN users u ON u.id = a.assignee_id
        WHERE a.workspace_id = ? AND a.deleted_at IS NULL AND a.completed_at IS NULL AND a.due_at IS NOT NULL`
	args := []any{tenant.WorkspaceID}
	switch input.Scope {
	case "overdue":
		sql += " AND a.due_at < ?"
		args = append(args, now)
	case "today":
		sql += " AND a.due_at >= ? AND a.due_at < ?"
		args = append(args, startOfDay, startOfDay.AddDate(0, 0, 1))
	default:
		sql += " AND a.due_at >= ? AND a.due_at < ?"
		args = append(args, now, startOfDay.AddDate(0, 0, 8))
	}
	if input.Assignee != "" {
		sql += " AND u.name ILIKE ?"
		args = append(args, lookups.Containing(input.Assignee))
	}
	sql += " ORDER BY a.due_at LIMIT 50"

	type row struct {
		ID       uuid.UUID  `json:"id"`
		Subject  string     `json:"subject"`
		DueAt    time.Time  `json:"due_at"`
		Assignee string     `json:"assignee"`
		DealID   *uuid.UUID `json:"deal_id"`
	}
	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]row, error) {
		return db.Select[row](ctx, sql, args...)
	})
	if err != nil {
		return nil, err
	}

	out := make([]map[string]any, 0, len(rows))
	for _, task := range rows {
		entry := map[string]any{"id": task.ID, "subject": task.Subject, "due": task.DueAt.In(zone).Format("Mon 2 Jan 15:04"), "assignee": task.Assignee}
		if task.DealID != nil {
			entry["deal_path"] = tenant.Path("/deals/" + task.DealID.String())
		}
		out = append(out, entry)
	}

	return out, nil
}

func unit(currency string) int64 {
	value := int64(1)
	for range money.Exponent(currency) {
		value *= 10
	}

	return value
}

func PipelineSummary(ctx context.Context, tenant tenancy.Tenant) ([]map[string]any, error) {
	return tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]map[string]any, error) {
		type stage struct {
			Pipeline string `json:"pipeline"`
			Stage    string `json:"stage"`
			Deals    int64  `json:"deals"`
			Value    int64  `json:"value"`
			Weighted int64  `json:"weighted"`
		}
		stages, err := db.Select[stage](ctx, `SELECT p.name AS pipeline, s.name AS stage, count(d.id) AS deals,
                    coalesce(sum(d.base_value_minor), 0)::bigint AS value, coalesce(sum(d.base_value_minor * s.probability / 100), 0)::bigint AS weighted
                    FROM pipeline_stages s JOIN pipelines p ON p.workspace_id = s.workspace_id AND p.id = s.pipeline_id
                    LEFT JOIN deals d ON d.workspace_id = s.workspace_id AND d.pipeline_stage_id = s.id AND d.status = 'open' AND d.deleted_at IS NULL
                    WHERE s.workspace_id = ? AND s.archived_at IS NULL AND p.archived_at IS NULL
                    GROUP BY p.name, p.position, s.name, s.position ORDER BY p.position, s.position`, tenant.WorkspaceID)
		out := make([]map[string]any, 0, len(stages))
		for _, row := range stages {
			out = append(out, map[string]any{"pipeline": row.Pipeline, "stage": row.Stage, "deals": row.Deals,
				"value": money.Display(row.Value, tenant.Currency), "weighted": money.Display(row.Weighted, tenant.Currency)})
		}
		return out, err
	})
}

func ForecastSummary(ctx context.Context, tenant tenancy.Tenant, month string) (map[string]any, error) {
	period := forecast.PeriodFor(ctx, tenant, month, "month")
	rows, err := tenancy.RunValue(ctx, tenant.WorkspaceID, func(ctx context.Context) ([]forecast.Row, error) {
		rows, _, err := forecast.Build(ctx, tenant, period)
		return rows, err
	})
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, map[string]any{"person": row.Name, "quota": money.Display(row.QuotaMinor, tenant.Currency),
			"won": money.Display(row.WonMinor, tenant.Currency), "commit": money.Display(row.CommitMinor, tenant.Currency),
			"best_case": money.Display(row.BestCaseMinor, tenant.Currency), "pipeline": money.Display(row.PipelineMinor, tenant.Currency)})
	}

	return map[string]any{"period": period.Label, "people": out}, err
}
