package platform

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/lookups"
	"app/models"
	"app/notifications"
	"app/tenancy"
)

func Gate(r *web.Request, next web.Next) *web.Response {
	user := models.CurrentUser(r)
	if user == nil || !user.IsPlatformOwner() {
		return web.Abort(http.StatusNotFound)
	}

	return next(r)
}

type person struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Email string    `json:"email"`
}

type seat struct {
	MembershipID uuid.UUID   `json:"membership_id"`
	Person       person      `json:"person"`
	Role         models.Role `json:"role"`
}

type workspaceRow struct {
	ID                  uuid.UUID                 `json:"id"`
	Name                string                    `json:"name"`
	Slug                string                    `json:"slug"`
	Currency            string                    `json:"currency"`
	Status              string                    `json:"status"`
	Plan                models.Plan               `json:"plan"`
	BillingCycle        models.BillingCycle       `json:"billing_cycle"`
	SubscriptionStatus  models.SubscriptionStatus `json:"subscription_status"`
	TrialEndsAt         *time.Time                `json:"trial_ends_at"`
	CurrentPeriodEndsAt *time.Time                `json:"current_period_ends_at"`
	GraceEndsAt         *time.Time                `json:"grace_ends_at"`
	ExtraSeats          int32                     `json:"extra_seats"`
	SeatLimit           int                       `json:"seat_limit"`
	AITopUpMinor        int64                     `json:"ai_topup_minor"`
	PendingPlan         *models.Plan              `json:"pending_plan"`
	MRRMinor            int64                     `json:"mrr_minor"`
	SuspendedAt         *time.Time                `json:"suspended_at"`
	PurgeOn             *time.Time                `json:"purge_on"`
	Seats               []seat                    `json:"seats"`
	CreatedAt           time.Time                 `json:"created_at"`
}

type personRow struct {
	ID           uuid.UUID            `json:"id"`
	Name         string               `json:"name"`
	Email        string               `json:"email"`
	Phone        *string              `json:"phone"`
	Verified     bool                 `json:"verified"`
	TwoFactor    bool                 `json:"two_factor"`
	PlatformRole *models.PlatformRole `json:"platform_role"`
	Workspaces   []string             `json:"workspaces"`
	CreatedAt    time.Time            `json:"created_at"`
}

type totals struct {
	Workspaces int   `json:"workspaces"`
	Active     int   `json:"active"`
	Trial      int   `json:"trial"`
	Grace      int   `json:"grace"`
	Suspended  int   `json:"suspended"`
	Closing    int   `json:"closing"`
	People     int   `json:"people"`
	Seats      int   `json:"seats"`
	MRRMinor   int64 `json:"mrr_minor"`
}

func Workspaces(r *web.Request) *web.Response {
	rows, people, err := overview(r)
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("platform/Workspaces", inertia.Props{
		"workspaces": rows,
		"totals":     count(rows, people),
		"plans":      models.PlanCatalog,
	})
}

func People(r *web.Request) *web.Response {
	rows, people, err := overview(r)
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("platform/People", inertia.Props{"people": people, "totals": count(rows, people)})
}

func overview(r *web.Request) ([]workspaceRow, []personRow, error) {
	actor := models.CurrentUser(r)

	workspaces, err := model.Query[models.Workspace]().OrderByDesc("created_at").OrderBy("id").Get(r)
	if err != nil {
		return nil, nil, err
	}
	users, err := model.Query[models.User]().WhereNull("retired_at").OrderBy("name").OrderBy("id").Get(r)
	if err != nil {
		return nil, nil, err
	}
	memberships, err := tenancy.AsPlatform(r, actor.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().Scope(models.LiveMemberships).OrderBy("created_at").OrderBy("id").Get(ctx)
	})
	if err != nil {
		return nil, nil, err
	}

	byUser := make(map[uuid.UUID]models.User, len(users))
	for _, user := range users {
		byUser[user.ID] = user
	}
	names := make(map[uuid.UUID]string, len(workspaces))
	for _, workspace := range workspaces {
		names[workspace.ID] = workspace.Name
	}

	seats := map[uuid.UUID][]seat{}
	held := map[uuid.UUID][]string{}
	for _, membership := range memberships {
		user, ok := byUser[membership.UserID]
		if !ok {
			continue
		}
		seats[membership.WorkspaceID] = append(seats[membership.WorkspaceID], seat{
			MembershipID: membership.ID,
			Person:       person{ID: user.ID, Name: user.Name, Email: user.Email},
			Role:         membership.Role,
		})
		held[user.ID] = append(held[user.ID], names[membership.WorkspaceID])
	}

	rows := make([]workspaceRow, 0, len(workspaces))
	for _, workspace := range workspaces {
		occupied := seats[workspace.ID]
		if occupied == nil {
			occupied = []seat{}
		}
		slices.SortStableFunc(occupied, func(a, b seat) int {
			return cmp.Compare(rank(a.Role), rank(b.Role))
		})
		rows = append(rows, workspaceRow{
			ID:                  workspace.ID,
			Name:                workspace.Name,
			Slug:                workspace.Slug,
			Currency:            workspace.Currency,
			Status:              status(workspace),
			Plan:                workspace.PlanSpec().Key,
			BillingCycle:        workspace.BillingCycle,
			SubscriptionStatus:  workspace.SubscriptionStatus,
			TrialEndsAt:         workspace.TrialEndsAt,
			CurrentPeriodEndsAt: workspace.CurrentPeriodEndsAt,
			GraceEndsAt:         workspace.GraceEndsAt,
			ExtraSeats:          workspace.ExtraSeats,
			SeatLimit:           workspace.SeatLimit(),
			AITopUpMinor:        workspace.AITopUpMinor,
			PendingPlan:         workspace.PendingPlan,
			MRRMinor:            workspace.MonthlyRecurringMinor(),
			SuspendedAt:         workspace.SuspendedAt,
			PurgeOn:             actions.PurgeOn(workspace),
			Seats:               occupied,
			CreatedAt:           workspace.CreatedAt,
		})
	}

	people := make([]personRow, 0, len(users))
	for _, user := range users {
		workspacesHeld := held[user.ID]
		if workspacesHeld == nil {
			workspacesHeld = []string{}
		}
		slices.SortFunc(workspacesHeld, func(a, b string) int { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) })
		people = append(people, personRow{
			ID:           user.ID,
			Name:         user.Name,
			Email:        user.Email,
			Phone:        user.Phone,
			Verified:     user.EmailVerifiedAt != nil,
			TwoFactor:    user.HasTwoFactor(),
			PlatformRole: user.PlatformRole,
			Workspaces:   workspacesHeld,
			CreatedAt:    user.CreatedAt,
		})
	}

	return rows, people, nil
}

func status(workspace models.Workspace) string {
	switch {
	case workspace.Closing():
		return "closing"
	case workspace.Suspended():
		return "suspended"
	}

	return "active"
}

func rank(role models.Role) int {
	return slices.Index(models.Roles, role)
}

func count(rows []workspaceRow, people []personRow) totals {
	result := totals{Workspaces: len(rows), People: len(people)}
	for _, row := range rows {
		result.Seats += len(row.Seats)
		switch row.Status {
		case "closing":
			result.Closing++
		case "suspended":
			result.Suspended++
		default:
			result.Active++
		}
		if row.Status != "closing" && row.Status != "suspended" {
			switch row.SubscriptionStatus {
			case models.SubscriptionTrial:
				result.Trial++
			case models.SubscriptionGrace:
				result.Grace++
			case models.SubscriptionActive:
				result.MRRMinor += row.MRRMinor
			}
		}
	}

	return result
}

func StoreSuspension(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.SuspendWorkspace(r, *models.CurrentUser(r), workspace.ID); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", workspace.Name+" is suspended. Its people are signed out of it until you restore it.")

	return web.Back()
}

func DestroySuspension(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.RestoreWorkspace(r, *models.CurrentUser(r), workspace.ID); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", workspace.Name+" is restored.")

	return web.Back()
}

type Deletion struct {
	Confirm string `json:"confirm"`
}

func (f *Deletion) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Confirm, rule.Required, rule.Max(128)).Label("workspace name"))
}

func StoreDeletion(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Deletion]()
	if err != nil {
		return web.Fail(err)
	}
	if strings.TrimSpace(form.Confirm) != workspace.Name {
		return web.Fail(lookups.Invalid("confirm", "Type the workspace name exactly as it appears."))
	}

	if err := actions.ScheduleWorkspaceDeletion(r, workspace.ID); err != nil {
		return web.Fail(err)
	}
	workspace, err = model.Find[models.Workspace](r, workspace.ID)
	if err != nil {
		return web.Fail(err)
	}
	notifications.Settle(r, notifications.WorkspaceClosing(r, workspace, *models.CurrentUser(r), *actions.PurgeOn(workspace)))
	inertia.Flash(r, "toast", fmt.Sprintf("%s will be deleted in %d days. Its owners were told and can keep it until then.", workspace.Name, actions.WorkspaceGraceDays))

	return web.Back()
}

func DestroyDeletion(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}

	if err := actions.KeepWorkspace(r, workspace.ID); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", workspace.Name+" stays. Nothing was deleted.")

	return web.Back()
}

type NewOwner struct {
	MembershipID uuid.UUID `json:"membership_id"`
}

func (f *NewOwner) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.MembershipID, rule.Required).Label("member"))
}

func StoreOwner(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewOwner]()
	if err != nil {
		return web.Fail(err)
	}

	_, err = actions.MakeOwner(r, *models.CurrentUser(r), workspace.ID, form.MembershipID)
	if db.IsNotFound(err) {
		return web.Fail(lookups.Invalid("membership_id", "Pick someone who is a member of this workspace."))
	}
	if err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", "They now own "+workspace.Name+".")

	return web.Back()
}

type Role struct {
	Role *models.PlatformRole `json:"role"`
}

func (f *Role) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Role, rule.In(models.PlatformRoles...)).Label("platform role"))
}

func UpdateRole(r *web.Request) *web.Response {
	id, err := lookups.RouteID(r, "user")
	if err != nil {
		return web.Fail(err)
	}
	user, err := model.Find[models.User](r, id)
	if err != nil || user.RetiredAt != nil {
		return web.Abort(http.StatusNotFound)
	}

	form, err := r.Validate[Role]()
	if err != nil {
		return web.Fail(err)
	}

	err = actions.SetPlatformRole(r, *models.CurrentUser(r), user, form.Role)
	if errors.Is(err, actions.ErrLastPlatformOwner) {
		return web.Fail(lookups.Invalid("role", "The platform needs at least one owner. Make someone else an owner first."))
	}
	if errors.Is(err, actions.ErrUnverifiedOwner) {
		return web.Fail(lookups.Invalid("role", user.Name+" has not verified their email yet."))
	}
	if err != nil {
		return web.Fail(err)
	}

	if form.Role == nil {
		inertia.Flash(r, "toast", user.Name+" is no longer a platform owner.")
	} else {
		inertia.Flash(r, "toast", user.Name+" is now a platform owner.")
	}

	return web.Back()
}

type SubscriptionForm struct {
	Plan               models.Plan               `json:"plan"`
	BillingCycle       models.BillingCycle       `json:"billing_cycle"`
	SubscriptionStatus models.SubscriptionStatus `json:"subscription_status"`
	ExtraSeats         int32                     `json:"extra_seats"`
	PeriodDays         *int                      `json:"period_days"`
	TrialDays          *int                      `json:"trial_days"`
	Reference          *string                   `json:"reference"`
	Note               *string                   `json:"note"`
}

func (f *SubscriptionForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Plan, rule.Required, rule.In(models.Plans...)),
		rule.Field(&f.BillingCycle, rule.Required, rule.In(models.BillingCycles...)),
		rule.Field(&f.SubscriptionStatus, rule.Required, rule.In(models.SubscriptionStatuses...)),
		rule.Field(&f.ExtraSeats, rule.Min(0), rule.Max(10000)),
		rule.Field(&f.PeriodDays, rule.Min(1), rule.Max(3650)),
		rule.Field(&f.TrialDays, rule.Min(1), rule.Max(365)),
		rule.Field(&f.Reference, rule.Max(128)),
		rule.Field(&f.Note, rule.Max(1024)),
	)
}

func UpdateSubscription(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[SubscriptionForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = actions.UpdatePlatformSubscription(r, *models.CurrentUser(r), workspace.ID, actions.PlatformSubscriptionUpdate{
		Plan:               form.Plan,
		BillingCycle:       form.BillingCycle,
		SubscriptionStatus: form.SubscriptionStatus,
		ExtraSeats:         form.ExtraSeats,
		PeriodDays:         form.PeriodDays,
		TrialDays:          form.TrialDays,
		Reference:          form.Reference,
		Note:               form.Note,
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", workspace.Name+" subscription updated.")
	return web.Back()
}

type TopUpForm struct {
	Packs     int    `json:"packs"`
	Reference string `json:"reference"`
	Note      string `json:"note"`
}

func (f *TopUpForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Packs, rule.Required, rule.Min(1), rule.Max(100)),
		rule.Field(&f.Reference, rule.Max(128)),
		rule.Field(&f.Note, rule.Max(1024)),
	)
}

func StoreTopUp(r *web.Request) *web.Response {
	workspace, err := routeWorkspace(r)
	if err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[TopUpForm]()
	if err != nil {
		return web.Fail(err)
	}
	actor := *models.CurrentUser(r)
	if _, err := actions.AddAITopUp(r, workspace.ID, &actor.ID, form.Packs, form.Reference, form.Note); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", fmt.Sprintf("Added %d AI top-up pack(s) to %s.", form.Packs, workspace.Name))
	return web.Back()
}

func routeWorkspace(r *web.Request) (models.Workspace, error) {
	id, err := lookups.RouteID(r, "workspace")
	if err != nil {
		return models.Workspace{}, err
	}

	workspace, err := model.Find[models.Workspace](r, id)
	if err != nil {
		return workspace, &web.Error{Status: http.StatusNotFound, Err: err}
	}

	return workspace, nil
}
