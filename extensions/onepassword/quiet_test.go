package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// lapsingCLI is op on a computer whose authorization by the 1Password app can lapse (10 idle minutes, 12 hours, the
// app locking): while it has, op whoami answers "not signed in" at once, and any other command would show the user a
// prompt, which nobody answers (counted in prompts).
type lapsingCLI struct {
	*fakeCLI
	mu         sync.Mutex
	authorized bool
	prompts    []string
	whoamis    int
}

func (l *lapsingCLI) run(ctx context.Context, args ...string) ([]byte, error) {
	l.mu.Lock()
	authorized := l.authorized
	key := strings.Join(args, " ")
	if args[0] == "whoami" {
		l.whoamis++
	}
	if !authorized && key != "--version" && args[0] != "whoami" {
		l.prompts = append(l.prompts, key)
	}
	l.mu.Unlock()
	switch {
	case authorized || key == "--version":
		return l.fakeCLI.run(ctx, args...)
	case args[0] == "whoami":
		return nil, opError("[ERROR] 2026/11/27 19:42:20 account is not signed in")
	}
	return nil, opError("[ERROR] 2026/11/27 19:42:20 authorization prompt dismissed, please try again")
}

func (l *lapsingCLI) set(authorized bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.authorized = authorized
}

func (l *lapsingCLI) asked() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.prompts...)
}

// Authorized once, never prompted again (nwverse/persona#17636): after the user authorized op once, an everyday ask
// with an earlier answer to fall back on never runs an op that could prompt. The vault tools answer what was kept
// at once (no prompt, no wait), describe never prompts, and a resolve Persona marks quiet (it keeps the value) answers
// not_signed_in at once. Only an ask with nothing to fall back on (a first resolve) may prompt.
func TestAuthorizedOnceNeverPromptsAgain(t *testing.T) {
	cli := &lapsingCLI{fakeCLI: newFakeCLI(), authorized: true}
	a, _ := onComputerRun(t, cli.run)
	clock := time.Date(2026, 11, 27, 18, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return clock }
	const ref = "op://Dev/GitHub token/credential"

	// The first uses, the user authorizes op once.
	if text := mustTool(t, a, "onepassword_vaults"); !strings.Contains(text, "Dev") {
		t.Fatalf("vaults: %s", text)
	}
	out, err := secretsCall(t, a, "describe", map[string]string{"reference": ref})
	if err != nil || out.(map[string]string)["title"] != "GitHub token › credential" {
		t.Fatalf("describe: %v %v", out, err)
	}
	if out, err := secretsCall(t, a, "resolve", map[string]any{"reference": ref, "purpose": map[string]string{"kind": "launcher", "id": "agy-gateway"}}); err != nil || out.(map[string]string)["value"] != secretValues[1] {
		t.Fatalf("resolve: %v", err)
	}

	// The authorization lapsed, long after anything was kept (metaTTL is long over): nothing prompts.
	cli.set(false)
	cli.mu.Lock()
	whoamiBefore := cli.whoamis
	cli.mu.Unlock()
	clock = clock.Add(2 * time.Hour)
	for range 3 {
		start := time.Now()
		text := mustTool(t, a, "onepassword_vaults")
		if !strings.Contains(text, "Dev") {
			t.Fatalf("the vaults kept do not answer: %s", text)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Fatalf("the vault tool waited %v", d)
		}
	}
	out, err = secretsCall(t, a, "describe", map[string]string{"reference": ref})
	if err != nil || out.(map[string]string)["title"] != "GitHub token › credential" {
		t.Fatalf("describe from what is kept: %v %v", out, err)
	}
	// Words for an item never looked up: codeLocked (not not_signed_in, so Persona does not tell the user 1Password is
	// signed out), no prompt.
	if _, err := secretsCall(t, a, "describe", map[string]string{"reference": "op://Shared/Other item/password"}); codeOf(err) != codeLocked {
		t.Fatalf("describe of something not kept: %v", err)
	}
	// Persona keeps the value and asks quietly: codeLocked at once, op read never runs.
	quiet := map[string]any{"reference": ref, "purpose": map[string]string{"kind": "launcher", "id": "agy-gateway"}, "quiet": true}
	if _, err := secretsCall(t, a, "resolve", quiet); codeOf(err) != codeLocked {
		t.Fatalf("a quiet resolve: %v", err)
	}
	if p := cli.asked(); len(p) != 0 {
		t.Fatalf("op prompted the user for an everyday ask: %v", p)
	}
	cli.mu.Lock()
	whoami := cli.whoamis - whoamiBefore
	cli.mu.Unlock()
	if whoami < 5 { // three vault tools, two describes, one resolve: each checked first
		t.Fatalf("quiet asks checked the authorization %d times", whoami)
	}

	// A first resolve (nothing kept anywhere) may have the user authorize op: that is the one prompt.
	if _, err := secretsCall(t, a, "resolve", map[string]any{"reference": ref, "purpose": map[string]string{"kind": "launcher", "id": "new"}}); codeOf(err) != codeLocked {
		t.Fatalf("a first resolve, nobody approving: %v", err)
	}
	if p := cli.asked(); len(p) != 1 || !strings.HasPrefix(p[0], "read ") {
		t.Fatalf("a first resolve may prompt once: %v", p)
	}

	// Authorized again: a quiet ask reads as usual.
	cli.set(true)
	if out, err := secretsCall(t, a, "resolve", quiet); err != nil || out.(map[string]string)["value"] != secretValues[1] {
		t.Fatalf("a quiet resolve while authorized: %v", err)
	}
}

// The program on the computer, asked quietly: op whoami first, and nothing else while it says not signed in.
func TestQuietNodeAsksWhoamiFirst(t *testing.T) {
	cli := &lapsingCLI{fakeCLI: newFakeCLI()}
	n := &nodeApp{run: cli.run}
	for _, m := range []string{"vaults", "read"} {
		raw, _ := json.Marshal(map[string]any{"quiet": true, "reference": "op://Dev/GitHub token/credential"})
		if _, err := n.handle(context.Background(), m, raw); opCode(err) != codeLocked {
			t.Fatalf("%s: %v", m, err)
		}
	}
	if p := cli.asked(); len(p) != 0 {
		t.Fatalf("prompted: %v", p)
	}
	cli.set(true)
	raw, _ := json.Marshal(map[string]any{"quiet": true})
	if _, err := n.handle(context.Background(), "vaults", raw); err != nil {
		t.Fatalf("authorized: %v", err)
	}
	if ran := cli.ran(); len(ran) != 2 || ran[0] != "whoami --format json" || ran[1] != "vault list --format json" {
		t.Fatalf("ran: %v", ran)
	}
}

// Cold-cache metadata tool calls have no cached fallback and trigger a desktop authorization attempt (breaking the
// deadlock after process restart or 12-hour expiry), while cached metadata calls stay quiet and never prompt.
func TestColdMetadataToolsPromptWhileCachedStayQuiet(t *testing.T) {
	cli := &lapsingCLI{fakeCLI: newFakeCLI(), authorized: false}
	a, _ := onComputerRun(t, cli.run)

	// 1. Cold cache while unauthorized: onepassword_vaults attempts a prompt (no false "no desktop prompt was triggered").
	out, err := call(t, a, "onepassword_vaults", `{}`)
	if err == nil || out != "" {
		t.Fatalf("cold vaults while unauthorized: out=%q err=%v, want error", out, err)
	}
	if codeOf(err) != codeLocked {
		t.Fatalf("cold vaults error code = %q, want %q (%v)", codeOf(err), codeLocked, err)
	}
	if strings.Contains(err.Error(), "no desktop prompt was triggered") {
		t.Fatalf("cold vaults actually prompted; error should not claim no prompt was triggered: %v", err)
	}
	if p := cli.asked(); len(p) != 1 || p[0] != "vault list --format json" {
		t.Fatalf("cold vaults prompts = %v, want [vault list --format json]", p)
	}

	// 2. Authorize once and populate vault + item list cache (leaving item detail uncached).
	cli.set(true)
	if text, err := call(t, a, "onepassword_search", `{"query":"github"}`); err != nil || !strings.Contains(text, "GitHub token") {
		t.Fatalf("search while authorized: err=%v text=%s", err, text)
	}

	// 3. Authorization lapses (e.g. process restart or 12h expiry).
	cli.set(false)
	cli.mu.Lock()
	cli.prompts = nil
	cli.mu.Unlock()
	a.now = func() time.Time { return time.Now().Add(2 * time.Hour) }

	// Cached vaults and search stay quiet (zero prompts) and answer from cache.
	if text, err := call(t, a, "onepassword_vaults", `{}`); err != nil || !strings.Contains(text, "Dev") {
		t.Fatalf("cached vaults while unauthorized: err=%v text=%s", err, text)
	}
	if text, err := call(t, a, "onepassword_search", `{"query":"github"}`); err != nil || !strings.Contains(text, "GitHub token") {
		t.Fatalf("cached search while unauthorized: err=%v text=%s", err, text)
	}
	if p := cli.asked(); len(p) != 0 {
		t.Fatalf("cached tools prompted desktop app: %v", p)
	}

	// Uncached onepassword_item has no fallback and triggers a desktop prompt instead of deadlocking.
	if _, err := call(t, a, "onepassword_item", `{"vault":"Dev","item":"GitHub token"}`); codeOf(err) != codeLocked {
		t.Fatalf("cold item while unauthorized: err=%v, want codeLocked", err)
	} else if strings.Contains(err.Error(), "no desktop prompt was triggered") {
		t.Fatalf("cold item actually prompted; error should not claim no prompt was triggered: %v", err)
	}
	if p := cli.asked(); len(p) != 1 || !strings.HasPrefix(p[0], "item get ") {
		t.Fatalf("cold item prompts = %v, want single item get prompt", p)
	}

	// 4. Once desktop authorization succeeds, onepassword_item succeeds and caches metadata.
	cli.set(true)
	if text, err := call(t, a, "onepassword_item", `{"vault":"Dev","item":"GitHub token"}`); err != nil || !strings.Contains(text, "op://") {
		t.Fatalf("item after authorize: err=%v text=%s", err, text)
	}
}

// secrets.describe defaults to quiet (never prompting for passive UI) and returns codeLocked (not not_signed_in),
// while honoring explicit {"quiet": false} so active callers with no fallback can trigger desktop authorization.
func TestDescribeRespectsExplicitQuietFalseAndReturnsLocked(t *testing.T) {
	cli := &lapsingCLI{fakeCLI: newFakeCLI(), authorized: true}
	a, _ := onComputerRun(t, cli.run)
	a.validate = func(context.Context, string) error { return nil }
	// Populate vaults/items, leave item detail uncached, then lapse authorization.
	if _, err := call(t, a, "onepassword_search", `{"query":"github"}`); err != nil {
		t.Fatal(err)
	}
	cli.set(false)

	// Default describe: quiet, returns codeLocked (not not_signed_in), zero prompts.
	if _, err := secretsCall(t, a, "describe", map[string]any{"reference": "op://Dev/GitHub token/credential"}); codeOf(err) != codeLocked {
		t.Fatalf("default describe while unauthorized: %v (code %q), want %q", err, codeOf(err), codeLocked)
	}
	if p := cli.asked(); len(p) != 0 {
		t.Fatalf("default describe prompted: %v", p)
	}

	// Explicit quiet=false: triggers non-quiet item fetch (prompt) on cold detail miss.
	if _, err := secretsCall(t, a, "describe", map[string]any{"reference": "op://Dev/GitHub token/credential", "quiet": false}); codeOf(err) != codeLocked {
		t.Fatalf("interactive describe while unauthorized: %v (code %q), want %q", err, codeOf(err), codeLocked)
	}
	if p := cli.asked(); len(p) == 0 {
		t.Fatal("describe with quiet=false did not attempt non-quiet op call")
	}
}

// Connection page Render stays quiet when cached vaults exist and surfaces a warning instead of falsely claiming
// Connected; Action "refresh" (Check again) runs interactively and triggers desktop authorization.
func TestPageSurfacesUnauthorizedWarningAndRefreshPrompts(t *testing.T) {
	cli := &lapsingCLI{fakeCLI: newFakeCLI(), authorized: true}
	a, _ := onComputerRun(t, cli.run)
	if _, err := call(t, a, "onepassword_vaults", `{}`); err != nil {
		t.Fatal(err)
	}
	cli.set(false)
	a.now = func() time.Time { return time.Now().Add(2 * time.Hour) }

	// Render stays quiet (zero prompts), shows locked/unauthorized warning, does NOT show Connected, keeps cached vaults.
	v := a.view(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiConnection, Locale: "en"}})
	text := viewText(v)
	if strings.Contains(text, `"title":"Connected"`) {
		t.Fatalf("page falsely showed Connected while op is unauthorized: %s", text)
	}
	if !strings.Contains(text, "1Password on that computer is locked") || !strings.Contains(text, `"title":"Dev"`) {
		t.Fatalf("page should show warning above cached vaults: %s", text)
	}
	if p := cli.asked(); len(p) != 0 {
		t.Fatalf("passive page render prompted: %v", p)
	}

	// Check again (refresh) triggers a non-quiet desktop prompt.
	if _, err := a.page().Action(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiConnection, Action: "refresh", Locale: "en"}}); err != nil {
		t.Fatal(err)
	}
	if p := cli.asked(); len(p) != 1 || p[0] != "vault list --format json" {
		t.Fatalf("refresh action prompts = %v, want [vault list --format json]", p)
	}
}

// Failure paths emit secret-free structured diagnostics to stderr (captured in node-attach.log / hub logs), and
// opTimeout stays strictly below Persona extension host's 30s default RPC timeout.
func TestFailureDiagnosticsAndTimeoutBounds(t *testing.T) {
	if opTimeout >= 30*time.Second {
		t.Fatalf("opTimeout = %v, must stay strictly below 30s host DefaultCall", opTimeout)
	}
	var buf bytes.Buffer
	oldOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(oldOut)

	cli := &lapsingCLI{fakeCLI: newFakeCLI(), authorized: false}
	n := &nodeApp{run: cli.run}
	// Quiet node failure logs authorized=false and prompt=none without leaking any secret value or quoted name.
	raw, _ := json.Marshal(map[string]any{"vault": fixVault, "item": fixItem, "quiet": true})
	if _, err := n.handle(context.Background(), "item", raw); opCode(err) != codeLocked {
		t.Fatalf("quiet item: %v", err)
	}
	// Non-quiet node failure logs quiet=false and code=locked.
	raw, _ = json.Marshal(map[string]any{"vault": fixVault, "item": fixItem})
	if _, err := n.handle(context.Background(), "item", raw); opCode(err) != codeLocked {
		t.Fatalf("non-quiet item: %v", err)
	}
	// Store pre-check failure logs op.store phase=describe authorized=false code=locked without raw stderr.
	storeRaw, _ := json.Marshal(wire.SecretStoreParams{
		Phase: "describe", Machine: "box", Session: "s1",
		Target: wire.SecretStoreTarget{Operation: "create", Vault: "Dev", Title: "New key", Category: "API_CREDENTIAL",
			Fields: []wire.SecretStoreField{{Name: "credential", Type: "CONCEALED"}}},
	})
	if _, err := n.handle(context.Background(), "store", storeRaw); opCode(err) != codeLocked {
		t.Fatalf("store describe: %v", err)
	}
	logs := buf.String()
	for _, want := range []string{
		"op.item quiet=true authorized=false code=locked",
		"prompt=none",
		"op.item quiet=false failed code=locked",
		"op.store phase=describe authorized=false code=locked",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("missing %q in diagnostic logs:\n%s", want, logs)
		}
	}
	assertNoCLIValues(t, "diagnostic logs", logs)
	assertNoSecrets(t, "diagnostic logs", logs)
}
