package feature_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/httpclienttest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/handlers/access"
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

	logged, failed := toolText(t, mcpCall(t, client, write, "tools/call", map[string]any{"name": "log_to_timeline", "arguments": map[string]any{
		"kind": "call", "subject": "Intro call", "entity": "deal", "id": deal.ID,
	}}))
	if failed {
		t.Fatalf("log_to_timeline = %s", logged)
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

func TestClaudeAndChatGPTConnectThroughOAuth(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	callback := "https://claude.ai/api/mcp/auth_callback"

	challenge := client.PostJSON("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}).AssertUnauthorized()
	if got := challenge.Header.Get("WWW-Authenticate"); got != `Bearer resource_metadata="https://crm.example.com/.well-known/oauth-protected-resource"` {
		t.Errorf("challenge = %q", got)
	}
	client.Get("/.well-known/oauth-protected-resource").AssertOK().AssertJSONPath("resource", "https://crm.example.com/mcp").
		AssertJSONPath("authorization_servers.0", "https://crm.example.com")
	client.Get("/.well-known/oauth-authorization-server").AssertOK().AssertJSONPath("token_endpoint", "https://crm.example.com/oauth/token").
		AssertJSONPath("code_challenge_methods_supported.0", "S256")

	client.PostJSON("/oauth/register", map[string]any{"redirect_uris": []string{"http://evil.example.com/cb"}, "client_name": "Evil"}).AssertBadRequest()
	registered := client.PostJSON("/oauth/register", map[string]any{"redirect_uris": []string{callback}, "client_name": "Claude"}).AssertCreated().JSON[map[string]any]()
	clientID := registered["client_id"].(string)

	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	authorize := "/oauth/authorize?" + url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {callback}, "state": {"xyz"}, "scope": {"crm:read crm:write"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {"https://crm.example.com/mcp"},
	}.Encode()

	client.NewBrowser().WithoutRedirects().Get(authorize).AssertRedirect("/login")
	client.ActingAs(&owner).Get(strings.Replace(authorize, url.QueryEscape(callback), url.QueryEscape("https://elsewhere.example.com/cb"), 1)).
		AssertInertia("oauth/Authorize").AssertPropMissing("client")
	noPKCE := client.ActingAs(&owner).WithoutRedirects().Get(strings.Replace(authorize, "code_challenge_method=S256", "code_challenge_method=plain", 1))
	if location := noPKCE.Header.Get("Location"); !strings.HasPrefix(location, callback+"?") || !strings.Contains(location, "error=invalid_request") || !strings.Contains(location, "state=xyz") {
		t.Errorf("without PKCE the app hears back with an error: %q", location)
	}
	client.ActingAs(&owner).Get(authorize).AssertInertia("oauth/Authorize").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("client.name", "Claude").Equals("client.host", "claude.ai").Equals("write", true).Count("workspaces", 1)
	})

	consent := func(workspaceID string, allow bool) *webtest.Response {
		requestID := oauthRequestID(client.ActingAs(&owner).Get(authorize))
		return client.ActingAs(&owner).WithoutRedirects().PostJSON("/oauth/authorize", map[string]any{
			"request_id": requestID, "workspace_id": workspaceID, "ability": "read", "allow": allow,
		})
	}
	consent(other.ID.String(), true).AssertInvalid("workspace_id")
	if denied := consent(workspace.ID.String(), false).Header.Get("Location"); !strings.Contains(denied, "error=access_denied") {
		t.Errorf("denying tells the app: %q", denied)
	}
	granted, _ := url.Parse(consent(workspace.ID.String(), true).Header.Get("Location"))
	code := granted.Query().Get("code")
	if code == "" || granted.Query().Get("state") != "xyz" || granted.Query().Get("iss") != "https://crm.example.com" {
		t.Fatalf("granted = %v", granted)
	}

	exchange := func(code, verifier string) *webtest.Response {
		return client.Post("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback}, "client_id": {clientID}, "code_verifier": {verifier}, "resource": {"https://crm.example.com/mcp"}})
	}
	exchange(code, strings.Repeat("w", 50)).AssertBadRequest().AssertJSONPath("error", "invalid_grant")
	tokens := exchange(code, verifier).AssertOK().JSON[map[string]any]()
	exchange(code, verifier).AssertBadRequest()
	access, refreshToken := tokens["access_token"].(string), tokens["refresh_token"].(string)
	if tokens["scope"] != "crm:read" || tokens["expires_in"] != float64(3600) {
		t.Errorf("tokens = %v", tokens)
	}

	text, failed := toolText(t, mcpCall(t, client, access, "tools/call", map[string]any{"name": "pipeline_summary", "arguments": map[string]any{}}))
	if failed {
		t.Errorf("a connected app reads as the person: %s", text)
	}
	if _, failed := toolText(t, mcpCall(t, client, access, "tools/call", map[string]any{"name": "create_company", "arguments": map[string]any{"name": "Nope"}})); !failed {
		t.Error("a read-only connection cannot change anything")
	}

	refreshed := client.Post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {clientID}, "resource": {"https://crm.example.com/mcp"}}).AssertOK().JSON[map[string]any]()
	client.Post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {clientID}, "resource": {"https://crm.example.com/mcp"}}).AssertBadRequest()
	client.WithToken(access).PostJSON("/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"}).AssertUnauthorized()
	mcpCall(t, client, refreshed["access_token"].(string), "ping", map[string]any{})

	connection := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.APIToken, error) {
		return model.Query[models.APIToken]().WhereEq("workspace_id", workspace.ID).WhereNotNull("oauth_client_id").First(ctx)
	})
	if connection.Name != "Claude" || connection.UserID != owner.ID {
		t.Errorf("connection = %+v", connection)
	}
	client.ActingAs(&owner).From("/settings/access").Delete("/tokens/" + connection.ID.String()).AssertRedirect("/settings/access")
	client.Post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshed["refresh_token"].(string)}, "client_id": {clientID}, "resource": {"https://crm.example.com/mcp"}}).AssertBadRequest()
}

func oauthRequestID(response *webtest.Response) string {
	var id string
	response.AssertInertiaMatches(func(props *webtest.JSON) {
		props.Where("request_id", func(value string) bool {
			id = value
			return value != ""
		})
	})
	return id
}

func connectorToken(t *testing.T, client *laraveltest.Client, workspace models.Workspace, user models.User) (string, string, string) {
	t.Helper()

	connector := tests.Scoped(t, client, workspace, func(ctx context.Context) ([]string, error) {
		app := models.OAuthClient{ClientID: "mcp_" + user.ID.String(), Name: "Claude", RedirectURIs: "https://claude.ai/api/mcp/auth_callback"}
		if err := model.Create(ctx, &app); err != nil {
			return nil, err
		}
		plain, token := access.IssueToken(workspace.ID, user.ID, app.Name, models.AbilityWrite)
		refresh := "noria_rt_" + user.ID.String()
		expires, refreshExpires, hash := client.Now().Add(time.Hour), client.Now().Add(24*time.Hour), access.HashToken(refresh)
		token.ExpiresAt, token.RefreshExpiresAt, token.RefreshHash, token.OAuthClientID = &expires, &refreshExpires, &hash, &app.ID
		return []string{plain, refresh, app.ClientID}, model.Create(ctx, &token)
	})

	return connector[0], connector[1], connector[2]
}

func TestAConnectorGetsOnlyTheScopeAndResourceItAskedFor(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	callback, resource, elsewhere := "https://claude.ai/api/mcp/auth_callback", "https://crm.example.com/mcp", "https://elsewhere.example.com/mcp"
	clientID := client.PostJSON("/oauth/register", map[string]any{"redirect_uris": []string{callback}, "client_name": "Claude"}).
		AssertCreated().JSON[map[string]any]()["client_id"].(string)
	verifier := strings.Repeat("v", 50)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	for scope, write := range map[string]bool{"crm:read notcrm:write": false, "crm:read": false, "crm:read crm:write": true} {
		client.ActingAs(&owner).Get("/oauth/authorize?" + url.Values{
			"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {callback}, "scope": {scope},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {resource},
		}.Encode()).AssertInertia("oauth/Authorize").AssertInertiaMatches(func(props *webtest.JSON) { props.Equals("write", write) })
	}

	consent := func(scope string) url.Values {
		requestID := oauthRequestID(client.ActingAs(&owner).Get("/oauth/authorize?" + url.Values{
			"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {callback}, "scope": {scope},
			"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "resource": {resource},
		}.Encode()))
		response := client.ActingAs(&owner).WithoutRedirects().PostJSON("/oauth/authorize", map[string]any{
			"request_id": requestID, "scope": "crm:write", "resource": elsewhere, "redirect_uri": elsewhere,
			"workspace_id": workspace.ID.String(), "ability": "write", "allow": true,
		})
		location, _ := url.Parse(response.Header.Get("Location"))
		if location.Host != "claude.ai" {
			t.Fatalf("consent callback changed to %s", location)
		}
		return location.Query()
	}

	exchange := func(code, target string) *webtest.Response {
		return client.Post("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {callback},
			"client_id": {clientID}, "code_verifier": {verifier}, "resource": {target}})
	}
	readOnly := consent("crm:read").Get("code")
	exchange(readOnly, elsewhere).AssertBadRequest().AssertJSONPath("error", "invalid_target")
	reader := exchange(readOnly, "").AssertOK().JSON[map[string]any]()
	if reader["scope"] != "crm:read" {
		t.Errorf("a read-only request posted as write got %v", reader["scope"])
	}
	if _, failed := toolText(t, mcpCall(t, client, reader["access_token"].(string), "tools/call", map[string]any{"name": "create_company", "arguments": map[string]any{"name": "Nope"}})); !failed {
		t.Error("a read-only grant cannot change anything")
	}

	writer := exchange(consent("crm:read crm:write").Get("code"), resource).AssertOK().JSON[map[string]any]()
	if writer["scope"] != "crm:read crm:write" {
		t.Errorf("scope = %v", writer["scope"])
	}
	client.WithToken(writer["access_token"].(string)).GetJSON("/api/v1/me").AssertUnauthorized()
	mcpCall(t, client, writer["access_token"].(string), "ping", map[string]any{})

	refresh := func(token, target string) *webtest.Response {
		return client.Post("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {clientID}, "resource": {target}})
	}
	refresh(writer["refresh_token"].(string), elsewhere).AssertBadRequest().AssertJSONPath("error", "invalid_target")
	refreshed := refresh(writer["refresh_token"].(string), resource).AssertOK().JSON[map[string]any]()
	client.WithToken(refreshed["access_token"].(string)).GetJSON("/api/v1/me").AssertUnauthorized()
	omitted := refresh(refreshed["refresh_token"].(string), "").AssertOK().JSON[map[string]any]()
	mcpCall(t, client, omitted["access_token"].(string), "ping", map[string]any{})

	tests.Scoped(t, client, workspace, func(ctx context.Context) (sql.Result, error) {
		return db.Exec(ctx, "UPDATE memberships SET deleted_at = now() WHERE workspace_id = ? AND user_id = ?", workspace.ID, owner.ID)
	})
	refresh(omitted["refresh_token"].(string), resource).AssertBadRequest().AssertJSONPath("error", "invalid_grant")
}

func TestOAuthAcceptsClientHostedMetadataAndRejectsUnlistedCallbacks(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"APP_URL": "https://crm.example.com"}))
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")
	id := "https://connector.example.test/oauth/client.json"
	callback := "https://connector.example.test/callback"
	fake := httpclienttest.New(client)
	fake.Respond("connector.example.test/oauth/client.json", httpclienttest.JSON(map[string]any{
		"client_id": id, "client_name": "Example connector", "redirect_uris": []string{callback}, "token_endpoint_auth_method": "none",
	}))
	client.Get("/.well-known/oauth-authorization-server").AssertJSONPath("client_id_metadata_document_supported", true)
	query := url.Values{"response_type": {"code"}, "client_id": {id}, "redirect_uri": {callback},
		"code_challenge": {strings.Repeat("S", 43)}, "code_challenge_method": {"S256"}, "resource": {"https://crm.example.com/mcp"}}
	client.ActingAs(&owner).Get("/oauth/authorize?" + query.Encode()).AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("client.name", "Example connector").Equals("client.host", "connector.example.test")
	})
	query.Set("redirect_uri", "https://elsewhere.example.test/callback")
	client.ActingAs(&owner).Get("/oauth/authorize?" + query.Encode()).AssertPropMissing("client")
}
