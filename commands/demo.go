package commands

import (
	"context"
	"strings"
	"time"
	"uuid"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/model"

	"app/actions"
	"app/ai"
	"app/models"
	"app/tenancy"
)

var demoProducts = []struct {
	name          string
	code          string
	priceMinor    int64
	billingPeriod models.BillingPeriod
}{
	{"Office printer, A3", "PRN-A3", 185_000, models.BillingOneOff},
	{"Business laptop", "LAP-B", 95_000, models.BillingOneOff},
	{"Managed print", "MPS", 12_000, models.BillingMonthly},
	{"Support plan", "SUPPORT", 60_000, models.BillingYearly},
	{"Installation and setup", "SETUP", 25_000, models.BillingOneOff},
	{"Staff training day", "TRAIN", 40_000, models.BillingOneOff},
}

var demoOrganizations = []struct {
	name, city, first, last string
}{
	{"Mwangaza Supermarkets", "Nairobi", "Grace", "Wambui"},
	{"Baraka Pharmacy Group", "Nakuru", "Peter", "Otieno"},
	{"Tumaini Academy", "Kiambu", "Esther", "Njeri"},
	{"Kijani Agrovet", "Eldoret", "Daniel", "Kiprop"},
	{"Umoja Sacco", "Machakos", "Faith", "Mutua"},
	{"Jua Kali Motors", "Thika", "Samuel", "Kamau"},
	{"Neema Clinics", "Kisumu", "Mercy", "Achieng"},
	{"Pwani Fresh Foods", "Mombasa", "Hassan", "Omar"},
}

type dealPlan struct {
	title        string
	organization int
	lines        [][2]int
	stage        int
	outcome      string
	daysAgo      int
}

var demoDeals = []dealPlan{
	{title: "Printers for 12 branches", organization: 0, lines: [][2]int{{0, 12}, {4, 1}}, stage: 4, outcome: "won", daysAgo: 150},
	{title: "Laptops for the pharmacists", organization: 1, lines: [][2]int{{1, 4}, {3, 4}}, stage: 3, outcome: "won", daysAgo: 110},
	{title: "Computer lab refresh", organization: 2, lines: [][2]int{{1, 30}, {4, 1}, {5, 2}}, stage: 4, outcome: "won", daysAgo: 70},
	{title: "Head office printers", organization: 3, lines: [][2]int{{0, 3}}, stage: 2, outcome: "lost", daysAgo: 60},
	{title: "Managed print for all branches", organization: 4, lines: [][2]int{{2, 8}, {4, 1}}, stage: 4, outcome: "won", daysAgo: 35},
	{title: "Workshop laptops", organization: 5, lines: [][2]int{{1, 2}}, stage: 3, outcome: "won", daysAgo: 12},
	{title: "Clinic front desk setup", organization: 6, lines: [][2]int{{1, 3}, {4, 1}}, stage: 1, outcome: "lost", daysAgo: 20},
	{title: "Warehouse printers and support", organization: 7, lines: [][2]int{{0, 6}, {3, 6}}, stage: 3, daysAgo: 26},
	{title: "Second campus lab", organization: 2, lines: [][2]int{{1, 25}}, stage: 2, daysAgo: 18},
	{title: "Support plan renewal", organization: 0, lines: [][2]int{{3, 12}}, stage: 2, daysAgo: 9},
	{title: "Branch laptops", organization: 4, lines: [][2]int{{1, 6}, {5, 1}}, stage: 1, daysAgo: 6},
	{title: "New branch fit-out", organization: 1, lines: [][2]int{{0, 1}, {1, 2}, {4, 1}}, stage: 0, daysAgo: 3},
	{title: "Staff training", organization: 3, lines: [][2]int{{5, 1}}, stage: 0, daysAgo: 2},
	{title: "Managed print, all clinics", organization: 6, lines: [][2]int{{2, 5}}, stage: 3, daysAgo: 40},
	{title: "Service centre laptops", organization: 5, lines: [][2]int{{1, 2}}, stage: 4, daysAgo: 15},
}

const (
	demoEmail         = "demo@noria.co.ke"
	demoPassword      = "Demo@2026!"
	demoWorkspaceName = "Savannah Office Supplies"
)

type DemoSeed struct{}

func (*DemoSeed) Name() string { return "demo:seed" }

func (*DemoSeed) Description() string {
	return "Build the demo workspace, or reset the demo passwords if it already exists"
}

func (*DemoSeed) Arguments() []laravel.Argument {
	return []laravel.Argument{{Name: "email", Description: "The demo owner's email address"}}
}

func (*DemoSeed) Run(ctx context.Context, c *console.Console) error {
	if config.From(ctx).App.Env == config.Production {
		c.Error("demo:seed does not run in production.")

		return nil
	}

	email := demoEmail
	if len(c.Args) > 0 {
		email = c.Args[0]
	}
	email = strings.ToLower(email)

	owner, err := demoAccount(ctx, "Demo Owner", email)
	if err != nil {
		return err
	}

	colleague, err := demoAccount(ctx, "Achieng Odhiambo", "achieng@noria.co.ke")
	if err != nil {
		return err
	}

	seated, err := tenancy.AsUser(ctx, owner.ID, func(ctx context.Context) (bool, error) {
		return model.Query[models.Membership]().
			Join("workspaces", "workspaces.id", "=", "memberships.workspace_id").
			WhereEq("memberships.user_id", owner.ID).
			WhereEq("workspaces.name", demoWorkspaceName).
			Exists(ctx)
	})
	if err != nil {
		return err
	}

	if seated {
		c.Infof("%s already has the demo workspace. Passwords reset to the demo password.", email)

		return nil
	}

	workspace, err := actions.CreateWorkspace(ctx, owner, demoWorkspaceName, "KES")
	if err != nil {
		return err
	}

	err = tenancy.Run(ctx, workspace.ID, func(ctx context.Context) error {
		membership := models.Membership{WorkspaceID: workspace.ID, UserID: colleague.ID, Role: models.RoleAdmin}
		if err := model.Create(ctx, &membership); err != nil {
			return err
		}

		if err := fillDemo(ctx, workspace.ID, owner, colleague); err != nil {
			return err
		}

		return actions.ScoreWorkspace(ctx, workspace.ID)
	})
	if err != nil {
		return err
	}
	if err := teachDemo(ctx, workspace.ID, owner); err != nil {
		return err
	}

	c.Successf("Demo workspace %s is ready. Sign in as %s.", workspace.Name, email)

	return nil
}

func demoAccount(ctx context.Context, name, email string) (models.User, error) {
	password, err := hash.Make(ctx, demoPassword)
	if err != nil {
		return models.User{}, err
	}

	user, err := model.Query[models.User]().WhereEq("email", email).First(ctx)
	if err == nil {
		return user, model.Update(ctx, &user, db.Values{"password": password})
	}
	if !db.IsNotFound(err) {
		return user, err
	}

	user = models.User{Name: name, Email: email, Password: &password, EmailVerifiedAt: new(date.Now(ctx))}

	return user, model.Create(ctx, &user)
}

func fillDemo(ctx context.Context, workspaceID uuid.UUID, owner, colleague models.User) error {
	now := date.Now(ctx)
	daysFromNow := func(days int) time.Time { return now.AddDate(0, 0, days) }

	stages, err := model.Query[models.PipelineStage]().
		WhereEq("workspace_id", workspaceID).
		OrderBy("position").
		OrderBy("id").
		Get(ctx)
	if err != nil {
		return err
	}

	for _, stage := range stages {
		if stage.Probability >= 50 {
			if err := model.Update(ctx, &stage, db.Values{"rot_days": int16(14)}); err != nil {
				return err
			}
		}
	}

	products := make([]models.Product, 0, len(demoProducts))
	for _, seed := range demoProducts {
		product := models.Product{
			WorkspaceID:   workspaceID,
			Name:          seed.name,
			Code:          seed.code,
			PriceMinor:    seed.priceMinor,
			Currency:      "KES",
			BillingPeriod: seed.billingPeriod,
		}
		if err := model.Create(ctx, &product); err != nil {
			return err
		}
		products = append(products, product)
	}

	tags := make([]models.Tag, 0, 3)
	for _, seed := range [][2]string{{"Key account", "blue"}, {"Renewal due", "amber"}, {"At risk", "red"}} {
		tag := models.Tag{WorkspaceID: workspaceID, Name: seed[0], Color: seed[1]}
		if err := model.Create(ctx, &tag); err != nil {
			return err
		}
		tags = append(tags, tag)
	}

	source := models.CustomField{WorkspaceID: workspaceID, Entity: models.EntityDeal, Key: "lead_source", Label: "Lead source", Kind: models.FieldChoice}
	if err := model.Create(ctx, &source); err != nil {
		return err
	}
	for position, label := range []string{"Referral", "Website", "Event", "Cold outreach"} {
		option := models.CustomFieldOption{WorkspaceID: workspaceID, CustomFieldID: source.ID, Label: label, Position: int32(position)}
		if err := model.Create(ctx, &option); err != nil {
			return err
		}
	}

	if err := demoAutomations(ctx, workspaceID, owner); err != nil {
		return err
	}

	organizations := make([]models.Organization, 0, len(demoOrganizations))
	for index, seed := range demoOrganizations {
		organizationOwner := owner.ID
		if index%3 == 0 {
			organizationOwner = colleague.ID
		}

		organization := models.Organization{
			WorkspaceID: workspaceID,
			Name:        seed.name,
			City:        new(seed.city),
			Country:     new("KE"),
			OwnerID:     &organizationOwner,
		}
		if err := model.Create(ctx, &organization); err != nil {
			return err
		}

		contact := models.Contact{
			WorkspaceID:    workspaceID,
			OrganizationID: &organization.ID,
			FirstName:      seed.first,
			LastName:       new(seed.last),
			JobTitle:       new("Operations lead"),
			Email:          new(strings.ToLower(seed.first) + "@example.com"),
			OwnerID:        &owner.ID,
		}
		if err := model.Create(ctx, &contact); err != nil {
			return err
		}

		organizations = append(organizations, organization)

		if index%4 == 0 {
			tagging := models.Tagging{WorkspaceID: workspaceID, TagID: tags[0].ID, OrganizationID: &organization.ID}
			if err := model.Create(ctx, &tagging); err != nil {
				return err
			}
		}
	}

	for index, plan := range demoDeals {
		openedAt := daysFromNow(-plan.daysAgo)
		stage := stages[min(plan.stage, len(stages)-1)]
		dealOwner := owner.ID
		if index%3 == 0 {
			dealOwner = colleague.ID
		}

		deal := models.Deal{
			WorkspaceID:     workspaceID,
			PipelineID:      stage.PipelineID,
			PipelineStageID: stage.ID,
			Title:           plan.title,
			OrganizationID:  &organizations[plan.organization].ID,
			OwnerID:         dealOwner,
			Currency:        "KES",
			ExpectedCloseOn: new(date.Of(daysFromNow(index%5*7 + 3))),
			StageEnteredAt:  openedAt,
			CreatedAt:       openedAt,
		}
		if err := model.Create(ctx, &deal); err != nil {
			return err
		}

		if err := actions.RecordOpening(ctx, deal, dealOwner); err != nil {
			return err
		}

		if index%3 == 1 {
			tagging := models.Tagging{WorkspaceID: workspaceID, TagID: tags[1+index%2].ID, DealID: &deal.ID}
			if err := model.Create(ctx, &tagging); err != nil {
				return err
			}
		}

		for _, line := range plan.lines {
			product := products[line[0]]
			dealProduct := models.DealProduct{
				WorkspaceID:    workspaceID,
				DealID:         deal.ID,
				ProductID:      product.ID,
				Quantity:       int32(line[1]),
				UnitPriceMinor: product.PriceMinor,
				Currency:       "KES",
			}
			if err := model.Create(ctx, &dealProduct); err != nil {
				return err
			}
		}

		deal, err := actions.SyncValue(ctx, deal)
		if err != nil {
			return err
		}

		closedAt := daysFromNow(-plan.daysAgo / 2)

		switch plan.outcome {
		case "won":
			won, err := actions.Win(ctx, deal, new("Relationship"), dealOwner)
			if err != nil {
				return err
			}
			if err := model.Update(ctx, &won, db.Values{"closed_at": closedAt}); err != nil {
				return err
			}
		case "lost":
			lost, err := actions.Lose(ctx, deal, new("Went with a competitor"), dealOwner)
			if err != nil {
				return err
			}
			if err := model.Update(ctx, &lost, db.Values{"closed_at": closedAt}); err != nil {
				return err
			}
		default:
			task := models.Activity{
				WorkspaceID:    workspaceID,
				Kind:           models.ActivityTask,
				Subject:        "Follow up on the proposal",
				DueAt:          new(daysFromNow(index%4 - 1)),
				AssigneeID:     &owner.ID,
				CreatorID:      owner.ID,
				DealID:         &deal.ID,
				OrganizationID: deal.OrganizationID,
			}
			if err := model.Create(ctx, &task); err != nil {
				return err
			}

			call := models.Activity{
				WorkspaceID:     workspaceID,
				Kind:            models.ActivityCall,
				Subject:         "Discovery call",
				Body:            new("Walked through their current process and where it hurts."),
				CallDirection:   new(models.CallOutbound),
				CallOutcome:     new(models.CallConnected),
				DurationSeconds: new(int32(25 * 60)),
				DueAt:           &openedAt,
				CompletedAt:     &openedAt,
				CreatorID:       dealOwner,
				DealID:          &deal.ID,
				OrganizationID:  deal.OrganizationID,
			}
			if err := model.Create(ctx, &call); err != nil {
				return err
			}
		}
	}

	return nil
}

func demoAutomations(ctx context.Context, workspaceID uuid.UUID, owner models.User) error {
	welcome := models.Sequence{WorkspaceID: workspaceID, Name: "New lead follow-up", Active: true, StopOnReply: true, CreatorID: owner.ID}
	if err := model.Create(ctx, &welcome); err != nil {
		return err
	}
	steps := []models.SequenceStep{
		{WaitDays: 0, Channel: "email", Subject: new("Thanks for your time"), Body: "Hi {{first_name}}, thanks for speaking with us. Here is what we covered."},
		{WaitDays: 3, Channel: "email", Subject: new("Any questions?"), Body: "Hi {{first_name}}, just checking whether anything is unclear."},
		{WaitDays: 7, Channel: "task", Body: "Call to see where they stand"},
	}
	for position, step := range steps {
		step.WorkspaceID, step.SequenceID, step.Position = workspaceID, welcome.ID, int32(position)
		if err := model.Create(ctx, &step); err != nil {
			return err
		}
	}

	plans := []struct {
		name    string
		trigger string
		action  models.AutomationAction
	}{
		{"Kick-off after a win", "deal.won", models.AutomationAction{Kind: "create_task", Subject: new("Kick-off call with the customer"), DueInDays: new(int32(2))}},
		{"Nudge the owner when a deal goes quiet", "deal.rotting", models.AutomationAction{Kind: "notify_owner", Body: new("This deal has had no activity for a while.")}},
	}
	for _, plan := range plans {
		automation := models.Automation{WorkspaceID: workspaceID, Name: plan.name, Trigger: plan.trigger, Active: true, CreatorID: owner.ID}
		if err := model.Create(ctx, &automation); err != nil {
			return err
		}
		action := plan.action
		action.WorkspaceID, action.AutomationID = workspaceID, automation.ID
		if err := model.Create(ctx, &action); err != nil {
			return err
		}
	}

	agents := []models.Agent{
		{Kind: models.AgentCapture, Name: "Capture", Cadence: models.CadenceDaily, Enabled: true, OwnerID: &owner.ID},
		{Kind: models.AgentBrief, Name: "Morning brief", Cadence: models.CadenceWeekdays, RunHour: 7, Enabled: true},
		{Kind: models.AgentHygiene, Name: "Data hygiene", Cadence: models.CadenceDaily, RunHour: 2, Enabled: true, OwnerID: &owner.ID},
	}
	for _, agent := range agents {
		agent.WorkspaceID, agent.Currency = workspaceID, "USD"
		if err := model.Create(ctx, &agent); err != nil {
			return err
		}
	}

	if _, err := db.Exec(ctx, "INSERT INTO exchange_rates (id, workspace_id, currency, minor_rate, created_at, updated_at) VALUES (?, ?, 'USD', 1.295, ?, ?)",
		uuid.NewV7(), workspaceID, date.Now(ctx), date.Now(ctx)); err != nil {
		return err
	}

	intro := "Tell us what your office needs, from printers and laptops to a full branch fit-out, and the right person on our team will get back to you."
	thanks := "We have your message and will be in touch within one working day."
	consent := "Send me occasional offers and new stock by email."
	contactForm := models.Form{WorkspaceID: workspaceID, Name: "Website contact", Token: "a1b2c3d4e5f6a7b8c9d0e1f2", Title: "Let's equip your office",
		Intro: &intro, Thanks: &thanks, ConsentText: &consent, OwnerID: &owner.ID}
	if err := model.Create(ctx, &contactForm); err != nil {
		return err
	}
	if err := actions.DefaultFormFields(ctx, workspaceID, contactForm.ID); err != nil {
		return err
	}
	staff := models.CustomField{WorkspaceID: workspaceID, Entity: models.EntityOrganization, Key: "staff_on_site", Label: "Staff on site", Kind: models.FieldChoice}
	if err := model.Create(ctx, &staff); err != nil {
		return err
	}
	for position, label := range []string{"1 to 10", "11 to 50", "51 to 200", "Over 200"} {
		option := models.CustomFieldOption{WorkspaceID: workspaceID, CustomFieldID: staff.ID, Label: label, Position: int32(position)}
		if err := model.Create(ctx, &option); err != nil {
			return err
		}
	}
	if _, err := db.Exec(ctx, "UPDATE form_fields SET position = 6 WHERE workspace_id = ? AND form_id = ? AND kind = 'message'", workspaceID, contactForm.ID); err != nil {
		return err
	}
	staffQuestion := models.FormField{WorkspaceID: workspaceID, FormID: contactForm.ID, Position: 5, Kind: models.FormCustom, CustomFieldID: &staff.ID,
		Label: "How many people work at your office?", CreatedAt: date.Now(ctx), UpdatedAt: date.Now(ctx)}
	if err := model.Create(ctx, &staffQuestion); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, "UPDATE workspaces SET brand_color = '#c2410c' WHERE id = ?", workspaceID); err != nil {
		return err
	}

	subject := "Your quote from {{workspace}}"
	templates := []models.MessageTemplate{
		{Name: "Quote follow-up", Channel: models.ChannelEmail, Subject: &subject,
			Body: "Hi {{first_name}},\n\nFollowing up on the quote for {{organization}}. Happy to adjust quantities or delivery dates.\n\n{{my_name}}"},
		{Name: "Delivery reminder", Channel: models.ChannelWhatsApp, Body: "Hi {{first_name}}, your order is out for delivery today. Reply here if anything changes."},
	}
	for _, template := range templates {
		template.WorkspaceID, template.CreatorID, template.Shared = workspaceID, owner.ID, true
		if err := model.Create(ctx, &template); err != nil {
			return err
		}
	}

	return nil
}

func teachDemo(ctx context.Context, workspaceID uuid.UUID, owner models.User) error {
	source, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.KnowledgeSource, error) {
		source := models.KnowledgeSource{WorkspaceID: workspaceID, Title: "Delivery and payment terms", Kind: "text", CreatorID: owner.ID}
		return source, model.Create(ctx, &source)
	})
	if err != nil {
		return err
	}

	return ai.Ingest(ctx, source, `Orders above Ksh 50,000 are delivered free within Nairobi. Upcountry delivery takes three working days and costs Ksh 1,500.

Invoices are due in 30 days. Schools and county offices may pay against an LPO. Prices hold for 14 days from the quote date.`)
}
