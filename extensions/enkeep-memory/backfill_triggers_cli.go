package main

// backfill-triggers compiles budgeted DNF situational triggers (Opus v0.8 P0-1/P0-2/P0-3/D5/D8/D9)
// over an existing state directory using the exact same RuleTriggerCompiler (curate.CompileRuleTriggers)
// and Basis cache as incremental compilation:
//
//	enkeep-memory backfill-triggers -state DIR [-ledger FILE] [-dry-run] [-det-only] [-as-of YYYY-MM-DD]
//	    [-resident-bytes 4096] [-promote-mode shadow|active] [-out REPORT.json] [-export-triggers TRIGGERS.json]
//
// -dry-run never modifies any file on disk. -det-only runs strictly 0 model calls (det_fallback only,
// zero momentWords). -as-of YYYY-MM-DD enforces strict < cutoff temporal slicing for offline evaluation.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

const defaultBackfillMaxCalls = 20

type backfillTriggersConfig struct {
	StateArg       string
	LedgerPath     string
	DryRun         bool
	DetOnly        bool
	AsOfDay        string
	ResidentBytes  int
	PromoteMode    string
	MaxPopulation  int
	MaxRuleRate    float64
	MaxTotalRate   float64
	BatchSize      int
	ForceRecompile bool
	OutPath        string
	ExportTriggers string
	Model          model.Model // nil in offline CLI unless -model is set or supplied in tests
	ModelName      string      // optional -model for local pi gateway backend
	PiProvider     string      // optional -pi-provider (e.g., gateway provider name)
	PiCommand      string      // optional -pi-cmd (default "pi")
	PiExtensions   []string    // optional -pi-extension explicit -e paths (with --no-extensions)
	PiThinking     string      // optional -pi-thinking (default "off")
	CacheDir       string      // optional -cache-dir for request caching
	MaxCalls       int         // hard budget cap on model calls (<=0: unlimited when explicit; CLI default 20)
	Concurrency    int         // max concurrent model calls (clamped <= model.LimitConcurrent)
	RPM            int         // max model calls per minute (clamped <= model.LimitPerMinute)
	AuditLogPath   string      // optional 0600 metadata-only JSONL audit log path
	Quiet          bool
}

type backfillAuditEntry struct {
	Seq           int    `json:"seq"`
	StartedUTC    string `json:"started_utc"`
	FinishedUTC   string `json:"finished_utc"`
	DurationMS    int64  `json:"duration_ms"`
	Step          string `json:"step"`
	Provider      string `json:"provider,omitempty"`
	ReqModel      string `json:"req_model"`
	ActualModel   string `json:"actual_model,omitempty"`
	Status        string `json:"status"`
	StopReason    string `json:"stop_reason,omitempty"`
	InTokens      int    `json:"in_tokens,omitempty"`
	CacheReadTok  int    `json:"cache_read_tokens,omitempty"`
	CacheWriteTok int    `json:"cache_write_tokens,omitempty"`
	OutTokens     int    `json:"out_tokens,omitempty"`
	CacheHit      bool   `json:"cache_hit,omitempty"`
	ErrorKind     string `json:"error_kind,omitempty"`
}

func isBackfillSafetyOrToSRefusal(errMsg, stopReason string) bool {
	if strings.EqualFold(strings.TrimSpace(stopReason), "refusal") {
		return true
	}
	low := strings.ToLower(errMsg)
	for _, marker := range []string{
		"terms of service",
		"usage policy",
		"policy_violation",
		"policy violation",
		"content_filter",
		"content filter",
		"content_policy",
		"content policy",
		"safety_filter",
		"safety filter",
		"moderation",
		"403 ",
		"http 403",
		"status 403",
		"\"code\":\"403\"",
		"forbidden",
		"refused",
		"tos violation",
		"tos_violation",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func isBackfillFatalProviderErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, model.ErrPaused) || errors.Is(err, model.ErrRefused) || errors.Is(err, model.ErrUnavailable) {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, marker := range []string{
		"401 ", "http 401", "unauthorized", "oauth",
		"403 ", "http 403", "forbidden",
		"404 ", "http 404", "model_not_found", "unknown provider", "unknown model",
		"429 ", "http 429", "rate_limit",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

type backfillTokenUsage struct {
	ActualModel   string
	StopReason    string
	InTokens      int
	CacheReadTok  int
	CacheWriteTok int
	OutTokens     int
	CacheHit      bool
}

type backfillBackend interface {
	CompleteWithMeta(ctx context.Context, r model.Request) (model.Response, backfillTokenUsage, error)
}

type piModelAdapter struct {
	pi model.Pi
}

func (a piModelAdapter) CompleteWithMeta(ctx context.Context, r model.Request) (model.Response, backfillTokenUsage, error) {
	resp, err := a.pi.Complete(ctx, r)
	meta := backfillTokenUsage{
		ActualModel: resp.Model,
		InTokens:    resp.InTokens,
		OutTokens:   resp.OutTokens,
	}
	return resp, meta, err
}

// piExtJSONModel invokes `pi` in ephemeral print+JSON event mode with explicit `-e` extensions
// (alongside `--no-extensions`, `--no-tools`, `--no-mcp`, `--no-session`), reusing model.Limiter
// and the exact same JSON-object response extraction as internal/model/pi.go without modifying it.
type piExtJSONModel struct {
	Command    string
	Provider   string
	ModelName  string
	Extensions []string
	Thinking   string
	CacheDir   string
	Timeout    time.Duration
	Limit      *model.Limiter
}

type piExtCached struct {
	Text          string `json:"text"`
	Model         string `json:"model"`
	StopReason    string `json:"stop_reason,omitempty"`
	InTokens      int    `json:"in_tokens,omitempty"`
	CacheReadTok  int    `json:"cache_read_tokens,omitempty"`
	CacheWriteTok int    `json:"cache_write_tokens,omitempty"`
	OutTokens     int    `json:"out_tokens,omitempty"`
}

func (p *piExtJSONModel) cacheKey(r model.Request) string {
	h := sha256.New()
	for _, s := range []string{p.Provider, p.ModelName, p.Thinking, r.Step, r.System, r.User, string(r.Schema)} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

func extractJSONObject(s string) (string, bool) {
	s = strings.TrimSpace(s)
	valid := func(t string) bool {
		var m map[string]any
		return json.Unmarshal([]byte(t), &m) == nil
	}
	if valid(s) {
		return s, true
	}
	a, b := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if a >= 0 && b > a && valid(s[a:b+1]) {
		return s[a : b+1], true
	}
	return "", false
}

func parsePiJSONEvents(raw []byte) (text string, meta backfillTokenUsage, errMsg string, parsed bool) {
	type contentBlock struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	type usageBlock struct {
		Input      int `json:"input"`
		Output     int `json:"output"`
		CacheRead  int `json:"cacheRead"`
		CacheWrite int `json:"cacheWrite"`
	}
	type msgBody struct {
		Role         string         `json:"role"`
		Model        string         `json:"model"`
		StopReason   string         `json:"stopReason"`
		ErrorMessage string         `json:"errorMessage"`
		Usage        usageBlock     `json:"usage"`
		Content      []contentBlock `json:"content"`
	}
	type jsonEvent struct {
		Type    string  `json:"type"`
		Message msgBody `json:"message"`
	}

	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev jsonEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Type != "message_end" || ev.Message.Role != "assistant" {
			continue
		}
		parsed = true
		meta.ActualModel = strings.TrimSpace(ev.Message.Model)
		meta.StopReason = strings.TrimSpace(ev.Message.StopReason)
		meta.InTokens = ev.Message.Usage.Input
		meta.CacheReadTok = ev.Message.Usage.CacheRead
		meta.CacheWriteTok = ev.Message.Usage.CacheWrite
		meta.OutTokens = ev.Message.Usage.Output
		errMsg = strings.TrimSpace(ev.Message.ErrorMessage)
		var tb strings.Builder
		for _, cb := range ev.Message.Content {
			if cb.Type == "text" {
				tb.WriteString(cb.Text)
			}
		}
		text = tb.String()
	}
	return text, meta, errMsg, parsed
}

func tailStr(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func (p *piExtJSONModel) CompleteWithMeta(ctx context.Context, r model.Request) (model.Response, backfillTokenUsage, error) {
	var cachePath string
	if p.CacheDir != "" {
		cachePath = filepath.Join(p.CacheDir, p.cacheKey(r)+".json")
		if b, err := os.ReadFile(cachePath); err == nil {
			var c piExtCached
			if json.Unmarshal(b, &c) == nil && c.Text != "" {
				meta := backfillTokenUsage{
					ActualModel:   c.Model,
					StopReason:    c.StopReason,
					InTokens:      c.InTokens,
					CacheReadTok:  c.CacheReadTok,
					CacheWriteTok: c.CacheWriteTok,
					OutTokens:     c.OutTokens,
					CacheHit:      true,
				}
				return model.Response{Text: c.Text, Model: c.Model, InTokens: c.InTokens, OutTokens: c.OutTokens}, meta, nil
			}
		}
	}

	if p.Limit != nil {
		release, err := p.Limit.Acquire(ctx)
		if err != nil {
			return model.Response{}, backfillTokenUsage{}, err
		}
		defer release()
	}

	cmd := strings.TrimSpace(p.Command)
	if cmd == "" {
		cmd = "pi"
	}
	thinking := strings.TrimSpace(p.Thinking)
	if thinking == "" {
		thinking = "off"
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	msg := r.User
	if len(r.Schema) > 0 {
		var compact bytes.Buffer
		if err := json.Compact(&compact, r.Schema); err != nil {
			return model.Response{}, backfillTokenUsage{}, fmt.Errorf("schema: %w", err)
		}
		msg += "\n\nAnswer with one JSON object only: no code fence, no commentary. It must match this JSON schema, every required key present (empty arrays when there is nothing):\n" + compact.String()
	}

	args := []string{
		"-p", "--mode", "json", "--thinking", thinking,
		"--no-tools", "--no-session", "--no-extensions",
		"--no-context-files", "--no-skills", "--no-prompt-templates", "--no-mcp",
		"--system-prompt", r.System,
	}
	for _, extPath := range p.Extensions {
		if ep := strings.TrimSpace(extPath); ep != "" {
			args = append(args, "-e", ep)
		}
	}
	if prov := strings.TrimSpace(p.Provider); prov != "" {
		args = append(args, "--provider", prov)
	}
	if mdl := strings.TrimSpace(p.ModelName); mdl != "" {
		args = append(args, "--model", mdl)
	}
	args = append(args, "--", msg)

	wd, err := os.MkdirTemp("", "enkeep-memory-backfill-pi-")
	if err != nil {
		return model.Response{}, backfillTokenUsage{}, err
	}
	defer os.RemoveAll(wd)

	x := exec.CommandContext(runCtx, cmd, args...)
	x.Dir = wd
	var stdout, stderr bytes.Buffer
	x.Stdout, x.Stderr = &stdout, &stderr
	runErr := x.Run()

	text, meta, errMsg, parsed := parsePiJSONEvents(stdout.Bytes())
	if runErr != nil {
		combined := tailStr(stderr.String()+"\n"+errMsg+"\n"+stdout.String(), 400)
		if isBackfillSafetyOrToSRefusal(combined, meta.StopReason) {
			return model.Response{}, meta, fmt.Errorf("%w: %s (%s): %s", model.ErrRefused, cmd, r.Step, combined)
		}
		if strings.Contains(combined, " 429 ") || strings.Contains(combined, "rate_limit_error") {
			return model.Response{}, meta, fmt.Errorf("%w: %s (%s): %s", model.ErrUnavailable, cmd, r.Step, combined)
		}
		return model.Response{}, meta, fmt.Errorf("%s (%s): %w: %s", cmd, r.Step, runErr, combined)
	}

	if parsed {
		if errMsg != "" || meta.StopReason == "error" || meta.StopReason == "aborted" || meta.StopReason == "refusal" {
			detail := errMsg
			if detail == "" {
				detail = "stopReason=" + meta.StopReason
			}
			if isBackfillSafetyOrToSRefusal(detail, meta.StopReason) {
				return model.Response{}, meta, fmt.Errorf("%w: %s (%s): %s", model.ErrRefused, cmd, r.Step, tailStr(detail, 400))
			}
			if strings.Contains(detail, " 429 ") || strings.Contains(detail, "rate_limit_error") {
				return model.Response{}, meta, fmt.Errorf("%w: %s (%s): %s", model.ErrUnavailable, cmd, r.Step, tailStr(detail, 400))
			}
			return model.Response{}, meta, fmt.Errorf("%s (%s): %s", cmd, r.Step, tailStr(detail, 400))
		}
		if meta.StopReason == "length" {
			return model.Response{}, meta, fmt.Errorf("%s (%s): truncated response (stopReason=length)", cmd, r.Step)
		}
	} else {
		text = stdout.String()
		meta.ActualModel = p.ModelName
	}

	obj, ok := extractJSONObject(text)
	if !ok {
		return model.Response{}, meta, fmt.Errorf("%s (%s): answer is not one JSON object: %s", cmd, r.Step, tailStr(text, 300))
	}
	respModel := meta.ActualModel
	if respModel == "" {
		respModel = p.ModelName
	}
	resp := model.Response{
		Text:      obj,
		Model:     respModel,
		InTokens:  meta.InTokens,
		OutTokens: meta.OutTokens,
	}
	if cachePath != "" {
		if err := os.MkdirAll(p.CacheDir, 0o700); err == nil {
			b, _ := json.Marshal(piExtCached{
				Text:          resp.Text,
				Model:         resp.Model,
				StopReason:    meta.StopReason,
				InTokens:      meta.InTokens,
				CacheReadTok:  meta.CacheReadTok,
				CacheWriteTok: meta.CacheWriteTok,
				OutTokens:     meta.OutTokens,
			})
			_ = os.WriteFile(cachePath, b, 0o600)
		}
	}
	return resp, meta, nil
}

// guardedBackfillModel enforces hard call-budget limits, strict model-ID matching,
// immediate zero-retry halt on ToS/safety/policy/403 refusals, and metadata-only 0600 audit logging.
type guardedBackfillModel struct {
	backend       backfillBackend
	provider      string
	expectedModel string
	maxCalls      int
	auditLogPath  string

	mu         sync.Mutex
	callsUsed  int
	seq        int
	halted     bool
	haltReason string
}

func (g *guardedBackfillModel) appendAudit(entry backfillAuditEntry) {
	p := strings.TrimSpace(g.auditLogPath)
	if p == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func (g *guardedBackfillModel) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	t0 := time.Now().UTC()
	g.mu.Lock()
	if g.halted {
		reason := g.haltReason
		g.mu.Unlock()
		return model.Response{}, fmt.Errorf("%w: %s", model.ErrPaused, reason)
	}
	if g.maxCalls > 0 && g.callsUsed >= g.maxCalls {
		g.halted = true
		g.haltReason = fmt.Sprintf("max model calls budget (%d) reached", g.maxCalls)
		g.seq++
		seq := g.seq
		g.mu.Unlock()
		g.appendAudit(backfillAuditEntry{
			Seq:         seq,
			StartedUTC:  t0.Format(time.RFC3339Nano),
			FinishedUTC: time.Now().UTC().Format(time.RFC3339Nano),
			Step:        r.Step,
			Provider:    g.provider,
			ReqModel:    g.expectedModel,
			Status:      "budget_exceeded",
			ErrorKind:   "max_calls",
		})
		return model.Response{}, fmt.Errorf("%w: %s", model.ErrPaused, g.haltReason)
	}
	g.callsUsed++
	g.seq++
	seq := g.seq
	g.mu.Unlock()

	resp, meta, err := g.backend.CompleteWithMeta(ctx, r)
	t1 := time.Now().UTC()

	// Do not charge pure local cache hits against API budget.
	if err == nil && meta.CacheHit {
		g.mu.Lock()
		if g.callsUsed > 0 {
			g.callsUsed--
		}
		g.mu.Unlock()
	}

	audit := backfillAuditEntry{
		Seq:           seq,
		StartedUTC:    t0.Format(time.RFC3339Nano),
		FinishedUTC:   t1.Format(time.RFC3339Nano),
		DurationMS:    t1.Sub(t0).Milliseconds(),
		Step:          r.Step,
		Provider:      g.provider,
		ReqModel:      g.expectedModel,
		ActualModel:   meta.ActualModel,
		StopReason:    meta.StopReason,
		InTokens:      meta.InTokens,
		CacheReadTok:  meta.CacheReadTok,
		CacheWriteTok: meta.CacheWriteTok,
		OutTokens:     meta.OutTokens,
		CacheHit:      meta.CacheHit,
	}

	if err != nil {
		if errors.Is(err, model.ErrRefused) || isBackfillSafetyOrToSRefusal(err.Error(), meta.StopReason) {
			g.mu.Lock()
			g.halted = true
			g.haltReason = "safety/ToS refusal halt (zero retries)"
			g.mu.Unlock()
			audit.Status = "refusal_halt"
			audit.ErrorKind = "tos_or_safety_refusal"
			g.appendAudit(audit)
			return model.Response{}, fmt.Errorf("%w: safety/ToS refusal halt: %v", model.ErrPaused, err)
		}
		audit.Status = "error"
		if isBackfillFatalProviderErr(err) {
			g.mu.Lock()
			g.halted = true
			g.haltReason = "fatal provider error"
			g.mu.Unlock()
			audit.ErrorKind = "provider_fatal"
			g.appendAudit(audit)
			return model.Response{}, fmt.Errorf("%w: %v", model.ErrPaused, err)
		}
		audit.ErrorKind = "call_error"
		g.appendAudit(audit)
		return model.Response{}, err
	}

	actual := strings.TrimSpace(resp.Model)
	if actual == "" {
		actual = meta.ActualModel
	}
	audit.ActualModel = actual
	if g.expectedModel != "" && actual != "" && !strings.EqualFold(actual, g.expectedModel) {
		g.mu.Lock()
		g.halted = true
		g.haltReason = fmt.Sprintf("actual model mismatch (want %s, got %s)", g.expectedModel, actual)
		g.mu.Unlock()
		audit.Status = "model_mismatch"
		audit.ErrorKind = "model_mismatch"
		g.appendAudit(audit)
		return model.Response{}, fmt.Errorf("%w: %s", model.ErrPaused, g.haltReason)
	}

	audit.Status = "ok"
	g.appendAudit(audit)
	return resp, nil
}

func buildBackfillCLIModel(cfg backfillTriggersConfig) model.Model {
	if cfg.Model != nil {
		return cfg.Model
	}
	mdl := strings.TrimSpace(cfg.ModelName)
	if cfg.DetOnly || mdl == "" {
		return nil
	}
	conc := cfg.Concurrency
	if conc <= 0 || conc > model.LimitConcurrent {
		conc = model.LimitConcurrent
	}
	rpm := cfg.RPM
	if rpm <= 0 || rpm > model.LimitPerMinute {
		rpm = model.LimitPerMinute
	}
	limiter := &model.Limiter{
		Concurrent: conc,
		PerMinute:  rpm,
	}
	piCmd := strings.TrimSpace(cfg.PiCommand)
	if piCmd == "" {
		piCmd = "pi"
	}
	thinking := strings.TrimSpace(cfg.PiThinking)
	if thinking == "" {
		thinking = "off"
	}

	var exts []string
	for _, raw := range cfg.PiExtensions {
		if ep := strings.TrimSpace(raw); ep != "" {
			exts = append(exts, ep)
		}
	}

	var backend backfillBackend
	if len(exts) > 0 {
		backend = &piExtJSONModel{
			Command:    piCmd,
			Provider:   strings.TrimSpace(cfg.PiProvider),
			ModelName:  mdl,
			Extensions: exts,
			Thinking:   thinking,
			CacheDir:   strings.TrimSpace(cfg.CacheDir),
			Limit:      limiter,
		}
	} else {
		backend = piModelAdapter{
			pi: model.Pi{
				Command:  piCmd,
				Provider: strings.TrimSpace(cfg.PiProvider),
				Models:   map[model.Tier]string{model.Small: mdl},
				Thinking: thinking,
				CacheDir: strings.TrimSpace(cfg.CacheDir),
				Limit:    limiter,
				Tries:    1,
			},
		}
	}

	return &guardedBackfillModel{
		backend:       backend,
		provider:      strings.TrimSpace(cfg.PiProvider),
		expectedModel: mdl,
		maxCalls:      cfg.MaxCalls,
		auditLogPath:  strings.TrimSpace(cfg.AuditLogPath),
	}
}

func resolveBackfillPaths(stateArg, ledgerArg string) (stateDir, stateFile, ledgerFile string, err error) {
	stateArg = strings.TrimSpace(stateArg)
	if stateArg == "" {
		return "", "", "", errors.New("-state is required")
	}
	fi, statErr := os.Stat(stateArg)
	if statErr != nil {
		return "", "", "", fmt.Errorf("stat -state %s: %w", stateArg, statErr)
	}
	if fi.IsDir() {
		stateDir = stateArg
		stateFile = filepath.Join(stateDir, "state.json")
	} else {
		stateFile = stateArg
		stateDir = filepath.Dir(stateArg)
	}
	ledgerFile = strings.TrimSpace(ledgerArg)
	if ledgerFile == "" {
		cand := filepath.Join(stateDir, ledger.File)
		if _, err := os.Stat(cand); err == nil {
			ledgerFile = cand
		}
	}
	return stateDir, stateFile, ledgerFile, nil
}

// buildStandingIDsForTriggerCompile computes the exact standing ID set for stateDir/st/ls as of asOfDay
// (matching memsrc.StandingIDs / serve standing selection so standing rules are excluded from 2A triggers).
func buildStandingIDsForTriggerCompile(
	stateDir string,
	st *store.State,
	ls *ledger.State,
	asOfDay string,
	residentBytes int,
	pol ledger.Policy,
) map[string]bool {
	if st == nil {
		return nil
	}
	if residentBytes <= 0 {
		residentBytes = memsrc.BudgetTier4K
	}
	var extras []memsrc.Extra
	if stateDir != "" {
		if oh, err := overview.Open(stateDir); err == nil && oh != nil {
			if ov := oh.Snapshot(); ov != nil {
				extras = append(extras, overview.Exits(ov)...)
			}
		}
	}
	var carrier memsrc.Extra
	if ls != nil {
		carrier.LedgerItems = ls.ExportResidentWithPolicy(st, asOfDay, pol)
	}
	if stateDir != "" {
		if pt, err := portrait.LoadExisting(stateDir); err == nil && pt != nil {
			pv := pt.ExportView()
			if pv.BioOverview != "" || len(pv.Claims) > 0 {
				carrier.Portrait = &pv
			}
		}
	}
	if len(carrier.LedgerItems) > 0 || carrier.Portrait != nil {
		extras = append(extras, carrier)
	}
	ids := memsrc.StandingIDs(st, extras, residentBytes, asOfDay)
	memsrc.ClearPagePoolCache()
	return ids
}

func compiledRulesToBoundarySpecs(compiled []curate.CompiledTriggerRule) []TriggerRuleSpec {
	out := make([]TriggerRuleSpec, 0, len(compiled))
	for i, c := range compiled {
		if c.Spec == nil || c.Wire == nil || len(c.Wire.Clauses) == 0 {
			continue
		}
		out = append(out, TriggerRuleSpec{
			RuleID:    c.RuleID,
			FirstSeen: c.FirstSeen,
			Rank:      c.Rank,
			Order:     i + 1,
			Facet:     c.Facet,
			TextBytes: c.TextBytes,
			Basis:     c.Spec.Basis,
			Triggers: entry.TriggerSpec{
				V:            c.Wire.V,
				Priority:     c.Wire.Priority,
				Clauses:      c.Wire.Clauses,
				Basis:        c.Spec.Basis,
				Source:       c.Spec.Source,
				EstRate:      c.Spec.EstRate,
				Demoted:      c.Spec.Demoted,
				DemoteReason: c.Spec.DemoteReason,
			},
		})
	}
	return out
}

func runBackfillTriggers(ctx context.Context, cfg backfillTriggersConfig) (*curate.TriggerCompileReport, error) {
	if d := strings.TrimSpace(cfg.AsOfDay); d != "" {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return nil, fmt.Errorf("invalid -as-of %q (want YYYY-MM-DD): %w", d, err)
		}
	}
	stateDir, stateFile, ledgerFile, err := resolveBackfillPaths(cfg.StateArg, cfg.LedgerPath)
	if err != nil {
		return nil, err
	}
	activeModel := buildBackfillCLIModel(cfg)
	if !cfg.DetOnly && activeModel == nil {
		return nil, errors.New("no model configured for offline backfill-triggers; pass -det-only for 0-model deterministic fallback or -model to enable pi gateway backend")
	}

	pol := ledger.DefaultPolicy()
	if strings.TrimSpace(cfg.PromoteMode) != "" {
		mode, err := resolvePromoteMode(cfg.PromoteMode)
		if err != nil {
			return nil, err
		}
		pol.StandingAutoPromoteMode = mode
	}

	var (
		st      *store.State
		stStore *store.Store
		release func()
	)
	if cfg.DryRun {
		st, err = readState(stateFile)
		if err != nil {
			return nil, err
		}
	} else {
		stStore, err = store.Open(stateDir)
		if err != nil {
			return nil, err
		}
		release, err = stStore.AcquireCold()
		if err != nil {
			return nil, err
		}
		defer release()
		st = stStore.S
	}

	ls, err := loadLedgerFile(ledgerFile)
	if err != nil {
		return nil, err
	}

	standingIDs := buildStandingIDsForTriggerCompile(stateDir, st, ls, cfg.AsOfDay, cfg.ResidentBytes, pol)

	compileOpts := curate.TriggerCompileOptions{
		Model:          activeModel,
		DetOnly:        cfg.DetOnly,
		DryRun:         cfg.DryRun,
		AsOfDay:        cfg.AsOfDay,
		StandingIDs:    standingIDs,
		ResidentBytes:  cfg.ResidentBytes,
		LedgerPolicy:   &pol,
		MaxPopulation:  cfg.MaxPopulation,
		MaxRuleRate:    cfg.MaxRuleRate,
		MaxTotalRate:   cfg.MaxTotalRate,
		BatchSize:      cfg.BatchSize,
		ForceRecompile: cfg.ForceRecompile,
	}
	if !cfg.Quiet {
		compileOpts.Logf = func(format string, args ...any) {
			fmt.Fprintf(os.Stderr, "[backfill-triggers] "+format+"\n", args...)
		}
	}
	if stStore != nil {
		compileOpts.MutateEntry = stStore.MutateEntry
	}

	rep, err := curate.NewRuleTriggerCompiler(compileOpts).Compile(ctx, st, ls)
	if err != nil {
		return nil, err
	}

	if !cfg.DryRun && (rep.PersistedUpdates > 0 || rep.StaleEntryTriggersCleared > 0) {
		if ls != nil && ledgerFile != "" {
			ls.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			if err := ledger.SaveState(filepath.Dir(ledgerFile), ls); err != nil {
				return nil, fmt.Errorf("save ledger-state.json: %w", err)
			}
		}
		if stStore != nil {
			if err := stStore.Save(); err != nil {
				return nil, fmt.Errorf("save state.json: %w", err)
			}
		}
	}

	rawReport, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	if !cfg.Quiet {
		fmt.Println(string(rawReport))
	}
	if p := strings.TrimSpace(cfg.OutPath); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, rawReport, 0o600); err != nil {
			return nil, fmt.Errorf("write -out: %w", err)
		}
	}
	if p := strings.TrimSpace(cfg.ExportTriggers); p != "" {
		exported := compiledRulesToBoundarySpecs(rep.Compiled)
		rawExp, err := json.MarshalIndent(exported, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, rawExp, 0o600); err != nil {
			return nil, fmt.Errorf("write -export-triggers: %w", err)
		}
	}
	return rep, nil
}

func backfillTriggersCmd(args []string) error {
	fs := flag.NewFlagSet("backfill-triggers", flag.ContinueOnError)
	stateArg := fs.String("state", "", "state directory or state.json path (required)")
	ledgerPath := fs.String("ledger", "", "optional ledger-state.json path (defaults to <stateDir>/ledger-state.json)")
	dryRun := fs.Bool("dry-run", false, "compile and report without modifying state.json or ledger-state.json")
	detOnly := fs.Bool("det-only", false, "0-model deterministic fallback only (zero momentWords)")
	asOf := fs.String("as-of", "", "optional strict as-of cutoff day (YYYY-MM-DD; admits only first_seen < as-of)")
	residentBytes := fs.Int("resident-bytes", memsrc.BudgetTier4K, "standing budget in bytes used to exclude standing rules")
	promoteMode := addPromoteModeFlag(fs)
	maxPop := fs.Int("max-pop", curate.DefaultTriggerMaxPopulation, "population hard cap (default 400)")
	maxRate := fs.Float64("max-rate", curate.DefaultTriggerMaxRuleRate, "per-rule max trigger rate p_hat_i (default 0.005)")
	maxTotalRate := fs.Float64("max-total-rate", curate.DefaultTriggerMaxTotalRate, "global max expected triggers per turn sum(p_hat_i) (default 2.5)")
	batchSize := fs.Int("batch-size", curate.DefaultTriggerBatchSize, "rules per model compile batch (default 25; ~16 calls for 400 rules)")
	force := fs.Bool("force", false, "ignore Basis cache and recompile all admitted non-user rules")
	outPath := fs.String("out", "", "optional path (0600) to write privacy-safe JSON compile report")
	exportPath := fs.String("export-triggers", "", "optional path (0600) to write compiled TriggerRuleSpec JSON for hardeval trigger-boundary")
	modelName := fs.String("model", "", "optional model ID via local pi gateway (empty = 0-model; requires -det-only)")
	piProvider := fs.String("pi-provider", "", "optional pi --provider name when -model is set")
	piCmd := fs.String("pi-cmd", "pi", "pi command path when -model is set")
	piExtension := fs.String("pi-extension", "", "optional comma-separated pi -e extension path(s) loaded alongside --no-extensions")
	piThinking := fs.String("pi-thinking", "off", "pi --thinking level when -model is set (default off)")
	cacheDir := fs.String("cache-dir", "", "optional request cache directory for -model runs")
	maxCalls := fs.Int("max-calls", defaultBackfillMaxCalls, "hard cap on model API calls when -model is set (default 20)")
	concurrency := fs.Int("concurrency", model.LimitConcurrent, "max concurrent model calls when -model is set (clamped <= 4)")
	rpm := fs.Int("rpm", model.LimitPerMinute, "max model calls per minute when -model is set (clamped <= 20)")
	auditLog := fs.String("audit-log", "", "optional 0600 metadata-only JSONL audit log path for model calls")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var piExts []string
	if rawExt := strings.TrimSpace(*piExtension); rawExt != "" {
		for _, part := range strings.Split(rawExt, ",") {
			if ep := strings.TrimSpace(part); ep != "" {
				piExts = append(piExts, ep)
			}
		}
	}
	_, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
		StateArg:       *stateArg,
		LedgerPath:     *ledgerPath,
		DryRun:         *dryRun,
		DetOnly:        *detOnly,
		AsOfDay:        *asOf,
		ResidentBytes:  *residentBytes,
		PromoteMode:    *promoteMode,
		MaxPopulation:  *maxPop,
		MaxRuleRate:    *maxRate,
		MaxTotalRate:   *maxTotalRate,
		BatchSize:      *batchSize,
		ForceRecompile: *force,
		OutPath:        *outPath,
		ExportTriggers: *exportPath,
		ModelName:      *modelName,
		PiProvider:     *piProvider,
		PiCommand:      *piCmd,
		PiExtensions:   piExts,
		PiThinking:     *piThinking,
		CacheDir:       *cacheDir,
		MaxCalls:       *maxCalls,
		Concurrency:    *concurrency,
		RPM:            *rpm,
		AuditLogPath:   *auditLog,
	})
	return err
}
