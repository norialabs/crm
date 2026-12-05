package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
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
	kinds := append([]models.AgentKind{models.AgentCustom}, models.BuiltInAgents...)
	fields := []validation.FieldRules{
		rule.Field(&f.Kind, rule.Required, rule.In(kinds...)),
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Instructions, rule.Max(8000)),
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
		agents  []models.Agent
		runs    []models.AgentRun
		members []lookups.Choice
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
		return loaded{agents: agents, runs: runs, members: members}, err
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
		"agents":         views,
		"available":      available,
		"runs":           found.runs,
		"members":        found.members,
		"cadences":       models.Cadences,
		"event_triggers": models.AgentEventTriggers,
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

	err = tenant.Scope(r, func(ctx context.Context) error {
		values, err := agentValues(ctx, tenant, form)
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
		values, err := agentValues(ctx, tenant, form)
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

func agentValues(ctx context.Context, tenant tenancy.Tenant, form AgentForm) (db.Values, error) {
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

	return values, nil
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

func receiveAssistantEvent(ctx context.Context, event assistantEvent) *web.Response {
	data := event.Data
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

	column := "whatsapp_phone"
	if data.Channel == "telegram" {
		column = "telegram_chat"
	} else if data.Channel != string(models.ChannelWhatsApp) {
		return web.NoContent()
	}
	sender := cmp.Or(data.ChatID, data.From)
	user, err := model.Query[models.User]().WhereEq(column, sender).WhereNull("retired_at").First(ctx)
	mediaID := ""
	if data.Channel == "whatsapp" && data.Kind == "audio" {
		mediaID = data.Content.Audio.ID
		if mediaID == "" {
			return web.NoContent()
		}
	}
	if db.IsNotFound(err) || (mediaID == "" && strings.TrimSpace(data.Text) == "") {
		return web.NoContent()
	}
	if err != nil {
		return web.Fail(err)
	}
	if _, err := queue.Dispatch(ctx, agent.ChatJob{UserID: user.ID, Channel: data.Channel, To: sender, Text: data.Text, MediaID: mediaID, SenderID: data.SenderID}); err != nil {
		return web.Fail(err)
	}

	return web.NoContent()
}

func linked(ctx context.Context, channel models.Channel, address, code string) *web.Response {
	userID, ok := agent.RedeemLinkCode(ctx, code, string(channel))
	if !ok || address == "" {
		_ = agent.Respond(ctx, string(channel), address, "That link code has expired. Make a new one under Your account in the CRM.")
		return web.NoContent()
	}

	column := "whatsapp_phone"
	if channel == "telegram" {
		column = "telegram_chat"
	}
	if _, err := db.Exec(ctx, "UPDATE users SET "+column+" = NULL, updated_at = ? WHERE "+column+" = ?", date.Now(ctx), address); err != nil {
		return web.Fail(err)
	}
	if _, err := db.Exec(ctx, "UPDATE users SET "+column+" = ?, updated_at = ? WHERE id = ?", address, date.Now(ctx), userID); err != nil {
		return web.Fail(err)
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
	settings := services.From(r).Reach
	if form.Channel == "telegram" && settings.TelegramBot == "" || form.Channel == "whatsapp" && settings.WhatsAppNumber == "" {
		return web.Fail(lookups.Invalid("channel", "This server has no assistant number for that app yet."))
	}

	code, err := agent.NewLinkCode(r, user.ID, form.Channel)
	if err != nil {
		return web.Fail(err)
	}
	if form.Channel == "telegram" {
		return web.JSON(map[string]string{"code": code, "url": "https://t.me/" + strings.TrimPrefix(settings.TelegramBot, "@") + "?start=LINK-" + code})
	}
	number := strings.TrimPrefix(settings.WhatsAppNumber, "+")

	return web.JSON(map[string]string{"code": code, "url": "https://wa.me/" + number + "?text=" + url.QueryEscape("LINK "+code), "number": settings.WhatsAppNumber})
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
