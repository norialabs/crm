package feature_test

import (
	"context"
	"net/url"
	"testing"

	"go.laravel.com/model"

	"app/models"
	"app/tests"
)

func TestProductCodesAreUniqueWithinAWorkspace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	tests.Product(t, client, workspace, "PAY", 1_000)

	client.ActingAs(&owner).
		From(tests.Path(workspace, "/products")).
		Post(tests.Path(workspace, "/products"), url.Values{
			"name":           {"Payroll again"},
			"code":           {"pay"},
			"price":          {"10"},
			"billing_period": {"monthly"},
		}).
		AssertInvalidMessage("code", "Another product already uses this code.")

	client.ActingAs(&otherOwner).
		From(tests.Path(other, "/products")).
		Post(tests.Path(other, "/products"), url.Values{
			"name":           {"Payroll"},
			"code":           {"pay"},
			"price":          {"1500.75"},
			"billing_period": {"yearly"},
		}).
		AssertRedirectBackWithoutErrors()

	theirs := tests.Scoped(t, client, other, func(ctx context.Context) (models.Product, error) {
		return model.Query[models.Product]().WhereEq("code", "PAY").First(ctx)
	})
	if theirs.PriceMinor != 1_501 {
		t.Errorf("price_minor = %d, want 1501", theirs.PriceMinor)
	}
}

func TestShillingPricesRoundToTheNearestShilling(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).
		From(tests.Path(workspace, "/products")).
		Post(tests.Path(workspace, "/products"), url.Values{
			"name":           {"Payroll"},
			"code":           {"PAY"},
			"price":          {"2499.50"},
			"billing_period": {"monthly"},
		}).
		AssertRedirectBackWithoutErrors()

	product := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Product, error) {
		return model.Query[models.Product]().WhereEq("code", "PAY").First(ctx)
	})
	if product.PriceMinor != 2_500 {
		t.Errorf("price_minor = %d, want 2500", product.PriceMinor)
	}
}

func TestArchivingToggles(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	item := tests.Product(t, client, workspace, "PAY", 1_000)
	page := tests.Path(workspace, "/products")
	path := tests.Path(workspace, "/products/"+item.ID.String())

	client.ActingAs(&owner).From(page).Delete(path).AssertRedirectBackWithoutErrors()
	archived := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Product, error) {
		return model.Query[models.Product]().WhereEq("id", item.ID).First(ctx)
	})
	if archived.ArchivedAt == nil {
		t.Error("archived_at is nil after archiving")
	}

	client.ActingAs(&owner).From(page).Delete(path).AssertRedirectBackWithoutErrors()
	restored := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Product, error) {
		return model.Query[models.Product]().WhereEq("id", item.ID).First(ctx)
	})
	if restored.ArchivedAt != nil {
		t.Errorf("archived_at = %v after restoring, want nil", restored.ArchivedAt)
	}
}
