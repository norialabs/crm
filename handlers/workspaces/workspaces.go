package workspaces

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"
	"uuid"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/numeric"
	"go.laravel.com/storage"
	"go.laravel.com/urls"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/ai"
	"app/channels"
	"app/handlers/assistant"
	"app/handlers/lookups"
	"app/handlers/privacy"
	"app/models"
	"app/money"
	"app/notifications"
	"app/telegram"
	"app/tenancy"
)

type NewWorkspace struct {
	Name         string               `json:"name"`
	Currency     string               `json:"currency" transform:"uppercase"`
	Plan         *models.Plan         `json:"plan"`
	BillingCycle *models.BillingCycle `json:"billing_cycle"`
	Modules      *[]string            `json:"modules"`
}

func (f *NewWorkspace) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Currency, rule.Required, rule.In(money.Codes()...)),
		rule.Field(&f.Plan, rule.In(models.SelfServePlans...)),
		rule.Field(&f.BillingCycle, rule.In(models.BillingCycles...)),
	)
}

type HomeQuery struct {
	All bool `json:"all"`
}

type WorkspaceSettings struct {
	Name                string                                 `json:"name"`
	Timezone            string                                 `json:"timezone"`
	TelegramChat        *string                                `json:"telegram_chat"`
	TelegramDeals       validation.Sometimes[*string]          `json:"telegram_deals_topic"`
	TelegramPartners    validation.Sometimes[*string]          `json:"telegram_partners_topic"`
	TelegramCommissions validation.Sometimes[*string]          `json:"telegram_commissions_topic"`
	TelegramTeam        validation.Sometimes[*string]          `json:"telegram_team_topic"`
	TelegramAutomations validation.Sometimes[*string]          `json:"telegram_automations_topic"`
	TaxPercent          validation.Sometimes[*numeric.Decimal] `json:"tax_percent"`
	QuoteTerms          validation.Sometimes[*string]          `json:"quote_terms"`
	ApprovalPercent     validation.Sometimes[*numeric.Decimal] `json:"quote_approval_percent"`
}

func (f *WorkspaceSettings) topics() map[models.AlertTopic]validation.Sometimes[*string] {
	return map[models.AlertTopic]validation.Sometimes[*string]{
		models.AlertDeals:       f.TelegramDeals,
		models.AlertPartners:    f.TelegramPartners,
		models.AlertCommissions: f.TelegramCommissions,
		models.AlertTeam:        f.TelegramTeam,
		models.AlertAutomations: f.TelegramAutomations,
	}
}

func (f *WorkspaceSettings) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Timezone, rule.Required, rule.Timezone, rule.Max(64)),
		rule.Field(&f.TelegramChat, rule.Max(64), rule.Regex(`\A(-?[0-9]{5,20}|@[A-Za-z0-9_]{5,32})\z`)).Label("Telegram chat"),
		rule.Field(&f.TelegramDeals, rule.Max(512)).Label("Deals topic"),
		rule.Field(&f.TelegramPartners, rule.Max(512)).Label("Partners topic"),
		rule.Field(&f.TelegramCommissions, rule.Max(512)).Label("Commissions topic"),
		rule.Field(&f.TelegramTeam, rule.Max(512)).Label("Team topic"),
		rule.Field(&f.TelegramAutomations, rule.Max(512)).Label("Automations topic"),
		rule.Field(&f.TaxPercent, rule.Min(0), rule.Max(100)),
		rule.Field(&f.QuoteTerms, rule.Max(20000)),
		rule.Field(&f.ApprovalPercent, rule.Min(0), rule.Max(100)).Label("Approval above"),
	)
}

type MemberRole struct {
	Role models.Role `json:"role"`
}

func (f *MemberRole) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Role, rule.Required, rule.In(models.Roles...)),
	)
}

type NewInvitation struct {
	Email string      `json:"email" transform:"lowercase"`
	Role  models.Role `json:"role"`
}

func (f *NewInvitation) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(256)),
		rule.Field(&f.Role, rule.Required, rule.In(models.Roles...)),
	)
}

type Acceptance struct {
	Name     *string `json:"name"`
	SignedIn *bool   `json:"signed_in"`
}

func (f *Acceptance) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name,
			rule.Max(128),
			rule.When(f.SignedIn == nil, rule.Required.Message("The :attribute field is required when signed in is not present.")),
		),
	)
}

type workspaceChoice struct {
	ID        uuid.UUID   `json:"id"`
	Slug      string      `json:"slug"`
	Name      string      `json:"name"`
	Currency  string      `json:"currency"`
	Role      models.Role `json:"role"`
	PurgeOn   *time.Time  `json:"purge_on"`
	Suspended bool        `json:"suspended"`
}

type member struct {
	ID       uuid.UUID   `json:"id"`
	UserID   uuid.UUID   `json:"user_id"`
	Name     string      `json:"name"`
	Email    string      `json:"email"`
	Phone    *string     `json:"phone"`
	Avatar   *string     `json:"avatar"`
	Role     models.Role `json:"role"`
	JoinedAt time.Time   `json:"joined_at"`
}

func Index(r *web.Request) *web.Response {
	user := models.CurrentUser(r)

	query, err := r.Query[HomeQuery]()
	if err != nil {
		return web.Fail(err)
	}

	memberships, err := tenancy.AsUser(r, user.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("workspace").
			WhereEq("user_id", user.ID).
			Scope(models.LiveMemberships).
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	chosen, err := tenancy.Chosen(r, user.ID)
	if err != nil {
		return web.Fail(err)
	}

	open := memberships[:0:0]
	for _, membership := range memberships {
		if membership.Workspace.Available() {
			open = append(open, membership)
		}
	}

	if !query.All {
		for _, membership := range open {
			if len(open) == 1 || (chosen != nil && *chosen == membership.WorkspaceID) {
				if err := tenancy.SwitchTo(r, user.ID, membership.WorkspaceID); err != nil {
					return web.Fail(err)
				}
				return web.Redirect("/")
			}
		}
	}

	workspaces := make([]workspaceChoice, 0, len(memberships))
	for _, membership := range memberships {
		if membership.Workspace.Closing() && membership.Role != models.RoleOwner {
			continue
		}
		workspaces = append(workspaces, workspaceChoice{
			ID:        membership.WorkspaceID,
			Slug:      membership.Workspace.Slug,
			Name:      membership.Workspace.Name,
			Currency:  membership.Workspace.Currency,
			Role:      membership.Role,
			PurgeOn:   actions.PurgeOn(*membership.Workspace),
			Suspended: membership.Workspace.Suspended(),
		})
	}

	return inertia.Render("workspaces/Index", inertia.Props{
		"workspaces":   workspaces,
		"modules":      models.Modules,
		"plans":        models.SelfServePlanCatalog(),
		"default_plan": models.PlanMicro,
	})
}

func Store(r *web.Request) *web.Response {
	user := models.CurrentUser(r)

	form, err := r.Validate[NewWorkspace]()
	if err != nil {
		return web.Fail(err)
	}

	plan := models.PlanMicro
	if form.Plan != nil {
		plan = *form.Plan
	}
	cycle := models.BillingCycleMonthly
	if form.BillingCycle != nil {
		cycle = *form.BillingCycle
	}
	planSpec := models.PlanSpecFor(plan)

	var selectedFeatures models.WorkspaceFeatures
	if form.Modules != nil {
		selectedFeatures, err = models.FeaturesFromSelection(*form.Modules)
		if err != nil {
			return web.Fail(lookups.Invalid("modules", err.Error()))
		}
		for _, mod := range models.Modules {
			if selectedFeatures.Has(mod.Key) && !planSpec.AllowsModule(mod.Key) {
				needed := models.PlanSpecFor(models.LowestPlanForModule(mod.Key)).Name
				return web.Fail(lookups.Invalid("modules", fmt.Sprintf("%s requires the %s plan or higher.", mod.Label, needed)))
			}
		}
	}

	workspace, err := actions.CreateWorkspaceWithPlan(r, *user, form.Name, form.Currency, plan, cycle, models.SubscriptionTrial)
	if err != nil {
		return web.Fail(err)
	}

	if form.Modules != nil {
		err = tenancy.Run(r, workspace.ID, func(ctx context.Context) error {
			settings := maps.Clone(workspace.Settings.V)
			if settings == nil {
				settings = models.JSONObject{}
			}
			settings["features"] = selectedFeatures.Map()
			return model.Update(ctx, &workspace, db.Values{
				"partners_enabled": selectedFeatures.Has(models.ModulePartners),
				"settings":         db.NewJSON(settings),
			})
		})
		if err != nil {
			return web.Fail(err)
		}
	}

	notifications.Settle(r, notifications.Welcome(r, *user, workspace))

	if err := tenancy.SwitchTo(r, user.ID, workspace.ID); err != nil {
		return web.Fail(err)
	}

	return web.Redirect("/")
}

func Switch(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	id, err := lookups.RouteID(r, "workspace")
	if err != nil {
		return web.Fail(err)
	}

	if err := tenancy.SwitchTo(r, user.ID, id); err != nil {
		return web.Fail(unavailable(err))
	}

	return inertia.Location("/")
}

func Open(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	id, err := lookups.RouteID(r, "workspace")
	if err != nil {
		return web.Fail(err)
	}

	if err := tenancy.SwitchTo(r, user.ID, id); err != nil {
		return web.Fail(unavailable(err))
	}

	return web.Redirect(localPath(r.URL.Query().Get("to")))
}

func unavailable(err error) error {
	if errors.Is(err, tenancy.ErrClosing) || errors.Is(err, tenancy.ErrSuspended) {
		return &web.Error{Status: http.StatusNotFound, Err: err}
	}

	return err
}

func localPath(target string) string {
	if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.HasPrefix(target, "/\\") {
		return "/"
	}

	return target
}

func ShowSettings(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	var workspace models.Workspace
	var memberships []models.Membership
	var invitations []models.Invitation

	err = tenant.Scope(r, func(ctx context.Context) error {
		var err error

		if workspace, err = model.Find[models.Workspace](ctx, tenant.WorkspaceID); err != nil {
			return err
		}

		memberships, err = model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.LiveMemberships).
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return err
		}

		invitations, err = model.Query[models.Invitation]().
			With("inviter").
			WhereEq("workspace_id", tenant.WorkspaceID).
			Scope(models.PendingInvitations).
			OrderByDesc("created_at").
			OrderByDesc("id").
			Get(ctx)

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	members := make([]member, 0, len(memberships))
	for _, membership := range memberships {
		members = append(members, member{
			ID:       membership.ID,
			UserID:   membership.UserID,
			Name:     membership.User.Name,
			Email:    membership.User.Email,
			Phone:    membership.User.Phone,
			Avatar:   membership.User.AvatarPath,
			Role:     membership.Role,
			JoinedAt: membership.CreatedAt,
		})
	}
	if invitations == nil {
		invitations = []models.Invitation{}
	}

	usage, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]assistant.Usage, error) {
		return assistant.MonthUsage(ctx, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	requests, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.DataRequest, error) {
		return privacy.Requests(ctx, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	rates, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]Rate, error) {
		return Rates(ctx, tenant)
	})
	if err != nil {
		return web.Fail(err)
	}

	nativeChannels := map[string]any{}
	channelConnections := []map[string]any{}
	if tenant.Role.CanManageWorkspace() {
		baseURL := strings.TrimRight(config.From(r).App.URL, "/")
		for channel, prefix := range map[models.Channel]string{models.ChannelSMS: "/hooks/sms/noriasms/", models.ChannelWhatsApp: "/hooks/whatsapp/"} {
			connection, err := channels.Connection(r, tenant.WorkspaceID, channel)
			if err != nil && !db.IsNotFound(err) {
				return web.Fail(err)
			}
			nativeChannels[string(channel)] = map[string]any{
				"hook":      baseURL + prefix + workspace.ID.String(),
				"connected": err == nil, "enabled": connection.Enabled, "sender": connection.Sender,
				"business_account_id": connection.Credentials.Value["business_account_id"],
			}
		}
		rows, err := channels.AllConnections(r, tenant.WorkspaceID)
		if err != nil {
			return web.Fail(err)
		}
		for _, row := range rows {
			channelConnections = append(channelConnections, map[string]any{
				"id": row.ID, "channel": row.Channel, "provider": row.Provider, "name": row.Name,
				"sender": row.Sender, "is_default": row.IsDefault, "enabled": row.Enabled,
				"status": row.Status, "config": row.Config.V, "verified_at": row.VerifiedAt, "last_error": row.LastError,
			})
		}
	}
	spentKES, err := ai.MonthSpendKES(r, workspace, nil)
	if err != nil {
		return web.Fail(err)
	}
	now := date.Now(r)
	planBudget := workspace.TotalPlanAIBudgetMinor(now)
	topupMinor := workspace.ActiveTopUpMinor(now)

	return inertia.Render("settings/Workspace", inertia.Props{
		"rates":               rates,
		"currencies":          money.Codes(),
		"channel_connections": channelConnections,
		"privacy": map[string]any{
			"message_retention_days": workspace.MessageRetentionDays,
			"outreach_needs_consent": workspace.OutreachNeedsConsent,
			"requests":               requests,
		},
		"ai": map[string]any{
			"configured":        ai.Connected(r, workspace),
			"provider":          workspace.AIProvider,
			"providers":         ai.Providers(r, workspace),
			"enabled":           workspace.AIEnabled,
			"model":             workspace.AIModel,
			"quick_model":       workspace.AIQuickModel,
			"applies_changes":   workspace.AIAppliesChanges,
			"sends_messages":    workspace.AISendsMessages,
			"budget_minor":      workspace.AIBudgetMinor,
			"budget_currency":   workspace.AIBudgetCurrency,
			"plan_budget_minor": planBudget,
			"topup_minor":       topupMinor,
			"spent_kes":         spentKES,
			"using_own_key":     ai.UsingOwnKey(workspace),
			"models":            ai.CatalogFor(r, workspace, workspace.AIProvider),
			"usage":             usage,
		},
		"messaging": map[string]any{
			"native":           nativeChannels,
			"reach_hook":       config.From(r).App.URL + "/hooks/reach/" + workspace.ID.String(),
			"has_reach_secret": workspace.ReachSigningSecret != nil,
			"whatsapp_ready":   notifications.WhatsAppReady(r),
		},
		"workspace":    workspace,
		"modules":      models.Modules,
		"module_plans": models.ModulePlans(),
		"plan_spec":    workspace.PlanSpec(),
		"seat_limit":   workspace.SeatLimit(),
		"brand":        workspace.Brand(),
		"members":      members,
		"invitations":  invitations,
	})
}

func UpdateSettings(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[WorkspaceSettings]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		change := db.Values{
			"name":          form.Name,
			"timezone":      form.Timezone,
			"telegram_chat": form.TelegramChat,
			"quote_terms":   form.QuoteTerms,
		}
		chat := ""
		if form.TelegramChat != nil {
			chat = strings.TrimSpace(*form.TelegramChat)
		}
		for topic, field := range form.topics() {
			raw, sent := field.Get()
			switch {
			case !telegram.IsGroup(chat):
				change[topic.Column()] = nil
			case sent:
				value := ""
				if raw != nil {
					value = *raw
				}
				thread, err := telegram.TopicFrom(value, chat)
				if err != nil {
					return lookups.Invalid(topic.Column(), err.Error())
				}
				change[topic.Column()] = nil
				if thread > 0 {
					change[topic.Column()] = thread
				}
			}
		}
		if percent, sent := form.TaxPercent.Get(); sent && percent != nil {
			bps, ok := money.BpsFromPercent(*percent)
			if !ok {
				return lookups.Invalid("tax_percent", "Enter a tax rate between 0 and 100.")
			}
			change["tax_bps"] = bps
		}
		if percent, sent := form.ApprovalPercent.Get(); sent {
			change["quote_approval_bps"] = nil
			if percent != nil {
				if !workspace.PlanSpec().Capabilities.QuoteApprovals {
					return lookups.Invalid("quote_approval_percent", "Quote discount approvals require the Growth plan or higher.")
				}
				bps, ok := money.BpsFromPercent(*percent)
				if !ok {
					return lookups.Invalid("quote_approval_percent", "Enter a discount between 0 and 100.")
				}
				change["quote_approval_bps"] = bps
			}
		}

		return model.Update(ctx, &workspace, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Workspace settings saved.")

	return web.Back()
}

func StoreTelegramTest(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	workspace, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Workspace, error) {
		return model.Find[models.Workspace](ctx, tenant.WorkspaceID)
	})
	if err != nil {
		return web.Fail(err)
	}

	open := telegram.Button{Label: "Open pipeline", URL: urls.To(r, tenancy.Link(tenant.WorkspaceID, "/deals"))}
	if field, err := notifications.TelegramCheck(r, workspace, open); err != nil {
		return web.Fail(lookups.Invalid(field, err.Error()))
	}

	inertia.Flash(r, "toast", "Test messages sent to Telegram.")

	return web.Back()
}

func UpdateMember(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	memberID, err := pathID(r, "member")
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[MemberRole]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	if !tenant.Role.CanGrant(form.Role) {
		return web.Abort(http.StatusForbidden)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		member, err := findMember(ctx, tenant, memberID)
		if err != nil {
			return err
		}

		if !tenant.Role.CanGrant(member.Role) {
			return &web.Error{Status: http.StatusForbidden}
		}

		if member.Role == models.RoleOwner && form.Role != models.RoleOwner {
			owners, err := ownerCount(ctx, tenant)
			if err != nil {
				return err
			}
			if owners == 1 {
				return lookups.Invalid("role", "A workspace needs at least one owner.")
			}
		}

		return model.Update(ctx, &member, db.Values{"role": form.Role})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Role updated.")

	return web.Back()
}

func DestroyMember(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	memberID, err := pathID(r, "member")
	if err != nil {
		return web.Fail(err)
	}

	member, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Membership, error) {
		return findMember(ctx, tenant, memberID)
	})
	if err != nil {
		return web.Fail(err)
	}

	leaving := member.UserID == tenant.UserID

	if !leaving && !(tenant.Role.CanManageWorkspace() && tenant.Role.CanGrant(member.Role)) {
		return web.Abort(http.StatusForbidden)
	}

	if member.Role == models.RoleOwner {
		owners, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (int, error) {
			return ownerCount(ctx, tenant)
		})
		if err != nil {
			return web.Fail(err)
		}
		if owners == 1 {
			return web.Fail(lookups.Invalid("member", "A workspace needs at least one owner. Make someone else an owner first."))
		}
	}

	successor := tenant.UserID
	if leaving {
		successor, err = tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (uuid.UUID, error) {
			return anyOwnerExcept(ctx, tenant, member.UserID)
		})
		if err != nil {
			return web.Fail(err)
		}
	}

	if err := actions.RemoveMember(r, tenant.WorkspaceID, member, successor); err != nil {
		return web.Fail(err)
	}

	if leaving {
		return web.Redirect("/workspaces?all=1")
	}

	inertia.Flash(r, "toast", "Member removed. Their deals are now yours.")

	return web.Back()
}

func StoreInvitation(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[NewInvitation]()
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	if !tenant.Role.CanGrant(form.Role) {
		return web.Abort(http.StatusForbidden)
	}

	var invitation models.Invitation
	var token string

	err = tenant.Scope(r, func(ctx context.Context) error {
		seated, err := model.Query[models.Membership]().
			Join("users", "users.id", "=", "memberships.user_id").
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("users.email", form.Email).
			Scope(models.LiveMemberships).
			Exists(ctx)
		if err != nil {
			return err
		}

		if seated {
			return lookups.Invalid("email", "This person is already a member.")
		}

		workspace, err := model.Query[models.Workspace]().WhereEq("id", tenant.WorkspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		if limit := workspace.SeatLimit(); limit > 0 {
			activeSeats, err := model.Query[models.Membership]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				Scope(models.LiveMemberships).
				Count(ctx)
			if err != nil {
				return err
			}
			pendingCount, err := model.Query[models.Invitation]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereNe("email", form.Email).
				Scope(models.PendingInvitations).
				Count(ctx)
			if err != nil {
				return err
			}
			if activeSeats+pendingCount >= limit {
				spec := workspace.PlanSpec()
				if !spec.AllowsExtraSeats {
					return lookups.Invalid("email", "Your Solo plan is fixed at 1 user. Upgrade to Micro in Settings, Billing to invite your team.")
				}
				return lookups.Invalid("email", fmt.Sprintf("Your %s plan allows up to %d seat(s) including pending invitations. Add extra seats or upgrade in Settings, Billing.", spec.Name, limit))
			}
		}

		invitation, token, err = actions.Invite(ctx, tenant.WorkspaceID, tenant.UserID, form.Email, form.Role)

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inviter, err := model.Find[models.User](r, tenant.UserID)
	if err != nil {
		return web.Fail(err)
	}

	workspace, err := model.Find[models.Workspace](r, tenant.WorkspaceID)
	if err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.Invitation(r, invitation, token, inviter, workspace))

	inertia.Flash(r, "invitation_url", urls.To(r, "/invitations/"+token))
	inertia.Flash(r, "toast", "Invitation created for "+form.Email+".")

	return web.Back()
}

func DestroyInvitation(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}

	invitationID, err := pathID(r, "invitation")
	if err != nil {
		return web.Fail(err)
	}

	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		_, err := model.Query[models.Invitation]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("id", invitationID).
			WhereNull("deleted_at").
			Update(ctx, db.Values{"deleted_at": date.Now(ctx)})

		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Invitation revoked.")

	return web.Back()
}

func ShowInvitation(r *web.Request) *web.Response {
	token := r.PathValue("token")

	invitation, err := actions.FindInvitation(r, token)
	if err != nil {
		return web.Fail(err)
	}
	if invitation == nil {
		return web.Abort(http.StatusNotFound)
	}

	user := models.CurrentUser(r)

	var signedInAs *string
	if user == nil {
		r.Session().Put("url.intended", urls.To(r, "/invitations/"+token))
	} else {
		signedInAs = &user.Email
	}

	return inertia.Render("invitations/Accept", inertia.Props{
		"token":        token,
		"workspace":    invitation.Workspace.Name,
		"email":        invitation.Email,
		"role":         invitation.Role,
		"signed_in_as": signedInAs,
	})
}

func AcceptInvitation(r *web.Request) *web.Response {
	token := r.PathValue("token")

	form, err := r.Validate[Acceptance]()
	if err != nil {
		return web.Fail(err)
	}

	invitation, err := actions.FindInvitation(r, token)
	if err != nil {
		return web.Fail(err)
	}
	if invitation == nil {
		return web.Abort(http.StatusNotFound)
	}

	user, err := joiningUser(r, *invitation, form)
	if err != nil {
		return web.Fail(err)
	}

	workspaceID, role, inviterID := invitation.WorkspaceID, invitation.Role, invitation.InviterID

	seatErr := tenancy.Run(r, workspaceID, func(ctx context.Context) error {
		workspace, err := model.Query[models.Workspace]().WhereEq("id", workspaceID).LockForUpdate().First(ctx)
		if err != nil {
			return err
		}
		limit := workspace.SeatLimit()
		if limit <= 0 {
			return nil
		}
		alreadySeated, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", user.ID).
			Scope(models.LiveMemberships).
			Exists(ctx)
		if err != nil || alreadySeated {
			return err
		}
		activeSeats, err := model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			Scope(models.LiveMemberships).
			Count(ctx)
		if err != nil {
			return err
		}
		if activeSeats >= limit {
			return lookups.Invalid("signed_in", "This workspace has reached its plan seat limit. Ask an owner to add seats or upgrade.")
		}
		return nil
	})
	if seatErr != nil {
		return web.Fail(seatErr)
	}

	if err := actions.AcceptInvitation(r, *invitation, user); err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.MemberJoined(r, workspaceID, user, role, inviterID))

	if err := tenancy.SwitchTo(r, user.ID, workspaceID); err != nil {
		return web.Fail(err)
	}

	return web.Redirect("/")
}

func joiningUser(r *web.Request, invitation models.Invitation, form Acceptance) (models.User, error) {
	if user := models.CurrentUser(r); user != nil {
		if user.Email != invitation.Email {
			return models.User{}, lookups.Invalid("signed_in", "This invitation was sent to another address. Sign out and open the link again.")
		}

		return *user, nil
	}

	existing, err := model.Query[models.User]().WhereEq("email", invitation.Email).Exists(r)
	if err != nil {
		return models.User{}, err
	}
	if existing {
		return models.User{}, lookups.Invalid("signed_in", "You already have an account. Sign in, then open the link again.")
	}

	name := invitation.Email
	if form.Name != nil {
		name = *form.Name
	}

	now := date.Now(r)
	user := models.User{Name: name, Email: invitation.Email, EmailVerifiedAt: &now}
	if err := model.Create(r, &user); err != nil {
		return models.User{}, err
	}

	if err := auth.Login(r, &user, false); err != nil {
		return models.User{}, err
	}

	return user, nil
}

func pathID(r *web.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.UUID{}, &web.Error{Status: http.StatusNotFound}
	}

	return id, nil
}

func findMember(ctx context.Context, tenant tenancy.Tenant, id uuid.UUID) (models.Membership, error) {
	return model.Query[models.Membership]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("id", id).
		Scope(models.LiveMemberships).
		First(ctx)
}

func ownerCount(ctx context.Context, tenant tenancy.Tenant) (int, error) {
	return model.Query[models.Membership]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("role", models.RoleOwner).
		Scope(models.LiveMemberships).
		Count(ctx)
}

func anyOwnerExcept(ctx context.Context, tenant tenancy.Tenant, userID uuid.UUID) (uuid.UUID, error) {
	owner, err := model.Query[models.Membership]().
		WhereEq("workspace_id", tenant.WorkspaceID).
		WhereEq("role", models.RoleOwner).
		WhereNe("user_id", userID).
		Scope(models.LiveMemberships).
		OrderBy("created_at").
		OrderBy("id").
		Value[uuid.UUID](ctx, "user_id")
	if db.IsNotFound(err) {
		return owner, &web.Error{Status: http.StatusConflict}
	}

	return owner, err
}

type Deletion struct {
	Confirm string `json:"confirm"`
}

func (f *Deletion) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Confirm, rule.Required, rule.Max(128)).Label("workspace name"))
}

func Destroy(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if tenant.Role != models.RoleOwner {
		return web.Abort(http.StatusForbidden)
	}

	form, err := r.Validate[Deletion]()
	if err != nil {
		return web.Fail(err)
	}
	if strings.TrimSpace(form.Confirm) != tenant.Name {
		return web.Fail(lookups.Invalid("confirm", "Type the workspace name exactly as it appears."))
	}

	if err := actions.ScheduleWorkspaceDeletion(r, tenant.WorkspaceID); err != nil {
		return web.Fail(err)
	}

	workspace, err := model.Find[models.Workspace](r, tenant.WorkspaceID)
	if err != nil {
		return web.Fail(err)
	}
	notifications.Settle(r, notifications.WorkspaceClosing(r, workspace, *models.CurrentUser(r), *actions.PurgeOn(workspace)))

	inertia.Flash(r, "toast", tenant.Name+" will be deleted in "+fmt.Sprint(actions.WorkspaceGraceDays)+" days. Any owner can keep it until then.")

	return web.Redirect("/workspaces?all=1")
}

func Keep(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	workspaceID, err := pathID(r, "workspace")
	if err != nil {
		return web.Fail(err)
	}

	owner, err := tenancy.RunValue(r, workspaceID, func(ctx context.Context) (bool, error) {
		return model.Query[models.Membership]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("user_id", user.ID).
			WhereEq("role", models.RoleOwner).
			Scope(models.LiveMemberships).
			Exists(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}
	if !owner {
		return web.Abort(http.StatusNotFound)
	}

	if err := actions.KeepWorkspace(r, workspaceID); err != nil {
		return web.Fail(err)
	}
	if err := tenancy.SwitchTo(r, user.ID, workspaceID); err != nil {
		return web.Fail(unavailable(err))
	}

	inertia.Flash(r, "toast", "The workspace stays. Nothing was deleted.")

	return web.Redirect("/")
}

func HandOver(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if tenant.Role != models.RoleOwner {
		return web.Abort(http.StatusForbidden)
	}

	memberID, err := pathID(r, "member")
	if err != nil {
		return web.Fail(err)
	}

	successor, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (models.Membership, error) {
		return findMember(ctx, tenant, memberID)
	})
	if err != nil {
		return web.Fail(err)
	}
	if successor.UserID == tenant.UserID {
		return web.Fail(lookups.Invalid("member", "Pick someone else to hand the workspace to."))
	}

	if err := actions.HandOver(r, tenant.WorkspaceID, tenant.UserID, successor); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Ownership handed over. You are an admin now.")

	return web.Back()
}

type Features struct {
	Enabled  *[]string       `json:"enabled"`
	Features map[string]bool `json:"features"`
	Partners *bool           `json:"partners"`
}

func (f *Features) Rules() validation.Rules {
	return validation.For(f)
}

func UpdateFeatures(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}

	form, err := r.Validate[Features]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}

		features := workspace.Features()
		if form.Enabled != nil {
			features, err = models.FeaturesFromSelection(*form.Enabled)
			if err != nil {
				return lookups.Invalid("enabled", err.Error())
			}
		}

		changes := maps.Clone(form.Features)
		if form.Partners != nil {
			if changes == nil {
				changes = map[string]bool{}
			}
			changes[models.ModulePartners] = *form.Partners
		}
		if len(changes) > 0 {
			features, err = models.ApplyFeatureChanges(features, changes)
			if err != nil {
				return lookups.Invalid("features", err.Error())
			}
		}

		spec := workspace.PlanSpec()
		for _, mod := range models.Modules {
			if features.Has(mod.Key) && !spec.AllowsModule(mod.Key) {
				needed := models.PlanSpecFor(models.LowestPlanForModule(mod.Key)).Name
				return lookups.Invalid("features", fmt.Sprintf("%s requires the %s plan or higher. Upgrade in Settings, Billing.", mod.Label, needed))
			}
		}

		settings := maps.Clone(workspace.Settings.V)
		if settings == nil {
			settings = models.JSONObject{}
		}
		settings["features"] = features.Map()

		return model.Update(ctx, &workspace, db.Values{
			"partners_enabled": features.Has(models.ModulePartners),
			"settings":         db.NewJSON(settings),
		})
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Workspace modules updated. Turning a module off deletes nothing.")

	return web.Back()
}

type Rate struct {
	Currency string `json:"currency"`
	Rate     string `json:"rate"`
	Deals    int64  `json:"deals"`
}

func Rates(ctx context.Context, tenant tenancy.Tenant) ([]Rate, error) {
	rows, err := db.Select[struct {
		Currency  string          `json:"currency"`
		MinorRate numeric.Decimal `json:"minor_rate"`
		Deals     int64           `json:"deals"`
	}](ctx, `SELECT r.currency, r.minor_rate,
            (SELECT count(*) FROM deals d WHERE d.workspace_id = r.workspace_id AND d.currency = r.currency) AS deals
        FROM exchange_rates r WHERE r.workspace_id = ? ORDER BY r.currency`, tenant.WorkspaceID)
	if err != nil {
		return nil, err
	}

	rates := make([]Rate, 0, len(rows))
	for _, row := range rows {
		major := shift(row.MinorRate, money.Exponent(row.Currency)-money.Exponent(tenant.Currency)).Round(6)
		rates = append(rates, Rate{Currency: row.Currency, Rate: trimZeros(major.String()), Deals: row.Deals})
	}

	return rates, nil
}

func shift(value numeric.Decimal, places int) numeric.Decimal {
	factor := numeric.FromInt(1)
	for range max(places, -places) {
		factor = factor.Mul(numeric.FromInt(10))
	}
	if places >= 0 {
		return value.Mul(factor)
	}

	return value.Div(factor, 12)
}

func trimZeros(text string) string {
	if !strings.Contains(text, ".") {
		return text
	}

	return strings.TrimSuffix(strings.TrimRight(text, "0"), ".")
}

type RateForm struct {
	Currency string           `json:"currency" transform:"uppercase"`
	Rate     *numeric.Decimal `json:"rate"`
}

func (f *RateForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Currency, rule.Required, rule.In(money.Codes()...)),
		rule.Field(&f.Rate, rule.Required, rule.Min(0), rule.Max(1_000_000_000)).Label("Rate"),
	)
}

func UpdateRate(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	if !tenant.Capabilities.MultiCurrency {
		return web.Fail(lookups.Invalid("currency", "Multiple currencies require the Growth plan or higher."))
	}
	form, err := r.Validate[RateForm]()
	if err != nil {
		return web.Fail(err)
	}
	if form.Currency == tenant.Currency {
		return web.Fail(lookups.Invalid("currency", form.Currency+" is this workspace's own currency."))
	}
	if form.Rate.IsZero() {
		return web.Fail(lookups.Invalid("rate", "Enter a rate above zero."))
	}

	minor := shift(*form.Rate, money.Exponent(tenant.Currency)-money.Exponent(form.Currency))
	err = tenant.Scope(r, func(ctx context.Context) error {
		now := date.Now(ctx)
		if _, err := db.Exec(ctx, `INSERT INTO exchange_rates (id, workspace_id, currency, minor_rate, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
            ON CONFLICT (workspace_id, currency) DO UPDATE SET minor_rate = excluded.minor_rate, updated_at = excluded.updated_at`,
			uuid.NewV7(), tenant.WorkspaceID, form.Currency, minor, now, now); err != nil {
			return err
		}
		_, err := db.Exec(ctx, "UPDATE deals SET base_value_minor = deal_base_value(workspace_id, currency, value_minor) WHERE workspace_id = ? AND currency = ? AND status = 'open'",
			tenant.WorkspaceID, form.Currency)
		return err
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Rate for "+form.Currency+" saved. Open deals in it are re-totalled.")

	return web.Back()
}

func DestroyRate(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	currency := strings.ToUpper(r.PathValue("currency"))

	err = tenant.Scope(r, func(ctx context.Context) error {
		used, err := db.SelectOne[bool](ctx, "SELECT EXISTS (SELECT 1 FROM deals WHERE workspace_id = ? AND currency = ?)", tenant.WorkspaceID, currency)
		if err != nil {
			return err
		}
		if used {
			return lookups.Invalid("currency", "Deals are priced in "+currency+", so its rate has to stay.")
		}
		removed, err := db.Exec(ctx, "DELETE FROM exchange_rates WHERE workspace_id = ? AND currency = ?", tenant.WorkspaceID, currency)
		if err != nil {
			return err
		}
		if rows, _ := removed.RowsAffected(); rows == 0 {
			return &web.Error{Status: http.StatusNotFound}
		}
		return nil
	})
	if err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

type BrandForm struct {
	Color      *string     `json:"brand_color"`
	Logo       *web.Upload `json:"logo"`
	RemoveLogo bool        `json:"remove_logo"`
}

func (f *BrandForm) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Color, rule.Regex(`\A#[0-9a-fA-F]{6}\z`)).Label("Brand color"),
		rule.Field(&f.Logo, rule.Extensions("png", "jpg", "jpeg", "webp"), rule.Max(1024)).Label("Logo"),
	)
}

func UpdateBrand(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := tenant.RequireManager(); err != nil {
		return web.Fail(err)
	}
	form, err := r.Validate[BrandForm]()
	if err != nil {
		return web.Fail(err)
	}

	err = tenant.Scope(r, func(ctx context.Context) error {
		workspace, err := model.Find[models.Workspace](ctx, tenant.WorkspaceID)
		if err != nil {
			return err
		}
		change := db.Values{"brand_color": nil}
		if form.Color != nil {
			change["brand_color"] = strings.ToLower(*form.Color)
		}
		disk := storage.Use("public")
		if (form.Logo != nil || form.RemoveLogo) && workspace.LogoPath != nil {
			_ = disk.Delete(ctx, *workspace.LogoPath)
			change["logo_path"] = nil
		}
		if form.Logo != nil {
			stored, err := form.Logo.Store(ctx, disk, "crm/brand/"+tenant.WorkspaceID.String())
			if err != nil {
				return err
			}
			change["logo_path"] = stored
		}
		return model.Update(ctx, &workspace, change)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Brand saved. Your forms, quotes and portal use it now.")

	return web.Back()
}

func Logo(r *web.Request) *web.Response {
	id, err := uuid.Parse(r.PathValue("workspace"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}
	workspace, err := model.Find[models.Workspace](tenancy.Without(r), id)
	if err != nil || workspace.LogoPath == nil {
		return web.Abort(http.StatusNotFound)
	}

	return web.DiskFile(storage.Use("public"), *workspace.LogoPath).WithHeader("Cache-Control", "public, max-age=31536000, immutable")
}
