package feature_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/ai"
	"app/jobs"
	"app/models"
	"app/tests"
)

type fakeClaude struct {
	mu       sync.Mutex
	replies  []any
	requests []map[string]any
}

func (f *fakeClaude) reply(content ...map[string]any) map[string]any {
	stop := "end_turn"
	for _, block := range content {
		if block["type"] == "tool_use" {
			stop = "tool_use"
		}
	}

	return map[string]any{
		"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
		"content": content, "stop_reason": stop, "stop_sequence": nil,
		"usage": map[string]any{"input_tokens": 120, "output_tokens": 40},
	}
}

func (f *fakeClaude) text(value any) map[string]any {
	encoded, _ := json.Marshal(value)
	return f.reply(map[string]any{"type": "text", "text": string(encoded)})
}

func withClaude(t *testing.T) (*laraveltest.Client, *fakeClaude) {
	t.Helper()
	fake := &fakeClaude{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var request map[string]any
		_ = json.Unmarshal(body, &request)

		fake.mu.Lock()
		fake.requests = append(fake.requests, request)
		var reply any = fake.reply(map[string]any{"type": "text", "text": "{}"})
		if len(fake.replies) > 0 {
			reply, fake.replies = fake.replies[0], fake.replies[1:]
		}
		fake.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(server.Close)

	client := tests.New(t, laraveltest.Env(map[string]string{"ANTHROPIC_API_KEY": "test-key", "ANTHROPIC_BASE_URL": server.URL}))

	return client, fake
}

func enableAI(t *testing.T, client *laraveltest.Client, workspace models.Workspace) {
	t.Helper()
	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET ai_enabled = true WHERE id = ?", workspace.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAIStaysOffUntilAManagerTurnsItOn(t *testing.T) {
	client, fake := withClaude(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/deal/"+deal.ID.String()+"/ai/summary"), nil).AssertInvalid("ai")
	if len(fake.requests) != 0 {
		t.Fatal("nothing may reach the AI provider while AI is off")
	}

	client.ActingAs(&member).Put(tests.Path(workspace, "/ai"), url.Values{"enabled": {"1"}}).AssertForbidden()
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings")).Put(tests.Path(workspace, "/ai"), url.Values{"enabled": {"1"}}).AssertRedirectBack()

	updated, _ := model.Find[models.Workspace](client.Context(), workspace.ID)
	if !updated.AIEnabled {
		t.Error("AI should be on")
	}
}

func TestADealSummaryIsWrittenScoredAndMetered(t *testing.T) {
	client, fake := withClaude(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	fake.replies = []any{fake.text(map[string]any{
		"summary":    "Early stage payroll deal with no contact yet.",
		"risks":      []string{"No meeting booked"},
		"next_steps": []map[string]any{{"subject": "Book a discovery call", "due_in_days": 2, "why": "Nothing has happened yet"}},
	})}

	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/deal/"+deal.ID.String()+"/ai/summary"), nil).AssertRedirectBack()

	request := fake.requests[0]
	if request["model"] != "claude-opus-5-5" || request["fallbacks"] != "default" {
		t.Errorf("model = %v, fallbacks = %v", request["model"], request["fallbacks"])
	}
	if format := request["output_config"].(map[string]any)["format"].(map[string]any); format["type"] != "json_schema" {
		t.Errorf("format = %v", format)
	}
	prompt := fmt.Sprint(request["messages"])
	if !strings.Contains(prompt, "Payroll") || !strings.Contains(prompt, "Ksh 5,000") {
		t.Errorf("the prompt should describe the deal: %s", prompt)
	}

	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("extras.summary.content", func(content string) bool { return strings.Contains(content, "Book a discovery call") })
	})

	scored := findDeal(t, client, workspace, deal)
	if scored.HealthScore == nil || *scored.HealthScore >= 80 || scored.HealthReasons == nil || !strings.Contains(*scored.HealthReasons, "No next step") {
		t.Errorf("health = %v (%v)", scored.HealthScore, scored.HealthReasons)
	}

	usage := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AIUsage, error) {
		return model.Query[models.AIUsage]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	if len(usage) != 1 || usage[0].Feature != "summary" || usage[0].InputTokens != 120 || usage[0].OutputTokens != 40 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestDraftsAndMeetingNotesComeBackForReview(t *testing.T) {
	client, fake := withClaude(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())

	fake.replies = []any{
		fake.text(map[string]any{"subject": "Next steps", "body": "Hi Achieng, shall we meet on Tuesday?"}),
		fake.text(map[string]any{
			"summary": "Agreed scope for 40 seats.", "value": "250000", "close_date": "2027-01-15", "sentiment": "positive",
			"action_items": []map[string]any{{"subject": "Send the revised quote", "due_in_days": 1, "why": "They asked for it"}},
		}),
	}

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/ai/draft"), map[string]string{"channel": "email", "instruction": "Propose a meeting"}).
		AssertOK().AssertJSONPath("body", "Hi Achieng, shall we meet on Tuesday?")

	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/ai/notes"), url.Values{"transcript": {""}}).
		AssertInvalid("transcript")
	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/ai/notes"), url.Values{
		"transcript": {"Achieng: we want 40 seats. Me: I'll send the revised quote tomorrow."},
	}).AssertRedirectBack()

	note := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).First(ctx)
	})
	if note.Kind != models.ActivityMeeting || note.Body == nil || !strings.Contains(*note.Body, "Send the revised quote") {
		t.Errorf("note = %+v", note)
	}
	if !strings.Contains(fmt.Sprint(fake.requests[1]["messages"]), "<transcript>") {
		t.Error("the transcript should be fenced off as data")
	}
}

func TestAskAnswersFromTheWorkspaceUsingTools(t *testing.T) {
	client, fake := withClaude(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	enableAI(t, client, workspace)
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	tests.Deal(t, client, other, otherOwner, "Secret deal", 5_000_000, nil)

	fake.replies = []any{
		fake.reply(map[string]any{"type": "tool_use", "id": "toolu_1", "name": "list_deals", "input": map[string]any{"status": "open"}}),
		fake.reply(map[string]any{"type": "text", "text": "Your biggest open deal is [Fleet tracking](/w/acme/deals/x)."}),
	}

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "What is our biggest open deal?"}).
		AssertOK().AssertJSONPath("answer", "Your biggest open deal is [Fleet tracking](/w/acme/deals/x).")

	if len(fake.requests) != 2 {
		t.Fatalf("made %d requests, want 2", len(fake.requests))
	}
	followUp := fmt.Sprint(fake.requests[1]["messages"])
	if !strings.Contains(followUp, "Fleet tracking") || strings.Contains(followUp, "Secret deal") {
		t.Errorf("the tool result must hold only this workspace's deals: %s", followUp)
	}
	if fake.requests[0]["fallbacks"] != "default" {
		t.Error("fallbacks should be on for conversations too")
	}
}

func TestEnrichmentReadsOnlyTheCompanysOwnSite(t *testing.T) {
	client, fake := withClaude(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	organization := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		site := "https://www.mwangaza.co.ke"
		organization := models.Organization{WorkspaceID: workspace.ID, Name: "Mwangaza", Website: &site}
		return organization, model.Create(ctx, &organization)
	})
	fake.replies = []any{fake.text(map[string]any{
		"description": "Supermarket chain in Western Kenya.", "city": "Kisumu", "country": "ke", "phone": "+254 700 111 222", "email": "", "size": "",
	})}
	page := tests.Path(workspace, "/organizations/"+organization.ID.String())

	client.ActingAs(&owner).From(page).Post(page+"/enrichment", nil).AssertRedirectBack()

	tools := fmt.Sprint(fake.requests[0]["tools"])
	if !strings.Contains(tools, "web_fetch_20260209") || !strings.Contains(tools, "mwangaza.co.ke") {
		t.Errorf("tools = %s", tools)
	}

	enriched := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		return model.Query[models.Organization]().WhereEq("workspace_id", workspace.ID).WhereEq("id", organization.ID).First(ctx)
	})
	if enriched.City == nil || *enriched.City != "Kisumu" || *enriched.Country != "KE" || *enriched.Phone != "+254700111222" {
		t.Errorf("organization = %+v", enriched)
	}
	history := tests.Events(t, client, workspace, organization.ID)
	if last := history[len(history)-1]; last.Source != "ai" {
		t.Errorf("source = %s, want ai", last.Source)
	}
}

func TestIncomingMessagesAreTriaged(t *testing.T) {
	client, fake := withClaude(t)
	_, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	secret := reachSecret(t, client, workspace)
	fake.replies = []any{fake.text(map[string]any{"intent": "buying", "sentiment": "positive", "summary": "Wants pricing for 20 tills."})}

	payload, _ := json.Marshal(map[string]any{
		"id": "evt_t", "type": "message.received", "created_at": client.Now(),
		"data": map[string]any{"id": "tri-1", "channel": "whatsapp", "direction": "inbound", "from": "+254722000333", "text": "Price for 20 tills?"},
	})
	timestamp := fmt.Sprint(client.Now().Unix())
	client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
		PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()

	message := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if message.AIIntent == nil || *message.AIIntent != "buying" || message.AISentiment == nil || *message.AISentiment != "positive" {
		t.Errorf("message = %v %v", message.AIIntent, message.AISentiment)
	}
	history := tests.Events(t, client, workspace, message.ID)
	if history[len(history)-1].Type != "message.triaged" {
		t.Errorf("last event = %s", history[len(history)-1].Type)
	}
}

func TestHealthScoresFallAsDealsGoQuiet(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	healthy := tests.Deal(t, client, workspace, owner, "Busy", 5_000, nil)
	quiet := tests.Deal(t, client, workspace, owner, "Quiet", 5_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		due := client.Now().Add(72 * time.Hour)
		task := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Demo", DueAt: &due, CreatorID: owner.ID, AssigneeID: &owner.ID, DealID: &healthy.ID}
		return task, model.Create(ctx, &task)
	})
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		past := client.Now().AddDate(0, 0, -10)
		return quiet, model.Update(ctx, &quiet, db.Values{"expected_close_on": past})
	})

	if err := ai.ScoreDeals(client.Context()); err != nil {
		t.Fatal(err)
	}

	busy, still := findDeal(t, client, workspace, healthy), findDeal(t, client, workspace, quiet)
	if *busy.HealthScore <= *still.HealthScore {
		t.Errorf("busy %d should beat quiet %d", *busy.HealthScore, *still.HealthScore)
	}
	if !strings.Contains(*still.HealthReasons, "Expected close date has passed") {
		t.Errorf("reasons = %s", *still.HealthReasons)
	}
}
