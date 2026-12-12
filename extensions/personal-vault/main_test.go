package main

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestManifestAndHandshake(t *testing.T) {
	if err := wire.ValidateJSON("Manifest", manifest); err != nil {
		t.Fatal(err)
	}
	var spec wire.Manifest
	if err := json.Unmarshal(manifest, &spec); err != nil {
		t.Fatal(err)
	}
	if spec.ID != "personal-vault" || spec.Engines == nil || spec.Engines.ExtensionProtocol != 1 {
		t.Fatal("expected personal-vault with extension protocol 1")
	}
	if spec.Runtime == nil || spec.Runtime.Mode != "process" || spec.Runtime.RPC != "stdio" || !slices.Equal(spec.ActivationEvents, []string{"on_call"}) {
		t.Fatal("expected an on-demand local process speaking protocol 1 over stdio")
	}
	if spec.Permissions != nil || spec.Upgrade != nil {
		t.Fatal("the read-only compatibility release must omit permissions and upgrade")
	}
	if len(spec.Secrets) != 1 || spec.Secrets[0].Name != "vault_key" || spec.Secrets[0].Required || spec.Secrets[0].Hint != nil {
		t.Fatal("the setup page must work without a key and never show a hint")
	}
	if spec.Contributes == nil || len(spec.Contributes.UI) != 1 || spec.Contributes.UI[0].Placement != wire.PlacementNavPage || spec.Contributes.UI[0].ID != spec.ID {
		t.Fatal("expected a single navigation page")
	}
	init := exttest.Check(t, manifest, exttest.Serve(t, program()))
	if len(init.Contributes) != 1 || init.Contributes["ui"] == nil {
		t.Fatal("initialize must advertise only the navigation page")
	}
}

func TestSetupPage(t *testing.T) {
	key := strings.Repeat("aB", 32)
	const viewer = "dev_0123456789ab"
	for _, test := range []struct {
		name, key, locale string
		viewer            wire.ViewerDeviceID
		want              []string
		ready             bool
	}{
		{"not configured", "", "en", "", []string{"Settings", "32 random bytes", "separate backup", "L1", "L2", "L3"}, false},
		{"short", key[:62], "en", viewer, []string{"Invalid key", "64 hexadecimal digits"}, false},
		{"long", key + "aa", "en", viewer, []string{"Invalid key"}, false},
		{"not hex", key[:63] + "!", "zh-Hans", viewer, []string{"密钥格式不正确", "十六进制"}, false},
		{"no device", key, "en", "", []string{"Device not identified"}, false},
		{"invalid device", key, "zh-Hans", "dev_bad", []string{"无法确认当前设备"}, false},
		{"ready", key, "en-US", viewer, []string{"Key ready", "vault engine"}, true},
		{"ready in Chinese", key, "zh-Hans-CN", viewer, []string{"密钥已就绪", "资料库引擎"}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var dataDir string
			host := exttest.StartWith(t, manifest, exttest.Serve(t, program()), func(params *wire.InitializeParams) {
				dataDir = params.Extension.DataDir
				if test.key != "" {
					params.Secrets = map[string]string{"vault_key": test.key}
				}
			})
			params := wire.UIParams{Contribution: "personal-vault", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
				UIVersion: 6, Locale: test.locale, ViewerDeviceID: test.viewer}
			var view wire.View
			if err := host.Call("ui.render", params, &view); err != nil {
				t.Fatal(err)
			}
			if err := wire.CheckView(&view); err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Error("setup must leave the extension data directory empty")
			}
			raw, err := json.Marshal(view)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			if strings.Contains(body, key[:16]) || strings.Contains(body, viewer) || view.State != "" {
				t.Fatal("page disclosed key material, device identity or state")
			}
			for _, text := range test.want {
				if !strings.Contains(body, text) {
					t.Errorf("missing %q", text)
				}
			}
			ready := strings.Contains(body, "Key ready") || strings.Contains(body, "密钥已就绪")
			if ready != test.ready || strings.Contains(body, "VAULT-DEMO") != test.ready {
				t.Error("ready status and sample require a valid key format and viewing device")
			}
			actions := wire.Actions(&view)
			if len(actions) != 1 || actions[0].ID != "refresh" {
				t.Fatal("refresh must be the only action and appear exactly once")
			}
		})
	}
}

func TestRefreshUsesCurrentViewer(t *testing.T) {
	host := exttest.StartWith(t, manifest, exttest.Serve(t, program()), func(params *wire.InitializeParams) {
		params.Secrets = map[string]string{"vault_key": strings.Repeat("ef", 32)}
		params.Hub.Locale = "en"
	})
	params := wire.UIParams{Contribution: "personal-vault", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
		UIVersion: 6, Action: "refresh", ViewerDeviceID: "dev_0123456789ab"}
	var result wire.ActionResult
	if err := host.Call("ui.action", params, &result); err != nil {
		t.Fatal(err)
	}
	if result.View == nil || !slices.ContainsFunc(result.View.Sections, func(section wire.Section) bool {
		return slices.ContainsFunc(section.Items, func(item wire.Component) bool {
			return item.Type == "code" && strings.Contains(item.Text, "VAULT-DEMO")
		})
	}) {
		t.Fatal("missing synthetic code block")
	}
	params.ViewerDeviceID = ""
	params.State = `{"viewer_device_id":"dev_0123456789ab"}`
	params.Values = map[string]string{"viewer_device_id": "dev_0123456789ab"}
	var blocked json.RawMessage
	if err := host.Call("ui.action", params, &blocked); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(blocked), "Device not identified") || strings.Contains(string(blocked), "VAULT-DEMO") {
		t.Fatal("refresh trusted stale or client-supplied identity")
	}
	params.Action = "change_sensitivity"
	var rpcErr *ext.Error
	if err := host.Call("ui.action", params, nil); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid" {
		t.Fatalf("unsupported action: got %v, want invalid", err)
	}
}
