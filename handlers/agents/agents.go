package agents

import (
	"context"
	"errors"
	"math"
	"uuid"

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
	"app/handlers/assistant"
	"app/handlers/lookups"
	"app/models"
	"app/money"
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
	if errors.Is(err, agent.ErrDecided) {
		return web.Fail(lookups.Invalid("action", "This change was already dealt with."))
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
	models.AgentHygiene:  {"Data hygiene", "Finds duplicates, organizations to fill in from their websites, and deals nobody has touched.", models.CadenceDaily, 2},
	models.AgentFollowUp: {"Follow-up writer", "Writes the sequence steps marked for the assistant, per contact, and stops a sequence when someone replies.", models.CadenceDaily, 0},
}

type AgentForm struct {
	Kind           models.AgentKind `json:"kind"`
	Name           string           `json:"name"`
	Instructions   string           `json:"instructions"`
	OwnerID        *uuid.UUID       `json:"owner_id"`
	Cadence        models.Cadence   `json:"cadence"`
	RunHour        int16            `json:"run_hour"`
	RunWeekday     *int16           `json:"run_weekday"`
	AppliesChanges bool             `json:"applies_changes"`
	Enabled        bool             `json:"enabled"`
	Budget         *numeric.Decimal `json:"budget"`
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
		"agents":    views,
		"available": available,
		"runs":      found.runs,
		"members":   found.members,
		"cadences":  models.Cadences,
		"ai": map[string]any{
			"enabled": workspace.AIEnabled, "configured": ai.Configured(r), "spent": spent,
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
	if (form.Kind == models.AgentHygiene || form.Kind == models.AgentCapture) && form.OwnerID == nil {
		return nil, lookups.Invalid("owner_id", "Pick who the agent works for; its suggestions wait for them.")
	}

	values := db.Values{
		"name": form.Name, "instructions": form.Instructions, "owner_id": form.OwnerID, "cadence": form.Cadence,
		"run_hour": form.RunHour, "run_weekday": form.RunWeekday, "applies_changes": form.AppliesChanges,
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
