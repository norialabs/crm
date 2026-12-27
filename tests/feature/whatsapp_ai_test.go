package feature_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"

	"app/actions"
	"app/agents"
	"app/ai"
	"app/models"
	"app/tests"
)

func signMeta(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWhatsAppWebhookRoutesEachNumberUsingItsOwnCredentials(t *testing.T) {
	client, _ := withRouter(t, map[string]string{"MESSAGING_PRIMARY": "", "MESSAGING_REACH_FALLBACK": "false"})
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Two WhatsApp numbers")
	const primary = "15551234567"
	const secondary = "15551234568"
	for _, sender := range []string{primary, secondary} {
		client.ActingAs(&owner).WithHeader("Referer", "/settings/workspace").PostJSON("/messaging/connections", map[string]any{
			"channel": "whatsapp", "provider": "whatsapp_cloud", "name": sender, "sender": sender,
			"token": "wa_token", "app_secret": "secret_" + sender, "verify_token": "verify_" + sender,
			"enabled": true, "is_default": sender == primary,
		}).AssertOK()
	}
	path := "/hooks/whatsapp/" + workspace.ID.String()
	for _, sender := range []string{primary, secondary} {
		client.NewBrowser().Get(path + "?hub.mode=subscribe&hub.challenge=123&hub.verify_token=verify_" + sender).AssertOK()
	}

	payload := []byte(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"` + secondary + `"},"messages":[{"id":"wamid.second","from":"254712345678","type":"text","text":{"body":"Hello from line two"}}]}}]}]}`)
	client.NewBrowser().WithHeader("X-Hub-Signature-256", signMeta("secret_"+primary, payload)).
		PostBody(path, "application/json", payload).AssertOK()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		count, err := model.Query[models.WhatsAppThread]().WhereEq("workspace_id", workspace.ID).Count(ctx)
		if err == nil && count != 0 {
			t.Errorf("wrong sender signature created %d threads", count)
		}
		return count, err
	})
	client.NewBrowser().WithHeader("X-Hub-Signature-256", signMeta("secret_"+secondary, payload)).
		PostBody(path, "application/json", payload).AssertOK()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WhatsAppThread, error) {
		thread, err := model.Query[models.WhatsAppThread]().WhereEq("workspace_id", workspace.ID).First(ctx)
		if err != nil {
			return thread, err
		}
		connection, err := model.Query[models.ChannelConnection]().WhereEq("workspace_id", workspace.ID).WhereEq("sender", secondary).First(ctx)
		if err == nil && (thread.ChannelConnectionID == nil || *thread.ChannelConnectionID != connection.ID) {
			t.Errorf("thread connection = %v, want %s", thread.ChannelConnectionID, connection.ID)
		}
		return thread, err
	})
}

func TestWhatsAppThreadsRespectDealVisibility(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Private sales")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	deal := tests.Deal(t, client, workspace, owner, "Owner's deal", 1000, nil)
	setVisibility(t, client, workspace, models.VisibleToOwner)
	thread := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WhatsAppThread, error) {
		name := "Private customer"
		thread := models.WhatsAppThread{WorkspaceID: workspace.ID, DealID: &deal.ID, ContactPhone: "+254712345678", ContactName: &name}
		return thread, model.Create(ctx, &thread)
	})
	path := "/inbox/threads/" + thread.ID.String()
	client.ActingAs(&owner).GetJSON(path).AssertOK()
	client.ActingAs(&member).Get("/inbox").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("threads", 0)
	})
	client.ActingAs(&member).GetJSON(path).AssertNotFound()
	client.ActingAs(&member).PostJSON(path+"/ai/pause", map[string]any{"minutes": 15}).AssertNotFound()
}

func TestWhatsAppAIResponderQualifiesLeadsAndHandlesHandoffs(t *testing.T) {
	client, router := withRouter(t, map[string]string{
		"MESSAGING_PRIMARY": "", "MESSAGING_REACH_FALLBACK": "false",
	})
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Kawi Solar")
	otherOwner, otherWorkspace := tests.OwnerWithWorkspace(t, client, "Other Co")
	enableAI(t, client, workspace)

	queued := queuetest.New(client, queuetest.Only(agents.WhatsAppReplyJob{}, ai.TriageJob{}, agents.CaptureJob{}, agents.ReplyJob{}))
	const phoneID = "15551234567"
	const appSecret = "meta_app_secret"

	var waSeq atomic.Int64
	router.http.Respond("graph.facebook.com/v25.0/"+phoneID+"/messages", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
		n := waSeq.Add(1)
		return httpclienttest.JSON(map[string]any{
			"messages": []map[string]string{{"id": fmt.Sprintf("wamid.out.%d", n)}},
		})
	}))

	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).PostJSON("/messaging/connections", map[string]any{
		"channel":      "whatsapp",
		"provider":     "whatsapp_cloud",
		"name":         "Sales Line",
		"sender":       phoneID,
		"token":        "wa_token",
		"app_secret":   appSecret,
		"verify_token": "verify_tok",
		"enabled":      true,
		"is_default":   true,
	}).AssertOK()

	var conn models.ChannelConnection
	var entryStage, qualifiedStage models.PipelineStage
	var customField models.CustomField
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		var err error
		conn, err = model.Query[models.ChannelConnection]().
			WhereEq("workspace_id", workspace.ID).WhereEq("channel", models.ChannelWhatsApp).First(ctx)
		if err != nil {
			return 0, err
		}
		stages, err := model.Query[models.PipelineStage]().
			WhereEq("workspace_id", workspace.ID).Scope(models.ActiveStages).OrderBy("position").Get(ctx)
		if err != nil {
			return 0, err
		}
		entryStage, qualifiedStage = stages[0], stages[len(stages)-1]

		product := models.Product{
			WorkspaceID: workspace.ID, Name: "Solar Kit 5kW", Code: "SOLAR-5KW",
			Description: new("Complete 5kW home backup kit"), PriceMinor: 15000000, Currency: "KES", BillingPeriod: models.BillingOneOff,
		}
		if err := model.Create(ctx, &product); err != nil {
			return 0, err
		}

		customField = models.CustomField{
			WorkspaceID: workspace.ID, Entity: models.EntityDeal, Key: "roof_type", Label: "Roof type", Kind: models.FieldText, Position: 1,
		}
		if err := model.Create(ctx, &customField); err != nil {
			return 0, err
		}

		source := models.KnowledgeSource{
			WorkspaceID: workspace.ID, Title: "Warranty Policy", Kind: "text", Status: "pending", CreatorID: owner.ID,
		}
		if err := model.Create(ctx, &source); err != nil {
			return 0, err
		}
		return 1, ai.Ingest(ctx, source, "All Kawi Solar kits include a 5-year warranty and free Nairobi installation.")
	})

	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/agents")).PostJSON("/agents", map[string]any{
		"kind":         "whatsapp",
		"name":         "Sales Bot",
		"instructions": "Help customers pick solar kits and qualify leads.",
		"cadence":      "daily",
		"run_hour":     8,
		"enabled":      true,
		"config": map[string]any{
			"channel_connection_id":  conn.ID.String(),
			"business_name":          "Kawi Solar",
			"auto_create_deal":       true,
			"pipeline_id":            entryStage.PipelineID.String(),
			"entry_stage_id":         entryStage.ID.String(),
			"qualified_stage_id":     qualifiedStage.ID.String(),
			"qualification_fields":   []string{"roof_type"},
			"qualification_rules":    "Qualify when customer states roof type and kit interest.",
			"handoff_keywords":       []string{"human", "agent"},
			"debounce_seconds":       0,
			"human_takeover_minutes": 45,
			"use_knowledge":          true,
			"use_products":           true,
		},
	}).AssertOK()

	client.ActingAs(&owner).PostJSON("/agents", map[string]any{
		"kind":         "whatsapp",
		"name":         "Duplicate Bot",
		"instructions": "Should fail.",
		"cadence":      "daily",
		"run_hour":     8,
		"enabled":      true,
		"config": map[string]any{
			"channel_connection_id": conn.ID.String(),
		},
	}).AssertStatus(422)

	var responder models.Agent
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		var err error
		responder, err = model.Query[models.Agent]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", models.AgentWhatsApp).First(ctx)
		return 1, err
	})

	postInbound := func(msgID, from, text string) {
		t.Helper()
		payload := map[string]any{
			"object": "whatsapp_business_account",
			"entry": []any{map[string]any{
				"id": "waba_1",
				"changes": []any{map[string]any{
					"field": "messages",
					"value": map[string]any{
						"metadata": map[string]any{"phone_number_id": phoneID},
						"contacts": []any{map[string]any{"wa_id": strings.TrimPrefix(from, "+"), "profile": map[string]any{"name": "Juma"}}},
						"messages": []any{map[string]any{
							"id": msgID, "from": strings.TrimPrefix(from, "+"), "timestamp": "1766400000", "type": "text",
							"text": map[string]any{"body": text},
						}},
					},
				}},
			}},
		}
		raw, _ := json.Marshal(payload)
		client.NewBrowser().
			WithHeader("X-Hub-Signature-256", signMeta(appSecret, raw)).
			PostBody("/hooks/whatsapp/"+workspace.ID.String(), "application/json", raw).
			AssertOK()
	}

	client.TravelTo(time.Unix(1766400010, 0).UTC())
	postInbound("wamid.in.1", "+254712345678", "Hi, do you have a 5kW solar kit and warranty? I have a tiled roof.")

	pushed := queued.Pushed[agents.WhatsAppReplyJob]()
	if len(pushed) != 1 {
		t.Fatalf("expected 1 queued WhatsAppReplyJob, got %d", len(pushed))
	}

	router.replies = []any{
		router.reply("",
			router.call("c1", "search_knowledge", map[string]any{"query": "warranty"}),
			router.call("c2", "search_products", map[string]any{"query": "Solar"}),
			router.call("c3", "update_lead", map[string]any{
				"contact_name":         "Juma Otieno",
				"company_name":         "Otieno Homes",
				"qualification_status": "qualified",
				"score":                92,
				"summary":              "Wants 5kW kit for tiled roof",
				"custom_fields":        map[string]string{"roof_type": "Tiled"},
			}),
		),
		router.reply("Our Solar Kit 5kW is KES 150,000 with a 5-year warranty and free Nairobi installation!"),
	}
	client.Attempt(pushed[0].Job).AssertSucceeded()

	var thread models.WhatsAppThread
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		var err error
		thread, err = model.Query[models.WhatsAppThread]().WhereEq("workspace_id", workspace.ID).First(ctx)
		if err != nil {
			return 0, err
		}
		if thread.QualificationStatus != models.QualQualified || thread.QualificationScore == nil || *thread.QualificationScore != 92 {
			t.Fatalf("unexpected thread qualification: status=%s score=%v", thread.QualificationStatus, thread.QualificationScore)
		}
		if thread.DealID == nil {
			t.Fatal("expected auto-created deal on thread")
		}
		deal, err := model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("id", *thread.DealID).First(ctx)
		if err != nil {
			return 0, err
		}
		if deal.PipelineStageID != qualifiedStage.ID {
			t.Fatalf("expected deal moved to qualified stage %s, got %s", qualifiedStage.ID, deal.PipelineStageID)
		}
		if deal.CompanyID == nil {
			t.Fatal("expected company_name in update_lead to create and link a company on the deal")
		}
		company, err := model.Query[models.Company]().WhereEq("workspace_id", workspace.ID).WhereEq("id", *deal.CompanyID).First(ctx)
		if err != nil || company.Name != "Otieno Homes" {
			t.Fatalf("expected company Otieno Homes, got %+v (err=%v)", company, err)
		}
		notices, err := model.Query[models.Notification]().WhereEq("workspace_id", workspace.ID).WhereEq("kind", "whatsapp_lead_qualified").Count(ctx)
		if err != nil || notices == 0 {
			t.Fatalf("expected whatsapp_lead_qualified notification, got %d (err=%v)", notices, err)
		}
		return 1, nil
	})

	// Thread endpoints + cross-workspace isolation
	client.ActingAs(&owner).Get("/inbox/threads/" + thread.ID.String()).AssertOK()
	client.ActingAs(&otherOwner).Get("/inbox/threads/" + thread.ID.String()).AssertNotFound()
	_ = otherWorkspace

	// Human reply without keep_ai pauses AI
	client.ActingAs(&owner).PostJSON("/inbox/threads/"+thread.ID.String()+"/reply", map[string]any{
		"body": "Thanks Juma, calling you shortly.",
	}).AssertOK()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		updated, err := model.Find[models.WhatsAppThread](ctx, thread.ID)
		if err != nil || updated.AIState != models.AIStatePaused {
			t.Fatalf("expected thread paused after human reply, got %s (err=%v)", updated.AIState, err)
		}
		return 1, nil
	})

	// Resume, reply with keep_ai=true stays active, pause, status toggle
	client.ActingAs(&owner).PostJSON("/inbox/threads/"+thread.ID.String()+"/ai/resume", map[string]any{}).AssertOK()
	client.ActingAs(&owner).PostJSON("/inbox/threads/"+thread.ID.String()+"/reply", map[string]any{
		"body":    "Quick update",
		"keep_ai": true,
	}).AssertOK()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		updated, err := model.Find[models.WhatsAppThread](ctx, thread.ID)
		if err != nil || updated.AIState != models.AIStateActive {
			t.Fatalf("expected thread active after keep_ai reply, got %s (err=%v)", updated.AIState, err)
		}
		return 1, nil
	})
	client.ActingAs(&owner).PostJSON("/inbox/threads/"+thread.ID.String()+"/ai/pause", map[string]any{"minutes": 60, "note": "Manual hold"}).AssertOK()
	client.ActingAs(&owner).PutJSON("/inbox/threads/"+thread.ID.String()+"/status", map[string]any{"status": "closed"}).AssertOK()
	client.ActingAs(&owner).PostJSON("/inbox/threads/"+thread.ID.String()+"/ai/resume", map[string]any{}).AssertOK()

	// Handoff keyword triggers immediate handoff without calling AI
	queuedBefore := len(queued.Pushed[agents.WhatsAppReplyJob]())
	postInbound("wamid.in.2", "+254712345678", "human")
	if len(queued.Pushed[agents.WhatsAppReplyJob]()) != queuedBefore {
		t.Fatal("handoff keyword should not queue an LLM reply")
	}
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		updated, err := model.Find[models.WhatsAppThread](ctx, thread.ID)
		if err != nil || updated.AIState != models.AIStateHandoff {
			t.Fatalf("expected handoff state after keyword, got %s (err=%v)", updated.AIState, err)
		}
		return 1, nil
	})

	// Test chat simulator runs without creating deals or sending WhatsApp messages
	router.replies = []any{
		router.reply("",
			router.call("s1", "send_interactive", map[string]any{
				"body": "Which kit size fits your home?",
				"buttons": []map[string]string{
					{"id": "k3", "title": "3kW Kit"},
					{"id": "k5", "title": "5kW Kit"},
				},
			}),
			router.call("s2", "update_lead", map[string]any{
				"qualification_status": "qualifying",
				"score":                55,
			}),
		),
		router.reply(""),
	}
	sim := client.ActingAs(&owner).PostJSON("/agents/"+responder.ID.String()+"/simulate", map[string]any{
		"message": "What kits do you offer?",
		"history": []map[string]string{},
	}).AssertOK().JSON[agents.WhatsAppTurnResult]()
	if sim.Interactive == nil || len(sim.Interactive.Buttons) != 2 {
		t.Fatalf("expected interactive buttons from simulate, got %+v", sim.Interactive)
	}
	if sim.Lead == nil || sim.Lead.QualificationStatus != "qualifying" {
		t.Fatalf("expected simulated lead snapshot, got %+v", sim.Lead)
	}

	// Multi-number isolation: same customer phone on a second WhatsApp number keeps separate history
	var conn2 models.ChannelConnection
	var thread2 models.WhatsAppThread
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		var err error
		conn2 = models.ChannelConnection{
			WorkspaceID: workspace.ID,
			Channel:     models.ChannelWhatsApp,
			Provider:    "whatsapp_cloud",
			Name:        "Support Line",
			Sender:      "15559876543",
			Enabled:     true,
			Status:      "active",
		}
		if err = model.Create(ctx, &conn2); err != nil {
			return 0, err
		}
		_, err = actions.RecordInbound(ctx, workspace.ID, actions.Inbound{
			Channel:             models.ChannelWhatsApp,
			ChannelConnectionID: &conn2.ID,
			Provider:            "whatsapp_cloud",
			From:                "+254712345678",
			FromName:            "Juma",
			Text:                "Support question on second line",
			ExternalID:          "wamid.line2.1",
			SentAt:              client.Now(),
		})
		if err != nil {
			return 0, err
		}
		thread2, err = actions.FindWhatsAppThread(ctx, workspace.ID, &conn2.ID, "+254712345678")
		return 1, err
	})
	shown2 := client.ActingAs(&owner).Get("/inbox/threads/" + thread2.ID.String()).AssertOK().JSON[struct {
		Messages []models.Message `json:"messages"`
	}]()
	if len(shown2.Messages) != 1 || shown2.Messages[0].BodyText == nil || *shown2.Messages[0].BodyText != "Support question on second line" {
		t.Fatalf("expected isolated second-number thread history, got %+v", shown2.Messages)
	}

	// Merging a contact repoints its WhatsApp threads to the survivor.
	survivor := tests.Contact(t, client, workspace, "Juma Survivor", nil)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		if thread.ContactID == nil {
			t.Fatal("expected thread to link to a contact")
		}
		if err := actions.Merge(ctx, workspace.ID, models.EntityContact, survivor.ID, *thread.ContactID); err != nil {
			return 0, err
		}
		repointed, err := model.Find[models.WhatsAppThread](ctx, thread.ID)
		if err != nil {
			return 0, err
		}
		if repointed.ContactID == nil || *repointed.ContactID != survivor.ID {
			t.Fatalf("expected thread contact_id repointed to %s, got %v", survivor.ID, repointed.ContactID)
		}
		return 1, nil
	})

	// Erasing a contact deletes its WhatsApp threads.
	if err := actions.EraseContact(client.Context(), workspace.ID, survivor.ID, owner.ID, nil); err != nil {
		t.Fatal(err)
	}
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		remaining, err := model.Query[models.WhatsAppThread]().WhereEq("workspace_id", workspace.ID).WhereEq("contact_id", survivor.ID).Count(ctx)
		if err != nil || remaining != 0 {
			t.Fatalf("expected erased contact's WhatsApp threads deleted, got %d (err=%v)", remaining, err)
		}
		return 1, nil
	})

	// Disabling WhatsApp feature returns 404 on thread endpoints
	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).PutJSON("/features", map[string]any{"features": map[string]bool{"whatsapp": false}}).AssertOK()
	client.ActingAs(&owner).Get("/inbox/threads/" + thread.ID.String()).AssertNotFound()
}
