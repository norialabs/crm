mod support;

use app::actions::workspaces::hash_token;
use app::http::handlers::access::mcp_resource;
use app::models::{ApiToken, Deal, TokenAbility};
use base64::{Engine as _, engine::general_purpose::URL_SAFE_NO_PAD};
use laravel::http::client;
use laravel::model::create;
use laravel::testing::prelude::*;
use sha2::{Digest, Sha256};
use support::{deal, owner_with_workspace, reload};
use url::Url;

async fn issue_token(
    workspace: &app::models::Workspace,
    user: &app::models::User,
    ability: TokenAbility,
) -> laravel::Result<String> {
    let plain = format!("noria_{}", laravel::str::random(48));
    let prefix: String = plain.chars().take(10).collect();
    let token_hash = hash_token(&plain);
    reload(workspace, async || {
        create!(ApiToken {
            workspace_id: workspace.id,
            user_id: user.id,
            name: "Test MCP",
            prefix: prefix.as_str(),
            token_hash: token_hash.as_str(),
            ability,
        })
        .await
    })
    .await?;
    Ok(plain)
}

#[laravel::test]
async fn mcp_metadata_and_method_refusal(app: Application) -> laravel::Result<()> {
    let pr = app.get("/.well-known/oauth-protected-resource").await;
    pr.assert_ok();
    assert_eq!(pr.json()["resource"], mcp_resource());

    let pr_mcp = app.get("/.well-known/oauth-protected-resource/mcp").await;
    pr_mcp.assert_ok();

    let auth_server = app.get("/.well-known/oauth-authorization-server").await;
    auth_server.assert_ok();
    assert_eq!(auth_server.json()["code_challenge_methods_supported"][0], "S256");

    let get_mcp = app.get("/mcp").await;
    get_mcp.assert_status(405);
    get_mcp.assert_header("Allow", "POST");

    let unauth = app
        .post("/mcp")
        .json(json!({ "jsonrpc": "2.0", "id": 1, "method": "ping" }))
        .await;
    unauth.assert_status(401);
    assert!(unauth.header("www-authenticate").is_some());

    Ok(())
}

#[laravel::test]
async fn mcp_negotiates_and_filters_tools_by_ability(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let _existing = deal(&workspace, &owner, "Existing Deal", 50000, None).await?;

    let read_token = issue_token(&workspace, &owner, TokenAbility::Read).await?;
    let write_token = issue_token(&workspace, &owner, TokenAbility::Write).await?;

    let init = app
        .post("/mcp")
        .header("Authorization", format!("Bearer {read_token}"))
        .json(json!({
            "jsonrpc": "2.0",
            "id": 1,
            "method": "initialize",
            "params": { "protocolVersion": "2025-11-25" }
        }))
        .await;
    init.assert_ok();
    assert_eq!(init.json()["result"]["protocolVersion"], "2025-11-25");

    let read_list = app
        .post("/mcp")
        .header("Authorization", format!("Bearer {read_token}"))
        .json(json!({ "jsonrpc": "2.0", "id": 2, "method": "tools/list" }))
        .await;
    read_list.assert_ok();
    let read_body = read_list.json();
    let read_names: Vec<&str> = read_body["result"]["tools"]
        .as_array()
        .unwrap()
        .iter()
        .filter_map(|t| t["name"].as_str())
        .collect();
    assert!(read_names.contains(&"list_deals"));
    assert!(!read_names.contains(&"create_deal"));

    let blocked_write = app
        .post("/mcp")
        .header("Authorization", format!("Bearer {read_token}"))
        .json(json!({
            "jsonrpc": "2.0",
            "id": 3,
            "method": "tools/call",
            "params": { "name": "create_deal", "arguments": { "title": "Blocked" } }
        }))
        .await;
    blocked_write.assert_ok();
    assert_eq!(blocked_write.json()["result"]["isError"], true);

    let allowed_write = app
        .post("/mcp")
        .header("Authorization", format!("Bearer {write_token}"))
        .json(json!({
            "jsonrpc": "2.0",
            "id": 4,
            "method": "tools/call",
            "params": { "name": "create_deal", "arguments": { "title": "MCP Created Deal" } }
        }))
        .await;
    allowed_write.assert_ok();
    assert_eq!(allowed_write.json()["result"]["isError"], false);

    let deals = reload(&workspace, async || {
        Deal::query()
            .filter(Deal::workspace_id.eq(workspace.id) & Deal::title.eq("MCP Created Deal"))
            .count()
            .await
    })
    .await?;
    assert_eq!(deals, 1);

    Ok(())
}

#[laravel::test]
async fn oauth_pkce_flow_and_refresh_rotation(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;

    let reg = app
        .post("/oauth/register")
        .json(json!({
            "client_name": "Claude Desktop",
            "redirect_uris": ["http://localhost:8765/callback"]
        }))
        .await;
    reg.assert_status(201);
    let client_id = reg.json()["client_id"].as_str().unwrap().to_owned();

    let verifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk";
    let challenge = URL_SAFE_NO_PAD.encode(Sha256::digest(verifier.as_bytes()));
    let resource = mcp_resource();

    let auth_page = app
        .get(format!(
            "/oauth/authorize?response_type=code&client_id={}&redirect_uri={}&code_challenge={}&code_challenge_method=S256&state=xyz&scope=crm:read%20crm:write&resource={}",
            urlencoding(&client_id),
            urlencoding("http://localhost:8765/callback"),
            urlencoding(&challenge),
            urlencoding(&resource),
        ))
        .acting_as(&owner)
        .await;
    auth_page.assert_ok();
    let request_id = auth_page
        .assert_inertia()
        .component("oauth/Authorize")
        .prop("request_id")
        .and_then(|v| v.as_str())
        .unwrap()
        .to_owned();

    let consent = app
        .post("/oauth/authorize")
        .acting_as(&owner)
        .with_cookies_from(&auth_page)
        .json(json!({
            "request_id": request_id,
            "workspace_id": workspace.id,
            "ability": "write",
            "allow": true
        }))
        .await;
    consent.assert_redirect();
    let location = consent.header("location").expect("redirect location");
    let parsed = Url::parse(location).unwrap();
    let code = parsed
        .query_pairs()
        .find(|(k, _)| k == "code")
        .map(|(_, v)| v.into_owned())
        .expect("auth code");

    let token_res = app
        .post("/oauth/token")
        .header("content-type", "application/x-www-form-urlencoded")
        .body(format!(
            "grant_type=authorization_code&client_id={}&code={}&redirect_uri={}&code_verifier={}&resource={}",
            urlencoding(&client_id),
            urlencoding(&code),
            urlencoding("http://localhost:8765/callback"),
            urlencoding(verifier),
            urlencoding(&resource),
        ))
        .await;
    token_res.assert_ok();
    let access_token = token_res.json()["access_token"].as_str().unwrap().to_owned();
    let refresh_token = token_res.json()["refresh_token"].as_str().unwrap().to_owned();

    let ping = app
        .post("/mcp")
        .header("Authorization", format!("Bearer {access_token}"))
        .json(json!({ "jsonrpc": "2.0", "id": 1, "method": "ping" }))
        .await;
    ping.assert_ok();

    let rotated = app
        .post("/oauth/token")
        .header("content-type", "application/x-www-form-urlencoded")
        .body(format!(
            "grant_type=refresh_token&client_id={}&refresh_token={}&resource={}",
            urlencoding(&client_id),
            urlencoding(&refresh_token),
            urlencoding(&resource),
        ))
        .await;
    rotated.assert_ok();
    assert_ne!(rotated.json()["refresh_token"], refresh_token);

    let reused = app
        .post("/oauth/token")
        .header("content-type", "application/x-www-form-urlencoded")
        .body(format!(
            "grant_type=refresh_token&client_id={}&refresh_token={}&resource={}",
            urlencoding(&client_id),
            urlencoding(&refresh_token),
            urlencoding(&resource),
        ))
        .await;
    reused.assert_status(400);

    Ok(())
}

#[laravel::test]
async fn oauth_accepts_client_metadata_document_and_rejects_unlisted_redirect(app: Application) -> laravel::Result<()> {
    let client_url = "https://connector.example/oauth/client.json";
    let _http = client::fake().with(
        "https://connector.example/oauth/client.json",
        json!({
            "client_id": client_url,
            "client_name": "Remote Connector",
            "redirect_uris": ["https://connector.example/callback"],
            "token_endpoint_auth_method": "none"
        }),
    );

    let (owner, _) = owner_with_workspace("Acme").await?;
    let challenge = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk";
    let resource = mcp_resource();

    let ok = app
        .get(format!(
            "/oauth/authorize?response_type=code&client_id={}&redirect_uri={}&code_challenge={}&code_challenge_method=S256&resource={}",
            urlencoding(client_url),
            urlencoding("https://connector.example/callback"),
            urlencoding(challenge),
            urlencoding(&resource),
        ))
        .acting_as(&owner)
        .await;
    ok.assert_ok();
    ok.assert_inertia()
        .component("oauth/Authorize")
        .equals("client.name", "Remote Connector");

    let bad = app
        .get(format!(
            "/oauth/authorize?response_type=code&client_id={}&redirect_uri={}&code_challenge={}&code_challenge_method=S256&resource={}",
            urlencoding(client_url),
            urlencoding("https://evil.example/callback"),
            urlencoding(challenge),
            urlencoding(&resource),
        ))
        .acting_as(&owner)
        .await;
    bad.assert_ok();
    assert!(
        bad.assert_inertia()
            .component("oauth/Authorize")
            .prop("problem")
            .is_some_and(|v| v.is_string())
    );

    Ok(())
}

fn urlencoding(s: &str) -> String {
    url::form_urlencoded::byte_serialize(s.as_bytes()).collect()
}
