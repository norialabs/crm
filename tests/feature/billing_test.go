package feature_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/mails"
	"app/models"
	"app/notifications"
	"app/tests"
)

func TestPlanCatalogAndAnnualTenMonthPricing(t *testing.T) {
	want := map[models.Plan]struct {
		monthly, annualEff, annualTotal int64
		seats, wa, kb, pipelines, forms int
		aiMinor                         int64
	}{
		models.PlanSolo:   {1500, 1250, 15000, 1, 0, 5, 1, 1, 150},
		models.PlanMicro:  {4500, 3750, 45000, 3, 1, 25, 3, 5, 600},
		models.PlanGrowth: {11500, 9583, 115000, 10, 3, 100, -1, -1, 1800},
		models.PlanScale:  {27500, 22917, 275000, 25, 10, 500, -1, -1, 4500},
	}

	for plan, expect := range want {
		spec := models.PlanSpecFor(plan)
		if spec.MonthlyMinor != expect.monthly || spec.AnnualMonthlyMinor != expect.annualEff || spec.AnnualTotalMinor != expect.annualTotal {
			t.Errorf("%s pricing = (%d, %d, %d), want (%d, %d, %d)",
				plan, spec.MonthlyMinor, spec.AnnualMonthlyMinor, spec.AnnualTotalMinor,
				expect.monthly, expect.annualEff, expect.annualTotal)
		}
		if spec.IncludedSeats != expect.seats || spec.MaxWhatsAppNumbers != expect.wa || spec.MaxKBSources != expect.kb ||
			spec.MaxPipelines != expect.pipelines || spec.MaxForms != expect.forms || spec.IncludedAIMinor != expect.aiMinor {
			t.Errorf("%s limits mismatch: %+v", plan, spec)
		}

		ws := models.Workspace{Plan: plan, BillingCycle: models.BillingCycleAnnual, ExtraSeats: 2}
		if !spec.AllowsExtraSeats {
			ws.ExtraSeats = 0
		}
		wantAnnual := expect.annualTotal + int64(ws.ExtraSeats)*spec.ExtraSeatMinor*10
		if got := ws.BillingPeriodAmountMinor(); got != wantAnnual {
			t.Errorf("%s annual total with %d extra seats = %d, want %d", plan, ws.ExtraSeats, got, wantAnnual)
		}
	}
}

func TestSignupStartsFourteenDayTrialWithKESBudgetAndPlanModules(t *testing.T) {
	client := tests.New(t)

	client.WithoutRedirects().
		WithSession(map[string]any{"pending_sign_up": map[string]any{"email": "solo@example.com"}}).
		Post("/register", url.Values{
			"name":          {"Solo Owner"},
			"workspace":     {"Solo Studio"},
			"currency":      {"KES"},
			"plan":          {"solo"},
			"billing_cycle": {"annual"},
		}).
		AssertRedirect("/")

	ws, err := model.Query[models.Workspace]().WhereEq("slug", "solo-studio").First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if ws.Plan != models.PlanSolo || ws.BillingCycle != models.BillingCycleAnnual || ws.SubscriptionStatus != models.SubscriptionTrial {
		t.Fatalf("unexpected workspace billing: plan=%s cycle=%s status=%s", ws.Plan, ws.BillingCycle, ws.SubscriptionStatus)
	}
	if ws.AIBudgetCurrency != "KES" {
		t.Fatalf("ai_budget_currency = %q, want KES", ws.AIBudgetCurrency)
	}
	if ws.TrialEndsAt == nil || ws.IncludedAIBudgetMinor(client.Now()) != models.TrialAIBudgetMinor {
		t.Fatalf("trial_ends_at=%v includedAI=%d, want 14d trial with KES %d", ws.TrialEndsAt, ws.IncludedAIBudgetMinor(client.Now()), models.TrialAIBudgetMinor)
	}
	features := ws.Features()
	if !features.Has(models.ModuleDeals) || !features.Has(models.ModuleQuotes) || !features.Has(models.ModuleEmail) {
		t.Fatalf("solo should include deals/quotes/email: %+v", features)
	}
	if features.Has(models.ModuleWhatsApp) || features.Has(models.ModuleAutomations) || features.Has(models.ModulePartners) {
		t.Fatalf("solo must not enable whatsapp/automations/partners: %+v", features)
	}

	events := tests.Scoped(t, client, ws, func(ctx context.Context) ([]models.BillingEvent, error) {
		return model.Query[models.BillingEvent]().WhereEq("workspace_id", ws.ID).Get(ctx)
	})
	if len(events) != 1 || events[0].Kind != models.BillingTrialStarted {
		t.Fatalf("billing events = %+v, want 1 trial_started event", events)
	}
}

func TestSoloPlanEnforcesSeatsModulesLimitsAndCapabilities(t *testing.T) {
	client := tests.New(t)
	owner, ws := tests.OwnerWithWorkspace(t, client, "Solo Co")
	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET plan = 'solo', subscription_status = 'active', settings = '{}'::jsonb WHERE id = ?", ws.ID); err != nil {
		t.Fatal(err)
	}

	// Module toggle outside Solo fails.
	client.ActingAs(&owner).PutJSON("/features", map[string]any{"features": map[string]bool{"whatsapp": true}}).AssertInvalid("features")
	client.ActingAs(&owner).Get("/automations").AssertNotFound()

	// Seat limit: Solo is fixed at 1 user.
	client.ActingAs(&owner).PostJSON("/invitations", map[string]any{"email": "two@example.com", "role": "member"}).AssertInvalid("email")
	client.ActingAs(&owner).PutJSON("/settings/billing/seats", map[string]any{"extra_seats": 1}).AssertInvalid("extra_seats")

	// Pipeline limit: Solo allows 1 (default pipeline already exists).
	client.ActingAs(&owner).PostJSON("/pipelines", map[string]any{"name": "Second"}).AssertInvalid("name")

	// Lead form limit: Solo allows 1.
	formBody := map[string]any{
		"name": "First", "title": "Contact", "assignment": "fixed", "owner_id": owner.ID, "creates_deal": false, "active": true,
	}
	client.ActingAs(&owner).From("/settings/forms").PostJSON("/forms", formBody).AssertRedirectBack()
	formBody["name"] = "Second"
	client.ActingAs(&owner).From("/settings/forms").PostJSON("/forms", formBody).AssertInvalid("name")

	// KB limit: Solo allows 5.
	for i := range 5 {
		client.ActingAs(&owner).From("/settings/knowledge").PostJSON("/knowledge", map[string]any{
			"kind": "text", "title": "Doc " + string(rune('A'+i)), "text": "Content",
		}).AssertRedirectBack()
	}
	client.ActingAs(&owner).From("/settings/knowledge").PostJSON("/knowledge", map[string]any{
		"kind": "text", "title": "Doc F", "text": "Over limit",
	}).AssertInvalid("title")

	// WhatsApp Cloud API numbers disallowed on Solo.
	client.ActingAs(&owner).PostJSON("/messaging/connections", map[string]any{
		"channel": "whatsapp", "provider": "meta", "sender": "1234567890", "enabled": false,
	}).AssertInvalid("sender")

	// Capability gates.
	client.ActingAs(&owner).PutJSON("/visibility", map[string]any{"visibility": "own"}).AssertInvalid("visibility")
	client.ActingAs(&owner).PostJSON("/teams", map[string]any{"name": "Sales"}).AssertInvalid("name")
	client.ActingAs(&owner).PutJSON("/exchange-rates", map[string]any{"currency": "USD", "rate": "130"}).AssertInvalid("currency")
	client.ActingAs(&owner).PutJSON("/settings/workspace", map[string]any{
		"name": "Solo Co", "timezone": "Africa/Nairobi", "quote_approval_percent": "10",
	}).AssertInvalid("quote_approval_percent")
	client.ActingAs(&owner).PostJSON("/tokens", map[string]any{"name": "Script", "ability": "read"}).AssertInvalid("name")
	client.ActingAs(&owner).PostJSON("/webhooks", map[string]any{
		"url": "https://example.com/hook", "events": []string{"deal.created"},
	}).AssertInvalid("url")

	// Upgrade to Micro unlocks WhatsApp, SMS, Agents, Reports and extra seats, but still gates Growth/Scale.
	client.ActingAs(&owner).From("/settings/billing").PutJSON("/settings/billing/plan", map[string]any{"plan": "micro", "billing_cycle": "monthly"}).AssertRedirectBack()
	client.ActingAs(&owner).Get("/settings/billing").AssertOK().AssertInertia("settings/Billing").
		AssertProp("billing.plan", "micro")
	client.ActingAs(&owner).From("/settings/billing").PutJSON("/settings/billing/seats", map[string]any{"extra_seats": 1}).AssertRedirectBack()
	client.ActingAs(&owner).From("/settings/workspace").PostJSON("/invitations", map[string]any{"email": "two@example.com", "role": "member"}).AssertRedirectBack()
	client.ActingAs(&owner).From("/settings/agents").PostJSON("/agents", map[string]any{
		"kind": "custom", "name": "Custom Bot", "instructions": "Do things.", "owner_id": owner.ID, "cadence": "daily", "enabled": true,
	}).AssertInvalid("kind")
	client.ActingAs(&owner).From("/settings/access").PostJSON("/tokens", map[string]any{"name": "Script", "ability": "read"}).AssertInvalid("name")

	// Existing REST API tokens are blocked when workspace is below Scale.
	token := apiToken(t, client, ws, owner, models.AbilityRead)
	client.WithToken(token).GetJSON("/api/v1/me").AssertForbidden()

	// Upgrade to Scale unlocks REST API, webhooks, and partners.
	client.ActingAs(&owner).From("/settings/billing").PutJSON("/settings/billing/plan", map[string]any{"plan": "scale", "billing_cycle": "annual"}).AssertRedirectBack()
	client.WithToken(token).GetJSON("/api/v1/me").AssertOK()

	// Downgrade on active plan is scheduled (not immediate) and can be canceled.
	client.ActingAs(&owner).From("/settings/billing").PutJSON("/settings/billing/plan", map[string]any{"plan": "micro", "billing_cycle": "monthly"}).AssertRedirectBack()
	client.ActingAs(&owner).Get("/settings/billing").AssertOK().
		AssertProp("billing.plan", "scale").
		AssertProp("billing.pending_plan", "micro")
	client.ActingAs(&owner).From("/settings/billing").Delete("/settings/billing/plan").AssertRedirectBack()
	client.ActingAs(&owner).Get("/settings/billing").AssertOK().
		AssertProp("billing.pending_plan", nil)
}

func TestBillingLifecycleTransitionsAndPlatformManagement(t *testing.T) {
	client := tests.New(t)
	operator := platformOwner(t, client)
	owner, ws := tests.OwnerWithWorkspace(t, client, "Lifecycle Co")

	// Put workspace into trial that expires in 14 days.
	if err := actions.UpdatePlatformSubscription(client.Context(), operator, ws.ID, actions.PlatformSubscriptionUpdate{
		Plan:               models.PlanMicro,
		BillingCycle:       models.BillingCycleAnnual,
		SubscriptionStatus: models.SubscriptionTrial,
		TrialDays:          new(14),
	}); err != nil {
		t.Fatal(err)
	}

	// Before expiry: nothing changes.
	res, err := actions.EnforceBillingLifecycleNow(client.Context())
	if err != nil || res.GraceEntered != 0 || res.Suspended != 0 {
		t.Fatalf("unexpected early lifecycle run: %+v, %v", res, err)
	}

	// After 14 days: moves to grace (5 days).
	client.Travel(14*24*3600e9 + 1e9)
	res, err = actions.EnforceBillingLifecycleNow(client.Context())
	if err != nil || res.GraceEntered != 1 || res.Suspended != 0 {
		t.Fatalf("after trial end: %+v, %v", res, err)
	}
	afterGrace, _ := model.Find[models.Workspace](client.Context(), ws.ID)
	if afterGrace.SubscriptionStatus != models.SubscriptionGrace || afterGrace.SuspendedAt != nil {
		t.Fatalf("expected grace without suspension, got status=%s suspended=%v", afterGrace.SubscriptionStatus, afterGrace.SuspendedAt)
	}

	// After 5 more days: suspended.
	client.Travel(5*24*3600e9 + 1e9)
	res, err = actions.EnforceBillingLifecycleNow(client.Context())
	if err != nil || res.Suspended != 1 {
		t.Fatalf("after grace end: %+v, %v", res, err)
	}
	suspended, _ := model.Find[models.Workspace](client.Context(), ws.ID)
	if suspended.SubscriptionStatus != models.SubscriptionSuspended || suspended.SuspendedAt == nil {
		t.Fatalf("expected suspended, got status=%s suspended=%v", suspended.SubscriptionStatus, suspended.SuspendedAt)
	}

	// Platform owner activates via HTTP and grants 2 AI top-up packs.
	base := "/platform/workspaces/" + ws.ID.String()
	client.ActingAs(&operator).From("/platform/workspaces").PutJSON(base+"/subscription", map[string]any{
		"plan":                "growth",
		"billing_cycle":       "annual",
		"subscription_status": "active",
		"extra_seats":         2,
		"reference":           "MPESA-123",
	}).AssertRedirectBack()
	client.ActingAs(&operator).From("/platform/workspaces").PostJSON(base+"/topup", map[string]any{
		"packs":     2,
		"reference": "MPESA-TOPUP-1",
	}).AssertRedirectBack()

	restored, _ := model.Find[models.Workspace](client.Context(), ws.ID)
	if restored.SubscriptionStatus != models.SubscriptionActive || restored.SuspendedAt != nil || restored.Plan != models.PlanGrowth {
		t.Fatalf("expected active growth, got %+v", restored)
	}
	if restored.AITopUpMinor != 2*models.TopUpCreditMinor {
		t.Fatalf("ai_topup_minor = %d, want %d", restored.AITopUpMinor, 2*models.TopUpCreditMinor)
	}

	// Platform table exposes plan, seat_limit, and MRR (Growth annual 115000 + 2*1000*10 = 135000/yr => 11250/mo).
	client.ActingAs(&operator).Get("/platform/workspaces").AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Where("workspaces", func(list []any) bool {
				for _, item := range list {
					row := item.(map[string]any)
					if row["id"] == ws.ID.String() {
						return row["plan"] == "growth" && row["mrr_minor"] == float64(11250) && row["seat_limit"] == float64(12)
					}
				}
				return false
			})
		})

	// Member sees billing page.
	member := tests.MemberOf(t, client, ws, models.RoleMember)
	client.ActingAs(&member).Get("/settings/billing").AssertOK().AssertProp("can_manage", false)
	client.ActingAs(&member).PutJSON("/settings/billing/plan", map[string]any{"plan": "solo", "billing_cycle": "monthly"}).AssertForbidden()
	client.ActingAs(&owner).Get("/settings/billing").AssertOK().AssertProp("can_manage", true)
}

func TestAISpendCapEnforcesTrialPlanTopUpAndBYOKeyBypass(t *testing.T) {
	client, fake := withRouter(t)
	owner, ws := tests.OwnerWithWorkspace(t, client, "AI Cap Co")
	enableAI(t, client, ws)
	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET plan = 'solo', subscription_status = 'trial' WHERE id = ?", ws.ID); err != nil {
		t.Fatal(err)
	}

	// Record spend above the KES 200 trial cap (~$1.60 * 130 = KES 208).
	tests.Scoped(t, client, ws, func(ctx context.Context) (int, error) {
		_, err := db.Exec(ctx, `INSERT INTO ai_usage (workspace_id, user_id, feature, model, input_tokens, output_tokens, cost_usd, created_at)
			VALUES (?, ?, 'ask', 'deepseek/deepseek-v4.1-flash', 1000, 1000, 1.60, ?)`, ws.ID, owner.ID, client.Now())
		return 1, err
	})

	// Blocked on trial cap.
	client.ActingAs(&owner).PostJSON("/ask", map[string]any{"question": "Hi?"}).AssertInvalid("ai")
	if len(fake.requests) != 0 {
		t.Fatal("AI request reached provider despite trial KES 200 cap")
	}

	// Adding 1 AI credit top-up pack (+KES 750 -> total KES 950) unblocks AI.
	if _, err := actions.AddAITopUp(client.Context(), ws.ID, &owner.ID, 1, "REF-1", ""); err != nil {
		t.Fatal(err)
	}
	fake.replies = []any{fake.reply("All good.")}
	client.ActingAs(&owner).PostJSON("/ask", map[string]any{"question": "Hi?"}).AssertOK()

	// Exceeding total KES 950 blocks again.
	tests.Scoped(t, client, ws, func(ctx context.Context) (int, error) {
		_, err := db.Exec(ctx, `INSERT INTO ai_usage (workspace_id, user_id, feature, model, input_tokens, output_tokens, cost_usd, created_at)
			VALUES (?, ?, 'ask', 'deepseek/deepseek-v4.1-flash', 1000, 1000, 8.00, ?)`, ws.ID, owner.ID, client.Now())
		return 1, err
	})
	client.ActingAs(&owner).PostJSON("/ask", map[string]any{"question": "Again?"}).AssertInvalid("ai")

	// Connecting a BYO OpenRouter key bypasses the plan cap.
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/ai", map[string]any{"openrouter_key": "sk-or-byo-test"}).AssertRedirect("/settings/workspace")
	fake.replies = []any{fake.reply("BYO works.")}
	res := client.ActingAs(&owner).PostJSON("/ask", map[string]any{"question": "With BYO?"}).AssertOK()
	if !strings.Contains(res.Body, "BYO works.") {
		t.Fatalf("expected BYO reply in response body, got %s", res.Body)
	}
	if len(fake.keys) == 0 || fake.keys[len(fake.keys)-1] != "Bearer sk-or-byo-test" {
		t.Fatalf("OpenRouter was called with %v, want Bearer sk-or-byo-test", fake.keys)
	}
}

func TestBillingLifecycleSendsAlertsAppliesScheduledDowngradeAndNoOpsSamePlan(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	operator := platformOwner(t, client)
	owner, ws := tests.OwnerWithWorkspace(t, client, "Alerts Co")

	// Trial lifecycle: alerts sent on grace and suspension.
	if err := actions.UpdatePlatformSubscription(client.Context(), operator, ws.ID, actions.PlatformSubscriptionUpdate{
		Plan:               models.PlanMicro,
		BillingCycle:       models.BillingCycleMonthly,
		SubscriptionStatus: models.SubscriptionTrial,
		TrialDays:          new(14),
	}); err != nil {
		t.Fatal(err)
	}

	client.Travel(14*24*3600e9 + 1e9)
	res, err := actions.EnforceBillingLifecycleNow(client.Context())
	if err != nil || res.GraceEntered != 1 || res.Suspended != 0 {
		t.Fatalf("after trial end: %+v, %v", res, err)
	}

	notifs := tests.Scoped(t, client, ws, func(ctx context.Context) ([]models.Notification, error) {
		return model.Query[models.Notification]().WhereEq("workspace_id", ws.ID).WhereEq("kind", string(notifications.KindBillingAlert)).OrderBy("created_at").Get(ctx)
	})
	if len(notifs) != 1 || !strings.Contains(notifs[0].Title, "grace period") {
		t.Fatalf("trial grace notifications = %+v, want 1 grace period alert", notifs)
	}
	emails.AssertQueued(func(m mails.NoticeEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner.Email) && strings.Contains(email.Subject, "grace period")
	})

	client.Travel(5*24*3600e9 + 1e9)
	res, err = actions.EnforceBillingLifecycleNow(client.Context())
	if err != nil || res.Suspended != 1 {
		t.Fatalf("after trial grace end: %+v, %v", res, err)
	}
	notifs = tests.Scoped(t, client, ws, func(ctx context.Context) ([]models.Notification, error) {
		return model.Query[models.Notification]().WhereEq("workspace_id", ws.ID).WhereEq("kind", string(notifications.KindBillingAlert)).OrderBy("created_at").Get(ctx)
	})
	if len(notifs) != 2 || !strings.Contains(notifs[1].Title, "suspended") {
		t.Fatalf("suspension notifications = %+v, want grace + suspended", notifs)
	}
	emails.AssertQueued(func(m mails.NoticeEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner.Email) && strings.Contains(email.Subject, "suspended")
	})

	// Active workspace with scheduled downgrade and extra seats.
	owner2, ws2 := tests.OwnerWithWorkspace(t, client, "Downgrade Co")
	if err := actions.UpdatePlatformSubscription(client.Context(), operator, ws2.ID, actions.PlatformSubscriptionUpdate{
		Plan:               models.PlanGrowth,
		BillingCycle:       models.BillingCycleAnnual,
		SubscriptionStatus: models.SubscriptionActive,
		ExtraSeats:         2,
		PeriodDays:         new(30),
	}); err != nil {
		t.Fatal(err)
	}

	// Same plan and cycle with no pending downgrade is a no-op (no duplicate plan_changed event).
	beforeEvents := tests.Scoped(t, client, ws2, func(ctx context.Context) ([]models.BillingEvent, error) {
		return model.Query[models.BillingEvent]().WhereEq("workspace_id", ws2.ID).Get(ctx)
	})
	scheduled, err := actions.ChangePlan(client.Context(), ws2.ID, owner2.ID, models.PlanGrowth, models.BillingCycleAnnual, false)
	if err != nil || scheduled {
		t.Fatalf("same-plan ChangePlan = (%v, %v), want (false, nil)", scheduled, err)
	}
	afterEvents := tests.Scoped(t, client, ws2, func(ctx context.Context) ([]models.BillingEvent, error) {
		return model.Query[models.BillingEvent]().WhereEq("workspace_id", ws2.ID).Get(ctx)
	})
	if len(afterEvents) != len(beforeEvents) {
		t.Fatalf("same-plan ChangePlan added %d event(s), want 0", len(afterEvents)-len(beforeEvents))
	}

	// Schedule downgrade to Solo monthly.
	scheduled, err = actions.ChangePlan(client.Context(), ws2.ID, owner2.ID, models.PlanSolo, models.BillingCycleMonthly, false)
	if err != nil || !scheduled {
		t.Fatalf("downgrade ChangePlan = (%v, %v), want (true, nil)", scheduled, err)
	}

	// At period end: downgrade applies, extra_seats reset to 0, pending cleared, events & alert recorded.
	client.Travel(30*24*3600e9 + 1e9)
	res, err = actions.EnforceBillingLifecycleNow(client.Context())
	if err != nil || res.GraceEntered != 1 {
		t.Fatalf("after active period end: %+v, %v", res, err)
	}
	ws2After, err := model.Find[models.Workspace](client.Context(), ws2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ws2After.SubscriptionStatus != models.SubscriptionGrace ||
		ws2After.Plan != models.PlanSolo ||
		ws2After.BillingCycle != models.BillingCycleMonthly ||
		ws2After.PendingPlan != nil ||
		ws2After.PendingBillingCycle != nil ||
		ws2After.ExtraSeats != 0 {
		t.Fatalf("unexpected ws2 after lifecycle: %+v", ws2After)
	}
	events2 := tests.Scoped(t, client, ws2, func(ctx context.Context) ([]models.BillingEvent, error) {
		return model.Query[models.BillingEvent]().WhereEq("workspace_id", ws2.ID).OrderBy("created_at").OrderBy("id").Get(ctx)
	})
	var sawPlanChanged, sawGraceEntered bool
	for _, ev := range events2 {
		if ev.Kind == models.BillingPlanChanged && ev.Plan != nil && *ev.Plan == models.PlanSolo && ev.Note != nil && strings.Contains(*ev.Note, "Scheduled downgrade") {
			sawPlanChanged = true
		}
		if ev.Kind == models.BillingGraceEntered && ev.Plan != nil && *ev.Plan == models.PlanSolo {
			sawGraceEntered = true
		}
	}
	if !sawPlanChanged || !sawGraceEntered {
		t.Fatalf("expected plan_changed and grace_entered for solo, got %+v", events2)
	}
	notifs2 := tests.Scoped(t, client, ws2, func(ctx context.Context) ([]models.Notification, error) {
		return model.Query[models.Notification]().WhereEq("workspace_id", ws2.ID).WhereEq("kind", string(notifications.KindBillingAlert)).Get(ctx)
	})
	if len(notifs2) != 1 || !strings.Contains(notifs2[0].Title, "grace period") {
		t.Fatalf("active grace notifications = %+v, want 1 grace period alert", notifs2)
	}
	emails.AssertQueued(func(m mails.NoticeEmail, email mail.QueuedEmail) bool {
		return email.HasTo(owner2.Email) && strings.Contains(email.Subject, "grace period")
	})

	// Selecting current plan when a pending downgrade exists cancels the pending downgrade.
	owner3, ws3 := tests.OwnerWithWorkspace(t, client, "CancelPending Co")
	if err := actions.UpdatePlatformSubscription(client.Context(), operator, ws3.ID, actions.PlatformSubscriptionUpdate{
		Plan:               models.PlanGrowth,
		BillingCycle:       models.BillingCycleMonthly,
		SubscriptionStatus: models.SubscriptionActive,
	}); err != nil {
		t.Fatal(err)
	}
	if scheduled, err := actions.ChangePlan(client.Context(), ws3.ID, owner3.ID, models.PlanMicro, models.BillingCycleMonthly, false); err != nil || !scheduled {
		t.Fatalf("schedule downgrade failed: %v, %v", scheduled, err)
	}
	if scheduled, err := actions.ChangePlan(client.Context(), ws3.ID, owner3.ID, models.PlanGrowth, models.BillingCycleMonthly, false); err != nil || scheduled {
		t.Fatalf("cancel pending via ChangePlan = (%v, %v), want (false, nil)", scheduled, err)
	}
	ws3After, _ := model.Find[models.Workspace](client.Context(), ws3.ID)
	if ws3After.PendingPlan != nil || ws3After.PendingBillingCycle != nil {
		t.Fatalf("expected pending plan cleared, got %+v", ws3After)
	}
}
