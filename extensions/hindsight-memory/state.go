package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/nwverse/persona/sdk/go/ext"
)

const managedTag = "persona-managed"

type partition struct {
	OwnerID   string `json:"owner_id"`
	SpaceID   string `json:"space_id"`
	DatasetID string `json:"dataset_id"`
}

type scope struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

func validCoordinate(id string) bool {
	return id != "" && id == strings.TrimSpace(id) && len(id) <= 128 && !strings.ContainsFunc(id, unicode.IsControl)
}

func (s scope) valid() bool {
	switch s.Kind {
	case "global", "direction", "project", "task", "personal":
		return validCoordinate(s.ID)
	}
	return false
}

func (s scope) tag() string { return "persona-scope:" + digest(s) }

func validVisibility(v string) bool {
	return v == "assistant_only" || v == "shared_with_workers" || v == "owner_only"
}

type access struct {
	partition
	Scopes     []scope  `json:"scope"`
	Visibility []string `json:"visibility"`
}

func (a access) validate() error {
	if len(a.Scopes) == 0 || len(a.Visibility) == 0 || len(a.Scopes) > 32 || len(a.Visibility) > 3 {
		return errDenied
	}
	for _, s := range a.Scopes {
		if !s.valid() {
			return errDenied
		}
	}
	for _, v := range a.Visibility {
		if !validVisibility(v) {
			return errDenied
		}
	}
	return nil
}

func (a access) permits(s scope, visibility string) bool {
	return slices.Contains(a.Scopes, s) && slices.Contains(a.Visibility, visibility)
}

type sourceRef struct {
	ID       string `json:"source_id"`
	Segment  string `json:"segment,omitempty"`
	Revision uint64 `json:"source_revision"`
}

func (s sourceRef) valid() bool {
	return validCoordinate(s.ID) && (s.Segment == "" || validCoordinate(s.Segment)) && s.Revision > 0
}

func (s sourceRef) documentID() string { return "doc-" + digest([]string{s.ID, s.Segment}) }

type documentRecord struct {
	Source      sourceRef `json:"source"`
	Scope       scope     `json:"scope"`
	Visibility  string    `json:"visibility"`
	Categories  []string  `json:"categories"`
	Digest      string    `json:"digest"`
	ContentHash string    `json:"content_hash"`
	Operations  []string  `json:"operations,omitempty"`
	Uncommitted bool      `json:"uncommitted,omitempty"`
	Purged      bool      `json:"purged,omitempty"`
}

func (d documentRecord) committed() bool { return !d.Uncommitted && !d.Purged }

func (d documentRecord) tags() []string {
	return []string{managedTag, d.Scope.tag(), visibilityTag(d.Visibility), documentTag(d.Source.documentID())}
}

func visibilityTag(v string) string { return "persona-visibility:" + v }
func documentTag(id string) string  { return "persona-document:" + id }

func hasTags(actual, required []string) bool {
	for _, tag := range required {
		if !slices.Contains(actual, tag) {
			return false
		}
	}
	return true
}

type modelRecord struct {
	ID         string   `json:"id"`
	Scope      scope    `json:"scope"`
	Visibility string   `json:"visibility"`
	Revision   uint64   `json:"revision"`
	Digest     string   `json:"digest"`
	Generation uint64   `json:"generation"`
	Operations []string `json:"operations,omitempty"`
}

type receipt struct {
	OperationID       string   `json:"operation_id"`
	Status            string   `json:"status"`
	BankID            string   `json:"bank_id"`
	DocumentID        string   `json:"document_id,omitempty"`
	ModelID           string   `json:"mental_model_id,omitempty"`
	Revision          uint64   `json:"revision,omitempty"`
	ProviderOperation string   `json:"provider_operation_id,omitempty"`
	Verified          []string `json:"verified,omitempty"`
	Pending           []string `json:"pending,omitempty"`
	RebuildRequired   bool     `json:"rebuild_bank_required,omitempty"`
}

type savedReceipt struct {
	Fingerprint string  `json:"fingerprint"`
	Scope       scope   `json:"scope"`
	Visibility  string  `json:"visibility"`
	Result      receipt `json:"receipt"`
}

type intent struct {
	Kind        string          `json:"kind"`
	ID          string          `json:"id"`
	Fingerprint string          `json:"fingerprint"`
	Scope       scope           `json:"scope"`
	Visibility  string          `json:"visibility"`
	DocumentID  string          `json:"document_id,omitempty"`
	ProviderID  string          `json:"provider_id,omitempty"`
	Submitting  bool            `json:"submitting,omitempty"`
	Document    *documentRecord `json:"document,omitempty"`
	Model       *modelRecord    `json:"model,omitempty"`
	Purge       *purgePlan      `json:"purge,omitempty"`
}

type bankState struct {
	Created    bool                      `json:"created"`
	Creating   bool                      `json:"creating,omitempty"`
	Generation uint64                    `json:"generation"`
	Documents  map[string]documentRecord `json:"documents"`
	Models     map[string]modelRecord    `json:"models"`
	Receipts   map[string]savedReceipt   `json:"receipts"`
	Intent     *intent                   `json:"intent,omitempty"`
	Rebuild    bool                      `json:"rebuild_required,omitempty"`
}

type engine struct {
	cfg     config
	client  *hindsightClient
	dir     string
	changed func(string)
}

type bank struct {
	id, path, file string
	lock           *os.File
	state          bankState
	client         *hindsightClient
	changed        func(string)
}

func (e *engine) bankID(p partition) (string, error) {
	if !e.cfg.Enabled || e.client == nil {
		return "", errNotReady
	}
	if p.OwnerID != e.cfg.OwnerID || !spacePattern.MatchString(p.SpaceID) || !validCoordinate(p.DatasetID) {
		return "", errDenied
	}
	return e.cfg.BankPrefix + "-" + digest(p)[:32], nil
}

func (e *engine) openBank(ctx context.Context, p partition, write bool) (*bank, error) {
	if write && !e.cfg.AllowWrites {
		return nil, errDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := e.bankFor(p)
	if err != nil {
		return nil, err
	}
	if err := b.acquire(ctx); err != nil {
		return nil, err
	}
	return b, nil
}

func (e *engine) bankFor(p partition) (*bank, error) {
	id, err := e.bankID(p)
	if err != nil {
		return nil, err
	}
	// Ledgers and operation receipts belong to a single service endpoint.
	file := filepath.Join(e.dir, "banks", digest(e.cfg.Endpoint), id+".json")
	return &bank{id: id, path: "/v1/default/banks/" + id, file: file, client: e.client, changed: e.changed}, nil
}

func (b *bank) loadState() (bankState, error) {
	state := bankState{Documents: map[string]documentRecord{}, Models: map[string]modelRecord{}, Receipts: map[string]savedReceipt{}}
	raw, err := os.ReadFile(b.file)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Documents == nil || state.Models == nil || state.Receipts == nil {
		return bankState{}, stateError()
	}
	return state, nil
}

func stateError() error {
	return &ext.Error{Code: "failed", Message: "The Hindsight operation ledger could not be read or saved."}
}

func (b *bank) acquire(ctx context.Context) error {
	if b.lock != nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(b.file), 0700); err != nil {
		return stateError()
	}
	lock, err := os.OpenFile(b.file+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return stateError()
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return errBusy
	}
	state, err := b.loadState()
	if err != nil {
		_ = lock.Close()
		return err
	}
	b.lock, b.state = lock, state
	return nil
}

func (b *bank) release() {
	if b.lock == nil {
		return
	}
	_ = b.lock.Close()
	b.lock = nil
}

func (b *bank) close() { b.release() }

func (b *bank) update(ctx context.Context, fn func() error) error {
	if err := b.acquire(ctx); err != nil {
		return err
	}
	defer b.release()
	return fn()
}

func (b *bank) save() error {
	raw, err := json.Marshal(b.state)
	if err != nil {
		return stateError()
	}
	f, err := os.CreateTemp(filepath.Dir(b.file), ".ledger-*")
	if err != nil {
		return stateError()
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || os.Rename(f.Name(), b.file) != nil {
		return stateError()
	}
	dir, err := os.Open(filepath.Dir(b.file))
	if err != nil {
		return stateError()
	}
	defer dir.Close()
	if dir.Sync() != nil {
		return stateError()
	}
	return nil
}

func (b *bank) readable() error {
	if b.state.Rebuild || (b.state.Intent != nil && b.state.Intent.Kind != "retain") {
		return errBusy
	}
	return nil
}

func (s bankState) recallable(_ access) bool {
	if s.Rebuild {
		return false
	}
	return s.Intent == nil || s.Intent.Kind == "retain"
}

func (b *bank) previous(id, fingerprint string, s scope, v string) (receipt, bool, error) {
	if !validCoordinate(id) {
		return receipt{}, false, invalid("An operation ID is required.")
	}
	if r, ok := b.state.Receipts[id]; ok {
		if r.Fingerprint != fingerprint || r.Scope != s || r.Visibility != v {
			return receipt{}, false, errConflict
		}
		return r.Result, true, nil
	}
	if b.state.Rebuild {
		return receipt{OperationID: id, BankID: b.id, Status: "pending", RebuildRequired: true, Pending: []string{"bank_rebuild"}}, true, nil
	}
	if p := b.state.Intent; p != nil && (p.ID != id || p.Fingerprint != fingerprint) {
		return receipt{}, false, errBusy
	}
	return receipt{}, false, nil
}

func (b *bank) pending(reason string) receipt {
	p := b.state.Intent
	r := receipt{OperationID: p.ID, BankID: b.id, Status: "pending", DocumentID: p.DocumentID, ProviderOperation: p.ProviderID, Pending: []string{reason}, RebuildRequired: b.state.Rebuild}
	if p.Document != nil {
		r.Revision = p.Document.Source.Revision
	}
	if p.Model != nil {
		r.ModelID, r.Revision = p.Model.ID, p.Model.Revision
	}
	return r
}

func (b *bank) finish(r receipt) (receipt, error) {
	p := b.state.Intent
	r.OperationID, r.BankID, r.Status = p.ID, b.id, "complete"
	b.state.Receipts[p.ID] = savedReceipt{Fingerprint: p.Fingerprint, Scope: p.Scope, Visibility: p.Visibility, Result: r}
	b.state.Intent = nil
	if err := b.save(); err != nil {
		return receipt{}, err
	}
	if b.changed != nil {
		b.changed(p.Kind + "_complete")
	}
	return r, nil
}

func (b *bank) begin(p *intent) error {
	b.state.Intent = p
	if err := b.save(); err != nil {
		return err
	}
	if b.changed != nil {
		b.changed(p.Kind + "_pending")
	}
	return nil
}

func (e *engine) deadline(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, time.Duration(e.cfg.TimeoutSeconds)*time.Second)
}
