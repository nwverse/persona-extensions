package hubconn

// conformance_test.go holds the E2-E4 hub program to the extension protocol with the SDK's connector
// conformance helper (sdk/go/exttest.CheckConnectors): the handshake, snake_case keys, the connector.status
// schema, the no-contribution rule and the unknown-method boundary. E4 implements tools.list/tools.call and
// catalog.list/catalog.call; the parity replays in tools_test.go and catalog_test.go pin the answers to the
// built-in goldens.
//
// CheckConnectors drives every method a declared capability implies and runs the SDK's snake_case key lint over
// each answer. The synced SDK at sdk/VERSION (persona 6e581a463e) still recurses into tools.list's input_schema,
// where the parity schemas carry standard JSON-Schema keywords such as "additionalProperties" (the built-in's
// rendered list at S carries them too, and the wire JSON Schema accepts them). The canonical fix treats
// ConnectorTool.input_schema as an opaque JSON document in the exttest lint (nwverse/persona#22994); it reaches
// this repository through the planned T13402-19 SDK sync (scripts/gen/sync-sdk.sh) with an updated sdk/VERSION.
// Until that sync lands, CheckConnectors runs against a manifest trimmed of the "tools" capability (the tools
// methods are still served and tested through the real Handle), and the tools.list wire shape is held to
// wire.ValidateResult directly below and replayed field-for-field in tools_test.go. After the sync, the full
// authored manifest runs through CheckConnectors unchanged (the round-1 full-manifest test form is in commit
// 0a800fc5 and is restored with the sync). TestProtocolCheckFullManifest runs the base protocol check with the
// authored full-capability manifest and TestManifestDeclaresTheE2Connector pins every declared capability.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/imessage/internal/imessagewire"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func readPackageManifest(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "persona-extension.json"))
	if err != nil {
		t.Fatalf("read persona-extension.json: %v", err)
	}
	return b
}

// trimConnectorCapabilities returns a copy of the manifest whose sole connector declares only the given
// capabilities, so the SDK harness drives exactly the surface under test.
func trimConnectorCapabilities(t *testing.T, manifest []byte, caps ...string) []byte {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	contributes := m["contributes"].(map[string]any)
	connectors := contributes["connectors"].([]any)
	first := connectors[0].(map[string]any)
	raw, _ := json.Marshal(caps)
	var kept []string
	if err := json.Unmarshal(raw, &kept); err != nil {
		t.Fatal(err)
	}
	first["capabilities"] = kept
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func conformanceConn(t *testing.T) *Conn {
	t.Helper()
	return New(Config{
		Machine: testMacID,
		Name:    testName(),
		Now:     fixedClock(),
		Nodes: func(_ context.Context, _ string, _ string, _ any, out any) error {
			return json.Unmarshal([]byte(`{"connectors":[{"id":"imessage","status":"ok","via":"launchd"}]}`), out)
		},
	})
}

func connectorProgram(c *Conn, manifest []byte) ext.Program {
	return ext.Program{
		ID:       imessagewire.ID,
		Version:  "1.0.0",
		Manifest: manifest,
		Namespaces: map[string]ext.Handler{
			ext.ConnectorNamespace: c.Handle,
		},
	}
}

// TestCheckConnectorsDeclaredMethods runs the SDK connector conformance harness against the real Handle for the
// capabilities the synced SDK's lint handles (status, catalog, inbox, archive, machines). The E4 tools.list answer
// is validated against the wire schema directly and replayed in tools_test.go; the opaque-input_schema lint fix
// (nwverse/persona#22994, arriving via the T13402-19 SDK sync) lets the declared "tools" capability join this
// harness run with the authored manifest unchanged. The catalog answer is schema-validated by the harness and
// again here.
func TestCheckConnectorsDeclaredMethods(t *testing.T) {
	realManifest := readPackageManifest(t)
	manifest := trimConnectorCapabilities(t, realManifest,
		wire.ConnectorCapabilityStatus, wire.ConnectorCapabilityCatalog,
		wire.ConnectorCapabilityInbox, wire.ConnectorCapabilityArchive, wire.ConnectorCapabilityMachines)

	c := conformanceConn(t)
	c.Check(context.Background())
	h := exttest.CheckConnectors(t, manifest, exttest.Serve(t, connectorProgram(c, manifest)))

	// The harness decoded and schema-validated status itself; assert the words the parity golden pins.
	var st wire.ConnectorStatus
	if err := h.Call("connector.status", wire.ConnectorParams{Contribution: imessagewire.ID}, &st); err != nil {
		t.Fatalf("connector.status: %v", err)
	}
	if st.State != wire.ConnectorStateOk {
		t.Fatalf("status state = %q, want ok", st.State)
	}
	if st.Account != testMacName || st.Via != testMacName+" 上的「信息」" {
		t.Fatalf("status display = account %q via %q", st.Account, st.Via)
	}

	// The hub's machine-connected event is accepted and routes to the picked Mac.
	if err := h.Call("connector.machines.online", wire.ConnectorMachineParams{
		Contribution: imessagewire.ID,
		Machine:      testMacID,
	}, nil); err != nil {
		t.Fatalf("connector.machines.online: %v", err)
	}
	if len(c.poke) != 1 {
		t.Fatalf("machines.online did not poke the loop: poke len %d", len(c.poke))
	}

	// E4 catalog: one source with the three short read tools plus inbox_things, all read-only.
	var catalog wire.ConnectorCatalog
	if err := h.Call("connector.catalog.list", wire.ConnectorParams{Contribution: imessagewire.ID}, &catalog); err != nil {
		t.Fatalf("connector.catalog.list: %v", err)
	}
	if err := wire.CheckConnectorCatalog(catalog); err != nil {
		t.Fatalf("catalog schema: %v", err)
	}
	if len(catalog.Sources) != 1 {
		t.Fatalf("catalog sources = %d, want 1", len(catalog.Sources))
	}
	var catalogNames []string
	for _, tool := range catalog.Sources[0].Tools {
		catalogNames = append(catalogNames, tool.Name)
		if !tool.ReadOnly {
			t.Errorf("catalog tool %q not read_only", tool.Name)
		}
	}
	if got, want := strings.Join(catalogNames, ","), "chats,read,search,inbox_things"; got != want {
		t.Errorf("catalog tools = %q, want %q", got, want)
	}

	// E4 tools.list through the real Handle, held to the wire result schema (the exttest snake_keys lint cannot
	// traverse the JSON Schema keywords the parity tool schemas carry).
	toolsRes, err := c.Handle(context.Background(), "tools.list", json.RawMessage(`{"contribution":"imessage"}`))
	if err != nil {
		t.Fatalf("Handle tools.list: %v", err)
	}
	toolsRaw, err := json.Marshal(toolsRes)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.ValidateResult("connector.tools.list", toolsRaw); err != nil {
		t.Fatalf("tools.list wire schema: %v", err)
	}
	var tools wire.ConnectorTools
	if err := json.Unmarshal(toolsRaw, &tools); err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 3 {
		t.Fatalf("tools.list = %d tools, want 3", len(tools.Tools))
	}
	var toolNames []string
	for _, tool := range tools.Tools {
		toolNames = append(toolNames, tool.Name)
	}
	if got, want := strings.Join(toolNames, ","), "imessage_chats,imessage_read,imessage_search"; got != want {
		t.Errorf("tools names = %q, want %q", got, want)
	}

	// A method outside the connector protocol stays unknown_method with the full connector name in the message.
	err = h.Call("connector.nope", wire.ConnectorParams{Contribution: imessagewire.ID}, nil)
	var coded *ext.Error
	if !asExtError(err, &coded) || coded.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("connector.nope = %v, want unknown_method", err)
	}
}

// TestProtocolCheckFullManifest runs the SDK's base protocol check with the authored (full-capability) manifest, so
// the shipped manifest itself is held to the handshake and contribution rules even though its later methods arrive
// in E3/E4.
func TestProtocolCheckFullManifest(t *testing.T) {
	manifest := readPackageManifest(t)
	c := conformanceConn(t)
	exttest.Check(t, manifest, exttest.Serve(t, connectorProgram(c, manifest)))
}

// TestManifestDeclaresTheE2Connector pins the manifest additions the E2 step requires.
func TestManifestDeclaresTheE2Connector(t *testing.T) {
	var m struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Runtime struct {
			Command map[string]string `json:"command"`
		} `json:"runtime"`
		Permissions struct {
			Hub []string `json:"hub"`
		} `json:"permissions"`
		Contributes struct {
			Connectors []struct {
				ID           string   `json:"id"`
				Name         string   `json:"name"`
				Capabilities []string `json:"capabilities"`
				Kinds        []string `json:"kinds"`
			} `json:"connectors"`
		} `json:"contributes"`
		Node struct {
			Command  map[string]string `json:"command"`
			Args     []string          `json:"args"`
			Machines string            `json:"machines"`
		} `json:"node"`
	}
	if err := json.Unmarshal(readPackageManifest(t), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != imessagewire.ID || m.Version != "1.0.0" {
		t.Fatalf("id/version = %q %q", m.ID, m.Version)
	}
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"} {
		want := "bin/imessage-" + platform
		if got := m.Runtime.Command[platform]; got != want {
			t.Errorf("runtime.command[%q] = %q, want %q", platform, got, want)
		}
	}
	if !contains(m.Permissions.Hub, "machines.read") {
		t.Errorf("permissions.hub = %v, want machines.read", m.Permissions.Hub)
	}
	if len(m.Contributes.Connectors) != 1 {
		t.Fatalf("connectors = %d, want 1", len(m.Contributes.Connectors))
	}
	c := m.Contributes.Connectors[0]
	if c.ID != imessagewire.ID || c.Name != "信息" {
		t.Errorf("connector id/name = %q/%q", c.ID, c.Name)
	}
	wantCaps := []string{"status", "tools", "events", "inbox", "archive", "machines", "catalog"}
	if !equalStrings(c.Capabilities, wantCaps) {
		t.Errorf("capabilities = %v, want %v", c.Capabilities, wantCaps)
	}
	if !equalStrings(c.Kinds, []string{"dm", "group"}) {
		t.Errorf("kinds = %v, want [dm group]", c.Kinds)
	}
	// The darwin runtime commands are the same binaries the node command runs with ["node"].
	for _, arch := range []string{"amd64", "arm64"} {
		platform := "darwin-" + arch
		if m.Node.Command[platform] != m.Runtime.Command[platform] {
			t.Errorf("node.command[%s] = %q != runtime %q", platform, m.Node.Command[platform], m.Runtime.Command[platform])
		}
	}
	if !equalStrings(m.Node.Args, []string{"node"}) || m.Node.Machines != "machines" {
		t.Errorf("node args/machines = %v/%q", m.Node.Args, m.Node.Machines)
	}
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

func contains(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
