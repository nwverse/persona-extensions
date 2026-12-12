package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/personal-vault/internal/store"
	"github.com/nwverse/persona-extensions/extensions/personal-vault/internal/vault"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func assertValidView(t *testing.T, v *wire.View, forbidden ...string) string {
	t.Helper()
	if err := wire.CheckView(v); err != nil {
		raw, _ := json.MarshalIndent(v, "", "  ")
		t.Fatalf("wire.CheckView failed: %v\nview:\n%s", err, raw)
	}
	seen := make(map[string]bool)
	for _, a := range wire.Actions(v) {
		if a == nil || a.ID == "" {
			t.Fatalf("found empty action in view %q", v.Title)
		}
		if seen[a.ID] {
			t.Fatalf("duplicate action ID %q in view %q", a.ID, v.Title)
		}
		seen[a.ID] = true
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, secret := range forbidden {
		if secret != "" && strings.Contains(body, secret) {
			t.Fatalf("view %q leaked forbidden string %q", v.Title, secret)
		}
	}
	return body
}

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
		t.Fatal("the 0.1.0 release manifest must omit permissions and upgrade")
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

func TestFailClosedMissingInvalidWrongAndCorruptedVault(t *testing.T) {
	validKey := strings.Repeat("aB", 32)
	wrongKey := strings.Repeat("cD", 32)
	const viewer = wire.ViewerDeviceID("dev_0123456789ab")

	// 1. Missing or invalid key with empty data dir leaves dataDir completely empty.
	for _, tc := range []struct {
		name   string
		key    string
		locale string
		want   []string
	}{
		{"missing en", "", "en", []string{"Settings", "32 random bytes", "independent backup", "L1", "L2", "L3"}},
		{"missing zh", "", "zh-Hans", []string{"本地加密密钥", "openssl rand -hex 32", "独立备份"}},
		{"short key", validKey[:62], "en", []string{"Invalid key", "64 hexadecimal digits"}},
		{"long key", validKey + "aa", "en", []string{"Invalid key"}},
		{"non-hex key", validKey[:63] + "!", "zh-Hans", []string{"密钥格式不正确", "十六进制"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var dataDir string
			host := exttest.StartWith(t, manifest, exttest.Serve(t, program()), func(params *wire.InitializeParams) {
				dataDir = params.Extension.DataDir
				if tc.key != "" {
					params.Secrets = map[string]string{"vault_key": tc.key}
				}
			})
			params := wire.UIParams{
				Contribution: "personal-vault", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
				UIVersion: 6, Locale: tc.locale, ViewerDeviceID: viewer,
			}
			var view wire.View
			if err := host.Call("ui.render", params, &view); err != nil {
				t.Fatal(err)
			}
			body := assertValidView(t, &view, validKey[:16], string(viewer))
			if view.State != "" {
				t.Fatalf("blocked view must not emit state, got %q", view.State)
			}
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("missing %q in view body", w)
				}
			}
			entries, err := os.ReadDir(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("blocked setup must leave dataDir empty, found %d entries", len(entries))
			}
			actions := wire.Actions(&view)
			if len(actions) != 1 || actions[0].ID != "refresh" {
				t.Fatalf("expected only refresh action, got %+v", actions)
			}
			// Mutating action must be rejected when blocked.
			params.Action = "save_subject"
			var rpcErr *ext.Error
			if err := host.Call("ui.action", params, nil); !errors.As(err, &rpcErr) || rpcErr.Code != "invalid" {
				t.Fatalf("blocked mutation: got %v, want invalid", err)
			}
		})
	}

	// 2. Existing vault.pv must NEVER be overwritten when key is missing, malformed, wrong, or file is corrupted/unsupported.
	seedVault := func(t *testing.T, dir string) []byte {
		t.Helper()
		st, err := store.Open(dir, validKey)
		if err != nil {
			t.Fatal(err)
		}
		svc := vault.NewService(st)
		if _, err := svc.Save(vault.ActorOwnerUI, 0, vault.Change{
			Subject: &vault.Subject{ID: "self", Kind: vault.Person, Title: "Sample User"},
		}); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "vault.pv"))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	for _, tc := range []struct {
		name   string
		key    string
		mutate func([]byte) []byte
		locale string
		want   []string
	}{
		{
			name:   "existing vault missing key",
			key:    "",
			locale: "zh-Hans",
			want:   []string{"资料库已锁定", "vault.pv", "绝不会静默新建"},
		},
		{
			name:   "existing vault invalid key format",
			key:    "not-hex",
			locale: "en",
			want:   []string{"Invalid key format", "not modified"},
		},
		{
			name:   "existing vault wrong key",
			key:    wrongKey,
			locale: "en",
			want:   []string{"Cannot unlock vault", "left the existing file intact"},
		},
		{
			name:   "tampered ciphertext",
			key:    validKey,
			mutate: func(b []byte) []byte { c := bytes.Clone(b); c[len(c)-1] ^= 0xff; return c },
			locale: "zh-Hans",
			want:   []string{"无法解锁资料库", "保留现有文件"},
		},
		{
			name:   "unsupported format version",
			key:    validKey,
			mutate: func(b []byte) []byte { c := bytes.Clone(b); c[7] = 99; return c },
			locale: "en",
			want:   []string{"Unsupported vault format", "untouched"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var expectedBytes []byte
			var vaultPath string
			host := exttest.StartWith(t, manifest, exttest.Serve(t, program()), func(params *wire.InitializeParams) {
				expectedBytes = seedVault(t, params.Extension.DataDir)
				vaultPath = filepath.Join(params.Extension.DataDir, "vault.pv")
				if tc.mutate != nil {
					expectedBytes = tc.mutate(expectedBytes)
					if err := os.WriteFile(vaultPath, expectedBytes, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				if tc.key != "" {
					params.Secrets = map[string]string{"vault_key": tc.key}
				}
			})
			params := wire.UIParams{
				Contribution: "personal-vault", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
				UIVersion: 6, Locale: tc.locale, ViewerDeviceID: viewer,
			}
			var view wire.View
			if err := host.Call("ui.render", params, &view); err != nil {
				t.Fatal(err)
			}
			body := assertValidView(t, &view, validKey[:16], wrongKey[:16], string(viewer), "Sample User")
			for _, w := range tc.want {
				if !strings.Contains(body, w) {
					t.Errorf("missing %q in body", w)
				}
			}
			// Refresh must also keep the file untouched.
			params.Action = "refresh"
			var res wire.ActionResult
			if err := host.Call("ui.action", params, &res); err != nil {
				t.Fatal(err)
			}
			assertValidView(t, res.View, validKey[:16], wrongKey[:16], string(viewer))
			afterBytes, err := os.ReadFile(vaultPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(afterBytes, expectedBytes) {
				t.Fatal("fail-closed path modified or overwrote vault.pv")
			}
		})
	}
}
