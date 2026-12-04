package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"uuid"

	"go.laravel.com/config"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/api"
	"app/handlers/assistant"
	"app/handlers/deals"
	"app/handlers/lookups"
	"app/handlers/messages"
	"app/handlers/partners"
	"app/handlers/products"
	"app/handlers/quotes"
	"app/handlers/records"
	"app/models"
	"app/money"
	"app/tenancy"
)

var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func Refuse(r *web.Request) *web.Response {
	return web.JSON(map[string]string{"message": "This MCP server answers POST requests only."}).
		WithStatus(http.StatusMethodNotAllowed).WithHeader("Allow", "POST")
}

func Handle(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	token, _ := api.Token(r)

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return rpcFailure(nil, -32700, "The request body could not be read.")
	}
	body = bytes.TrimSpace(body)

	if len(body) > 0 && body[0] == '[' {
		var batch []request
		if err := json.Unmarshal(body, &batch); err != nil {
			return rpcFailure(nil, -32700, "The request is not valid JSON.")
		}
		var replies []response
		for _, call := range batch {
			if reply, ok := dispatch(r, tenant, token, call); ok {
				replies = append(replies, reply)
			}
		}
		if len(replies) == 0 {
			return web.NoContent().WithStatus(http.StatusAccepted)
		}
		return web.JSON(replies)
	}

	var call request
	if err := json.Unmarshal(body, &call); err != nil {
		return rpcFailure(nil, -32700, "The request is not valid JSON.")
	}

	reply, ok := dispatch(r, tenant, token, call)
	if !ok {
		return web.NoContent().WithStatus(http.StatusAccepted)
	}

	return web.JSON(reply)
}

func dispatch(ctx context.Context, tenant tenancy.Tenant, token models.APIToken, call request) (response, bool) {
	notification := len(call.ID) == 0 || string(call.ID) == "null"
	reply := response{JSONRPC: "2.0", ID: call.ID}

	switch call.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(call.Params, &params)
		version := protocolVersions[0]
		if slices.Contains(protocolVersions, params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		reply.Result = map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": "noria-crm", "title": config.From(ctx).App.Name, "version": "1.0.0"},
			"instructions": fmt.Sprintf("Tools for the %s workspace in Noria CRM. Amounts are in %s. Search before creating records, to avoid duplicates. "+
				"Record links in results are paths under the CRM's address.", tenant.Name, tenant.Currency),
		}
	case "ping":
		reply.Result = map[string]any{}
	case "tools/list":
		reply.Result = map[string]any{"tools": catalogue(tenant, token.Ability)}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(call.Params, &params); err != nil {
			reply.Error = &rpcError{Code: -32602, Message: "Send the tool's name and arguments."}
			break
		}
		reply.Result = run(ctx, tenant, token, params.Name, params.Arguments)
	default:
		if strings.HasPrefix(call.Method, "notifications/") {
			return reply, false
		}
		reply.Error = &rpcError{Code: -32601, Message: "Unknown method " + call.Method}
	}

	return reply, !notification
}

type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
	writes      bool
	partners    bool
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

var tools = []tool{
	{Name: "search_crm", Title: "Search the CRM", Description: "Find deals, organizations, contacts, partners, products, notes and messages by words, and by meaning when the workspace is indexed.",
		InputSchema: object([]string{"query"}, map[string]any{"query": text("Words to look for")})},
	{Name: "list_deals", Title: "List deals", Description: "List deals with filters: status, owner, stage, close dates, minimum value, unhealthy only.",
		InputSchema: object(nil, map[string]any{
			"status": choice("Defaults to open", "open", "won", "lost"), "owner": text("Part of the owner's name"),
			"stage": text("Part of the stage name"), "closing_before": text("YYYY-MM-DD"), "closed_after": text("YYYY-MM-DD"),
			"min_value": map[string]any{"type": "integer", "description": "Minimum value in major currency units"},
			"unhealthy": map[string]any{"type": "boolean"}, "limit": map[string]any{"type": "integer", "maximum": 100},
		})},
	{Name: "get_record", Title: "Read a record", Description: "Read a deal, organization, contact or partner in full, with recent activity and messages.",
		InputSchema: object([]string{"entity", "id"}, map[string]any{"entity": choice("", "deal", "organization", "contact", "partner"), "id": text("The record's id")})},
	{Name: "pipeline_summary", Title: "Pipeline summary", Description: "Open deals by stage: count, value and weighted value.", InputSchema: object(nil, map[string]any{})},
	{Name: "forecast", Title: "Forecast", Description: "Quota, wins, commit, best case and pipeline per person for a month.",
		InputSchema: object(nil, map[string]any{"month": text("YYYY-MM, defaults to this month")})},
	{Name: "list_tasks", Title: "List tasks", Description: "Open tasks that are overdue, due today or due in the next 7 days.",
		InputSchema: object([]string{"scope"}, map[string]any{"scope": choice("", "overdue", "today", "next_7_days"), "assignee": text("Part of the assignee's name")})},
	{Name: "create_deal", Title: "Create a deal", writes: true, Description: "Add a deal to a pipeline stage. Use pipeline_summary or list_deals to see stages; stage is matched by name.",
		InputSchema: object([]string{"title"}, map[string]any{
			"title": text("Deal title"), "stage": text("Stage name, defaults to the first stage"), "value": text("Amount in major units, such as 250000"),
			"organization_id": text("Organization id from search_crm"), "contact_id": text("Contact id from search_crm"),
			"expected_close_on": text("YYYY-MM-DD"), "description": text(""),
		})},
	{Name: "move_deal", Title: "Move a deal", writes: true, Description: "Move an open deal to another stage, matched by name.",
		InputSchema: object([]string{"deal_id", "stage"}, map[string]any{"deal_id": text(""), "stage": text("Stage name")})},
	{Name: "close_deal", Title: "Close a deal", writes: true, Description: "Mark an open deal won or lost.",
		InputSchema: object([]string{"deal_id", "outcome"}, map[string]any{"deal_id": text(""), "outcome": choice("", "won", "lost"), "lost_reason": text("")})},
	{Name: "create_organization", Title: "Create an organization", writes: true, Description: "Add an organization. Search first to avoid duplicates.",
		InputSchema: object([]string{"name"}, map[string]any{"name": text(""), "website": text("https://..."), "email": text(""), "phone": text("E.164"), "city": text(""), "country": text("ISO 3166-1 alpha-2")})},
	{Name: "create_contact", Title: "Create a contact", writes: true, Description: "Add a person. Search first to avoid duplicates.",
		InputSchema: object([]string{"first_name"}, map[string]any{"first_name": text(""), "last_name": text(""), "job_title": text(""), "email": text(""), "phone": text("E.164"), "organization_id": text("")})},
	{Name: "log_activity", Title: "Log an activity", writes: true, Description: "Record a note, call, meeting or email on a deal, organization, contact or partner.",
		InputSchema: object([]string{"kind", "subject", "entity", "id"}, map[string]any{
			"kind": choice("", "note", "call", "meeting", "email"), "subject": text(""), "body": text(""),
			"entity": choice("", "deal", "organization", "contact", "partner"), "id": text("The record's id"),
		})},
	{Name: "create_task", Title: "Create a task", writes: true, Description: "Schedule a follow-up task, optionally on a record.",
		InputSchema: object([]string{"subject", "due"}, map[string]any{
			"subject": text(""), "body": text(""), "due": text("Workspace local time, YYYY-MM-DDTHH:MM"),
			"entity": choice("", "deal", "organization", "contact", "partner"), "id": text("The record's id"),
		})},
	{Name: "complete_task", Title: "Complete a task", writes: true, Description: "Mark a task done.",
		InputSchema: object([]string{"task_id"}, map[string]any{"task_id": text("")})},
	{Name: "update_task", Title: "Change a task", writes: true, Description: "Change a task's subject, notes or due time; only what you send changes.",
		InputSchema: object([]string{"task_id"}, map[string]any{"task_id": text(""), "subject": text(""), "body": text(""), "due": text("Workspace local time, YYYY-MM-DDTHH:MM")})},
	{Name: "add_deal_product", Title: "Add a product to a deal", writes: true, Description: "Add a catalogue product to a deal; the deal's value follows its products.",
		InputSchema: object([]string{"deal_id", "product_id", "quantity"}, map[string]any{
			"deal_id": text(""), "product_id": text("Product id from search_crm"), "quantity": map[string]any{"type": "integer", "minimum": 1},
			"discount_percent": text("0 to 100"),
		})},
	{Name: "draft_quote", Title: "Draft a quote", writes: true, Description: "Draft a quote from a deal's products.",
		InputSchema: object([]string{"deal_id"}, map[string]any{"deal_id": text("")})},
	{Name: "send_quote", Title: "Send a quote", writes: true, Description: "Publish a quote's accept page, and email it when an address is given.",
		InputSchema: object([]string{"quote_id"}, map[string]any{"quote_id": text(""), "email": text("Recipient address"), "message": text("A note above the quote")})},
	{Name: "list_commissions", partners: true, Title: "List commissions", Description: "Commission owed to partners, newest first.",
		InputSchema: object(nil, map[string]any{"status": choice("", "accrued", "approved", "paid", "void"), "partner_id": text(""), "limit": map[string]any{"type": "integer", "maximum": 100}})},
	{Name: "settle_commission", partners: true, Title: "Approve or pay a commission", writes: true, Description: "Move a commission to approved or paid. Managers only.",
		InputSchema: object([]string{"commission_id", "status"}, map[string]any{"commission_id": text(""), "status": choice("", "approved", "paid", "void"), "reference": text("Payment reference")})},
	{Name: "send_message", Title: "Send a message", writes: true, Description: "Send an email, WhatsApp or SMS to a deal, organization, contact or partner.",
		InputSchema: object([]string{"entity", "id", "channel", "body"}, map[string]any{
			"entity": choice("", "deal", "organization", "contact", "partner"), "id": text("The record's id"),
			"channel": choice("", "email", "whatsapp", "sms"), "subject": text("Email subject"), "body": text(""),
		})},
	{Name: "archive_product", Title: "Archive or restore a product", writes: true, Description: "Take a product out of the catalogue, or put it back. Deals that sold it keep it. Managers only.",
		InputSchema: object([]string{"product_id", "archived"}, map[string]any{"product_id": text("Product id from search_crm"), "archived": map[string]any{"type": "boolean"}})},
	{Name: "restore_record", Title: "Restore a deleted record", writes: true, Description: "Bring back a deleted deal, organization, contact, partner or task.",
		InputSchema: object([]string{"entity", "id"}, map[string]any{"entity": choice("", "deal", "organization", "contact", "partner", "activity"), "id": text("")})},
}

func catalogue(tenant tenancy.Tenant, ability models.TokenAbility) []tool {
	listed := make([]tool, 0, len(tools))
	for _, entry := range tools {
		if entry.writes && ability != models.AbilityWrite || entry.partners && !tenant.Partners {
			continue
		}
		entry.Annotations = map[string]any{"readOnlyHint": !entry.writes, "destructiveHint": false, "openWorldHint": false}
		listed = append(listed, entry)
	}

	return listed
}

func run(ctx context.Context, tenant tenancy.Tenant, token models.APIToken, name string, arguments json.RawMessage) map[string]any {
	index := slices.IndexFunc(tools, func(entry tool) bool { return entry.Name == name })
	if index < 0 || tools[index].partners && !tenant.Partners {
		return failed("There is no tool called " + name + ".")
	}
	if tools[index].writes && token.Ability != models.AbilityWrite {
		return failed("This token can only read. Create a read and write token to make changes.")
	}
	if len(arguments) == 0 {
		arguments = json.RawMessage("{}")
	}

	value, err := call(ctx, tenant, name, arguments)
	if err != nil {
		return failed(describe(err))
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return failed(err.Error())
	}

	return map[string]any{"content": []map[string]string{{"type": "text", "text": string(encoded)}}, "isError": false}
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
		var input assistant.DealsInput
		if err := decode(&input); err != nil {
			return nil, err
		}
		return assistant.ListDeals(ctx, tenant, input)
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
		return map[string]string{"path": tenant.Path("/" + input.Entity.Table() + "/" + id.String()), "record": brief}, err
	case "pipeline_summary":
		return assistant.PipelineSummary(ctx, tenant)
	case "forecast":
		var input struct {
			Month string `json:"month"`
		}
		if err := decode(&input); err != nil {
			return nil, err
		}
		return assistant.ForecastSummary(ctx, tenant, input.Month)
	case "list_tasks":
		var input assistant.TasksInput
		if err := decode(&input); err != nil {
			return nil, err
		}
		return assistant.ListTasks(ctx, tenant, input)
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
	case "create_organization":
		var form accounts.OrganizationForm
		if err := decode(&form); err != nil {
			return nil, err
		}
		if err := valid(ctx, &form); err != nil {
			return nil, err
		}
		organization, err := accounts.CreateOrganization(ctx, tenant, form)
		return map[string]any{"id": organization.ID, "name": organization.Name, "path": tenant.Path("/organizations/" + organization.ID.String())}, err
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
	case "log_activity", "create_task":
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
			if !offered(tenant, input.Entity) {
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
			OrganizationID: task.OrganizationID, ContactID: task.ContactID, PartnerID: task.PartnerID, Done: task.CompletedAt != nil,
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
			return nil, errors.New("only deals, organizations, contacts, partners and tasks can be restored here")
		}
		err := tenant.Scope(ctx, func(ctx context.Context) error {
			return actions.Restore(ctx, tenant.WorkspaceID, input.Entity, input.ID, tenant.UserID, tenant.Role.CanManageWorkspace())
		})
		return map[string]any{"entity": input.Entity, "id": input.ID, "restored": err == nil}, err
	}

	return nil, errors.New("unknown tool")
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
		OrganizationID  *uuid.UUID `json:"organization_id"`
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
		"title": input.Title, "pipeline_stage_id": stageID, "organization_id": input.OrganizationID,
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

func describe(err error) string {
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

func failed(message string) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": message}}, "isError": true}
}

func rpcFailure(id json.RawMessage, code int, message string) *web.Response {
	return web.JSON(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}).WithStatus(http.StatusBadRequest)
}

func offered(tenant tenancy.Tenant, entity models.Entity) bool {
	return entity.Linkable() && tenant.Offers(entity)
}
