package tests

import (
	"context"
	"fmt"
	"testing"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/actions"
	"app/database/factories"
	"app/models"
	"app/tenancy"
)

func OwnerWithWorkspace(t testing.TB, client *laraveltest.Client, name string) (models.User, models.Workspace) {
	t.Helper()

	user := client.Create(factories.User)
	workspace, err := actions.CreateWorkspace(client.Context(), user, name, "KES")
	if err != nil {
		t.Fatal(err)
	}

	return user, workspace
}

func MemberOf(t testing.TB, client *laraveltest.Client, workspace models.Workspace, role models.Role) models.User {
	t.Helper()

	user := client.Create(factories.User)
	Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		membership := models.Membership{WorkspaceID: workspace.ID, UserID: user.ID, Role: role}

		return membership, model.Create(ctx, &membership)
	})

	return user
}

func Path(workspace models.Workspace, rest string) string {
	return fmt.Sprintf("/w/%s%s", workspace.Slug, rest)
}

func Stages(t testing.TB, client *laraveltest.Client, workspace models.Workspace) []models.PipelineStage {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) ([]models.PipelineStage, error) {
		return model.Query[models.PipelineStage]().
			WhereEq("workspace_id", workspace.ID).
			OrderBy("position").
			OrderBy("id").
			Get(ctx)
	})
}

func Deal(t testing.TB, client *laraveltest.Client, workspace models.Workspace, owner models.User, title string, valueMinor int64, partnerID *uuid.UUID) models.Deal {
	t.Helper()

	stage := Stages(t, client, workspace)[0]

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		deal := models.Deal{
			WorkspaceID:     workspace.ID,
			PipelineID:      stage.PipelineID,
			PipelineStageID: stage.ID,
			Title:           title,
			OwnerID:         owner.ID,
			ValueMinor:      valueMinor,
			Currency:        "KES",
			PartnerID:       partnerID,
			StageEnteredAt:  date.Now(ctx),
		}
		if err := model.Create(ctx, &deal); err != nil {
			return deal, err
		}

		return deal, actions.RecordOpening(ctx, deal, owner.ID)
	})
}

func Partner(t testing.TB, client *laraveltest.Client, workspace models.Workspace, name string, commissionBps int32) models.Partner {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Partner, error) {
		partner := models.Partner{
			WorkspaceID:   workspace.ID,
			Name:          name,
			Status:        models.PartnerActive,
			CommissionBps: commissionBps,
		}

		return partner, model.Create(ctx, &partner)
	})
}

func Product(t testing.TB, client *laraveltest.Client, workspace models.Workspace, code string, priceMinor int64) models.Product {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Product, error) {
		product := models.Product{
			WorkspaceID:   workspace.ID,
			Name:          "Product " + code,
			Code:          code,
			PriceMinor:    priceMinor,
			Currency:      "KES",
			BillingPeriod: models.BillingMonthly,
		}

		return product, model.Create(ctx, &product)
	})
}

func Organization(t testing.TB, client *laraveltest.Client, workspace models.Workspace, name string) models.Organization {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		organization := models.Organization{WorkspaceID: workspace.ID, Name: name}

		return organization, model.Create(ctx, &organization)
	})
}

func Scoped[T any](t testing.TB, client *laraveltest.Client, workspace models.Workspace, work func(ctx context.Context) (T, error)) T {
	t.Helper()

	result, err := tenancy.RunValue(client.Context(), workspace.ID, work)
	if err != nil {
		t.Fatal(err)
	}

	return result
}

func Contact(t testing.TB, client *laraveltest.Client, workspace models.Workspace, firstName string, email *string) models.Contact {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: firstName, Email: email}

		return contact, model.Create(ctx, &contact)
	})
}

func Events(t testing.TB, client *laraveltest.Client, workspace models.Workspace, recordID uuid.UUID) []models.RecordEvent {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) ([]models.RecordEvent, error) {
		return model.Query[models.RecordEvent]().
			With("changes").
			WhereEq("workspace_id", workspace.ID).
			WhereEq("record_id", recordID).
			OrderBy("occurred_at").
			OrderBy("id").
			Get(ctx)
	})
}
