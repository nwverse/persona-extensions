package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// Codex and TRAE key hook trust on the exact command text. Pointing their entries at the versioned package binary
// (<persona home>/node-plugins/<id>/<version>/bin/…) changes that text on every upgrade, so the harness asks the
// owner to trust the hook again. The node therefore keeps a version-independent copy of its executable at
// <persona home>/bin/<id>/<id>, atomically refreshed on every start; only this extension's own directory is managed.
//
// The copy lives outside node-plugins: the node prunes old version directories and removes the whole id directory on
// uninstall, while <persona home>/bin belongs to Persona's own launchers and is never pruned by plugin sync. After
// uninstall the entry still exists, but the removed data directory makes the heartbeat check fail closed, so the
// hook runs and answers nothing instead of pointing at a deleted program.
//
// Claude Code and agy entries keep the versioned path: their trust is not command-text based, and the core node's
// doctor identifies extension-owned hooks by a program under node-plugins/<id>/<version>/.

const stableEntryBase = "bin"

// stableEntryPath returns the version-independent executable path for the node's data directory, or "" when the data
// directory does not follow the hub's <persona home>/node-plugins/<id>/data layout (tests and custom installs).
func (n *node) stableEntryPath() string {
	if n.data == "" {
		return ""
	}
	pluginsDir := filepath.Dir(filepath.Dir(n.data))
	if filepath.Base(n.data) != "data" || filepath.Base(pluginsDir) != "node-plugins" {
		return ""
	}
	personaHome := filepath.Dir(pluginsDir)
	return filepath.Join(personaHome, stableEntryBase, currentExtensionID, currentExtensionID)
}

// ensureStableEntry copies the running binary to the version-independent entry and returns its path. It returns ""
// when no stable location applies or the entry cannot be prepared; callers then keep the versioned binary path.
// The copy is byte-for-byte the running executable, so replacing it never leaves a half-written file: the new file
// is renamed into place in the same directory.
func (n *node) ensureStableEntry() string {
	if n.bin == "" {
		return ""
	}
	entry := n.stableEntryPath()
	if entry == "" {
		return ""
	}
	dir := filepath.Dir(entry)
	// Never write through a symlinked directory: a link could redirect the copy outside Persona's own tree.
	if st, err := os.Lstat(dir); err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			fmt.Fprintf(os.Stderr, "%s: stable hook directory is not a regular directory; keeping versioned hook path\n", currentExtensionID)
			return ""
		}
	} else if !os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "%s: cannot inspect stable hook directory: %v; keeping versioned hook path\n", currentExtensionID, err)
		return ""
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "%s: cannot create stable hook directory: %v; keeping versioned hook path\n", currentExtensionID, err)
		return ""
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "%s: cannot restrict stable hook directory: %v; keeping versioned hook path\n", currentExtensionID, err)
		return ""
	}
	body, err := os.ReadFile(n.bin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: cannot read extension binary for stable entry: %v; keeping versioned hook path\n", currentExtensionID, err)
		return ""
	}
	if current, err := os.ReadFile(entry); err == nil && bytes.Equal(current, body) {
		// Content already matches; still tighten an entry that inherited looser permissions.
		if info, err := os.Stat(entry); err == nil && info.Mode().Perm() != 0o700 {
			if err := os.Chmod(entry, 0o700); err != nil {
				fmt.Fprintf(os.Stderr, "%s: cannot restrict stable entry: %v\n", currentExtensionID, err)
			}
		}
		return entry
	} else if err != nil && !os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "%s: cannot read stable entry: %v; keeping versioned hook path\n", currentExtensionID, err)
		return ""
	}
	// The rename replaces an existing symlink itself rather than writing through it.
	if err := writeFileAtomicMode(entry, body, 0o700, ".stable-entry-*"); err != nil {
		fmt.Fprintf(os.Stderr, "%s: cannot write stable hook entry: %v; keeping versioned hook path\n", currentExtensionID, err)
		return ""
	}
	return entry
}
