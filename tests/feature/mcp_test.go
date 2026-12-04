package feature_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/mails"
	"app/models"
	"app/tests"
)

func mcpCall(t *testing.T, client *laraveltest.Client, token, method string, params any) map[string]any {
	t.Helper()

	response := client.WithToken(token).PostJSON("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	response.AssertOK()

	return response.JSON[map[string]any]()
}

func toolText(t *testing.T, reply map[string]any) (string, bool) {
	t.Helper()
	result := reply["result"].(map[string]any)
	content := result["content"].([]any)[0].(map[string]any)

	return content["text"].(string), result["isError"].(bool)
}

func TestTheMCPServerNegotiatesAndListsToolsByAbility(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	read := apiToken(t, client, workspace, owner, models.AbilityRead)
	write := apiToken(t, client, workspace, owner, models.AbilityWrite)

	client.PostJSON("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}).AssertUnauthorized()
	client.WithToken(read).Get("/mcp").AssertStatus(http.StatusMethodNotAllowed)

	initialized := mcpCall(t, client, read, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "test", "version": "1"},
	})
	if result := initialized["result"].(map[string]any); result["protocolVersion"] != "2025-06-18" {
		t.Errorf("protocol = %v", result["protocolVersion"])
	}

	client.WithToken(read).PostJSON("/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}).AssertStatus(http.StatusAccepted)

	names := func(token string) []string {
		reply := mcpCall(t, client, token, "tools/list", map[string]any{})
		var listed []string
		for _, entry := range reply["result"].(map[string]any)["tools"].([]any) {
			listed = append(listed, entry.(map[string]any)["name"].(string))
		}
		return listed
	}
	readTools, writeTools := strings.Join(names(read), ","), strings.Join(names(write), ",")
	if strings.Contains(readTools, "create_deal") || !strings.Contains(readTools, "list_deals") || !strings.Contains(writeTools, "create_deal") {
		t.Errorf("read tools = %s; write tools = %s", readTools, writeTools)
	}

	unknown := mcpCall(t, client, read, "resources/list", map[string]any{})
	if unknown["error"].(map[string]any)["code"] != float64(-32601) {
		t.Errorf("reply = %v", unknown)
	}
}

func TestMCPToolsReadAndWriteOnlyThisWorkspace(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	otherOwner, other := tests.OwnerWithWorkspace(t, client, "Globex")
	tests.Deal(t, client, workspace, owner, "Fleet tracking", 900_000, nil)
	tests.Deal(t, client, other, otherOwner, "Secret deal", 1_000, nil)
	stages := tests.Stages(t, client, workspace)
	read := apiToken(t, client, workspace, owner, models.AbilityRead)
	write := apiToken(t, client, workspace, owner, models.AbilityWrite)

	listed, failed := toolText(t, mcpCall(t, client, read, "tools/call", map[string]any{"name": "list_deals", "arguments": map[string]any{}}))
	if failed || !strings.Contains(listed, "Fleet tracking") || strings.Contains(listed, "Secret deal") {
		t.Fatalf("list_deals = %s", listed)
	}

	refused, failed := toolText(t, mcpCall(t, client, read, "tools/call", map[string]any{"name": "create_deal", "arguments": map[string]any{"title": "Nope"}}))
	if !failed || !strings.Contains(refused, "only read") {
		t.Errorf("read token create = %s", refused)
	}

	wrongStage, failed := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": "create_deal", "arguments": map[string]any{"title": "POS rollout", "stage": "Nowhere"}}))
	if !failed || !strings.Contains(wrongStage, stages[0].Name) {
		t.Errorf("unknown stage = %s", wrongStage)
	}

	created, failed := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": "create_deal", "arguments": map[string]any{
		"title": "POS rollout", "stage": stages[1].Name, "value": "120,000",
	}}))
	if failed {
		t.Fatalf("create_deal = %s", created)
	}
	var deal struct {
		ID         string `json:"id"`
		ValueMinor int64  `json:"value_minor"`
	}
	_ = json.Unmarshal([]byte(created), &deal)
	if deal.ValueMinor != 120_000 {
		t.Errorf("value = %d", deal.ValueMinor)
	}

	logged, failed := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": "log_activity", "arguments": map[string]any{
		"kind": "call", "subject": "Intro call", "entity": "deal", "id": deal.ID,
	}}))
	if failed {
		t.Fatalf("log_activity = %s", logged)
	}

	invalid, failed := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": "create_contact", "arguments": map[string]any{"first_name": "", "surprise": 1}}))
	if !failed || !strings.Contains(invalid, "arguments") {
		t.Errorf("invalid = %s", invalid)
	}

	saved := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().WhereEq("workspace_id", workspace.ID).WhereEq("title", "POS rollout").First(ctx)
	})
	if history := tests.Events(t, client, workspace, saved.ID); history[0].Source != "mcp" {
		t.Errorf("source = %s, want mcp", history[0].Source)
	}
}

func TestMCPToolsQuoteSettleMessageAndRestore(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	reseller := tests.Partner(t, client, workspace, "Savannah Systems", 1_000)
	product := tests.Product(t, client, workspace, "PAY", 10_000)
	deal := tests.Deal(t, client, workspace, owner, "Payroll", 0, &reseller.ID)
	contact := tests.Contact(t, client, workspace, "Achieng", new("achieng@client.co.ke"))
	write := apiToken(t, client, workspace, owner, models.AbilityWrite)
	tool := func(name string, arguments map[string]any) map[string]any {
		t.Helper()
		text, failed := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": name, "arguments": arguments}))
		if failed {
			t.Fatalf("%s failed: %s", name, text)
		}
		var result map[string]any
		_ = json.Unmarshal([]byte(text), &result)
		return result
	}

	tool("add_deal_product", map[string]any{"deal_id": deal.ID.String(), "product_id": product.ID.String(), "quantity": 2})
	quote := tool("draft_quote", map[string]any{"deal_id": deal.ID.String()})
	if quote["total_minor"] != float64(20_000) {
		t.Errorf("the drafted quote totals %v, want 20000", quote["total_minor"])
	}
	sent := tool("send_quote", map[string]any{"quote_id": quote["id"], "email": "buyer@client.co.ke"})
	if sent["link"] == "" || sent["emailed"] != true {
		t.Errorf("send_quote = %v", sent)
	}
	emails.AssertQueuedTimes[mails.QuoteEmail](1)

	page := "/deals/" + deal.ID.String()
	client.ActingAs(&owner).From(page).Post(page+"/outcome", url.Values{"outcome": {"won"}}).AssertRedirectBack()
	listed, _ := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": "list_commissions", "arguments": map[string]any{"status": "accrued"}}))
	var commissions []map[string]any
	_ = json.Unmarshal([]byte(listed), &commissions)
	if len(commissions) != 1 || commissions[0]["partner"] != "Savannah Systems" {
		t.Fatalf("list_commissions = %s", listed)
	}
	if settled := tool("settle_commission", map[string]any{"commission_id": commissions[0]["id"], "status": "approved"}); settled["status"] != "approved" {
		t.Errorf("settle_commission = %v", settled)
	}

	if message := tool("send_message", map[string]any{"entity": "contact", "id": contact.ID.String(), "channel": "email", "subject": "Hi", "body": "Following up."}); message["id"] == nil {
		t.Errorf("send_message = %v", message)
	}

	task := tool("create_task", map[string]any{"subject": "Call", "due": "2026-12-10T09:00"})
	if updated := tool("update_task", map[string]any{"task_id": task["id"], "subject": "Call the finance lead"}); updated["subject"] != "Call the finance lead" {
		t.Errorf("update_task = %v", updated)
	}

	if archived := tool("archive_product", map[string]any{"product_id": product.ID.String(), "archived": true}); archived["archived"] != true {
		t.Errorf("archive_product = %v", archived)
	}
	client.ActingAs(&owner).Get("/products").AssertInertiaMatches(func(props *webtest.JSON) { props.Count("products.data", 0) })

	client.ActingAs(&owner).Delete("/contacts/" + contact.ID.String()).AssertRedirect("/contacts")
	tool("restore_record", map[string]any{"entity": "contact", "id": contact.ID.String()})
	client.ActingAs(&owner).Get("/contacts/" + contact.ID.String()).AssertOK()
}
