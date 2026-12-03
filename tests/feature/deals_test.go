package feature_test

import (
	"context"
	"net/url"
	"testing"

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

func TestADealCannotPointAtAnotherWorkspacesOrganization(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	theirs := tests.Organization(t, client, other, "Their customer")
	stage := tests.Stages(t, client, workspace)[0]

	client.ActingAs(&owner).
		Post(tests.Path(workspace, "/deals"), url.Values{
			"title":             {"Sneaky"},
			"pipeline_stage_id": {stage.ID.String()},
			"organization_id":   {theirs.ID.String()},
		}).
		AssertInvalid("organization_id")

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
		authorised := models.PartnerProduct{
			WorkspaceID:   workspace.ID,
			PartnerID:     reseller.ID,
			ProductID:     tracking.ID,
			CommissionBps: &rate,
		}

		return authorised, model.Create(ctx, &authorised)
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
