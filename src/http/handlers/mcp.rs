use laravel::axum::body::Bytes;
use laravel::context;
use laravel::http::{Json, NoContent, StatusCode};
use laravel::prelude::*;
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

use crate::models::TokenAbility;
use crate::tenancy::Tenant;
use crate::tools::{self, Effect};

const PROTOCOL_VERSIONS: &[&str] = &["2025-11-25", "2025-06-18", "2025-03-26"];

#[derive(Deserialize)]
struct RpcRequest {
    #[allow(dead_code)]
    jsonrpc: String,
    #[serde(default)]
    id: Option<Value>,
    method: String,
    #[serde(default)]
    params: Value,
}

#[derive(Serialize)]
struct RpcError {
    code: i32,
    message: String,
}

#[derive(Serialize)]
struct RpcResponse {
    jsonrpc: &'static str,
    id: Value,
    #[serde(skip_serializing_if = "Option::is_none")]
    result: Option<Value>,
    #[serde(skip_serializing_if = "Option::is_none")]
    error: Option<RpcError>,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct McpTool {
    name: &'static str,
    title: &'static str,
    description: &'static str,
    input_schema: Value,
    annotations: McpAnnotations,
}

#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
struct McpAnnotations {
    read_only_hint: bool,
    destructive_hint: bool,
    open_world_hint: bool,
}

pub async fn refuse() -> Response {
    Json(json!({ "message": "This MCP server answers POST requests only." }))
        .with_status(StatusCode::METHOD_NOT_ALLOWED)
        .with_header("Allow", "POST")
        .into_response()
}

pub async fn handle(body: Bytes) -> laravel::Result<Response> {
    let tenant = Tenant::current()?;
    let ability = context::get_hidden::<TokenAbility>("api_ability").unwrap_or(TokenAbility::Read);

    let trimmed = body.as_ref();
    let start = trimmed
        .iter()
        .position(|b| !b.is_ascii_whitespace())
        .unwrap_or(trimmed.len());
    let slice = &trimmed[start..];

    if slice.starts_with(b"[") {
        let Ok(batch) = serde_json::from_slice::<Vec<RpcRequest>>(slice) else {
            return Ok(rpc_failure(Value::Null, -32700, "The request is not valid JSON."));
        };
        let mut replies = Vec::new();
        for call in batch {
            if let Some(reply) = dispatch(&tenant, ability, call).await {
                replies.push(reply);
            }
        }
        if replies.is_empty() {
            return Ok(NoContent.with_status(StatusCode::ACCEPTED).into_response());
        }
        return Ok(Json(replies).into_response());
    }

    let Ok(call) = serde_json::from_slice::<RpcRequest>(slice) else {
        return Ok(rpc_failure(Value::Null, -32700, "The request is not valid JSON."));
    };

    match dispatch(&tenant, ability, call).await {
        Some(reply) => Ok(Json(reply).into_response()),
        None => Ok(NoContent.with_status(StatusCode::ACCEPTED).into_response()),
    }
}

async fn dispatch(tenant: &Tenant, ability: TokenAbility, call: RpcRequest) -> Option<RpcResponse> {
    let notification = matches!(&call.id, None | Some(Value::Null));
    let id = call.id.unwrap_or(Value::Null);
    let mut reply = RpcResponse {
        jsonrpc: "2.0",
        id,
        result: None,
        error: None,
    };

    match call.method.as_str() {
        "initialize" => {
            let requested = call.params.get("protocolVersion").and_then(Value::as_str).unwrap_or("");
            let version = if PROTOCOL_VERSIONS.contains(&requested) {
                requested
            } else {
                PROTOCOL_VERSIONS[0]
            };
            let app_name = laravel::config().app.name.clone();
            reply.result = Some(json!({
                "protocolVersion": version,
                "capabilities": { "tools": { "listChanged": false } },
                "serverInfo": {
                    "name": "noria-crm",
                    "title": app_name,
                    "version": "1.0.0"
                },
                "instructions": format!(
                    "Tools for the {} workspace in Noria CRM. Amounts are in {}. Search before creating records, to avoid duplicates. \
                     Record links in results are paths under the CRM's address.",
                    tenant.name, tenant.currency
                ),
            }));
        }
        "ping" => {
            reply.result = Some(json!({}));
        }
        "tools/list" => {
            reply.result = Some(json!({ "tools": catalog(tenant, ability) }));
        }
        "tools/call" => {
            let Some(name) = call.params.get("name").and_then(Value::as_str) else {
                reply.error = Some(RpcError {
                    code: -32602,
                    message: "Send the tool's name and arguments.".to_owned(),
                });
                return (!notification).then_some(reply);
            };
            let arguments = call.params.get("arguments").cloned().unwrap_or_else(|| json!({}));
            reply.result = Some(run_tool(tenant, ability, name, arguments).await);
        }
        other => {
            if other.starts_with("notifications/") {
                return None;
            }
            reply.error = Some(RpcError {
                code: -32601,
                message: format!("Unknown method {other}"),
            });
        }
    }

    (!notification).then_some(reply)
}

fn catalog(tenant: &Tenant, ability: TokenAbility) -> Vec<McpTool> {
    tools::catalog(tenant)
        .into_iter()
        .filter(|entry| !entry.writes() || ability == TokenAbility::Write)
        .map(|entry| {
            let writes = entry.writes();
            let open_world = entry.effect == Effect::External;
            McpTool {
                name: entry.name,
                title: entry.title,
                description: entry.description,
                input_schema: entry.input_schema,
                annotations: McpAnnotations {
                    read_only_hint: !writes,
                    destructive_hint: false,
                    open_world_hint: open_world,
                },
            }
        })
        .collect()
}

async fn run_tool(tenant: &Tenant, ability: TokenAbility, name: &str, arguments: Value) -> Value {
    let Some(entry) = tools::find(tenant, name) else {
        return failed(&format!("There is no tool called {name}."));
    };
    if entry.writes() && ability != TokenAbility::Write {
        return failed("This token can only read. Create a read and write token to make changes.");
    }
    match Box::pin(tools::run(tenant, name, arguments)).await {
        Ok(value) => match serde_json::to_string(&value) {
            Ok(encoded) => json!({
                "content": [{ "type": "text", "text": encoded }],
                "isError": false
            }),
            Err(err) => failed(&err.to_string()),
        },
        Err(err) => failed(&err),
    }
}

fn failed(message: &str) -> Value {
    json!({
        "content": [{ "type": "text", "text": message }],
        "isError": true
    })
}

fn rpc_failure(id: Value, code: i32, message: &str) -> Response {
    Json(RpcResponse {
        jsonrpc: "2.0",
        id,
        result: None,
        error: Some(RpcError {
            code,
            message: message.to_owned(),
        }),
    })
    .with_status(StatusCode::BAD_REQUEST)
    .into_response()
}
