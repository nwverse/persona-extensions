package ext

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func clearExtensionAndHubEnv(t *testing.T) {
	t.Helper()
	for _, field := range []string{"ID", "DIR", "DATA", "SOCKET", "CONFIG", "SECRETS"} {
		for _, prefix := range []string{"PERSONA_EXTENSION_", "PERSONA_PLUGIN_", "JARVIS_EXTENSION_", "JARVIS_PLUGIN_"} {
			t.Setenv(prefix+field, "")
		}
	}
	for _, prefix := range []string{"PERSONA_HUB_", "JARVIS_HUB_"} {
		for _, field := range []string{"URL", "TOKEN"} {
			t.Setenv(prefix+field, "")
		}
	}
}

func TestEnvEmptyAndAllFields(t *testing.T) {
	clearExtensionAndHubEnv(t)

	empty := Env()
	if empty.ID != "" || empty.Dir != "" || empty.Data != "" || empty.Socket != "" ||
		empty.HubURL != "" || empty.HubToken != "" || empty.Config != nil || empty.Secrets != nil {
		t.Fatalf("empty env = %+v, want zero Environment", empty)
	}

	t.Setenv("PERSONA_EXTENSION_ID", "demo-ext")
	t.Setenv("PERSONA_EXTENSION_DIR", "/opt/ext/demo")
	t.Setenv("PERSONA_EXTENSION_DATA", "/var/lib/persona/demo")
	t.Setenv("PERSONA_EXTENSION_SOCKET", "/run/persona/demo.sock")
	t.Setenv("PERSONA_EXTENSION_CONFIG", `{"interval":30}`)
	t.Setenv("PERSONA_EXTENSION_SECRETS", `{"api_key":"secret-1","region":"us"}`)
	t.Setenv("PERSONA_HUB_URL", "http://127.0.0.1:8080")
	t.Setenv("PERSONA_HUB_TOKEN", "pext_fixture")

	got := Env()
	if got.ID != "demo-ext" || got.Dir != "/opt/ext/demo" || got.Data != "/var/lib/persona/demo" ||
		got.Socket != "/run/persona/demo.sock" || got.HubURL != "http://127.0.0.1:8080" || got.HubToken != "pext_fixture" {
		t.Fatalf("Env() scalar fields = %+v", got)
	}
	if string(got.Config) != `{"interval":30}` {
		t.Fatalf("Config = %q, want %q", got.Config, `{"interval":30}`)
	}
	if len(got.Secrets) != 2 || got.Secrets["api_key"] != "secret-1" || got.Secrets["region"] != "us" {
		t.Fatalf("Secrets = %+v", got.Secrets)
	}
}

func TestEnvPrecedenceAllTiers(t *testing.T) {
	clearExtensionAndHubEnv(t)

	// Tier 4 (oldest) -> Tier 3 -> Tier 2 -> Tier 1 (newest)
	for _, field := range []string{"DIR", "DATA", "SOCKET"} {
		t.Setenv("JARVIS_PLUGIN_"+field, "jp-"+field)
		t.Setenv("JARVIS_EXTENSION_"+field, "je-"+field)
	}
	e := Env()
	if e.Dir != "je-DIR" || e.Data != "je-DATA" || e.Socket != "je-SOCKET" {
		t.Fatalf("JARVIS_EXTENSION_ should beat JARVIS_PLUGIN_: %+v", e)
	}

	t.Setenv("PERSONA_PLUGIN_DIR", "pp-DIR")
	t.Setenv("PERSONA_EXTENSION_DATA", "pe-DATA")
	// Empty higher-priority variable must fall back to lower-priority non-empty value.
	t.Setenv("PERSONA_EXTENSION_DIR", "")
	t.Setenv("PERSONA_EXTENSION_SOCKET", "")
	e = Env()
	if e.Dir != "pp-DIR" || e.Data != "pe-DATA" || e.Socket != "je-SOCKET" {
		t.Fatalf("tier fallback mismatch: %+v", e)
	}

	t.Setenv("JARVIS_HUB_URL", "https://legacy.example")
	t.Setenv("JARVIS_HUB_TOKEN", "legacy-token")
	if got := Env(); got.HubURL != "https://legacy.example" || got.HubToken != "legacy-token" {
		t.Fatalf("legacy hub env = %+v", got)
	}
	t.Setenv("PERSONA_HUB_URL", "https://current.example")
	if got := Env(); got.HubURL != "https://current.example" || got.HubToken != "legacy-token" {
		t.Fatalf("mixed hub env precedence = %+v", got)
	}
	t.Setenv("PERSONA_HUB_TOKEN", "current-token")
	if got := Env(); got.HubToken != "current-token" {
		t.Fatalf("PERSONA_HUB_TOKEN did not win: %+v", got)
	}
}

func TestEnvMalformedAndEdgeSecretsAndConfig(t *testing.T) {
	tests := []struct {
		name        string
		secretsEnv  string
		configEnv   string
		wantSecrets map[string]string
		wantConfig  string
	}{
		{
			name:        "invalid secrets json stays nil",
			secretsEnv:  `{not-json`,
			configEnv:   `not-json-kept-raw`,
			wantSecrets: nil,
			wantConfig:  `not-json-kept-raw`,
		},
		{
			name:        "non-object secrets json stays nil",
			secretsEnv:  `["a","b"]`,
			configEnv:   `{}`,
			wantSecrets: nil,
			wantConfig:  `{}`,
		},
		{
			name:        "empty secrets object decodes empty map",
			secretsEnv:  `{}`,
			configEnv:   `{"k":"v"}`,
			wantSecrets: map[string]string{},
			wantConfig:  `{"k":"v"}`,
		},
		{
			name:        "whitespace-only value is preserved raw",
			secretsEnv:  "   ",
			configEnv:   "   ",
			wantSecrets: nil,
			wantConfig:  "   ",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearExtensionAndHubEnv(t)
			t.Setenv("PERSONA_EXTENSION_SECRETS", tc.secretsEnv)
			t.Setenv("PERSONA_EXTENSION_CONFIG", tc.configEnv)
			got := Env()
			if string(got.Config) != tc.wantConfig {
				t.Fatalf("Config = %q, want %q", got.Config, tc.wantConfig)
			}
			if tc.wantSecrets == nil {
				if got.Secrets != nil {
					t.Fatalf("Secrets = %#v, want nil", got.Secrets)
				}
			} else if got.Secrets == nil || len(got.Secrets) != len(tc.wantSecrets) {
				t.Fatalf("Secrets = %#v, want %#v", got.Secrets, tc.wantSecrets)
			}
		})
	}
}

func TestBindHTTPHealthRoutingAndStaleSocket(t *testing.T) {
	sock := filepath.Join(sockDir(t), "api.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serve, err := BindHTTP(ctx, sock, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Method + " " + r.URL.Path))
	}))
	if err != nil {
		t.Fatalf("BindHTTP: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- serve() }()

	c := unixClient(sock)
	waitHealthy(t, c)

	// GET /health is handled by BindHTTP itself.
	resp, err := c.Get("http://ext/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("GET /health = %d %q, want 200 ok", resp.StatusCode, body)
	}

	// Other routes and non-GET /health reach the extension's handler.
	resp, err = c.Get("http://ext/items")
	if err != nil {
		t.Fatalf("GET /items: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "GET /items" {
		t.Fatalf("GET /items = %d %q, want 200 GET /items", resp.StatusCode, body)
	}

	// BindHTTP does not remove an existing socket file, so a second BindHTTP on the same path fails.
	if _, err := BindHTTP(ctx, sock, http.NotFoundHandler()); err == nil {
		t.Fatal("BindHTTP succeeded on an already-bound socket path")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve returned error on clean shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not shut down after context cancellation")
	}

	// ServeHTTP removes a stale socket file before binding.
	if err := os.WriteFile(sock, []byte("stale"), 0o600); err != nil {
		t.Fatalf("seed stale socket file: %v", err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan error, 1)
	go func() { done2 <- ServeHTTP(ctx2, sock, nil) }()
	c2 := unixClient(sock)
	waitHealthy(t, c2)

	// Nil handler safely falls back to 404 instead of panicking while keeping /health working.
	resp, err = c2.Get("http://ext/missing")
	if err != nil {
		t.Fatalf("GET /missing with nil handler: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /missing with nil handler status = %d, want 404", resp.StatusCode)
	}

	cancel2()
	select {
	case err := <-done2:
		if err != nil {
			t.Fatalf("ServeHTTP clean shutdown with nil handler: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeHTTP did not return after cancel")
	}
}

type failingListener struct {
	err error
}

func (l failingListener) Accept() (net.Conn, error) { return nil, l.err }
func (l failingListener) Close() error              { return nil }
func (l failingListener) Addr() net.Addr            { return &net.UnixAddr{Name: "failing", Net: "unix"} }

func TestServeHTTPPropagatesAcceptError(t *testing.T) {
	want := errors.New("listener accept broken")
	srv := &http.Server{Handler: http.NotFoundHandler()}
	err := serveHTTP(context.Background(), srv, failingListener{err: want})
	if !errors.Is(err, want) {
		t.Fatalf("serveHTTP = %v, want %v", err, want)
	}
}
