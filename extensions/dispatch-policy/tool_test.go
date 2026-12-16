package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/dispatch-policy/policy"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// TestToolNameContract pins the batch-6 name and its hub prefix/family.
func TestToolNameContract(t *testing.T) {
	if ToolName != "dispatchpolicy_decide" {
		t.Fatalf("tool name = %q", ToolName)
	}
	if !strings.HasPrefix(ToolName, "dispatchpolicy_") {
		t.Fatalf("tool name lacks id-derived prefix: %s", ToolName)
	}
	if strings.HasPrefix(ToolName, "dispatch_") {
		t.Fatalf("tool name must not use the reserved dispatch_ family: %s", ToolName)
	}
}

func callDecide(t *testing.T, args any) wire.MCPToolCallResult {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	params := wire.MCPToolCallParams{
		Contribution: ToolName,
		Args:         wire.MCPToolArguments(rawArgs),
	}
	rawParams, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	out, err := decideTool{}.call(context.Background(), rawParams)
	if err != nil {
		t.Fatalf("call returned error: %v", err)
	}
	result, ok := out.(wire.MCPToolCallResult)
	if !ok {
		t.Fatalf("result type %T", out)
	}
	return result
}

func TestCallReturnsSingleJSONText(t *testing.T) {
	args := map[string]any{
		"schema_version": 1,
		"action_key":     "k",
		"revision":       "r",
		"policy_version": "p",
		"phase":          "initial",
		"task_type":      "architecture",
		"signal":         "none",
		"locked":         false,
		"allowed_routes": []string{"neon_xhigh", "astra"},
	}
	result := callDecide(t, args)
	text := strings.TrimSpace(result.Text)
	if strings.ContainsAny(text, "\n") {
		t.Fatalf("decision text must be one JSON object without markdown/newlines: %q", text)
	}
	var resp policy.Response
	if err := json.Unmarshal([]byte(text), &resp); err != nil {
		t.Fatalf("text is not JSON: %v (%q)", err, text)
	}
	if resp.Action != policy.ActionRoute || resp.Route != policy.RouteNeonXHigh {
		t.Fatalf("unexpected response %+v", resp)
	}
	if resp.ActionKey != "k" || resp.Revision != "r" || resp.PolicyVersion != "p" {
		t.Fatalf("correlation not echoed: %+v", resp)
	}
}

func TestCallMalformedArgsFallsBackToKeep(t *testing.T) {
	// A corrupt outer envelope must still become a keep proposal.
	out, err := decideTool{}.call(context.Background(), json.RawMessage(`{not json`))
	if err != nil {
		t.Fatalf("malformed envelope must be a keep proposal, not an error: %v", err)
	}
	resp := decodeText(t, out)
	if resp.Action != policy.ActionKeep || resp.Reason != policy.ReasonBadRequestFallback {
		t.Fatalf("want bad_request keep, got %+v", resp)
	}

	// A valid envelope whose args body cannot decode also keeps.
	rawParams, _ := json.Marshal(wire.MCPToolCallParams{
		Contribution: ToolName,
		Args:         wire.MCPToolArguments(`{"schema_version":"not-an-int"}`),
	})
	out, err = decideTool{}.call(context.Background(), rawParams)
	if err != nil {
		t.Fatalf("malformed args must be a keep proposal, not an error: %v", err)
	}
	resp = decodeText(t, out)
	if resp.Action != policy.ActionKeep || resp.Reason != policy.ReasonBadRequestFallback {
		t.Fatalf("want bad_request keep, got %+v", resp)
	}
}

func TestCallWrongContributionIsNoContribution(t *testing.T) {
	rawParams, _ := json.Marshal(wire.MCPToolCallParams{Contribution: "dispatch_decide_old"})
	_, err := decideTool{}.call(context.Background(), rawParams)
	var coded *ext.Error
	if !asExtError(err, &coded) || coded.Code != wire.ErrorCodeNoContribution {
		t.Fatalf("want no_contribution coded error, got %v", err)
	}
}

func TestCallPreservesEchoOnPartialBadJSON(t *testing.T) {
	// Args that contain correlation fields but fail to fully decode because of
	// a wrong-typed field: echo what can be recovered and keep.
	args := `{"action_key":"ak-9","revision":"rev-9","policy_version":"pv-9","schema_version":"nope"}`
	rawParams, _ := json.Marshal(wire.MCPToolCallParams{
		Contribution: ToolName,
		Args:         wire.MCPToolArguments(args),
	})
	out, err := decideTool{}.call(context.Background(), rawParams)
	if err != nil {
		t.Fatal(err)
	}
	resp := decodeText(t, out)
	if resp.ActionKey != "ak-9" || resp.Revision != "rev-9" || resp.PolicyVersion != "pv-9" {
		t.Fatalf("correlation should be echoed from partial args: %+v", resp)
	}
	if resp.Reason != policy.ReasonBadRequestFallback {
		t.Fatalf("want bad_request fallback, got %+v", resp)
	}
}

// TestExttestMCPConformance runs the SDK's own protocol conformance against the
// packaged manifest: every declared read tool must answer mcp_tools.call.
func TestExttestMCPConformance(t *testing.T) {
	exttest.CheckMCPTools(t, manifest, exttest.Serve(t, program()))
}

func decodeText(t *testing.T, out any) policy.Response {
	t.Helper()
	result, ok := out.(wire.MCPToolCallResult)
	if !ok {
		t.Fatalf("result type %T", out)
	}
	var resp policy.Response
	if err := json.Unmarshal([]byte(result.Text), &resp); err != nil {
		t.Fatalf("decode %q: %v", result.Text, err)
	}
	return resp
}

func asExtError(err error, target **ext.Error) bool {
	for err != nil {
		if e, ok := err.(*ext.Error); ok {
			*target = e
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
