package feature_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/ai"
	"app/models"
	"app/tests"
)

func TestEditingADealRecordsWhoChangedWhat(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	client.ActingAs(&owner).From(page).Put(page, url.Values{
		"title":    {"Payroll for 40 staff"},
		"owner_id": {owner.ID.String()},
		"value":    {"5000"},
	}).AssertRedirectBack()

	history := tests.Events(t, client, workspace, deal.ID)
	last := history[len(history)-1]

	if last.Type != "deal.updated" {
		t.Fatalf("type = %s, want deal.updated", last.Type)
	}
	if last.ActorID == nil || *last.ActorID != owner.ID {
		t.Errorf("actor = %v, want %s", last.ActorID, owner.ID)
	}
	if last.Source != "web" {
		t.Errorf("source = %s, want web", last.Source)
	}
	if len(last.Changes) != 1 || last.Changes[0].Field != "title" || *last.Changes[0].AfterValue != "Payroll for 40 staff" {
		t.Errorf("changes = %+v, want the title alone", last.Changes)
	}
}

func TestWinningADealIsRecordedAsAWin(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()

	history := tests.Events(t, client, workspace, deal.ID)
	if history[len(history)-1].Type != "deal.won" {
		t.Errorf("last event = %s, want deal.won", history[len(history)-1].Type)
	}
}

func TestOnlyManagersDefineFields(t *testing.T) {
	client := tests.New(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)

	client.ActingAs(&member).Post(tests.Path(workspace, "/fields"), url.Values{
		"entity": {"contact"},
		"label":  {"Shoe size"},
		"kind":   {"number"},
	}).AssertForbidden()
}

func TestAChoiceFieldNeedsChoices(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).Post(tests.Path(workspace, "/fields"), url.Values{
		"entity": {"deal"},
		"label":  {"Region"},
		"kind":   {"choice"},
	}).AssertInvalid("options")
}

func TestCustomFieldValuesAreSavedCheckedAndRecorded(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Contact(t, client, workspace, "Wanjiru", nil)
	settings := tests.Path(workspace, "/settings/fields")

	client.ActingAs(&owner).From(settings).Post(tests.Path(workspace, "/fields"), url.Values{
		"entity":    {"contact"},
		"label":     {"Preferred channel"},
		"kind":      {"choice"},
		"options[]": {"WhatsApp", "Email"},
	}).AssertRedirectBack()
	client.ActingAs(&owner).From(settings).Post(tests.Path(workspace, "/fields"), url.Values{
		"entity": {"contact"},
		"label":  {"Budget"},
		"kind":   {"money"},
	}).AssertRedirectBack()

	fields := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.CustomField, error) {
		return model.Query[models.CustomField]().With("options").WhereEq("workspace_id", workspace.ID).OrderBy("position").Get(ctx)
	})
	if len(fields) != 2 || fields[0].Key != "preferred_channel" || len(fields[0].Options) != 2 {
		t.Fatalf("fields = %+v", fields)
	}
	channel, budget := fields[0], fields[1]
	values := tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/fields")
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())

	client.ActingAs(&owner).PutJSON(values, map[string]any{
		"values": map[string][]string{channel.ID.String(): {"Nope"}},
	}).AssertUnprocessable()

	client.ActingAs(&owner).From(page).PutJSON(values, map[string]any{
		"values": map[string][]string{channel.ID.String(): {"whatsapp"}, budget.ID.String(): {"12500"}},
	}).AssertRedirectBack()

	saved := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.CustomFieldValue, error) {
		return model.Query[models.CustomFieldValue]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).Get(ctx)
	})
	if len(saved) != 2 {
		t.Fatalf("saved %d values, want 2", len(saved))
	}
	whatsApp := channel.Options[slices.IndexFunc(channel.Options, func(option models.CustomFieldOption) bool { return option.Label == "WhatsApp" })]
	for _, value := range saved {
		if value.CustomFieldID == budget.ID && (value.MinorValue == nil || *value.MinorValue != 12_500) {
			t.Errorf("budget = %v, want 12500", value.MinorValue)
		}
		if value.CustomFieldID == channel.ID && (value.OptionID == nil || *value.OptionID != whatsApp.ID) {
			t.Errorf("channel option = %v, want %s", value.OptionID, whatsApp.ID)
		}
	}

	history := tests.Events(t, client, workspace, contact.ID)
	last := history[len(history)-1]
	if last.Type != "contact.fields_changed" || len(last.Changes) != 2 {
		t.Fatalf("last event = %s with %d changes", last.Type, len(last.Changes))
	}

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/contacts/"+contact.ID.String())).
		AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Equals("extras.fields.0.display", "WhatsApp").Equals("extras.fields.1.display", "Ksh 12,500")
		})
}

func TestFieldsCannotBeSetOnAnotherWorkspacesRecord(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	theirs := tests.Contact(t, client, other, "Otieno", nil)

	client.ActingAs(&owner).
		PutJSON(tests.Path(workspace, "/records/contact/"+theirs.ID.String()+"/fields"), map[string]any{"values": map[string][]string{}}).
		AssertNotFound()
}

func TestTaggingCreatesTheTagAndFiltersTheList(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tagged := tests.Organization(t, client, workspace, "Mwangaza Stores")
	tests.Organization(t, client, workspace, "Umoja Sacco")

	client.ActingAs(&owner).
		From(tests.Path(workspace, "/organizations/"+tagged.ID.String())).
		Put(tests.Path(workspace, "/records/organization/"+tagged.ID.String()+"/tags"), url.Values{"new_tag": {"Key account"}}).
		AssertRedirectBack()

	tag := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Tag, error) {
		return model.Query[models.Tag]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if tag.Name != "Key account" {
		t.Fatalf("tag = %q", tag.Name)
	}

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/organizations?tag="+tag.ID.String())).
		AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("organizations.data", 1).Equals("organizations.data.0.name", "Mwangaza Stores").
				Equals("extras.row_tags."+tagged.ID.String()+".0.name", "Key account")
		})
}

func TestFilesAttachDownloadAndRemove(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk())
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/records/deal/"+deal.ID.String()+"/attachments"), nil, webtest.File{
		Field:   "file",
		Name:    "proposal.pdf",
		Content: []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n"),
	}).AssertRedirectBack()

	attachment := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Attachment, error) {
		return model.Query[models.Attachment]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if attachment.FileName != "proposal.pdf" || attachment.ContentType != "application/pdf" {
		t.Fatalf("attachment = %+v", attachment)
	}

	link := tests.Path(workspace, "/attachments/"+attachment.ID.String())
	client.ActingAs(&owner).Get(link).AssertOK().AssertDownload("proposal.pdf")

	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	stranger := tests.MemberOf(t, client, other, models.RoleOwner)
	client.ActingAs(&stranger).Get(tests.Path(other, "/attachments/"+attachment.ID.String())).AssertNotFound()

	client.ActingAs(&owner).From(page).Delete(link).AssertRedirectBack()
	client.ActingAs(&owner).Get(link).AssertNotFound()
}

func TestAttachmentsFollowTheVisibilityOfTheirRecord(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk())
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	kind := objectType(t, client, owner, workspace, "Vehicle", "Vehicles")
	vehicle := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Object, error) {
		object := models.Object{WorkspaceID: workspace.ID, ObjectTypeID: kind.ID, Name: "KDA 001A", OwnerID: &owner.ID}
		return object, model.Create(ctx, &object)
	})
	attach := func(entity string, id uuid.UUID, name string) models.Attachment {
		t.Helper()
		client.ActingAs(&owner).From("/").Upload(tests.Path(workspace, "/records/"+entity+"/"+id.String()+"/attachments"), nil, webtest.File{
			Field: "file", Name: name, Content: []byte("notes"),
		}).AssertRedirectBack()

		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Attachment, error) {
			return model.Query[models.Attachment]().WhereEq("workspace_id", workspace.ID).WhereEq("file_name", name).First(ctx)
		})
	}
	onDeal := attach("deal", deal.ID, "deal.txt")
	onVehicle := attach("object", vehicle.ID, "vehicle.txt")
	setVisibility(t, client, workspace, models.VisibleToOwner)

	for _, attachment := range []models.Attachment{onDeal, onVehicle} {
		link := tests.Path(workspace, "/attachments/"+attachment.ID.String())
		client.ActingAs(&member).Get(link).AssertNotFound()
		client.ActingAs(&member).From("/").Delete(link).AssertNotFound()
		client.ActingAs(&owner).Get(link).AssertOK().AssertDownload(attachment.FileName)
	}

	link := tests.Path(workspace, "/attachments/"+onVehicle.ID.String())
	client.ActingAs(&owner).From("/").Delete(link).AssertRedirectBack()
	client.ActingAs(&owner).Get(link).AssertNotFound()
	history := tests.Events(t, client, workspace, vehicle.ID)
	if last := history[len(history)-1]; last.Type != "object.attachment_removed" || last.Entity != models.EntityObject {
		t.Errorf("the removal should be recorded on the vehicle, got %s on %s", last.Type, last.Entity)
	}
	client.ActingAs(&owner).Get(tests.Path(workspace, "/attachments/"+onDeal.ID.String())).AssertOK()
}

func TestSearchFindsRecordsAcrossAreasInTheWorkspaceOnly(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	tests.Contact(t, client, workspace, "Achieng", new("achieng@mwangaza.co.ke"))
	tests.Organization(t, client, workspace, "Mwangaza Stores")
	tests.Deal(t, client, other, otherOwner, "Mwangaza rollout", 1_000, nil)

	client.ActingAs(&owner).
		GetJSON(tests.Path(workspace, "/search?q=mwangaza")).
		AssertOK().
		AssertJSONCount("results", 2)

	client.ActingAs(&owner).GetJSON(tests.Path(workspace, "/search?q=m")).AssertJSONCount("results", 0)
}

func TestDuplicatesAreFoundAndMergedIntoOne(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	kept := tests.Contact(t, client, workspace, "Achieng", new("achieng@mwangaza.co.ke"))
	twin := tests.Contact(t, client, workspace, "Achieng O.", new("ACHIENG@mwangaza.co.ke"))
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return deal, model.Update(ctx, &deal, db.Values{"contact_id": twin.ID})
	})

	client.ActingAs(&owner).
		Get(tests.Path(workspace, "/duplicates?entity=contact")).
		AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("pairs", 1).Equals("pairs.0.reason", "Same email")
		})

	client.ActingAs(&owner).From(tests.Path(workspace, "/duplicates")).Post(tests.Path(workspace, "/merges"), url.Values{
		"entity":       {"contact"},
		"survivor_id":  {kept.ID.String()},
		"duplicate_id": {twin.ID.String()},
	}).AssertRedirectBack()

	moved := findDeal(t, client, workspace, deal)
	if moved.ContactID == nil || *moved.ContactID != kept.ID {
		t.Errorf("deal contact = %v, want %s", moved.ContactID, kept.ID)
	}

	gone := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).WhereEq("id", twin.ID).First(ctx)
	})
	if gone.DeletedAt == nil {
		t.Error("the duplicate should be deleted")
	}

	history := tests.Events(t, client, workspace, kept.ID)
	if history[len(history)-1].Type != "contact.merged" {
		t.Errorf("last event = %s, want contact.merged", history[len(history)-1].Type)
	}
}

func TestSavedViewsBelongToTheirOwnerUnlessShared(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	deals := tests.Path(workspace, "/deals")

	client.ActingAs(&owner).From(deals).Post(tests.Path(workspace, "/views"), url.Values{
		"entity": {"deal"},
		"name":   {"Mine, won"},
		"query":  {"?status=won&page=3"},
	}).AssertRedirectBack()

	view := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SavedView, error) {
		return model.Query[models.SavedView]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if view.Query != "status=won" {
		t.Errorf("query = %q, want status=won", view.Query)
	}

	client.ActingAs(&member).Get(deals + "?view=list").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("extras.views", 0)
	})
	client.ActingAs(&member).Delete(tests.Path(workspace, "/views/"+view.ID.String())).AssertForbidden()
	client.ActingAs(&owner).Get(deals + "?view=list").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("extras.views", 1)
	})
}

func TestBulkReassignAndBulkDeleteSkipWhatCannotGo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	first := tests.Deal(t, client, workspace, owner, "First", 1_000, nil)
	second := tests.Deal(t, client, workspace, owner, "Second", 1_000, nil)
	busy := tests.Organization(t, client, workspace, "Busy")
	idle := tests.Organization(t, client, workspace, "Idle")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return first, model.Update(ctx, &first, db.Values{"organization_id": busy.ID})
	})
	back := tests.Path(workspace, "/deals")

	client.ActingAs(&owner).From(back).Post(tests.Path(workspace, "/bulk"), url.Values{
		"entity":   {"deal"},
		"action":   {"owner"},
		"owner_id": {member.ID.String()},
		"ids[]":    {first.ID.String(), second.ID.String()},
	}).AssertRedirectBack()

	for _, deal := range []models.Deal{first, second} {
		if moved := findDeal(t, client, workspace, deal); moved.OwnerID != member.ID {
			t.Errorf("%s owner = %s, want %s", deal.Title, moved.OwnerID, member.ID)
		}
	}

	client.ActingAs(&owner).From(back).Post(tests.Path(workspace, "/bulk"), url.Values{
		"entity": {"organization"},
		"action": {"delete"},
		"ids[]":  {busy.ID.String(), idle.ID.String()},
	}).AssertRedirectBack()

	live := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]uuid.UUID, error) {
		return db.Select[uuid.UUID](ctx, "SELECT id FROM organizations WHERE workspace_id = ? AND deleted_at IS NULL", workspace.ID)
	})
	if len(live) != 1 || live[0] != busy.ID {
		t.Errorf("live organizations = %v, want only %s", live, busy.ID)
	}
}

func restore(client *laraveltest.Client, user models.User, entity string, id uuid.UUID) *webtest.Response {
	return client.ActingAs(&user).From("/settings/trash").Post("/records/"+entity+"/"+id.String()+"/restoration", nil)
}

func trashed(client *laraveltest.Client, user models.User, n int) {
	client.ActingAs(&user).Get("/settings/trash").AssertOK().AssertInertia("settings/Trash").
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("trashed", n) })
}

func TestADeletedWonDealComesBackWithItsApprovedCommission(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 100_000, &reseller.ID)
	page := "/deals/" + deal.ID.String()
	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()
	commission := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		return model.Query[models.Commission]().WhereEq("workspace_id", workspace.ID).WhereEq("deal_id", deal.ID).First(ctx)
	})
	client.ActingAs(&owner).From("/commissions").Put("/commissions/"+commission.ID.String(), url.Values{"status": {"approved"}}).
		AssertRedirectBackWithoutErrors()

	client.ActingAs(&owner).Delete(page).AssertRedirect("/deals")
	client.ActingAs(&owner).Get(page).AssertNotFound()
	client.ActingAs(&owner).Get("/settings/trash").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("trashed", 1).
			Equals("trashed.0.entity", "deal").
			Equals("trashed.0.name", "Payroll").
			Equals("trashed.0.deleter_name", owner.Name)
	})
	voided := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		return model.Find[models.Commission](ctx, commission.ID)
	})
	if voided.Status != models.CommissionVoid {
		t.Fatalf("deleting the deal left its commission %s", voided.Status)
	}

	restore(client, owner, "deal", deal.ID).AssertRedirectBack().AssertValid()

	client.ActingAs(&owner).Get(page).AssertOK()
	trashed(client, owner, 0)
	back := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Commission, error) {
		return model.Find[models.Commission](ctx, commission.ID)
	})
	if back.Status != models.CommissionApproved || back.VoidedAt != nil || back.AmountMinor != voided.AmountMinor {
		t.Errorf("restored commission = %s, voided %v, amount %d", back.Status, back.VoidedAt, back.AmountMinor)
	}
	if last := tests.Events(t, client, workspace, deal.ID); last[len(last)-1].Type != "deal.restored" {
		t.Errorf("the last deal event is %s, want deal.restored", last[len(last)-1].Type)
	}
	restore(client, owner, "deal", deal.ID).AssertNotFound()
}

func TestARestoredOpenDealWhoseStageWentMovesToALiveStage(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stages := tests.Stages(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)

	client.ActingAs(&owner).Delete("/deals/" + deal.ID.String()).AssertRedirect("/deals")
	client.ActingAs(&owner).From("/settings/pipelines").Delete("/stages/" + stages[0].ID.String()).AssertRedirectBack().AssertValid()

	restore(client, owner, "deal", deal.ID).AssertRedirectBack().AssertValid()

	if moved := findDeal(t, client, workspace, deal); moved.PipelineStageID != stages[1].ID {
		t.Errorf("restored deal sits in stage %s, want %s", moved.PipelineStageID, stages[1].ID)
	}
}

func TestARecordComesBackOnlyAfterWhatItBelongsTo(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	organization := tests.Organization(t, client, workspace, "Kilimo Traders")
	contact := tests.Contact(t, client, workspace, "Achieng", nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return contact, model.Update(ctx, &contact, db.Values{"organization_id": organization.ID})
	})

	client.ActingAs(&owner).Delete("/contacts/" + contact.ID.String()).AssertRedirect("/contacts")
	client.ActingAs(&owner).Delete("/organizations/" + organization.ID.String()).AssertRedirect("/organizations")
	trashed(client, owner, 2)

	restore(client, owner, "contact", contact.ID).AssertInvalidMessage("record", "Restore the organization Kilimo Traders first.")
	restore(client, owner, "organization", organization.ID).AssertRedirectBack().AssertValid()
	restore(client, owner, "contact", contact.ID).AssertRedirectBack().AssertValid()
	client.ActingAs(&owner).Get("/contacts/"+contact.ID.String()).AssertOK().AssertProp("contact.organization_id", organization.ID.String())
}

func TestMembersRestoreOnlyWhatTheyDeleted(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	outsider, _ := tests.OwnerWithWorkspace(t, client, "Other")
	mine := tests.Deal(t, client, workspace, member, "Mine", 1_000, nil)
	theirs := tests.Deal(t, client, workspace, member, "Theirs", 1_000, nil)
	client.ActingAs(&member).Delete("/deals/" + mine.ID.String()).AssertRedirect("/deals")
	client.ActingAs(&owner).Delete("/deals/" + theirs.ID.String()).AssertRedirect("/deals")

	trashed(client, member, 1)
	trashed(client, owner, 2)
	restore(client, member, "deal", theirs.ID).AssertNotFound()
	restore(client, outsider, "deal", mine.ID).AssertNotFound()
	restore(client, member, "deal", mine.ID).AssertRedirectBack().AssertValid()
	restore(client, owner, "deal", theirs.ID).AssertRedirectBack().AssertValid()
	restore(client, owner, "pipeline", theirs.ID).AssertNotFound()
}

func TestARecordWhoseOwnerLeftComesBackToWhoeverRestoresIt(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	deal := tests.Deal(t, client, workspace, seller, "Payroll", 1_000, nil)
	client.ActingAs(&owner).Delete("/deals/" + deal.ID.String()).AssertRedirect("/deals")
	seat := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		return model.Query[models.Membership]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", seller.ID).First(ctx)
	})
	client.WithoutRedirects().ActingAs(&owner).Delete("/members/" + seat.ID.String()).AssertRedirectContains("/")

	restore(client, owner, "deal", deal.ID).AssertRedirectBack().AssertValid()

	if back := findDeal(t, client, workspace, deal); back.OwnerID != owner.ID {
		t.Errorf("the restored deal belongs to %s, want the person who restored it", back.OwnerID)
	}
}

func TestMergedErasedAndUndoneImportRecordsStayGone(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	kept := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	twin := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	erased := tests.Contact(t, client, workspace, "Neema", nil)
	imported := tests.Organization(t, client, workspace, "Imported Ltd")

	client.ActingAs(&owner).From("/duplicates").Post("/merges", url.Values{
		"entity": {"contact"}, "survivor_id": {kept.ID.String()}, "duplicate_id": {twin.ID.String()},
	}).AssertRedirectBack()
	client.ActingAs(&owner).DeleteJSON("/contacts/"+erased.ID.String()+"/personal-data", map[string]string{"confirm": "ERASE"}).
		AssertRedirect("/contacts")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Import, error) {
		undone := models.Import{WorkspaceID: workspace.ID, Kind: "organizations", FileName: "orgs.csv", ImporterID: owner.ID}
		if err := model.Create(ctx, &undone); err != nil {
			return undone, err
		}
		if err := model.Update(ctx, &undone, db.Values{"undone_at": client.Now()}); err != nil {
			return undone, err
		}
		return undone, model.Update(ctx, &imported, db.Values{"import_id": undone.ID, "deleted_at": client.Now()})
	})

	trashed(client, owner, 0)
	restore(client, owner, "contact", twin.ID).AssertNotFound()
	restore(client, owner, "contact", erased.ID).AssertNotFound()
	restore(client, owner, "organization", imported.ID).AssertNotFound()
}

func TestDeletingOffersUndoAndATaskWaitsForItsDeal(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 1_000, nil)
	reseller := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	client.ActingAs(&owner).From("/activities").Post("/activities", url.Values{
		"kind": {"task"}, "subject": {"Call the finance lead"}, "due_at": {"2026-12-10T09:00"}, "deal_id": {deal.ID.String()},
	}).AssertRedirectBackWithoutErrors()
	task := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("subject", "Call the finance lead").First(ctx)
	})

	client.ActingAs(&owner).From("/activities").Delete("/activities/"+task.ID.String()).
		AssertFlash("undo", "/records/activity/"+task.ID.String()+"/restoration")
	client.ActingAs(&owner).Delete("/deals/"+deal.ID.String()).
		AssertFlash("undo", "/records/deal/"+deal.ID.String()+"/restoration")
	client.ActingAs(&owner).Delete("/partners/" + reseller.ID.String()).AssertRedirect("/partners")
	trashed(client, owner, 3)

	restore(client, owner, "activity", task.ID).AssertInvalidMessage("record", "Restore the deal Payroll first.")
	restore(client, owner, "deal", deal.ID).AssertRedirectBack().AssertValid()
	restore(client, owner, "activity", task.ID).AssertRedirectBack().AssertValid()
	restore(client, owner, "partner", reseller.ID).AssertRedirectBack().AssertValid()
	trashed(client, owner, 0)
	client.ActingAs(&owner).Get("/partners/" + reseller.ID.String()).AssertOK()
}

func TestARestoredTeamGivesBackWhatItsMembersSaw(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	mate := tests.MemberOf(t, client, workspace, models.RoleMember)
	tests.Deal(t, client, workspace, mate, "Mate's", 1_000, nil)
	setVisibility(t, client, workspace, models.VisibleToTeam)
	visible := func(n int) {
		t.Helper()
		client.ActingAs(&member).Get("/deals?view=list").AssertInertiaMatches(func(props *webtest.JSON) { props.Count("deals.data", n) })
	}
	client.ActingAs(&owner).From("/settings/access").Post("/teams", url.Values{
		"name": {"North"}, "member_ids[]": {member.ID.String(), mate.ID.String()},
	}).AssertRedirectBack()
	team := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Team, error) {
		return model.Query[models.Team]().WhereEq("workspace_id", workspace.ID).WhereEq("name", "North").First(ctx)
	})
	visible(1)

	client.ActingAs(&owner).From("/settings/access").Delete("/teams/"+team.ID.String()).
		AssertFlash("undo", "/records/team/"+team.ID.String()+"/restoration")
	visible(0)
	client.ActingAs(&owner).Get("/settings/trash").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("trashed", 1).Equals("trashed.0.entity", "team").Equals("trashed.0.deleter_name", owner.Name)
	})
	trashed(client, member, 0)
	restore(client, member, "team", team.ID).AssertNotFound()

	client.ActingAs(&owner).From("/settings/access").Post("/teams", url.Values{"name": {"north"}}).AssertRedirectBack()
	restore(client, owner, "team", team.ID).AssertInvalidMessage("record", "Another team is called North. Rename it, then restore this one.")
	other := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Team, error) {
		return model.Query[models.Team]().WhereEq("workspace_id", workspace.ID).WhereEq("name", "north").First(ctx)
	})
	client.ActingAs(&owner).From("/settings/access").Put("/teams/"+other.ID.String(), url.Values{"name": {"South"}}).AssertRedirectBack()

	restore(client, owner, "team", team.ID).AssertRedirectBack().AssertValid()
	visible(1)
	if got := teamMembers(t, client, workspace, "North"); len(got) != 2 {
		t.Errorf("the restored team has %d members, want 2", len(got))
	}
}

func TestARestoredAutomationKeepsItsSwitchAndASequenceResumesItsEnrollments(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	contact := tests.Contact(t, client, workspace, "Amani", new("amani@client.co.ke"))
	automation := createAutomation(t, client, owner, workspace, map[string]any{
		"name": "Welcome", "trigger": "deal.created", "active": true,
		"actions": []map[string]any{{"kind": "create_task", "subject": "Call about {{deal.title}}", "due_in_days": 1}},
	})
	client.ActingAs(&owner).From("/automations").PostJSON("/sequences", map[string]any{
		"name": "Onboarding", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{{"wait_days": 3, "channel": "email", "subject": "Welcome", "body": "Glad to have you."}},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	client.ActingAs(&owner).From("/contacts/"+contact.ID.String()).
		Post("/sequences/"+sequence.ID.String()+"/enrollments", url.Values{"contact_id": {contact.ID.String()}}).AssertRedirectBack()
	enrollment := func() models.SequenceEnrollment {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
			return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).First(ctx)
		})
	}

	client.ActingAs(&owner).From("/automations").Delete("/automations/" + automation.ID.String()).AssertRedirectBack()
	client.ActingAs(&owner).From("/automations").Delete("/sequences/" + sequence.ID.String()).AssertRedirectBack()
	tests.Deal(t, client, workspace, owner, "While deleted", 1_000, nil)
	if runs := runsOf(t, client, workspace); len(runs) != 0 {
		t.Fatalf("a deleted automation ran %d times", len(runs))
	}
	if stopped := enrollment(); stopped.Status != "stopped" {
		t.Fatalf("deleting the sequence left its enrollment %s", stopped.Status)
	}
	trashed(client, owner, 2)

	restore(client, owner, "automation", automation.ID).AssertRedirectBack().AssertValid()
	restore(client, owner, "sequence", sequence.ID).AssertRedirectBack().AssertValid()

	tests.Deal(t, client, workspace, owner, "After restoring", 1_000, nil)
	if runs := runsOf(t, client, workspace); len(runs) != 1 {
		t.Errorf("the restored automation ran %d times, want 1", len(runs))
	}
	if resumed := enrollment(); resumed.Status != "active" || resumed.NextRunAt == nil || resumed.StoppedReason != nil {
		t.Errorf("the enrollment after restoring = %s, next run %v", resumed.Status, resumed.NextRunAt)
	}
}

func fakeEmbeddings(fake *fakeRouter, calls *[][]string) {
	topics := [][]string{{"payroll", "salar", "wage"}, {"fleet", "truck", "vehicle"}}
	fake.http.Respond("openrouter.test/api/v1/embeddings", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		_ = json.Unmarshal(req.Body, &body)
		*calls = append(*calls, body.Input)

		data := make([]map[string]any, 0, len(body.Input))
		for index, text := range body.Input {
			vector := make([]float32, 3072)
			vector[2] = 0.2
			for topic, words := range topics {
				for _, word := range words {
					if strings.Contains(strings.ToLower(text), word) {
						vector[topic] = 1
					}
				}
			}
			data = append(data, map[string]any{"index": index, "embedding": vector})
		}

		return httpclienttest.JSON(map[string]any{"model": body.Model, "data": data, "usage": map[string]any{"prompt_tokens": 10}})
	}))
}

func searchHits(t *testing.T, client *laraveltest.Client, user models.User, query string) []map[string]any {
	t.Helper()

	results := client.ActingAs(&user).GetJSON("/search?q=" + url.QueryEscape(query)).AssertOK().JSON[map[string]any]()["results"].([]any)
	hits := make([]map[string]any, 0, len(results))
	for _, result := range results {
		hits = append(hits, result.(map[string]any))
	}

	return hits
}

func TestSearchFindsByMeaningAfterTheWordMatches(t *testing.T) {
	client, fake := withRouter(t)
	var calls [][]string
	fakeEmbeddings(fake, &calls)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	contact := tests.Contact(t, client, workspace, "Achieng", nil)
	deal := tests.Deal(t, client, workspace, owner, "Payroll rollout", 5_000, nil)
	client.ActingAs(&owner).From("/activities").Post("/activities", url.Values{
		"kind": {"note"}, "subject": {"Call notes"}, "body": {"They want salary processing for 300 staff."}, "contact_id": {contact.ID.String()},
	}).AssertRedirectBackWithoutErrors()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		subject := "Truck tracking quote"
		message := models.Message{
			WorkspaceID: workspace.ID, Channel: models.ChannelEmail, Direction: "inbound", Provider: "test", Subject: &subject,
			Status: models.MessageDelivered, SentAt: client.Now(), ContactID: &contact.ID,
		}
		return message, model.Create(ctx, &message)
	})

	if err := ai.EmbedChanged(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatal("records were embedded while AI was off")
	}
	if hits := searchHits(t, client, owner, "salaries"); len(hits) != 0 {
		t.Errorf("with AI off, a search with no word match found %v", hits)
	}

	enableAI(t, client, workspace)
	if err := ai.EmbedChanged(client.Context()); err != nil {
		t.Fatal(err)
	}
	embedded := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return db.SelectOne[int](ctx, "SELECT count(*) FROM embeddings WHERE workspace_id = ?", workspace.ID)
	})
	if embedded < 4 {
		t.Fatalf("%d records were embedded, want the contact, deal, note and message", embedded)
	}

	meaning := searchHits(t, client, owner, "salaries")
	if len(meaning) < 2 || meaning[0]["match"] != "meaning" {
		t.Fatalf("a search for salaries found %v", meaning)
	}
	if closest, farthest := meaning[0]["score"].(float64), meaning[len(meaning)-1]["score"].(float64); closest <= farthest || closest > 1 {
		t.Errorf("meaning matches should carry a closeness from 0 to 1, nearest first: %v then %v", closest, farthest)
	}
	top := []string{fmt.Sprint(meaning[0]["title"]), fmt.Sprint(meaning[1]["title"])}
	if !slices.Contains(top, "Payroll rollout") || !slices.Contains(top, "Call notes") {
		t.Errorf("the closest meanings should be the payroll deal and note, got %v", top)
	}
	for _, hit := range meaning {
		if hit["title"] == "Call notes" && hit["url"] != "/contacts/"+contact.ID.String() {
			t.Errorf("a note opens its record, got %v", hit["url"])
		}
	}

	words := searchHits(t, client, owner, "payroll")
	if words[0]["match"] != "words" || words[0]["id"] != deal.ID.String() {
		t.Fatalf("the word match must come first: %v", words)
	}
	for _, hit := range words[1:] {
		if hit["id"] == deal.ID.String() {
			t.Error("a word match was repeated as a meaning match")
		}
	}

	setVisibility(t, client, workspace, models.VisibleToOwner)
	for _, hit := range searchHits(t, client, member, "salaries") {
		if hit["id"] == deal.ID.String() {
			t.Error("a member found a deal they cannot see by its meaning")
		}
	}

	before := len(calls)
	searchHits(t, client, owner, "salaries")
	if err := ai.EmbedChanged(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != before {
		t.Errorf("an unchanged workspace and a repeated query made %d more embedding calls", len(calls)-before)
	}

	client.Travel(time.Minute)
	page := "/deals/" + deal.ID.String()
	client.ActingAs(&owner).From(page).Put(page, url.Values{"title": {"Payroll rollout for 12 branches"}, "owner_id": {owner.ID.String()}}).AssertRedirectBackWithoutErrors()
	if err := ai.EmbedChanged(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(calls) != before+1 || len(calls[before]) != 1 || !strings.Contains(calls[before][0], "12 branches") {
		t.Errorf("only the edited deal should be embedded again, calls = %v", calls[before:])
	}
}

func TestEverySortableColumnSortsBothWays(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.EnablePartners(t, client, workspace)
	partner := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	tests.Deal(t, client, workspace, owner, "Branch laptops", 50_000, &partner.ID)
	tests.Deal(t, client, workspace, owner, "Printers", 20_000, nil)
	tests.Organization(t, client, workspace, "Kilimo Traders")
	tests.Contact(t, client, workspace, "Grace", nil)
	tests.Product(t, client, workspace, "LAP-B", 95_000)

	lists := map[string][]string{
		"/deals?view=list": {"title", "organization", "stage", "status", "owner", "close", "value", "updated", "created"},
		"/organizations":   {"name", "city", "contact", "owner", "updated", "created"},
		"/contacts":        {"name", "organization", "email", "phone", "owner", "updated", "created"},
		"/partners":        {"name", "status", "rate", "manager", "open", "won", "owed", "joined", "created"},
		"/products":        {"name", "code", "billed", "price", "created"},
		"/commissions":     {"deal", "partner", "status", "rate", "amount", "created"},
	}
	for list, columns := range lists {
		joiner := "?"
		if strings.Contains(list, "?") {
			joiner = "&"
		}
		for _, column := range columns {
			for _, dir := range []string{"asc", "desc"} {
				client.ActingAs(&owner).Get(tests.Path(workspace, list+joiner+"sort="+column+"&dir="+dir+"&per_page=10")).AssertOK()
			}
		}
	}
}

func TestContactsAndOrganizationsAreScoredFromWhatHappened(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	warm := tests.Contact(t, client, workspace, "Wanjiku", new("wanjiku@kilimo.co.ke"))
	cold := tests.Contact(t, client, workspace, "Baraka", nil)
	buyer := tests.Organization(t, client, workspace, "Kilimo Traders")
	client.Freeze()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		if _, err := db.Exec(ctx, "UPDATE contacts SET organization_id = ? WHERE workspace_id = ? AND id = ?", buyer.ID, workspace.ID, warm.ID); err != nil {
			return 0, err
		}
		now := client.Now()
		for index := range 3 {
			message := models.Message{WorkspaceID: workspace.ID, Channel: models.ChannelEmail, Direction: "inbound", Provider: "test",
				ExternalID: new(fmt.Sprintf("score-%d", index)), SentAt: now.Add(-time.Duration(index+1) * 24 * time.Hour), ContactID: &warm.ID, Status: "received"}
			if err := model.Create(ctx, &message); err != nil {
				return 0, err
			}
		}
		meeting := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityMeeting, Subject: "Demo", CreatorID: owner.ID, ContactID: &warm.ID, CompletedAt: &now}
		return 0, model.Create(ctx, &meeting)
	})
	deal := tests.Deal(t, client, workspace, owner, "Printers", 50_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		return db.Exec(ctx, "UPDATE deals SET contact_id = ?, organization_id = ? WHERE workspace_id = ? AND id = ?", warm.ID, buyer.ID, workspace.ID, deal.ID)
	})

	client.ActingAs(&owner).Get(tests.Path(workspace, "/contacts/"+warm.ID.String())).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("extras.score.score", float64(65)).Equals("extras.score.reasons", "3 replies this month, 1 call or meeting lately, in touch this week, an open deal")
	})
	if err := actions.ScoreRecords(client.Context()); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&owner).Get(tests.Path(workspace, "/contacts?sort=score&dir=desc")).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("contacts.data.0.id", warm.ID.String()).Equals("contacts.data.0.score", float64(65)).Equals("contacts.data.1.score", float64(0))
	})
	client.ActingAs(&owner).Get(tests.Path(workspace, "/contacts?hot=1")).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("contacts.data", 1)
	})
	client.ActingAs(&owner).Get(tests.Path(workspace, "/organizations?sort=score&dir=desc")).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("organizations.data.0.id", buyer.ID.String()).Equals("organizations.data.0.score", float64(55))
	})
	history := tests.Events(t, client, workspace, cold.ID)
	if len(history) != 1 {
		t.Errorf("scoring must not write to a record's history: %+v", history)
	}

	page := tests.Path(workspace, "/contacts/"+warm.ID.String())
	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+warm.ID.String()+"/ai/fit"), nil).AssertInvalid("ai")
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/forms")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"ideal_customer": "Traders who buy printers"}).AssertRedirectBack()
	fake.replies = []any{fake.text(map[string]any{"fit": "strong", "why": "A trader with an open printer deal."})}
	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+warm.ID.String()+"/ai/fit"), nil).AssertRedirect(page)
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("extras.fit.kind", "qualification")
	})
}
