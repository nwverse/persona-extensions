package main

import (
	"context"
	_ "embed"
	"encoding/json"

	"github.com/nwverse/persona-extensions/extensions/personal-vault/internal/store"
	"github.com/nwverse/persona-extensions/extensions/personal-vault/internal/vault"
	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
)

//go:embed persona-extension.json
var authorManifest []byte

var manifest = pluginkit.PackagedManifest(authorManifest)

func main() {
	ext.Main(program())
}

func program() ext.Program {
	var spec struct {
		ID, Version string
	}
	if err := json.Unmarshal(manifest, &spec); err != nil {
		panic(err)
	}
	var page setupPage
	var lookup lookupTool
	return ext.Program{
		ID: spec.ID, Version: spec.Version, Manifest: manifest,
		Init: func(_ context.Context, init *ext.Init, _ *ext.Hub) (map[string]any, error) {
			page.key = checkKey(init.Secrets["vault_key"])
			page.locale = init.Hub.Locale
			if file, err := store.Open(init.Info().DataDir, init.Secrets["vault_key"]); err == nil {
				lookup.service = vault.NewService(file)
			}
			return nil, nil
		},
		UI:         map[string]ext.Page{spec.ID: {Render: page.render, Action: action}},
		Namespaces: map[string]ext.Handler{ext.MCPToolsNamespace: lookup.handle},
	}
}
