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
	"uuid"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"
	"go.laravel.com/workflowtest"

	"app/actions"
	"app/agents"
	"app/ai"
	"app/handlers/messages"
	"app/models"
	"app/tests"
)

func signMeta(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWhatsAppCampaignSnapshotsConsentAndPacesDelivery(t *testing.T) {
	client, router := withRouter(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "WhatsApp campaigns")
	client.TravelTo(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	const phoneID = "15551230123"
	const businessID = "9876543210"
	router.http.Respond("graph.facebook.com/v25.0/"+phoneID+"?fields=*", httpclienttest.JSON(map[string]string{
		"display_phone_number": "+1 555 123 0123", "verified_name": "Campaign sender",
	}))
	router.http.Respond("graph.facebook.com/v25.0/"+businessID+"/message_templates?*", httpclienttest.JSON(map[string]any{
		"data": []map[string]any{{
			"name": "invitation", "language": "en_US", "status": "APPROVED",
			"components": []map[string]string{{"type": "BODY", "text": "We have appointments available."}},
		}, {
			"name": "personal_invitation", "language": "en_US", "status": "APPROVED",
			"components": []map[string]string{{"type": "BODY", "text": "Hello {{1}}, we have appointments available."}},
		}},
	}))
	var sends atomic.Int64
	router.http.Respond("graph.facebook.com/v25.0/"+phoneID+"/messages", httpclienttest.AnswerFunc(func(req *httpclienttest.Request) httpclienttest.Answer {
		if sends.Add(1) > 1 {
			return httpclienttest.Status(503)
		}
		return httpclienttest.JSON(map[string]any{"messages": []map[string]string{{"id": "wamid.campaign.1"}}})
	}))
	client.ActingAs(&owner).PostJSON("/messaging/connections", map[string]any{
		"channel": "whatsapp", "provider": "whatsapp_cloud", "name": "Campaign sender", "sender": phoneID,
		"business_account_id": businessID, "token": "meta-token", "app_secret": "meta-secret", "verify_token": "verify-token", "enabled": true,
	}).AssertOK()
	first := tests.Contact(t, client, workspace, "First recipient", nil)
	revoked := tests.Contact(t, client, workspace, "Revoked recipient", nil)
	never := tests.Contact(t, client, workspace, "No consent recipient", nil)
	excluded := tests.Contact(t, client, workspace, "Another person", nil)
	view := models.SavedView{WorkspaceID: workspace.ID, OwnerID: owner.ID, Entity: models.EntityContact, Name: "Recipients", Query: "q=recipient"}
	connection := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.ChannelConnection, error) {
		connection, err := model.Query[models.ChannelConnection]().WhereEq("workspace_id", workspace.ID).WhereEq("sender", phoneID).First(ctx)
		if err != nil {
			return connection, err
		}
		for index, contact := range []*models.Contact{&first, &revoked, &never, &excluded} {
			if err := model.Update(ctx, contact, db.Values{"phone": fmt.Sprintf("+25470012345%d", index)}); err != nil {
				return connection, err
			}
			if index != 2 {
				err := actions.RecordConsent(ctx, models.Consent{
					WorkspaceID: workspace.ID, ContactID: contact.ID, Channel: "whatsapp", Status: "granted", Basis: "consent", Source: "Test signup",
				})
				if err != nil {
					return connection, err
				}
			}
		}
		return connection, model.Create(ctx, &view)
	})
	lifecycle, err := json.Marshal(map[string]any{
		"object": "whatsapp_business_account",
		"entry": []any{map[string]any{"id": businessID, "time": client.Now().Unix(), "changes": []any{map[string]any{
			"field": "message_template_status_update", "value": map[string]any{
				"event": "APPROVED", "message_template_id": 123498, "message_template_name": "personal_invitation",
				"message_template_language": "en_US",
			},
		}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		client.NewBrowser().WithHeader("X-Hub-Signature-256", signMeta("meta-secret", lifecycle)).
			PostBody("/hooks/whatsapp/"+workspace.ID.String(), "application/json", lifecycle).AssertOK()
	}
	sender := client.ActingAs(&owner).GetJSON("/messaging/connections/" + connection.ID.String() + "/health").AssertOK().
		JSON[struct {
		Events []struct {
			Value string `json:"value"`
		} `json:"template_events"`
	}]()
	if len(sender.Events) != 1 || sender.Events[0].Value != "APPROVED" {
		t.Fatalf("expected one deduplicated Meta lifecycle event, got %+v", sender.Events)
	}
	path := "/messaging/whatsapp/campaigns"
	draft := client.ActingAs(&owner).PostJSON(path, map[string]any{
		"name": "Appointment invitation", "connection_id": connection.ID, "template": "personal_invitation", "language": "en_US",
		"view_id": view.ID, "parameters": []string{"{{full_name}}"},
	}).AssertOK().JSON[struct {
		Campaign  models.WhatsAppCampaign `json:"campaign"`
		Reachable int                     `json:"reachable"`
		Skipped   map[string]int          `json:"skipped"`
	}]()
	if draft.Reachable != 2 || draft.Skipped["no_current_consent"] != 1 {
		t.Fatalf("expected a consented audience snapshot, got %+v", draft)
	}
	client.ActingAs(&owner).GetJSON(path).AssertOK()
	launch := path + "/" + draft.Campaign.ID.String()
	client.ActingAs(&owner).PutJSON(launch, map[string]any{"action": "launch", "confirm": true}).AssertStatus(422)
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		if err := model.Update(ctx, &first, db.Values{"first_name": "Changed after preview"}); err != nil {
			return 0, err
		}
		return 1, nil
	})
	addTraffic := func(sender, direction string) {
		t.Helper()
		tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
			proof := models.Message{
				WorkspaceID: workspace.ID, Channel: models.ChannelWhatsApp, ChannelConnectionID: &connection.ID,
				Direction: direction, Provider: "whatsapp_cloud", Status: models.MessageDelivered, SentAt: client.Now(),
				Metadata: db.NewJSON(models.JSONObject{"whatsapp_phone_number_id": sender}),
			}
			return 1, model.Create(ctx, &proof)
		})
	}
	addTraffic("15551230999", "inbound")
	addTraffic("15551230999", "outbound")
	client.ActingAs(&owner).PutJSON(launch, map[string]any{"action": "launch", "confirm": true}).AssertStatus(422)
	health := client.ActingAs(&owner).GetJSON("/messaging/connections/" + connection.ID.String() + "/health").AssertOK().JSON[struct {
		Activity struct {
			Inbound   *time.Time `json:"last_inbound_at"`
			Delivered *time.Time `json:"last_delivered_message_at"`
		} `json:"activity"`
	}]()
	if health.Activity.Inbound != nil || health.Activity.Delivered != nil {
		t.Fatal("sender health included traffic from the previous phone number")
	}
	addTraffic(phoneID, "outbound")
	client.ActingAs(&owner).PutJSON(launch, map[string]any{"action": "launch", "confirm": true}).AssertStatus(422)
	addTraffic(phoneID, "inbound")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return 1, actions.RecordConsent(ctx, models.Consent{
			WorkspaceID: workspace.ID, ContactID: revoked.ID, Channel: "whatsapp", Status: "withdrawn", Basis: "consent", Source: "Test STOP",
		})
	})
	client.ActingAs(&owner).PutJSON(launch, map[string]any{"action": "launch", "confirm": true}).AssertOK()
	client.ActingAs(&owner).PutJSON(launch, map[string]any{"action": "launch", "confirm": true}).AssertStatus(409)
	running := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WhatsAppCampaign, error) {
		return model.Find[models.WhatsAppCampaign](ctx, draft.Campaign.ID)
	})
	if running.Status != "running" || running.Revision != 1 {
		t.Fatalf("expected a running first revision, got %+v", running)
	}
	run := workflowtest.Start(client, messages.WhatsAppCampaignRun{
		CampaignID: draft.Campaign.ID, WorkspaceID: workspace.ID, ActorID: owner.ID, Revision: 1,
	})
	afterStart := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WhatsAppCampaign, error) {
		return model.Find[models.WhatsAppCampaign](ctx, draft.Campaign.ID)
	})
	if afterStart.Status != "running" {
		t.Fatalf("campaign should wait during quiet hours, got %+v", afterStart)
	}
	run.AssertSleeping()
	if sends.Load() != 0 {
		t.Fatal("campaign sent outside business hours")
	}
	client.Travel(9 * time.Hour)
	run.Advance().AssertCompleted()
	if sends.Load() != 1 {
		t.Fatalf("expected only the still-consented contact to receive one send, got %d", sends.Load())
	}
	reply, err := json.Marshal(map[string]any{
		"object": "whatsapp_business_account",
		"entry": []any{map[string]any{"id": businessID, "changes": []any{map[string]any{
			"field": "messages",
			"value": map[string]any{
				"metadata": map[string]any{"phone_number_id": phoneID},
				"messages": []any{map[string]any{
					"id": "wamid.campaign.reply", "from": "254700123450", "timestamp": fmt.Sprint(client.Now().Unix()),
					"type": "text", "text": map[string]string{"body": "Can I book?"}, "context": map[string]string{"id": "wamid.campaign.1"},
				}},
			},
		}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	client.NewBrowser().WithHeader("X-Hub-Signature-256", signMeta("meta-secret", reply)).
		PostBody("/hooks/whatsapp/"+workspace.ID.String(), "application/json", reply).AssertOK()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		result, err := model.Query[models.WhatsAppCampaignRecipient]().WhereEq("workspace_id", workspace.ID).
			WhereEq("campaign_id", draft.Campaign.ID).WhereEq("contact_id", revoked.ID).First(ctx)
		if err != nil || result.Status != "skipped" {
			t.Fatalf("expected withdrawn consent to be skipped, got %+v, %v", result, err)
		}
		result, err = model.Query[models.WhatsAppCampaignRecipient]().WhereEq("workspace_id", workspace.ID).
			WhereEq("campaign_id", draft.Campaign.ID).WhereEq("contact_id", first.ID).First(ctx)
		if err != nil || result.RepliedAt == nil {
			t.Fatalf("expected the inbound reply to be linked to the campaign recipient, got %+v, %v", result, err)
		}
		outbound, err := model.Find[models.Message](ctx, *result.MessageID)
		if err != nil || outbound.BodyText == nil || *outbound.BodyText != "Hello First recipient, we have appointments available." {
			t.Fatalf("expected frozen personalization, got %+v, %v", outbound.BodyText, err)
		}
		inbound, err := model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).WhereEq("external_id", "wamid.campaign.reply").First(ctx)
		if err != nil || inbound.Metadata.V["whatsapp_phone_number_id"] != phoneID || outbound.Metadata.V["whatsapp_phone_number_id"] != phoneID {
			t.Fatalf("expected both messages to identify the current sender: %v", err)
		}
		return 1, nil
	})
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		return 1, model.Update(ctx, &view, db.Values{"query": "q=Changed"})
	})
	uncertain := client.ActingAs(&owner).PostJSON(path, map[string]any{
		"name": "Second invitation", "connection_id": connection.ID, "template": "invitation", "language": "en_US",
		"view_id": view.ID,
	}).AssertOK().JSON[struct {
		Campaign models.WhatsAppCampaign `json:"campaign"`
	}]()
	second := path + "/" + uncertain.Campaign.ID.String()
	client.ActingAs(&owner).PutJSON(second, map[string]any{"action": "launch", "confirm": true}).AssertOK()
	workflowtest.Start(client, messages.WhatsAppCampaignRun{
		CampaignID: uncertain.Campaign.ID, WorkspaceID: workspace.ID, ActorID: owner.ID, Revision: 1,
	}).AssertCompleted()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		result, err := model.Query[models.WhatsAppCampaignRecipient]().WhereEq("workspace_id", workspace.ID).
			WhereEq("campaign_id", uncertain.Campaign.ID).First(ctx)
		if err != nil || result.Status != "unknown" {
			t.Fatalf("an ambiguous provider result must stay unknown, got %+v, %v", result, err)
		}
		return 1, nil
	})
	client.ActingAs(&owner).PutJSON(second, map[string]any{"action": "retry", "confirm": true}).AssertStatus(422)
	if sends.Load() != 2 {
		t.Fatalf("an ambiguous provider result was replayed, got %d requests", sends.Load())
	}
}

func TestWhatsAppCampaignPagesKeepOlderCampaignsAccessible(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Campaign history")
	oldest := tests.Scoped(t, client, workspace, func(ctx context.Context) (uuid.UUID, error) {
		var first uuid.UUID
		for i := range 26 {
			campaign := models.WhatsAppCampaign{
				WorkspaceID: workspace.ID, Name: fmt.Sprintf("Campaign %d", i), Status: "paused",
				CreatedAt: client.Now().Add(time.Duration(i-26) * time.Minute),
			}
			if err := model.Create(ctx, &campaign); err != nil {
				return first, err
			}
			if i == 0 {
				first = campaign.ID
			}
		}
		return first, nil
	})
	type listing struct {
		Campaigns []models.WhatsAppCampaign `json:"campaigns"`
		Page      int                       `json:"page"`
		More      bool                      `json:"more"`
	}
	const path = "/messaging/whatsapp/campaigns"
	first := client.ActingAs(&owner).GetJSON(path).AssertOK().JSON[listing]()
	if first.Page != 1 || !first.More || len(first.Campaigns) != 25 {
		t.Fatalf("unexpected first page: %+v", first)
	}
	second := client.ActingAs(&owner).GetJSON(path + "?page=2").AssertOK().JSON[listing]()
	if second.Page != 2 || second.More || len(second.Campaigns) != 1 || second.Campaigns[0].ID != oldest {
		t.Fatalf("unexpected second page: %+v", second)
	}
	client.ActingAs(&owner).PutJSON(path+"/"+oldest.String(), map[string]any{"action": "cancel", "confirm": true}).AssertOK()
	updated := client.ActingAs(&owner).GetJSON(path + "?page=2").AssertOK().JSON[listing]()
	if len(updated.Campaigns) != 1 || updated.Campaigns[0].Status != "canceled" {
		t.Fatal("older campaign was not canceled")
	}
}

func TestWhatsAppThreadReadStateIsPersonalAndHistoryPaginates(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Shared inbox")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	const phone = "+254711567890"
	thread := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.WhatsAppThread, error) {
		at := client.Now()
		thread := models.WhatsAppThread{
			WorkspaceID: workspace.ID, ContactPhone: phone, Status: models.ThreadOpen, AIState: models.AIStateActive,
			QualificationStatus: models.QualNew, LastInboundAt: &at, LastMessageAt: &at, UnreadCount: 55,
		}
		if err := model.Create(ctx, &thread); err != nil {
			return thread, err
		}
		threadKey := "wa:" + phone
		rows := make([]models.Message, 55)
		for i := range rows {
			body := fmt.Sprintf("Message %d", i+1)
			rows[i] = models.Message{WorkspaceID: workspace.ID, Channel: models.ChannelWhatsApp, ThreadKey: &threadKey,
				Direction: "inbound", Provider: "whatsapp_cloud", BodyText: &body, Status: models.MessageDelivered, SentAt: at}
		}
		return thread, model.CreateMany(ctx, rows)
	})
	path := "/inbox/threads/" + thread.ID.String()
	type page struct {
		Older    *uuid.UUID       `json:"older"`
		Messages []models.Message `json:"messages"`
	}
	initial := client.ActingAs(&owner).GetJSON(path).AssertOK().JSON[page]()
	if initial.Older == nil || len(initial.Messages) != 50 || *initial.Messages[0].BodyText != "Message 6" {
		t.Fatalf("expected latest 50 messages, got %d", len(initial.Messages))
	}
	older := client.ActingAs(&owner).GetJSON(path + "?before=" + initial.Older.String()).AssertOK().JSON[page]()
	if older.Older != nil || len(older.Messages) != 5 || *older.Messages[4].BodyText != "Message 5" {
		t.Fatalf("expected five earlier messages with no overlap, got %d and a continuation: %t", len(older.Messages), older.Older != nil)
	}
	client.ActingAs(&owner).Get("/inbox").AssertOK().AssertInertia("messages/Inbox").AssertProp("threads.0.unread_count", 0)
	client.ActingAs(&member).Get("/inbox").AssertOK().AssertInertia("messages/Inbox").AssertProp("threads.0.unread_count", 55)
	client.ActingAs(&member).GetJSON(path + "?before=" + initial.Older.String()).AssertOK()
	client.ActingAs(&member).Get("/inbox").AssertOK().AssertInertia("messages/Inbox").AssertProp("threads.0.unread_count", 55)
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
	router.http.Respond("graph.facebook.com/v25.0/"+phoneID+"?fields=*", httpclienttest.JSON(map[string]string{
		"display_phone_number": "+1 555 123 4567", "verified_name": "Kawi Solar", "quality_rating": "GREEN",
	}))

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
			"use_booking_links":      true,
			"booking_keyword":        "book",
			"intake_keyword":         "qualify",
			"intake_question":        "Ready to discuss a quote?",
			"intake_accept":          "Yes, book a time",
			"intake_decline":         "I have questions",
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

	postInbound := func(msgID, from, text string, replyID ...string) {
		t.Helper()
		message := map[string]any{
			"id": msgID, "from": strings.TrimPrefix(from, "+"), "timestamp": "1766400000", "type": "text",
			"text":     map[string]any{"body": text},
			"referral": map[string]any{"source_id": "78901234", "source_type": "ad", "headline": "Solar consultation"},
		}
		if strings.HasPrefix(msgID, "wamid.playbook.") {
			message["timestamp"] = fmt.Sprint(client.Now().Unix())
		}
		if len(replyID) != 0 {
			message["timestamp"] = fmt.Sprint(client.Now().Unix())
			if replyID[0] == "document" {
				message["type"] = "document"
				message["document"] = map[string]string{"id": "1111", "mime_type": "application/pdf", "filename": "request.pdf", "caption": text}
			} else {
				message["type"] = "interactive"
				message["interactive"] = map[string]any{"button_reply": map[string]string{"id": replyID[0], "title": text}}
			}
		}
		payload := map[string]any{
			"object": "whatsapp_business_account",
			"entry": []any{map[string]any{
				"id": "waba_1",
				"changes": []any{map[string]any{
					"field": "messages",
					"value": map[string]any{
						"metadata": map[string]any{"phone_number_id": phoneID},
						"contacts": []any{map[string]any{"wa_id": strings.TrimPrefix(from, "+"), "profile": map[string]any{"name": "Juma"}}},
						"messages": []any{message},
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
		if deal.Metadata.V["whatsapp_source_id"] != "78901234" || deal.Metadata.V["whatsapp_source_message"] == nil {
			t.Fatalf("expected the originating WhatsApp ad on the deal, got %v", deal.Metadata.V)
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
	for measure, total := range map[string]float64{"count": 1, "qualified": 1, "booked": 0, "won": 0, "won_revenue": 0} {
		got := client.ActingAs(&owner).PostJSON("/reports/preview", map[string]any{"spec": map[string]any{
			"object": "whatsapp_inquiries", "measure": measure, "group_by": "whatsapp_source",
		}}).AssertOK().JSON[reportResult]()
		if got.Total != total || len(got.Rows) != 1 {
			t.Fatalf("%s inquiry report: %+v", measure, got)
		}
	}
	firstTouch := client.ActingAs(&owner).PostJSON("/reports/preview", map[string]any{"spec": map[string]any{
		"object": "contacts", "group_by": "whatsapp_first_touch",
	}}).AssertOK().JSON[reportResult]()
	if firstTouch.Total != 1 || len(firstTouch.Rows) != 1 || firstTouch.Rows[0].Label != "78901234" {
		t.Fatalf("expected first WhatsApp referral on the contact report, got %+v", firstTouch)
	}
	router.replies = []any{router.text(map[string]any{
		"object": "whatsapp_inquiries", "measure": "qualified", "group_by": "whatsapp_source",
		"date_field": "sent", "period": "all", "status": "any", "chart": "bar", "owner_id": "", "pipeline_id": "",
	})}
	client.ActingAs(&owner).PostJSON("/reports/plan", map[string]any{"question": "Qualified WhatsApp inquiries by ad or post"}).
		AssertOK().AssertJSONPath("spec.object", "whatsapp_inquiries").AssertJSONPath("result.total", float64(1))

	client.ActingAs(&owner).Get("/inbox/threads/" + thread.ID.String()).AssertOK()
	client.ActingAs(&otherOwner).Get("/inbox/threads/" + thread.ID.String()).AssertNotFound()
	assignment := "/inbox/threads/" + thread.ID.String() + "/assignment"
	client.ActingAs(&otherOwner).PutJSON(assignment, map[string]any{"assignee_id": otherOwner.ID}).AssertNotFound()
	client.ActingAs(&owner).PutJSON(assignment, map[string]any{"assignee_id": owner.ID}).AssertOK()
	client.ActingAs(&owner).PutJSON(assignment, map[string]any{"assignee_id": nil}).AssertStatus(409)
	healthPath := "/messaging/connections/" + conn.ID.String() + "/health"
	client.ActingAs(&otherOwner).GetJSON(healthPath).AssertNotFound()
	health := client.ActingAs(&owner).GetJSON(healthPath).AssertOK().JSON[struct {
		MetaVerified bool `json:"meta_verified"`
		Activity     struct {
			LastInboundAt *time.Time `json:"last_inbound_at"`
		} `json:"activity"`
	}]()
	if !health.MetaVerified || health.Activity.LastInboundAt == nil {
		t.Fatalf("expected verified sender with observed inbound traffic, got %+v", health)
	}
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

	client.ActingAs(&owner).Get("/inbox?thread_queue=human").AssertOK().AssertInertia("messages/Inbox").
		AssertProp("threads.0.id", thread.ID.String())
	client.ActingAs(&owner).Get("/inbox/threads/" + thread.ID.String()).AssertOK()
	client.ActingAs(&owner).Get("/inbox?thread_queue=human").AssertOK().AssertInertia("messages/Inbox").
		AssertProp("threads.0.id", thread.ID.String())
	client.ActingAs(&owner).PostJSON("/inbox/threads/"+thread.ID.String()+"/reply", map[string]any{
		"body": "I can help with that.",
	}).AssertOK()
	client.ActingAs(&owner).Get("/inbox?thread_queue=human").AssertOK().AssertInertia("messages/Inbox").
		AssertProp("threads", []any{})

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
	postInbound("wamid.booking.1", "+254745678901", "BOOK")
	bookingJobs := queued.Pushed[agents.WhatsAppReplyJob]()
	client.Attempt(bookingJobs[len(bookingJobs)-1].Job).AssertSucceeded()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		bookingThread, err := actions.FindWhatsAppThread(ctx, workspace.ID, &conn.ID, "+254745678901")
		if err != nil || bookingThread.HandoffAt == nil || bookingThread.AIState != models.AIStateHandoff {
			t.Fatalf("expected booking without an available link to hand off, got %+v (err=%v)", bookingThread, err)
		}
		return 1, nil
	})

	postInbound("wamid.intake.1", "+254745678902", "qualify")
	intakeJobs := queued.Pushed[agents.WhatsAppReplyJob]()
	intake := intakeJobs[len(intakeJobs)-1].Job
	client.Attempt(intake).AssertSucceeded()
	client.Travel(2 * time.Second)
	postInbound("wamid.intake.2", "+254745678902", "Yes, book a time", "noria-intake:"+intake.TriggerMessageID.String()+":yes")
	intakeJobs = queued.Pushed[agents.WhatsAppReplyJob]()
	client.Attempt(intakeJobs[len(intakeJobs)-1].Job).AssertSucceeded()
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		thread, err := actions.FindWhatsAppThread(ctx, workspace.ID, &conn.ID, "+254745678902")
		if err != nil || thread.QualificationStatus != models.QualQualified || thread.Intake.V.Token != "" || thread.HandoffAt == nil {
			t.Fatalf("expected validated choice to qualify and hand off, got %+v (err=%v)", thread, err)
		}
		return 1, nil
	})

	field := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.CustomField, error) {
		field := models.CustomField{WorkspaceID: workspace.ID, Entity: models.EntityContact, Key: "intake_email", Label: "Intake email", Kind: models.FieldEmail, Position: 1}
		err := model.Create(ctx, &field)
		return field, err
	})
	playbook := []models.WhatsAppPlaybookStep{
		{Kind: "choice", Question: "Would you like to continue?", Choices: []models.WhatsAppPlaybookChoice{{Label: "Continue", Next: "next"}, {Label: "Help", Next: "human"}}},
		{Kind: "text", Question: "What email address can we use?", Validate: "email", FieldID: &field.ID, Next: "next"},
		{Kind: "document", Question: "Attach your request document.", Next: "book"},
	}
	savePlaybook := func() {
		client.ActingAs(&owner).PutJSON("/agents/"+responder.ID.String(), map[string]any{
			"kind": "whatsapp", "name": "Sales Bot", "cadence": "daily", "run_hour": 8, "enabled": true,
			"config": map[string]any{"channel_connection_id": conn.ID.String(), "intake_keyword": "onboard",
				"intake_steps": playbook, "use_booking_links": true, "handoff_on_qualified": true},
		}).AssertOK()
	}
	savePlaybook()
	const playbookPhone = "+254745678903"
	postInbound("wamid.playbook.start", playbookPhone, "onboard")
	playbookJobs := queued.Pushed[agents.WhatsAppReplyJob]()
	firstJob := playbookJobs[len(playbookJobs)-1].Job
	client.Attempt(firstJob).AssertSucceeded()
	playbook[1].Question = "Replacement for future runs"
	savePlaybook()
	playbookReply := func(id, text string, replyID ...string) {
		client.Travel(2 * time.Second)
		postInbound("wamid.playbook."+id, playbookPhone, text, replyID...)
		jobs := queued.Pushed[agents.WhatsAppReplyJob]()
		client.Attempt(jobs[len(jobs)-1].Job).AssertSucceeded()
	}
	playbookReply("continue", "Continue", "noria-playbook:"+firstJob.TriggerMessageID.String()+":0:0")
	playbookReply("invalid", "not an email")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		current, err := actions.FindWhatsAppThread(ctx, workspace.ID, &conn.ID, playbookPhone)
		if err != nil || current.Intake.V.Step != 1 || current.Intake.V.Attempts != 1 ||
			current.Intake.V.Steps[1].Question != "What email address can we use?" {
			t.Fatalf("expected a pinned playbook to reprompt without advancing, got %+v, %v", current.Intake.V, err)
		}
		return 1, nil
	})
	playbookReply("email", "buyer@example.com")
	playbookReply("document", "Here is the request", "document")
	tests.Scoped(t, client, workspace, func(ctx context.Context) (int, error) {
		current, err := actions.FindWhatsAppThread(ctx, workspace.ID, &conn.ID, playbookPhone)
		if err != nil || current.QualificationStatus != models.QualQualified || current.Intake.V.Token != "" ||
			current.QualificationSummary == nil || !strings.Contains(*current.QualificationSummary, "Attachment received") {
			t.Fatalf("expected qualification after validated text and attachment, got %+v, %v", current, err)
		}
		return 1, nil
	})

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

	// Disabling WhatsApp feature returns 404 on thread and campaign endpoints
	client.ActingAs(&owner).WithHeader("Referer", tests.Path(workspace, "/settings/workspace")).PutJSON("/features", map[string]any{"features": map[string]bool{"whatsapp": false}}).AssertOK()
	client.ActingAs(&owner).Get("/inbox/threads/" + thread.ID.String()).AssertNotFound()
	client.ActingAs(&owner).GetJSON("/messaging/whatsapp/campaigns").AssertNotFound()
}
