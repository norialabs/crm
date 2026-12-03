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
	"go.laravel.com/validation"
	"go.laravel.com/web"

	"app/ai"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/api"
	"app/handlers/assistant"
	"app/handlers/deals"
	"app/handlers/lookups"
	"app/handlers/records"
	"app/models"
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
		reply.Result = map[string]any{"tools": catalogue(token.Ability)}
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
	{Name: "search_crm", Title: "Search the CRM", Description: "Find deals, organizations, contacts, partners, products and activities by text.",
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
}

func catalogue(ability models.TokenAbility) []tool {
	listed := make([]tool, 0, len(tools))
	for _, entry := range tools {
		if entry.writes && ability != models.AbilityWrite {
			continue
		}
		entry.Annotations = map[string]any{"readOnlyHint": !entry.writes, "destructiveHint": false, "openWorldHint": false}
		listed = append(listed, entry)
	}

	return listed
}

func run(ctx context.Context, tenant tenancy.Tenant, token models.APIToken, name string, arguments json.RawMessage) map[string]any {
	index := slices.IndexFunc(tools, func(entry tool) bool { return entry.Name == name })
	if index < 0 {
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
		if err != nil || !input.Entity.Linkable() {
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
			if !input.Entity.Linkable() {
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
	}

	return nil, errors.New("unknown tool")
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
