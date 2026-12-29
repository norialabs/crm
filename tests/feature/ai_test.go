package feature_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"

	"app/actions"
	"app/agents"
	"app/ai"
	"app/automations"
	"app/jobs"
	"app/mails"
	"app/models"
	"app/tenancy"
	"app/tests"
)

type fakeRouter struct {
	http          *httpclienttest.Fake
	unpriced      bool
	noNative      bool
	modelRequests int
	mu            sync.Mutex
	replies       []any
	requests      []map[string]any
	keys          []string
}

const cheapest = "deepseek/deepseek-v4.1-flash-1017"

var routerModels = []map[string]any{
	{"id": "openai/gpt-6.1-terra", "name": "OpenAI: GPT-6.1 Terra", "pricing": map[string]string{"prompt": "0.000001", "completion": "0.000005"}},
	{"id": cheapest, "name": "DeepSeek: DeepSeek V4.1 Flash 1017", "pricing": map[string]string{"prompt": "0.00000002", "completion": "0.0000002"}},
	{"id": "anthropic/claude-sonnet-5.5", "name": "Anthropic: Claude Sonnet 5.5", "pricing": map[string]string{"prompt": "0.000002", "completion": "0.00001"}},
	{"id": "anthropic/claude-haiku-5.5", "name": "Anthropic: Claude Haiku 5.5", "pricing": map[string]string{"prompt": "0.0000001", "completion": "0.0000005"}},
	{"id": "deepseek/deepseek-v3.2", "name": "DeepSeek: DeepSeek V3.2", "pricing": map[string]string{"prompt": "0.00000001", "completion": "0.0000001"}},
	{"id": "openai/gpt-5-nano", "name": "OpenAI: GPT-5 Nano", "pricing": map[string]string{"prompt": "0.000000005", "completion": "0.00000004"}},
	{"id": "google/gemini-3.7-flash", "name": "Google: Gemini 3.7 Flash", "pricing": map[string]string{"prompt": "0.00001", "completion": "0.00004"},
		"architecture": map[string]any{"input_modalities": []string{"text", "audio", "image", "file"}}},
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

func withRouter(t *testing.T, env ...map[string]string) (*laraveltest.Client, *fakeRouter) {
	t.Helper()
	settings := map[string]string{"OPENROUTER_API_KEY": "test-key", "OPENROUTER_BASE_URL": "https://openrouter.test/api/v1"}
	for _, extra := range env {
		maps.Copy(settings, extra)
	}
	client := tests.New(t, laraveltest.Env(settings))
	fake := &fakeRouter{}
	fake.http = httpclienttest.New(client).
		Respond("openrouter.test/api/v1/models", httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
			fake.modelRequests++
			if fake.unpriced {
				return httpclienttest.Status(503)
			}
			if fake.noNative {
				return httpclienttest.JSON(map[string]any{"data": routerModels[1:2]})
			}
			return httpclienttest.JSON(map[string]any{"data": routerModels})
		})).
		Respond("openrouter.test/api/v1/chat/completions", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
			var request map[string]any
			_ = json.Unmarshal(req.Body, &request)

			fake.mu.Lock()
			defer fake.mu.Unlock()
			fake.requests = append(fake.requests, request)
			fake.keys = append(fake.keys, req.Header.Get("Authorization"))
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
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).Put(tests.Path(workspace, "/ai"), url.Values{"enabled": {"1"}}).AssertRedirectBack()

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
	company := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		site := "https://www.mwangaza.co.ke"
		company := models.Company{WorkspaceID: workspace.ID, Name: "Mwangaza", Website: &site}
		return company, model.Create(ctx, &company)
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
	page := tests.Path(workspace, "/companies/"+company.ID.String())

	client.ActingAs(&owner).From(page).Post(page+"/enrichment", nil).AssertRedirectBack()

	prompt := fmt.Sprint(fake.requests[0]["messages"])
	if !strings.Contains(prompt, "based in Kisumu") || !strings.Contains(prompt, "+254 700 111 222") || strings.Contains(prompt, "<h1>") {
		t.Errorf("the prompt should carry the site's text: %s", prompt)
	}
	fake.http.AssertNotSent(func(req *httpclienttest.Request) bool { return strings.Contains(req.URL, "tracker.example.com") })

	enriched := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("id", company.ID).First(ctx)
	})
	if enriched.City == nil || *enriched.City != "Kisumu" || *enriched.Country != "KE" || *enriched.Phone != "+254700111222" {
		t.Errorf("company = %+v", enriched)
	}
	history := tests.Events(t, client, workspace, company.ID)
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
	settings := tests.Path(workspace, "/settings/workspace")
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
	settings := tests.Path(workspace, "/settings/workspace")

	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("ai.models", 5).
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
	client.ActingAs(&owner).From("/tasks").Post("/timeline", url.Values{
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
	settings := tests.Path(workspace, "/settings/workspace")

	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"applies_changes": true}).AssertRedirect(settings)

	fake.replies = []any{
		fake.reply("",
			fake.call("call_1", "create_company", map[string]any{"name": "Kilimo Traders"}),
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
	if reply.Actions[0].Status != "applied" || !strings.HasPrefix(reply.Actions[0].Path, "/companies/") {
		t.Errorf("a change is made at once when the workspace allows it: %+v", reply.Actions[0])
	}
	if reply.Actions[1].Status != "proposed" {
		t.Errorf("a message still waits for a confirm unless sending is allowed too: %+v", reply.Actions[1])
	}
	if told := fmt.Sprint(fake.requests[1]["messages"]); !strings.Contains(told, `"status":"done"`) || !strings.Contains(told, "/companies/") {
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
		fake.reply("", fake.call("call_1", "create_company", map[string]any{"name": "Kilimo Traders"})),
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

func notificationsOf(t *testing.T, client *laraveltest.Client, workspace models.Workspace, user models.User, kind string) []models.Notification {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Notification, error) {
		return model.Query[models.Notification]().WhereEq("workspace_id", workspace.ID).WhereEq("user_id", user.ID).WhereEq("kind", kind).Get(ctx)
	})
}

func agentNamed(t *testing.T, client *laraveltest.Client, workspace models.Workspace, kind models.AgentKind) models.Agent {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Agent, error) {
		return model.Query[models.Agent]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", kind).First(ctx)
	})
}

func agentRuns(t *testing.T, client *laraveltest.Client, workspace models.Workspace, agent models.Agent) []models.AgentRun {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentRun, error) {
		return model.Query[models.AgentRun]().WhereEq("workspace_id", workspace.ID).WhereEq("agent_id", agent.ID).OrderBy("started_at").OrderBy("id").Get(ctx)
	})
}

func TestAManagerSetsUpAnAgentThatWorksAsItsOwner(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/settings/agents")
	agentsURL := tests.Path(workspace, "/agents")

	form := map[string]any{
		"kind": "custom", "name": "Closing watch", "instructions": "Find deals closing this month and plan a call for each.",
		"owner_id": owner.ID, "cadence": "weekdays", "run_hour": 8, "enabled": true, "budget": "5",
	}
	client.ActingAs(&member).From(page).PostJSON(agentsURL, form).AssertForbidden()
	client.ActingAs(&member).Get(page).AssertForbidden()
	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{"kind": "custom", "name": "Empty", "cadence": "daily"}).
		AssertInvalid("instructions", "owner_id")
	client.ActingAs(&owner).From(page).PostJSON(agentsURL, form).AssertRedirect(page)

	created := agentNamed(t, client, workspace, models.AgentCustom)
	if created.BudgetMinor == nil || *created.BudgetMinor != 500 || created.Cadence != models.CadenceWeekdays || !created.Enabled {
		t.Fatalf("agent = %+v", created)
	}

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "create_task", map[string]any{
			"subject": "Call about Fleet tracking", "due": "2026-12-11T10:00", "entity": "deal", "id": deal.ID.String(),
		})),
		fake.reply("Fleet tracking closes this month; I proposed a call."),
	}
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents/"+created.ID.String()+"/runs"), nil).AssertRedirect(page)

	if system := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(system, "Closing watch") || !strings.Contains(system, "Find deals closing this month") {
		t.Errorf("the run must carry the agent's standing instructions: %s", system)
	}
	runs := agentRuns(t, client, workspace, created)
	if len(runs) != 1 || runs[0].Status != models.RunDone || runs[0].Proposed != 1 || runs[0].Summary == nil || runs[0].UserID == nil || *runs[0].UserID != owner.ID {
		t.Fatalf("runs = %+v", runs)
	}
	waiting := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).Get(ctx)
	})
	if len(waiting) != 1 || waiting[0].AgentID == nil || *waiting[0].AgentID != created.ID || waiting[0].RequesterID != owner.ID || waiting[0].Status != models.ActionProposed {
		t.Fatalf("actions = %+v", waiting)
	}
	if reports := notificationsOf(t, client, workspace, owner, "agent_report"); len(reports) != 1 || !strings.Contains(reports[0].URL, "suggestions") {
		t.Errorf("reports = %+v, want one pointing at suggestions", reports)
	}
	client.ActingAs(&owner).Get(page).AssertOK().AssertInertia("agents/Index").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("agents", 1).Count("runs", 1).Count("available", 4)
	})

	client.ActingAs(&owner).From(page).Delete(tests.Path(workspace, "/agents/"+created.ID.String())).AssertRedirect(page)
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) { props.Count("agents", 0) })
}

func TestAnAgentStopsAtItsBudgetAndTheWorkspaceAtItsOwn(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	page := tests.Path(workspace, "/settings/agents")
	agentsURL := tests.Path(workspace, "/agents")

	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{
		"kind": "custom", "name": "Spender", "instructions": "Look around.", "owner_id": owner.ID, "cadence": "daily", "enabled": true, "budget": "0",
	}).AssertRedirect(page)
	spender := agentNamed(t, client, workspace, models.AgentCustom)

	if err := agents.Run(client.Context(), workspace.ID, spender.ID); err != nil {
		t.Fatal(err)
	}
	if runs := agentRuns(t, client, workspace, spender); len(runs) != 1 || runs[0].Status != models.RunSkipped || runs[0].Error == nil || !strings.Contains(*runs[0].Error, "budget") {
		t.Fatalf("runs = %+v, want a skipped run naming the budget", runs)
	}
	if len(fake.requests) != 0 {
		t.Fatal("nothing may reach the provider once the budget is spent")
	}

	settings := tests.Path(workspace, "/settings/workspace")
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"budget": "ten"}).AssertInvalid("budget")
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"budget": "0"}).AssertRedirectBack()
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Anything?"}).AssertInvalid("ai")
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"budget": ""}).AssertRedirectBack()
	fake.replies = []any{fake.reply("All quiet.")}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Anything?"}).AssertOK()
}

func TestTheBudgetIsCheckedBeforeEveryRoundAndFailsClosedWithoutPrices(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	settings := tests.Path(workspace, "/settings/workspace")
	client.ActingAs(&owner).From(settings).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"budget": "130"}).AssertRedirectBack()

	expensive := fake.reply("", fake.call("call_1", "search_crm", map[string]any{"query": "fleet"}))
	expensive["usage"] = map[string]any{"prompt_tokens": 1000, "completion_tokens": 20_000_000}
	fake.replies = []any{expensive, fake.reply("Nothing found.")}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Anything on fleet?"}).AssertInvalid("ai")
	if len(fake.requests) != 1 {
		t.Fatalf("made %d requests, want the next round stopped once the first spent the budget", len(fake.requests))
	}
	held := tests.Scoped(t, client, workspace, func(ctx context.Context) (int64, error) {
		return db.SelectOne[int64](ctx, "SELECT count(*) FROM ai_reservations WHERE workspace_id = ?", workspace.ID)
	})
	if held != 0 {
		t.Errorf("%d reservations outlived their requests", held)
	}

	recorded := tests.Scoped(t, client, workspace, func(ctx context.Context) (float64, error) {
		return db.SelectOne[float64](ctx, "SELECT coalesce(sum(cost_usd), 0)::float8 FROM ai_usage WHERE workspace_id = ?", workspace.ID)
	})
	if recorded < 1 {
		t.Errorf("recorded cost = %v, want the round priced when it was used", recorded)
	}

	unpriced, unpricedFake := withRouter(t)
	unpricedFake.unpriced = true
	manager, closed := tests.OwnerWithWorkspace(t, unpriced, "Globex")
	enableAI(t, unpriced, closed)
	page := tests.Path(closed, "/settings/workspace")
	unpriced.ActingAs(&manager).From(page).PutJSON(tests.Path(closed, "/ai"), map[string]any{"budget": "100"}).AssertRedirectBack()
	unpriced.ActingAs(&manager).PostJSON(tests.Path(closed, "/ask"), map[string]any{"question": "Anything?"}).AssertInvalid("ai")
	if len(unpricedFake.requests) != 0 {
		t.Fatal("with a budget set and no prices, nothing may reach the provider")
	}
	unpriced.ActingAs(&manager).From(page).PutJSON(tests.Path(closed, "/ai"), map[string]any{"budget": ""}).AssertRedirectBack()
	unpricedFake.replies = []any{unpricedFake.reply("All quiet.")}
	unpriced.ActingAs(&manager).PostJSON(tests.Path(closed, "/ask"), map[string]any{"question": "Anything?"}).AssertOK()
}

func TestUsageOfAModelNoLongerPricedDoesNotBlockTheBudget(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		return db.Exec(ctx, `INSERT INTO ai_usage (workspace_id, user_id, feature, model, input_tokens, output_tokens, created_at)
            VALUES (?, ?, 'ask', 'retired/model', 50000, 5000, ?)`, workspace.ID, owner.ID, client.Now())
	})
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"budget": "100"}).AssertRedirectBack()

	fake.replies = []any{fake.reply("All quiet.")}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Anything?"}).AssertOK()
}

func TestCanceledAIRequestStillSettlesItsReservation(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"budget": "100"}).AssertRedirectBack()

	ctx, cancel := context.WithCancel(client.Context())
	defer cancel()
	fake.replies = []any{httpclienttest.AnswerFunc(func(*httpclienttest.Request) httpclienttest.Answer {
		cancel()
		return httpclienttest.FailedConnection()
	})}
	_, err := ai.Structured[map[string]string](ctx, ai.Call{
		WorkspaceID: workspace.ID, UserID: &owner.ID, Feature: "ask", Prompt: "Anything new?", MaxTokens: 100,
	})
	if err == nil || len(fake.requests) != 1 {
		t.Fatalf("provider calls = %d, error = %v, want one interrupted call", len(fake.requests), err)
	}

	accounted := tests.Scoped(t, client, workspace, func(ctx context.Context) (bool, error) {
		return db.SelectOne[bool](ctx, `SELECT
            EXISTS (SELECT 1 FROM ai_usage WHERE workspace_id = ? AND cost_usd > 0)
            AND NOT EXISTS (SELECT 1 FROM ai_reservations WHERE workspace_id = ?)`, workspace.ID, workspace.ID)
	})
	if !accounted {
		t.Error("the canceled request must settle its reservation as priced usage")
	}
}

func TestTheSchedulerRunsAgentsWhenTheyAreDue(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	nairobi, _ := time.LoadLocation(workspace.Timezone)
	client.TravelTo(time.Date(2026, 12, 7, 6, 58, 0, 0, nairobi))
	page := tests.Path(workspace, "/settings/agents")
	agentsURL := tests.Path(workspace, "/agents")

	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{
		"kind": "custom", "name": "Morning sweep", "instructions": "Look around.", "owner_id": owner.ID, "cadence": "daily", "run_hour": 7, "enabled": true,
	}).AssertRedirect(page)
	sweep := agentNamed(t, client, workspace, models.AgentCustom)

	if err := agents.RunDue(client.Context()); err != nil {
		t.Fatal(err)
	}
	scheduled := agentNamed(t, client, workspace, models.AgentCustom)
	if scheduled.NextRunAt == nil || !scheduled.NextRunAt.Equal(time.Date(2026, 12, 7, 7, 0, 0, 0, nairobi)) || len(agentRuns(t, client, workspace, sweep)) != 0 {
		t.Fatalf("a new agent is scheduled for its next hour, not run at once: next %v", scheduled.NextRunAt)
	}

	client.TravelTo(time.Date(2026, 12, 7, 7, 1, 0, 0, nairobi))
	fake.replies = []any{fake.reply("Nothing to do.")}
	if err := agents.RunDue(client.Context()); err != nil {
		t.Fatal(err)
	}
	if runs := agentRuns(t, client, workspace, sweep); len(runs) != 1 || runs[0].Status != models.RunDone {
		t.Fatalf("runs = %+v", runs)
	}
	if next := agentNamed(t, client, workspace, models.AgentCustom).NextRunAt; next == nil || !next.Equal(time.Date(2026, 12, 8, 7, 0, 0, 0, nairobi)) {
		t.Errorf("next run = %v, want tomorrow at seven", next)
	}
	if err := agents.RunDue(client.Context()); err != nil {
		t.Fatal(err)
	}
	if runs := agentRuns(t, client, workspace, sweep); len(runs) != 1 {
		t.Errorf("an agent runs once per slot, ran %d times", len(runs))
	}
}

func TestTheMorningBriefRanksEachPersonsDay(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	quiet := tests.MemberOf(t, client, workspace, models.RoleMember)
	enableAI(t, client, workspace)
	nairobi, _ := time.LoadLocation(workspace.Timezone)
	client.TravelTo(time.Date(2026, 12, 7, 7, 0, 0, 0, nairobi))
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	overdue := time.Date(2026, 12, 4, 9, 0, 0, 0, nairobi)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
		task := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityTask, Subject: "Send the revised proposal",
			DueAt: &overdue, AssigneeID: &owner.ID, CreatorID: owner.ID, DealID: &deal.ID}
		return task, model.Create(ctx, &task)
	})
	page := tests.Path(workspace, "/settings/agents")
	agentsURL := tests.Path(workspace, "/agents")
	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{
		"kind": "brief", "name": "Morning brief", "cadence": "weekdays", "run_hour": 7, "enabled": true,
	}).AssertRedirect(page)
	brief := agentNamed(t, client, workspace, models.AgentBrief)

	fake.replies = []any{fake.text(map[string]any{
		"headline": "The Fleet tracking proposal is three days late",
		"items":    []any{map[string]any{"text": "Send the revised proposal for Fleet tracking", "path": "/deals/" + deal.ID.String()}},
	})}
	if err := agents.Run(client.Context(), workspace.ID, brief.ID); err != nil {
		t.Fatal(err)
	}

	if len(fake.requests) != 1 {
		t.Fatalf("made %d requests, want one for the person with something on, none for the quiet one", len(fake.requests))
	}
	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "Overdue tasks") || !strings.Contains(prompt, "Send the revised proposal") {
		t.Errorf("the brief must be written from the person's day: %s", prompt)
	}
	sent := notificationsOf(t, client, workspace, owner, "daily_brief")
	if len(sent) != 1 || !strings.Contains(sent[0].Title, "three days late") || sent[0].Body == nil || !strings.Contains(*sent[0].Body, "1. Send the revised proposal") {
		t.Fatalf("brief = %+v", sent)
	}
	if !strings.Contains(sent[0].URL, deal.ID.String()) {
		t.Errorf("the brief opens its top item: %s", sent[0].URL)
	}
	if len(notificationsOf(t, client, workspace, quiet, "daily_brief")) != 0 {
		t.Error("someone with nothing on gets no brief")
	}
}

func TestAMeetingIsPreparedOnceShortlyBeforeItStarts(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/settings/agents")
	agentsURL := tests.Path(workspace, "/agents")
	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{
		"kind": "brief", "name": "Morning brief", "cadence": "weekdays", "run_hour": 7, "enabled": true,
	}).AssertRedirect(page)
	client.Freeze()
	starts := client.Now().Add(30 * time.Minute)
	later := client.Now().Add(3 * time.Hour)
	for _, at := range []time.Time{starts, later} {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Activity, error) {
			meeting := models.Activity{WorkspaceID: workspace.ID, Kind: models.ActivityMeeting, Subject: "Pricing review",
				DueAt: &at, AssigneeID: &owner.ID, CreatorID: owner.ID, DealID: &deal.ID}
			return meeting, model.Create(ctx, &meeting)
		})
	}

	fake.replies = []any{fake.text(map[string]any{"summary": "They want a lower price.", "points": []string{"Offer annual billing"}, "watch_out": []string{}})}
	for range 2 {
		if err := agents.PrepareMeetings(client.Context()); err != nil {
			t.Fatal(err)
		}
	}

	if len(fake.requests) != 1 {
		t.Fatalf("made %d requests, want one prep for the meeting about to start", len(fake.requests))
	}
	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "Fleet tracking") {
		t.Errorf("the prep must read the deal: %s", prompt)
	}
	prepared := notificationsOf(t, client, workspace, owner, "meeting_prep")
	if len(prepared) != 1 || prepared[0].Body == nil || !strings.Contains(*prepared[0].Body, "Offer annual billing") {
		t.Fatalf("prep = %+v", prepared)
	}
}

func TestTheHygieneAgentFlagsEveryUndeliverableNumber(t *testing.T) {
	client, _ := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		for i := range 12 {
			contact := models.Contact{WorkspaceID: workspace.ID, FirstName: fmt.Sprintf("Caller %d", i), Phone: new(fmt.Sprintf("0711 %06d", i))}
			if err := model.Create(ctx, &contact); err != nil {
				return nil, err
			}
		}
		return db.Exec(ctx, "SELECT 1")
	})
	company := tests.Company(t, client, workspace, "Local Number Ltd")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Company, error) {
		return company, model.Update(ctx, &company, map[string]any{"phone": "0711000999"})
	})
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents"), map[string]any{
		"kind": "hygiene", "name": "Data hygiene", "owner_id": owner.ID, "cadence": "daily", "run_hour": 2, "enabled": true,
	}).AssertRedirect(page)
	if err := agents.Run(client.Context(), workspace.ID, agentNamed(t, client, workspace, models.AgentHygiene).ID); err != nil {
		t.Fatal(err)
	}
	checks := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "create_task").Get(ctx)
	})
	companies := 0
	for _, check := range checks {
		var arguments map[string]any
		if err := json.Unmarshal(check.Arguments.V, &arguments); err != nil {
			t.Fatal(err)
		}
		if arguments["entity"] == "company" {
			companies++
		}
	}
	if len(checks) != 13 || companies != 1 {
		t.Fatalf("expected a check for all 12 contacts and the company, got %d (%d companies)", len(checks), companies)
	}
}

func TestTheHygieneAgentSuggestsEachFixOnce(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	first := tests.Company(t, client, workspace, "Kilimo Traders")
	second := tests.Company(t, client, workspace, "Kilimo Traders Ltd")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		return db.Exec(ctx, "UPDATE companies SET website = 'https://kilimo.co.ke' WHERE workspace_id = ? AND id IN (?, ?)", workspace.ID, first.ID, second.ID)
	})
	stale := tests.Deal(t, client, workspace, owner, "Dusty deal", 50_000, nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		return db.Exec(ctx, "UPDATE deals SET updated_at = now() - interval '90 days' WHERE workspace_id = ? AND id = ?", workspace.ID, stale.ID)
	})
	page := tests.Path(workspace, "/settings/agents")
	agentsURL := tests.Path(workspace, "/agents")
	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{"kind": "hygiene", "name": "Data hygiene", "cadence": "daily", "enabled": true}).
		AssertInvalid("owner_id")
	client.ActingAs(&owner).From(page).PostJSON(agentsURL, map[string]any{
		"kind": "hygiene", "name": "Data hygiene", "owner_id": owner.ID, "cadence": "daily", "run_hour": 2, "enabled": true,
	}).AssertRedirect(page)
	hygiene := agentNamed(t, client, workspace, models.AgentHygiene)

	for range 2 {
		if err := agents.Run(client.Context(), workspace.ID, hygiene.ID); err != nil {
			t.Fatal(err)
		}
	}

	if len(fake.requests) != 0 {
		t.Error("finding the fixes needs no AI; only enrichment, once confirmed, does")
	}
	suggested := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).OrderBy("tool").Get(ctx)
	})
	tools := make([]string, 0, len(suggested))
	for _, action := range suggested {
		tools = append(tools, action.Tool)
	}
	if fmt.Sprint(tools) != "[create_task enrich_company enrich_company merge_records]" {
		t.Fatalf("suggestions = %v, want one merge, two fill-ins and one check-in, each once", tools)
	}
	if runs := agentRuns(t, client, workspace, hygiene); len(runs) != 2 || runs[0].Proposed != 4 || runs[1].Proposed != 0 {
		t.Errorf("runs = %+v", runs)
	}
	if reports := notificationsOf(t, client, workspace, owner, "agent_report"); len(reports) != 1 {
		t.Errorf("only a run with something new reports back, got %d reports", len(reports))
	}
}

func TestTheAssistantChangesARecordAndCanPutItBack(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "update_deal", map[string]any{"deal_id": deal.ID.String(), "value": "1,200,000", "expected_close_on": "2027-01-31"})),
		fake.reply("Proposed the new value and close date."),
	}
	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Fleet tracking is now 1.2m, closing end of January"}).
		AssertOK().
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()
	action := tests.Path(workspace, "/agent-actions/"+reply.Actions[0].ID)
	client.ActingAs(&owner).PostJSON(action, nil).AssertOK().AssertJSONPath("status", "applied").AssertJSONPath("undoable", true)

	findDeal := func() models.Deal {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
			return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", deal.ID).First(ctx)
		})
	}
	changed := findDeal()
	if changed.ValueMinor != 1_200_000 || changed.ExpectedCloseOn == nil || changed.ExpectedCloseOn.String() != "2027-01-31" || changed.Title != "Fleet tracking" {
		t.Fatalf("deal = %+v", changed)
	}

	client.ActingAs(&owner).PostJSON(action+"/undo", nil).AssertOK().AssertJSONPath("status", "undone")
	restored := findDeal()
	if restored.ValueMinor != deal.ValueMinor || restored.ExpectedCloseOn != nil {
		t.Errorf("undo must put the old value and close date back: %d %v", restored.ValueMinor, restored.ExpectedCloseOn)
	}
}

func TestAConfirmedChangeRunsOnceAndUndoNeverOverwritesALaterEdit(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "create_task", map[string]any{
			"subject": "Call Wanjiku", "due": "2026-12-11T10:00", "entity": "deal", "id": deal.ID.String(),
		})),
		fake.reply("Proposed."),
	}
	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Remind me to call Wanjiku"}).
		AssertOK().
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()
	stale := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	tenant, _, err := tenancy.Member(client.Context(), workspace.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}

	action := tests.Path(workspace, "/agent-actions/"+reply.Actions[0].ID)
	client.ActingAs(&owner).PostJSON(action, nil).AssertOK().AssertJSONPath("status", "applied")
	if _, err := agents.Apply(client.Context(), tenant, stale); !errors.Is(err, agents.ErrDecided) {
		t.Errorf("a second confirm that loaded the proposal before the first finished: err = %v, want already dealt with", err)
	}
	if _, err := agents.Dismiss(client.Context(), tenant, stale); !errors.Is(err, agents.ErrDecided) {
		t.Errorf("dismissing an applied change: err = %v", err)
	}
	made := tasksOn(t, client, workspace, deal)
	if len(made) != 1 {
		t.Fatalf("tasks = %d, want the change made exactly once", len(made))
	}

	tests.Scoped(t, client, workspace, func(ctx context.Context) (int64, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("id", made[0].ID).
			Update(ctx, db.Values{"subject": "Call Wanjiku about the renewal"})
	})
	client.ActingAs(&owner).PostJSON(action+"/undo", nil).AssertInvalid("action")
	if kept := tasksOn(t, client, workspace, deal); len(kept) != 1 || kept[0].Subject != "Call Wanjiku about the renewal" {
		t.Errorf("undo must not delete a task someone edited since: %+v", kept)
	}
	after := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("id", stale.ID).First(ctx)
	})
	if after.Status != models.ActionApplied {
		t.Errorf("a refused undo leaves the change applied: %s", after.Status)
	}
}

func TestUndoingAnUpdateRefusesOnceTheRecordMovedOn(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "update_deal", map[string]any{"deal_id": deal.ID.String(), "value": "1,200,000"})),
		fake.reply("Proposed the new value."),
	}
	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Fleet tracking is now 1.2m"}).
		AssertOK().
		JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()
	action := tests.Path(workspace, "/agent-actions/"+reply.Actions[0].ID)
	client.ActingAs(&owner).PostJSON(action, nil).AssertOK().AssertJSONPath("undoable", true)

	tests.Scoped(t, client, workspace, func(ctx context.Context) (int64, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", deal.ID).Update(ctx, db.Values{"value_minor": 1_500_000})
	})
	client.ActingAs(&owner).PostJSON(action+"/undo", nil).AssertInvalid("action")

	kept := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", deal.ID).First(ctx)
	})
	if kept.ValueMinor != 1_500_000 {
		t.Errorf("value = %d, want the later edit kept", kept.ValueMinor)
	}
}

func sequenceContact(t *testing.T, client *laraveltest.Client, workspace models.Workspace, name, phone string) models.Contact {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		email := strings.ToLower(name) + "@client.co.ke"
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: name, Email: &email, Phone: &phone}
		return contact, model.Create(ctx, &contact)
	})
}

func enrollIn(t *testing.T, client *laraveltest.Client, owner models.User, workspace models.Workspace, sequence models.Sequence, contact models.Contact) models.SequenceEnrollment {
	t.Helper()
	page := tests.Path(workspace, "/contacts/"+contact.ID.String())
	client.ActingAs(&owner).From(page).Post(tests.Path(workspace, "/sequences/"+sequence.ID.String()+"/enrollments"),
		map[string][]string{"contact_id": {contact.ID.String()}}).AssertRedirectBack()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
		return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).First(ctx)
	})
}

func enrollmentOf(t *testing.T, client *laraveltest.Client, workspace models.Workspace, contact models.Contact) models.SequenceEnrollment {
	t.Helper()

	return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.SequenceEnrollment, error) {
		return model.Query[models.SequenceEnrollment]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", contact.ID).First(ctx)
	})
}

func TestTheFollowUpWriterWritesEachContactsStep(t *testing.T) {
	client, fake := withRouter(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Demo follow-up", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{
			{"wait_days": 0, "channel": "email", "body": "Thank them for the call and ask which date suits them for a demo", "written_by_ai": true},
			{"wait_days": 2, "channel": "task", "subject": "Call them", "body": "See where they stand"},
		},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	amani := sequenceContact(t, client, workspace, "Amani", "+254711000301")
	enrollIn(t, client, owner, workspace, sequence, amani)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	if stopped := enrollmentOf(t, client, workspace, amani); stopped.Status != "stopped" || stopped.StoppedReason == nil || !strings.Contains(*stopped.StoppedReason, "follow-up writer is off") {
		t.Fatalf("with the writer off the brief must never go out as the message: %s %v", stopped.Status, stopped.StoppedReason)
	}

	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents"), map[string]any{
		"kind": "followup", "name": "Follow-up writer", "cadence": "daily", "enabled": true,
	}).AssertRedirect(page)
	baraka := sequenceContact(t, client, workspace, "Baraka", "+254711000302")
	fake.replies = []any{fake.text(map[string]any{"subject": "Thanks for today, Baraka", "body": "Hi Baraka, thanks for the call. Would Tuesday or Thursday suit you for the demo?"})}
	enrollIn(t, client, owner, workspace, sequence, baraka)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}

	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "which date suits them for a demo") || !strings.Contains(prompt, "Baraka") {
		t.Errorf("the writer must follow the brief for this contact: %s", prompt)
	}
	held := enrollmentOf(t, client, workspace, baraka)
	if held.Status != "active" || held.StepPosition != 0 || held.NextRunAt != nil {
		t.Errorf("enrollment = %s at %d due %v, want held at the written step until the message is approved", held.Status, held.StepPosition, held.NextRunAt)
	}
	emails.AssertSentTimes[mails.MessageEmail](0)
	sends := func() []models.AgentAction {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
			return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "send_message").OrderBy("created_at").OrderBy("id").Get(ctx)
		})
	}
	waiting := sends()
	if len(waiting) != 1 || waiting[0].Status != models.ActionProposed || !strings.Contains(waiting[0].Summary, "Tuesday or Thursday") {
		t.Fatalf("the written message waits for a confirm by default: %+v", waiting)
	}
	if waiting[0].EnrollmentID == nil || *waiting[0].EnrollmentID != held.ID || waiting[0].StepPosition == nil || *waiting[0].StepPosition != 0 {
		t.Errorf("the card must name its enrollment and step: %v %v", waiting[0].EnrollmentID, waiting[0].StepPosition)
	}

	client.Travel(3 * 24 * time.Hour)
	asked := len(fake.requests)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != asked || len(sends()) != 1 {
		t.Error("a held enrollment must not write or send a later step while its card waits")
	}

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/agent-actions/"+waiting[0].ID.String()), nil).AssertOK().AssertJSONPath("status", "applied")
	emails.AssertSent(func(m mails.MessageEmail, email *mail.Email) bool {
		return m.Subject == "Thanks for today, Baraka" && email.HasTo("baraka@client.co.ke")
	})
	if advanced := enrollmentOf(t, client, workspace, baraka); advanced.Status != "active" || advanced.StepPosition != 1 || advanced.NextRunAt == nil {
		t.Errorf("enrollment = %s at %d due %v, want the next step scheduled once the message went out", advanced.Status, advanced.StepPosition, advanced.NextRunAt)
	}

	dalia := sequenceContact(t, client, workspace, "Dalia", "+254711000304")
	fake.replies = []any{fake.text(map[string]any{"subject": "Thanks, Dalia", "body": "Hi Dalia, which day suits you for the demo?"})}
	stopped := enrollIn(t, client, owner, workspace, sequence, dalia)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	card := sends()[1]
	client.ActingAs(&owner).From(tests.Path(workspace, "/contacts/"+dalia.ID.String())).
		Delete(tests.Path(workspace, "/enrollments/"+stopped.ID.String())).AssertRedirectBack()
	if dismissed := sends()[1]; dismissed.Status != models.ActionDismissed {
		t.Errorf("stopping the sequence must drop its waiting card: %s", dismissed.Status)
	}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/agent-actions/"+card.ID.String()), nil).AssertInvalid("action")
	emails.AssertSentTimes[mails.MessageEmail](1)

	writer := agentNamed(t, client, workspace, models.AgentFollowUp)
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/agents/"+writer.ID.String()), map[string]any{
		"kind": "followup", "name": "Follow-up writer", "cadence": "daily", "enabled": true, "applies_changes": true,
	}).AssertRedirect(page)
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"sends_messages": true}).AssertRedirectBack()
	chiku := sequenceContact(t, client, workspace, "Chiku", "+254711000303")
	fake.replies = []any{fake.text(map[string]any{"subject": "Thanks, Chiku", "body": "Hi Chiku, which day suits you for the demo?"})}
	enrollIn(t, client, owner, workspace, sequence, chiku)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	emails.AssertSent(func(m mails.MessageEmail, email *mail.Email) bool {
		return m.Subject == "Thanks, Chiku" && email.HasTo("chiku@client.co.ke")
	})
	if sent := enrollmentOf(t, client, workspace, chiku); sent.StepPosition != 1 || sent.Status != "active" {
		t.Errorf("an auto-sent step moves on: %s at %d", sent.Status, sent.StepPosition)
	}

	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"sends_messages": false}).AssertRedirectBack()
	sequencePage := tests.Path(workspace, "/automations")
	for _, changed := range []struct {
		contact string
		phone   string
		active  bool
	}{
		{contact: "Esi", phone: "+254711000305", active: true},
		{contact: "Fara", phone: "+254711000306", active: false},
	} {
		contact := sequenceContact(t, client, workspace, changed.contact, changed.phone)
		fake.replies = []any{fake.text(map[string]any{"subject": "Thanks, " + changed.contact, "body": "Which day suits you for the demo?"})}
		enrollIn(t, client, owner, workspace, sequence, contact)
		if err := automations.AdvanceSequences(client.Context()); err != nil {
			t.Fatal(err)
		}
		cards := sends()
		waiting := cards[len(cards)-1]
		if waiting.Status != models.ActionProposed || waiting.StepID == nil {
			t.Fatalf("expected a card with the exact waiting step, got status %s and step %v", waiting.Status, waiting.StepID)
		}
		client.ActingAs(&owner).From(sequencePage).PutJSON(tests.Path(workspace, "/sequences/"+sequence.ID.String()), map[string]any{
			"name": sequence.Name, "active": changed.active, "stop_on_reply": true,
			"steps": []map[string]any{{"wait_days": 0, "channel": "email", "body": "Use the new demo wording", "written_by_ai": true}},
		}).AssertRedirectBack()
		client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/agent-actions/"+waiting.ID.String()), nil).AssertInvalid("action")
		if stopped := enrollmentOf(t, client, workspace, contact); stopped.Status != "stopped" {
			t.Errorf("the old draft was invalidated but the enrollment is still %s", stopped.Status)
		}
	}
	emails.AssertSentTimes[mails.MessageEmail](2)
}

func TestADismissedOrInterruptedFollowUpStopsItsEnrollment(t *testing.T) {
	client, fake := withRouter(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents"), map[string]any{
		"kind": "followup", "name": "Follow-up writer", "cadence": "daily", "enabled": true,
	}).AssertRedirect(page)
	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Demo follow-up", "active": true,
		"steps": []map[string]any{
			{"wait_days": 0, "channel": "email", "body": "Ask which date suits them for a demo", "written_by_ai": true},
			{"wait_days": 0, "channel": "task", "subject": "Call them", "body": "See where they stand"},
		},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	amani := sequenceContact(t, client, workspace, "Amani", "+254711000301")
	fake.replies = []any{fake.text(map[string]any{"subject": "Thanks, Amani", "body": "Hi Amani, which day suits you?"})}
	enrollIn(t, client, owner, workspace, sequence, amani)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	card := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "send_message").First(ctx)
	})
	client.Travel(2 * time.Hour)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}
	if waiting := enrollmentOf(t, client, workspace, amani); waiting.Status != "active" {
		t.Fatalf("an enrollment waiting on its card is not interrupted: %s", waiting.Status)
	}
	client.ActingAs(&owner).Delete(tests.Path(workspace, "/agent-actions/"+card.ID.String())).AssertOK()
	if stopped := enrollmentOf(t, client, workspace, amani); stopped.Status != "stopped" || stopped.StoppedReason == nil || !strings.Contains(*stopped.StoppedReason, "dismissed") {
		t.Errorf("dismissing the card stops the enrollment instead of holding it forever: %s %v", stopped.Status, stopped.StoppedReason)
	}

	baraka := sequenceContact(t, client, workspace, "Baraka", "+254711000302")
	fake.replies = []any{fake.text(map[string]any{"subject": "Thanks, Baraka", "body": "Hi Baraka, which day suits you?"})}
	held := enrollIn(t, client, owner, workspace, sequence, baraka)
	if err := (automations.SequenceRun{WorkspaceID: workspace.ID, EnrollmentID: held.ID}).Failed(client.Context(), errors.New("worker crashed")); err != nil {
		t.Fatal(err)
	}
	if stopped := enrollmentOf(t, client, workspace, baraka); stopped.Status != "stopped" || stopped.StoppedReason == nil || !strings.Contains(*stopped.StoppedReason, "interrupted") {
		t.Errorf("a failed sequence workflow stops the enrollment for a person to check: %s %v", stopped.Status, stopped.StoppedReason)
	}

	emails.AssertSentTimes[mails.MessageEmail](0)
}

func TestAFollowUpThatFailsToSendStopsTheSequenceAtThatStep(t *testing.T) {
	client, fake := withRouter(t, map[string]string{"REACH_KEY": "reach_test_key", "REACH_URL": "https://reach.example.com"})
	fake.http.Respond("reach.example.com/v1/messages", httpclienttest.JSON(map[string]any{"error": map[string]any{"message": "number unreachable"}}).WithStatus(422))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents"), map[string]any{
		"kind": "followup", "name": "Follow-up writer", "cadence": "daily", "enabled": true, "applies_changes": true,
	}).AssertRedirect(page)
	client.ActingAs(&owner).From(tests.Path(workspace, "/settings/workspace")).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"sends_messages": true}).AssertRedirectBack()
	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Demo follow-up", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{
			{"wait_days": 0, "channel": "whatsapp", "body": "Ask which date suits them for a demo", "written_by_ai": true},
			{"wait_days": 0, "channel": "whatsapp", "body": "Thank them again"},
		},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	amani := sequenceContact(t, client, workspace, "Amani", "+254711000301")
	fake.replies = []any{fake.text(map[string]any{"subject": "", "body": "Hi Amani, which day suits you for the demo?"})}
	enrollIn(t, client, owner, workspace, sequence, amani)
	if err := automations.AdvanceSequences(client.Context()); err != nil {
		t.Fatal(err)
	}

	failed := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "send_message").Get(ctx)
	})
	if len(failed) != 1 || failed[0].Status != models.ActionFailed {
		t.Fatalf("a send the provider refused is a failed change, not an applied one: %+v", failed)
	}
	enrollment := enrollmentOf(t, client, workspace, amani)
	if enrollment.Status != "stopped" || enrollment.StepPosition != 0 || enrollment.StoppedReason == nil {
		t.Errorf("enrollment = %s at %d (%v), want stopped at the step that failed", enrollment.Status, enrollment.StepPosition, enrollment.StoppedReason)
	}
}

func TestTheFollowUpWriterReadsRepliesAndActsOnThem(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	secret := reachSecret(t, client, workspace)
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents"), map[string]any{
		"kind": "followup", "name": "Follow-up writer", "cadence": "daily", "enabled": true,
	}).AssertRedirect(page)
	client.ActingAs(&owner).From(tests.Path(workspace, "/automations")).PostJSON(tests.Path(workspace, "/sequences"), map[string]any{
		"name": "Nurture", "active": true, "stop_on_reply": true,
		"steps": []map[string]any{{"wait_days": 3, "channel": "task", "subject": "Call them", "body": "See where they stand"}},
	}).AssertRedirectBack()
	sequence := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Sequence, error) {
		return model.Query[models.Sequence]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})

	reply := func(id, from, text string, kind agents.ReplyKind) {
		fake.replies = []any{
			fake.text(map[string]any{"intent": "other", "sentiment": "neutral", "summary": text}),
			fake.text(map[string]any{"kind": kind, "why": text}),
		}
		payload, _ := json.Marshal(map[string]any{
			"id": "evt_" + id, "type": "message.received", "created_at": client.Now(),
			"data": map[string]any{"id": id, "channel": "whatsapp", "direction": "inbound", "from": from, "text": text},
		})
		timestamp := fmt.Sprint(client.Now().Unix())
		client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
			PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()
	}

	away := sequenceContact(t, client, workspace, "Dalia", "+254711000401")
	enrollIn(t, client, owner, workspace, sequence, away)
	reply("away-1", "+254711000401", "I am out of the office until next Monday.", agents.ReplyAway)
	resumed := enrollmentOf(t, client, workspace, away)
	if resumed.Status != "active" || resumed.NextRunAt == nil || resumed.NextRunAt.Before(client.Now().AddDate(0, 0, 6)) {
		t.Errorf("an out-of-office reply resumes the sequence a week later: %s %v", resumed.Status, resumed.NextRunAt)
	}

	done := sequenceContact(t, client, workspace, "Ekon", "+254711000402")
	enrollIn(t, client, owner, workspace, sequence, done)
	reply("stop-1", "+254711000402", "Please do not message me again.", agents.ReplyStop)
	if enrollmentOf(t, client, workspace, done).Status != "stopped" {
		t.Error("asking to stop ends the sequence")
	}
	consents := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Consent, error) {
		return model.Query[models.Consent]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", done.ID).Get(ctx)
	})
	if len(consents) != 1 || consents[0].Status != "withdrawn" || consents[0].Channel != "whatsapp" {
		t.Errorf("consents = %+v, want WhatsApp withdrawn", consents)
	}

	keen := sequenceContact(t, client, workspace, "Faraji", "+254711000403")
	enrollIn(t, client, owner, workspace, sequence, keen)
	reply("keen-1", "+254711000403", "Yes, send me the pricing.", agents.ReplyInterested)
	suggested := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "create_task").Get(ctx)
	})
	if len(suggested) != 1 || !strings.Contains(suggested[0].Summary, "Reply to Faraji") || suggested[0].Status != models.ActionProposed {
		t.Errorf("an interested reply suggests replying: %+v", suggested)
	}
	if review := fmt.Sprint(fake.requests[len(fake.requests)-1]["messages"]); !strings.Contains(review, "send me the pricing") {
		t.Errorf("the review must read the reply: %s", review)
	}
}

func wavClip() []byte {
	samples := make([]byte, 800)
	header := []byte("RIFF")
	header = append(header, le32(uint32(36+len(samples)))...)
	header = append(header, []byte("WAVEfmt ")...)
	header = append(header, le32(16)...)
	header = append(header, 1, 0, 1, 0)
	header = append(header, le32(8000)...)
	header = append(header, le32(8000)...)
	header = append(header, 1, 0, 8, 0)
	header = append(header, []byte("data")...)
	header = append(header, le32(uint32(len(samples)))...)

	return append(header, samples...)
}

func le32(value uint32) []byte {
	return []byte{byte(value), byte(value >> 8), byte(value >> 16), byte(value >> 24)}
}

func enableCapture(t *testing.T, client *laraveltest.Client, owner models.User, workspace models.Workspace) {
	t.Helper()
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/agents"), map[string]any{
		"kind": "capture", "name": "Capture", "owner_id": owner.ID, "cadence": "daily", "enabled": true,
	}).AssertRedirect(page)
}

func TestCaptureTurnsAMessageIntoSuggestedChanges(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	secret := reachSecret(t, client, workspace)
	enableCapture(t, client, owner, workspace)

	deliver := func(id, from, text string) {
		payload, _ := json.Marshal(map[string]any{
			"id": "evt_" + id, "type": "message.received", "created_at": client.Now(),
			"data": map[string]any{"id": id, "channel": "whatsapp", "direction": "inbound", "from": from, "text": text},
		})
		timestamp := fmt.Sprint(client.Now().Unix())
		client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
			PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()
	}

	fake.replies = []any{
		fake.text(map[string]any{"intent": "buying", "sentiment": "positive", "summary": "Wants a quote."}),
		fake.reply("",
			fake.call("call_1", "create_deal", map[string]any{"title": "20 receipt printers for Kilimo"}),
			fake.call("call_2", "create_task", map[string]any{"subject": "Call Wanjiku about the printers", "due": "2026-12-11T10:00"}),
		),
		fake.reply("Proposed a deal and a call."),
	}
	deliver("cap-1", "+254711000501", "Hi, Wanjiku from Kilimo here. Please send a quote for 20 receipt printers, and call me on Friday.")

	if len(fake.requests) != 3 {
		t.Fatalf("made %d requests, want triage then a capture conversation", len(fake.requests))
	}
	if prompt := fmt.Sprint(fake.requests[1]["messages"]); !strings.Contains(prompt, "20 receipt printers") || !strings.Contains(prompt, "keep the CRM up to date") {
		t.Errorf("capture must read the message: %s", prompt)
	}
	if tools := fmt.Sprint(fake.requests[1]["tools"]); strings.Contains(tools, "send_message") || strings.Contains(tools, "send_quote") {
		t.Error("capture never offers tools that reach customers")
	}
	capture := agentNamed(t, client, workspace, models.AgentCapture)
	proposed := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
		return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).OrderBy("tool").Get(ctx)
	})
	if len(proposed) != 2 || proposed[0].Tool != "create_deal" || proposed[0].AgentID == nil || *proposed[0].AgentID != capture.ID || proposed[0].Status != models.ActionProposed {
		t.Fatalf("proposals = %+v", proposed)
	}
	if runs := agentRuns(t, client, workspace, capture); len(runs) != 1 || runs[0].Proposed != 2 {
		t.Errorf("runs = %+v", runs)
	}
	client.ActingAs(&owner).Get(tests.Path(workspace, "/suggestions")).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("actions", 2).Equals("suggestions", float64(2))
	})

	fake.replies = []any{fake.text(map[string]any{"intent": "other", "sentiment": "neutral", "summary": "An automated notice."})}
	deliver("cap-2", "+254711000502", "ok")
	if len(fake.requests) != 4 {
		t.Errorf("a two-letter message is not worth a capture: %d requests", len(fake.requests))
	}
}

func TestCaptureReadsNotesPeopleLogAndRecordPagesShowWhatWaits(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	enableCapture(t, client, owner, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "update_deal", map[string]any{"deal_id": deal.ID.String(), "expected_close_on": "2027-01-31"})),
		fake.reply("Proposed moving the close date."),
	}
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/timeline"), map[string]any{
		"kind": "note", "subject": "Spoke to their CFO", "body": "They will sign at the end of January once the budget is approved.", "deal_id": deal.ID,
	}).AssertRedirect(page)

	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "sign at the end of January") || !strings.Contains(prompt, "Fleet tracking") {
		t.Fatalf("capture must read the note with what the CRM knows about the deal: %s", prompt)
	}
	client.ActingAs(&owner).Get(page).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("extras.suggestions", 1).Equals("extras.suggestions.0.tool", "update_deal").
			Count("extras.links", 1).Equals("extras.links.0.name", owner.Name)
	})

	colleague := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	client.ActingAs(&colleague).Get(page).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("extras.suggestions", 0)
	})
}

func TestARecordingAndAVoiceNoteAreTranscribed(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	fake.replies = []any{
		fake.reply("Speaker 1: We can sign once legal reviews it. Speaker 2: I will send the contract on Monday."),
		fake.text(map[string]any{"summary": "Legal reviews, then they sign.", "action_items": []any{map[string]any{"subject": "Send the contract", "due_in_days": 3, "why": "Promised"}}, "value": "", "close_date": "", "sentiment": "positive"}),
	}
	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/records/deal/"+deal.ID.String()+"/ai/recording"), nil, webtest.File{
		Field: "file", Name: "call.txt", Content: []byte("not audio"),
	}).AssertInvalid("file")
	client.ActingAs(&owner).From(page).Upload(tests.Path(workspace, "/records/deal/"+deal.ID.String()+"/ai/recording"), nil, webtest.File{
		Field: "file", Name: "call.wav", Content: wavClip(),
	}).AssertRedirect(page)

	heard := fake.requests[0]
	if route := fmt.Sprint(heard["models"]); route != "[google/gemini-3.7-flash]" {
		t.Errorf("only models that listen may hear a recording: %s", route)
	}
	if body := fmt.Sprint(heard["messages"]); !strings.Contains(body, "input_audio") || !strings.Contains(body, "format:wav") {
		t.Errorf("the recording must go as audio: %.300s", body)
	}
	calls := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityCall).Get(ctx)
	})
	if len(calls) != 1 || calls[0].Subject != "Call recording" || calls[0].Body == nil || !strings.Contains(*calls[0].Body, "send the contract on Monday") || !strings.Contains(*calls[0].Body, "Legal reviews") {
		t.Fatalf("calls = %+v", calls)
	}

	fake.replies = []any{fake.reply("Met Baraka at the expo, they want 40 units, call back Friday.")}
	voice := "0193f2b0-0000-7000-8000-000000000001"
	for range 2 {
		client.ActingAs(&owner).Upload(tests.Path(workspace, "/captures/voice"), url.Values{"id": {voice}}, webtest.File{
			Field: "file", Name: "note.wav", Content: wavClip(),
		}).AssertOK().AssertJSONPath("saved.0", voice)
		fake.replies = []any{fake.reply("Met Baraka at the expo, they want 40 units, call back Friday.")}
	}
	notes := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Activity, error) {
		return model.Query[models.Activity]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.ActivityNote).Get(ctx)
	})
	if len(notes) != 1 || notes[0].Subject != "Voice note" || notes[0].Body == nil || !strings.Contains(*notes[0].Body, "40 units") {
		t.Errorf("a voice note is saved once as a note: %+v", notes)
	}
}

func TestAManagerSetsUpTheWorkspaceFromADescription(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	enableAI(t, client, workspace)
	page := tests.Path(workspace, "/settings/pipelines")

	plan := map[string]any{
		"pipelines": []any{
			map[string]any{"name": "Homes", "stages": []any{
				map[string]any{"name": "Enquiry", "probability": 10, "rot_days": 3},
				map[string]any{"name": "Site visit", "probability": 40, "rot_days": 7},
				map[string]any{"name": "Quote sent", "probability": 140, "rot_days": 0},
			}},
			map[string]any{"name": "Businesses", "stages": []any{
				map[string]any{"name": "Lead", "probability": 5, "rot_days": 14},
				map[string]any{"name": "Proposal", "probability": 50, "rot_days": 30},
			}},
			map[string]any{"name": "Broken", "stages": []any{map[string]any{"name": "Only one", "probability": 5, "rot_days": 0}}},
		},
		"fields": []any{
			map[string]any{"entity": "deal", "label": "Roof type", "kind": "choice", "options": []string{"Iron sheet", "Tile", "Concrete"}},
			map[string]any{"entity": "deal", "label": "System size (kW)", "kind": "number", "options": []string{}},
			map[string]any{"entity": "partner", "label": "Not allowed here", "kind": "text", "options": []string{}},
		},
		"tags": []string{"Referral", "Expo lead"},
	}
	aiPlan := map[string]any{
		"pipelines": plan["pipelines"],
		"fields":    plan["fields"].([]any)[:2],
		"tags":      plan["tags"],
	}
	fake.replies = []any{fake.text(aiPlan)}

	client.ActingAs(&member).PostJSON(tests.Path(workspace, "/setup/plan"), map[string]any{"description": "Solar installs"}).AssertForbidden()
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/setup/plan"), map[string]any{"description": "We install solar for homes and businesses."}).
		AssertOK().AssertJSONPath("pipelines.0.name", "Homes").AssertJSONPath("tags.1", "Expo lead")
	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "install solar for homes and businesses") {
		t.Errorf("the plan must come from the description: %s", prompt)
	}

	client.ActingAs(&member).From(page).PostJSON(tests.Path(workspace, "/setup"), map[string]any{"plan": plan}).AssertForbidden()
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/setup"), map[string]any{"plan": plan}).AssertRedirect(page)
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/setup"), map[string]any{"plan": map[string]any{"fields": plan["fields"]}}).AssertInvalid("plan")

	pipelines := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Pipeline, error) {
		return model.Query[models.Pipeline]().
			WithWhere("stages", func(q *model.Builder[models.PipelineStage]) *model.Builder[models.PipelineStage] {
				return q.OrderBy("position")
			}).
			WhereEq("workspace_id", workspace.ID).OrderBy("position").Get(ctx)
	})
	if len(pipelines) != 2 || pipelines[0].Name != "Homes" || pipelines[1].Name != "Businesses" {
		t.Fatalf("pipelines = %+v, want the default replaced by Homes and Businesses added", pipelines)
	}
	stages := pipelines[0].Stages
	if len(stages) != 3 || stages[1].Name != "Site visit" || stages[2].Probability != 100 || stages[2].RotDays != nil || stages[0].RotDays == nil || *stages[0].RotDays != 3 {
		t.Errorf("stages = %+v", stages)
	}
	fields := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.CustomField, error) {
		return model.Query[models.CustomField]().WhereEq("workspace_id", workspace.ID).OrderBy("position").Get(ctx)
	})
	if len(fields) != 2 || fields[0].Label != "Roof type" || fields[0].Kind != models.FieldChoice {
		t.Errorf("fields = %+v, want the two deal fields and nothing on partners", fields)
	}
	tags := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Tag]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	})
	if tags != 2 {
		t.Errorf("tags = %d", tags)
	}

	tests.Deal(t, client, workspace, owner, "First install", 300_000, nil)
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/setup"), map[string]any{"plan": plan}).AssertRedirect(page)
	again := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.Pipeline]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	})
	if again != 4 {
		t.Errorf("once deals exist the plan adds pipelines beside the old ones: %d pipelines", again)
	}
	if refields := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.CustomField]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	}); refields != 2 {
		t.Errorf("a field the workspace already has is not added twice: %d", refields)
	}
}

func TestTheAssistantMatchesImportColumnsTheNamesMissed(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	body := []byte("Company,Simu,Mahali\nKilimo Traders,+254711000601,Nakuru\nSavannah Tools,+254711000602,Eldoret\n")

	fake.replies = []any{fake.text(map[string]any{"matches": []any{
		map[string]any{"field": "phone", "column": 1},
		map[string]any{"field": "city", "column": 2},
		map[string]any{"field": "email", "column": 0},
		map[string]any{"field": "nonsense", "column": 2},
	}})}
	review := upload(t, client, owner, workspace, "companies", "accounts.csv", body)
	for range 2 {
		client.ActingAs(&owner).Get(review).AssertOK().AssertInertiaMatches(func(props *webtest.JSON) {
			props.Equals("mapping.name", float64(0)).Equals("mapping.phone", float64(1)).Equals("mapping.city", float64(2)).
				Equals("mapping.email", nil).Count("guessed", 2)
		})
	}
	if len(fake.requests) != 1 {
		t.Errorf("the match is asked once per file, made %d requests", len(fake.requests))
	}
	if prompt := fmt.Sprint(fake.requests[0]["messages"]); !strings.Contains(prompt, "Simu") || !strings.Contains(prompt, "+254711000601") || strings.Contains(prompt, "- name (") {
		t.Errorf("the assistant sees only the unmatched fields, with the headers and sample values: %s", prompt)
	}
}

func assistantHook(t *testing.T, client *laraveltest.Client, event map[string]any) *webtest.Response {
	t.Helper()
	payload, _ := json.Marshal(event)
	timestamp := fmt.Sprint(client.Now().Unix())

	return client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign("whsec_assistant", timestamp, string(payload))).
		PostBody("/hooks/assistant", "application/json", payload)
}

func TestPeopleTalkToTheAssistantFromWhatsAppAndTelegram(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"OPENROUTER_API_KEY": "test-key", "OPENROUTER_BASE_URL": "https://openrouter.test/api/v1",
		"REACH_ASSISTANT_SECRET": "whsec_assistant", "REACH_WHATSAPP_NUMBER": "+254700000100", "REACH_TELEGRAM_BOT": "@noria_crm_bot",
	}))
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
			return httpclienttest.JSON(reply)
		}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)

	link := client.ActingAs(&owner).PostJSON("/account/assistant-links", map[string]any{"channel": "whatsapp"}).AssertOK().
		JSON[struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}]()
	if !strings.HasPrefix(link.URL, "https://wa.me/254700000100?text=LINK") || len(link.Code) != 6 {
		t.Fatalf("link = %+v", link)
	}

	assistantHook(t, client, map[string]any{"id": "evt_bad", "type": "message.received"}).AssertNoContent()
	client.WithHeader("Reach-Signature", "t=1,v1=nope").PostBody("/hooks/assistant", "application/json", []byte(`{}`)).AssertUnauthorized()
	assistantHook(t, client, map[string]any{"id": "evt_l1", "type": "message.received",
		"data": map[string]any{"id": "m1", "channel": "whatsapp", "from": "+254711000700", "text": "LINK " + link.Code}}).AssertNoContent()
	linkedUser, _ := model.Find[models.User](client.Context(), owner.ID)
	if linkedUser.WhatsAppPhone == nil || *linkedUser.WhatsAppPhone != "+254711000700" {
		t.Fatalf("whatsapp = %v, want the number that sent the code", linkedUser.WhatsAppPhone)
	}
	assistantHook(t, client, map[string]any{"id": "evt_l2", "type": "message.received",
		"data": map[string]any{"id": "m2", "channel": "whatsapp", "from": "+254711000799", "text": "LINK " + link.Code}}).AssertNoContent()
	if again, _ := model.Find[models.User](client.Context(), owner.ID); *again.WhatsAppPhone != "+254711000700" {
		t.Error("a code links one number, once")
	}

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "move_deal", map[string]any{"deal_id": deal.ID.String(), "stage": "Negotiation"})),
		fake.reply("I proposed moving [Fleet tracking](/deals/" + deal.ID.String() + ") to Negotiation."),
	}
	assistantHook(t, client, map[string]any{"id": "evt_c1", "type": "message.received",
		"data": map[string]any{"id": "m3", "channel": "whatsapp", "from": "+254711000700", "text": "Fleet tracking is in negotiation now"}}).AssertNoContent()
	assistantHook(t, client, map[string]any{"id": "evt_c1", "type": "message.received",
		"data": map[string]any{"id": "m3", "channel": "whatsapp", "from": "+254711000700", "text": "Fleet tracking is in negotiation now"}}).AssertNoContent()
	if len(fake.requests) != 2 {
		t.Fatalf("made %d requests, want one conversation for one delivered message", len(fake.requests))
	}
	waiting := func() []models.AgentAction {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
			return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).Get(ctx)
		})
	}
	if actions := waiting(); len(actions) != 1 || actions[0].Status != models.ActionProposed || actions[0].RequesterID != owner.ID {
		t.Fatalf("actions = %+v", actions)
	}
	confirmation := "Yes " + waiting()[0].ID.String()[24:]

	assistantHook(t, client, map[string]any{"id": "evt_c2", "type": "message.received",
		"data": map[string]any{"id": "m4", "channel": "whatsapp", "from": "+254711000700", "text": confirmation}}).AssertNoContent()
	if actions := waiting(); actions[0].Status != models.ActionApplied {
		t.Errorf("YES confirms what waits: %s", actions[0].Status)
	}
	if len(fake.requests) != 2 {
		t.Error("a YES needs no AI")
	}

	assistantHook(t, client, map[string]any{"id": "evt_s1", "type": "message.received",
		"data": map[string]any{"id": "m5", "channel": "whatsapp", "from": "+254799999999", "text": "Who is this?"}}).AssertNoContent()
	if len(fake.requests) != 2 {
		t.Error("a stranger never reaches the assistant")
	}

	telegramLink := client.ActingAs(&owner).PostJSON("/account/assistant-links", map[string]any{"channel": "telegram"}).AssertOK().
		JSON[struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}]()
	if telegramLink.URL != "https://t.me/noria_crm_bot?start=LINK-"+telegramLink.Code {
		t.Errorf("telegram link = %s", telegramLink.URL)
	}
	assistantHook(t, client, map[string]any{"id": "evt_t1", "type": "telegram.chat_linked",
		"data": map[string]any{"chat_id": "731000222", "start_param": "LINK-" + telegramLink.Code}}).AssertNoContent()
	if user, _ := model.Find[models.User](client.Context(), owner.ID); user.TelegramChat == nil || *user.TelegramChat != "731000222" {
		t.Fatalf("telegram = %v", user.TelegramChat)
	}
	client.ActingAs(&owner).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("assistant.telegram_linked", true).Equals("assistant.whatsapp_linked", true).Equals("text_channels.telegram", true)
	})
	client.ActingAs(&owner).From("/account").Delete("/account/assistant-links/telegram").AssertRedirect("/account")
	if user, _ := model.Find[models.User](client.Context(), owner.ID); user.TelegramChat != nil {
		t.Error("unlinking forgets the chat")
	}
}

func TestAssistantChatsStaySeparatePerWorkspaceAndChannel(t *testing.T) {
	client, fake := withRouter(t, map[string]string{
		"REACH_ASSISTANT_SECRET": "whsec_assistant", "REACH_WHATSAPP_NUMBER": "+254700000100", "REACH_TELEGRAM_BOT": "@noria_crm_bot",
	})
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	other, err := actions.CreateWorkspace(client.Context(), owner, "Globex", "KES")
	if err != nil {
		t.Fatal(err)
	}
	enableAI(t, client, workspace)
	enableAI(t, client, other)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	use := func(chosen models.Workspace) {
		if _, err := db.Exec(client.Context(), "UPDATE users SET whatsapp_phone = ?, telegram_chat = ?, current_workspace_id = ? WHERE id = ?",
			"+254711000700", "731000222", chosen.ID, owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	say := func(id, channel, text string) {
		data := map[string]any{"id": id, "channel": channel, "from": "+254711000700", "text": text}
		if channel == "telegram" {
			data["chat_id"] = "731000222"
		}
		assistantHook(t, client, map[string]any{"id": "evt_" + id, "type": "message.received", "data": data}).AssertNoContent()
	}
	status := func() models.ActionStatus {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.ActionStatus, error) {
			action, err := model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "move_deal").First(ctx)
			return action.Status, err
		})
	}
	lastPrompt := func() string { return fmt.Sprint(fake.requests[len(fake.requests)-1]["messages"]) }

	use(workspace)
	fake.replies = []any{
		fake.reply("", fake.call("call_1", "move_deal", map[string]any{"deal_id": deal.ID.String(), "stage": "Negotiation"})),
		fake.reply("I proposed moving Fleet tracking to Negotiation."),
	}
	say("w1", "whatsapp", "Fleet tracking is in negotiation now")
	actionID := tests.Scoped(t, client, workspace, func(ctx context.Context) (string, error) {
		return db.SelectOne[string](ctx, "SELECT id::text FROM agent_actions WHERE workspace_id = ?", workspace.ID)
	})
	confirmation := "Yes " + actionID[24:]

	fake.replies = []any{fake.reply("Yes to what?")}
	say("t1", "telegram", confirmation)
	say("t2", "telegram", "What is in my pipeline?")
	if status() != models.ActionProposed {
		t.Error("a YES on Telegram must not confirm what was shown on WhatsApp")
	}
	if strings.Contains(lastPrompt(), "negotiation now") {
		t.Error("the Telegram conversation must not carry the WhatsApp history")
	}

	use(other)
	fake.replies = []any{fake.reply("Nothing waits here.")}
	say("w2", "whatsapp", confirmation)
	say("w4", "whatsapp", "What is in my pipeline?")
	if status() != models.ActionProposed {
		t.Error("a YES in another workspace must not confirm this one's changes")
	}
	if strings.Contains(lastPrompt(), "negotiation now") {
		t.Error("another workspace must not see this workspace's history")
	}

	use(workspace)
	fake.replies = []any{
		fake.reply("", fake.call("call_2", "create_company", map[string]any{"name": "Harbor Systems"})),
		fake.reply("I proposed adding Harbor Systems."),
	}
	say("new_batch", "whatsapp", "Add Harbor Systems")
	second := func() models.AgentAction {
		return tests.Scoped(t, client, workspace, func(ctx context.Context) (models.AgentAction, error) {
			return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("tool", "create_company").First(ctx)
		})
	}
	newer := second()
	asked := len(fake.requests)
	say("bare", "whatsapp", "Yes")
	if status() != models.ActionProposed {
		t.Fatal("a bare YES confirmed a proposal")
	}
	say("w3", "whatsapp", confirmation)
	if status() != models.ActionApplied || len(fake.requests) != asked {
		t.Errorf("a YES on the channel and workspace that showed the change confirms it: %s", status())
	}
	say("retry", "whatsapp", confirmation)
	if second().Status != models.ActionProposed {
		t.Fatal("the older code changed the newer batch")
	}
	say("dismiss_batch", "whatsapp", "No "+newer.ID.String()[24:])
	if second().Status != models.ActionDismissed {
		t.Fatal("the newer code did not dismiss its own batch")
	}

	client.Attempt(agents.ChatJob{UserID: owner.ID, Channel: "whatsapp", To: "+254799999999", Text: "Anything new?"}).AssertSucceeded()
	if _, err := db.Exec(client.Context(), "UPDATE users SET retired_at = ? WHERE id = ?", client.Now(), owner.ID); err != nil {
		t.Fatal(err)
	}
	client.Attempt(agents.ChatJob{UserID: owner.ID, Channel: "whatsapp", To: "+254711000700", Text: "Anything new?"}).AssertSucceeded()
	if len(fake.requests) != asked {
		t.Error("a queued chat must not run once the number is unlinked or the person retired")
	}
}

func TestWorkspaceKnowledgeIsReadSearchedAndCited(t *testing.T) {
	client, fake := withRouter(t)
	var embedded [][]string
	fakeEmbeddings(fake, &embedded)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	enableAI(t, client, workspace)
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	settings := tests.Path(workspace, "/settings/knowledge")
	fake.http.Respond("docs.example.test/fleet", httpclienttest.Text("<html><body><h1>Fleet</h1><p>Truck tracking costs 900 a vehicle a month.</p></body></html>").
		WithHeader("Content-Type", "text/html"))

	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/knowledge"), map[string]any{"title": "Payroll prices", "kind": "text"}).AssertInvalid("text")
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/knowledge"), map[string]any{
		"title": "Payroll prices", "kind": "text", "text": "Payroll costs 150 per employee a month.\n\nSalary advances are free for the first year.",
	}).AssertRedirect(settings)
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/knowledge"), map[string]any{
		"title": "Fleet page", "kind": "url", "url": "https://docs.example.test/fleet",
	}).AssertRedirect(settings)

	client.ActingAs(&owner).Get(settings).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("sources.0.title", "Fleet page").Equals("sources.0.status", "ready").Equals("sources.1.status", "ready").Equals("sources.1.chunks", float64(1))
	})
	if len(embedded) != 2 || !strings.Contains(embedded[1][0], "Truck tracking") || strings.Contains(embedded[1][0], "<p>") {
		t.Errorf("each source is embedded from its text: %v", embedded)
	}

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "search_knowledge", map[string]any{"query": "how much is truck tracking"})),
		fake.reply("Truck tracking is 900 a vehicle a month, per the Fleet page."),
	}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "What do we charge for fleet tracking?"}).
		AssertOK().AssertJSONPath("answer", "Truck tracking is 900 a vehicle a month, per the Fleet page.")
	if followUp := fmt.Sprint(fake.requests[len(fake.requests)-1]["messages"]); !strings.Contains(followUp, "900 a vehicle") || !strings.Contains(followUp, "Fleet page") {
		t.Errorf("the tool result must carry the passage and its source: %s", followUp)
	}

	fake.replies = []any{fake.text(map[string]any{"subject": "Payroll", "body": "Hi Achieng, payroll is 150 per employee."})}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/records/contact/"+contact.ID.String()+"/ai/draft"), map[string]string{"channel": "email", "instruction": "Quote our payroll price"}).
		AssertOK()
	if prompt := fmt.Sprint(fake.requests[len(fake.requests)-1]["messages"]); !strings.Contains(prompt, "150 per employee") || strings.Contains(prompt, "900 a vehicle") {
		t.Errorf("drafts draw on the closest passages: %s", prompt)
	}

	fleet := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.KnowledgeSource, error) {
		return model.Query[models.KnowledgeSource]().WhereEq("workspace_id", workspace.ID).WhereEq("title", "Fleet page").First(ctx)
	})
	client.ActingAs(&otherOwner).From(tests.Path(other, "/settings/knowledge")).Delete(tests.Path(other, "/knowledge/"+fleet.ID.String())).AssertNotFound()
	client.ActingAs(&member).From(settings).Delete(tests.Path(workspace, "/knowledge/"+fleet.ID.String())).AssertForbidden()
	client.ActingAs(&owner).From(settings).Delete(tests.Path(workspace, "/knowledge/"+fleet.ID.String())).AssertRedirect(settings)
	left := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return db.SelectOne[int](ctx, "SELECT count(*) FROM embeddings WHERE workspace_id = ? AND entity = 'knowledge'", workspace.ID)
	})
	if left != 1 {
		t.Errorf("removing a source drops its passages from search, %d left", left)
	}
}

func TestClosingADealQueuesAReviewOfWhyItWasWonOrLost(t *testing.T) {
	client, fake := withRouter(t)
	queued := queuetest.New(client, queuetest.Only(ai.RetroJob{}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	deal := tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/deals/"+deal.ID.String())

	client.ActingAs(&owner).From(page).PostJSON(page+"/outcome", map[string]any{"outcome": "lost", "lost_reason": "Price"}).AssertRedirect(page)
	jobs := queued.Pushed[ai.RetroJob]()
	if len(jobs) != 1 || jobs[0].Job.DealID != deal.ID {
		t.Fatalf("queued %d reviews", len(jobs))
	}

	fake.replies = []any{fake.text(map[string]any{
		"summary": "They chose a cheaper tracker after the trial ran long.", "factors": []string{"Price", "Slow trial"}, "lesson": "Time-box trials to two weeks.",
	})}
	if err := jobs[0].Job.Handle(client.Context()); err != nil {
		t.Fatal(err)
	}
	if prompt := fmt.Sprint(fake.requests[len(fake.requests)-1]["messages"]); !strings.Contains(prompt, "The reason the rep gave: Price") || !strings.Contains(prompt, "Fleet tracking") {
		t.Errorf("the review reads the deal and the rep's reason: %s", prompt)
	}
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Has("extras.retro.content")
	})

	client.ActingAs(&owner).From(page).Delete(page + "/outcome").AssertRedirect(page)
	if err := jobs[0].Job.Handle(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 1 {
		t.Errorf("a reopened deal is not reviewed, made %d calls", len(fake.requests))
	}
}

func TestTheAssistantDraftsAFormFromAPlainDescription(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	stage := tests.Stages(t, client, workspace)[0]
	branches := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CustomField, error) {
		field := models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityCompany, Key: "branches", Label: "Branches", Kind: models.FieldChoice}
		if err := model.Create(ctx, &field); err != nil {
			return field, err
		}
		option := models.CustomFieldOption{WorkspaceID: workspace.ID, CustomFieldID: field.ID, Label: "One"}
		return field, model.Create(ctx, &option)
	})
	plan := tests.Path(workspace, "/forms/plan")
	request := map[string]any{"description": "For school bursars: student numbers, which term they want delivery, and their branches"}

	client.ActingAs(&owner).PostJSON(plan, request).AssertInvalid("ai")
	enableAI(t, client, workspace)
	client.ActingAs(&member).PostJSON(plan, request).AssertForbidden()
	client.ActingAs(&owner).PostJSON(plan, map[string]any{"description": ""}).AssertInvalid("description")

	planned := map[string]any{
		"name": "School supplies", "title": "Equip your school — on time", "intro": "Tell us about your school and we’ll quote within a day.",
		"submit_label": "Get a quote", "thanks": "Thanks. Expect a quote within one working day.", "consent_text": "", "creates_deal": false,
		"questions": []map[string]any{
			{"kind": "email", "field_key": "", "label": "School email", "placeholder": "bursar@school.ac.ke", "required": false},
			{"kind": "field", "field_key": "branches", "label": "How many campuses?", "placeholder": "Pick one", "required": true},
			{"kind": "new_field", "field_key": "", "new_field": map[string]any{"entity": "company", "label": "Students enrolled", "kind": "number", "options": []string{}}, "label": "Students enrolled", "placeholder": "850", "required": true},
			{"kind": "new_field", "field_key": "", "new_field": map[string]any{"entity": "deal", "label": "Delivery term", "kind": "choice", "options": []string{"Term 1", "Term 2", "Term 3", "term 1"}}, "label": "Which term?", "placeholder": "", "required": false},
			{"kind": "new_field", "field_key": "", "new_field": map[string]any{"entity": "contact", "label": "Role", "kind": "choice", "options": []string{"Bursar"}}, "label": "Your role", "placeholder": "", "required": false},
			{"kind": "field", "field_key": "made_up", "label": "Ghost", "placeholder": "", "required": false},
			{"kind": "phone", "field_key": "", "label": "Phone", "placeholder": "+254 7", "required": false},
			{"kind": "phone", "field_key": "", "label": "Phone again", "placeholder": "", "required": false},
			{"kind": "message", "field_key": "", "label": "Anything else we should know?", "placeholder": "Delivery address, deadlines", "required": false},
		},
	}
	fake.replies = []any{fake.text(planned)}
	draft := client.ActingAs(&owner).PostJSON(plan, request).AssertOK().JSON[struct {
		Draft struct {
			Name            string           `json:"name"`
			Title           string           `json:"title"`
			Intro           string           `json:"intro"`
			SubmitLabel     string           `json:"submit_label"`
			CreatesDeal     bool             `json:"creates_deal"`
			PipelineStageID string           `json:"pipeline_stage_id"`
			Fields          []map[string]any `json:"fields"`
		} `json:"draft"`
	}]().Draft

	prompt := fmt.Sprint(fake.requests[0]["messages"])
	if !strings.Contains(prompt, "key branches: Branches on the company, choice") || !strings.Contains(prompt, "Business: Acme") || !strings.Contains(prompt, "student numbers") {
		t.Errorf("the prompt must carry the business, its fields and the request: %s", prompt)
	}
	if draft.Title != "Equip your school - on time" || draft.Intro != "Tell us about your school and we'll quote within a day." || draft.SubmitLabel != "Get a quote" {
		t.Errorf("wording = %q / %q / %q", draft.Title, draft.Intro, draft.SubmitLabel)
	}
	if !draft.CreatesDeal || draft.PipelineStageID != stage.ID.String() {
		t.Errorf("a deal question means the form opens a deal: %v %s", draft.CreatesDeal, draft.PipelineStageID)
	}
	var labels []string
	for _, field := range draft.Fields {
		labels = append(labels, field["label"].(string))
	}
	if got := strings.Join(labels, " | "); got != "Your name | School email | How many campuses? | Students enrolled | Which term? | Phone | Anything else we should know?" {
		t.Fatalf("questions = %s", got)
	}
	if draft.Fields[0]["required"] != true || draft.Fields[1]["required"] != true || draft.Fields[2]["custom_field_id"] != branches.ID.String() || draft.Fields[2]["placeholder"] != nil {
		t.Errorf("name and email are required, existing fields are reused, choices drop placeholders: %v", draft.Fields[:3])
	}
	term := draft.Fields[4]["new_field"].(map[string]any)
	if term["entity"] != "deal" || fmt.Sprint(term["options"]) != "[Term 1 Term 2 Term 3]" {
		t.Errorf("new deal field = %v", term)
	}

	page := tests.Path(workspace, "/settings/forms")
	form := map[string]any{"name": draft.Name, "title": draft.Title, "intro": draft.Intro, "submit_label": draft.SubmitLabel, "fields": draft.Fields,
		"creates_deal": draft.CreatesDeal, "pipeline_stage_id": draft.PipelineStageID, "assignment": "fixed", "owner_id": owner.ID, "active": true}
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), form).AssertRedirect(page)
	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), form).AssertRedirect(page)
	made := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.CustomField, error) {
		return model.Query[models.CustomField]().WhereEq("workspace_id", workspace.ID).OrderBy("label").Get(ctx)
	})
	var names []string
	for _, field := range made {
		names = append(names, string(field.Entity)+":"+field.Label+":"+string(field.Kind))
	}
	if got := strings.Join(names, ","); got != "company:Branches:choice,deal:Delivery term:choice,company:Students enrolled:number" {
		t.Errorf("fields after saving twice = %s", got)
	}
	saved := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Form, error) {
		return model.Query[models.Form]().WhereEq("workspace_id", workspace.ID).OrderBy("created_at").First(ctx)
	})
	client.NewBrowser().Get("/f/" + saved.Token).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("form.fields", 7).Equals("form.fields.4.input", "choice").Equals("form.fields.4.options.2.label", "Term 3").Equals("form.submit_label", "Get a quote")
	})

	client.ActingAs(&owner).From(page).PostJSON(tests.Path(workspace, "/forms"), map[string]any{
		"name": "Bad", "title": "Bad", "assignment": "fixed", "owner_id": owner.ID,
		"fields": []map[string]any{{"kind": "name", "label": "Name"}, {"kind": "email", "label": "Email"},
			{"kind": "custom", "label": "Budget", "new_field": map[string]any{"entity": "deal", "label": "Budget", "kind": "money", "options": []string{}}}},
	}).AssertInvalid("fields")
	if count := tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return model.Query[models.CustomField]().WhereEq("workspace_id", workspace.ID).Count(ctx)
	}); count != 3 {
		t.Errorf("a rejected form must not leave new fields behind, have %d", count)
	}

	fake.replies = []any{fake.text(planned)}
	client.ActingAs(&owner).PostJSON(plan, map[string]any{"description": "Shorter", "form_id": saved.ID}).AssertOK()
	if rework := fmt.Sprint(fake.requests[len(fake.requests)-1]["messages"]); !strings.Contains(rework, "The form as it stands") || !strings.Contains(rework, "Heading: Equip your school - on time") {
		t.Errorf("reworking must show the model the current form: %s", rework)
	}
}

func TestTheAssistantCanCreateAFormThatStartsSwitchedOff(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)

	fake.replies = []any{
		fake.reply("", fake.call("call_1", "create_form", map[string]any{"description": "A trade show stand form that asks the company and what they need"})),
		fake.reply("I drafted the form. Approve it and it will be saved, switched off."),
	}
	reply := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Make a form for our trade show stand"}).
		AssertOK().JSON[struct {
		Actions []askedAction `json:"actions"`
	}]()
	if len(reply.Actions) != 1 || reply.Actions[0].Status != "proposed" || !strings.Contains(reply.Actions[0].Summary, "trade show") {
		t.Fatalf("actions = %+v", reply.Actions)
	}

	fake.replies = []any{fake.text(map[string]any{
		"name": "Trade show stand", "title": "Met us at the show?", "intro": "Leave your details and we will follow up this week.", "submit_label": "Send",
		"thanks": "Thanks. We will be in touch this week.", "consent_text": "", "creates_deal": false,
		"questions": []map[string]any{
			{"kind": "name", "field_key": "", "label": "Your name", "placeholder": "", "required": true},
			{"kind": "email", "field_key": "", "label": "Email", "placeholder": "", "required": true},
			{"kind": "company", "field_key": "", "label": "Company", "placeholder": "", "required": true},
			{"kind": "message", "field_key": "", "label": "What are you looking for?", "placeholder": "", "required": false},
		},
	})}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/agent-actions/"+reply.Actions[0].ID), nil).AssertOK().AssertJSONPath("status", "applied")

	form := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Form, error) {
		return model.Query[models.Form]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if form.Active || form.Title != "Met us at the show?" || form.OwnerID == nil || *form.OwnerID != owner.ID {
		t.Errorf("form = %+v", form)
	}
	client.NewBrowser().Get("/f/" + form.Token).AssertNotFound()
}

func TestAnEventAgentRunsOnceAndCanSuggestWithoutWriting(t *testing.T) {
	client, fake := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	fake.replies = []any{fake.reply("Suggest calling the contact.")}
	page := tests.Path(workspace, "/settings/agents")
	client.ActingAs(&owner).From(page).PostJSON("/agents", map[string]any{
		"kind": "custom", "name": "New contacts", "instructions": "Recommend a first step for the new contact.",
		"owner_id": owner.ID, "cadence": "daily", "run_hour": 8, "enabled": true,
		"event_trigger": "contact.created", "change_mode": "suggest", "message_mode": "suggest",
	}).AssertRedirect(page)
	agent := agentNamed(t, client, workspace, models.AgentCustom)
	contact := tests.Contact(t, client, workspace, "Event contact", nil)
	runs := agentRuns(t, client, workspace, agent)
	if len(runs) != 1 || runs[0].Proposed != 0 || runs[0].Applied != 0 || runs[0].Status != models.RunDone {
		t.Fatalf("expected one suggest-only run: %+v", runs)
	}
	prompt := fmt.Sprint(fake.requests[0]["messages"])
	if !strings.Contains(prompt, contact.ID.String()) || strings.Contains(fmt.Sprint(fake.requests[0]["tools"]), "create_task") {
		t.Fatalf("wrong tool or event context: %s", prompt)
	}
}

func TestTheWhatsAppAssistantTranscribesTheReachAudioPayload(t *testing.T) {
	client, fake := withRouter(t, map[string]string{
		"REACH_ASSISTANT_SECRET": "whsec_assistant", "REACH_WHATSAPP_NUMBER": "+254700000100",
		"REACH_URL": "https://reach.example.test", "REACH_KEY": "reach-test-key",
	})
	queued := queuetest.New(client, queuetest.Only(agents.ChatJob{}))
	fake.http.Respond("reach.example.test/v1/whatsapp/media/123456*", httpclienttest.Text("voice").WithHeader("Content-Type", "audio/ogg"))
	fake.http.Respond("reach.example.test/v1/messages", httpclienttest.JSON(map[string]string{"id": "sent", "status": "queued"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	client.ActingAs(&owner).Get("/").AssertOK()
	if err := model.Update(client.Context(), &owner, db.Values{"whatsapp_phone": "+254711000700"}); err != nil {
		t.Fatal(err)
	}
	fake.replies = []any{fake.reply("What is in my pipeline?"), fake.reply("There are no open deals.")}
	assistantHook(t, client, map[string]any{"id": "audio_1", "type": "message.received", "data": map[string]any{
		"id": "msg_audio", "channel": "whatsapp", "kind": "audio", "from": "+254711000700",
		"sender_id": "whatsapp_sender", "text": "[audio]", "content": map[string]any{"audio": map[string]string{"id": "123456", "mime_type": "audio/ogg"}},
	}}).AssertNoContent()
	voice := queued.Pushed[agents.ChatJob]()
	if len(voice) != 1 {
		t.Fatalf("voice jobs = %d", len(voice))
	}
	if err := voice[0].Job.Handle(client.Context()); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 || !strings.Contains(fmt.Sprint(fake.requests[0]["messages"]), "format:ogg") ||
		!strings.Contains(fmt.Sprint(fake.requests[1]["messages"]), "Voice note: What is in my pipeline?") {
		t.Fatalf("voice note did not reach transcription and chat: %+v", fake.requests)
	}
}

type nativeProvider struct {
	mu       sync.Mutex
	requests []map[string]any
	headers  []http.Header
	paths    []string
	replies  []string
}

func newNativeProvider(t *testing.T, replies ...string) (*nativeProvider, string) {
	t.Helper()
	fake := &nativeProvider{replies: replies}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.requests = append(fake.requests, request)
		fake.headers = append(fake.headers, r.Header.Clone())
		fake.paths = append(fake.paths, r.URL.Path)
		reply := `{"error":{"type":"api_error","message":"no reply queued"}}`
		status := http.StatusInternalServerError
		if len(fake.replies) > 0 {
			reply, fake.replies, status = fake.replies[0], fake.replies[1:], http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(server.Close)
	return fake, server.URL
}

func TestAnthropicAnswersWithTheWorkspacesOwnKeyAndReplaysEachTurn(t *testing.T) {
	native, address := newNativeProvider(t,
		`{"id":"msg_1","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"thinking","thinking":"","signature":"sig-one"},{"type":"tool_use","id":"toolu_1","name":"list_deals","input":{"status":"open"}}],"stop_reason":"tool_use","usage":{"input_tokens":120,"output_tokens":30}}`,
		`{"id":"msg_2","type":"message","role":"assistant","model":"claude-haiku-5-5","content":[{"type":"text","text":"Your biggest open deal is Fleet tracking."}],"stop_reason":"end_turn","usage":{"input_tokens":180,"output_tokens":12}}`)
	client, router := withRouter(t, map[string]string{"ANTHROPIC_BASE_URL": address})
	router.unpriced = true
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/settings/workspace")
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"provider": "anthropic"}).AssertRedirect(page)
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Biggest deal?"}).AssertInvalid("ai")
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"anthropic_key": "sk-ant-workspace", "budget": "130"}).AssertRedirect(page)
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"model": "google/gemini-3.7-flash"}).AssertInvalid("model")
	client.ActingAs(&owner).Get(page).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("ai.provider", "anthropic").Equals("ai.configured", true).Equals("ai.providers.1.own_key", true).
			Where("ai.models.0.provider", func(vendor string) bool { return vendor == "anthropic" })
	})

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "What is our biggest open deal?"}).
		AssertOK().AssertJSONPath("answer", "Your biggest open deal is Fleet tracking.")

	if len(native.requests) != 2 || len(router.requests) != 0 || router.modelRequests != 0 {
		t.Fatalf("Anthropic got %d requests and OpenRouter got %d completions and %d model lookups", len(native.requests), len(router.requests), router.modelRequests)
	}
	if key := native.headers[0].Get("x-api-key"); key != "sk-ant-workspace" {
		t.Errorf("sent %q, want the workspace's own key", key)
	}
	if model := native.requests[0]["model"]; model != "claude-haiku-5-5" {
		t.Errorf("model = %v, want the native id", model)
	}
	if system := fmt.Sprint(native.requests[0]["system"]); !strings.Contains(system, "CRM for sales teams") {
		t.Errorf("system = %s", system)
	}
	followUp, _ := json.Marshal(native.requests[1]["messages"])
	for _, expected := range []string{`"signature":"sig-one"`, `"id":"toolu_1"`, `"tool_use_id":"toolu_1"`, "Fleet tracking"} {
		if !strings.Contains(string(followUp), expected) {
			t.Errorf("the follow-up must replay the turn and carry the tool result, missing %s: %s", expected, followUp)
		}
	}
}

func TestOpenAIAnswersWithTheServerKeyThroughToolCalls(t *testing.T) {
	native, address := newNativeProvider(t,
		`{"id":"resp_1","object":"response","status":"completed","model":"gpt-6.1-terra","output":[{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"encrypted-reasoning"},{"id":"fc_1","type":"function_call","status":"completed","call_id":"call_1","name":"list_deals","arguments":"{\"status\":\"open\"}"}],"usage":{"input_tokens":90,"output_tokens":15,"total_tokens":105}}`,
		`{"id":"resp_2","object":"response","status":"completed","model":"gpt-6.1-terra","output":[{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Fleet tracking is the biggest.","annotations":[]}]}],"usage":{"input_tokens":140,"output_tokens":8,"total_tokens":148}}`)
	client, router := withRouter(t, map[string]string{"OPENAI_API_KEY": "sk-server-openai", "OPENAI_BASE_URL": address + "/v1"})
	router.noNative = true
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	page := tests.Path(workspace, "/settings/workspace")
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"provider": "openai", "model": "openai/gpt-6.1-terra", "budget": "130"}).
		AssertRedirect(page)

	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Biggest deal?"}).
		AssertOK().AssertJSONPath("answer", "Fleet tracking is the biggest.")

	if len(native.requests) != 2 || len(router.requests) != 0 || router.modelRequests != 0 {
		t.Fatalf("OpenAI got %d requests and OpenRouter got %d completions and %d model lookups", len(native.requests), len(router.requests), router.modelRequests)
	}
	if auth := native.headers[0].Get("Authorization"); auth != "Bearer sk-server-openai" {
		t.Errorf("Authorization = %q", auth)
	}
	if model := native.requests[0]["model"]; model != "gpt-6.1-terra" {
		t.Errorf("model = %v", model)
	}
	if native.paths[0] != "/v1/responses" || native.requests[0]["store"] != false {
		t.Errorf("the request should use stateless Responses, got %q and store=%v", native.paths[0], native.requests[0]["store"])
	}
	followUp, _ := json.Marshal(native.requests[1]["input"])
	for _, expected := range []string{`"type":"function_call"`, `"type":"function_call_output"`, `"call_id":"call_1"`, "Fleet tracking"} {
		if !strings.Contains(string(followUp), expected) {
			t.Errorf("the follow-up is missing %q: %s", expected, followUp)
		}
	}
	recorded := tests.Scoped(t, client, workspace, func(ctx context.Context) (float64, error) {
		return ai.MonthSpend(ctx, workspace, nil)
	})
	if recorded < 0.000344 || recorded > 0.000346 {
		t.Errorf("direct OpenAI spend = %g, want 0.000345", recorded)
	}
}

func TestAWorkspaceCanBringItsOwnOpenRouterKey(t *testing.T) {
	client, fake := withRouter(t, map[string]string{"OPENROUTER_API_KEY": ""})
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	page := tests.Path(workspace, "/settings/workspace")
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Hello?"}).AssertInvalid("ai")
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"openrouter_key": "sk-or-workspace"}).AssertRedirect(page)
	fake.replies = []any{fake.reply("Hello from your own key.")}
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Hello?"}).
		AssertOK().AssertJSONPath("answer", "Hello from your own key.")
	if len(fake.keys) != 1 || fake.keys[0] != "Bearer sk-or-workspace" {
		t.Fatalf("OpenRouter was called with %v, want the workspace's own key", fake.keys)
	}
	client.ActingAs(&owner).From(page).PutJSON(tests.Path(workspace, "/ai"), map[string]any{"openrouter_key": nil}).AssertRedirect(page)
	client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": "Hello?"}).AssertInvalid("ai")
}

func TestURLImageKnowledgeSourceIsTranscribedAndCleanedUp(t *testing.T) {
	client, fake := withRouter(t)
	var embedded [][]string
	fakeEmbeddings(fake, &embedded)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	settings := tests.Path(workspace, "/settings/knowledge")

	fake.http.Respond("docs.example.test/brochure.png", httpclienttest.Text("\x89PNG\r\n\x1a\nfake-png-bytes").WithHeader("Content-Type", "image/png"))
	fake.replies = []any{fake.text("Brochure pricing: KES 4,500 per month.")}
	client.ActingAs(&owner).From(settings).PostJSON(tests.Path(workspace, "/knowledge"), map[string]any{
		"title": "URL brochure", "kind": "url", "url": "https://docs.example.test/brochure.png",
	}).AssertRedirect(settings)

	brochure := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.KnowledgeSource, error) {
		return model.Query[models.KnowledgeSource]().WhereEq("workspace_id", workspace.ID).WhereEq("title", "URL brochure").First(ctx)
	})
	if brochure.Status != "ready" || brochure.Chunks < 1 {
		t.Fatalf("URL image knowledge source should be transcribed and ready: %+v", brochure)
	}
	if len(embedded) != 1 || !strings.Contains(embedded[0][0], "Brochure pricing: KES 4,500 per month.") {
		t.Fatalf("expected transcribed text to be embedded, got %v", embedded)
	}
}
