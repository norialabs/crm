package agents

import (
	"context"
	"errors"

	"go.laravel.com/inertia"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	agent "app/agents"
	"app/ai"
	"app/handlers/assistant"
	"app/handlers/lookups"
	"app/models"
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
