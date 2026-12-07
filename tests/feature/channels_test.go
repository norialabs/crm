package feature_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"fmt"
	"strings"
	"testing"

	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/queuetest"
	"go.laravel.com/webtest"

	"app/agents"
	"app/channels"

	"app/models"
	"app/telegram"
	"app/tests"
)

func TestDirectTelegramAuthenticatesLinksAndProcessesVoiceOnlyOnce(t *testing.T) {
	client := tests.New(t)
	client.PostJSON(telegram.AssistantWebhookPath, map[string]int{"update_id": 1}).AssertNotFound()

	client, router := withRouter(t, map[string]string{
		"TELEGRAM_PROVIDER": "direct", "TELEGRAM_ASSISTANT_BOT_TOKEN": "123:test-token", "TELEGRAM_ASSISTANT_BOT": "@noria_test_bot",
		"TELEGRAM_WEBHOOK_SECRET": "webhook_test_secret", "TELEGRAM_API_URL": "https://telegram.test",
		"REACH_KEY": "reach-key", "REACH_URL": "https://reach.test", "REACH_ASSISTANT_SECRET": "whsec_assistant",
	})
	const chatID = 123456789012
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	enableAI(t, client, workspace)
	queued := queuetest.New(client, queuetest.Only(agents.ChatJob{}))
	router.http.Respond("telegram.test/bot-redacted/sendMessage", httpclienttest.JSON(map[string]bool{"ok": true})).
		Respond("telegram.test/bot-redacted/getFile", httpclienttest.JSON(map[string]any{"ok": true, "result": map[string]any{"file_path": "voice/file_0.oga", "file_size": 5}})).
		Respond("telegram.test/file/bot-redacted/voice/file_0.oga", httpclienttest.Text("voice"))
	link := client.ActingAs(&owner).PostJSON("/account/assistant-links", map[string]string{"channel": "telegram"}).AssertOK().
		JSON[map[string]string]()
	code := link["code"]
	if link["url"] != "https://t.me/noria_test_bot?start=LINK-"+code {
		t.Fatalf("link = %v", link)
	}
	update := map[string]any{"update_id": 1, "message": map[string]any{
		"message_id": 42, "date": client.Now().Unix(), "text": "/start LINK-" + code,
		"chat": map[string]any{"id": chatID, "type": "private", "first_name": "Amina"},
		"from": map[string]any{"id": chatID, "is_bot": false, "first_name": "Amina"},
	}}
	client.NewBrowser().PostJSON(telegram.AssistantWebhookPath, update).AssertUnauthorized()
	hook := client.NewBrowser().WithHeader("X-Telegram-Bot-Api-Secret-Token", "webhook_test_secret")
	hook.PostJSON(telegram.AssistantWebhookPath, map[string]any{}).AssertStatus(400)
	hook.PostJSON(telegram.AssistantWebhookPath, update).AssertNoContent()
	hook.PostJSON(telegram.AssistantWebhookPath, update).AssertNoContent()
	router.http.AssertSentCount(1)
	linked, err := model.Find[models.User](client.Context(), owner.ID)
	if err != nil || linked.TelegramChat == nil || *linked.TelegramChat != fmt.Sprint(chatID) {
		t.Fatalf("Telegram link was not saved: chat=%v err=%v", linked.TelegramChat, err)
	}
	assistantHook(t, client, map[string]any{"id": "old_tg_hook", "type": "message.received", "data": map[string]any{
		"channel": "telegram", "chat_id": fmt.Sprint(chatID), "text": "Old callback",
	}}).AssertNoContent()
	queued.AssertNothingPushed()

	update["update_id"] = 2
	message := update["message"].(map[string]any)
	delete(message, "text")
	message["voice"] = map[string]any{"file_id": "voice-id", "file_unique_id": "unique-id", "duration": 2}
	message["chat"] = map[string]any{"id": -123, "type": "group", "title": "Sales"}
	hook.PostJSON(telegram.AssistantWebhookPath, update).AssertNoContent()
	queued.AssertNothingPushed()
	message["chat"] = map[string]any{"id": chatID, "type": "private", "first_name": "Amina"}
	hook.PostJSON(telegram.AssistantWebhookPath, update).AssertNoContent()
	hook.PostJSON(telegram.AssistantWebhookPath, update).AssertNoContent()
	voice := queued.Pushed[agents.ChatJob]()
	if len(voice) != 1 || voice[0].Job.MediaID != "voice-id" || voice[0].Job.UserID != owner.ID {
		t.Fatalf("voice jobs = %+v", voice)
	}
	router.replies = []any{router.reply("What is in my pipeline?"), router.reply("There are no open deals.")}
	client.Attempt(voice[0].Job).AssertSucceeded()
	if len(router.requests) != 2 || !strings.Contains(fmt.Sprint(router.requests[0]["messages"]), "format:ogg") ||
		!strings.Contains(fmt.Sprint(router.requests[1]["messages"]), "Voice note: What is in my pipeline?") {
		t.Fatalf("voice note did not reach transcription and chat: %+v", router.requests)
	}
	router.http.AssertSent(func(req *httpclienttest.Request) bool {
		return strings.HasSuffix(req.URL, "/sendMessage") && req.Data()["text"] == "There are no open deals."
	})
	router.http.AssertNotSent(func(req *httpclienttest.Request) bool { return strings.Contains(req.URL, "reach.test") })
}

func TestTelegramWebhookCommandRegistersOnlyWithSet(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"APP_URL": "https://crm.test", "TELEGRAM_PROVIDER": "direct", "TELEGRAM_API_URL": "https://telegram.test",
		"TELEGRAM_ASSISTANT_BOT_TOKEN": "123:test-token", "TELEGRAM_WEBHOOK_SECRET": "webhook_test_secret",
	}))
	url := "https://crm.test" + telegram.AssistantWebhookPath
	http := httpclienttest.New(client).Respond("telegram.test/bot-redacted/getWebhookInfo", httpclienttest.JSON(map[string]any{
		"ok": true, "result": map[string]string{"url": url},
	})).Respond("telegram.test/bot-redacted/setWebhook", httpclienttest.JSON(map[string]bool{"ok": true, "result": true}))
	client.Command("telegram:webhook").AssertSuccessful().AssertOutputContains(url)
	http.AssertSentCount(1)
	client.Command("telegram:webhook --set").AssertSuccessful().AssertOutputContains(url)
	http.AssertSentCount(3)
	http.AssertSent(func(req *httpclienttest.Request) bool {
		return strings.HasSuffix(req.URL, "/setWebhook") && req.Data()["url"] == url && req.Data()["secret_token"] == "webhook_test_secret"
	})
}

func TestNativeOnfonSMSByDefaultTracksDeliveryWithReachDisabled(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"MESSAGING_PRIMARY": "", "MESSAGING_REACH_FALLBACK": "false",
	}))
	transport := httpclienttest.New(client).Respond("api.onfonmedia.co.ke/v1/sms/SendBulkSMS", httpclienttest.JSON(map[string]any{
		"ErrorCode": 0, "Data": []map[string]string{{"MessageId": "b52e525d-155d-4aa4-ac74-d5dc56a7d341"}},
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme SMS")
	member := tests.MemberOf(t, client, workspace, models.RoleMember)
	settings, setup := "/settings/workspace", "/messaging/sms"
	data := map[string]any{
		"enabled": true, "sender": "ACME", "api_key": "native-api-test", "client_id": "client-test",
		"access_key": "access-test", "webhook_secret": "callback-test",
	}
	client.ActingAs(&member).From(settings).PutJSON(setup, data).AssertForbidden()
	client.ActingAs(&owner).From(settings).PutJSON(setup, data).AssertRedirectBack().AssertValid()
	settingsPage := client.ActingAs(&owner).Get(settings).AssertOK()
	for _, secret := range []string{"native-api-test", "client-test", "access-test", "callback-test"} {
		if strings.Contains(settingsPage.Body, secret) {
			t.Fatal("settings exposed a messaging credential")
		}
	}
	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Amina", Phone: new("+254700000111")}
		return contact, model.Create(ctx, &contact)
	})
	client.ActingAs(&owner).From(settings).PostJSON("/records/contact/"+contact.ID.String()+"/messages", map[string]string{
		"channel": "sms", "body": "Hello — an update.",
	}).AssertRedirectBack().AssertValid()
	transport.AssertSentCount(1)
	transport.Respond("api.onfonmedia.co.ke/v1/sms/Balance*", httpclienttest.JSON(map[string]any{
		"ErrorCode": "000", "Data": []map[string]string{{"PluginType": "Voice", "Credits": "12"}, {"PluginType": "SMS", "Credits": "143 credits"}},
	}))
	client.Command("channels:test --workspace " + workspace.ID.String() + " --balance").AssertSuccessful().AssertOutputContains("143")
	transport.AssertSent(func(req *httpclienttest.Request) bool {
		payload := req.Data()
		return req.HasHeader("AccessKey", "access-test") && payload["SenderId"] == "ACME" && payload["ApiKey"] == "native-api-test" &&
			at(payload, "MessageParameters", 0, "Number") == "254700000111" && at(payload, "MessageParameters", 0, "Text") == "Hello - an update."
	})
	hook := "/hooks/sms/onfon/" + workspace.ID.String() + "?messageId=b52e525d-155d-4aa4-ac74-d5dc56a7d341&status=DELIVRD"
	client.NewBrowser().Get(hook).AssertForbidden()
	client.NewBrowser().WithHeader("X-Webhook-Token", "callback-test").Get(hook).AssertOK()
	message := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).First(ctx)
	})
	if message.Provider != channels.Onfon || message.Status != models.MessageDelivered {
		t.Fatalf("message = %+v", message)
	}
	client.ActingAs(&owner).From(settings).PutJSON(setup, map[string]any{"enabled": false}).AssertRedirectBack().AssertValid()
	client.NewBrowser().WithHeader("X-Webhook-Token", "callback-test").Get(hook).AssertNotFound()
}

func TestNativeWorkspaceWhatsAppTemplatesReceiptsAndPrivateAttachments(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"MESSAGING_PRIMARY": "", "MESSAGING_REACH_FALLBACK": "false",
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme WhatsApp")
	other, _ := tests.OwnerWithWorkspace(t, client, "Another workspace")
	transport := httpclienttest.New(client).
		Respond("graph.facebook.com/v25.0/123456/messages", httpclienttest.JSON(map[string]any{
			"messages": []map[string]string{{"id": "wamid.out"}},
		})).
		Respond("graph.facebook.com/v25.0/789/message_templates*", httpclienttest.JSON(map[string]any{
			"data": []map[string]any{{"name": "intro", "language": "en", "status": "APPROVED", "components": []map[string]string{{"type": "BODY", "text": "Hi {{1}}"}}}},
		})).
		Respond("graph.facebook.com/v25.0/5678*", httpclienttest.JSON(map[string]any{
			"url": "https://lookaside.fbsbx.com/file", "mime_type": "application/pdf", "file_size": 8,
		})).
		Respond("lookaside.fbsbx.com/file", httpclienttest.Text("fake-pdf"))
	settings := "/settings/workspace"
	client.ActingAs(&owner).From(settings).PutJSON("/messaging/whatsapp", map[string]any{
		"enabled": true, "sender": "123456", "token": "meta-test", "app_secret": "meta-secret", "verify_token": "verify-test", "business_account_id": "789",
	}).AssertRedirectBack().AssertValid()
	client.ActingAs(&owner).GetJSON("/messaging/whatsapp/templates").AssertOK().AssertJSONPath("templates.0.parameters", 1)
	contact := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: "Amina", Phone: new("+254700000111")}
		return contact, model.Create(ctx, &contact)
	})
	client.ActingAs(&owner).From(settings).PostJSON("/records/contact/"+contact.ID.String()+"/messages", map[string]any{
		"channel": "whatsapp", "template": "intro", "template_language": "en", "template_parameters": []string{"Amina"},
	}).AssertRedirectBack().AssertValid()
	out := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).WhereEq("direction", "outbound").First(ctx)
	})
	if out.Provider != channels.WhatsAppCloud || out.ExternalID == nil || *out.ExternalID != "wamid.out" {
		t.Fatalf("outbound = %+v", out)
	}
	transport.AssertSent(func(req *httpclienttest.Request) bool {
		payload := req.Data()
		return req.HasHeader("Authorization", "Bearer meta-test") && payload["to"] == "254700000111" &&
			payload["biz_opaque_callback_data"] == out.ID.String() && at(payload, "template", "components", 0, "parameters", 0, "text") == "Amina"
	})

	hook := "/hooks/whatsapp/" + workspace.ID.String()
	client.NewBrowser().Get(hook + "?hub.mode=subscribe&hub.verify_token=bad&hub.challenge=42").AssertForbidden()
	if challenge := client.NewBrowser().Get(hook + "?hub.mode=subscribe&hub.verify_token=verify-test&hub.challenge=42").AssertOK().Body; challenge != "42" {
		t.Fatalf("challenge = %q", challenge)
	}
	change := map[string]any{
		"metadata": map[string]string{"phone_number_id": "999"},
		"contacts": []map[string]any{{"wa_id": "254700000111", "profile": map[string]string{"name": "Amina"}}},
		"messages": []map[string]any{
			{"id": "wamid.reply", "from": "254700000111", "type": "button", "button": map[string]string{"text": "STOP"}},
			{"id": "wamid.doc", "from": "254700000111", "type": "document", "document": map[string]string{"id": "5678", "filename": "quote.pdf"}},
		},
		"statuses": []map[string]string{
			{"id": "wamid.out", "status": "read"}, {"id": "wamid.out", "status": "sent"}, {"id": "wamid.out", "status": "failed"},
		},
	}
	client.NewBrowser().PostJSON(hook, map[string]any{}).AssertForbidden()
	postMeta(t, client, hook, "meta-secret", change).AssertOK()
	change["metadata"] = map[string]string{"phone_number_id": "123456"}
	postMeta(t, client, hook, "meta-secret", change).AssertOK()
	postMeta(t, client, hook, "meta-secret", change).AssertOK()
	rows := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]models.Message, error) {
		return model.Query[models.Message]().WhereEq("workspace_id", workspace.ID).OrderBy("direction").OrderBy("external_id").Get(ctx)
	})
	if len(rows) != 3 || rows[1].BodyText == nil || *rows[1].BodyText != "STOP" || rows[2].Status != models.MessageRead {
		t.Fatalf("messages = %+v", rows)
	}
	attachment := "/messages/" + rows[0].ID.String() + "/attachment"
	client.ActingAs(&other).Get(attachment).AssertNotFound()
	if body := client.ActingAs(&owner).Get(attachment).AssertOK().AssertHeaderContains("Content-Disposition", "quote.pdf").Body; body != "fake-pdf" {
		t.Fatalf("attachment = %q", body)
	}
}

func postMeta(t *testing.T, client *laraveltest.Client, hook, secret string, change map[string]any) *webtest.Response {
	t.Helper()
	body, err := json.Marshal(map[string]any{"object": "whatsapp_business_account", "entry": []map[string]any{
		{"id": "789", "changes": []map[string]any{{"field": "messages", "value": change}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return client.NewBrowser().WithHeader("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil))).
		PostBody(hook, "application/json", body)
}

func TestNativeWhatsAppAssistantLinksAndQueuesVoiceWithReachDisabled(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"MESSAGING_PRIMARY": "", "MESSAGING_REACH_FALLBACK": "false",
		"WHATSAPP_PHONE_NUMBER_ID": "123", "WHATSAPP_BUSINESS_ACCOUNT_ID": "789", "WHATSAPP_TOKEN": "assistant-token",
		"WHATSAPP_APP_SECRET": "assistant-secret", "WHATSAPP_VERIFY_TOKEN": "assistant-verify", "WHATSAPP_NUMBER": "+254700000123",
	}))
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme native assistant")
	fake := httpclienttest.New(client).Respond("graph.facebook.com/v25.0/123/messages", httpclienttest.JSON(map[string]any{
		"messages": []map[string]string{{"id": "wamid.linked"}},
	}))
	hook := "/hooks/whatsapp/assistant"
	client.NewBrowser().Get(hook + "?hub.mode=subscribe&hub.verify_token=assistant-verify&hub.challenge=42").AssertOK()
	code := client.ActingAs(&owner).PostJSON("/account/assistant-links", map[string]string{"channel": "whatsapp"}).
		AssertOK().JSON[map[string]string]()["code"]
	event := map[string]any{
		"metadata": map[string]string{"phone_number_id": "123"},
		"messages": []map[string]any{
			{"id": "wamid.link", "from": "254700000124", "type": "text", "text": map[string]string{"body": "LINK " + code}},
		},
	}
	postMeta(t, client, hook, "assistant-secret", event).AssertOK()
	postMeta(t, client, hook, "assistant-secret", event).AssertOK()
	fake.AssertSentCount(1)
	fake.AssertSent(func(req *httpclienttest.Request) bool {
		return req.HasHeader("Authorization", "Bearer assistant-token") && req.Data()["to"] == "254700000124" &&
			strings.Contains(fmt.Sprint(at(req.Data(), "text", "body")), "Linked.")
	})
	stored, err := model.Find[models.User](client.Context(), owner.ID)
	if err != nil || stored.WhatsAppPhone == nil || *stored.WhatsAppPhone != "+254700000124" {
		t.Fatalf("native link was not saved: %v", err)
	}
	queued := queuetest.New(client, queuetest.Only(agents.ChatJob{}))
	event["messages"] = []map[string]any{{"id": "wamid.voice", "from": "254700000124", "type": "audio", "audio": map[string]string{"id": "5123"}}}
	postMeta(t, client, hook, "assistant-secret", event).AssertOK()
	postMeta(t, client, hook, "assistant-secret", event).AssertOK()
	work := queued.Pushed[agents.ChatJob]()
	if len(work) != 1 || work[0].Job.MediaProvider != channels.WhatsAppCloud ||
		work[0].Job.SenderID != "123" || work[0].Job.MediaID != "5123" || work[0].Job.UserID != owner.ID {
		t.Fatalf("native voice jobs = %+v", work)
	}
}

func TestNativeProviderDoesNotRepeatAnUnconfirmedDispatch(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"MESSAGING_PRIMARY": "", "MESSAGING_REACH_FALLBACK": "true", "REACH_KEY": "fallback-test",
		"ONFON_SENDER_ID": "ACME", "ONFON_API_KEY": "sms-test", "ONFON_CLIENT_ID": "client-test",
	}))
	fake := httpclienttest.New(client).Respond("api.onfonmedia.co.ke/v1/sms/SendBulkSMS", httpclienttest.FailedConnection())
	route := channels.Platform(client.Context(), models.ChannelSMS)
	message := channels.Message{Channel: "sms", To: "+254700000124", Text: "A test", Key: "test:uncertain-delivery"}
	for range 2 {
		if _, err := route.Send(client.Context(), message); err == nil {
			t.Fatal("expected an unconfirmed send to return an error")
		}
	}
	fake.AssertSentCount(1)
}

func TestWorkspaceSupportsMultipleChannelConnectionsWithDefaultsAndEmailFallback(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{
		"MESSAGING_PRIMARY": "direct", "MESSAGING_REACH_FALLBACK": "false",
		"ONFON_SENDER_ID": "GLOBAL", "ONFON_API_KEY": "global-key", "ONFON_CLIENT_ID": "global-client",
	}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme multi-channel")
	stranger, _ := tests.OwnerWithWorkspace(t, client, "Other workspace")

	// Fresh workspace: email falls back to global SES; SMS/WhatsApp do not inherit global paid senders.
	emailRoute, err := channels.NativeWorkspace(client.Context(), workspace.ID, models.ChannelEmail)
	if err != nil || emailRoute.Provider != channels.SES || emailRoute.ConnectionID != nil {
		t.Fatalf("expected global SES fallback for email, got %+v, err=%v", emailRoute, err)
	}
	smsRoute, err := channels.NativeWorkspace(client.Context(), workspace.ID, models.ChannelSMS)
	if err != nil || smsRoute.Provider != "" {
		t.Fatalf("expected no SMS route without workspace connection, got %+v, err=%v", smsRoute, err)
	}

	settings := "/settings/workspace"
	client.ActingAs(&owner).From(settings).PostJSON("/messaging/connections", map[string]any{
		"channel": "email", "provider": "ses", "name": "Sales Email", "sender": "sales@acme.com",
		"domain": "acme.com", "region": "af-south-1", "mode": "managed", "enabled": true,
	}).AssertRedirectBack()
	client.ActingAs(&owner).From(settings).PostJSON("/messaging/connections", map[string]any{
		"channel": "email", "provider": "ses", "name": "Support Email", "sender": "support@acme.com",
		"domain": "acme.com", "region": "af-south-1", "mode": "managed", "enabled": true, "is_default": false,
	}).AssertRedirectBack()

	emails, err := channels.Connections(client.Context(), workspace.ID, models.ChannelEmail)
	if err != nil || len(emails) != 2 || !emails[0].IsDefault || emails[1].IsDefault || emails[0].Sender != "sales@acme.com" {
		t.Fatalf("email connections = %+v, err=%v", emails, err)
	}

	// Promote second connection to default.
	client.ActingAs(&owner).From(settings).PutJSON("/messaging/connections/"+emails[1].ID.String(), map[string]any{
		"channel": "email", "provider": "ses", "name": "Support Email", "sender": "support@acme.com",
		"enabled": true, "is_default": true,
	}).AssertRedirectBack()

	emailRoute, err = channels.NativeWorkspace(client.Context(), workspace.ID, models.ChannelEmail)
	if err != nil || emailRoute.ConnectionID == nil || *emailRoute.ConnectionID != emails[1].ID {
		t.Fatalf("expected second email connection as default, got %+v, err=%v", emailRoute, err)
	}

	// Cross-workspace delete is 404; owner deleting the default promotes the remaining connection.
	client.ActingAs(&stranger).Delete("/messaging/connections/" + emails[1].ID.String()).AssertNotFound()
	client.ActingAs(&owner).From(settings).Delete("/messaging/connections/" + emails[1].ID.String()).AssertRedirectBack()

	remaining, err := channels.Connections(client.Context(), workspace.ID, models.ChannelEmail)
	if err != nil || len(remaining) != 1 || !remaining[0].IsDefault || remaining[0].ID != emails[0].ID {
		t.Fatalf("remaining email connections = %+v, err=%v", remaining, err)
	}

	// Multiple SMS senders with default switching.
	client.ActingAs(&owner).From(settings).PostJSON("/messaging/connections", map[string]any{
		"channel": "sms", "provider": "onfon", "name": "Transactional", "sender": "ACME-TX",
		"api_key": "k1", "client_id": "c1", "webhook_secret": "s1", "enabled": true,
	}).AssertRedirectBack()
	client.ActingAs(&owner).From(settings).PostJSON("/messaging/connections", map[string]any{
		"channel": "sms", "provider": "onfon", "name": "Marketing", "sender": "ACME-MKT",
		"api_key": "k2", "client_id": "c2", "webhook_secret": "s2", "enabled": true, "is_default": true,
	}).AssertRedirectBack()

	smsRoute, err = channels.NativeWorkspace(client.Context(), workspace.ID, models.ChannelSMS)
	if err != nil || smsRoute.Provider != channels.Onfon || smsRoute.SMS.SenderID != "ACME-MKT" {
		t.Fatalf("expected ACME-MKT as default SMS route, got %+v, err=%v", smsRoute, err)
	}
}
