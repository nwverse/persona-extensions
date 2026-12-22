// Command hindsight-memory connects Persona's memory source to Hindsight.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

//go:embed persona-extension.json
var authorManifest []byte

var manifest = pluginkit.PackagedManifest(authorManifest)

const extensionID = "hindsight-memory"
const version = "0.1.5"

type hostCapabilityMethod struct {
	Contribution string `json:"contribution"`
	Name         string `json:"name"`
	Version      int    `json:"version"`
}

type hostCapability struct {
	Name    string                 `json:"name"`
	Methods []hostCapabilityMethod `json:"methods"`
}

var memoryEntriesHostCapabilities = []hostCapability{{
	Name:    "memory.entries.contract",
	Methods: []hostCapabilityMethod{{Contribution: "memory", Name: "memory.entries", Version: 2}},
}}

// initializeCapabilityWriter adds the additive v2 capability acknowledgement
// without changing any other extension protocol response.
type initializeCapabilityWriter struct {
	dst     io.Writer
	pending []byte
}

func (w *initializeCapabilityWriter) Write(p []byte) (int, error) {
	n := len(p)
	w.pending = append(w.pending, p...)
	for {
		index := bytes.IndexByte(w.pending, '\n')
		if index < 0 {
			break
		}
		line := w.pending[:index+1]
		if _, err := w.dst.Write(injectMemoryEntriesCapability(line)); err != nil {
			return 0, err
		}
		w.pending = w.pending[index+1:]
	}
	return n, nil
}

func (w *initializeCapabilityWriter) flush() error {
	if len(w.pending) == 0 {
		return nil
	}
	_, err := w.dst.Write(w.pending)
	w.pending = nil
	return err
}

func injectMemoryEntriesCapability(line []byte) []byte {
	var frame map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimSpace(line), &frame) != nil || frame["error"] != nil {
		return line
	}
	rawResult, ok := frame["result"]
	if !ok {
		return line
	}
	var result map[string]json.RawMessage
	if json.Unmarshal(rawResult, &result) != nil {
		return line
	}
	var protocol int
	var id, resultVersion string
	if json.Unmarshal(result["protocol"], &protocol) != nil ||
		json.Unmarshal(result["id"], &id) != nil ||
		json.Unmarshal(result["version"], &resultVersion) != nil ||
		protocol != ext.Protocol || id != extensionID || resultVersion != version {
		return line
	}
	if _, exists := result["host_capabilities"]; exists {
		return line
	}
	capabilities, err := json.Marshal(memoryEntriesHostCapabilities)
	if err != nil {
		return line
	}
	result["host_capabilities"] = capabilities
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return line
	}
	frame["result"] = resultJSON
	frameJSON, err := json.Marshal(frame)
	if err != nil {
		return line
	}
	return append(frameJSON, '\n')
}

func protocolManifest(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || (fields["tags"] == nil && fields["icon"] == nil) {
		return raw
	}
	delete(fields, "tags")
	delete(fields, "icon")
	result, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return result
}

func main() {
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	p := program(nil)
	if len(os.Args) > 1 && os.Args[1] == "manifest" && len(p.Manifest) > 0 {
		_, _ = os.Stdout.Write(append(protocolManifest(p.Manifest), '\n'))
		return
	}
	writer := &initializeCapabilityWriter{dst: os.Stdout}
	err := ext.Serve(sig, os.Stdin, writer, p)
	if flushErr := writer.flush(); err == nil {
		err = flushErr
	}
	if err != nil && !errors.Is(err, io.EOF) && sig.Err() == nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func program(client *http.Client) ext.Program {
	e := &engine{}
	return ext.Program{
		ID: extensionID, Version: version, Manifest: manifest,
		Init: func(ctx context.Context, in *ext.Init, hub *ext.Hub) (map[string]any, error) {
			var cfg config
			if err := in.Config(&cfg); err != nil {
				return nil, invalid("Invalid Hindsight configuration.")
			}
			key := in.Secrets["api_key"]
			cfg, err := normalizeConfig(cfg, key)
			if err != nil {
				return nil, err
			}
			if !in.On("memory_sources", "memory") || !grantedEndpoint(cfg.Endpoint, in.Granted.Network) {
				cfg.Enabled, cfg.AllowWrites = false, false
			}
			e.cfg = cfg
			if !cfg.Enabled {
				return nil, nil
			}
			if !filepath.IsAbs(in.Info().DataDir) {
				return nil, invalid("Hindsight requires the host's extension data directory.")
			}
			e.dir = in.Info().DataDir
			e.client = newClient(cfg, key, client)
			var generation atomic.Uint64
			e.changed = func(reason string) {
				_ = hub.Notify("memory.changed", map[string]any{"contribution": "memory", "data_generation": generation.Add(1), "reason": reason})
			}
			return nil, nil
		},
		Namespaces: map[string]ext.Handler{
			"memory":   e.handleMemory,
			"settings": settingsCheck,
		},
	}
}

func grantedEndpoint(endpoint string, network []string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return slices.Contains(network, "config:endpoint:http") || (u.Scheme == "https" && slices.Contains(network, "config:endpoint")) || slices.Contains(network, u.Hostname())
}

func settingsCheck(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "check" {
		return nil, ext.UnknownMethod("settings." + method)
	}
	var p wire.SettingsCheckParams
	var cfg config
	if json.Unmarshal(raw, &p) != nil || json.Unmarshal(p.Config, &cfg) != nil {
		return wire.SettingsCheckResult{Error: "Invalid Hindsight configuration."}, nil
	}
	key := p.Secrets["api_key"]
	cfg, err := normalizeConfig(cfg, key)
	if err != nil {
		return wire.SettingsCheckResult{Error: err.Error()}, nil
	}
	if !cfg.Enabled {
		return wire.SettingsCheckResult{Ok: true}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c := newClient(cfg, key, ext.SettingsCheckClient(p))
	// The bank list is authenticated, unlike the public health probe. The
	// check does not create a bank or retain/query any memory.
	var probe struct {
		Total *int `json:"total"`
	}
	if err := c.request(ctx, http.MethodGet, "/v1/default/banks?limit=1", nil, &probe); err != nil || probe.Total == nil {
		return wire.SettingsCheckResult{Error: "Cannot access the configured Hindsight service. Check the endpoint and API key."}, nil
	}
	return wire.SettingsCheckResult{Ok: true}, nil
}

type receiptRequest struct {
	access
	OperationID string `json:"operation_id"`
}

func (e *engine) operationReceipt(ctx context.Context, p receiptRequest) (receipt, error) {
	if err := p.access.validate(); err != nil {
		return receipt{}, err
	}
	if !validCoordinate(p.OperationID) {
		return receipt{}, invalid("An operation ID is required.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.openBank(ctx, p.partition, false)
	if err != nil {
		return receipt{}, err
	}
	defer b.close()
	if r, ok := b.state.Receipts[p.OperationID]; ok {
		if !p.access.permits(r.Scope, r.Visibility) {
			return receipt{}, errDenied
		}
		return r.Result, nil
	}
	in := b.state.Intent
	if in == nil || in.ID != p.OperationID || !p.access.permits(in.Scope, in.Visibility) {
		return receipt{}, errDenied
	}
	return b.pending("retry_operation"), nil
}

// The v1 manifest advertises only the existing read capability. The local
// candidate v2 methods require explicit negotiation by a trusted host and
// opt-in settings; they are not connector or model tools.
func (e *engine) handleMemory(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method == "entries" {
		var env entriesEnvelope
		if json.Unmarshal(raw, &env) != nil {
			return nil, invalid("Invalid memory.entries parameters.")
		}
		return e.answerEntries(ctx, env)
	}
	var envelope struct {
		Contribution string `json:"contribution"`
		Version      int    `json:"contract_version"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Contribution != "memory" || envelope.Version != 2 {
		return nil, ext.UnknownMethod("memory." + method)
	}
	methods := ext.Methods{
		"retain": safeMethod(e.retain), "recall": safeMethod(e.recall), "reflect": safeMethod(e.reflect),
		"inspect": safeMethod(e.inspect), "mutate": safeMethod(e.mutate), "purge": safeMethod(e.purge), "receipt": safeMethod(e.operationReceipt),
	}
	return methods.For("memory")(ctx, method, raw)
}

func safeMethod[P, R any](f func(context.Context, P) (R, error)) ext.MethodFunc {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var p P
		if json.Unmarshal(raw, &p) != nil {
			return nil, invalid("Invalid memory operation parameters.")
		}
		return f(ctx, p)
	}
}
