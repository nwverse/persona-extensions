package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	ToolSearch = "codemode_search"
	ToolExec   = "codemode_exec"

	maxRequestBytes = 256 * 1024
)

type codeModeTools struct {
	backend HubBackend
}

func (t *codeModeTools) call(ctx context.Context, raw json.RawMessage) (any, error) {
	var params wire.MCPToolCallParams
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &ext.Error{Code: "invalid_params", Message: "invalid mcp_tools.call params: " + err.Error()}
	}
	if len(params.Args) > maxRequestBytes {
		return nil, &ext.Error{Code: "invalid_params", Message: fmt.Sprintf("arguments exceed %d bytes", maxRequestBytes)}
	}

	switch string(params.Contribution) {
	case ToolSearch:
		return t.handleSearch(params.Args)
	case ToolExec:
		return t.handleExec(ctx, params.Args)
	default:
		return nil, &ext.Error{Code: wire.ErrorCodeNoContribution, Message: "unknown code-mode tool: " + string(params.Contribution)}
	}
}

func (t *codeModeTools) handleSearch(raw wire.MCPToolArguments) (wire.MCPToolCallResult, error) {
	var req SearchRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return wire.MCPToolCallResult{}, &ext.Error{Code: "invalid_params", Message: "invalid codemode_search args: " + err.Error()}
		}
	}
	resp := searchCatalog(req)
	b, err := json.Marshal(resp)
	if err != nil {
		return wire.MCPToolCallResult{}, err
	}
	return wire.MCPToolCallResult{Text: string(b)}, nil
}

func (t *codeModeTools) handleExec(ctx context.Context, raw wire.MCPToolArguments) (wire.MCPToolCallResult, error) {
	var req ExecRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return wire.MCPToolCallResult{}, &ext.Error{Code: "invalid_params", Message: "invalid codemode_exec args: " + err.Error()}
		}
	}
	out, err := executeSandbox(ctx, t.backend, req)
	if err != nil {
		return wire.MCPToolCallResult{}, err
	}
	return wire.MCPToolCallResult{Text: string(out)}, nil
}
