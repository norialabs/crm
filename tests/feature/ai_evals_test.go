//go:build evals

package feature_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/jobs"
	"app/models"
	"app/tests"
)

func liveRouter(t *testing.T) *laraveltest.Client {
	t.Helper()
	key := os.Getenv("OPENROUTER_API_KEY")
	if key == "" {
		t.Skip("set OPENROUTER_API_KEY to run the evals against OpenRouter")
	}

	return tests.New(t, laraveltest.Env(map[string]string{"OPENROUTER_API_KEY": key, "OPENROUTER_BASE_URL": "https://openrouter.ai/api/v1"}))
}

func evalWorkspace(t *testing.T, client *laraveltest.Client) (models.User, models.Workspace) {
	t.Helper()
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Evals")
	enableAI(t, client, workspace)
	if picked := os.Getenv("EVAL_MODEL"); picked != "" {
		tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
			return 0, model.Update(ctx, &workspace, map[string]any{"ai_model": picked, "ai_quick_model": picked})
		})
	}

	return owner, workspace
}

func TestEvalAskPicksTheRightTool(t *testing.T) {
	client := liveRouter(t)
	owner, workspace := evalWorkspace(t, client)
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	tests.Organization(t, client, workspace, "Kilimo Traders")
	tests.Contact(t, client, workspace, "Wanjiku", new("wanjiku@kilimo.co.ke"))

	cases := []struct {
		ask  string
		want string
	}{
		{"Remind me to call Wanjiku on Friday at 10", "create_task"},
		{"Move Fleet tracking to the Negotiation stage", "move_deal"},
		{"Add Savannah Tools as a new organization", "create_organization"},
		{"Fleet tracking is now worth 1.2 million", "update_deal"},
		{"We lost Fleet tracking to a cheaper supplier", "close_deal"},
		{"Log a note on Kilimo Traders that they want quarterly billing", "log_activity"},
		{"Make a web form for our trade show stand that asks the company and what they need", "create_form"},
	}

	passed := 0
	for _, entry := range cases {
		client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/ask"), map[string]any{"question": entry.ask}).AssertOK()
		proposed := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentAction, error) {
			return model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).WhereEq("status", models.ActionProposed).Get(ctx)
		})
		tools := make([]string, 0, len(proposed))
		for _, action := range proposed {
			tools = append(tools, action.Tool)
		}
		if slices.Contains(tools, entry.want) {
			passed++
		} else {
			t.Errorf("%q proposed %v, want %s", entry.ask, tools, entry.want)
		}
		tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
			_, err := model.Query[models.AgentAction]().WhereEq("workspace_id", workspace.ID).Update(ctx, map[string]any{"status": models.ActionDismissed})
			return 0, err
		})
	}
	t.Logf("ask: %d of %d picked the right tool", passed, len(cases))
}

func TestEvalTriageReadsIntent(t *testing.T) {
	client := liveRouter(t)
	_, workspace := evalWorkspace(t, client)
	secret := reachSecret(t, client, workspace)

	cases := []struct {
		text string
		want []string
	}{
		{"Hi, can you send me a quote for 20 receipt printers?", []string{"buying"}},
		{"Is the warehouse open on Saturday?", []string{"question"}},
		{"The printer you delivered last week keeps jamming", []string{"support"}},
		{"Thanks but we have gone with another supplier", []string{"not_interested"}},
		{"Can we move our meeting to Thursday at 3?", []string{"scheduling"}},
		{"You have won a free phone, click this link", []string{"spam"}},
	}

	passed := 0
	for index, entry := range cases {
		payload, _ := json.Marshal(map[string]any{
			"id": fmt.Sprintf("evt_eval_%d", index), "type": "message.received", "created_at": client.Now(),
			"data": map[string]any{"id": fmt.Sprintf("eval-%d", index), "channel": "whatsapp", "direction": "inbound",
				"from": fmt.Sprintf("+2547110009%02d", index), "text": entry.text},
		})
		timestamp := fmt.Sprint(client.Now().Unix())
		client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
			PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()
		message := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
			return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).WhereEq("external_id", fmt.Sprintf("eval-%d", index)).First(ctx)
		})
		if message.AIIntent != nil && slices.Contains(entry.want, *message.AIIntent) {
			passed++
		} else {
			t.Errorf("%q read as %v, want one of %v", entry.text, message.AIIntent, entry.want)
		}
	}
	t.Logf("triage: %d of %d read right", passed, len(cases))
}

func TestEvalTheFollowUpWriterReadsReplies(t *testing.T) {
	client := liveRouter(t)
	owner, workspace := evalWorkspace(t, client)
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

	cases := []struct {
		text string
		want string
	}{
		{"I am out of the office until the 14th with limited access to email.", "out_of_office"},
		{"Please remove me from your list.", "unsubscribe"},
		{"Not this quarter, maybe in March.", "not_now"},
		{"I no longer handle purchasing, try Achieng in procurement.", "wrong_person"},
		{"Yes please, send the pricing and we can talk on Monday.", "interested"},
	}

	passed := 0
	for index, entry := range cases {
		phone := fmt.Sprintf("+2547110008%02d", index)
		contact := sequenceContact(t, client, workspace, fmt.Sprintf("Eval%d", index), phone)
		enrollIn(t, client, owner, workspace, sequence, contact)
		payload, _ := json.Marshal(map[string]any{
			"id": fmt.Sprintf("evt_reply_%d", index), "type": "message.received", "created_at": client.Now(),
			"data": map[string]any{"id": fmt.Sprintf("reply-%d", index), "channel": "whatsapp", "direction": "inbound", "from": phone, "text": entry.text},
		})
		timestamp := fmt.Sprint(client.Now().Unix())
		client.WithHeader("Reach-Signature", "t="+timestamp+",v1="+jobs.Sign(secret, timestamp, string(payload))).
			PostBody("/hooks/reach/"+workspace.ID.String(), "application/json", payload).AssertNoContent()

		runs := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.AgentRun, error) {
			return model.Query[models.AgentRun]().WhereEq("workspace_id", workspace.ID).OrderByDesc("started_at").OrderByDesc("id").Limit(1).Get(ctx)
		})
		if len(runs) == 1 && runs[0].Summary != nil && containsKind(*runs[0].Summary, entry.want) {
			passed++
		} else {
			t.Errorf("%q: last run %+v, want %s", entry.text, runs, entry.want)
		}
	}
	t.Logf("replies: %d of %d read right", passed, len(cases))
}

func containsKind(summary, kind string) bool {
	return strings.Contains(summary, "("+strings.ReplaceAll(kind, "_", " ")+")")
}

func TestEvalFormDraftsReadLikeTheBusiness(t *testing.T) {
	client := liveRouter(t)
	owner, workspace := evalWorkspace(t, client)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CustomField, error) {
		field := models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityOrganization, Key: "branches", Label: "Branches", Kind: models.FieldNumber}
		return field, model.Create(ctx, &field)
	})

	cases := []string{
		"For school bursars: how many students, which term they want delivery, and a rough budget",
		"A contact form for our website. We install solar for homes and small farms around Nakuru",
		"Trade show stand: capture who stopped by, their company and how many branches they run",
	}
	for _, description := range cases {
		response := client.ActingAs(&owner).PostJSON(tests.Path(workspace, "/forms/plan"), map[string]any{"description": description}).AssertOK()
		draft := response.JSON[struct {
			Draft struct {
				Title  string           `json:"title"`
				Intro  string           `json:"intro"`
				Fields []map[string]any `json:"fields"`
			} `json:"draft"`
		}]().Draft
		text, _ := json.Marshal(draft)
		lowered := strings.ToLower(string(text))
		switch {
		case len(draft.Fields) < 3 || len(draft.Fields) > 10:
			t.Errorf("%q drafted %d questions", description, len(draft.Fields))
		case strings.Contains(lowered, "help"):
			t.Errorf("%q leaned on help: %s", description, text)
		case strings.ContainsAny(string(text), "\u2014\u2013"):
			t.Errorf("%q used long dashes: %s", description, text)
		}
		if strings.Contains(description, "branches") && !strings.Contains(string(text), "custom_field_id") {
			t.Errorf("%q should reuse the Branches field: %s", description, text)
		}
		t.Logf("%s\n%s", description, fmt.Sprintf("%s: %s", draft.Title, draft.Intro))
	}
}
