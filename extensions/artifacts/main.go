// Command artifacts is an optional Persona extension: a panel beside a conversation with the deliverables that
// conversation made (documents, spreadsheets, images, PDFs, web pages, archives), without source edits, logs or
// credentials.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"log"
	"path/filepath"
	"strings"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
)

//go:embed persona-extension.json
var authorManifest []byte

// manifest is the runtime manifest answered to the hub without source-only catalog fields.
var manifest = pluginkit.PackagedManifest(authorManifest)

var version = func() string {
	var m struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(manifest, &m)
	return m.Version
}()

func configure(app *App, init *ext.Init, hub *ext.Hub) error {
	var baseURL, token string
	if init != nil {
		baseURL = strings.TrimSpace(init.Hub.URL)
		token = strings.TrimSpace(init.Hub.Token)
	}
	if baseURL == "" || token == "" {
		env := ext.Env()
		if baseURL == "" {
			baseURL = strings.TrimSpace(env.HubURL)
		}
		if token == "" {
			token = strings.TrimSpace(env.HubToken)
		}
	}
	app.Hub = hub
	app.Store = NewPrefsStore(hub, nil)
	app.Collector = NewCollector(newRealHubSource(hub, baseURL, token), "", nil)
	if init != nil && init.Info().DataDir != "" {
		app.Collector.saved.dir = filepath.Join(init.Info().DataDir, "cache", savedFolder)
	}
	app.Collector.changed = func() { _ = hub.Invalidate("") }
	return nil
}

func program(app *App) ext.Program {
	return ext.Program{
		ID:       "artifacts",
		Version:  version,
		Manifest: manifest,
		Init: func(_ context.Context, init *ext.Init, hub *ext.Hub) (map[string]any, error) {
			return nil, configure(app, init, hub)
		},
		Namespaces: map[string]ext.Handler{
			"event": app.HandleEvent,
		},
		UI: map[string]ext.Page{
			uiPagePanel: {Render: app.Render, Action: app.Action, Image: app.Image},
		},
	}
}

func main() {
	log.SetFlags(0)
	ext.Main(program(&App{}))
}
