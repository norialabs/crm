package feature_test

import (
	"context"
	"net/url"
	"slices"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func TestGuestsAreSentToSignIn(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.Get(tests.Path(workspace, "/deals")).AssertRedirect("/login")
}

func TestTheBoardShowsOpenDealsInTheFirstPipeline(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Deal(t, client, workspace, owner, "Payroll rollout", 12_000_000, nil)

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/deals")).
		AssertOK().
		AssertInertia("deals/Index").
		AssertProp("view", "board").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("deals", 1).Equals("deals.0.title", "Payroll rollout")
		})
}

func TestCreatingADealRecordsWhereItOpened(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stage := tests.Stages(t, client, workspace)[1]

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/deals"), url.Values{
			"title":             {"Fleet tracking"},
			"pipeline_stage_id": {stage.ID.String()},
			"value":             {"1250.50"},
		}).
		AssertRedirectContains(tests.Path(workspace, "/deals/"))

	deal := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("title", "Fleet tracking").
			First(ctx)
	})
	changes := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.DealStageChange, error) {
		return model.Query[models.DealStageChange]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("deal_id", deal.ID).
			Get(ctx)
	})

	if deal.ValueMinor != 1_251 {
		t.Errorf("value_minor = %d, want 1251", deal.ValueMinor)
	}
	if deal.PipelineStageID != stage.ID {
		t.Errorf("pipeline_stage_id = %s, want %s", deal.PipelineStageID, stage.ID)
	}
	if deal.OwnerID != owner.ID {
		t.Errorf("owner_id = %s, want %s", deal.OwnerID, owner.ID)
	}
	if len(changes) != 1 {
		t.Fatalf("got %d stage changes, want 1", len(changes))
	}
	if changes[0].FromStageID != nil {
		t.Errorf("from_stage_id = %s, want none", changes[0].FromStageID)
	}
}

func TestADealCannotPointAtAnotherWorkspacesCompany(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	theirs := tests.Company(t, client, other, "Their customer")
	stage := tests.Stages(t, client, workspace)[0]

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/deals"), url.Values{
			"title":             {"Sneaky"},
			"pipeline_stage_id": {stage.ID.String()},
			"company_id":        {theirs.ID.String()},
		}).
		AssertInvalid("company_id")

	created := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	})
	if created != 0 {
		t.Errorf("created %d deals, want 0", created)
	}
}

func TestAnotherWorkspacesDealIsNotFound(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	theirs := tests.Deal(t, client, other, otherOwner, "Their deal", 1_000, nil)

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/deals/"+theirs.ID.String())).
		AssertNotFound()
}

func TestMovingADealRecordsTheChange(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	opened := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	next := tests.Stages(t, client, workspace)[2]
	page := tests.Path(workspace, "/deals/"+opened.ID.String())

	client.ActingAs(&owner).
		From(page).
		Put(page+"/stage", url.Values{"pipeline_stage_id": {next.ID.String()}}).
		AssertRedirectBack()

	moved := findDeal(t, client, workspace, opened)
	changes := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.DealStageChange, error) {
		return model.Query[models.DealStageChange]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("deal_id", opened.ID).
			OrderBy("id").
			Get(ctx)
	})

	if moved.PipelineStageID != next.ID {
		t.Errorf("pipeline_stage_id = %s, want %s", moved.PipelineStageID, next.ID)
	}
	if len(changes) != 2 {
		t.Fatalf("got %d stage changes, want 2", len(changes))
	}
	if changes[1].FromStageID == nil || *changes[1].FromStageID != opened.PipelineStageID {
		t.Errorf("from_stage_id = %v, want %s", changes[1].FromStageID, opened.PipelineStageID)
	}
	if changes[1].ToStageID != next.ID {
		t.Errorf("to_stage_id = %s, want %s", changes[1].ToStageID, next.ID)
	}
}

func TestAClosedDealMustBeReopenedBeforeItMoves(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	opened := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	next := tests.Stages(t, client, workspace)[1]
	page := tests.Path(workspace, "/deals/"+opened.ID.String())

	client.ActingAs(&owner).
		From(page).
		Post(page+"/outcome", url.Values{"outcome": {"lost"}, "lost_reason": {"Price"}}).
		AssertRedirectBack()

	client.ActingAs(&owner).
		From(page).
		Put(page+"/stage", url.Values{"pipeline_stage_id": {next.ID.String()}}).
		AssertInvalid("pipeline_stage_id")

	lost := findDeal(t, client, workspace, opened)
	if lost.Status != models.DealLost {
		t.Errorf("status = %s, want lost", lost.Status)
	}
	if lost.LostReason == nil || *lost.LostReason != "Price" {
		t.Errorf("lost_reason = %v, want Price", lost.LostReason)
	}
	if lost.ClosedAt == nil {
		t.Error("closed_at is empty, want the time it closed")
	}
}

func TestWinningAPartnerDealAccruesCommissionAtThePartnerRates(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	payroll := tests.Product(t, client, workspace, "PAY", 1_000_000)
	tracking := tests.Product(t, client, workspace, "TRK", 500_000)
	sold := tests.Deal(t, client, workspace, owner, "Bundle", 0, &reseller.ID)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())

	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.PartnerProduct, error) {
		rate := int32(2_000)
		authorized := models.PartnerProduct{
			WorkspaceID:   workspace.ID,
			PartnerID:     reseller.ID,
			ProductID:     tracking.ID,
			CommissionBps: &rate,
		}

		return authorized, model.Create(ctx, &authorized)
	})

	client.ActingAs(&owner).
		From(page).
		Post(page+"/products", url.Values{"product_id": {payroll.ID.String()}, "quantity": {"2"}}).
		AssertRedirectBack()

	client.ActingAs(&owner).
		From(page).
		Post(page+"/products", url.Values{
			"product_id":       {tracking.ID.String()},
			"quantity":         {"1"},
			"discount_percent": {"10"},
		}).
		AssertRedirectBack()

	client.ActingAs(&owner).
		From(page).
		Post(page+"/outcome", url.Values{"outcome": {"won"}}).
		AssertRedirectBack()

	won := findDeal(t, client, workspace, sold)
	commissions := dealCommissions(t, client, workspace, sold)

	if won.Status != models.DealWon {
		t.Errorf("status = %s, want won", won.Status)
	}
	if won.ValueMinor != 2_000_000+450_000 {
		t.Errorf("value_minor = %d, want 2450000", won.ValueMinor)
	}
	if len(commissions) != 1 {
		t.Fatalf("got %d commissions, want 1", len(commissions))
	}
	if commissions[0].AmountMinor != 200_000+90_000 {
		t.Errorf("amount_minor = %d, want 290000", commissions[0].AmountMinor)
	}
	if commissions[0].BaseMinor != won.ValueMinor {
		t.Errorf("base_minor = %d, want %d", commissions[0].BaseMinor, won.ValueMinor)
	}
	if commissions[0].Status != models.CommissionAccrued {
		t.Errorf("status = %s, want accrued", commissions[0].Status)
	}
}

func TestReopeningVoidsUnpaidCommissionAndWinningAgainAccruesAfresh(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_500)
	sold := tests.Deal(t, client, workspace, owner, "Licences", 100_000, &reseller.ID)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())
	outcome := page + "/outcome"

	client.ActingAs(&owner).From(page).Post(outcome, url.Values{"outcome": {"won"}}).AssertRedirectBack()
	client.ActingAs(&owner).From(page).Delete(outcome).AssertRedirectBack()
	client.ActingAs(&owner).From(page).Post(outcome, url.Values{"outcome": {"won"}}).AssertRedirectBack()

	commissions := dealCommissions(t, client, workspace, sold)

	if len(commissions) != 2 {
		t.Fatalf("got %d commissions, want 2", len(commissions))
	}
	if commissions[0].Status != models.CommissionVoid {
		t.Errorf("first status = %s, want void", commissions[0].Status)
	}
	if commissions[1].Status != models.CommissionAccrued {
		t.Errorf("second status = %s, want accrued", commissions[1].Status)
	}
	if commissions[1].AmountMinor != 15_000 {
		t.Errorf("second amount_minor = %d, want 15000", commissions[1].AmountMinor)
	}
}

func TestCommissionRoundsToTheNearestShilling(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_250)
	halfUp := tests.Deal(t, client, workspace, owner, "Half up", 1_004, &reseller.ID)
	down := tests.Deal(t, client, workspace, owner, "Down", 1_003, &reseller.ID)

	for _, deal := range []models.Deal{halfUp, down} {
		page := tests.Path(workspace, "/deals/"+deal.ID.String())
		client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()
	}

	if got := dealCommissions(t, client, workspace, halfUp)[0].AmountMinor; got != 126 {
		t.Errorf("12.5%% of Ksh 1,004 = %d, want 126", got)
	}
	if got := dealCommissions(t, client, workspace, down)[0].AmountMinor; got != 125 {
		t.Errorf("12.5%% of Ksh 1,003 = %d, want 125", got)
	}
}

func TestRemovingTheLastLineKeepsTheValueItHad(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	item := tests.Product(t, client, workspace, "PAY", 3_000)
	sold := tests.Deal(t, client, workspace, owner, "Payroll", 0, nil)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())

	client.ActingAs(&owner).
		From(page).
		Post(page+"/products", url.Values{
			"product_id": {item.ID.String()},
			"quantity":   {"3"},
			"unit_price": {"25"},
		}).
		AssertRedirectBack()

	line := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.DealProduct, error) {
		return model.Query[models.DealProduct]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("deal_id", sold.ID).
			First(ctx)
	})
	if line.UnitPriceMinor != 25 {
		t.Errorf("unit_price_minor = %d, want 25", line.UnitPriceMinor)
	}

	if valued := findDeal(t, client, workspace, sold); valued.ValueMinor != 75 {
		t.Errorf("value_minor = %d, want 75", valued.ValueMinor)
	}

	client.ActingAs(&owner).
		From(page).
		Delete(page + "/products/" + line.ID.String()).
		AssertRedirectBack()

	if after := findDeal(t, client, workspace, sold); after.ValueMinor != 75 {
		t.Errorf("value_minor after removing the line = %d, want 75", after.ValueMinor)
	}
}

func TestARemovedLineIsKeptButNoLongerCountsTowardTheValue(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	payroll := tests.Product(t, client, workspace, "PAY", 3_000)
	tracking := tests.Product(t, client, workspace, "TRK", 1_000)
	sold := tests.Deal(t, client, workspace, owner, "Bundle", 0, nil)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())
	lines := page + "/products"

	for _, item := range []models.Product{payroll, tracking} {
		client.ActingAs(&owner).
			From(page).
			Post(lines, url.Values{"product_id": {item.ID.String()}, "quantity": {"1"}}).
			AssertRedirectBack()
	}

	removed := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.DealProduct, error) {
		return model.Query[models.DealProduct]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("deal_id", sold.ID).
			WhereEq("product_id", tracking.ID).
			First(ctx)
	})

	client.ActingAs(&owner).
		From(page).
		Delete(lines + "/" + removed.ID.String()).
		AssertRedirectBack()

	valued := findDeal(t, client, workspace, sold)
	kept := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.DealProduct, error) {
		return model.Find[models.DealProduct](ctx, removed.ID)
	})
	if valued.ValueMinor != 3_000 {
		t.Errorf("value_minor = %d, want 3000", valued.ValueMinor)
	}
	if kept.DeletedAt == nil {
		t.Error("deleted_at is empty, want the line kept as removed")
	}

	client.ActingAs(&owner).
		Delete(lines + "/" + removed.ID.String()).
		AssertNotFound()
}

func TestDeletingAWonDealKeepsItWonAndVoidsUnpaidCommission(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Reseller Ltd", 1_000)
	sold := tests.Deal(t, client, workspace, owner, "Licences", 100_000, &reseller.ID)
	page := tests.Path(workspace, "/deals/"+sold.ID.String())

	client.ActingAs(&owner).
		From(page).
		Post(page+"/outcome", url.Values{"outcome": {"won"}}).
		AssertRedirectBack()

	client.ActingAs(&owner).
		Delete(page).
		AssertRedirect(tests.Path(workspace, "/deals"))

	deleted := findDeal(t, client, workspace, sold)
	commissions := dealCommissions(t, client, workspace, sold)

	if deleted.Status != models.DealWon {
		t.Errorf("status = %s, want won", deleted.Status)
	}
	if deleted.DeletedAt == nil {
		t.Error("deleted_at is empty, want the deal deleted")
	}
	if len(commissions) == 0 {
		t.Fatal("no commission, want one")
	}
	if commissions[0].Status != models.CommissionVoid {
		t.Errorf("status = %s, want void", commissions[0].Status)
	}
}

func findDeal(t *testing.T, client *laraveltest.Client, workspace models.Workspace, deal models.Deal) models.Deal {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Find[models.Deal](ctx, deal.ID)
	})
}

func dealCommissions(t *testing.T, client *laraveltest.Client, workspace models.Workspace, deal models.Deal) []models.Commission {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Commission, error) {
		return model.Query[models.Commission]().
			WhereEq("workspace_id", workspace.ID).
			WhereEq("deal_id", deal.ID).
			OrderBy("id").
			Get(ctx)
	})
}

func activePipelines(t *testing.T, client *laraveltest.Client, workspace models.Workspace) []models.Pipeline {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Pipeline, error) {
		return model.Query[models.Pipeline]().
			WithWhere("stages", func(q *model.Builder[models.PipelineStage]) *model.Builder[models.PipelineStage] {
				return q.Scope(models.ActiveStages).OrderBy("position").OrderBy("id")
			}).
			WhereEq("workspace_id", workspace.ID).
			Scope(models.ActivePipelines).
			OrderBy("position").
			Get(ctx)
	})
}

func stageNames(stages []models.PipelineStage) []string {
	names := make([]string, 0, len(stages))
	for _, stage := range stages {
		names = append(names, stage.Name)
	}

	return names
}

func TestManagersAddPipelinesAndShapeTheirStages(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	settings := "/settings/pipelines"

	client.ActingAs(&member).Post("/pipelines", url.Values{"name": {"Renewals"}}).AssertForbidden()
	client.ActingAs(&owner).From(settings).Post("/pipelines", url.Values{"name": {"Renewals"}}).AssertRedirectBack().AssertValid()

	pipelines := activePipelines(t, client, workspace)
	if len(pipelines) != 2 || pipelines[1].Name != "Renewals" || len(pipelines[1].Stages) != 5 {
		t.Fatalf("pipelines after adding one = %+v", pipelines)
	}
	renewals := pipelines[1]
	stages := "/pipelines/" + renewals.ID.String() + "/stages"

	client.ActingAs(&member).Post(stages, url.Values{"name": {"Signed"}, "probability": {"100"}}).AssertForbidden()
	client.ActingAs(&owner).From(settings).Post(stages, url.Values{"name": {"Signed"}, "probability": {"120"}}).AssertInvalid("probability")
	client.ActingAs(&owner).From(settings).Post(stages, url.Values{"name": {"Signed"}, "probability": {"100"}}).AssertRedirectBack().AssertValid()

	renewals = activePipelines(t, client, workspace)[1]
	if names := stageNames(renewals.Stages); len(names) != 6 || names[5] != "Signed" {
		t.Fatalf("stages after adding one = %v", names)
	}

	first := renewals.Stages[0]
	client.ActingAs(&owner).From(settings).Put("/stages/"+first.ID.String(), url.Values{"name": {"Discovery"}, "probability": {"5"}, "rot_days": {"14"}}).
		AssertRedirectBack().AssertValid()
	client.ActingAs(&owner).From(settings).Put("/stages/"+first.ID.String(), url.Values{"name": {"Discovery"}, "probability": {"5"}, "rot_days": {"0"}}).
		AssertInvalid("rot_days")

	reversed := url.Values{}
	for index := len(renewals.Stages) - 1; index >= 0; index-- {
		reversed.Add("stage_ids[]", renewals.Stages[index].ID.String())
	}
	order := "/pipelines/" + renewals.ID.String() + "/stage-order"
	client.ActingAs(&member).Put(order, reversed).AssertForbidden()
	client.ActingAs(&owner).From(settings).Put(order, url.Values{"stage_ids[]": reversed["stage_ids[]"][1:]}).AssertInvalid("stage_ids")
	client.ActingAs(&owner).From(settings).Put(order, url.Values{"stage_ids[]": append(reversed["stage_ids[]"][1:], reversed["stage_ids[]"][1])}).
		AssertInvalid("stage_ids")
	client.ActingAs(&owner).From(settings).Put(order, reversed).AssertRedirectBack().AssertValid()

	renewals = activePipelines(t, client, workspace)[1]
	want := []string{"Signed", "Commitment", "Negotiation", "Proposal", "Qualified", "Discovery"}
	if names := stageNames(renewals.Stages); !slices.Equal(names, want) {
		t.Errorf("stages after reordering = %v, want %v", names, want)
	}
	if renewals.Stages[5].RotDays == nil || *renewals.Stages[5].RotDays != 14 {
		t.Errorf("rot days = %v, want 14", renewals.Stages[5].RotDays)
	}

	client.ActingAs(&owner).From(settings).Put("/pipelines/"+renewals.ID.String(), url.Values{"name": {"Renewals and upsell"}}).AssertRedirectBack()
	if renamed := activePipelines(t, client, workspace)[1]; renamed.Name != "Renewals and upsell" {
		t.Errorf("pipeline name = %s", renamed.Name)
	}
}

func TestStagesAndPipelinesHoldingOpenDealsStay(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	settings := "/settings/pipelines"
	sales := activePipelines(t, client, workspace)[0]
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)
	holding := sales.Stages[0]

	client.ActingAs(&owner).From(settings).Delete("/pipelines/" + sales.ID.String()).AssertInvalid("pipeline")
	client.ActingAs(&owner).From(settings).Post("/pipelines", url.Values{"name": {"Renewals"}}).AssertRedirectBack()
	client.ActingAs(&owner).From(settings).Delete("/pipelines/" + sales.ID.String()).AssertInvalid("pipeline")
	client.ActingAs(&owner).From(settings).Delete("/stages/" + holding.ID.String()).AssertInvalid("stage")

	page := "/deals/" + deal.ID.String()
	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()

	client.ActingAs(&owner).From(settings).Delete("/stages/" + holding.ID.String()).AssertRedirectBack().AssertValid()
	if names := stageNames(activePipelines(t, client, workspace)[0].Stages); len(names) != 4 || slices.Contains(names, holding.Name) {
		t.Errorf("stages after removing one = %v", names)
	}
	client.ActingAs(&owner).Get(page).AssertOK().AssertProp("deal.pipeline_stage_id", holding.ID.String())

	client.ActingAs(&owner).From(settings).Delete("/pipelines/" + sales.ID.String()).AssertRedirectBack().AssertValid()
	remaining := activePipelines(t, client, workspace)
	if len(remaining) != 1 || remaining[0].Name != "Renewals" {
		t.Fatalf("pipelines after archiving one = %+v", remaining)
	}
	client.ActingAs(&owner).From(settings).Delete("/pipelines/" + remaining[0].ID.String()).AssertInvalid("pipeline")

	for _, stage := range remaining[0].Stages[1:] {
		client.ActingAs(&owner).From(settings).Delete("/stages/" + stage.ID.String()).AssertRedirectBack()
	}
	client.ActingAs(&owner).From(settings).Delete("/stages/" + remaining[0].Stages[0].ID.String()).AssertInvalid("stage")
}

func TestPipelinesAndStagesOfAnotherWorkspaceAreNotFound(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	outsider, _ := tests.OwnerWithWorkspace(t, client, "Other")
	theirs := activePipelines(t, client, workspace)[0]
	stage := theirs.Stages[0].ID.String()

	client.ActingAs(&outsider).Put("/pipelines/"+theirs.ID.String(), url.Values{"name": {"Mine"}}).AssertNotFound()
	client.ActingAs(&outsider).Delete("/pipelines/" + theirs.ID.String()).AssertNotFound()
	client.ActingAs(&outsider).Post("/pipelines/"+theirs.ID.String()+"/stages", url.Values{"name": {"Mine"}, "probability": {"10"}}).AssertNotFound()
	client.ActingAs(&outsider).Put("/stages/"+stage, url.Values{"name": {"Mine"}, "probability": {"10"}}).AssertNotFound()
	client.ActingAs(&outsider).Delete("/stages/" + stage).AssertNotFound()
}

func TestDealsCloseWithTheWorkspacesOwnReasonsAndReportOnThem(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	settings := tests.Path(workspace, "/settings/pipelines")

	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("close_reasons.0.outcome", "lost").Equals("close_reasons.0.label", "Price")
	})
	client.ActingAs(&member).From(settings).PostJSON(tests.Path(workspace, "/close-reasons"), map[string]any{"outcome": "won", "label": "Faster delivery"}).AssertForbidden()
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/close-reasons"), map[string]any{"outcome": "won", "label": "Faster delivery"}).AssertRedirect(settings)
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/close-reasons"), map[string]any{"outcome": "won", "label": "faster DELIVERY"}).AssertInvalid("label")
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/close-reasons"), map[string]any{"outcome": "open", "label": "Nope"}).AssertInvalid("outcome")

	won := tests.Deal(t, client, workspace, owner, "Payroll", 500_000, nil)
	lostDeal := tests.Deal(t, client, workspace, owner, "Fleet", 200_000, nil)
	tests.Deal(t, client, workspace, owner, "Open one", 100_000, nil)
	wonPage := tests.Path(workspace, "/deals/"+won.ID.String())
	client.ActingAs(&owner).From(wonPage).PostJSON(wonPage+"/outcome", map[string]any{"outcome": "won", "won_reason": "Faster delivery", "lost_reason": "ignored"}).AssertRedirect(wonPage)
	lostPage := tests.Path(workspace, "/deals/"+lostDeal.ID.String())
	client.ActingAs(&owner).From(lostPage).PostJSON(lostPage+"/outcome", map[string]any{"outcome": "lost", "lost_reason": "Price"}).AssertRedirect(lostPage)

	client.ActingAs(&owner).Get(wonPage).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("deal.won_reason", "Faster delivery").Equals("deal.lost_reason", nil).Has("lookups.close_reasons")
	})
	byReason := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/reports/preview"), map[string]any{"spec": map[string]any{"object": "deals", "measure": "count", "group_by": "reason", "status": "any"}}).
		AssertOK().JSON[reportResult]()
	labels := map[string]float64{}
	for _, row := range byReason.Rows {
		labels[row.Label] = row.Value
	}
	if labels["Faster delivery"] != 1 || labels["Price"] != 1 || labels["No reason given"] != 1 {
		t.Errorf("deals by reason = %v", labels)
	}

	reason := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CloseReason, error) {
		return model.Query[models.CloseReason]().WhereEq("workspace_id", workspace.ID).WhereEq("label", "Faster delivery").First(ctx)
	})
	client.ActingAs(&otherOwner).From(tests.Path(other, "/settings/pipelines")).Delete(tests.Path(other, "/close-reasons/"+reason.ID.String())).AssertNotFound()
	client.ActingAs(&owner).From(settings).Delete(tests.Path(workspace, "/close-reasons/"+reason.ID.String())).AssertRedirect(settings)
	client.ActingAs(&owner).Get(wonPage).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("deal.won_reason", "Faster delivery")
	})

	if _, err := db.Exec(client.Context(), "DELETE FROM close_reasons WHERE workspace_id = ?", workspace.ID); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&owner).From(settings).Post(tests.Path(workspace, "/close-reasons/usual"), url.Values{}).AssertRedirect(settings)
	client.ActingAs(&owner).From(settings).Post(tests.Path(workspace, "/close-reasons/usual"), url.Values{}).AssertRedirect(settings)
	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("close_reasons", len(models.DefaultCloseReasons[models.DealWon])+len(models.DefaultCloseReasons[models.DealLost]))
	})
}

func TestDealsInOtherCurrenciesTotalInTheWorkspaceCurrency(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]
	deals := tests.Path(workspace, "/deals")
	create := func(title, value, currency string) models.Deal {
		client.ActingAs(&owner).From(deals).PostJSON(deals, map[string]any{"title": title, "pipeline_stage_id": stage.ID, "value": value, "currency": currency, "stay": true}).AssertRedirect(deals)
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
			return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("title", title).First(ctx)
		})
	}

	client.ActingAs(&owner).From(deals).PostJSON(deals, map[string]any{"title": "Too soon", "pipeline_stage_id": stage.ID, "value": "10", "currency": "USD"}).AssertInvalid("currency")
	client.ActingAs(&member).From("/settings/workspace").PutJSON("/exchange-rates", map[string]any{"currency": "USD", "rate": "129.5"}).AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/exchange-rates", map[string]any{"currency": "KES", "rate": "1"}).AssertInvalid("currency")
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/exchange-rates", map[string]any{"currency": "USD", "rate": "0"}).AssertInvalid("rate")
	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/exchange-rates", map[string]any{"currency": "USD", "rate": "129.5"}).AssertRedirect("/settings/workspace")
	client.ActingAs(&owner).Get("/settings/workspace").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("rates.0.currency", "USD").Equals("rates.0.rate", "129.5")
	})

	local := create("Local", "100000", "KES")
	open := create("Open in dollars", "1000.50", "USD")
	won := create("Won in dollars", "1000", "USD")
	if open.ValueMinor != 100_050 || open.Currency != "USD" || open.BaseValueMinor != 129_565 || local.BaseValueMinor != 100_000 {
		t.Fatalf("open = %d %s -> %d, local -> %d", open.ValueMinor, open.Currency, open.BaseValueMinor, local.BaseValueMinor)
	}
	wonPage := tests.Path(workspace, "/deals/"+won.ID.String())
	client.ActingAs(&owner).From(wonPage).PostJSON(wonPage+"/outcome", map[string]any{"outcome": "won"}).AssertRedirect(wonPage)

	client.ActingAs(&owner).From("/settings/workspace").PutJSON("/exchange-rates", map[string]any{"currency": "USD", "rate": "130"}).AssertRedirect("/settings/workspace")
	reload := func(deal models.Deal) models.Deal {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
			return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", deal.ID).First(ctx)
		})
	}
	if got := reload(open).BaseValueMinor; got != 130_065 {
		t.Errorf("open deals follow a new rate, got %d", got)
	}
	if got := reload(won).BaseValueMinor; got != 129_500 {
		t.Errorf("closed deals keep the rate they closed at, got %d", got)
	}

	total := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/reports/preview"), map[string]any{"spec": map[string]any{"object": "deals", "measure": "value", "group_by": "none", "status": "open"}}).
		AssertOK().JSON[reportResult]()
	if total.Total != 230_065 {
		t.Errorf("open pipeline totals %v, want 230065 in KES", total.Total)
	}

	product := tests.Product(t, client, workspace, "LAP", 50_000)
	openPage := tests.Path(workspace, "/deals/"+open.ID.String())
	client.ActingAs(&owner).From(openPage).PostJSON(openPage+"/products", map[string]any{"product_id": product.ID, "quantity": 1}).AssertInvalid("unit_price")
	client.ActingAs(&owner).From(openPage).PostJSON(openPage+"/products", map[string]any{"product_id": product.ID, "quantity": 2, "unit_price": "400"}).AssertRedirect(openPage)
	if got := reload(open); got.ValueMinor != 80_000 || got.BaseValueMinor != 104_000 {
		t.Errorf("a dollar deal's products total in dollars: %d -> %d", got.ValueMinor, got.BaseValueMinor)
	}
	client.ActingAs(&owner).From(openPage).PutJSON(openPage, map[string]any{"title": "Open in dollars", "owner_id": owner.ID, "currency": "KES"}).AssertInvalid("currency")

	client.ActingAs(&owner).From("/settings/workspace").Delete("/exchange-rates/USD").AssertInvalid("currency")
}

func TestOneFieldOfADealChangesInPlace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals")
	path := tests.Path(workspace, "/deals/"+deal.ID.String())
	reload := func() models.Deal {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
			return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", deal.ID).First(ctx)
		})
	}

	client.ActingAs(&owner).From(page).PatchJSON(path, map[string]any{"expected_close_on": "2027-03-31"}).AssertRedirect(page)
	if got := reload(); got.ExpectedCloseOn == nil || got.ExpectedCloseOn.String() != "2027-03-31" || got.ValueMinor != 5_000 {
		t.Fatalf("after the date = %v / %d", got.ExpectedCloseOn, got.ValueMinor)
	}
	client.ActingAs(&owner).From(page).PatchJSON(path, map[string]any{"value": "12500"}).AssertRedirect(page)
	if got := reload(); got.ValueMinor != 12_500 || got.ExpectedCloseOn == nil || got.Title != "Payroll" {
		t.Errorf("after the value = %d, %v", got.ValueMinor, got.ExpectedCloseOn)
	}
	client.ActingAs(&owner).From(page).PatchJSON(path, map[string]any{"expected_close_on": nil}).AssertRedirect(page)
	if got := reload(); got.ExpectedCloseOn != nil {
		t.Errorf("a cleared date stays cleared: %v", got.ExpectedCloseOn)
	}
	client.ActingAs(&owner).From(page).PatchJSON(path, map[string]any{"value": "-4"}).AssertInvalid("value")
	client.ActingAs(&otherOwner).From(tests.Path(other, "/deals")).PatchJSON(tests.Path(other, "/deals/"+deal.ID.String()), map[string]any{"value": "1"}).AssertNotFound()

	product := tests.Product(t, client, workspace, "PAY", 3_000)
	client.ActingAs(&owner).From(path).PostJSON(path+"/products", map[string]any{"product_id": product.ID, "quantity": 2}).AssertRedirect(path)
	client.ActingAs(&owner).From(page).PatchJSON(path, map[string]any{"value": "1"}).AssertInvalid("value")
}

func TestPrecognitionValidatesDealsWithoutSavingAndModelTracksLoadedRelations(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stage := activePipelines(t, client, workspace)[0].Stages[0]

	client.ActingAs(&owner).
		WithHeader("Precognition", "true").
		WithHeader("Precognition-Validate-Only", "title").
		PostJSON(tests.Path(workspace, "/deals"), map[string]any{
			"title":             "",
			"pipeline_stage_id": stage.ID,
			"owner_id":          owner.ID,
		}).
		AssertStatus(422).
		AssertJSONPath("errors.title.0", "The title field is required.")

	client.ActingAs(&owner).
		WithHeader("Precognition", "true").
		WithHeader("Precognition-Validate-Only", "title").
		PostJSON(tests.Path(workspace, "/deals"), map[string]any{
			"title":             "Annual renewal",
			"pipeline_stage_id": stage.ID,
			"owner_id":          owner.ID,
		}).
		AssertNoContent()

	count := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	})
	if count != 0 {
		t.Fatalf("precognition saved %d deals, want 0", count)
	}

	deal := tests.Deal(t, client, workspace, owner, "Annual renewal", 10_000, nil)
	loaded := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		found, err := model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", deal.ID).First(ctx)
		if err != nil {
			return found, err
		}
		if found.RelationLoaded("company") {
			t.Errorf("company should not be marked loaded before model.Load")
		}
		err = model.Load(ctx, &found, "company")
		return found, err
	})
	if !loaded.RelationLoaded("company") {
		t.Errorf("company should be marked loaded after model.Load even when CompanyID is nil")
	}
}
