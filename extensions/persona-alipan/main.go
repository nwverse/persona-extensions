// Command persona-alipan is the connector extension that wraps a user-installed
// aliyunpan CLI (github.com/tickstep/aliyunpan, Apache-2.0). The binary is never
// bundled: the extension execs it with an ALIYUNPAN_CONFIG_DIR inside the
// extension data directory so login tokens stay isolated and mode 0700/0600.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

//go:embed persona-extension.json
var authorManifest []byte

// packagedManifest strips source-only fields before serving the protocol.
// Mirrors the persona-adb extension's local helper to keep this module on the
// same Go toolchain as the copied SDK.
func packagedManifest(raw []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		panic("invalid embedded manifest")
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			panic(fmt.Errorf("invalid manifest key: %w", err))
		}
		key := keyTok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			panic(fmt.Errorf("invalid manifest value %s: %w", key, err))
		}
		fields[key] = val
	}
	if _, err := dec.Token(); err != nil {
		panic(fmt.Errorf("invalid manifest end: %w", err))
	}
	delete(fields, "tags")
	delete(fields, "replaces")
	delete(fields, "icon")
	out, err := json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return out
}

var manifest = packagedManifest(authorManifest)

var about = func() struct {
	ID      string `json:"id"`
	Version string `json:"version"`
} {
	var a struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(manifest, &a); err != nil {
		panic(err)
	}
	return a
}()

// hubConfig is the manifest configuration subset.
type hubConfig struct {
	AlipanPath            string `json:"alipan_path"`
	RequireConfirmation   *bool  `json:"require_confirmation"`
	CommandTimeoutSeconds int    `json:"command_timeout_seconds"`
	UploadTimeoutSeconds  int    `json:"upload_timeout_seconds"`
}

func (c hubConfig) confirmationRequired() bool {
	return c.RequireConfirmation == nil || *c.RequireConfirmation
}

func (c hubConfig) commandTimeout() time.Duration {
	if c.CommandTimeoutSeconds <= 0 {
		return 60 * time.Second
	}
	return time.Duration(c.CommandTimeoutSeconds) * time.Second
}

func (c hubConfig) uploadTimeout() time.Duration {
	if c.UploadTimeoutSeconds <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(c.UploadTimeoutSeconds) * time.Second
}

// app holds the hub-side runtime state.
type app struct {
	mu      sync.RWMutex
	cfg     hubConfig
	hub     *ext.Hub
	dataDir string
	audit   *auditLog
	login   *officialLoginSession
	web     *webClient

	// runner is retained for the phase-2 transition; file/share tools use the
	// native official web client.
	runner cliRunner

	// now is indirected for tests.
	now func() time.Time
}

func newApp() *app {
	return &app{
		runner: execRunner{},
		now:    time.Now,
	}
}

func main() {
	a := newApp()
	ext.Main(ext.Program{
		ID:       about.ID,
		Version:  about.Version,
		Manifest: manifest,
		Init: func(ctx context.Context, in *ext.Init, hub *ext.Hub) (map[string]any, error) {
			var cfg hubConfig
			if err := in.Config(&cfg); err != nil {
				return nil, err
			}
			a.mu.Lock()
			a.cfg = cfg
			a.hub = hub
			a.dataDir = in.Info().DataDir
			a.audit = newAuditLog(a.dataDir)
			a.login = newOfficialLoginSession(a.dataDir, a.now)
			a.web = newWebClient(&tokenStore{path: filepath.Join(a.dataDir, "official-token.json")})
			a.mu.Unlock()
			return nil, nil
		},
		Namespaces: map[string]ext.Handler{
			"connector": func(ctx context.Context, method string, params json.RawMessage) (any, error) {
				return a.handleConnector(ctx, method, params)
			},
		},
	})
}

// dataPath joins a path under the extension data directory. It falls back to a
// temp directory when the hub did not provide one (unit tests / standalone).
func (a *app) dataPath(elem ...string) string {
	a.mu.RLock()
	dir := a.dataDir
	a.mu.RUnlock()
	if dir == "" {
		dir = os.TempDir() + "/persona-alipan"
	}
	return joinPath(append([]string{dir}, elem...)...)
}
