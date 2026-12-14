package main

import (
	"bytes"
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/store"
	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/vault"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Keep read-only DTOs separate from the owner/editor models. Queries can run
// without a gesture and never request Reveal, even on a paired device.
type bundleOverview struct {
	Status       string              `json:"status"`
	KeyMode      string              `json:"key_mode"`
	Locale       string              `json:"locale"`
	Version      uint64              `json:"version"`
	MyCard       *bundleCard         `json:"my_card,omitempty"`
	Counts       map[string]int      `json:"counts"`
	Records      []bundleSummary     `json:"records"`
	ExpiryAlerts []vault.ExpiryAlert `json:"expiry_alerts"`
	Subjects     []vault.Subject     `json:"subjects"`
	Templates    []bundleTemplate    `json:"templates"`
}

type bundleCard struct {
	PublicSummary    string        `json:"public_summary"`
	IdentityID       string        `json:"identity_id,omitempty"`
	ContactID        string        `json:"contact_id,omitempty"`
	AddressID        string        `json:"address_id,omitempty"`
	AddressSensitive bool          `json:"address_sensitive,omitempty"`
	Fields           []bundleField `json:"fields"`
}

type bundleSummary struct {
	ID         string            `json:"id"`
	TemplateID string            `json:"template_id"`
	SubjectID  string            `json:"subject_id"`
	Title      string            `json:"title"`
	Pinned     bool              `json:"pinned"`
	Preview    string            `json:"preview"`
	MaxLevel   vault.Sensitivity `json:"max_level"`
}

type bundleRecord struct {
	bundleSummary
	Version uint64            `json:"version"`
	Subject vault.Subject     `json:"subject"`
	Level   vault.Sensitivity `json:"level"`
	Fields  []bundleField     `json:"fields"`
	Presets []bundlePreset    `json:"presets"`
}

type bundleField struct {
	Key       string            `json:"key"`
	Label     string            `json:"label"`
	Level     vault.Sensitivity `json:"level"`
	Display   string            `json:"display"`
	Copyable  bool              `json:"copyable"`
	Sensitive bool              `json:"sensitive"`
}

type bundlePreset struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Fields    []string `json:"fields"`
	Sensitive bool     `json:"sensitive"`
}

type bundleTemplate struct {
	ID     string            `json:"id"`
	Label  string            `json:"label"`
	Fields []bundleFieldSpec `json:"fields"`
}

type bundleFieldSpec struct {
	Key          string            `json:"key"`
	Label        string            `json:"label"`
	Type         vault.FieldType   `json:"type"`
	DefaultLevel vault.Sensitivity `json:"default_level"`
}

type recordID struct {
	ID string `json:"id"`
}

func bundleParams(raw []byte, target any) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	return raw[0] == '{' && json.Unmarshal(raw, target, json.RejectUnknownMembers(true)) == nil
}

func bundleError(err error) error {
	switch {
	case isConflictError(err):
		return &ext.Error{Code: "conflict", Message: "The vault changed. Refresh before saving."}
	case errors.Is(err, vault.ErrNotFound):
		return &ext.Error{Code: "not_found", Message: "Item not found."}
	case errors.Is(err, vault.ErrInUse):
		return &ext.Error{Code: "in_use", Message: "This item is still referenced."}
	case errors.Is(err, vault.ErrConfirmationRequired):
		return &ext.Error{Code: "confirmation_required", Message: "Confirm disclosure in chat first."}
	case errors.Is(err, vault.ErrForbidden):
		return &ext.Error{Code: "forbidden", Message: "Action not permitted."}
	case errors.Is(err, store.ErrLocked):
		return &ext.Error{Code: "locked", Message: "Unlock Personal Profile first."}
	case errors.Is(err, store.ErrDirSync):
		return &ext.Error{Code: "uncertain", Message: "Vault replaced but directory sync failed. Reload before retrying."}
	case errors.Is(err, store.ErrInvalidKey):
		return &ext.Error{Code: "invalid_key", Message: "Could not unlock the vault."}
	case errors.Is(err, errVaultKeyNotConfigured):
		return &ext.Error{Code: "needs_key", Message: "Configure vault_key first."}
	case errors.Is(err, vault.ErrInvalid), errors.Is(err, store.ErrInvalidPassphrase), errors.Is(err, store.ErrKeyMode):
		return &ext.Error{Code: "invalid", Message: "Invalid operation or parameters."}
	default:
		return &ext.Error{Code: "unavailable", Message: "Could not access Personal Profile."}
	}
}

func (app *vaultApp) bundleQuery(_ context.Context, r *ext.QueryRequest) (*wire.UIQueryResult, error) {
	open, locale := app.snapshot()
	l := langFor(cmp.Or(r.Locale, locale, "zh-Hans"))
	var result any
	switch r.Query {
	case "overview":
		if !bundleParams(r.Params, &struct{}{}) {
			return nil, bundleError(vault.ErrInvalid)
		}
		o, err := app.bundleOverview(open, l)
		if err != nil {
			return nil, bundleError(err)
		}
		result = o
	case "record":
		var params recordID
		if !bundleParams(r.Params, &params) || params.ID == "" {
			return nil, bundleError(vault.ErrInvalid)
		}
		if open.status != vaultReady {
			return nil, bundleError(store.ErrLocked)
		}
		owner, err := open.service.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
		if err != nil {
			return nil, bundleError(err)
		}
		record, ok := findRecord(owner.Records, params.ID)
		if !ok {
			return nil, bundleError(vault.ErrNotFound)
		}
		result = projectRecord(owner, record, l)
	default:
		return nil, bundleError(vault.ErrInvalid)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	// Background queries must not extend the idle unlock window.
	if current, _ := app.snapshot(); current.service != open.service {
		return nil, bundleError(store.ErrLocked)
	}
	return &wire.UIQueryResult{Data: data}, nil
}

func (app *vaultApp) bundleOverview(open openResult, l uiLang) (bundleOverview, error) {
	o := bundleOverview{Status: "needs_key", KeyMode: "manual_key", Locale: l.t("zh-Hans", "en"), Counts: map[string]int{}}
	if open.status == vaultLockedPassphrase {
		o.Status = "locked_passphrase"
		o.KeyMode = "passphrase"
	}
	if open.status != vaultReady {
		return o, nil
	}
	o.Status = "ready"
	app.mu.Lock()
	if open.store.KeyMode() == store.KeyModePassphrase {
		o.KeyMode = "passphrase"
	} else if checkKey(app.vaultKey) != keyReady {
		o.KeyMode = "host_secret"
	}
	app.mu.Unlock()
	data, err := open.service.Overview(vault.ActorOwnerUI, app.currentTime(), expiryAlertWindowDays)
	if err != nil {
		return o, err
	}
	o.Version, o.Subjects, o.ExpiryAlerts = data.Version, data.Subjects, data.Alerts
	for _, t := range vault.RecordTemplates() {
		template := bundleTemplate{ID: t.ID, Label: l.templateName(t.ID)}
		for _, f := range t.Fields {
			template.Fields = append(template.Fields, bundleFieldSpec{f.Key, l.fieldLabel(f.Key, f.Label), f.Type, f.DefaultSensitivity})
		}
		o.Templates = append(o.Templates, template)
		o.Counts[t.ID] = 0
	}
	for _, r := range data.Records {
		o.Counts[r.TemplateID]++
		o.Records = append(o.Records, recordSummary(r))
	}
	card := data.Card
	o.MyCard = &bundleCard{PublicSummary: card.PublicSummary, IdentityID: card.IdentityID, ContactID: card.ContactID, AddressID: card.AddressID}
	if card.AddressID != "" {
		address, _ := findRecord(data.Records, card.AddressID)
		for _, preset := range projectRecord(data.OwnerState, address, l).Presets {
			if preset.ID == "delivery_full" {
				o.MyCard.AddressSensitive = preset.Sensitive
				break
			}
		}
	}
	for _, key := range []string{"name", "gender", "display_name", "phone", "email"} {
		if f, ok := cardField(data.OwnerState, card, key); ok {
			o.MyCard.Fields = append(o.MyCard.Fields, projectField(f, l))
		}
	}
	return o, nil
}

func recordSummary(r vault.RecordInfo) bundleSummary {
	var preview []string
	for _, f := range r.Fields {
		if f.MaskedValue != "****" {
			preview = append(preview, f.MaskedValue)
		}
		if len(preview) == 2 {
			break
		}
	}
	return bundleSummary{ID: r.ID, TemplateID: r.TemplateID, SubjectID: r.SubjectID, Title: r.Title, Pinned: r.Pinned, Preview: strings.Join(preview, " · "), MaxLevel: r.MaxSensitivity}
}

func projectField(f vault.FieldInfo, l uiLang) bundleField {
	return bundleField{
		Key: f.Key, Label: l.fieldLabel(f.Key, f.Label), Level: f.EffectiveSensitivity,
		Display:  cmp.Or(f.PublicValue, f.MaskedValue),
		Copyable: f.EffectiveSensitivity < vault.L3, Sensitive: f.EffectiveSensitivity == vault.L3,
	}
}

func projectRecord(owner vault.OwnerState, r vault.RecordInfo, l uiLang) bundleRecord {
	subject, _ := findSubject(owner.Subjects, r.SubjectID)
	out := bundleRecord{bundleSummary: recordSummary(r), Version: owner.Version, Subject: subject, Level: r.Sensitivity}
	bySemantic := map[string]vault.FieldInfo{}
	for _, f := range r.Fields {
		out.Fields = append(out.Fields, projectField(f, l))
		bySemantic[f.Semantic] = f
	}
	for _, recipe := range r.AvailableRecipes {
		preset := bundlePreset{ID: recipe.ID, Label: l.recipeLabel(recipe.ID)}
		for _, key := range recipe.Fields {
			f := bySemantic[key]
			preset.Fields = append(preset.Fields, f.Key)
			preset.Sensitive = preset.Sensitive || f.EffectiveSensitivity == vault.L3
		}
		out.Presets = append(out.Presets, preset)
	}
	return out
}
