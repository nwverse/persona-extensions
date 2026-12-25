// Command artifacts is an optional Persona extension that collects deliverables produced across
// Persona conversations and dispatched Agent sessions (documents, spreadsheets, images, PDFs,
// web pages, and archives) while excluding source edits, logs, and credentials.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"log"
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
	indexStore := NewIndexStore(hub)
	app.Collector = NewCollectorWithStores(newRealHubSource(hub, baseURL, token), indexStore, app.Store, "", nil)
	app.Collector.changed = func() { _ = hub.Invalidate("") }
	return nil
}

func program(app *App) ext.Program {
	page := ext.Page{
		Render: app.Render,
		Action: app.Action,
		Image:  app.Image,
	}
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
			uiPageAll:   page,
			uiPagePanel: page,
		},
	}
}

func main() {
	log.SetFlags(0)
	ext.Main(program(&App{}))
}
