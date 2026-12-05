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
	"uuid"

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
	form := map[string]any{"name": "Website enquiries", "title": "Get in touch",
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
	if contact.FirstName != "Wanjiku" || contact.OwnerID == nil || *contact.OwnerID != member.ID || contact.CompanyID == nil || contact.Phone == nil {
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
	client.ActingAs(&member).From("/settings/workspace").Upload("/settings/brand", url.Values{"brand_color": {"#C2410C"}}, webtest.File{Field: "logo", Name: "logo.png", Content: logo.Bytes()}).
		AssertForbidden()
	client.ActingAs(&owner).From("/settings/workspace").Upload("/settings/brand", url.Values{"brand_color": {"orange"}}, webtest.File{Field: "logo", Name: "logo.png", Content: logo.Bytes()}).
		AssertInvalid("brand_color")
	client.ActingAs(&owner).From("/settings/workspace").Upload("/settings/brand", url.Values{"brand_color": {"#C2410C"}}, webtest.File{Field: "logo", Name: "logo.svg", Content: []byte("<svg/>")}).
		AssertInvalid("logo")
	client.ActingAs(&owner).From("/settings/workspace").Upload("/settings/brand", url.Values{"brand_color": {"#C2410C"}}, webtest.File{Field: "logo", Name: "logo.png", Content: logo.Bytes()}).
		AssertRedirect("/settings/workspace")

	branded := client.NewBrowser().Get("/f/"+form.Token).AssertProp("form.brand.color", "#c2410c")
	logoURL := branded.Prop[string]("form.brand.logo")
	if !strings.HasPrefix(logoURL, "/logos/"+workspace.ID.String()+"?v=") {
		t.Fatalf("logo = %q", logoURL)
	}
	client.NewBrowser().Get(logoURL).AssertOK()

	client.ActingAs(&owner).From("/settings/workspace").Post("/settings/brand", url.Values{"brand_color": {""}, "remove_logo": {"1"}}).AssertRedirect("/settings/workspace")
	client.NewBrowser().Get(logoURL).AssertNotFound()
	client.NewBrowser().Get("/f/" + form.Token).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("form.brand.color", nil).Equals("form.brand.logo", nil)
	})
}

func TestEachFormAsksItsOwnQuestionsAndFilesTheAnswers(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stage := tests.Stages(t, client, workspace)[0]
	type made struct {
		budget, branches, timeline models.CustomField
		options                    []models.CustomFieldOption
	}
	fields := tests.Scoped(t, client, workspace, func(ctx context.Context) (made, error) {
		var out made
		out.budget = models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityContact, Key: "budget", Label: "Budget", Kind: models.FieldNumber}
		out.branches = models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityCompany, Key: "branches", Label: "Branches", Kind: models.FieldChoice}
		out.timeline = models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityDeal, Key: "timeline", Label: "Timeline", Kind: models.FieldText}
		for _, field := range []*models.CustomField{&out.budget, &out.branches, &out.timeline} {
			if err := model.Create(ctx, field); err != nil {
				return out, err
			}
		}
		for position, label := range []string{"One", "2 to 10", "Over 10"} {
			option := models.CustomFieldOption{WorkspaceID: workspace.ID, CustomFieldID: out.branches.ID, Label: label, Position: int32(position)}
			if err := model.Create(ctx, &option); err != nil {
				return out, err
			}
			out.options = append(out.options, option)
		}
		return out, nil
	})
	page := tests.Path(workspace, "/settings/forms")
	questions := []map[string]any{
		{"kind": "name", "label": "Full name", "placeholder": "Jane Doe"},
		{"kind": "email", "label": "Work email"},
		{"kind": "custom", "custom_field_id": fields.branches.ID, "label": "How many branches?", "required": true},
		{"kind": "phone", "label": "Mobile", "required": true},
		{"kind": "company", "label": "Business name"},
		{"kind": "custom", "custom_field_id": fields.budget.ID, "label": "Rough budget", "placeholder": "In shillings"},
		{"kind": "custom", "custom_field_id": fields.timeline.ID, "label": "When do you need it?"},
		{"kind": "message", "label": "What are you looking for?"},
	}
	base := map[string]any{"name": "Site", "title": "Let's talk", "assignment": "fixed", "owner_id": owner.ID, "active": true, "submit_label": "Request a call"}
	with := func(changes map[string]any) map[string]any {
		out := map[string]any{}
		for key, value := range base {
			out[key] = value
		}
		for key, value := range changes {
			out[key] = value
		}
		return out
	}
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), with(map[string]any{"fields": questions})).AssertInvalid("fields")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), with(map[string]any{"fields": questions[1:], "creates_deal": true, "pipeline_stage_id": stage.ID})).
		AssertInvalid("fields")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), with(map[string]any{"fields": append(questions, questions[2]), "creates_deal": true, "pipeline_stage_id": stage.ID})).
		AssertInvalid("fields")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), with(map[string]any{"fields": questions, "creates_deal": true, "pipeline_stage_id": stage.ID})).
		AssertRedirect(page)
	form := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Form, error) {
		return model.Query[models.Form]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	var ids []string
	client.NewBrowser().Get("/f/" + form.Token).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("form.submit_label", "Request a call").Count("form.fields", 8).
			Equals("form.fields.0.label", "Full name").Equals("form.fields.0.required", true).Equals("form.fields.1.required", true).
			Equals("form.fields.2.input", "choice").Equals("form.fields.2.options.1.label", "2 to 10").
			Equals("form.fields.5.input", "number").Equals("form.fields.5.placeholder", "In shillings")
	})
	fieldsOnForm := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.FormField, error) {
		return model.Query[models.FormField]().WhereEq("workspace_id", workspace.ID).WhereEq("form_id", form.ID).OrderBy("position").Get(ctx)
	})
	for _, field := range fieldsOnForm {
		ids = append(ids, field.ID.String())
	}

	missing := submitLead(client.NewBrowser(), form, map[string]any{"name": "Amina", "email": "amina@kilimo.co.ke"}).AssertUnprocessable().JSON[map[string]any]()
	errors := fmt.Sprint(missing["errors"])
	if !strings.Contains(errors, "phone") || !strings.Contains(errors, "answers."+ids[2]) || !strings.Contains(errors, "Please fill this in.") {
		t.Errorf("required questions = %s", errors)
	}
	submitLead(client.NewBrowser(), form, map[string]any{"name": "Amina", "email": "amina@kilimo.co.ke", "phone": "+254712000111",
		"answers": map[string][]string{ids[2]: {"Not an option"}}}).AssertUnprocessable()
	submitLead(client.NewBrowser(), form, map[string]any{"name": "Amina", "email": "amina@kilimo.co.ke", "phone": "+254712000111",
		"answers": map[string][]string{ids[2]: {fields.options[1].ID.String()}, ids[5]: {"lots"}}}).AssertUnprocessable()
	submitLead(client.NewBrowser(), form, map[string]any{"name": "Amina", "email": "amina@kilimo.co.ke", "phone": "+254712000111", "company": "Kilimo Ltd",
		"message": "Printers for every branch",
		"answers": map[string][]string{ids[2]: {fields.options[1].ID.String()}, ids[5]: {"250000"}, ids[6]: {"Before March"}}}).AssertOK()

	type stored struct {
		Label string `json:"label"`
		Value string `json:"value"`
		Owner string `json:"owner"`
	}
	values := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]stored, error) {
		return db.Select[stored](ctx, `SELECT f.label, coalesce(o.label, v.text_value, v.number_value::text, '') AS value,
                CASE WHEN v.contact_id IS NOT NULL THEN 'contact' WHEN v.company_id IS NOT NULL THEN 'company' ELSE 'deal' END AS owner
            FROM custom_field_values v JOIN custom_fields f ON f.workspace_id = v.workspace_id AND f.id = v.custom_field_id
            LEFT JOIN custom_field_options o ON o.workspace_id = v.workspace_id AND o.id = v.option_id
            WHERE v.workspace_id = ? ORDER BY f.label`, workspace.ID)
	})
	got := fmt.Sprint(values)
	if len(values) != 3 || !strings.Contains(got, "{Branches 2 to 10 company}") || !strings.Contains(got, "{Budget 250000") ||
		!strings.Contains(got, "{Timeline Before March deal}") {
		t.Errorf("answers were filed as %s", got)
	}
	note := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityNote).First(ctx)
	})
	if note.Body == nil || !strings.Contains(*note.Body, "How many branches?: 2 to 10") || !strings.Contains(*note.Body, "Printers for every branch") {
		t.Errorf("note = %v", note.Body)
	}
}

func TestAnAnonymousSubmissionNeverSpeaksForAnAddressItDidNotType(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	form := leadForm(t, client, owner, workspace, map[string]any{"consent_text": "Email me offers"})
	known := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		email, phone := "achieng@client.co.ke", "+254711000333"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Achieng", Email: &email, Phone: &phone}
		return contact, model.Create(ctx, &contact)
	})
	phoneless := tests.Contact(t, client, workspace, "Baraka", new("baraka@client.co.ke"))

	submitLead(client, form, map[string]any{"name": "Someone", "email": "someone@else.example", "phone": "0711 000 333", "consented": true}).AssertOK()
	submitLead(client, form, map[string]any{"name": "Baraka", "email": "baraka@client.co.ke", "phone": "0722 000 444", "message": "Call me"}).AssertOK()

	consentsOf := func(contactID uuid.UUID) []models.Consent {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Consent, error) {
			return model.Query[models.Consent]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contactID).Get(ctx)
		})
	}
	if granted := consentsOf(known.ID); len(granted) != 0 {
		t.Errorf("consent typed against another email reached the stored one: %+v", granted)
	}
	submitted := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Query[models.Contact]().WhereEq("workspace_id", workspace.ID).WhereEq("email", "someone@else.example").First(ctx)
	})
	if submitted.ID == known.ID || len(consentsOf(submitted.ID)) != 1 {
		t.Errorf("the typed email gets its own contact and its own consent: %+v", submitted)
	}

	unchanged := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		return model.Find[models.Contact](ctx, phoneless.ID)
	})
	if unchanged.Phone != nil {
		t.Errorf("an unverified phone was written onto the contact: %v", *unchanged.Phone)
	}
	notes := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", phoneless.ID).Get(ctx)
	})
	if len(notes) != 1 || notes[0].Body == nil || !strings.Contains(*notes[0].Body, "Phone as typed: 0722 000 444") {
		t.Errorf("the typed phone stays on the intake note for staff: %+v", notes)
	}
}
