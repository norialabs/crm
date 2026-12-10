package feature_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"
	"go.laravel.com/workflow"

	"app/ai"
	"app/calls"
	"app/jobs"
	"app/models"
	"app/prospecting"
	"app/tests"
)

func TestOutreachTracksFirstMessageFollowUpAndOptOut(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	other, elsewhere := tests.OwnerWithWorkspace(t, client, "Elsewhere")
	stages := tests.Stages(t, client, workspace)
	company := tests.Company(t, client, workspace, "New prospect")
	phone := "+254711000601"
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return company, model.Update(ctx, &company, map[string]any{"phone": phone})
	})
	page := tests.Path(workspace, "/outreach")
	client.ActingAs(&owner).Get(page + "?company=" + company.ID.String()).AssertInertia("outreach/Index")
	input := map[string]any{
		"company_id": company.ID, "channel": "whatsapp", "draft": "Hi, would you like a quote?",
		"first_stage_id": stages[0].ID, "reply_stage_id": stages[1].ID,
	}
	entry := client.ActingAs(&owner).PostJSON(page, input).AssertCreated().JSON[models.OutreachEntry]()
	action := page + "/" + entry.ID.String()
	client.ActingAs(&other).PostJSON(tests.Path(elsewhere, "/outreach/"+entry.ID.String()+"/sent"), map[string]any{"body": input["draft"]}).AssertNotFound()
	for range 2 {
		client.ActingAs(&owner).PostJSON(action+"/sent", map[string]any{"body": input["draft"]}).AssertNoContent()
	}
	first := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
		return model.Query[models.OutreachEntry]().WhereEq("workspace_id", workspace.ID).WhereEq("id", entry.ID).First(ctx)
	})
	if first.SentAt == nil || first.DealID == nil || first.DueAt.Sub(*first.SentAt) != 72*time.Hour {
		t.Fatalf("first outreach was not scheduled correctly: %+v", first)
	}
	client.ActingAs(&owner).PostJSON(action+"/sent", map[string]any{"body": "Following up. Reply STOP to opt out.", "follow_up": true}).AssertUnprocessable()
	client.Travel(3 * 24 * time.Hour)
	client.ActingAs(&owner).PostJSON(action+"/sent", map[string]any{"body": "Following up. Reply STOP to opt out.", "follow_up": true}).AssertNoContent()
	client.ActingAs(&owner).PostJSON(action+"/reply", map[string]any{"body": "Stop!"}).AssertNoContent()
	client.ActingAs(&owner).PostJSON(page, input).AssertUnprocessable()
	logged := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).WhereEq("company_id", company.ID).
			OrderBy("sent_at").OrderBy("id").Get(ctx)
	})
	if len(logged) != 3 || logged[2].Direction != "inbound" || *logged[2].BodyText != "Stop!" {
		t.Fatalf("expected two unique sends and one reply, got %+v", logged)
	}
}

func TestPlacesReviewEnforcesTheWorkspaceMonthlyRequestCap(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"GOOGLE_MAPS_API_KEY": "fake-maps-key"}))
	http := httpclienttest.New(client)
	http.Respond("places.googleapis.com/v1/places:searchText", httpclienttest.JSON(map[string]any{"places": []any{
		map[string]any{"id": "sample", "displayName": map[string]string{"text": "Kilimo"}, "internationalPhoneNumber": "+254711000601", "rating": 4.9},
	}}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	tests.Company(t, client, workspace, "Kilimo")
	setup := tests.Path(workspace, "/outreach/settings")
	search := tests.Path(workspace, "/outreach/places")
	client.ActingAs(&owner).PutJSON(setup, map[string]any{"monthly_limit": 1, "follow_up_days": 3, "close_days": 7, "lose_deals": true}).AssertNoContent()
	client.ActingAs(&owner).PostJSON(search, map[string]string{"query": "Supplier in Nakuru"}).AssertOK().
		AssertJSONPath("results.0.id", "sample").AssertJSONPath("results.0.existing", true)
	client.ActingAs(&owner).PostJSON(search, map[string]string{"query": "Supplier in Nakuru"}).AssertUnprocessable()
}

func TestReachRepliesStopOutreachToACompanyWithoutAContact(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	secret := reachSecret(t, client, workspace)
	stages := tests.Stages(t, client, workspace)
	company := tests.Company(t, client, workspace, "Directory prospect")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return company, model.Update(ctx, &company, map[string]any{"phone": "+254711000601"})
	})
	page := tests.Path(workspace, "/outreach")
	entry := client.ActingAs(&owner).PostJSON(page, map[string]any{
		"company_id": company.ID, "channel": "whatsapp", "draft": "Would you like a quote?",
		"first_stage_id": stages[0].ID, "reply_stage_id": stages[1].ID,
	}).AssertCreated().JSON[models.OutreachEntry]()
	send := page + "/" + entry.ID.String() + "/sent"
	client.ActingAs(&owner).PostJSON(send, map[string]any{"body": entry.Draft}).AssertNoContent()

	reply := func(id, phone, text string) {
		body, _ := json.Marshal(map[string]any{
			"id": "evt_" + id, "type": "message.received",
			"data": map[string]any{"id": id, "channel": "whatsapp", "direction": "inbound", "from": phone, "text": text},
		})
		timestamp := fmt.Sprint(client.Now().Unix())
		client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(body))).
			PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", body).AssertNoContent()
	}
	readEntry := func() models.OutreachEntry {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
			return model.Query[models.OutreachEntry]().WhereEq("workspace_id", workspace.ID).WhereEq("id", entry.ID).First(ctx)
		})
	}
	client.Travel(time.Minute)
	reply("unrelated", "+1254711000601", "Stop")
	if readEntry().RepliedAt != nil {
		t.Fatal("a different country code matched the outreach recipient")
	}
	reply("interested", "254711000601", "Yes, please send one.")
	first := readEntry()
	if first.RepliedAt == nil || first.FinishedAt == nil || first.DealID == nil {
		t.Fatalf("inbound reply did not complete outreach: %+v", first)
	}
	deal := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", *first.DealID).First(ctx)
	})
	if deal.PipelineStageID != stages[1].ID {
		t.Fatal("outreach reply did not move the associated deal")
	}
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return company, model.Update(ctx, &company, map[string]any{"phone": "+254711000602"})
	})
	client.Travel(time.Minute)
	reply("opted_out", "00254 711 000 601", "STOP")
	reply("opted_out", "00254 711 000 601", "STOP")
	updated := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("id", company.ID).First(ctx)
	})
	if updated.OutreachOptedOutAt == nil || !readEntry().RepliedAt.Equal(*first.RepliedAt) {
		t.Fatal("opt-out from the original number should be recorded without rewriting the first reply")
	}
	client.ActingAs(&owner).PostJSON(send, map[string]any{"body": "Follow-up", "follow_up": true}).AssertUnprocessable()
}

func TestCallsAreLoggedOnceWithACallbackTaskAndFollowUp(t *testing.T) {
	client := tests.New(t)
	fake := queuetest.New(client, queuetest.Only(calls.FollowUpCall{}))
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, elsewhere := tests.OwnerWithWorkspace(t, client, "Elsewhere")
	rep := tests.MemberOf(t, client, workspace, models.RoleMember)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CallSettings, error) {
		settings := models.CallSettings{WorkspaceID: workspace.ID, AssigneeID: &rep.ID, CallbackTasks: true, CallbackMinutes: 45,
			MissedTemplate: new("missed_call"), TemplateLanguage: "en", StartHour: 8, EndHour: 20}
		return settings, model.Create(ctx, &settings)
	})
	missed := calls.Call{Source: "provider", ExternalID: "call-1", Direction: models.CallInbound, Outcome: models.CallNoAnswer, Phone: "+254711000601"}
	for range 2 {
		if _, err := calls.Record(client.Context(), workspace.ID, missed); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := calls.Record(client.Context(), workspace.ID, calls.Call{Source: "provider", Direction: models.CallInbound}); err == nil {
		t.Fatal("a call without the provider's id was accepted")
	}
	if got := len(fake.Pushed[calls.FollowUpCall]()); got != 1 {
		t.Fatalf("follow-up jobs = %d", got)
	}
	logged := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).OrderBy("id").Get(ctx)
	})
	if len(logged) != 2 || logged[0].Kind != models.ActivityCall || logged[1].Kind != models.ActivityTask ||
		logged[0].ContactID == nil || *logged[0].ContactID != *logged[1].ContactID || *logged[0].CallOutcome != models.CallNoAnswer {
		t.Fatalf("expected one call and one callback task linked to the same contact, got %+v", logged)
	}
	if logged[1].AssigneeID == nil || *logged[1].AssigneeID != rep.ID || logged[1].DueAt.Sub(*logged[0].CompletedAt) != 45*time.Minute {
		t.Fatalf("the callback task ignored the workspace's routing: %+v", logged[1])
	}
	stray := tests.Scoped(t, client, elsewhere, func(ctx context.Context) (int, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", elsewhere.ID).Count(ctx)
	})
	if stray != 0 {
		t.Fatalf("another workspace received %d activities", stray)
	}
}

func TestLongCallRecordingsAreSplitOnFrameBoundaries(t *testing.T) {
	frame := append([]byte{0xFF, 0xFB, 0x90, 0x64}, make([]byte, 413)...)
	var audio []byte
	for range 100 {
		audio = append(audio, frame...)
	}
	parts := ai.SplitMP3(audio, 4000)
	joined := []byte{}
	for _, part := range parts {
		if len(part) == 0 || part[0] != 0xFF || part[1] != 0xFB {
			t.Fatalf("a part does not start on a frame: % x", part[:min(4, len(part))])
		}
		joined = append(joined, part...)
	}
	if len(parts) < 10 || !slices.Equal(joined, audio) {
		t.Fatalf("expected the whole recording in frame-aligned parts, got %d parts", len(parts))
	}
}

func TestCompanyWebsiteResearchKeepsItsSourceAndRechecksBeforeSending(t *testing.T) {
	client := tests.New(t)
	http := httpclienttest.New(client)
	http.Respond("archive.org/wayback/available*", httpclienttest.JSON(map[string]any{
		"archived_snapshots": map[string]any{"closest": map[string]any{
			"available": true, "url": "https://web.archive.org/web/20260501090000/https://shop.example.test/", "timestamp": "20260501090000",
		}},
	}))
	http.Respond("web.archive.org/web/*", httpclienttest.Text("<p>Call +254711000601 or email info@shop.example.test</p>"))
	http.Respond("shop.example.test", httpclienttest.Text("<p>Buy this domain</p>").WithHeader("Content-Type", "text/html"))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	company := tests.Company(t, client, workspace, "New prospect")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return company, model.Update(ctx, &company, map[string]any{"website": "https://shop.example.test/"})
	})
	root := "/companies/" + company.ID.String()
	client.ActingAs(&owner).PostJSON(root+"/website-check", nil).AssertOK().AssertJSONPath("status", "parked")
	client.ActingAs(&owner).PostJSON(root+"/website-archive", nil).AssertOK().AssertJSONPath("emails.0", "info@shop.example.test")
	client.ActingAs(&owner).PostJSON(root+"/website-archive/contact", map[string]string{"field": "phone", "value": "+254711000601"}).AssertNoContent()
	saved := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("id", company.ID).First(ctx)
	})
	if saved.PhoneSourceURL == nil || !strings.HasPrefix(*saved.PhoneSourceURL, "https://web.archive.org/") || saved.PhoneSourceAt == nil {
		t.Fatalf("the archived detail lost its provenance: %+v", saved)
	}
	entry := client.ActingAs(&owner).PostJSON("/outreach", map[string]any{
		"company_id": company.ID, "channel": "whatsapp", "draft": "Hi there", "needs_site_problem": true,
	}).AssertCreated().JSON[models.OutreachEntry]()
	client.ActingAs(&owner).PostJSON("/outreach/"+entry.ID.String()+"/prepare", nil).AssertOK().AssertJSONPath("phone", "+254711000601")
}

func TestPublicDirectoryDiscoveryRequiresProvenanceAndSkipsExistingCompanies(t *testing.T) {
	client := tests.New(t)
	http := httpclienttest.New(client)
	http.Respond("overpass-api.de/api/interpreter", httpclienttest.JSON(map[string]any{
		"elements": []any{map[string]any{"type": "node", "id": 25, "tags": map[string]string{
			"name": "Nakuru Builders", "website": "https://builders.example.test/", "phone": "+254711000601",
		}}},
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	token := apiToken(t, client, workspace, owner, models.AbilityWrite)
	call := func(name string, arguments map[string]any) (string, bool) {
		return toolText(t, mcpCall(t, client, token, "tools/call", map[string]any{"name": name, "arguments": arguments}))
	}
	source := "https://www.openstreetmap.org/node/25"
	search := map[string]any{"town": "Nakuru", "keyword": "Builders"}
	if answer, bad := call("discover_companies", search); bad || !strings.Contains(answer, source) {
		t.Fatalf("expected a sourced company result: %s", answer)
	}
	if answer, bad := call("add_discovered_company", map[string]any{"source": source, "draft": "Hello from Acme"}); bad {
		t.Fatalf("could not accept the result: %s", answer)
	}
	if answer, bad := call("discover_companies", search); bad || strings.Contains(answer, source) {
		t.Fatalf("expected existing companies to be skipped: %s", answer)
	}
	company := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("name", "Nakuru Builders").First(ctx)
	})
	if company.DiscoverySourceURL == nil || *company.DiscoverySourceURL != source {
		t.Fatalf("wrong company source: %+v", company)
	}
}

func TestDirectoryDiscoveryKeepsBusinessesWithoutAWebsiteAndMatchesCategories(t *testing.T) {
	client := tests.New(t)
	http := httpclienttest.New(client)
	var statement string
	http.Respond("overpass-api.de/api/interpreter", httpclienttest.AnswerFunc(func(request *httpclienttest.Request) httpclienttest.Answer {
		form, _ := url.ParseQuery(string(request.Body))
		statement = form.Get("data")
		return httpclienttest.JSON(map[string]any{"elements": []any{
			map[string]any{"type": "node", "id": 31, "tags": map[string]string{"name": "Mama Njeri Hardware", "shop": "hardware", "phone": "+254711000611"}},
			map[string]any{"type": "way", "id": 32, "tags": map[string]string{"name": "Ridge Tools", "shop": "hardware", "website": "https://ridge.example.test"}},
		}})
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	client.ActingAs(&owner).PostJSON("/outreach/directory", map[string]string{"town": "Nakuru", "keyword": "hardware"}).AssertOK().AssertJSONPath("found", 2)
	if !strings.Contains(statement, `["shop"~"hardware",i]`) || strings.Contains(statement, `["website"]`) {
		t.Fatalf("the directory query should match categories and not require a website: %s", statement)
	}
	found := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Discovery, error) {
		return model.Query[models.Discovery]().WhereEq("workspace_id", workspace.ID).OrderBy("source_url").Get(ctx)
	})
	if len(found) != 2 || found[0].Website != nil || found[0].Category == nil || *found[0].Category != "hardware" {
		t.Fatalf("expected both businesses, the first without a website: %+v", found)
	}
	client.Travel(30 * 24 * time.Hour)
	company := client.ActingAs(&owner).PostJSON("/outreach/discoveries/"+found[0].ID.String()+"/accept", map[string]any{}).AssertCreated().
		JSON[models.Company]()
	client.ActingAs(&owner).PostJSON("/outreach/discoveries/"+found[0].ID.String()+"/accept", map[string]any{}).AssertUnprocessable()
	client.ActingAs(&owner).DeleteJSON("/outreach/discoveries/"+found[1].ID.String(), nil).AssertNoContent()
	client.ActingAs(&owner).PostJSON("/outreach/directory", map[string]string{"town": "Nakuru", "keyword": "hardware"}).AssertOK().AssertJSONPath("found", 0)
	saved := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("id", company.ID).First(ctx)
	})
	if saved.Website != nil || saved.Phone == nil || saved.PhoneSourceURL == nil || *saved.PhoneSourceURL != "https://www.openstreetmap.org/node/31" {
		t.Fatalf("the accepted company lost its source: %+v", saved)
	}
}

func TestScheduledDirectorySearchesRunOnTheirCadenceAndCanAddCompanies(t *testing.T) {
	client := tests.New(t)
	http := httpclienttest.New(client)
	results := []any{map[string]any{"type": "node", "id": 41, "tags": map[string]string{"name": "Lakeview Clinic", "amenity": "clinic", "phone": "+254711000621"}}}
	http.Respond("overpass-api.de/api/interpreter", httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
		return httpclienttest.JSON(map[string]any{"elements": results})
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	other, elsewhere := tests.OwnerWithWorkspace(t, client, "Elsewhere")
	search := client.ActingAs(&owner).PostJSON("/outreach/searches", map[string]any{"town": "Nakuru", "keyword": "clinic", "every_days": 2,
		"site_filter": "missing", "auto_add": true, "channel": "whatsapp"}).AssertCreated().JSON[models.DiscoverySearch]()
	client.ActingAs(&other).PutJSON(tests.Path(elsewhere, "/outreach/searches/"+search.ID.String()), map[string]any{"town": "X", "keyword": "Y",
		"every_days": 1, "site_filter": "any", "channel": "sms"}).AssertNotFound()
	companies := func() []models.Company {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Company, error) {
			return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).OrderBy("name").Get(ctx)
		})
	}
	if got := companies(); len(got) != 1 || got[0].Name != "Lakeview Clinic" || got[0].DiscoverySourceURL == nil {
		t.Fatalf("the first run should add the company: %+v", got)
	}
	results = append(results, map[string]any{"type": "node", "id": 42, "tags": map[string]string{"name": "Hilltop Clinic", "amenity": "clinic"}},
		map[string]any{"type": "node", "id": 43, "tags": map[string]string{"name": "Sited Clinic", "amenity": "clinic", "website": "https://sited.example.test"}})
	if err := prospecting.QueueDiscovery(client.Context()); err != nil {
		t.Fatal(err)
	}
	if got := companies(); len(got) != 1 {
		t.Fatalf("the search ran before it was due: %+v", got)
	}
	client.Travel(49 * time.Hour)
	if err := prospecting.QueueDiscovery(client.Context()); err != nil {
		t.Fatal(err)
	}
	if got := companies(); len(got) != 2 || got[0].Name != "Hilltop Clinic" {
		t.Fatalf("expected the new business without a website and not the one with a website: %+v", got)
	}
	ran := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.DiscoverySearch, error) {
		return model.Query[models.DiscoverySearch]().WhereEq("workspace_id", workspace.ID).WhereEq("id", search.ID).First(ctx)
	})
	if ran.LastRunAt == nil || ran.LastFound != 1 || ran.LastError != nil {
		t.Fatalf("the search did not record its run: %+v", ran)
	}
}

func TestScheduledDiscoveryRetriesAStoredDraftWithoutRediscoveringTheCompany(t *testing.T) {
	client, router := withRouter(t)
	queued := queuetest.New(client, queuetest.Only(prospecting.DiscoveryOutreachJob{}))
	results := []any{map[string]any{
		"type": "node", "id": 44, "tags": map[string]string{"name": "Lakeview Clinic", "amenity": "clinic", "phone": "+254711000621"},
	}}
	router.http.Respond("overpass-api.de/api/interpreter", httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
		return httpclienttest.JSON(map[string]any{"elements": results})
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	client.ActingAs(&owner).PostJSON("/outreach/searches", map[string]any{
		"town": "Nakuru", "keyword": "clinic", "every_days": 1, "site_filter": "missing",
		"auto_add": true, "auto_queue": true, "channel": "whatsapp",
	}).AssertCreated()
	jobs := queued.Pushed[prospecting.DiscoveryOutreachJob]()
	if len(jobs) != 1 {
		t.Fatalf("queued %d draft jobs, want 1", len(jobs))
	}
	job := jobs[0].Job
	router.replies = []any{httpclienttest.Status(503), router.text(map[string]string{"body": "Would you like a quote?"})}
	if attempt := client.Attempt(job).AssertFailed(); !attempt.Retryable {
		t.Fatal("the worker should retry a failed draft")
	}
	pending := func() models.Discovery {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Discovery, error) {
			return model.Query[models.Discovery]().WhereEq("workspace_id", workspace.ID).WhereEq("id", job.DiscoveryID).First(ctx)
		})
	}
	failed := pending()
	if failed.Status != models.DiscoveryAdded || failed.CompanyID == nil || !failed.OutreachPending {
		t.Fatalf("the draft failure should leave the accepted company pending: %+v", failed)
	}
	results = nil
	client.Travel(25 * time.Hour)
	if err := prospecting.QueueDiscovery(client.Context()); err != nil {
		t.Fatal(err)
	}
	queued.AssertPushedTimes[prospecting.DiscoveryOutreachJob](2)
	client.Attempt(job).AssertSucceeded()
	client.Attempt(job).AssertSucceeded()
	entries := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.OutreachEntry, error) {
		return model.Query[models.OutreachEntry]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	if len(entries) != 1 || entries[0].CompanyID != *failed.CompanyID || entries[0].Draft != "Would you like a quote?" || pending().OutreachPending {
		t.Fatalf("expected one outreach entry for the existing company and a cleared pending step, got %+v", entries)
	}
	if len(router.requests) != 2 {
		t.Errorf("the failed and successful drafts should make two model calls, got %d", len(router.requests))
	}
}

func TestOpenTasksFromAnyImportJoinTheOutreachQueue(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reachable := tests.Company(t, client, workspace, "Reachable")
	unreachable := tests.Company(t, client, workspace, "No number")
	batch := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Import, error) {
		if err := model.Update(ctx, &reachable, map[string]any{"phone": "+254711000631", "website": "https://reachable.example.test"}); err != nil {
			return models.Import{}, err
		}
		batch := models.Import{WorkspaceID: workspace.ID, Kind: models.TransferActivities, FileName: "spring-campaign.csv", ImporterID: owner.ID}
		if err := model.Create(ctx, &batch); err != nil {
			return batch, err
		}
		due := time.Now().Add(48 * time.Hour)
		for _, company := range []models.Company{reachable, unreachable} {
			task := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Opener", Body: new("Hello " + company.Name),
				CompanyID: &company.ID, CreatorID: owner.ID, ImportID: &batch.ID, DueAt: &due}
			if err := model.Create(ctx, &task); err != nil {
				return batch, err
			}
		}
		return batch, nil
	})
	client.ActingAs(&owner).Get("/outreach").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("imports.0.file_name", "spring-campaign.csv").Equals("imports.0.tasks", 2)
	})
	client.ActingAs(&owner).PostJSON("/outreach/imported", map[string]any{"import_id": batch.ID, "channel": "sms"}).AssertOK().
		AssertJSONPath("added", 1).AssertJSONPath("skipped.no_phone", 1)
	entry := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
		return model.Query[models.OutreachEntry]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if entry.CompanyID != reachable.ID || entry.Channel != models.ChannelSMS || entry.NeedsSiteProblem || entry.TaskID == nil {
		t.Fatalf("the imported task was queued wrongly: %+v", entry)
	}
}

func TestOutreachCadenceAndOptOutWordsFollowTheWorkspaceSettings(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	stages := tests.Stages(t, client, workspace)
	client.ActingAs(&owner).PutJSON("/outreach/settings", map[string]any{"monthly_limit": nil, "follow_up_days": 5, "close_days": 10,
		"lose_deals": false, "needs_consent": false, "opt_out_words": "Basi\nno more"}).AssertNoContent()
	queue := func(name, phone string) models.OutreachEntry {
		company := tests.Company(t, client, workspace, name)
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
			return company, model.Update(ctx, &company, map[string]any{"phone": phone})
		})
		entry := client.ActingAs(&owner).PostJSON("/outreach", map[string]any{"company_id": company.ID, "channel": "whatsapp",
			"draft": "Hello", "first_stage_id": stages[0].ID}).AssertCreated().JSON[models.OutreachEntry]()
		client.ActingAs(&owner).PostJSON("/outreach/"+entry.ID.String()+"/sent", map[string]any{"body": "Hello"}).AssertNoContent()
		return entry
	}
	quiet := queue("Quiet", "+254711000641")
	chatty := queue("Chatty", "+254711000642")
	client.ActingAs(&owner).PostJSON("/outreach/"+chatty.ID.String()+"/reply", map[string]any{"body": "No more."}).AssertNoContent()
	load := func(id uuid.UUID) models.OutreachEntry {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
			return model.Query[models.OutreachEntry]().WhereEq("workspace_id", workspace.ID).WhereEq("id", id).First(ctx)
		})
	}
	sent := load(quiet.ID)
	if sent.DueAt.Sub(*sent.SentAt) != 5*24*time.Hour {
		t.Fatalf("follow-up should be due after five days: %+v", sent)
	}
	opted := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("id", chatty.CompanyID).First(ctx)
	})
	if opted.OutreachOptedOutAt == nil {
		t.Fatal("a workspace opt-out phrase did not stop outreach")
	}
	client.Travel(8 * 24 * time.Hour)
	if _, err := workflow.From(client.Context()).Recover(client.Context()); err != nil {
		t.Fatal(err)
	}
	if load(quiet.ID).FinishedAt != nil {
		t.Fatal("outreach closed before the workspace's ten days")
	}
	client.Travel(3 * 24 * time.Hour)
	if _, err := workflow.From(client.Context()).Recover(client.Context()); err != nil {
		t.Fatal(err)
	}
	closed := load(quiet.ID)
	if closed.FinishedAt == nil || closed.DealID == nil {
		t.Fatalf("outreach should close after ten days: %+v", closed)
	}
	deal := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", *closed.DealID).First(ctx)
	})
	if deal.Status != models.DealOpen {
		t.Fatalf("the deal was lost although the workspace keeps it open: %+v", deal)
	}
}

func TestOutreachEnsureExpiryRunsBackfillsExistingEntries(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	company := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		phone := "+254711000555"
		c := models.Company{WorkspaceID: workspace.ID, Name: "Predeploy Co", Phone: &phone, OwnerID: &owner.ID}
		return c, model.Create(ctx, &c)
	})
	sentAt := client.Now().AddDate(0, 0, -20)
	entry := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
		e := models.OutreachEntry{
			WorkspaceID: workspace.ID, OwnerID: owner.ID, CompanyID: company.ID,
			Channel: models.ChannelWhatsApp, Draft: "Hello", DueAt: sentAt, SentAt: &sentAt,
		}
		return e, model.Create(ctx, &e)
	})

	if err := prospecting.EnsureExpiryRuns(client.Context()); err != nil {
		t.Fatal(err)
	}
	after := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.OutreachEntry, error) {
		return model.Query[models.OutreachEntry]().WhereEq("workspace_id", workspace.ID).WhereEq("id", entry.ID).First(ctx)
	})
	if after.FinishedAt == nil {
		t.Fatalf("pre-deploy overdue outreach entry should be expired by EnsureExpiryRuns: %+v", after)
	}
}

func TestOutreachPageIncludesCompanyTagsForFiltering(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	company := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		phone := "+254721566140"
		c := models.Company{WorkspaceID: workspace.ID, Name: "Colnet Ltd", Phone: &phone, OwnerID: &owner.ID}
		if err := model.Create(ctx, &c); err != nil {
			return c, err
		}
		tag := models.Tag{WorkspaceID: workspace.ID, Name: "BillGrid Waste", Color: "blue"}
		if err := model.Create(ctx, &tag); err != nil {
			return c, err
		}
		if err := model.Create(ctx, &models.Tagging{WorkspaceID: workspace.ID, TagID: tag.ID, CompanyID: &c.ID}); err != nil {
			return c, err
		}
		e := models.OutreachEntry{
			WorkspaceID: workspace.ID, OwnerID: owner.ID, CompanyID: c.ID,
			Channel: models.ChannelWhatsApp, Draft: "Quick question", DueAt: client.Now(),
		}
		return c, model.Create(ctx, &e)
	})

	client.ActingAs(&owner).Get(tests.Path(workspace, "/outreach")).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals(fmt.Sprintf("company_tags.%s.0.name", company.ID), "BillGrid Waste")
	})
}
