package main

import (
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/vault"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func requireCopy(t *testing.T, view *wire.View, id, text string, sensitive bool) {
	t.Helper()
	a := findAction(view, id)
	if a == nil || a.Copy == nil || a.Copy.Text != text || a.Copy.Sensitive != sensitive || a.Copy.Toast == "" {
		t.Fatalf("missing or wrong copy action %s", id)
	}
	clear := a.Copy.ClearAfterSeconds
	if sensitive && (clear == nil || *clear != 60) || !sensitive && clear != nil {
		t.Fatalf("wrong clipboard lifetime for %s", id)
	}
}

func TestNativeCopyAndLegacyFallback(t *testing.T) {
	h := startVaultHost(t, "en", func(svc *vault.Service) {
		seedSampleVault(t)(svc)
		o, _ := svc.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
		if _, err := svc.SetSensitivity(vault.ActorOwnerUI, o.Version, vault.SensitivityChange{RecordID: "rec_phone", FieldKey: "phone", Level: vault.L3}); err != nil {
			t.Fatal(err)
		}
	})
	p := wire.UIParams{Contribution: "personal-profile", Placement: wire.PlacementNavPage, Size: wire.SizeFull, UIVersion: 18, ViewerDeviceID: testDeviceID}
	render := func(st pageState) *wire.View {
		p.State = ext.EncodeState(st)
		var v wire.View
		if err := h.host.Call("ui.render", p, &v); err != nil {
			t.Fatal(err)
		}
		assertValidView(t, &v)
		return &v
	}
	v := render(pageState{})
	requireCopy(t, v, "copy:mc-row-name", "示例收件人", false)
	requireCopy(t, v, "copy:mc-row-phone", "00012345678", true)
	v = render(pageState{Screen: screenRecord, ID: "rec_addr"})
	requireCopy(t, v, "copy:bundle", "示例收件人 00012345678 北京市北京市朝阳区示例路42号8楼", false)
	requireCopy(t, v, "copy:rfield-detail", "示例路42号8楼", false)
	st := pageState{Screen: screenRecord, ID: "rec_inv", Reveal: true}
	v = render(st)
	requireCopy(t, v, "copy:rfield-title", "示例科技有限公司", false)
	requireCopy(t, v, "copy:rfield-bank_account", "6222000000009999", true)
	if a := findAction(v, "copy:bundle"); a == nil || a.Copy == nil || !strings.Contains(a.Copy.Text, "6222000000009999") || !a.Copy.Sensitive || a.Copy.ClearAfterSeconds == nil || *a.Copy.ClearAfterSeconds != 60 || viewCodeText(v) != "" {
		t.Fatal("mixed preset must use protected native copy")
	}
	p.ViewerDeviceID = ""
	v = render(st)
	assertValidView(t, v, "6222000000009999")
	if findAction(v, "copy:rfield-bank_account") != nil {
		t.Fatal("unverified viewer received high sensitivity copy")
	}
	p.ViewerDeviceID = testDeviceID
	p.UIVersion = 17
	v = render(st)
	if findAction(v, "copy:") != nil || !strings.Contains(viewCodeText(v), "6222000000009999") {
		t.Fatal("legacy copy fallback lost")
	}
}

func TestEditSheetRoundTrip(t *testing.T) {
	h := startVaultHost(t, "en", seedSampleVault(t))
	for _, action := range []string{"nav:mycard_edit", "nav:record_edit:rec_addr", "side:record_new"} {
		p := wire.UIParams{Contribution: "personal-profile", Placement: wire.PlacementNavPage, Size: wire.SizeFull, UIVersion: 18, ViewerDeviceID: testDeviceID, Action: action, State: ext.EncodeState(pageState{Query: "work"})}
		var res wire.ActionResult
		if err := h.host.Call("ui.action", p, &res); err != nil || res.Push == nil || res.Push.UI != "declarative" || res.Push.Presentation != wire.PushPresentationSheet || res.View != nil {
			t.Fatalf("open %s: %v", action, err)
		}
		p.Contribution, p.Placement, p.State, p.Action = res.Push.UI, wire.PlacementExtensionPage, res.Push.State, ""
		var v wire.View
		if err := h.host.Call("ui.render", p, &v); err != nil {
			t.Fatal(err)
		}
		assertValidView(t, &v)
		if v.Layout == wire.LayoutSplit || v.Search != nil {
			t.Fatal("sheet repeated the parent workspace")
		}
		if action == "side:record_new" {
			p.State, p.Action = v.State, "pick_template:custom"
			res = wire.ActionResult{}
			if err := h.host.Call("ui.action", p, &res); err != nil || res.View == nil {
				t.Fatal("template selection in sheet", err)
			}
			v = *res.View
			assertValidView(t, &v)
			if f := findField(&v, "f_entries"); f == nil || f.Span != wire.ComponentSpanFull {
				t.Fatal("entries must span the full width")
			}
		}
		key := "record-form-core"
		if action == "nav:mycard_edit" {
			key = "mc-form-sec"
		} else {
			extra := findSection(&v, "record-form-more")
			if extra == nil || extra.Collapsible != wire.SectionFoldFlagTrue || extra.Collapsed != wire.SectionFoldFlagTrue || findSection(&v, "record-form-save") == nil {
				t.Fatal("optional settings should be folded with save visible")
			}
		}
		form := findSection(&v, key)
		if form == nil || form.Columns != 2 || form.Link == nil {
			t.Fatalf("missing compact form %s", key)
		}
		if action == "side:record_new" {
			p.State, p.Action, p.Values = v.State, "save_record", map[string]string{"f_entries": "Code: sample"}
			res = wire.ActionResult{}
			if err := h.host.Call("ui.action", p, &res); err != nil || !res.Pop || res.Toast == "" {
				t.Fatalf("save should pop the sheet: %v", err)
			}
			continue
		}
		p.State, p.Action = v.State, form.Link.Action.ID
		res = wire.ActionResult{}
		if err := h.host.Call("ui.action", p, &res); err != nil || !res.Pop {
			t.Fatalf("cancel should return to parent: %v", err)
		}
	}
}
