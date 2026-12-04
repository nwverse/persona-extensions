package hubconn

// conformance_test.go holds the E2 hub program to the extension protocol with the SDK's connector conformance
// helper (sdk/go/exttest.CheckConnectors): the handshake, snake_case keys, the connector.status schema, the
// no-contribution rule and the unknown-method boundary.
//
// The authored manifest already declares the full E2-E4 capability set (status tools events inbox archive machines
// catalog), but this slice implements only status (and the hub->program machines.online event); tools/inbox/archive/
// catalog answer unknown_method until E3/E4. CheckConnectors calls every method a declared capability implies and
// fails on unknown_method, so the conformance run uses a copy of the real manifest trimmed to the status capability
// this slice serves; TestManifestDeclaresTheE2Connector pins the full authored manifest separately. E3/E4 extend the
// handler and remove the trim as their methods land.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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

// trimConnectorCapabilities returns a copy of the manifest whose sole connector declares only the capabilities the
// E2 handler answers through the checked protocol surface.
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

// TestCheckConnectorsStatus runs the SDK connector conformance harness against the real Handle with a healthy Mac.
func TestCheckConnectorsStatus(t *testing.T) {
	realManifest := readPackageManifest(t)
	manifest := trimConnectorCapabilities(t, realManifest, wire.ConnectorCapabilityStatus)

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

	// E3/E4 methods stay unknown_method in this slice, with the full connector name in the message.
	err := h.Call("connector.catalog.list", wire.ConnectorParams{Contribution: imessagewire.ID}, nil)
	var coded *ext.Error
	if !asExtError(err, &coded) || coded.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("connector.catalog.list = %v, want unknown_method", err)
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
