package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// stableHookEnv lays out the standard <persona home>/node-plugins/<id>/data tree the hub uses.
type stableHookEnv struct {
	root        string
	home        string
	personaHome string
	idDir       string
	data        string
	codex       string
	traex       string
	gemini      string
}

func newStableHookEnv(t *testing.T) stableHookEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home", "me")
	personaHome := filepath.Join(root, "persona")
	idDir := filepath.Join(personaHome, "node-plugins", currentExtensionID)
	data := filepath.Join(idDir, "data")
	env := stableHookEnv{
		root:        root,
		home:        home,
		personaHome: personaHome,
		idDir:       idDir,
		data:        data,
		codex:       filepath.Join(home, ".codex"),
		traex:       filepath.Join(home, ".trae", "cli"),
		gemini:      filepath.Join(home, ".gemini"),
	}
	for _, d := range []string{home, data, filepath.Join(home, ".claude"), env.codex, env.traex, filepath.Join(env.gemini, "config")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	return env
}

// installStableNode runs one node version from its versioned package directory, as the hub does on upgrade.
// The returned stop cancels the heartbeat and runs exit cleanup; tests that need a handoff call it before starting
// the next version.
func installStableNode(t *testing.T, e stableHookEnv, version, scriptBody string) (*node, func()) {
	t.Helper()
	binDir := filepath.Join(e.idDir, version, "bin")
	bin := filepath.Join(binDir, "agent-bypass-allow-linux-amd64")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeHookExecutable(t, bin, scriptBody)
	n := &node{bin: bin, codexConfigured: []string{"~/.codex"}, traexConfigured: []string{"~/.trae/cli"}, agyConfigured: []string{"~/.gemini"}}
	in := &ext.Init{}
	in.Extension = &wire.ExtensionInfo{ID: currentExtensionID, Version: version, DataDir: e.data}
	in.InitializeParams.Config = json.RawMessage(`{"machines":["m1"]}`)
	ctx, cancel := context.WithCancel(context.Background())
	stop := func() {
		cancel()
		n.cleanup()
	}
	t.Cleanup(stop)
	if _, err := n.init(ctx, in, nil); err != nil {
		t.Fatal(err)
	}
	return n, stop
}

func stableEntryPath(e stableHookEnv) string {
	return filepath.Join(e.personaHome, "bin", currentExtensionID, currentExtensionID)
}

func ourHookCommand(t *testing.T, hooksPath string) string {
	t.Helper()
	b, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatalf("read %s: %v", hooksPath, err)
	}
	var top jsonObject
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatalf("parse %s: %v", hooksPath, err)
	}
	_, groups, err := permissionGroups(&top)
	if err != nil {
		t.Fatalf("groups in %s: %v", hooksPath, err)
	}
	_, ours, _ := splitOurs(groups)
	if len(ours) != 1 {
		t.Fatalf("expected one own group in %s, got %d: %s", hooksPath, len(ours), b)
	}
	var group struct {
		Hooks []struct {
			Command string `json:"command"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(ours[0], &group); err != nil {
		t.Fatal(err)
	}
	if len(group.Hooks) != 1 {
		t.Fatalf("expected one command in %s, got %d", hooksPath, len(group.Hooks))
	}
	return group.Hooks[0].Command
}

func statMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return st.Mode().Perm()
}

// runStableHook invokes the fixed entry as Codex would, with the given request, and returns its stdout.
func runStableHook(t *testing.T, entry, data, harness string, req map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(entry, "hook", "--harness", harness, "--data", data)
	cmd.Stdin = bytes.NewReader(raw)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		t.Fatalf("fixed entry failed: %v\nstderr: %s", err, errOut.String())
	}
	return out.String()
}

// assertEntryExecutable runs the fixed entry like Codex would: the path must exist and be runnable even after the
// versioned package directory is gone. The test double ignores its arguments and exits successfully.
func assertEntryExecutable(t *testing.T, entry string) {
	t.Helper()
	st, err := os.Stat(entry)
	if err != nil {
		t.Fatalf("fixed entry missing: %v", err)
	}
	if st.IsDir() || st.Mode().Perm()&0o111 == 0 {
		t.Fatalf("fixed entry is not executable: %v", st.Mode())
	}
	cmd := exec.Command(entry, "hook")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixed entry did not run: %v\n%s", err, out)
	}
}

func bypassHookOutput(data string) string {
	req := map[string]any{
		"hook_event_name": "PermissionRequest",
		"session_id":      "s1",
		"cwd":             "/tmp",
		"permission_mode": "bypassPermissions",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "ls"},
	}
	raw, _ := json.Marshal(req)
	var out bytes.Buffer
	runHook(hookArgs{Data: data, Harness: "codex", ConfigDir: "/tmp"}, bytes.NewReader(raw), &out, time.Now())
	return strings.TrimSpace(out.String())
}

// TestCodexStableEntryCommandAcrossVersions is the core regression: upgrading from one package version to the next
// must leave the exact command bytes Codex trusts unchanged.
func TestCodexStableEntryCommandAcrossVersions(t *testing.T) {
	for _, harness := range []string{"codex", "traex"} {
		t.Run(harness, func(t *testing.T) {
			e := newStableHookEnv(t)
			configDir := e.codex
			if harness == "traex" {
				configDir = e.traex
			}
			hooksPath := codexHooksPath(configDir)

			_, stopOld := installStableNode(t, e, "0.3.2", "echo old; exit 0")
			cmdBefore := ourHookCommand(t, hooksPath)
			entry := stableEntryPath(e)
			if !strings.HasPrefix(cmdBefore, shellQuote(entry)+" ") {
				t.Fatalf("command does not use the version-independent entry:\n%s", cmdBefore)
			}
			if strings.Contains(cmdBefore, string(filepath.Separator)+"0.3.2"+string(filepath.Separator)) {
				t.Fatalf("command still contains the version directory:\n%s", cmdBefore)
			}
			if got := string(mustReadFile(t, entry)); !strings.Contains(got, "old") {
				t.Fatalf("fixed entry was not copied from the running binary:\n%s", got)
			}
			if perm := statMode(t, filepath.Dir(entry)); perm != 0o700 {
				t.Fatalf("stable entry directory mode = %o, want 0700", perm)
			}
			if perm := statMode(t, entry); perm != 0o700 {
				t.Fatalf("stable entry mode = %o, want 0700", perm)
			}

			// The hub stops the old process before starting the new version.
			stopOld()
			new, _ := installStableNode(t, e, "0.3.3", "echo new; exit 0")
			_ = new
			cmdAfter := ourHookCommand(t, hooksPath)
			if cmdAfter != cmdBefore {
				t.Fatalf("hook command changed on upgrade:\nbefore: %s\nafter:  %s", cmdBefore, cmdAfter)
			}
			if got := string(mustReadFile(t, entry)); !strings.Contains(got, "new") {
				t.Fatalf("fixed entry was not updated to the new binary:\n%s", got)
			}
			assertEntryExecutable(t, entry)
		})
	}
}

// TestCodexStableEntrySurvivesOldVersionCleanup: the node prunes every package but the current and previous version;
// the fixed entry lives outside node-plugins and keeps running.
func TestCodexStableEntrySurvivesOldVersionCleanup(t *testing.T) {
	e := newStableHookEnv(t)
	n, _ := installStableNode(t, e, "0.3.3", "echo cur; exit 0")
	entry := stableEntryPath(e)
	cmdBefore := ourHookCommand(t, codexHooksPath(e.codex))

	if err := os.RemoveAll(filepath.Join(e.idDir, "0.3.2")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(e.idDir, "0.3.1")); err != nil {
		t.Fatal(err)
	}
	assertEntryExecutable(t, entry)
	if cmdAfter := ourHookCommand(t, codexHooksPath(e.codex)); cmdAfter != cmdBefore {
		t.Fatalf("command changed after old-version cleanup:\nbefore: %s\nafter:  %s", cmdBefore, cmdAfter)
	}
	_ = n
}

// TestCodexStableEntryAcrossRestart: a restart of the same version must not replace the entry file or command.
func TestCodexStableEntryAcrossRestart(t *testing.T) {
	e := newStableHookEnv(t)
	_, stopOld := installStableNode(t, e, "0.3.3", "echo same; exit 0")
	entry := stableEntryPath(e)
	oldStat, err := os.Stat(entry)
	if err != nil {
		t.Fatal(err)
	}
	cmdBefore := ourHookCommand(t, codexHooksPath(e.codex))
	stopOld()

	installStableNode(t, e, "0.3.3", "echo same; exit 0")
	newStat, err := os.Stat(entry)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(oldStat, newStat) {
		t.Fatal("identical binary replaced the stable entry (inode changed)")
	}
	if !oldStat.ModTime().Equal(newStat.ModTime()) {
		t.Fatal("identical binary rewrote the stable entry (mtime changed)")
	}
	if cmdAfter := ourHookCommand(t, codexHooksPath(e.codex)); cmdAfter != cmdBefore {
		t.Fatalf("command changed across restart:\nbefore: %s\nafter:  %s", cmdBefore, cmdAfter)
	}
}

// TestCodexStableEntryAfterDisableAndUninstall: the entry stays present outside node-plugins, while the missing or
// stale heartbeat makes the hook answer nothing (fail closed).
func TestCodexStableEntryAfterDisableAndUninstall(t *testing.T) {
	t.Run("disable", func(t *testing.T) {
		e := newStableHookEnv(t)
		_, stop := installStableNode(t, e, "0.3.3", "exit 0")
		entry := stableEntryPath(e)
		stop()
		if _, err := os.Stat(filepath.Join(e.data, heartbeatFile)); !os.IsNotExist(err) {
			t.Fatalf("heartbeat survived exit: %v", err)
		}
		assertEntryExecutable(t, entry)
		if out := bypassHookOutput(e.data); out != "" {
			t.Fatalf("hook allowed after disable: %q", out)
		}
	})
	t.Run("uninstall removes the whole node-plugins id directory", func(t *testing.T) {
		e := newStableHookEnv(t)
		_, stop := installStableNode(t, e, "0.3.3", "exit 0")
		entry := stableEntryPath(e)
		stop()
		if err := os.RemoveAll(e.idDir); err != nil {
			t.Fatal(err)
		}
		assertEntryExecutable(t, entry)
		// The command's executable must be the surviving entry outside node-plugins. The --data argument may still
		// name the removed data directory: with no heartbeat there the hook fails closed, which is the point.
		cmd := ourHookCommand(t, codexHooksPath(e.codex))
		if !strings.HasPrefix(cmd, shellQuote(entry)+" ") {
			t.Fatalf("executable does not point at the surviving entry: %s", cmd)
		}
		if strings.Contains(strings.SplitN(cmd, " hook ", 2)[0], string(filepath.Separator)+"node-plugins"+string(filepath.Separator)) {
			t.Fatalf("executable points into the removed node-plugins tree: %s", cmd)
		}
		if out := bypassHookOutput(e.data); out != "" {
			t.Fatalf("hook allowed after uninstall: %q", out)
		}
	})
}

// TestCodexStableEntryRefusesSymlinkedDirectory: a stable directory replaced by a symlink must not be followed;
// the node falls back to the versioned path rather than writing outside Persona's tree.
func TestCodexStableEntryRefusesSymlinkedDirectory(t *testing.T) {
	e := newStableHookEnv(t)
	entry := stableEntryPath(e)
	dir := filepath.Dir(entry)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(e.root, "outside-bin")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	_, _ = installStableNode(t, e, "0.3.3", "exit 0")
	cmd := ourHookCommand(t, codexHooksPath(e.codex))
	if !strings.Contains(cmd, string(filepath.Separator)+"0.3.3"+string(filepath.Separator)) {
		t.Fatalf("expected fallback to the versioned path, got: %s", cmd)
	}
	if _, err := os.Stat(filepath.Join(outside, currentExtensionID)); !os.IsNotExist(err) {
		t.Fatalf("binary was written through the symlink outside Persona tree: %v", err)
	}
}

// TestClaudeAndAgyCommandsKeepVersionedPath: only Codex/TRAE trust is command-text based; Claude Code and agy keep
// running the versioned package binary so their behavior and the core doctor's extension ownership check are unchanged.
func TestClaudeAndAgyCommandsKeepVersionedPath(t *testing.T) {
	e := newStableHookEnv(t)
	_, _ = installStableNode(t, e, "0.3.3", "exit 0")

	claudeCmd := ourHookCommand(t, settingsPath(filepath.Join(e.home, ".claude")))
	if !strings.Contains(claudeCmd, string(filepath.Separator)+"0.3.3"+string(filepath.Separator)) {
		t.Fatalf("Claude command lost the versioned package path: %s", claudeCmd)
	}
	agyPath := agyHooksPath(e.gemini)
	agyCmd := agyOwnCommand(t, agyPath)
	if !strings.Contains(agyCmd, string(filepath.Separator)+"0.3.3"+string(filepath.Separator)) {
		t.Fatalf("agy command lost the versioned package path: %s", agyCmd)
	}
}

// agyOwnCommand extracts this extension's PreToolUse command from agy's grouped hooks.json.
func agyOwnCommand(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, key := range []string{currentExtensionID, legacyExtensionID} {
		raw, ok := top[key]
		if !ok {
			continue
		}
		var spec struct {
			PreToolUse []struct {
				Hooks []struct {
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		}
		if err := json.Unmarshal(raw, &spec); err != nil {
			t.Fatal(err)
		}
		for _, group := range spec.PreToolUse {
			for _, h := range group.Hooks {
				if isOurCommand(h.Command) {
					return h.Command
				}
			}
		}
	}
	t.Fatalf("no own agy command in %s: %s", path, b)
	return ""
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}
