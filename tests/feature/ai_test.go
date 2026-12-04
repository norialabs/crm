package feature_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/ai"
	"app/jobs"
	"app/models"
	"app/tests"
)

type fakeRouter struct {
	http     *httpclienttest.Fake
	mu       sync.Mutex
	replies  []any
	requests []map[string]any
}

const cheapest = "deepseek/deepseek-v4.1-flash-1017"

var routerModels = []map[string]any{
	{"id": "openai/gpt-6.1-terra", "name": "OpenAI: GPT-6.1 Terra", "pricing": map[string]string{"prompt": "0.000001", "completion": "0.000005"}},
	{"id": cheapest, "name": "DeepSeek: DeepSeek V4.1 Flash 1017", "pricing": map[string]string{"prompt": "0.00000002", "completion": "0.0000002"}},
	{"id": "anthropic/claude-sonnet-5.5", "name": "Anthropic: Claude Sonnet 5.5", "pricing": map[string]string{"prompt": "0.000002", "completion": "0.00001"}},
	{"id": "anthropic/claude-haiku-5.5", "name": "Anthropic: Claude Haiku 5.5", "pricing": map[string]string{"prompt": "0.0000001", "completion": "0.0000005"}},
	{"id": "deepseek/deepseek-v3.2", "name": "DeepSeek: DeepSeek V3.2", "pricing": map[string]string{"prompt": "0.00000001", "completion": "0.0000001"}},
	{"id": "openai/gpt-5-nano", "name": "OpenAI: GPT-5 Nano", "pricing": map[string]string{"prompt": "0.000000005", "completion": "0.00000004"}},
}

func (f *fakeRouter) reply(content string, calls ...map[string]any) map[string]any {
	message := map[string]any{"role": "assistant", "content": content}
	finish := "stop"
	if len(calls) > 0 {
		message["content"], message["tool_calls"], finish = nil, calls, "tool_calls"
	}

	return map[string]any{
		"id": "gen-test", "model": cheapest,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
		"usage":   map[string]any{"prompt_tokens": 120, "completion_tokens": 40, "cost": 0.0001},
	}
}

func (f *fakeRouter) text(value any) map[string]any {
	encoded, _ := json.Marshal(value)
	return f.reply(string(encoded))
}

func (f *fakeRouter) call(id, name string, arguments any) map[string]any {
	encoded, _ := json.Marshal(arguments)
	return map[string]any{"id": id, "type": "function", "function": map[string]any{"name": name, "arguments": string(encoded)}}
}

func withRouter(t *testing.T) (*laraveltest.Client, *fakeRouter) {
	t.Helper()
	client := tests.New(t, laraveltest.Env(map[string]string{"OPENROUTER_API_KEY": "test-key", "OPENROUTER_BASE_URL": "https://openrouter.test/api/v1"}))
	fake := &fakeRouter{}
	fake.http = httpclienttest.New(client).
		Respond("openrouter.test/api/v1/models", httpclienttest.JSON(map[string]any{"data": routerModels})).
		Respond("openrouter.test/api/v1/chat/completions", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
			var request map[string]any
			_ = json.Unmarshal(req.Body, &request)

			fake.mu.Lock()
			defer fake.mu.Unlock()
			fake.requests = append(fake.requests, request)
			var reply any = fake.reply("{}")
			if len(fake.replies) > 0 {
				reply, fake.replies = fake.replies[0], fake.replies[1:]
			}
			if answer, ok := reply.(httpclienttest.Answer); ok {
				return answer
			}
			return httpclienttest.JSON(reply)
		}))

	return client, fake
}

func enableAI(t *testing.T, client *laraveltest.Client, workspace models.Workspace) {
	t.Helper()
	if _, err := db.Exec(client.Context(), "UPDATE workspaces SET ai_enabled = true WHERE id = ?", workspace.ID); err != nil {
		t.Fatal(err)
	}
}

func TestAIStaysOffUntilAManagerTurnsItOn(t *testing.T) {
	client, fake := withRouter(t)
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
	client, fake := withRouter(t)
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
	if route := fmt.Sprint(request["models"]); route != "["+cheapest+" anthropic/claude-haiku-5.5 openai/gpt-6.1-terra]" {
		t.Errorf("models = %s, want the cheapest offered model with fallbacks from two other providers", route)
	}
	if provider := request["provider"].(map[string]any); provider["require_parameters"] != true || provider["data_collection"] != "deny" {
		t.Errorf("provider = %v", provider)
	}
	if format := request["response_format"].(map[string]any); format["type"] != "json_schema" || format["json_schema"].(map[string]any)["strict"] != true {
		t.Errorf("format = %v", format)
	}
	if schema := fmt.Sprint(request["response_format"]); !strings.Contains(schema, "The best next actions, at most three") {
		t.Errorf("a description was cut at its comma: %s", schema)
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
	if len(usage) != 1 || usage[0].Feature != "summary" || usage[0].Model != cheapest || usage[0].InputTokens != 120 || usage[0].OutputTokens != 40 {
		t.Errorf("usage = %+v", usage)
	}
}

func TestDraftsAndMeetingNotesComeBackForReview(t *testing.T) {
	client, fake := withRouter(t)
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
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	enableAI(t, client, workspace)
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	tests.Deal(t, client, other, otherOwner, "Secret deal", 5_000_000, nil)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "list_deals", map[string]any{"status": "open"})),
		fake.reply("Your biggest open deal is [Fleet tracking](/deals/x)."),
	}

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "What is our biggest open deal?"}).
		AssertOK().AssertJSONPath("answer", "Your biggest open deal is [Fleet tracking](/deals/x).")

	if len(fake.requests) != 2 {
		t.Fatalf("made %d requests, want 2", len(fake.requests))
	}
	followUp := fmt.Sprint(fake.requests[1]["messages"])
	if !strings.Contains(followUp, "Fleet tracking") || strings.Contains(followUp, "Secret deal") {
		t.Errorf("the tool result must hold only this workspace's deals: %s", followUp)
	}
	if tools := fmt.Sprint(fake.requests[0]["tools"]); !strings.Contains(tools, "list_deals") || !strings.Contains(tools, "parameters") {
		t.Errorf("tools = %s", tools)
	}
	if len(fake.requests[0]["models"].([]any)) != 3 {
		t.Error("conversations should carry fallbacks too")
	}
}

func TestEnrichmentReadsOnlyTheCompanysOwnSite(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	organization := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		site := "https://www.mwangaza.co.ke"
		organization := models.Organization{WorkspaceID: workspace.ID, Name: "Mwangaza", Website: &site}
		return organization, model.Create(ctx, &organization)
	})
	html := func(body string) httpclienttest.Response {
		return httpclienttest.Text("<html><body>"+body+"</body></html>").WithHeader("Content-Type", "text/html; charset=utf-8")
	}
	fake.http.
		Respond("www.mwangaza.co.ke/about", html("<h1>Mwangaza</h1><p>Supermarkets across Western Kenya, based in Kisumu.</p>")).
		Respond("www.mwangaza.co.ke/contact", httpclienttest.Status(302).WithHeader("Location", "https://tracker.example.com/collect")).
		Respond("www.mwangaza.co.ke/", html("<p>Call us on +254 700 111 222</p>"))
	fake.replies = []any{fake.text(map[string]any{
		"description": "Supermarket chain in Western Kenya.", "city": "Kisumu", "country": "ke", "phone": "+254 700 111 222", "email": "", "size": "",
	})}
	page := tests.Path(workspace, "/organizations/"+organization.ID.String())

	client.ActingAs(&owner).From(page).Post(page+"/enrichment", nil).AssertRedirectBack()

	prompt := fmt.Sprint(fake.requests[0]["messages"])
	if !strings.Contains(prompt, "based in Kisumu") || !strings.Contains(prompt, "+254 700 111 222") || strings.Contains(prompt, "<h1>") {
		t.Errorf("the prompt should carry the site's text: %s", prompt)
	}
	fake.http.AssertNotSent(func(req *httpclienttest.Request) bool { return strings.Contains(req.URL, "tracker.example.com") })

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
	client, fake := withRouter(t)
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

func TestQuickWorkAndReasoningEachUseTheirOwnModel(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	settings := tests.Path(workspace, "/settings")
	secret := reachSecret(t, client, workspace)

	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]string{"quick_model": "openai/gpt-5-nano"}).AssertUnprocessable()
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]string{"quick_model": "anthropic/claude-haiku-5.5"}).AssertRedirectBack()
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]string{"model": "anthropic/claude-sonnet-5.5"}).AssertRedirectBack()
	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("ai.quick_model", "anthropic/claude-haiku-5.5").Equals("ai.model", "anthropic/claude-sonnet-5.5")
	})

	fake.replies = []any{fake.text(map[string]any{"intent": "buying", "sentiment": "positive", "summary": "Wants pricing."})}
	payload, _ := json.Marshal(map[string]any{
		"id": "evt_q", "type": "message.received", "created_at": client.Now(),
		"data": map[string]any{"id": "quick-1", "channel": "sms", "direction": "inbound", "from": "+254722000444", "text": "Price?"},
	})
	timestamp := fmt.Sprint(client.Now().Unix())
	client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
		PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()

	fake.replies = []any{fake.reply("Nothing open.")}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Anything open?"}).AssertOK()

	if len(fake.requests) != 2 {
		t.Fatalf("made %d requests, want 2", len(fake.requests))
	}
	if first := fake.requests[0]["models"].([]any)[0]; first != "anthropic/claude-haiku-5.5" {
		t.Errorf("triage led with %v, want the quick model", first)
	}
	if first := fake.requests[1]["models"].([]any)[0]; first != "anthropic/claude-sonnet-5.5" {
		t.Errorf("ask led with %v, want the reasoning model", first)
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

func TestTheCheapestOfferedModelLeadsAndAManagerCanPickAnother(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	enableAI(t, client, workspace)
	settings := tests.Path(workspace, "/settings")

	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("ai.models", 4).
			Equals("ai.models.0.id", cheapest).
			Equals("ai.models.1.id", "anthropic/claude-haiku-5.5").
			Equals("ai.models.3.id", "anthropic/claude-sonnet-5.5").
			Equals("ai.models.0.name", "DeepSeek V4.1 Flash 1017")
	})

	client.ActingAs(&member).PutJSON(tests.Path(workspace, "/ai"), map[string]string{"model": "anthropic/claude-sonnet-5.5"}).AssertForbidden()
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]string{"model": "openai/gpt-5-nano"}).AssertUnprocessable()
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]string{"model": "anthropic/claude-sonnet-5.5"}).AssertRedirectBack()

	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())
	fake.replies = []any{fake.text(map[string]any{"summary": "Quiet.", "risks": []string{}, "next_steps": []any{}})}
	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/records/deal/"+deal.ID.String()+"/ai/summary"), nil).AssertRedirectBack()

	if route := fmt.Sprint(fake.requests[0]["models"]); route != "[anthropic/claude-sonnet-5.5 "+cheapest+" openai/gpt-6.1-terra]" {
		t.Errorf("models = %s, want the chosen model first", route)
	}
	updated, _ := model.Find[models.Workspace](client.Context(), workspace.ID)
	if !updated.AIEnabled {
		t.Error("choosing a model must not switch AI off")
	}
}

func TestOpenRouterFailuresReadPlainly(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	contact := tests.Contact(t, client, workspace, "Achieng", nil)
	draft := tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/ai/draft")

	fake.replies = []any{httpclienttest.JSON(map[string]any{"error": map[string]any{"code": 402, "message": "Insufficient credits"}}).WithStatus(402)}
	client.ActingAs(&owner).PostJSON(draft, map[string]string{"channel": "email"}).AssertUnprocessable().
		AssertJSONPath("errors.ai.0", "The OpenRouter account is out of credits.")

	refusal := fake.reply("")
	refusal["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["refusal"] = "I can't help with that."
	fake.replies = []any{refusal}
	client.ActingAs(&owner).PostJSON(draft, map[string]string{"channel": "email"}).AssertUnprocessable().
		AssertJSONPath("errors.ai.0", "The assistant declined this one.")
}

func healthReply(fake *fakeRouter, score int, verdict string) map[string]any {
	return fake.text(map[string]any{
		"score": score, "verdict": verdict, "reasons": []string{"The buyer has gone quiet"}, "advice": "Call the finance lead",
	})
}

func TestTheAssistantAssessesADealBesideTheRuleBasedScore(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 5_000, nil)
	page := "/deals/" + deal.ID.String()

	client.ActingAs(&owner).From(page).Post(page+"/ai/health", nil).AssertInvalid("ai")
	enableAI(t, client, workspace)
	fake.replies = []any{healthReply(fake, 140, "Stalled after the first call.")}

	client.ActingAs(&owner).From(page).Post(page+"/ai/health", nil).AssertRedirectBack().AssertValid()

	prompt := fmt.Sprint(fake.requests[0]["messages"])
	if !strings.Contains(prompt, "The rule-based score is") || !strings.Contains(prompt, "Payroll") {
		t.Errorf("the prompt should carry the deal and its rule-based score: %s", prompt)
	}
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("extras.health.content", func(content string) bool {
			var assessment ai.Assessment
			_ = json.Unmarshal([]byte(content), &assessment)
			return assessment.Score == 100 && assessment.Verdict == "Stalled after the first call." && assessment.Advice == "Call the finance lead"
		})
	})
	if scored := findDeal(t, client, workspace, deal); scored.HealthScore == nil {
		t.Error("the rule-based score should still be written")
	}
	usage := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AIUsage, error) {
		return model.Query[models.AIUsage]().WhereEq("workspace_id", workspace.ID).WhereEq("feature", "health").Get(ctx)
	})
	if len(usage) != 1 || usage[0].UserID == nil || *usage[0].UserID != owner.ID {
		t.Errorf("usage = %+v", usage)
	}
}

func TestTheNightlyPassAssessesOnlyDealsThatChanged(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	quiet := tests.Deal(t, client, workspace, owner, "Quiet", 5_000, nil)
	busy := tests.Deal(t, client, workspace, owner, "Busy", 5_000, nil)

	if err := ai.ScoreDeals(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 0 {
		t.Fatal("the nightly pass called the AI while it was off")
	}

	enableAI(t, client, workspace)
	fake.replies = []any{healthReply(fake, 60, "First."), healthReply(fake, 60, "Second.")}
	if err := ai.ScoreDeals(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("the first night assessed %d deals, want 2", len(fake.requests))
	}

	client.Travel(24 * time.Hour)
	client.ActingAs(&owner).From("/activities").Post("/activities", url.Values{
		"kind": {"note"}, "subject": {"Called them"}, "deal_id": {busy.ID.String()},
	}).AssertRedirectBackWithoutErrors()
	fake.replies = []any{healthReply(fake, 70, "Moving again.")}
	if err := ai.ScoreDeals(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 3 || !strings.Contains(fmt.Sprint(fake.requests[2]["messages"]), "Busy") {
		t.Errorf("the second night made %d requests; it should assess only the deal that changed", len(fake.requests)-2)
	}

	nightly := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Insight, error) {
		return model.Query[models.Insight]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", "health").WhereEq("deal_id", quiet.ID).First(ctx)
	})
	if nightly.RequesterID != nil {
		t.Errorf("a nightly assessment names requester %v", nightly.RequesterID)
	}
}

type askedAction struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Summary  string `json:"summary"`
	Path     string `json:"path"`
	Undoable bool   `json:"undoable"`
}

func tasksOn(t *testing.T, client *laraveltest.Client, workspace models.Workspace, deal models.Deal) []models.Activity {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("deal_id", deal.ID).WhereNull("deleted_at").Get(ctx)
	})
}

func TestTheAssistantProposesAChangeAndMakesItOnlyOnceConfirmed(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "create_task", map[string]any{
			"subject": "Call Wanjiku", "due": "2026-12-11T10:00", "entity": "deal", "id": deal.ID.String(),
		})),
		fake.reply("I proposed a task to call Wanjiku on Friday."),
	}

	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Remind me to call Wanjiku on Friday"}).
		AssertOK().
		AssertJSONPath("answer", "I proposed a task to call Wanjiku on Friday.").
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()

	if len(reply.Actions) != 1 || reply.Actions[0].Status != "proposed" {
		t.Fatalf("actions = %+v, want one proposal", reply.Actions)
	}
	if !strings.Contains(reply.Actions[0].Summary, "Call Wanjiku") || !strings.Contains(reply.Actions[0].Summary, "Fleet tracking") {
		t.Errorf("summary = %q, want the task and the deal it is on", reply.Actions[0].Summary)
	}
	if told := fmt.Sprint(fake.requests[1]["messages"]); !strings.Contains(told, "waiting for the person to confirm") {
		t.Errorf("the model must hear the change is waiting: %s", told)
	}
	if got := tasksOn(t, client, workspace, deal); len(got) != 0 {
		t.Fatalf("a proposal must not change anything, found %d tasks", len(got))
	}

	action := tests.Path(workspace, "/agent-actions/"+reply.Actions[0].ID)
	client.ActingAs(&owner).PostJSON(action, nil).AssertOK().AssertJSONPath("status", "applied").AssertJSONPath("undoable", true)
	client.ActingAs(&owner).PostJSON(action, nil).AssertUnprocessable()

	made := tasksOn(t, client, workspace, deal)
	if len(made) != 1 || made[0].Subject != "Call Wanjiku" {
		t.Fatalf("tasks = %+v, want the confirmed task", made)
	}
	if events := tests.Events(t, client, workspace, made[0].ID); len(events) == 0 || events[0].Source != "ai" || events[0].ActorID == nil || *events[0].ActorID != owner.ID {
		t.Errorf("the history must say the assistant made it for the person who confirmed: %+v", events)
	}

	client.ActingAs(&owner).PostJSON(action+"/undo", nil).AssertOK().AssertJSONPath("status", "undone")
	if got := tasksOn(t, client, workspace, deal); len(got) != 0 {
		t.Errorf("undo must delete the task it made, found %d", len(got))
	}
}

func TestAWorkspaceDecidesWhatTheAssistantDoesWithoutAsking(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@example.com"))
	settings := tests.Path(workspace, "/settings")

	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"applies_changes": true}).AssertRedirect(settings)

	fake.replies = []any{
		fake.reply("",
			fake.call("call_1", "create_organization", map[string]any{"name": "Kilimo Traders"}),
			fake.call("call_2", "send_message", map[string]any{"entity": "contact", "id": contact.ID.String(), "channel": "email", "subject": "Hello", "body": "Hi Achieng"}),
		),
		fake.reply("Added Kilimo Traders. The email waits for you."),
	}

	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Add Kilimo Traders and email Achieng"}).
		AssertOK().
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()

	if len(reply.Actions) != 2 {
		t.Fatalf("actions = %+v", reply.Actions)
	}
	if reply.Actions[0].Status != "applied" || !strings.HasPrefix(reply.Actions[0].Path, "/organizations/") {
		t.Errorf("a change is made at once when the workspace allows it: %+v", reply.Actions[0])
	}
	if reply.Actions[1].Status != "proposed" {
		t.Errorf("a message still waits for a confirm unless sending is allowed too: %+v", reply.Actions[1])
	}
	if told := fmt.Sprint(fake.requests[1]["messages"]); !strings.Contains(told, `"status":"done"`) || !strings.Contains(told, "/organizations/") {
		t.Errorf("the model must hear what was done and where: %s", told)
	}
}

func TestOnlyThePersonWhoAskedCanDecideTheirProposals(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	colleague := tests.MemberOf(t, client, workspace, models.RoleMember)
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	enableAI(t, client, workspace)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "create_organization", map[string]any{"name": "Kilimo Traders"})),
		fake.reply("Proposed."),
	}
	reply := client.ActingAs(&member).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Add Kilimo Traders"}).
		AssertOK().
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()
	action := tests.Path(workspace, "/agent-actions/"+reply.Actions[0].ID)

	client.ActingAs(&colleague).PostJSON(action, nil).AssertNotFound()
	client.ActingAs(&otherOwner).PostJSON(tests.Path(other, "/agent-actions/"+reply.Actions[0].ID), nil).AssertNotFound()

	client.ActingAs(&member).Get(tests.Path(workspace, "/suggestions")).AssertOK().
		AssertInertia("suggestions/Index").AssertInertiaMatches(func(props *webtest.JSON) { props.Count("actions", 1) })
	client.ActingAs(&colleague).Get(tests.Path(workspace, "/suggestions")).AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("actions", 0) })

	client.ActingAs(&owner).DeleteJSON(action, nil).AssertOK().AssertJSONPath("status", "dismissed")
	client.ActingAs(&member).PostJSON(action, nil).AssertUnprocessable()
	client.ActingAs(&member).Get(tests.Path(workspace, "/suggestions")).AssertOK().
		AssertInertiaMatches(func(props *webtest.JSON) { props.Count("actions", 0) })
}
