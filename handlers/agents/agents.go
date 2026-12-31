package agents

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/cache"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/queue"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	agent "app/agents"
	"app/ai"
	"app/automations"
	"app/channels"
	"app/handlers/assistant"
	"app/handlers/lookups"
	"app/handlers/messages"
	"app/models"
	"app/money"
	"app/services"
	"app/tenancy"
)

type AskRequest struct {
	Question string    `json:"question"`
	History  []ai.Turn `json:"history"`
}

func (f *AskRequest) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Question, rule.Required, rule.Max(4000)),
		rule.Field(&f.History, rule.Max(20)),
	)
}

func Ask(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[AskRequest]()
	if err != nil {
		return web.Fail(err)
	}

	reply, err := agent.Converse(r, tenant, *models.CurrentUser(r), form.Question, form.History)
	if err != nil {
		return web.Fail(assistant.Explain(err))
	}

	return web.JSON(reply)
}

func Index(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	pending, err := agent.Pending(r, tenant)
	if err != nil {
		return web.Fail(err)
	}

	views := make([]agent.Action, 0, len(pending))
	for _, action := range pending {
		views = append(views, agent.View(action))
	}

	return inertia.Render("suggestions/Index", inertia.Props{"actions": views})
}

func Store(r *web.Request) *web.Response {
	return decide(r, agent.Apply)
}

func Destroy(r *web.Request) *web.Response {
	return decide(r, agent.Dismiss)
}

func StoreUndo(r *web.Request) *web.Response {
	return decide(r, agent.Undo)
}

func decide(r *web.Request, decision func(ctx context.Context, tenant tenancy.Tenant, action models.AgentAction) (models.AgentAction, error)) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	id, err := lookups.RouteID(r, "action")
	if err != nil {
		return web.Fail(err)
	}

	action, err := agent.Find(r, tenant, id)
	if err != nil {
		return web.Fail(err)
	}

	action, err = decision(r, tenant, action)
	switch {
	case errors.Is(err, agent.ErrDecided):
		return web.Fail(lookups.Invalid("action", "This change was already dealt with."))
	case errors.Is(err, agent.ErrChanged):
		return web.Fail(lookups.Invalid("action", "The record changed since the assistant's change, so undoing it would overwrite newer edits."))
	case errors.Is(err, automations.ErrMovedOn):
		return web.Fail(lookups.Invalid("action", "This follow-up's sequence has moved on or stopped, so it was not sent."))
	}
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(agent.View(action))
}

var builtIns = map[models.AgentKind]struct {
	name, purpose string
	cadence       models.Cadence
	hour          int16
}{
	models.AgentCapture:  {"Capture", "Reads every new email, WhatsApp, SMS, meeting and note, and suggests the contacts, deals, tasks and updates they imply.", models.CadenceDaily, 0},
	models.AgentBrief:    {"Morning brief", "Each person's ranked list for the day, and a brief before each meeting.", models.CadenceWeekdays, 7},
	models.AgentHygiene:  {"Data hygiene", "Finds duplicates, companies to fill in from their websites, and deals nobody has touched.", models.CadenceDaily, 2},
	models.AgentFollowUp: {"Follow-up writer", "Writes the sequence steps marked for the assistant, per contact, and stops a sequence when someone replies.", models.CadenceDaily, 0},
}

type AgentForm struct {
	ChangeMode     *models.ApprovalMode `json:"change_mode"`
	MessageMode    *models.ApprovalMode `json:"message_mode"`
	EventTrigger   *string              `json:"event_trigger"`
	Config         models.JSONObject    `json:"config"`
	Kind           models.AgentKind     `json:"kind"`
	Name           string               `json:"name"`
	Instructions   string               `json:"instructions"`
	OwnerID        *uuid.UUID           `json:"owner_id"`
	Cadence        models.Cadence       `json:"cadence"`
	RunHour        int16                `json:"run_hour"`
	RunWeekday     *int16               `json:"run_weekday"`
	AppliesChanges bool                 `json:"applies_changes"`
	Enabled        bool                 `json:"enabled"`
	Budget         *numeric.Decimal     `json:"budget"`
}

func (f *AgentForm) Rules() validation.Rules {
	kinds := append([]models.AgentKind{models.AgentCustom, models.AgentWhatsApp}, models.BuiltInAgents...)
	fields := []validation.FieldRules{
		rule.Field(&f.Kind, rule.Required, rule.In(kinds...)),
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Instructions, rule.Max(20000)),
		rule.Field(&f.Cadence, rule.Required, rule.In(models.Cadences...)),
		rule.Field(&f.RunHour, rule.Min(0), rule.Max(23)),
		rule.Field(&f.RunWeekday, rule.Min(1), rule.Max(7)),
		rule.Field(&f.Budget, rule.Min(0)),
		rule.Field(&f.ChangeMode, rule.In(models.ApprovalModes...)),
		rule.Field(&f.MessageMode, rule.In(models.ApprovalModes...)),
		rule.Field(&f.EventTrigger, rule.In(models.AgentEventTriggers...)),
	}
	if f.Kind == models.AgentCustom {
		fields = append(fields, rule.Field(&f.Instructions, rule.Required), rule.Field(&f.OwnerID, rule.Required))
	}

	return validation.For(f, fields...)
}

type AgentView struct {
	models.Agent
	Purpose string  `json:"purpose"`
	Spent   float64 `json:"spent"`
}

func Agents(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	workspace, err := model.Find[models.Workspace](r, tenant.WorkspaceID)
	if err != nil {
		return web.Fail(err)
	}

	type loaded struct {
		agents              []models.Agent
		runs                []models.AgentRun
		members             []lookups.Choice
		whatsappConnections []models.ChannelConnection
		pipelines           []models.Pipeline
		customFields        []models.CustomField
		knowledgeCount      int
	}
	found, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (loaded, error) {
		agents, err := model.Query[models.Agent]().With("owner").WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveAgents).
			OrderBy("created_at").OrderBy("id").Get(ctx)
		if err != nil {
			return loaded{}, err
		}
		runs, err := model.Query[models.AgentRun]().With("user").WhereEq("workspace_id", tenant.WorkspaceID).
			OrderByDesc("started_at").OrderByDesc("id").Limit(40).Get(ctx)
		if err != nil {
			return loaded{}, err
		}
		members, err := lookups.Members(ctx, tenant)
		if err != nil {
			return loaded{}, err
		}
		waConnections, err := model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("channel", models.ChannelWhatsApp).
			OrderByDesc("is_default").OrderBy("created_at").Get(ctx)
		if err != nil {
			return loaded{}, err
		}
		pipelines, err := model.Query[models.Pipeline]().With("stages").
			WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.ActivePipelines).
			OrderBy("position").Get(ctx)
		if err != nil {
			return loaded{}, err
		}
		customFields, err := model.Query[models.CustomField]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereIn("entity", []models.Entity{models.EntityContact, models.EntityDeal}).
			Scope(models.ActiveFields).OrderBy("entity").OrderBy("position").Get(ctx)
		if err != nil {
			return loaded{}, err
		}
		kbCount, err := model.Query[models.KnowledgeSource]().
			WhereEq("workspace_id", tenant.WorkspaceID).Scope(models.LiveKnowledge).Count(ctx)
		return loaded{
			agents: agents, runs: runs, members: members,
			whatsappConnections: waConnections, pipelines: pipelines,
			customFields: customFields, knowledgeCount: kbCount,
		}, err
	})
	if err != nil {
		return web.Fail(err)
	}

	views := make([]AgentView, 0, len(found.agents))
	for _, entry := range found.agents {
		spent, err := ai.MonthSpend(r, workspace, &entry.ID)
		if err != nil {
			return web.Fail(err)
		}
		views = append(views, AgentView{Agent: entry, Purpose: builtIns[entry.Kind].purpose, Spent: spent})
	}
	available := []map[string]any{}
	for _, kind := range models.BuiltInAgents {
		taken := false
		for _, entry := range found.agents {
			taken = taken || entry.Kind == kind
		}
		if !taken {
			info := builtIns[kind]
			available = append(available, map[string]any{"kind": kind, "name": info.name, "purpose": info.purpose, "cadence": info.cadence, "run_hour": info.hour})
		}
	}
	spent, err := ai.MonthSpend(r, workspace, nil)
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("agents/Index", inertia.Props{
		"agents":               views,
		"available":            available,
		"runs":                 found.runs,
		"members":              found.members,
		"cadences":             models.Cadences,
		"event_triggers":       models.AgentEventTriggers,
		"whatsapp_connections": found.whatsappConnections,
		"pipelines":            found.pipelines,
		"custom_fields":        found.customFields,
		"knowledge_count":      found.knowledgeCount,
		"ai": map[string]any{
			"enabled": workspace.AIEnabled, "configured": ai.Connected(r, workspace), "spent": spent,
			"budget_minor": workspace.AIBudgetMinor, "currency": workspace.AIBudgetCurrency,
			"applies_changes": workspace.AIAppliesChanges, "sends_messages": workspace.AISendsMessages,
		},
	})
}

func StoreAgent(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[AgentForm]()
	if err != nil {
		return web.Fail(err)
	}
	if form.Kind == models.AgentCustom && !tenant.Capabilities.CustomAgents {
		return web.Fail(lookups.Invalid("kind", "Custom AI agents require the Growth plan or higher."))
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		values, err := agentValues(ctx, tenant, form, nil)
		if err != nil {
			return err
		}
		created := models.Agent{WorkspaceID: tenant.WorkspaceID, Kind: form.Kind, Currency: "USD"}
		if err := model.Create(ctx, &created); err != nil {
			return err
		}
		return model.Update(ctx, &created, values)
	})
	if db.IsUniqueViolation(err) {
		return web.Fail(lookups.Invalid("kind", "This workspace already has that agent."))
	}
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" saved.")

	return web.Back()
}

func UpdateAgent(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "agent")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[AgentForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		found, err := findAgent(ctx, tenant, id)
		if err != nil {
			return err
		}
		if form.Kind != found.Kind {
			return lookups.Invalid("kind", "An agent's kind cannot change.")
		}
		values, err := agentValues(ctx, tenant, form, &found.ID)
		if err != nil {
			return err
		}
		return model.Update(ctx, &found, values)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", form.Name+" saved.")

	return web.Back()
}

func DestroyAgent(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "agent")
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		found, err := findAgent(ctx, tenant, id)
		if err != nil {
			return err
		}
		return model.Update(ctx, &found, db.Values{"deleted_at": date.Now(ctx), "enabled": false})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Agent removed.")

	return web.Back()
}

func StoreRun(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "agent")
	if err != nil {
		return web.Fail(err)
	}
	if err := ai.Ready(r, tenant.WorkspaceID); err != nil {
		return web.Fail(assistant.Explain(err))
	}

	found, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Agent, error) {
		return findAgent(ctx, tenant, id)
	})
	if err != nil {
		return web.Fail(err)
	}
	if !found.Kind.Scheduled() {
		return web.Fail(lookups.Invalid("agent", found.Name+" works as things happen; it has nothing to run on its own."))
	}
	if _, err := queue.Dispatch(r, agent.RunJob{WorkspaceID: tenant.WorkspaceID, AgentID: found.ID}); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", found.Name+" is running. Its report lands in notifications.")

	return web.Back()
}

func findAgent(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Agent, error) {
	return model.Query[models.Agent]().WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", id).Scope(models.LiveAgents).First(ctx)
}

func agentValues(ctx context.Context, tenant tenancy.Tenant, form AgentForm, excludeID *uuid.UUID) (db.Values, error) {
	if form.OwnerID != nil {
		if err := lookups.EnsureMember(ctx, tenant, form.OwnerID, "owner_id"); err != nil {
			return nil, err
		}
	}
	if form.EventTrigger != nil && form.Kind != models.AgentCustom {
		return nil, lookups.Invalid("event_trigger", "Choose event triggers for custom agents.")
	}
	if (form.Kind == models.AgentHygiene || form.Kind == models.AgentCapture) && form.OwnerID == nil {
		return nil, lookups.Invalid("owner_id", "Pick who the agent works for; its suggestions wait for them.")
	}

	values := db.Values{
		"name": form.Name, "instructions": form.Instructions, "owner_id": form.OwnerID, "cadence": form.Cadence,
		"run_hour": form.RunHour, "run_weekday": form.RunWeekday, "applies_changes": form.AppliesChanges,
		"change_mode": form.ChangeMode, "message_mode": form.MessageMode, "event_trigger": form.EventTrigger,
		"enabled": form.Enabled, "budget_minor": nil, "next_run_at": nil,
	}
	if form.Budget != nil {
		budget, ok := money.FromDecimal(*form.Budget, "USD")
		if !ok || budget.Minor > math.MaxInt32*1000 {
			return nil, lookups.Invalid("budget", "Enter a budget in dollars, with at most two decimal places.")
		}
		values["budget_minor"] = budget.Minor
	}
	if form.Kind == models.AgentWhatsApp {
		raw, err := json.Marshal(form.Config)
		if err != nil {
			return nil, lookups.Invalid("config", "Invalid WhatsApp responder settings.")
		}
		var cfg models.WhatsAppConfig
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return nil, lookups.Invalid("config", "Invalid WhatsApp responder settings.")
		}
		if cfg.ChannelConnectionID != "" {
			connID, err := uuid.Parse(cfg.ChannelConnectionID)
			if err != nil {
				return nil, lookups.Invalid("config", "Pick a valid WhatsApp number.")
			}
			if _, err := model.Query[models.ChannelConnection]().
				WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", connID).
				WhereEq("channel", models.ChannelWhatsApp).First(ctx); err != nil {
				return nil, lookups.Invalid("config", "That WhatsApp number does not belong to this workspace.")
			}
		}
		existing, err := model.Query[models.Agent]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("kind", models.AgentWhatsApp).
			Scope(models.LiveAgents).
			Get(ctx)
		if err != nil {
			return nil, err
		}
		for _, other := range existing {
			if excludeID != nil && other.ID == *excludeID {
				continue
			}
			if other.WhatsApp().ChannelConnectionID == cfg.ChannelConnectionID {
				return nil, lookups.Invalid("config", "This WhatsApp number already has an AI responder.")
			}
		}
		for _, stageRaw := range []string{cfg.EntryStageID, cfg.QualifiedStageID, cfg.DisqualifiedStageID} {
			if stageRaw == "" {
				continue
			}
			stageID, err := uuid.Parse(stageRaw)
			if err != nil {
				return nil, lookups.Invalid("config", "Pick a valid pipeline stage.")
			}
			if _, err := model.Query[models.PipelineStage]().
				WhereEq("workspace_id", tenant.WorkspaceID).WhereEq("id", stageID).
				Scope(models.ActiveStages).First(ctx); err != nil {
				return nil, lookups.Invalid("config", "Pick a stage that belongs to this workspace.")
			}
		}
		if cfg.AlertOwnerID != "" {
			ownerID, err := uuid.Parse(cfg.AlertOwnerID)
			if err != nil {
				return nil, lookups.Invalid("config", "Pick a valid team member for alerts.")
			}
			if err := lookups.EnsureMember(ctx, tenant, &ownerID, "config"); err != nil {
				return nil, err
			}
		}
		if len(strings.TrimSpace(cfg.BookingKeyword)) > 64 {
			return nil, lookups.Invalid("config", "Use a booking keyword or phrase of at most 64 bytes.")
		}
		if keyword := strings.TrimSpace(cfg.IntakeKeyword); keyword != "" && len(cfg.IntakeSteps) == 0 {
			question, accept, decline := strings.TrimSpace(cfg.IntakeQuestion), strings.TrimSpace(cfg.IntakeAccept), strings.TrimSpace(cfg.IntakeDecline)
			if len(keyword) > 64 || question == "" || len(question) > 1000 || accept == "" || decline == "" ||
				len([]rune(accept)) > 20 || len([]rune(decline)) > 20 || strings.EqualFold(accept, decline) ||
				strings.EqualFold(keyword, strings.TrimSpace(cfg.BookingKeyword)) {
				return nil, lookups.Invalid("config", "The qualification playbook needs a distinct keyword, a question, and two different button labels of up to 20 characters.")
			}
		}
		if err := validateWhatsAppPlaybook(ctx, tenant, cfg); err != nil {
			return nil, err
		}
	}
	if form.Config != nil {
		values["config"] = db.NewJSON(form.Config)
	}

	return values, nil
}

func validateWhatsAppPlaybook(ctx context.Context, tenant tenancy.Tenant, cfg models.WhatsAppConfig) error {
	steps := cfg.IntakeSteps
	if len(steps) == 0 {
		return nil
	}
	keyword := strings.TrimSpace(cfg.IntakeKeyword)
	if keyword == "" || len(keyword) > 64 || len(steps) > 8 || strings.EqualFold(keyword, strings.TrimSpace(cfg.BookingKeyword)) {
		return lookups.Invalid("config", "Use a distinct playbook keyword and one to eight steps.")
	}
	reachable := map[int]bool{0: true}
	for index, step := range steps {
		if !reachable[index] || strings.TrimSpace(step.Question) == "" || len(step.Question) > 1000 {
			return lookups.Invalid("config", "Every playbook step needs a reachable question of up to 1,000 bytes.")
		}
		next := []string{step.Next}
		switch step.Kind {
		case "choice":
			if len(step.Choices) < 2 || len(step.Choices) > 3 || step.FieldID != nil {
				return lookups.Invalid("config", "A choice question needs two or three buttons.")
			}
			next = nil
			labels := map[string]bool{}
			for _, choice := range step.Choices {
				label := strings.ToLower(strings.TrimSpace(choice.Label))
				if label == "" || len([]rune(label)) > 20 || labels[label] {
					return lookups.Invalid("config", "Use distinct button labels of up to 20 characters.")
				}
				labels[label] = true
				next = append(next, choice.Next)
			}
		case "text":
			if step.Validate != "" && step.Validate != "text" && step.Validate != "email" && step.Validate != "phone" {
				return lookups.Invalid("config", "Choose text, email, or phone validation.")
			}
			if step.FieldID != nil {
				field, err := model.Query[models.CustomField]().WhereEq("workspace_id", tenant.WorkspaceID).
					WhereEq("entity", models.EntityContact).WhereEq("id", *step.FieldID).Scope(models.ActiveFields).First(ctx)
				if db.IsNotFound(err) {
					return lookups.Invalid("config", "Choose an active contact field for this answer.")
				}
				if err != nil {
					return err
				}
				if !field.AcceptsWhatsAppText(step.Validate) {
					return lookups.Invalid("config", "Choose a contact field that matches the answer type.")
				}
			}
		case "document":
			if step.FieldID != nil {
				return lookups.Invalid("config", "Documents are kept on the conversation.")
			}
		default:
			return lookups.Invalid("config", "Choose a supported playbook step type.")
		}
		for _, target := range next {
			following, terminal, valid := models.WhatsAppPlaybookTarget(steps, index, target)
			if !valid {
				return lookups.Invalid("config", "Playbook branches must go to a later step, booking, handoff, or end.")
			}
			if terminal == "" {
				reachable[following] = true
			}
		}
	}
	return nil
}

type SimulateRequest struct {
	Message string    `json:"message"`
	History []ai.Turn `json:"history"`
}

func (f *SimulateRequest) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Message, rule.Required, rule.Max(4000)),
		rule.Field(&f.History, rule.Max(30)),
	)
}

func Simulate(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	id, err := lookups.RouteID(r, "agent")
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SimulateRequest]()
	if err != nil {
		return web.Fail(err)
	}
	found, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Agent, error) {
		return findAgent(ctx, tenant, id)
	})
	if err != nil {
		return web.Fail(err)
	}
	if found.Kind != models.AgentWhatsApp {
		return web.Fail(lookups.Invalid("agent", "Test chat is available for WhatsApp AI responders."))
	}
	result, err := agent.SimulateWhatsApp(r, tenant, found, form.History, form.Message)
	if err != nil {
		return web.Fail(assistant.Explain(err))
	}
	return web.JSON(result)
}

type assistantEvent struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		ID         string `json:"id"`
		Channel    string `json:"channel"`
		From       string `json:"from"`
		Text       string `json:"text"`
		ChatID     string `json:"chat_id"`
		StartParam string `json:"start_param"`
		Kind       string `json:"kind"`
		SenderID   string `json:"sender_id"`
		Content    struct {
			Audio struct {
				ID string `json:"id"`
			} `json:"audio"`
		} `json:"content"`
	} `json:"data"`
}

func AssistantHook(r *web.Request) *web.Response {
	secret := services.From(r).Reach.HookSecret
	if secret == "" {
		return web.Abort(http.StatusNotFound)
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if !messages.ValidSignature(secret, r.Header.Get("Reach-Signature"), body, date.Now(r)) {
		return web.Abort(http.StatusUnauthorized)
	}
	var event assistantEvent
	if err := json.Unmarshal(body, &event); err != nil {
		return web.Abort(http.StatusBadRequest)
	}
	if event.ID == "" {
		return web.Abort(http.StatusBadRequest)
	}
	key := "assistant:event:" + event.ID
	fresh, err := cache.Add(r, key, true, 24*time.Hour)
	if err != nil {
		return web.Fail(err)
	}
	if !fresh {
		return web.NoContent()
	}
	response := receiveAssistantEvent(tenancy.Without(r), event)
	if response.Status >= 500 {
		_ = cache.Forget(r, key)
	}
	return response
}

type telegramUpdate struct {
	ID      *int64 `json:"update_id"`
	Message struct {
		From struct {
			Bot bool `json:"is_bot"`
		} `json:"from"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		Text  string `json:"text"`
		Voice struct {
			FileID string `json:"file_id"`
		} `json:"voice"`
	} `json:"message"`
}

func TelegramHook(r *web.Request) *web.Response {
	settings := services.From(r)
	if !settings.DirectTelegramAssistant() {
		return web.Abort(http.StatusNotFound)
	}
	if subtle.ConstantTimeCompare([]byte(settings.Telegram.WebhookSecret), []byte(r.Header.Get("X-Telegram-Bot-Api-Secret-Token"))) != 1 {
		return web.Abort(http.StatusUnauthorized)
	}
	update, err := r.JSON[telegramUpdate]()
	if err != nil {
		return web.Fail(err)
	}
	if update.ID == nil || *update.ID < 0 {
		return web.Abort(http.StatusBadRequest)
	}
	message := update.Message
	if message.Chat.Type != "private" || message.Chat.ID <= 0 || message.From.Bot {
		return web.NoContent()
	}
	text := strings.TrimSpace(message.Text)
	chat := strconv.FormatInt(message.Chat.ID, 10)
	key := "assistant:telegram:" + strings.ToLower(settings.AssistantTelegramBot()) + ":" + strconv.FormatInt(*update.ID, 10)
	return processAssistantUpdate(r, key, func(ctx context.Context) *web.Response {
		if code, found := strings.CutPrefix(text, "/start LINK-"); found {
			return linked(ctx, models.Channel("telegram"), chat, code)
		}
		if text == "/start" {
			return web.NoContent()
		}
		return receiveAssistantMessage(ctx, "telegram", chat, text, message.Voice.FileID, "", "")
	})
}

func processAssistantUpdate(r *web.Request, key string, receive func(context.Context) *web.Response) *web.Response {
	lock := cache.Lock(key+":processing", time.Minute)
	acquired, err := lock.Acquire(r)
	if err != nil {
		return web.Fail(err)
	}
	if !acquired {
		return web.Abort(http.StatusServiceUnavailable)
	}
	defer lock.Release(r)
	done, err := cache.Has(r, key)
	if err != nil {
		return web.Fail(err)
	}
	if done {
		return web.NoContent()
	}
	response := receive(tenancy.Without(r))
	if response.Status >= 500 {
		return response
	}
	if err := cache.Put(r, key, true, 24*time.Hour); err != nil {
		return web.Fail(err)
	}
	return response
}

func WhatsAppAssistantVerify(r *web.Request) *web.Response {
	route := channels.Platform(r, models.ChannelWhatsApp)
	if route.Provider != channels.WhatsAppCloud {
		return web.Abort(http.StatusNotFound)
	}
	return messages.WhatsAppChallenge(r, route.WhatsApp.VerifyToken)
}

func WhatsAppAssistantHook(r *web.Request) *web.Response {
	route := channels.Platform(r, models.ChannelWhatsApp)
	if route.Provider != channels.WhatsAppCloud {
		return web.Abort(http.StatusNotFound)
	}
	event, response := messages.ReadWhatsAppUpdate(r, route.WhatsApp.AppSecret)
	if response != nil {
		return response
	}
	for _, entry := range event.Entries {
		if route.WhatsApp.BusinessAccountID != "" && entry.ID != route.WhatsApp.BusinessAccountID {
			continue
		}
		for _, change := range entry.Changes {
			if change.Field != "messages" || change.Value.Metadata.PhoneNumberID != route.WhatsApp.PhoneNumberID {
				continue
			}
			for _, inbound := range change.Value.Messages {
				phone, ok := models.NormalizePhone("+" + strings.TrimPrefix(inbound.From, "+"))
				if !ok || inbound.ID == "" || len(inbound.ID) > 512 {
					continue
				}
				text, media := inbound.Content()
				text = strings.TrimSpace(text)
				if text == "" && (inbound.Type != "audio" || !channels.ValidWhatsAppID(media.ID)) {
					continue
				}
				response := processAssistantUpdate(r, "assistant:whatsapp:"+route.WhatsApp.PhoneNumberID+":"+inbound.ID, func(ctx context.Context) *web.Response {
					if strings.HasPrefix(strings.ToUpper(text), "LINK ") {
						return linked(ctx, models.ChannelWhatsApp, phone, strings.TrimSpace(text[5:]))
					}
					mediaID := ""
					if inbound.Type == "audio" && channels.ValidWhatsAppID(media.ID) {
						mediaID = media.ID
					}
					return receiveAssistantMessage(ctx, "whatsapp", phone, text, mediaID, route.WhatsApp.PhoneNumberID, channels.WhatsAppCloud)
				})
				if response.Status >= 500 {
					return response
				}
			}
		}
	}
	return web.JSON(map[string]bool{"ok": true})
}

func receiveAssistantEvent(ctx context.Context, event assistantEvent) *web.Response {
	data := event.Data
	if (data.Channel == "telegram" || event.Type == "telegram.chat_linked") && services.From(ctx).DirectTelegramAssistant() {
		return web.NoContent()
	}
	if data.Channel == "whatsapp" && channels.Platform(ctx, models.ChannelWhatsApp).Provider == channels.WhatsAppCloud {
		return web.NoContent()
	}
	switch {
	case event.Type == "telegram.chat_linked":
		return linked(ctx, models.Channel("telegram"), cmp.Or(data.ChatID, data.From), strings.TrimPrefix(data.StartParam, "LINK-"))
	case event.Type != "message.received":
		return web.NoContent()
	case data.Channel == "telegram" && strings.HasPrefix(data.Text, "/start LINK-"):
		return linked(ctx, models.Channel("telegram"), cmp.Or(data.ChatID, data.From), strings.TrimPrefix(data.Text, "/start LINK-"))
	case data.Channel == string(models.ChannelWhatsApp) && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(data.Text)), "LINK "):
		return linked(ctx, models.ChannelWhatsApp, data.From, strings.TrimSpace(strings.TrimSpace(data.Text)[5:]))
	}

	mediaID := ""
	if data.Channel == "whatsapp" && data.Kind == "audio" {
		mediaID = data.Content.Audio.ID
		if mediaID == "" {
			return web.NoContent()
		}
	}
	return receiveAssistantMessage(ctx, data.Channel, cmp.Or(data.ChatID, data.From), data.Text, mediaID, data.SenderID, channels.Reach)
}

func receiveAssistantMessage(ctx context.Context, channel, sender, text, mediaID, senderID, mediaProvider string) *web.Response {
	column := map[string]string{"telegram": "telegram_chat", "whatsapp": "whatsapp_phone"}[channel]
	if column == "" || sender == "" || (mediaID == "" && strings.TrimSpace(text) == "") {
		return web.NoContent()
	}
	user, err := model.Query[models.User]().WhereEq(column, sender).WhereNull("retired_at").First(ctx)
	if db.IsNotFound(err) {
		return web.NoContent()
	}
	if err != nil {
		return web.Fail(err)
	}
	if _, err := queue.Dispatch(ctx, agent.ChatJob{UserID: user.ID, Channel: channel, To: sender, Text: text, MediaID: mediaID, SenderID: senderID, MediaProvider: mediaProvider}); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func linked(ctx context.Context, channel models.Channel, address, code string) *web.Response {
	if address == "" {
		return web.NoContent()
	}
	ok, err := agent.LinkAddress(ctx, code, string(channel), address)
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		_ = agent.Respond(ctx, string(channel), address, "That link code has expired. Make a new one under Your account in the CRM.")
		return web.NoContent()
	}
	if err := agent.Respond(ctx, string(channel), address, "Linked. Ask me about your pipeline, or tell me what to change, such as: met Wanjiku at Acme, they want 40 units, call back Friday."); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

type LinkRequest struct {
	Channel string `json:"channel"`
}

func (f *LinkRequest) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Channel, rule.Required, rule.In("telegram", "whatsapp")))
}

func StoreLink(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	form, err := r.Validate[LinkRequest]()
	if err != nil {
		return web.Fail(err)
	}
	settings := services.From(r)
	bot, number := settings.AssistantTelegramBot(), channels.AssistantWhatsAppNumber(r)
	if form.Channel == "telegram" && bot == "" || form.Channel == "whatsapp" && number == "" {
		return web.Fail(lookups.Invalid("channel", "This server has no assistant number for that app yet."))
	}

	code, err := agent.NewLinkCode(r, user.ID, form.Channel)
	if err != nil {
		return web.Fail(err)
	}
	if form.Channel == "telegram" {
		return web.JSON(map[string]string{"code": code, "url": "https://t.me/" + strings.TrimPrefix(bot, "@") + "?start=LINK-" + code})
	}

	return web.JSON(map[string]string{"code": code, "url": "https://wa.me/" + strings.TrimPrefix(number, "+") + "?text=" + url.QueryEscape("LINK "+code), "number": number})
}

func DestroyLink(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	column := map[string]string{"telegram": "telegram_chat", "whatsapp": "whatsapp_phone"}[r.PathValue("channel")]
	if column == "" {
		return web.Abort(http.StatusNotFound)
	}
	if _, err := db.Exec(r, "UPDATE users SET "+column+" = NULL, updated_at = ? WHERE id = ?", date.Now(r), user.ID); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Unlinked.")

	return web.Back()
}
