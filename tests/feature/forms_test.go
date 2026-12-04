package feature_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/models"
	"app/tests"
)

func leadForm(t *testing.T, client *laraveltest.Client, owner models.User, workspace models.Workspace, settings map[string]any) models.Form {
	t.Helper()
	page := tests.Path(workspace, "/settings/forms")
	form := map[string]any{"name": "Website enquiries", "title": "Get in touch", "ask_phone": true, "ask_company": true, "ask_message": true,
		"assignment": "fixed", "owner_id": owner.ID, "active": true}
	for key, value := range settings {
		form[key] = value
	}
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), form).AssertRedirect(page)

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Form, error) {
		return model.Query[models.Form]().WhereEq("workspace_id", workspace.ID).OrderByDesc("created_at").OrderByDesc("id").First(ctx)
	})
}

func submitLead(client *laraveltest.Client, form models.Form, fields map[string]any) *webtest.Response {
	return client.WithHeader("Accept", "application/json").PostJSON("/f/"+form.Token, fields)
}

func TestAWebFormTurnsAVisitorIntoAnAssignedLead(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]

	client.ActingAs(&member).From(tests.Path(workspace, "/settings/forms")).PostJSON(tests.Path(workspace, "/forms"), map[string]any{
		"name": "Sneaky", "title": "Hi", "assignment": "fixed", "owner_id": member.ID,
	}).AssertForbidden()
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/forms")).PostJSON(tests.Path(workspace, "/forms"), map[string]any{
		"name": "No owner", "title": "Hi", "assignment": "fixed",
	}).AssertInvalid("owner_id")
	form := leadForm(t, client, owner, workspace, map[string]any{
		"owner_id": member.ID, "creates_deal": true, "pipeline_stage_id": stage.ID, "consent_text": "Email me offers", "thanks": "Asante! We will call you.",
	})

	client.Get("/f/" + form.Token).AssertOK().AssertInertia("forms/Public").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("form.title", "Get in touch").Equals("form.workspace", "Acme").Missing("form.owner_id")
	})
	client.Get("/f/nonsense").AssertNotFound()
	submitLead(client, form, map[string]any{"name": "Wanjiku"}).AssertInvalid("email")

	submitLead(client, form, map[string]any{
		"name": "Wanjiku Kamau", "email": "Wanjiku@Kilimo.co.ke", "phone": "+254 711 000 900", "company": "Kilimo Traders",
		"message": "We need 20 receipt printers.", "consented": true, "page_url": "https://kilimo.example/contact",
	}).AssertOK().AssertJSONPath("message", "Asante! We will call you.")

	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).WhereEq("email", "wanjiku@kilimo.co.ke").First(ctx)
	})
	if contact.FirstName != "Wanjiku" || contact.OwnerID == nil || *contact.OwnerID != member.ID || contact.OrganizationID == nil || contact.Phone == nil {
		t.Fatalf("contact = %+v", contact)
	}
	deal := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).First(ctx)
	})
	if deal.OwnerID != member.ID || deal.PipelineStageID != stage.ID || !strings.Contains(deal.Title, "Kilimo Traders") {
		t.Errorf("deal = %+v", deal)
	}
	notes := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("deal_id", deal.ID).Get(ctx)
	})
	if len(notes) != 1 || notes[0].Body == nil || !strings.Contains(*notes[0].Body, "20 receipt printers") || !strings.Contains(*notes[0].Body, "kilimo.example") {
		t.Errorf("notes = %+v", notes)
	}
	consents := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Consent, error) {
		return model.Query[models.Consent]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).Get(ctx)
	})
	if len(consents) != 1 || consents[0].Status != "granted" || consents[0].Channel != "email" {
		t.Errorf("consents = %+v", consents)
	}
	if leads := notificationsOf(t, client, workspace, member, "lead_received"); len(leads) != 1 || !strings.Contains(leads[0].URL, deal.ID.String()) {
		t.Errorf("the assignee hears about the lead: %+v", leads)
	}

	submitLead(client, form, map[string]any{"name": "Wanjiku K", "email": "wanjiku@kilimo.co.ke", "message": "Following up"}).AssertOK()
	submitLead(client, form, map[string]any{"name": "Bot", "email": "bot@spam.example", "website": "https://spam.example"}).AssertOK()
	counts := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]int, error) {
		contacts, err := model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).Count(ctx)
		if err != nil {
			return nil, err
		}
		submissions, err := model.Query[models.FormSubmission]().WhereEq("workspace_id", workspace.ID).Count(ctx)
		return []int{contacts, submissions}, err
	})
	if fmt.Sprint(counts) != "[1 2]" {
		t.Errorf("contacts and submissions = %v, want the returning visitor matched and the bot ignored", counts)
	}
	client.ActingAs(&owner).Get(tests.Path(workspace, "/settings/forms")).AssertOK().AssertInertia("settings/Forms").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("forms", 1).Equals("forms.0.submissions", float64(2))
	})

	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/forms")).Delete(tests.Path(workspace, "/forms/"+form.ID.String())).AssertRedirect(tests.Path(workspace, "/settings/forms"))
	client.Get("/f/" + form.Token).AssertNotFound()
}

func TestRoundRobinFormsTakeTurnsAndTheAssistantJudgesTheFit(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	first := tests.MemberOf(t, client, workspace, models.RoleMember)
	second := tests.MemberOf(t, client, workspace, models.RoleMember)
	enableAI(t, client, workspace)
	team := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Team, error) {
		team := models.Team{WorkspaceID: workspace.ID, Name: "Inside sales"}
		if err := model.Create(ctx, &team); err != nil {
			return team, err
		}
		for _, member := range []models.User{first, second} {
			if _, err := db.Exec(ctx, "INSERT INTO team_members (workspace_id, team_id, user_id, created_at, updated_at) VALUES (?, ?, ?, now(), now())", workspace.ID, team.ID, member.ID); err != nil {
				return team, err
			}
		}
		return team, nil
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/forms")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{
		"ideal_customer": "Schools with more than 500 pupils",
	}).AssertRedirectBack()
	form := leadForm(t, client, owner, workspace, map[string]any{"assignment": "round_robin", "team_id": team.ID, "owner_id": nil})

	owners := []string{}
	for index := range 3 {
		fake.replies = []any{fake.text(map[string]any{"fit": "strong", "why": "A large school."})}
		submitLead(client, form, map[string]any{"name": fmt.Sprintf("Lead %d", index), "email": fmt.Sprintf("lead%d@school.example", index), "message": "We have 900 pupils."}).AssertOK()
		contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
			return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).WhereEq("email", fmt.Sprintf("lead%d@school.example", index)).First(ctx)
		})
		owners = append(owners, contact.OwnerID.String())
	}
	if owners[0] == owners[1] || owners[0] != owners[2] || (owners[0] != first.ID.String() && owners[0] != second.ID.String()) {
		t.Errorf("owners = %v, want the two team members in turn", owners)
	}
	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "Schools with more than 500 pupils") || !strings.Contains(prompt, "900 pupils") {
		t.Errorf("the fit is judged against the workspace's own words: %s", prompt)
	}
	fits := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("subject", "Lead fit: strong").Get(ctx)
	})
	if len(fits) != 3 {
		t.Errorf("each lead gets its fit on the timeline: %d", len(fits))
	}
}

func TestAWorkspaceBrandsItsPublicForms(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	settings := tests.Path(workspace, "/settings/forms")
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/forms"), map[string]any{
		"name": "Site", "title": "Talk to us", "assignment": "fixed", "owner_id": owner.ID, "active": true,
	}).AssertRedirect(settings)
	form := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Form, error) {
		return model.Query[models.Form]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	client.NewBrowser().Get("/f/" + form.Token).AssertInertia("forms/Public").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("form.brand.name", "Acme").Equals("form.brand.color", nil).Equals("form.brand.logo", nil)
	})

	var logo bytes.Buffer
	if err := png.Encode(&logo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&member).From("/settings").Upload("/settings/brand", url.Values{"brand_color": {"#C2410C"}}, webtest.File{Field: "logo", Name: "logo.png", Content: logo.Bytes()}).
		AssertForbidden()
	client.ActingAs(&owner).From("/settings").Upload("/settings/brand", url.Values{"brand_color": {"orange"}}, webtest.File{Field: "logo", Name: "logo.png", Content: logo.Bytes()}).
		AssertInvalid("brand_color")
	client.ActingAs(&owner).From("/settings").Upload("/settings/brand", url.Values{"brand_color": {"#C2410C"}}, webtest.File{Field: "logo", Name: "logo.svg", Content: []byte("<svg/>")}).
		AssertInvalid("logo")
	client.ActingAs(&owner).From("/settings").Upload("/settings/brand", url.Values{"brand_color": {"#C2410C"}}, webtest.File{Field: "logo", Name: "logo.png", Content: logo.Bytes()}).
		AssertRedirect("/settings")

	branded := client.NewBrowser().Get("/f/"+form.Token).AssertProp("form.brand.color", "#c2410c")
	logoURL := branded.Prop[string]("form.brand.logo")
	if !strings.HasPrefix(logoURL, "/logos/"+workspace.ID.String()+"?v=") {
		t.Fatalf("logo = %q", logoURL)
	}
	client.NewBrowser().Get(logoURL).AssertOK()

	client.ActingAs(&owner).From("/settings").Post("/settings/brand", url.Values{"brand_color": {""}, "remove_logo": {"1"}}).AssertRedirect("/settings")
	client.NewBrowser().Get(logoURL).AssertNotFound()
	client.NewBrowser().Get("/f/" + form.Token).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("form.brand.color", nil).Equals("form.brand.logo", nil)
	})
}
