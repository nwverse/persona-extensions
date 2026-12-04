// Command imessage is the official first-party Messages package for Persona (nwverse/persona#16271), developed
// on the stacked feat/16271-imessage-package branch before publication.
//
// The default command (no argument) is the hub connector program, added by slice T16271-E2. The `node` command is
// the Mac reader (slice T16271-E1): the node on the picked Mac starts this binary as its imessage node program and
// reaches it through the extension protocol's `connector` namespace; it reads ~/Library/Messages/chat.db and the
// address book read-only through /usr/bin/sqlite3, writes nothing under its data directory and logs no content.
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
)

//go:embed persona-extension.json
var authorManifest []byte

// manifest is the runtime form of the authored manifest (source-only fields such as tags and icon are dropped), as
// in extensions/onepassword. The node program only needs its id and version; the hub reads the manifest from the
// installed package itself.
var manifest = pluginkit.PackagedManifest(authorManifest)

var about = func() (out struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}) {
	if err := json.Unmarshal(manifest, &out); err != nil {
		panic(err)
	}
	return out
}()

func main() {
	if len(os.Args) > 1 && os.Args[1] == "node" {
		ext.Main(nodeProgram())
		return
	}
	// E2 adds the hub connector program as the no-argument default. Until then the only supported invocation is
	// `imessage node`; anything else is a usage error.
	fmt.Fprintln(os.Stderr, "usage: imessage node")
	os.Exit(2)
}
