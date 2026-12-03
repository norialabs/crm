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
	"app/models"
	"app/tenancy"
)

var demoProducts = []struct {
	name          string
	code          string
	priceMinor    int64
	billingPeriod models.BillingPeriod
}{
	{"NoriaPOS", "POS", 250_000, models.BillingMonthly},
	{"NoriaBooks", "BOOKS", 350_000, models.BillingMonthly},
	{"PesaTrack", "PESA", 400_000, models.BillingMonthly},
	{"SchoolTrack", "SCHOOL", 12_000_000, models.BillingYearly},
	{"BillGrid", "BILLGRID", 1_500_000, models.BillingMonthly},
	{"Onboarding and data migration", "SETUP", 2_500_000, models.BillingOneOff},
}

var demoPartners = []struct {
	name          string
	status        models.PartnerStatus
	commissionBps int32
	city          string
}{
	{"Savannah Systems", models.PartnerActive, 1_500, "Nairobi"},
	{"Lakeside Tech Resellers", models.PartnerActive, 1_200, "Kisumu"},
	{"Coastline Digital", models.PartnerOnboarding, 1_000, "Mombasa"},
	{"Highland IT Partners", models.PartnerProspect, 1_000, "Nyeri"},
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
	partner      *int
	lines        [][2]int
	stage        int
	outcome      string
	daysAgo      int
}

var demoDeals = []dealPlan{
	{title: "POS for 12 branches", organization: 0, partner: new(0), lines: [][2]int{{0, 12}, {5, 1}}, stage: 4, outcome: "won", daysAgo: 150},
	{title: "Pharmacy books and payments", organization: 1, lines: [][2]int{{1, 4}, {2, 4}}, stage: 3, outcome: "won", daysAgo: 110},
	{title: "School management, 2027 intake", organization: 2, partner: new(1), lines: [][2]int{{3, 1}, {5, 1}}, stage: 4, outcome: "won", daysAgo: 70},
	{title: "Agrovet stock and tills", organization: 3, partner: new(1), lines: [][2]int{{0, 3}}, stage: 2, outcome: "lost", daysAgo: 60},
	{title: "Member billing platform", organization: 4, lines: [][2]int{{4, 1}, {5, 1}}, stage: 4, outcome: "won", daysAgo: 35},
	{title: "Workshop invoicing", organization: 5, partner: new(0), lines: [][2]int{{1, 2}}, stage: 3, outcome: "won", daysAgo: 12},
	{title: "Clinic billing pilot", organization: 6, partner: new(1), lines: [][2]int{{4, 1}}, stage: 1, outcome: "lost", daysAgo: 20},
	{title: "Fresh foods POS rollout", organization: 7, partner: new(2), lines: [][2]int{{0, 6}, {2, 6}}, stage: 3, daysAgo: 26},
	{title: "Second campus SchoolTrack", organization: 2, partner: new(1), lines: [][2]int{{3, 1}}, stage: 2, daysAgo: 18},
	{title: "Mwangaza payments reconciliation", organization: 0, lines: [][2]int{{2, 12}}, stage: 2, daysAgo: 9},
	{title: "Sacco loan tracking", organization: 4, lines: [][2]int{{2, 1}, {5, 1}}, stage: 1, daysAgo: 6},
	{title: "Pharmacy branch expansion", organization: 1, partner: new(0), lines: [][2]int{{0, 5}}, stage: 0, daysAgo: 3},
	{title: "Agrovet books", organization: 3, lines: [][2]int{{1, 1}}, stage: 0, daysAgo: 2},
	{title: "Clinic group BillGrid", organization: 6, partner: new(3), lines: [][2]int{{4, 3}}, stage: 3, daysAgo: 40},
	{title: "Motors parts POS", organization: 5, lines: [][2]int{{0, 2}}, stage: 4, daysAgo: 15},
}

const (
	demoEmail         = "demo@noria.co.ke"
	demoPassword      = "Demo@2026!"
	demoWorkspaceName = "Noria Technologies Demo"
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

		return fillDemo(ctx, workspace.ID, owner, colleague)
	})
	if err != nil {
		return err
	}

	c.Successf("Demo workspace ready at /w/%s. Sign in as %s.", workspace.Slug, email)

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

	partners := make([]models.Partner, 0, len(demoPartners))
	for index, seed := range demoPartners {
		partnerOwner := colleague.ID
		if index%2 == 0 {
			partnerOwner = owner.ID
		}

		partner := models.Partner{
			WorkspaceID:   workspaceID,
			Name:          seed.name,
			Status:        seed.status,
			CommissionBps: seed.commissionBps,
			City:          new(seed.city),
			Country:       new("KE"),
			OwnerID:       &partnerOwner,
		}
		if err := model.Create(ctx, &partner); err != nil {
			return err
		}

		for _, product := range products[:3+index%3] {
			authorised := models.PartnerProduct{WorkspaceID: workspaceID, PartnerID: partner.ID, ProductID: product.ID}
			if product.Code == "SCHOOL" {
				authorised.CommissionBps = new(int32(2_000))
			}
			if err := model.Create(ctx, &authorised); err != nil {
				return err
			}
		}

		partners = append(partners, partner)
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
		if plan.partner != nil {
			deal.PartnerID = &partners[*plan.partner].ID
		}
		if err := model.Create(ctx, &deal); err != nil {
			return err
		}

		if err := actions.RecordOpening(ctx, deal, dealOwner); err != nil {
			return err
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
			won, err := actions.Win(ctx, deal, dealOwner)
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
				WorkspaceID:    workspaceID,
				Kind:           models.ActivityCall,
				Subject:        "Discovery call",
				Body:           new("Walked through their current process and where it hurts."),
				CompletedAt:    &openedAt,
				CreatorID:      dealOwner,
				DealID:         &deal.ID,
				OrganizationID: deal.OrganizationID,
			}
			if err := model.Create(ctx, &call); err != nil {
				return err
			}
		}
	}

	oldest, err := model.Query[models.Commission]().
		WhereEq("workspace_id", workspaceID).
		WhereEq("status", models.CommissionAccrued).
		OrderBy("id").
		First(ctx)
	if db.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	return model.Update(ctx, &oldest, db.Values{
		"status":      models.CommissionPaid,
		"approved_at": now,
		"paid_at":     now,
		"reference":   "MPESA-DEMO01",
	})
}
