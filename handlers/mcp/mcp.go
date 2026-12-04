package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/web"

	"app/handlers/api"
	"app/models"
	"app/tenancy"
	"app/tools"
)

var protocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func Refuse(r *web.Request) *web.Response {
	return web.JSON(map[string]string{"message": "This MCP server answers POST requests only."}).
		WithStatus(http.StatusMethodNotAllowed).WithHeader("Allow", "POST")
}

func Handle(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	token, _ := api.Token(r)

	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return rpcFailure(nil, -32700, "The request body could not be read.")
	}
	body = bytes.TrimSpace(body)

	if len(body) > 0 && body[0] == '[' {
		var batch []request
		if err := json.Unmarshal(body, &batch); err != nil {
			return rpcFailure(nil, -32700, "The request is not valid JSON.")
		}
		var replies []response
		for _, call := range batch {
			if reply, ok := dispatch(r, tenant, token, call); ok {
				replies = append(replies, reply)
			}
		}
		if len(replies) == 0 {
			return web.NoContent().WithStatus(http.StatusAccepted)
		}
		return web.JSON(replies)
	}

	var call request
	if err := json.Unmarshal(body, &call); err != nil {
		return rpcFailure(nil, -32700, "The request is not valid JSON.")
	}

	reply, ok := dispatch(r, tenant, token, call)
	if !ok {
		return web.NoContent().WithStatus(http.StatusAccepted)
	}

	return web.JSON(reply)
}

func dispatch(ctx context.Context, tenant tenancy.Tenant, token models.APIToken, call request) (response, bool) {
	notification := len(call.ID) == 0 || string(call.ID) == "null"
	reply := response{JSONRPC: "2.0", ID: call.ID}

	switch call.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(call.Params, &params)
		version := protocolVersions[0]
		if slices.Contains(protocolVersions, params.ProtocolVersion) {
			version = params.ProtocolVersion
		}
		reply.Result = map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": "noria-crm", "title": config.From(ctx).App.Name, "version": "1.0.0"},
			"instructions": fmt.Sprintf("Tools for the %s workspace in Noria CRM. Amounts are in %s. Search before creating records, to avoid duplicates. "+
				"Record links in results are paths under the CRM's address.", tenant.Name, tenant.Currency),
		}
	case "ping":
		reply.Result = map[string]any{}
	case "tools/list":
		reply.Result = map[string]any{"tools": catalog(tenant, token.Ability)}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(call.Params, &params); err != nil {
			reply.Error = &rpcError{Code: -32602, Message: "Send the tool's name and arguments."}
			break
		}
		reply.Result = run(ctx, tenant, token, params.Name, params.Arguments)
	default:
		if strings.HasPrefix(call.Method, "notifications/") {
			return reply, false
		}
		reply.Error = &rpcError{Code: -32601, Message: "Unknown method " + call.Method}
	}

	return reply, !notification
}

type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations"`
}

func catalog(tenant tenancy.Tenant, ability models.TokenAbility) []tool {
	available := tools.Catalog(tenant)
	listed := make([]tool, 0, len(available))
	for _, entry := range available {
		if entry.Writes() && ability != models.AbilityWrite {
			continue
		}
		listed = append(listed, tool{
			Name: entry.Name, Title: entry.Title, Description: entry.Description, InputSchema: entry.InputSchema,
			Annotations: map[string]any{"readOnlyHint": !entry.Writes(), "destructiveHint": false, "openWorldHint": entry.Effect == tools.External},
		})
	}

	return listed
}

func run(ctx context.Context, tenant tenancy.Tenant, token models.APIToken, name string, arguments json.RawMessage) map[string]any {
	entry, ok := tools.Find(tenant, name)
	if !ok {
		return failed("There is no tool called " + name + ".")
	}
	if entry.Writes() && token.Ability != models.AbilityWrite {
		return failed("This token can only read. Create a read and write token to make changes.")
	}

	value, err := tools.Run(ctx, tenant, name, arguments)
	if err != nil {
		return failed(tools.Describe(err))
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return failed(err.Error())
	}

	return map[string]any{"content": []map[string]string{{"type": "text", "text": string(encoded)}}, "isError": false}
}

func failed(message string) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": message}}, "isError": true}
}

func rpcFailure(id json.RawMessage, code int, message string) *web.Response {
	return web.JSON(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}).WithStatus(http.StatusBadRequest)
}
