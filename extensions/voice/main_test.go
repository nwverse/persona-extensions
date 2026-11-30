package main

import (
	"encoding/json"
	"io"
	"log"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/voice/internal/voice"
	"github.com/nwverse/persona/sdk/go/exttest"
)

// schema is the part of a JSON Schema the settings form uses.
type schema struct {
	Type       string                `json:"type"`
	Format     string                `json:"format"`
	Default    any                   `json:"default"`
	Pattern    string                `json:"pattern"`
	Enum       []any                 `json:"enum"`
	Minimum    *float64              `json:"minimum"`
	Maximum    *float64              `json:"maximum"`
	MaxLength  *int                  `json:"maxLength"`
	Unique     bool                  `json:"uniqueItems"`
	Required   json.RawMessage       `json:"required"`
	OneOf      []struct{ Const any } `json:"oneOf"`
	Items      *schema               `json:"items"`
	Properties map[string]*schema    `json:"properties"`
}

func readSchema(t *testing.T, raw []byte) *schema {
	t.Helper()
	var s schema
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return &s
}

func consts(s *schema) []any {
	var out []any
	for _, o := range s.OneOf {
		out = append(out, o.Const)
	}
	return out
}

func authorManifestOf(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The package's settings are the built-in voice extension's (a frozen copy of the hub's voiceConfigSchema at the
// persona revision port.json names, its TTS fields in English, testdata/builtin-config.schema.json): every key of
// it and no other, the same types, choices, defaults, patterns and bounds. A hub that rolls the package back to its
// built-in checks the saved settings against the built-in's form (CheckSaved), and a handoff keeps the built-in's
// saved settings as they are, so neither side may have a key the other lacks. The only addition is "format": "uri"
// on url and tts_url, which permissions.network's config: entries need (extension.Parse refuses them otherwise);
// every address either pattern allows is a URI with a host. No setting is required: CheckSaved would refuse an old row
// without it. Keep the copy frozen until the built-in is retired.
func TestConfigWithinBuiltinSchema(t *testing.T) {
	frozen, err := os.ReadFile("testdata/builtin-config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	builtin := readSchema(t, frozen)
	pkg := readSchema(t, authorManifestOf(t)["configuration"])
	if len(pkg.Required) > 0 {
		t.Errorf("configuration.required %s: no setting is required", pkg.Required)
	}
	var keys, builtinKeys []string
	for k := range pkg.Properties {
		keys = append(keys, k)
	}
	for k := range builtin.Properties {
		builtinKeys = append(builtinKeys, k)
	}
	slices.Sort(keys)
	slices.Sort(builtinKeys)
	if !slices.Equal(keys, builtinKeys) {
		t.Fatalf("settings %v, the built-in's %v", keys, builtinKeys)
	}
	var same func(at string, p, b *schema)
	same = func(at string, p, b *schema) {
		if p.Type != b.Type {
			t.Errorf("%s: type %q, the built-in's is %q", at, p.Type, b.Type)
		}
		wantFormat := b.Format
		if at == "url" || at == "tts_url" {
			wantFormat = "uri"
		}
		if p.Format != wantFormat {
			t.Errorf("%s: format %q, want %q", at, p.Format, wantFormat)
		}
		if !reflect.DeepEqual(p.Default, b.Default) || p.Pattern != b.Pattern || !reflect.DeepEqual(p.Enum, b.Enum) ||
			!reflect.DeepEqual(consts(p), consts(b)) || !reflect.DeepEqual(p.Minimum, b.Minimum) ||
			!reflect.DeepEqual(p.Maximum, b.Maximum) || !reflect.DeepEqual(p.MaxLength, b.MaxLength) || p.Unique != b.Unique {
			t.Errorf("%s: %+v, the built-in's %+v", at, p, b)
		}
		if len(p.Required) > 0 {
			t.Errorf("%s: required", at)
		}
		if (p.Items == nil) != (b.Items == nil) {
			t.Errorf("%s: items differ", at)
		} else if p.Items != nil {
			same(at+"[]", p.Items, b.Items)
		}
	}
	for k, p := range pkg.Properties {
		same(k, p, builtin.Properties[k])
	}
}

// The manifest keeps the built-in's contract (extmgr's voiceManifest: the id, both contributions' ids, both secrets'
// names) and asks for the scoped permissions of #17851 only: the five hub scopes (TestVoiceRoutesNeedOnlyTheVoiceScopes
// in the hub), never hub_api; outbound access to the addresses the owner writes in url and tts_url (http and ws
// allowed too); the agent.changed event in place of the apps' socket. engines.persona is the first build with all
// three host changes (S1 #17859, M3 #17856, S1b #17894; S1b merged last, at 2026-11-28T16:12:35Z, and build numbers
// are UTC YYYYMMDDHHMM build times).
func TestManifestMatchesBuiltinContract(t *testing.T) {
	var m struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Engines struct {
			Protocol int    `json:"extension_protocol"`
			Persona  string `json:"persona"`
		} `json:"engines"`
		Runtime struct {
			HTTP    bool              `json:"http"`
			RPC     string            `json:"rpc"`
			Command map[string]string `json:"command"`
		} `json:"runtime"`
		Activation  []string `json:"activation_events"`
		Permissions struct {
			HubAPI  *bool    `json:"hub_api"`
			Hub     []string `json:"hub"`
			Network []string `json:"network"`
		} `json:"permissions"`
		Contributes map[string][]struct {
			ID        string   `json:"id"`
			Subscribe []string `json:"subscribe"`
		} `json:"contributes"`
		Secrets []struct {
			Name     string `json:"name"`
			Required bool   `json:"required"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != voice.ExtensionID || m.Version != "1.0.1" || m.Engines.Protocol != 1 {
		t.Fatalf("id %q version %q protocol %d", m.ID, m.Version, m.Engines.Protocol)
	}
	build, ok := strings.CutPrefix(m.Engines.Persona, ">=")
	if n, err := strconv.ParseInt(build, 10, 64); !ok || err != nil || n < 202611281613 {
		t.Errorf("engines.persona %q: the first build with S1, M3 and S1b is 202611281613", m.Engines.Persona)
	}
	if !m.Runtime.HTTP || m.Runtime.RPC == "none" || len(m.Runtime.Command) != 4 || !slices.Equal(m.Activation, []string{"on_startup"}) {
		t.Errorf("runtime %+v, activation %v: the protocol (events need it) and the API on the hub's socket", m.Runtime, m.Activation)
	}
	for _, p := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"} {
		if m.Runtime.Command[p] != "bin/voice-"+p {
			t.Errorf("runtime.command[%s] = %q", p, m.Runtime.Command[p])
		}
	}
	if m.Permissions.HubAPI != nil {
		t.Error("permissions.hub_api: the package runs on named scopes only")
	}
	if want := []string{"kb.read", "agents.read", "agents.control", "machines.read", "assistant.ask"}; !slices.Equal(m.Permissions.Hub, want) {
		t.Errorf("permissions.hub %v, want %v", m.Permissions.Hub, want)
	}
	if want := []string{"config:url:http", "config:tts_url:http"}; !slices.Equal(m.Permissions.Network, want) {
		t.Errorf("permissions.network %v, want %v", m.Permissions.Network, want)
	}
	ids := func(point string) []string {
		var out []string
		for _, it := range m.Contributes[point] {
			out = append(out, it.ID)
		}
		return out
	}
	if !slices.Equal(ids("voice"), []string{"voice"}) || !slices.Equal(ids("transcription"), []string{voice.TranscriptionContribution}) {
		t.Errorf("contributions voice %v transcription %v: the built-in's ids", ids("voice"), ids("transcription"))
	}
	if ev := m.Contributes["events"]; len(ev) != 1 || ev[0].ID != "runs" || !slices.Equal(ev[0].Subscribe, []string{"agent.changed"}) {
		t.Errorf("contributes.events %+v", ev)
	}
	if len(m.Contributes) != 3 {
		t.Errorf("contributes %v: voice, transcription and events only", m.Contributes)
	}
	if len(m.Secrets) != 2 || m.Secrets[0].Name != "key" || !m.Secrets[0].Required || m.Secrets[1].Name != "tts_key" || m.Secrets[1].Required {
		t.Errorf("secrets %+v: key (required) and tts_key (optional), the built-in's names", m.Secrets)
	}
}

// The translations name only settings and secrets the manifest has (the built-in's TTS texts in English and Japanese).
func TestTranslationsNameTheManifestsFields(t *testing.T) {
	pkg := readSchema(t, authorManifestOf(t)["configuration"])
	for _, lang := range []string{"en", "ja"} {
		raw, err := os.ReadFile("l10n/" + lang + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var tr struct {
			Configuration map[string]struct{ Title, Description string } `json:"configuration"`
			Secrets       map[string]struct{ Title, Description string } `json:"secrets"`
		}
		if err := json.Unmarshal(raw, &tr); err != nil {
			t.Fatal(err)
		}
		for k, v := range tr.Configuration {
			if pkg.Properties[k] == nil || v.Title == "" || v.Description == "" {
				t.Errorf("%s: configuration.%s", lang, k)
			}
		}
		for k := range tr.Secrets {
			if k != "tts_key" {
				t.Errorf("%s: secrets.%s", lang, k)
			}
		}
	}
}

// The program speaks the process protocol as the SDK's checks hold it to.
func TestProtocol(t *testing.T) {
	exttest.Check(t, authorManifest, exttest.Serve(t, voice.Program(version, manifest, log.New(io.Discard, "", 0))))
}
