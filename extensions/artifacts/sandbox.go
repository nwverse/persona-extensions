package main

import (
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// sandboxEnv is set to 1 by the hub for every program it runs in its extension sandbox.
const sandboxEnv = "PERSONA_EXTENSION_SANDBOXED"

// sandboxOffCommand is what the owner runs on the hub's machine to let Artifacts read local files.
const sandboxOffCommand = "personad extension sandbox artifacts off"

// extensionDataMarker is the part of an extension's data directory below the user's home. The sandbox points HOME at
// that directory, so what comes before the marker is the home of the user the hub runs as.
const extensionDataMarker = "/.persona/extensions/data/"

// sandboxed reports whether the hub's sandbox hides the user's files from this process. Hubs older than sandboxEnv
// are recognized by the HOME the sandbox sets.
func sandboxed() bool {
	return os.Getenv(sandboxEnv) == "1" || strings.Contains(filepath.ToSlash(os.Getenv("HOME")), extensionDataMarker)
}

// hubUserHome is the home directory of the user the hub runs as, also inside the sandbox, where HOME is the
// extension's own data directory. It is "" when it cannot be told.
func hubUserHome() string {
	home, _ := os.UserHomeDir()
	if !sandboxed() {
		return home
	}
	if before, _, ok := strings.Cut(filepath.ToSlash(home), extensionDataMarker); ok {
		return before
	}
	if u, err := user.LookupId(strconv.Itoa(os.Getuid())); err == nil && filepath.IsAbs(u.HomeDir) {
		return u.HomeDir
	}
	return ""
}
