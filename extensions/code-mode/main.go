// Command code-mode is a standalone read-only Code Mode extension for Persona.
// It exposes two read-only MCP tools (codemode_search and codemode_exec) so any
// MCP-capable runtime can run bounded JavaScript in an isolated pure-Go sandbox,
// query authorized kb.read and todos.read APIs concurrently, and return compact
// valid JSON (<= 8 KiB).
package main

import (
	"context"
	_ "embed"
	"encoding/json"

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
		ID      string `json:"id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(manifest, &spec); err != nil {
		panic(err)
	}
	backend := &liveBackend{}
	tools := &codeModeTools{backend: backend}
	return ext.Program{
		ID:       spec.ID,
		Version:  spec.Version,
		Manifest: manifest,
		Init: func(_ context.Context, init *ext.Init, hub *ext.Hub) (map[string]any, error) {
			backend.attach(init, hub)
			return nil, nil
		},
		Namespaces: map[string]ext.Handler{
			ext.MCPToolsNamespace: ext.Methods{
				"call": tools.call,
			}.For(),
		},
	}
}
