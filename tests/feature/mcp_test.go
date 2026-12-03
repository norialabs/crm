package feature_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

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
