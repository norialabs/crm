package actions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/model"

	"app/models"
	"app/notifications"
	"app/tenancy"
)

var (
	ErrInvalidPlan        = errors.New("choose a valid plan")
	ErrInvalidCycle       = errors.New("choose monthly or annual billing")
	ErrExtraSeatsNotAvail = errors.New("the Solo plan is fixed at 1 user; upgrade to Micro to add staff")
	ErrExtraSeatsTooLow   = errors.New("cannot lower seat limit below active members")
)

func RecordBillingEvent(
	ctx context.Context,
	workspaceID uuid.UUID,
	kind models.BillingEventKind,
	plan *models.Plan,
	cycle *models.BillingCycle,
	amountMinor int64,
	currency string,
	reference *string,
	note *string,
	actorID *uuid.UUID,
) error {
	if currency == "" {
		currency = "KES"
	}
	event := models.BillingEvent{
		WorkspaceID:  workspaceID,
		Kind:         kind,
		Plan:         plan,
		BillingCycle: cycle,
		AmountMinor:  max(amountMinor, 0),
		Currency:     currency,
		Reference:    trimPtr(reference),
		Note:         trimPtr(note),
		ActorID:      actorID,
		CreatedAt:    date.Now(ctx),
	}
	return model.Create(ctx, &event)
}

func trimPtr(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func ChangePlan(
	ctx context.Context,
	workspaceID, actorID uuid.UUID,
	plan models.Plan,
	cycle models.BillingCycle,
	immediate bool,
) (scheduled bool, err error) {
	if !slices.Contains(models.Plans, plan) {
		return false, ErrInvalidPlan
	}
	if !slices.Contains(models.BillingCycles, cycle) {
		return false, ErrInvalidCycle
	}

	err = tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}

		currentRank := models.PlanRank(workspace.Plan)
		targetRank := models.PlanRank(plan)
		spec := models.PlanSpecFor(plan)

		if plan == workspace.Plan && cycle == workspace.BillingCycle {
			if workspace.PendingPlan == nil {
				return nil
			}
			oldPending := *workspace.PendingPlan
			if err := model.Update(ctx, &workspace, db.Values{
				"pending_plan":          nil,
				"pending_billing_cycle": nil,
			}); err != nil {
				return err
			}
			note := "Canceled scheduled downgrade to " + models.PlanSpecFor(oldPending).Name + "."
			return RecordBillingEvent(ctx, workspaceID, models.BillingDowngradeCanceled, &oldPending, workspace.PendingBillingCycle, 0, "KES", nil, &note, &actorID)
		}

		if !immediate && workspace.SubscriptionStatus == models.SubscriptionActive && targetRank < currentRank {
			note := fmt.Sprintf("Downgrade to %s (%s) scheduled for next billing cycle.", spec.Name, cycle)
			if err := model.Update(ctx, &workspace, db.Values{
				"pending_plan":          plan,
				"pending_billing_cycle": cycle,
			}); err != nil {
				return err
			}
			scheduled = true
			return RecordBillingEvent(ctx, workspaceID, models.BillingDowngradeScheduled, &plan, &cycle, 0, "KES", nil, &note, &actorID)
		}

		values := db.Values{
			"plan":                  plan,
			"billing_cycle":         cycle,
			"pending_plan":          nil,
			"pending_billing_cycle": nil,
		}
		if !spec.AllowsExtraSeats {
			values["extra_seats"] = int32(0)
		}
		if targetRank > currentRank {
			values["settings"] = db.NewJSON(enableNewPlanModules(workspace, spec))
		}

		if err := model.Update(ctx, &workspace, values); err != nil {
			return err
		}

		note := fmt.Sprintf("Changed from %s to %s (%s).", workspace.PlanSpec().Name, spec.Name, cycle)
		return RecordBillingEvent(ctx, workspaceID, models.BillingPlanChanged, &plan, &cycle, 0, "KES", nil, &note, &actorID)
	})

	return scheduled, err
}

func CancelPendingPlan(ctx context.Context, workspaceID, actorID uuid.UUID) error {
	return tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		if workspace.PendingPlan == nil {
			return nil
		}
		oldPending := *workspace.PendingPlan
		if err := model.Update(ctx, &workspace, db.Values{
			"pending_plan":          nil,
			"pending_billing_cycle": nil,
		}); err != nil {
			return err
		}
		note := "Canceled scheduled downgrade to " + models.PlanSpecFor(oldPending).Name + "."
		return RecordBillingEvent(ctx, workspaceID, models.BillingDowngradeCanceled, &oldPending, workspace.PendingBillingCycle, 0, "KES", nil, &note, &actorID)
	})
}

func UpdateExtraSeats(ctx context.Context, workspaceID, actorID uuid.UUID, extraSeats int32) error {
	if extraSeats < 0 || extraSeats > 10000 {
		return errors.New("extra seats must be between 0 and 10,000")
	}

	return tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		spec := workspace.PlanSpec()
		if !spec.AllowsExtraSeats {
			return ErrExtraSeatsNotAvail
		}
		if spec.IncludedSeats > 0 {
			activeSeats, err := model.Query[models.Membership]().
				WhereEq("workspace_id", workspaceID).
				Scope(models.LiveMemberships).
				Count(ctx)
			if err != nil {
				return err
			}
			newLimit := spec.IncludedSeats + int(extraSeats)
			if activeSeats > newLimit {
				return fmt.Errorf("%w (%d active members, new limit %d)", ErrExtraSeatsTooLow, activeSeats, newLimit)
			}
		}

		if err := model.Update(ctx, &workspace, db.Values{"extra_seats": extraSeats}); err != nil {
			return err
		}
		plan := workspace.Plan
		cycle := workspace.BillingCycle
		note := fmt.Sprintf("Extra seats set to %d.", extraSeats)
		amount := int64(extraSeats) * spec.ExtraSeatMinor
		return RecordBillingEvent(ctx, workspaceID, models.BillingExtraSeatsUpdated, &plan, &cycle, amount, "KES", nil, &note, &actorID)
	})
}

func AddAITopUp(
	ctx context.Context,
	workspaceID uuid.UUID,
	actorID *uuid.UUID,
	packs int,
	reference, note string,
) (models.Workspace, error) {
	if packs <= 0 || packs > 100 {
		return models.Workspace{}, errors.New("choose between 1 and 100 top-up packs")
	}

	var updated models.Workspace
	err := tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}

		now := date.Now(ctx)
		credit := int64(packs) * models.TopUpCreditMinor
		price := int64(packs) * models.TopUpPriceMinor
		newTotal := workspace.ActiveTopUpMinor(now) + credit
		expiry := now.AddDate(1, 0, 0)
		if workspace.AITopUpExpiresAt != nil && workspace.AITopUpExpiresAt.After(expiry) {
			expiry = *workspace.AITopUpExpiresAt
		}

		if err := model.Update(ctx, &workspace, db.Values{
			"ai_topup_minor":      newTotal,
			"ai_topup_expires_at": expiry,
		}); err != nil {
			return err
		}
		updated = workspace

		msg := strings.TrimSpace(note)
		if msg == "" {
			msg = fmt.Sprintf("Added %d AI credit top-up pack(s) (+KES %d credit).", packs, credit)
		}
		plan := workspace.Plan
		cycle := workspace.BillingCycle
		return RecordBillingEvent(ctx, workspaceID, models.BillingTopUpAdded, &plan, &cycle, price, "KES", &reference, &msg, actorID)
	})
	return updated, err
}

type PlatformSubscriptionUpdate struct {
	Plan               models.Plan
	BillingCycle       models.BillingCycle
	SubscriptionStatus models.SubscriptionStatus
	ExtraSeats         int32
	PeriodDays         *int
	TrialDays          *int
	Reference          *string
	Note               *string
}

func UpdatePlatformSubscription(
	ctx context.Context,
	actor models.User,
	workspaceID uuid.UUID,
	input PlatformSubscriptionUpdate,
) error {
	if !slices.Contains(models.Plans, input.Plan) {
		return ErrInvalidPlan
	}
	if !slices.Contains(models.BillingCycles, input.BillingCycle) {
		return ErrInvalidCycle
	}
	if !slices.Contains(models.SubscriptionStatuses, input.SubscriptionStatus) {
		return errors.New("choose a valid subscription status")
	}

	spec := models.PlanSpecFor(input.Plan)
	extra := max(input.ExtraSeats, 0)
	if !spec.AllowsExtraSeats {
		extra = 0
	}

	err := tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}

		now := date.Now(ctx)
		values := db.Values{
			"plan":                  input.Plan,
			"billing_cycle":         input.BillingCycle,
			"subscription_status":   input.SubscriptionStatus,
			"extra_seats":           extra,
			"pending_plan":          nil,
			"pending_billing_cycle": nil,
		}

		if models.PlanRank(input.Plan) > models.PlanRank(workspace.Plan) {
			values["settings"] = db.NewJSON(enableNewPlanModules(workspace, spec))
		}

		kind := models.BillingPlatformUpdated
		var amount int64
		switch input.SubscriptionStatus {
		case models.SubscriptionActive:
			values["suspended_at"] = nil
			values["grace_ends_at"] = nil
			if input.PeriodDays != nil && *input.PeriodDays > 0 {
				end := now.AddDate(0, 0, *input.PeriodDays)
				values["current_period_ends_at"] = end
			} else if workspace.CurrentPeriodEndsAt == nil || !workspace.CurrentPeriodEndsAt.After(now) || workspace.SubscriptionStatus != models.SubscriptionActive {
				end := now.AddDate(0, 1, 0)
				if input.BillingCycle == models.BillingCycleAnnual {
					end = now.AddDate(1, 0, 0)
				}
				values["current_period_ends_at"] = end
			}
			if workspace.SubscriptionStatus != models.SubscriptionActive {
				kind = models.BillingActivated
			}
			amount = spec.MonthlyMinor + int64(extra)*spec.ExtraSeatMinor
			if input.BillingCycle == models.BillingCycleAnnual {
				if spec.AnnualTotalMinor > 0 {
					amount = spec.AnnualTotalMinor + int64(extra)*spec.ExtraSeatMinor*10
				} else {
					amount = (spec.MonthlyMinor + int64(extra)*spec.ExtraSeatMinor) * 10
				}
			}
		case models.SubscriptionTrial:
			values["suspended_at"] = nil
			values["grace_ends_at"] = nil
			days := models.TrialDays
			if input.TrialDays != nil && *input.TrialDays > 0 {
				days = *input.TrialDays
			}
			values["trial_ends_at"] = now.AddDate(0, 0, days)
		case models.SubscriptionGrace:
			values["suspended_at"] = nil
			values["grace_ends_at"] = now.AddDate(0, 0, models.BillingGraceDays)
			kind = models.BillingGraceEntered
		case models.SubscriptionSuspended:
			values["suspended_at"] = now
			kind = models.BillingSuspended
		}

		if err := model.Update(ctx, &workspace, values); err != nil {
			return err
		}

		note := ""
		if input.Note != nil {
			note = strings.TrimSpace(*input.Note)
		}
		if note == "" {
			note = fmt.Sprintf("Platform updated subscription to %s (%s, %s).", spec.Name, input.BillingCycle, input.SubscriptionStatus)
		}
		return RecordBillingEvent(ctx, workspaceID, kind, &input.Plan, &input.BillingCycle, amount, "KES", input.Reference, &note, &actor.ID)
	})
	if err != nil {
		return err
	}

	logPlatform(ctx, actor, "subscription", "workspace", workspaceID,
		"plan", input.Plan, "cycle", input.BillingCycle, "status", input.SubscriptionStatus, "extra_seats", extra)
	return nil
}

func enableNewPlanModules(workspace models.Workspace, newSpec models.PlanSpec) models.JSONObject {
	oldSpec := workspace.PlanSpec()
	settings := maps.Clone(workspace.Settings.V)
	if settings == nil {
		settings = models.JSONObject{}
	}
	current := map[string]any{}
	if existing, ok := settings["features"].(map[string]any); ok {
		current = maps.Clone(existing)
	}
	for _, mod := range models.Modules {
		if mod.Default && !oldSpec.AllowsModule(mod.Key) && newSpec.AllowsModule(mod.Key) {
			current[mod.Key] = true
		}
	}
	settings["features"] = current
	return settings
}

type LifecycleResult struct {
	GraceEntered int
	Suspended    int
}

func EnforceBillingLifecycle(ctx context.Context) error {
	_, err := EnforceBillingLifecycleNow(ctx)
	return err
}

func EnforceBillingLifecycleNow(ctx context.Context) (LifecycleResult, error) {
	ctx = tenancy.Without(ctx)
	now := date.Now(ctx)
	var result LifecycleResult

	expiredTrials, err := model.Query[models.Workspace]().
		WhereEq("subscription_status", models.SubscriptionTrial).
		WhereNotNull("trial_ends_at").
		WhereRaw("trial_ends_at <= ?", now).
		WhereNull("deletion_requested_at").
		WhereNull("suspended_at").
		Get(ctx)
	if err != nil {
		return result, err
	}
	for _, workspace := range expiredTrials {
		graceEnd := now.AddDate(0, 0, models.BillingGraceDays)
		err := tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
			if err := model.Update(ctx, &workspace, db.Values{
				"subscription_status": models.SubscriptionGrace,
				"grace_ends_at":       graceEnd,
			}); err != nil {
				return err
			}
			plan := workspace.Plan
			cycle := workspace.BillingCycle
			note := "14-day trial ended; 5-day grace period started."
			return RecordBillingEvent(ctx, workspace.ID, models.BillingGraceEntered, &plan, &cycle, 0, "KES", nil, &note, nil)
		})
		if err != nil {
			return result, err
		}
		notifications.Settle(ctx, notifications.BillingGraceEntered(ctx, workspace, "Your 14-day trial has ended.", graceEnd))
		result.GraceEntered++
	}

	expiredActive, err := model.Query[models.Workspace]().
		WhereEq("subscription_status", models.SubscriptionActive).
		WhereNotNull("current_period_ends_at").
		WhereRaw("current_period_ends_at <= ?", now).
		WhereNull("deletion_requested_at").
		WhereNull("suspended_at").
		Get(ctx)
	if err != nil {
		return result, err
	}
	for _, workspace := range expiredActive {
		graceEnd := now.AddDate(0, 0, models.BillingGraceDays)
		err := tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
			values := db.Values{
				"subscription_status": models.SubscriptionGrace,
				"grace_ends_at":       graceEnd,
			}
			plan := workspace.Plan
			cycle := workspace.BillingCycle
			appliedDowngrade := false
			if workspace.PendingPlan != nil {
				plan = *workspace.PendingPlan
				if workspace.PendingBillingCycle != nil {
					cycle = *workspace.PendingBillingCycle
				}
				spec := models.PlanSpecFor(plan)
				values["plan"] = plan
				values["billing_cycle"] = cycle
				values["pending_plan"] = nil
				values["pending_billing_cycle"] = nil
				if !spec.AllowsExtraSeats {
					values["extra_seats"] = int32(0)
				}
				appliedDowngrade = true
			}
			if err := model.Update(ctx, &workspace, values); err != nil {
				return err
			}
			if appliedDowngrade {
				changeNote := fmt.Sprintf("Scheduled downgrade to %s (%s) applied at end of billing period.", models.PlanSpecFor(plan).Name, cycle)
				if err := RecordBillingEvent(ctx, workspace.ID, models.BillingPlanChanged, &plan, &cycle, 0, "KES", nil, &changeNote, nil); err != nil {
					return err
				}
			}
			note := "Billing period ended; 5-day grace period started."
			return RecordBillingEvent(ctx, workspace.ID, models.BillingGraceEntered, &plan, &cycle, 0, "KES", nil, &note, nil)
		})
		if err != nil {
			return result, err
		}
		notifications.Settle(ctx, notifications.BillingGraceEntered(ctx, workspace, "Your billing period has ended.", graceEnd))
		result.GraceEntered++
	}

	expiredGrace, err := model.Query[models.Workspace]().
		WhereEq("subscription_status", models.SubscriptionGrace).
		WhereNotNull("grace_ends_at").
		WhereRaw("grace_ends_at <= ?", now).
		WhereNull("deletion_requested_at").
		WhereNull("suspended_at").
		Get(ctx)
	if err != nil {
		return result, err
	}
	for _, workspace := range expiredGrace {
		err := tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
			if err := model.Update(ctx, &workspace, db.Values{
				"subscription_status": models.SubscriptionSuspended,
				"suspended_at":        now,
			}); err != nil {
				return err
			}
			plan := workspace.Plan
			cycle := workspace.BillingCycle
			note := "Grace period ended; workspace suspended until payment."
			return RecordBillingEvent(ctx, workspace.ID, models.BillingSuspended, &plan, &cycle, 0, "KES", nil, &note, nil)
		})
		if err != nil {
			return result, err
		}
		notifications.Settle(ctx, notifications.BillingSuspended(ctx, workspace))
		result.Suspended++
	}

	return result, nil
}
