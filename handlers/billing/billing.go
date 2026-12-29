package billing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/handlers/lookups"
	"app/models"
	"app/tenancy"
)

type AddOn struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	Price string `json:"price"`
	Note  string `json:"note"`
}

var addOns = []AddOn{
	{
		Key:   "ai_topup",
		Name:  "AI Credit Top-Up",
		Price: "KES 1,000 per pack",
		Note:  "+KES 750 raw provider token credit (~1,200 - 1,500 fast replies). Valid within the active billing year. Unnecessary with a BYO AI key.",
	},
	{
		Key:   "quick_whatsapp_setup",
		Name:  "Quick WhatsApp Setup",
		Price: "KES 5,000 one-time",
		Note:  "Optional for Micro: connect 1 Meta WABA, upload up to 10 knowledge docs, tune and test the responder.",
	},
	{
		Key:   "full_sme_rollout",
		Name:  "Full SME Rollout",
		Price: "KES 20,000 - 35,000 one-time",
		Note:  "Optional for Growth / Scale: custom objects, pipelines, CSV migration, forms, playbooks, and team training.",
	},
	{
		Key:   "sms_email_bundles",
		Name:  "SMS and Email Credits",
		Price: "Pass-through from KES 100",
		Note:  "Workspace-funded bundles aligned with NoriaSMS and NoriaMail.",
	},
	{
		Key:   "sms_sender_id",
		Name:  "Dedicated SMS Sender ID",
		Price: "KES 7,500 + KES 7,000/extra network",
		Note:  "One-time registration fee matching NoriaSMS carrier onboarding.",
	},
}

func Show(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	var (
		workspace models.Workspace
		events    []models.BillingEvent
		usage     map[string]any
	)
	now := date.Now(r)

	err = tenant.Scope(r, func(ctx context.Context) error {
		var err error
		workspace, err = model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		seatsUsed, err := model.Query[models.Membership]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveMemberships).
			Count(ctx)
		if err != nil {
			return err
		}
		pendingInvites, err := model.Query[models.Invitation]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.PendingInvitations).
			Count(ctx)
		if err != nil {
			return err
		}
		waUsed, err := model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("channel", models.ChannelWhatsApp).
			Count(ctx)
		if err != nil {
			return err
		}
		pipelinesUsed, err := model.Query[models.Pipeline]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Count(ctx)
		if err != nil {
			return err
		}
		formsUsed, err := model.Query[models.Form]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveForms).
			Count(ctx)
		if err != nil {
			return err
		}
		kbUsed, err := model.Query[models.KnowledgeSource]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereNull("deleted_at").
			Count(ctx)
		if err != nil {
			return err
		}

		events, err = model.Query[models.BillingEvent]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Limit(50).
			Get(ctx)
		if err != nil {
			return err
		}
		if events == nil {
			events = []models.BillingEvent{}
		}

		spec := workspace.PlanSpec()
		usage = map[string]any{
			"seats_used":          seatsUsed,
			"pending_invitations": pendingInvites,
			"seat_limit":          workspace.SeatLimit(),
			"whatsapp_used":       waUsed,
			"whatsapp_limit":      spec.MaxWhatsAppNumbers,
			"pipelines_used":      pipelinesUsed,
			"pipelines_limit":     spec.MaxPipelines,
			"forms_used":          formsUsed,
			"forms_limit":         spec.MaxForms,
			"kb_used":             kbUsed,
			"kb_limit":            spec.MaxKBSources,
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	spentKES, err := ai.MonthSpendKES(r, workspace, nil)
	if err != nil {
		return web.Fail(err)
	}
	includedAI := workspace.IncludedAIBudgetMinor(now)
	topUpAI := workspace.ActiveTopUpMinor(now)
	totalAI := workspace.TotalPlanAIBudgetMinor(now)
	var repliesLeft *int
	if totalAI > 0 && !ai.UsingOwnKey(workspace) {
		remaining := max(float64(totalAI)-spentKES, 0)
		est := int(math.Floor(remaining / ai.EstimatedKESPerFastReply))
		repliesLeft = &est
	}
	usage["ai_spent_kes"] = spentKES
	usage["ai_included_minor"] = includedAI
	usage["ai_topup_minor"] = topUpAI
	usage["ai_topup_expires_at"] = workspace.AITopUpExpiresAt
	usage["ai_total_budget_minor"] = totalAI
	usage["ai_using_own_key"] = ai.UsingOwnKey(workspace)
	usage["ai_estimated_replies_left"] = repliesLeft

	return inertia.Render("settings/Billing", inertia.Props{
		"billing": map[string]any{
			"plan":                    workspace.Plan,
			"billing_cycle":           workspace.BillingCycle,
			"subscription_status":     workspace.SubscriptionStatus,
			"trial_ends_at":           workspace.TrialEndsAt,
			"current_period_ends_at":  workspace.CurrentPeriodEndsAt,
			"grace_ends_at":           workspace.GraceEndsAt,
			"extra_seats":             workspace.ExtraSeats,
			"pending_plan":            workspace.PendingPlan,
			"pending_billing_cycle":   workspace.PendingBillingCycle,
			"monthly_recurring_minor": workspace.MonthlyRecurringMinor(),
			"period_amount_minor":     workspace.BillingPeriodAmountMinor(),
			"trial_days":              models.TrialDays,
			"grace_days":              models.BillingGraceDays,
			"trial_ai_budget_minor":   models.TrialAIBudgetMinor,
		},
		"current_spec": workspace.PlanSpec(),
		"plans":        models.PlanCatalog,
		"usage":        usage,
		"addons":       addOns,
		"events":       events,
		"can_manage":   tenant.Role.CanManageWorkspace(),
	})
}

type PlanChangeForm struct {
	Plan         models.Plan         `json:"plan"`
	BillingCycle models.BillingCycle `json:"billing_cycle"`
}

func (f *PlanChangeForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Plan, rule.Required, rule.In(models.SelfServePlans...)),
		rule.Field(&f.BillingCycle, rule.Required, rule.In(models.BillingCycles...)),
	)
}

func UpdatePlan(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[PlanChangeForm]()
	if err != nil {
		return web.Fail(err)
	}

	scheduled, err := actions.ChangePlan(r, tenant.WorkspaceID, tenant.UserID, form.Plan, form.BillingCycle, false)
	if errors.Is(err, actions.ErrInvalidPlan) || errors.Is(err, actions.ErrInvalidCycle) {
		return web.Fail(lookups.Invalid("plan", err.Error()))
	}
	if err != nil {
		return web.Fail(err)
	}

	spec := models.PlanSpecFor(form.Plan)
	if scheduled {
		inertia.Flash(r, "toast", fmt.Sprintf("Downgrade to %s (%s) scheduled for your next billing cycle. Nothing is deleted.", spec.Name, form.BillingCycle))
	} else {
		inertia.Flash(r, "toast", fmt.Sprintf("Switched to %s (%s).", spec.Name, form.BillingCycle))
	}
	return web.Back()
}

func CancelPendingPlan(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	if err := actions.CancelPendingPlan(r, tenant.WorkspaceID, tenant.UserID); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", "Scheduled downgrade canceled.")
	return web.Back()
}

type ExtraSeatsForm struct {
	ExtraSeats int32 `json:"extra_seats"`
}

func (f *ExtraSeatsForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.ExtraSeats, rule.Min(0), rule.Max(10000)).Label("extra seats"),
	)
}

func UpdateExtraSeats(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[ExtraSeatsForm]()
	if err != nil {
		return web.Fail(err)
	}
	if err := actions.UpdateExtraSeats(r, tenant.WorkspaceID, tenant.UserID, form.ExtraSeats); err != nil {
		if errors.Is(err, actions.ErrExtraSeatsNotAvail) || errors.Is(err, actions.ErrExtraSeatsTooLow) {
			return web.Fail(lookups.Invalid("extra_seats", err.Error()))
		}
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", fmt.Sprintf("Extra seats updated to %d.", form.ExtraSeats))
	return web.Back()
}

var _ = uuid.Nil
