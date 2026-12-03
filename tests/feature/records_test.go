package feature_test

import (
	"context"
	"net/url"
	"slices"
	"testing"
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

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
