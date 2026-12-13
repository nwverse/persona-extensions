package main

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/store"
	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/vault"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	testVaultKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testDeviceID = wire.ViewerDeviceID("dev_0123456789ab")
)

type uiHarness struct {
	t       *testing.T
	host    *exttest.Host
	dataDir string
	locale  string
	viewer  wire.ViewerDeviceID
	state   string
}

func startVaultHost(t *testing.T, locale string, seed func(svc *vault.Service)) *uiHarness {
	return startVaultHostWithApp(t, newVaultApp(), locale, testVaultKey, seed)
}

func startVaultHostWithApp(t *testing.T, app *vaultApp, locale, vaultKey string, seed func(svc *vault.Service)) *uiHarness {
	t.Helper()
	var dataDir string
	host := exttest.StartWith(t, manifest, exttest.Serve(t, programWithApp(app)), func(params *wire.InitializeParams) {
		dataDir = params.Extension.DataDir
		if vaultKey != "" {
			params.Secrets = map[string]string{"vault_key": vaultKey}
		}
		params.Hub.Locale = locale
		if seed != nil {
			st, err := store.Open(dataDir, testVaultKey)
			if err != nil {
				t.Fatal(err)
			}
			seed(vault.NewService(st))
		}
	})
	return &uiHarness{t: t, host: host, dataDir: dataDir, locale: locale, viewer: testDeviceID}
}

func (h *uiHarness) render() *wire.View {
	h.t.Helper()
	params := wire.UIParams{
		Contribution: "personal-profile", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
		UIVersion: 6, Locale: h.locale, ViewerDeviceID: h.viewer, State: h.state,
	}
	var view wire.View
	if err := h.host.Call("ui.render", params, &view); err != nil {
		h.t.Fatalf("ui.render failed: %v", err)
	}
	assertValidView(h.t, &view, testVaultKey[:16], string(testDeviceID))
	h.state = view.State
	return &view
}

func (h *uiHarness) act(action string, values map[string]string) (*wire.ActionResult, *wire.View) {
	h.t.Helper()
	params := wire.UIParams{
		Contribution: "personal-profile", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
		UIVersion: 6, Locale: h.locale, ViewerDeviceID: h.viewer, State: h.state,
		Action: action, Values: values,
	}
	var res wire.ActionResult
	if err := h.host.Call("ui.action", params, &res); err != nil {
		h.t.Fatalf("ui.action(%q) failed: %v", action, err)
	}
	if res.View == nil {
		h.t.Fatalf("ui.action(%q) returned nil view", action)
	}
	assertValidView(h.t, res.View, testVaultKey[:16], string(testDeviceID))
	h.state = res.View.State
	return &res, res.View
}

func seedSampleVault(t *testing.T) func(*vault.Service) {
	return func(svc *vault.Service) {
		must := func(ver uint64, err error) uint64 {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			return ver
		}
		v := uint64(0)
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Subject: &vault.Subject{ID: "subj_self", Kind: vault.Person, Title: "Sample User"},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Subject: &vault.Subject{ID: "subj_org", Kind: vault.Organization, Title: "Example Corp"},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "rec_id", TemplateID: "identity", SubjectID: "subj_self", Title: "本人姓名",
				Alias: "本人", Tags: []string{"常用"},
				Fields: map[string]string{"name": "示例收件人", "alias": "小示"},
			},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "rec_phone", TemplateID: "contact", SubjectID: "subj_self", Title: "工作手机",
				Alias: "手机", Tags: []string{"联系"},
				Fields: map[string]string{"phone": "00012345678", "purpose": "快递"},
			},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "rec_addr", TemplateID: "address", SubjectID: "subj_org", Title: "公司地址",
				Alias: "办公", Tags: []string{"收件"},
				Fields: map[string]string{
					"recipient": "示例收件人", "province": "甲省", "city": "乙市",
					"district": "丙区", "detail": "示例路42号8楼",
				},
			},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "rec_inv", TemplateID: "invoice", SubjectID: "subj_org", Title: "公司开票",
				Alias: "发票", Tags: []string{"财务"},
				Fields: map[string]string{
					"title":           "示例科技有限公司",
					"tax_id":          "TEST00001234",
					"company_address": "甲省乙市丙区示例路42号",
					"company_phone":   "00088881234",
					"bank":            "示例银行高新支行",
					"bank_account":    "6222000000009999",
				},
			},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Profile: &vault.Profile{
				ID: "prof_work_delivery", Title: "公司收件", Alias: "美团快递",
				Tags: []string{"高频", "收件"}, Pinned: true,
				Slots: map[string]vault.Binding{
					"name":     {RecordID: "rec_id", FieldKey: "name"},
					"phone":    {RecordID: "rec_phone", FieldKey: "phone"},
					"province": {RecordID: "rec_addr", FieldKey: "province"},
					"city":     {RecordID: "rec_addr", FieldKey: "city"},
					"district": {RecordID: "rec_addr", FieldKey: "district"},
					"detail":   {RecordID: "rec_addr", FieldKey: "detail"},
				},
			},
		}))
		_ = v
	}
}

func viewCodeText(v *wire.View) string {
	for _, s := range v.Sections {
		for _, it := range s.Items {
			if it.Type == wire.ComponentCode {
				return it.Text
			}
		}
	}
	return ""
}

func findAction(v *wire.View, prefix string) *wire.Action {
	for _, a := range wire.Actions(v) {
		if strings.HasPrefix(a.ID, prefix) {
			return a
		}
	}
	return nil
}

func TestHomePinnedSearchAndCategoryTabs(t *testing.T) {
	h := startVaultHost(t, "zh-Hans", seedSampleVault(t))
	home := h.render()

	// Home view must have pinned section first, live search, category tabs, and NO L2/L3 plaintext.
	raw, _ := json.Marshal(home)
	body := string(raw)
	if home.Search == nil || home.Tabs == nil {
		t.Fatal("home view must include Search and Tabs")
	}
	if len(home.Sections) == 0 || home.Sections[0].Key != "home-pinned" {
		t.Fatalf("expected home-pinned as first section, got %+v", home.Sections)
	}
	if !strings.Contains(body, "公司收件") || !strings.Contains(body, "000****5678") {
		t.Fatal("home must show pinned profile and masked phone summary")
	}
	for _, secret := range []string{"00012345678", "示例路42号8楼", "6222000000009999", "TEST00001234"} {
		if strings.Contains(body, secret) {
			t.Fatalf("home view leaked unmasked secret %q", secret)
		}
	}

	// Category tab filtering.
	for _, tc := range []struct {
		tab      string
		want     string
		wantMiss string
	}{
		{"profiles", "公司收件", "公司开票"},
		{"invoice", "公司开票", "工作手机"},
		{"address", "公司地址", "公司开票"},
		{"contact", "工作手机", "本人姓名"},
		{"identity", "本人姓名", "工作手机"},
		{"all", "公司收件", ""},
	} {
		_, v := h.act("tab", map[string]string{"tab": tc.tab})
		b, _ := json.Marshal(v)
		if !strings.Contains(string(b), tc.want) {
			t.Errorf("tab %q missing %q", tc.tab, tc.want)
		}
		if tc.wantMiss != "" && strings.Contains(string(b), tc.wantMiss) {
			t.Errorf("tab %q unexpectedly contained %q", tc.tab, tc.wantMiss)
		}
	}

	// Live search by alias, tag, district keyword, and last-4 digits.
	for _, tc := range []struct {
		query string
		want  string
	}{
		{"美团", "公司收件"},
		{"财务", "公司开票"},
		{"丙区", "公司地址"},
		{"5678", "工作手机"},
		{"1234", "公司开票"},
	} {
		_, v := h.act("search", map[string]string{"q": tc.query})
		b, _ := json.Marshal(v)
		if !strings.Contains(string(b), tc.want) {
			t.Errorf("search %q missing %q", tc.query, tc.want)
		}
		if strings.Contains(string(b), "00012345678") || strings.Contains(string(b), "6222000000009999") {
			t.Fatalf("search %q leaked plaintext", tc.query)
		}
	}
	// Clear search returns to normal home.
	_, cleared := h.act("clear_search", nil)
	if cleared.Sections[0].Key != "home-pinned" {
		t.Fatalf("clear_search did not restore pinned home: %s", cleared.Sections[0].Key)
	}
}

func TestPhase2FiltersCanShowAll(test *testing.T) {
	page := startVaultHost(test, "en", nil)
	templates := []struct{ id, field string }{
		{"utility_account", "provider"}, {"emergency_health", "emergency_contact_name"},
		{"key_contact", "name"}, {"custom", "category"},
	}
	page.render()
	for _, template := range templates {
		page.act("nav:record_new:"+template.id, nil)
		page.act("save_record", map[string]string{
			"title": "Sample " + template.id, "f_" + template.field: "Test", "subject_id": autoSelfSubjectID,
		})
		page.act("back:home", nil)
	}
	for _, template := range templates {
		_, filtered := page.act("filter", map[string]string{"category": template.id})
		if filtered.Tabs.Value != template.id || filtered.Filter.Value != template.id || len(filtered.Tabs.Items) > 8 {
			test.Fatalf("%s: misleading filter or tab selection: %+v", template.id, filtered.Tabs)
		}
		body := assertValidView(test, filtered)
		for _, other := range templates {
			if strings.Contains(body, "Sample "+other.id) != (template.id == other.id) {
				test.Fatalf("%s: incorrect visibility of %s", template.id, other.id)
			}
		}
		reset := findAction(filtered, "show_all")
		if reset == nil || !strings.Contains(body, "Show all") {
			test.Fatalf("no explicit reset for %s", template.id)
		}
		_, all := page.act(reset.ID, nil)
		if all.Tabs.Value != tabAll || all.Filter.Value != tabAll || findAction(all, "show_all") != nil {
			test.Fatalf("%s: reset did not restore All", template.id)
		}
		body = assertValidView(test, all)
		for _, other := range templates {
			if !strings.Contains(body, "Sample "+other.id) {
				test.Fatalf("%s missing after reset", other.id)
			}
		}
	}
}

func TestRevealMaskingDeviceGateAndPresetCustomCopy(t *testing.T) {
	h := startVaultHost(t, "zh-Hans", seedSampleVault(t))
	h.render()

	// Open pinned delivery profile -> default MUST be masked, no code block, no plaintext.
	_, detail := h.act("open_pinned_profile:prof_work_delivery", nil)
	if code := viewCodeText(detail); code != "" {
		t.Fatalf("expected no code block before reveal, got %q", code)
	}
	raw, _ := json.Marshal(detail)
	if strings.Contains(string(raw), "00012345678") || strings.Contains(string(raw), "示例路42号8楼") {
		t.Fatal("profile detail leaked plaintext before reveal")
	}

	// Reveal without valid viewer_device_id MUST fail closed even with forged Values.
	h.viewer = ""
	res, denied := h.act("reveal:on", map[string]string{"viewer_device_id": string(testDeviceID)})
	if code := viewCodeText(denied); code != "" {
		t.Fatalf("untrusted device revealed code block: %q", code)
	}
	rawDenied, _ := json.Marshal(denied)
	if !strings.Contains(string(rawDenied), "无法确认当前设备身份") || strings.Contains(string(rawDenied), "00012345678") {
		t.Fatalf("expected device denial notice without plaintext; toast=%q", res.Toast)
	}

	// Reveal with invalid device format MUST also fail closed.
	h.viewer = "dev_bad"
	_, denied2 := h.act("reveal:on", nil)
	if code := viewCodeText(denied2); code != "" {
		t.Fatalf("malformed device revealed code block: %q", code)
	}

	// Reveal with valid trusted device succeeds and renders copyable code block for every preset.
	h.viewer = testDeviceID
	_, revealed := h.act("reveal:on", nil)
	if got := viewCodeText(revealed); got != "示例收件人 00012345678 甲省乙市丙区示例路42号8楼" {
		t.Fatalf("delivery_full output: got %q", got)
	}

	// Switch presets on revealed profile.
	for _, tc := range []struct {
		recipe string
		want   string
	}{
		{"address_full", "甲省乙市丙区示例路42号8楼"},
		{"address_detail", "示例路42号8楼"},
		{"phone_only", "00012345678"},
		{"delivery_full", "示例收件人 00012345678 甲省乙市丙区示例路42号8楼"},
	} {
		_, v := h.act("set_recipe", map[string]string{"recipe": tc.recipe})
		if got := viewCodeText(v); got != tc.want {
			t.Errorf("recipe %s: got %q, want %q", tc.recipe, got, tc.want)
		}
	}

	// Switch to custom subset selection and pick only name + detail.
	_, customView := h.act("set_recipe", map[string]string{"recipe": recipeCustom})
	if findAction(customView, "apply_fields") == nil {
		t.Fatal("custom preset must render apply_fields action")
	}
	_, subsetView := h.act("apply_fields", map[string]string{"fields": `["name","detail"]`})
	if got := viewCodeText(subsetView); got != "示例收件人 示例路42号8楼" {
		t.Fatalf("custom subset output: got %q, want %q", got, "示例收件人 示例路42号8楼")
	}

	// If viewer_device_id disappears on the next render with rv:true in state, MUST fail closed!
	h.viewer = ""
	stripped := h.render()
	if code := viewCodeText(stripped); code != "" {
		t.Fatalf("stale rv:true leaked plaintext without trusted device: %q", code)
	}
	rawStripped, _ := json.Marshal(stripped)
	if strings.Contains(string(rawStripped), "示例路42号8楼") {
		t.Fatal("stale rv:true leaked plaintext into view")
	}

	// Verify invoice record presets & custom subset too.
	h.viewer = testDeviceID
	h.act("back:home", nil)
	_, invMasked := h.act("open_record:rec_inv", nil)
	if code := viewCodeText(invMasked); code != "" {
		t.Fatal("invoice record must be masked by default")
	}
	_, invRevealed := h.act("reveal:on", nil)
	if got := viewCodeText(invRevealed); !strings.Contains(got, "抬头：示例科技有限公司") || !strings.Contains(got, "税号：TEST00001234") || !strings.Contains(got, "银行账号：6222000000009999") {
		t.Fatalf("invoice_full output unexpected: %q", got)
	}
	_, invTax := h.act("set_recipe", map[string]string{"recipe": "invoice_tax_id"})
	if got := viewCodeText(invTax); got != "TEST00001234" {
		t.Fatalf("invoice_tax_id output: got %q, want TEST00001234", got)
	}
	h.act("set_recipe", map[string]string{"recipe": recipeCustom})
	_, invSub := h.act("apply_fields", map[string]string{"fields": `["title","tax_id"]`})
	if got := viewCodeText(invSub); got != "抬头：示例科技有限公司\n税号：TEST00001234" {
		t.Fatalf("invoice custom subset: got %q", got)
	}

	// Hide plaintext immediately re-masks.
	_, hidden := h.act("reveal:off", nil)
	if code := viewCodeText(hidden); code != "" {
		t.Fatalf("reveal:off left code block visible: %q", code)
	}
}

func TestSensitivityManagementRequiresConfirmationForL1(t *testing.T) {
	h := startVaultHost(t, "zh-Hans", seedSampleVault(t))
	h.render()

	// Open invoice record (title=L1 default, tax_id=L2 default, bank_account=L3 default) and go to sensitivity manager.
	h.act("open_record:rec_inv", nil)
	_, sensView := h.act("nav:sensitivity:rec_inv", nil)

	// Every action lowering L2/L3 to L1 MUST have non-empty Confirm explaining model context & chat history!
	recL1 := findAction(sensView, "set_sens_confirm:rec_inv::1")
	if recL1 == nil || !strings.Contains(recL1.Confirm, "模型上下文") || !strings.Contains(recL1.Confirm, "聊天历史") {
		t.Fatalf("record L1 action must require explicit chat disclosure confirmation: %+v", recL1)
	}
	taxL1 := findAction(sensView, "set_sens_confirm:rec_inv:tax_id:1")
	if taxL1 == nil || !strings.Contains(taxL1.Confirm, "模型上下文") {
		t.Fatalf("tax_id L2->L1 action must require confirmation: %+v", taxL1)
	}
	bankL1 := findAction(sensView, "set_sens_confirm:rec_inv:bank_account:1")
	if bankL1 == nil || !strings.Contains(bankL1.Confirm, "模型上下文") {
		t.Fatalf("bank_account L3->L1 action must require confirmation: %+v", bankL1)
	}
	// Raising title L1->L2 or lowering bank_account L3->L2 does NOT need chat disclosure confirmation.
	titleL2 := findAction(sensView, "set_sens:rec_inv:title:2")
	if titleL2 == nil || titleL2.Confirm != "" {
		t.Fatalf("title L1->L2 should not need chat confirmation: %+v", titleL2)
	}
	bankL2 := findAction(sensView, "set_sens:rec_inv:bank_account:2")
	if bankL2 == nil || bankL2.Confirm != "" {
		t.Fatalf("bank_account L3->L2 should not need chat confirmation: %+v", bankL2)
	}

	// Direct unconfirmed bypass attempt for L2->L1 MUST be rejected by vault.Service!
	_, blocked := h.act("set_sens:rec_inv:tax_id:1", nil)
	rawBlocked, _ := json.Marshal(blocked)
	if !strings.Contains(string(rawBlocked), "必须经过二次确认") {
		t.Fatal("unconfirmed L2->L1 attempt was not rejected with confirmation notice")
	}

	// Raise title from default L1 to L2, then verify resetting title to Inherit (back to L1!) requires confirmation!
	_, raised := h.act("set_sens:rec_inv:title:2", nil)
	resetTitle := findAction(raised, "set_sens_confirm:rec_inv:title:0")
	if resetTitle == nil || !strings.Contains(resetTitle.Confirm, "模型上下文") {
		t.Fatalf("clearing L2 override on default-L1 title must require confirmation: %+v", resetTitle)
	}

	// Confirmed downgrade of tax_id to L1 succeeds and persists.
	res, lowered := h.act("set_sens_confirm:rec_inv:tax_id:1", nil)
	if res.Toast == "" {
		t.Fatal("expected confirmation toast on sensitivity update")
	}
	rawLowered, _ := json.Marshal(lowered)
	if !strings.Contains(string(rawLowered), "L1 · 手动") {
		t.Fatal("expected updated L1 custom badge after confirmed downgrade")
	}

	// Verify in underlying store via vault.Service that tax_id is now L1 for ChannelChat while bank_account stays L3!
	st, err := store.Open(h.dataDir, testVaultKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := vault.NewService(st)
	proj, err := svc.Project(vault.Selection{RecordID: "rec_inv", RecipeID: "invoice_tax_id"}, vault.View{Channel: vault.ChannelChat})
	if err != nil || proj.Text != "TEST00001234" || proj.Sensitivity != vault.L1 {
		t.Fatalf("expected tax_id to be L1 after confirmed change: %+v, %v", proj, err)
	}
	if _, err := svc.Project(vault.Selection{RecordID: "rec_inv", Fields: []string{"bank_account"}}, vault.View{Channel: vault.ChannelChat}); !errors.Is(err, vault.ErrForbidden) {
		t.Fatalf("bank_account must remain L3 forbidden in chat, got %v", err)
	}
}

func TestFullCRUDVersionConflictAndDeleteGuards(t *testing.T) {
	// Start from completely empty vault to test first-run flow too!
	h := startVaultHost(t, "en", nil)
	empty := h.render()
	rawEmpty, _ := json.Marshal(empty)
	if !strings.Contains(string(rawEmpty), "Your vault is empty") {
		t.Fatal("expected empty vault welcome")
	}

	// 1. Create a contact record (auto-creates default "Myself" subject in 1 step).
	h.act("nav:record_new", nil)
	h.act("pick_template:contact", nil)
	res, recView := h.act("save_record", map[string]string{
		"subject_id": autoSelfSubjectID,
		"title":      "Primary Mobile",
		"alias":      "mobile",
		"tags":       "daily, shipping",
		"pinned":     "true",
		"f_phone":    "00099998888",
	})
	if res.Toast != "Record saved" {
		t.Fatalf("save_record toast: got %q", res.Toast)
	}
	var st pageState
	if err := json.Unmarshal([]byte(recView.State), &st); err != nil || st.ID == "" {
		t.Fatalf("expected saved record ID in state: %q", recView.State)
	}
	recID := st.ID

	// 2. Edit record requires trusted device (fail-closed without viewer_device_id).
	h.viewer = ""
	_, editBlocked := h.act("nav:record_edit:"+recID, nil)
	rawEditBlocked, _ := json.Marshal(editBlocked)
	if !strings.Contains(string(rawEditBlocked), "Device not verified") || strings.Contains(string(rawEditBlocked), "00099998888") {
		t.Fatal("edit record form must fail closed on untrusted device")
	}

	// Edit record on trusted device.
	h.viewer = testDeviceID
	h.act("back:record:"+recID, nil)
	_, editForm := h.act("nav:record_edit:"+recID, nil)
	staleEditState := editForm.State

	// Toggle pin concurrently on another path to bump vault version -> stale edit MUST hit optimistic conflict!
	stObj, err := store.Open(h.dataDir, testVaultKey)
	if err != nil {
		t.Fatal(err)
	}
	svc := vault.NewService(stObj)
	curOwner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Save(vault.ActorOwnerUI, curOwner.Version, vault.Change{
		Subject: &vault.Subject{ID: "subj_org", Kind: vault.Organization, Title: "Acme Inc"},
	}); err != nil {
		t.Fatal(err)
	}

	// Submit stale form -> MUST reject with conflict notice and NOT overwrite phone!
	h.state = staleEditState
	_, conflictView := h.act("save_record", map[string]string{
		"subject_id": "subj_self",
		"title":      "Stale Overwrite Attempt",
		"f_phone":    "00011112222",
	})
	rawConflict, _ := json.Marshal(conflictView)
	if !strings.Contains(string(rawConflict), "changed in another request") {
		t.Fatal("stale form submit was not rejected with version conflict notice")
	}
	// Verify original phone is untouched.
	proj, err := svc.Project(vault.Selection{RecordID: recID, RecipeID: "phone_only"}, vault.View{
		Channel: vault.ChannelOwnerUI, Reveal: true, ViewerDeviceID: string(testDeviceID),
	})
	if err != nil || proj.Text != "00099998888" {
		t.Fatalf("stale write overwrote phone: %+v, %v", proj, err)
	}

	// Re-submit on refreshed state (now at latest version) succeeds!
	_, updatedRec := h.act("save_record", map[string]string{
		"subject_id": "subj_self",
		"title":      "Updated Mobile",
		"alias":      "work-phone",
		"tags":       "work",
		"pinned":     "false",
		"f_phone":    "00077776666",
	})
	if !strings.Contains(updatedRec.Title, "Updated Mobile") {
		t.Fatalf("expected updated record title, got %q", updatedRec.Title)
	}

	// Toggle pin on record.
	res, _ = h.act("toggle_pin_record:"+recID, nil)
	if res.Toast != "Pinned to top" {
		t.Fatalf("toggle_pin_record toast: got %q", res.Toast)
	}

	// 3. Create a Profile binding this record.
	h.act("back:home", nil)
	h.act("nav:profile_new", nil)
	_, profView := h.act("save_profile", map[string]string{
		"title":      "Quick Phone",
		"alias":      "call",
		"tags":       "frequent",
		"pinned":     "true",
		"slot_phone": recID + "|phone",
	})
	if err := json.Unmarshal([]byte(profView.State), &st); err != nil || st.ID == "" {
		t.Fatalf("expected profile ID in state: %q", profView.State)
	}
	profID := st.ID

	// Toggle pin on profile.
	res, _ = h.act("toggle_pin_profile:"+profID, nil)
	if res.Toast != "Unpinned" {
		t.Fatalf("toggle_pin_profile toast: got %q", res.Toast)
	}

	// 4. Delete guard: deleting a record still bound by a profile MUST be refused cleanly.
	_, recDetail := h.act("open_record:"+recID, nil)
	delRecAct := findAction(recDetail, "delete_record:")
	if delRecAct == nil || delRecAct.Confirm == "" {
		t.Fatal("delete_record button must carry Confirm text")
	}
	_, inUseView := h.act("delete_record:"+recID, nil)
	rawInUse, _ := json.Marshal(inUseView)
	if !strings.Contains(string(rawInUse), "still bound by a profile") {
		t.Fatal("expected referential integrity notice when deleting bound record")
	}

	// 5. Delete Profile (must carry Confirm), then Delete Record, then Subjects CRUD & Delete!
	_, profDetail := h.act("open_profile:"+profID, nil)
	delProfAct := findAction(profDetail, "delete_profile:")
	if delProfAct == nil || delProfAct.Confirm == "" {
		t.Fatal("delete_profile button must carry Confirm text")
	}
	res, _ = h.act("delete_profile:"+profID, nil)
	if res.Toast != "Profile deleted" {
		t.Fatalf("delete_profile toast: got %q", res.Toast)
	}

	h.act("open_record:"+recID, nil)
	res, _ = h.act("delete_record:"+recID, nil)
	if res.Toast != "Record deleted" {
		t.Fatalf("delete_record toast: got %q", res.Toast)
	}

	// Subjects management: create, edit, delete.
	h.act("nav:subjects", nil)
	h.act("nav:subject_new", nil)
	res, subjList := h.act("save_subject", map[string]string{
		"title": "Family",
		"kind":  "person",
	})
	if res.Toast != "Subject saved" {
		t.Fatalf("save_subject toast: got %q", res.Toast)
	}
	rawSubj, _ := json.Marshal(subjList)
	if !strings.Contains(string(rawSubj), "Family") {
		t.Fatal("saved subject missing from subjects view")
	}
	res, _ = h.act("delete_subject:subj_org", nil)
	if res.Toast != "Subject deleted" {
		t.Fatalf("delete_subject toast: got %q", res.Toast)
	}

	// Unknown action returns RPC invalid error.
	var rpcErr *ext.Error
	err = h.host.Call("ui.action", wire.UIParams{
		Contribution: "personal-profile", Placement: wire.PlacementNavPage, Size: wire.SizeFull,
		UIVersion: 6, Action: "unsupported_action", ViewerDeviceID: testDeviceID,
	}, nil)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "invalid" {
		t.Fatalf("unknown action: got %v, want invalid", err)
	}
}

func TestBilingualViewsAndRecipeLabelsWithinLimits(t *testing.T) {
	for _, locale := range []string{"zh-Hans", "en"} {
		t.Run(locale, func(t *testing.T) {
			h := startVaultHost(t, locale, seedSampleVault(t))
			h.render()
			h.act("open_pinned_profile:prof_work_delivery", nil)
			h.act("reveal:on", nil)
			h.act("set_recipe", map[string]string{"recipe": recipeCustom})
			h.act("nav:profile_edit:prof_work_delivery", nil)
			h.act("back:home", nil)
			h.act("open_record:rec_inv", nil)
			h.act("reveal:on", nil)
			h.act("nav:sensitivity:rec_inv", nil)
			h.act("back:record:rec_inv", nil)
			h.act("nav:record_edit:rec_inv", nil)
			h.act("back:home", nil)
			h.act("nav:subjects", nil)
			h.act("nav:subject_edit:subj_self", nil)
		})
	}
	// Verify every built-in recipe label fits segmented <= 12 runes in both languages.
	ids := []string{recipeAll, recipeCustom, "bank_transfer", "emergency_card"}
	for _, rc := range vault.Recipes() {
		ids = append(ids, rc.ID)
	}
	for _, loc := range []string{"zh-Hans", "en"} {
		l := langFor(loc)
		for _, id := range ids {
			label := l.recipeLabel(id)
			if label == id || len([]rune(label)) > 12 {
				t.Errorf("locale %s recipe %s label %q invalid or exceeds 12 runes", loc, id, label)
			}
		}
		for _, tmpl := range vault.Templates() {
			if name := l.templateName(tmpl.ID); name == tmpl.ID || name == "" {
				t.Errorf("locale %s template %s missing localized name", loc, tmpl.ID)
			}
			if short := l.templateShort(tmpl.ID); short == tmpl.ID || len([]rune(short)) > 12 {
				t.Errorf("locale %s template %s short %q invalid", loc, tmpl.ID, short)
			}
			for _, f := range tmpl.Fields {
				if lbl := l.fieldLabel(f.Key, f.Label); lbl == f.Key || lbl == "" {
					t.Errorf("locale %s template %s field %s missing localized label", loc, tmpl.ID, f.Key)
				}
			}
		}
	}
	// Verify parseTags handles Chinese & English separators and deduplicates.
	if got := parseTags("高频，收件、快递; 高频, work"); !slices.Equal(got, []string{"高频", "收件", "快递", "work"}) {
		t.Fatalf("parseTags: got %v", got)
	}
}

func TestSecuritySettingsEnableChangeDisablePassphrase(t *testing.T) {
	const (
		pass1 = "alpha-vault-passphrase-1"
		pass2 = "beta-vault-passphrase-2"
	)

	// 1. Empty vault: security panel safely guides user to create first record before enabling passphrase.
	emptyH := startVaultHost(t, "zh-Hans", nil)
	emptyH.render()
	_, emptySec := emptyH.act("nav:security", nil)
	rawEmptySec := assertValidView(t, emptySec, pass1, pass2)
	if !strings.Contains(rawEmptySec, "去新建第一条记录") {
		t.Fatalf("empty vault security panel should guide record creation first: %s", rawEmptySec)
	}

	// 2. Seeded vault in key mode -> Enable -> verify old vault_key cannot open -> Change -> Disable -> verify vault_key works again!
	h := startVaultHost(t, "zh-Hans", seedSampleVault(t))
	h.render()
	_, secView := h.act("nav:security", nil)
	secBody := assertValidView(t, secView, pass1, pass2)
	for _, want := range []string{"免密模式", "轮换全新数据密钥", "历史托管密钥将永久失效", "主密码无法找回", "离线备份"} {
		if !strings.Contains(secBody, want) {
			t.Errorf("security view missing warning text %q", want)
		}
	}
	enableAct := findAction(secView, "enable_passphrase")
	if enableAct == nil || enableAct.Confirm == "" {
		t.Fatalf("enable_passphrase action must carry confirmation warning: %+v", enableAct)
	}

	// Missing ack_rotate must be rejected.
	_, noAck := h.act("enable_passphrase", map[string]string{
		"new_passphrase": pass1, "confirm_passphrase": pass1, "ack_rotate": "false",
	})
	if !strings.Contains(assertValidView(t, noAck, pass1), "请先勾选确认") {
		t.Fatal("enable_passphrase without ack_rotate must be rejected")
	}

	// Short passphrase must be rejected.
	_, shortView := h.act("enable_passphrase", map[string]string{
		"new_passphrase": "short", "confirm_passphrase": "short", "ack_rotate": "true",
	})
	if !strings.Contains(assertValidView(t, shortView, "short"), "至少需要 8 个") {
		t.Fatal("short passphrase must be rejected")
	}

	// Mismatched confirmation must be rejected.
	_, mismatchView := h.act("enable_passphrase", map[string]string{
		"new_passphrase": pass1, "confirm_passphrase": pass2, "ack_rotate": "true",
	})
	if !strings.Contains(assertValidView(t, mismatchView, pass1, pass2), "不一致") {
		t.Fatal("mismatched passphrase confirmation must be rejected")
	}

	// Valid enable succeeds, rotates DEK, invalidates old vault_key, and never echoes passphrase!
	res, enabledView := h.act("enable_passphrase", map[string]string{
		"new_passphrase": pass1, "confirm_passphrase": pass1, "ack_rotate": "true",
	})
	if res.Toast != "主密码已启用" {
		t.Fatalf("enable_passphrase toast: got %q", res.Toast)
	}
	enabledBody := assertValidView(t, enabledView, pass1, pass2)
	if !strings.Contains(enabledBody, "Argon2id 主密码保护已启用") || !strings.Contains(enabledBody, "立即锁定") {
		t.Fatalf("expected enabled passphrase state: %s", enabledBody)
	}
	// Old vault_key MUST NOT open the vault!
	if _, err := store.Open(h.dataDir, testVaultKey); !errors.Is(err, store.ErrPassphraseRequired) {
		t.Fatalf("old vault_key opened passphrase vault: err=%v, want ErrPassphraseRequired", err)
	}
	probe, err := store.Probe(h.dataDir)
	if err != nil || probe.KeyMode != store.KeyModePassphrase {
		t.Fatalf("probe after enable: %+v, err=%v", probe, err)
	}

	// Change passphrase: wrong current rejected, correct current succeeds!
	_, badCur := h.act("change_passphrase", map[string]string{
		"change_current_passphrase": "wrong-current-pass",
		"change_new_passphrase":     pass2,
		"change_confirm_passphrase": pass2,
	})
	if !strings.Contains(assertValidView(t, badCur, "wrong-current-pass", pass1, pass2), "当前主密码不正确") {
		t.Fatal("change_passphrase with wrong current passphrase must fail")
	}
	res, changedView := h.act("change_passphrase", map[string]string{
		"change_current_passphrase": pass1,
		"change_new_passphrase":     pass2,
		"change_confirm_passphrase": pass2,
	})
	if res.Toast != "主密码已更新" {
		t.Fatalf("change_passphrase toast: got %q", res.Toast)
	}
	assertValidView(t, changedView, pass1, pass2)

	// Lock, verify pass1 fails and pass2 unlocks!
	h.act("lock_now", nil)
	_, oldPassFail := h.act("unlock", map[string]string{"passphrase": pass1})
	if !strings.Contains(assertValidView(t, oldPassFail, pass1, pass2), "主密码不正确") {
		t.Fatal("old passphrase should fail after change_passphrase")
	}
	h.act("unlock", map[string]string{"passphrase": pass2})

	// Disable passphrase: wrong current rejected, valid current + ack switches back to key mode!
	h.act("nav:security", nil)
	_, badDis := h.act("disable_passphrase", map[string]string{
		"disable_current_passphrase": pass1, "ack_disable": "true",
	})
	if !strings.Contains(assertValidView(t, badDis, pass1, pass2), "当前主密码不正确") {
		t.Fatal("disable_passphrase with wrong current passphrase must fail")
	}
	res, disabledView := h.act("disable_passphrase", map[string]string{
		"disable_current_passphrase": pass2, "ack_disable": "true",
	})
	if res.Toast != "已切回免密模式" {
		t.Fatalf("disable_passphrase toast: got %q", res.Toast)
	}
	assertValidView(t, disabledView, pass1, pass2)

	probe, err = store.Probe(h.dataDir)
	if err != nil || probe.KeyMode != store.KeyModeVaultKey {
		t.Fatalf("probe after disable: %+v, err=%v", probe, err)
	}
	st, err := store.Open(h.dataDir, testVaultKey)
	if err != nil {
		t.Fatalf("vault_key open failed after disable_passphrase: %v", err)
	}
	owner, err := vault.NewService(st).InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
	if err != nil || len(owner.Records) != 4 {
		t.Fatalf("records after round-trip: len=%d, err=%v", len(owner.Records), err)
	}

	// 3. Disable passphrase without vault_key configured must guide user to configure vault_key first!
	noKeyApp := newVaultApp()
	var noKeyDir string
	noKeyHost := exttest.StartWith(t, manifest, exttest.Serve(t, programWithApp(noKeyApp)), func(params *wire.InitializeParams) {
		noKeyDir = params.Extension.DataDir
		st, err := store.Open(noKeyDir, testVaultKey)
		if err != nil {
			t.Fatal(err)
		}
		seedSampleVault(t)(vault.NewService(st))
		if _, err := st.EnablePassphrase(pass1); err != nil {
			t.Fatal(err)
		}
		params.Hub.Locale = "en"
	})
	noKeyH := &uiHarness{t: t, host: noKeyHost, dataDir: noKeyDir, locale: "en", viewer: testDeviceID}
	noKeyH.render()
	noKeyH.act("unlock", map[string]string{"passphrase": pass1})
	_, noKeySec := noKeyH.act("nav:security", nil)
	noKeyBody := assertValidView(t, noKeySec, pass1)
	if !strings.Contains(noKeyBody, "Valid vault_key not configured") || findAction(noKeySec, "disable_passphrase") != nil {
		t.Fatalf("security panel without vault_key must block disable_passphrase: %s", noKeyBody)
	}
	_, forcedDis := noKeyH.act("disable_passphrase", map[string]string{
		"disable_current_passphrase": pass1, "ack_disable": "true",
	})
	if !strings.Contains(assertValidView(t, forcedDis, pass1), "64-character hexadecimal vault_key") {
		t.Fatal("direct disable_passphrase RPC without vault_key must fail with guidance")
	}
}

func TestAutoLockReplacesRevealedPage(test *testing.T) {
	app := newVaultApp()
	now := time.Now()
	app.now = func() time.Time { return now }
	page := startVaultHostWithApp(test, app, "zh-Hans", testVaultKey, seedSampleVault(test))
	if err := app.enablePassphrase("test-idle-passphrase"); err != nil {
		test.Fatal(err)
	}
	page.act("open_pinned_profile:prof_work_delivery", nil)
	_, revealed := page.act("reveal:on", nil)
	if !strings.Contains(viewCodeText(revealed), "00012345678") {
		test.Fatal("expected plaintext before auto-lock")
	}
	now = now.Add(15 * time.Minute)
	for _, action := range []string{"reveal:off", "back:home", "tab", "lock_now", "refresh"} {
		page.state = revealed.State
		_, view := page.act(action, map[string]string{"tab": "contact"})
		body := assertValidView(test, view, "00012345678", "示例路42号8楼", "公司收件")
		if view.State != "" || findAction(view, "unlock") == nil || !strings.Contains(body, "已自动锁定") {
			test.Fatalf("%s did not replace the stale page with an auto-lock prompt", action)
		}
	}
}

func TestRefreshPreservesSessionAndReplacementLocksOldStore(test *testing.T) {
	app := newVaultApp()
	page := startVaultHostWithApp(test, app, "en", testVaultKey, seedSampleVault(test))
	const passphrase = "test-reload-passphrase"
	if err := app.enablePassphrase(passphrase); err != nil {
		test.Fatal(err)
	}
	page.act("open_record:rec_phone", nil)
	before, _ := app.snapshot()
	_, view := page.act("refresh", nil)
	after, _ := app.snapshot()
	if after.status != vaultReady || after.service != before.service || before.store.IsLocked() || findAction(view, "reveal:on") == nil {
		test.Error("refresh discarded the unlocked record page or its session")
	}
	for _, replace := range []string{"reload", "configure"} {
		old, _ := app.snapshot()
		if old.status != vaultReady {
			test.Fatal("expected an unlocked session before replacement")
		}
		if replace == "reload" {
			app.reload()
		} else {
			app.configure(page.dataDir, testVaultKey, "en")
		}
		if !old.store.IsLocked() {
			test.Errorf("%s retained the old KEK", replace)
		}
		if _, err := old.service.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI}); !errors.Is(err, store.ErrLocked) {
			test.Errorf("%s left the old session readable: %v", replace, err)
		}
		page.act("unlock", map[string]string{"passphrase": passphrase})
	}
}

func TestRenderAfterConcurrentLock(test *testing.T) {
	app := newVaultApp()
	now := time.Now()
	app.now = func() time.Time { return now }
	startVaultHostWithApp(test, app, "en", testVaultKey, seedSampleVault(test))
	if err := app.enablePassphrase("test-concurrent-passphrase"); err != nil {
		test.Fatal(err)
	}
	open, _ := app.snapshot()
	now = now.Add(15 * time.Minute)
	app.snapshot()
	view := app.renderState(open, &ext.UIRequest{}, pageState{Screen: screenRecord, ID: "rec_phone", Reveal: true}, langFor("en"))
	body := assertValidView(test, view, "00012345678", "Vault unavailable", "Could not access local storage")
	if view.State != "" || findAction(view, "unlock") == nil || !strings.Contains(body, "auto-locked") {
		test.Fatal("render racing with auto-lock did not return an unlock prompt")
	}
}

func TestPassphraseRotationDirectorySyncWarning(test *testing.T) {
	const first, second = "first-test-passphrase", "second-test-passphrase"
	dir := test.TempDir()
	seedLookup(test, dir, testVaultKey)
	file, err := store.OpenWithDirSync(dir, testVaultKey, func(*os.File) error { return errors.New("simulated sync failure") })
	if err != nil {
		test.Fatal(err)
	}
	app := newVaultApp()
	app.vaultKey = testVaultKey
	app.state = openResult{status: vaultReady, store: file, service: vault.NewService(file)}
	now := time.Now()
	app.now = func() time.Time { return now }
	rotate := func(action string, values map[string]string, active, invalidated string, passphraseMode bool) {
		test.Helper()
		now = now.Add(time.Minute)
		app.autoLocked = true
		result, err := app.action(test.Context(), &ext.UIRequest{UIParams: wire.UIParams{Action: action, Values: values}})
		if err != nil {
			test.Fatal(err)
		}
		body := assertValidView(test, result.View, first, second, testVaultKey, "simulated sync failure", "原主密码仍有效", "未变更", "未被覆盖")
		var state pageState
		if err := json.Unmarshal([]byte(result.View.State), &state); err != nil || state.Screen != screenSecurity || state.NoticeTone != wire.ToneCaution {
			test.Errorf("%s: expected a security warning, got %+v, %v", action, state, err)
		}
		for _, part := range []string{active, invalidated, "目录同步", "立即", "备份"} {
			if !strings.Contains(state.Notice, part) || !strings.Contains(body, part) {
				test.Errorf("%s: missing %q from warning %q", action, part, state.Notice)
			}
		}
		wantActive := time.Time{}
		if passphraseMode {
			wantActive = now
		}
		if (findAction(result.View, "lock_now") != nil) != passphraseMode || app.autoLocked || !app.lastActive.Equal(wantActive) {
			test.Errorf("%s: wrong security mode or activity after rotation", action)
		}
	}
	rotate("enable_passphrase", map[string]string{
		"ack_rotate": "true", "new_passphrase": first, "confirm_passphrase": first,
	}, "主密码已生效", "旧 vault_key 已失效", true)
	if _, err := store.Open(dir, testVaultKey); !errors.Is(err, store.ErrPassphraseRequired) {
		test.Fatalf("expected passphrase mode on disk, got %v", err)
	}
	rotate("change_passphrase", map[string]string{
		"change_current_passphrase": first, "change_new_passphrase": second, "change_confirm_passphrase": second,
	}, "新主密码已生效", "旧主密码已失效", true)
	if _, err := store.OpenWithPassphrase(dir, first); !errors.Is(err, store.ErrInvalidKey) {
		test.Fatalf("expected rejection of the old passphrase, got %v", err)
	}
	rotate("disable_passphrase", map[string]string{
		"ack_disable": "true", "disable_current_passphrase": second,
	}, "免密模式已生效", "旧主密码已失效", false)
	if _, err := store.Open(dir, testVaultKey); err != nil {
		test.Fatal(err)
	}
}

func TestHomeDocumentExpiryAlertsNeverLeakL3(t *testing.T) {
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	app := newVaultApp()
	app.now = func() time.Time { return fixedNow }

	const (
		secretExpired  = "E99998888"
		secretSoon     = "110101199001019999"
		secretUpcoming = "DL88887777"
		secretFar      = "C77776666"
	)

	seedDocs := func(svc *vault.Service) {
		must := func(v uint64, err error) uint64 {
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		v := uint64(0)
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Subject: &vault.Subject{ID: "subj_self", Kind: vault.Person, Title: "本人"},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "doc_expired", TemplateID: "document", SubjectID: "subj_self", Title: "旧护照",
				Fields: map[string]string{
					"doc_type": "护照", "holder_name": "示例人", "doc_number": secretExpired,
					"expiry_date": "2026-05-27", // -5 days
				},
			},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "doc_soon", TemplateID: "document", SubjectID: "subj_self", Title: "居民身份证",
				Fields: map[string]string{
					"doc_type": "身份证", "holder_name": "示例人", "doc_number": secretSoon,
					"expiry_date": "2026-06-16", // +15 days
				},
			},
		}))
		v = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "doc_upcoming", TemplateID: "document", SubjectID: "subj_self", Title: "驾驶证",
				Fields: map[string]string{
					"doc_type": "驾照", "holder_name": "示例人", "doc_number": secretUpcoming,
					"expiry_date": "2026-07-31", // +60 days
				},
			},
		}))
		_ = must(svc.Save(vault.ActorOwnerUI, v, vault.Change{
			Record: &vault.Record{
				ID: "doc_far", TemplateID: "document", SubjectID: "subj_self", Title: "港澳通行证",
				Fields: map[string]string{
					"doc_type": "通行证", "holder_name": "示例人", "doc_number": secretFar,
					"expiry_date": "2026-09-29", // +120 days (outside 90-day window)
				},
			},
		}))
	}

	h := startVaultHostWithApp(t, app, "zh-Hans", testVaultKey, seedDocs)
	home := h.render()
	body := assertValidView(t, home, secretExpired, secretSoon, secretUpcoming, secretFar)

	if len(home.Sections) == 0 || home.Sections[0].Key != "home-expiry-alerts" {
		t.Fatalf("expected home-expiry-alerts as first section, got %+v", home.Sections)
	}
	alertItems := home.Sections[0].Items
	if len(alertItems) != 3 {
		t.Fatalf("expected 3 alerts within 90 days (excluding 120d doc), got %d", len(alertItems))
	}
	if alertItems[0].Badge == nil || alertItems[0].Badge.Tone != wire.ToneDanger || alertItems[0].Badge.Text != "已过期 5 天" {
		t.Fatalf("expired badge mismatch: %+v", alertItems[0].Badge)
	}
	if alertItems[1].Badge == nil || alertItems[1].Badge.Tone != wire.ToneCaution || alertItems[1].Badge.Text != "剩余 15 天" {
		t.Fatalf("30-day soon badge mismatch: %+v", alertItems[1].Badge)
	}
	if alertItems[2].Badge == nil || alertItems[2].Badge.Tone != wire.ToneCaution || alertItems[2].Badge.Text != "剩余 60 天" {
		t.Fatalf("90-day upcoming badge mismatch: %+v", alertItems[2].Badge)
	}
	if !strings.Contains(body, "2026-05-27") || !strings.Contains(body, "2026-06-16") || !strings.Contains(body, "2026-07-31") {
		t.Fatal("expiry dates missing from alert banner")
	}

	// Clicking an expiry alert row opens that document's detail view with masked doc_number and expiry badge.
	_, detail := h.act("open_expiry_record:doc_expired", nil)
	detailBody := assertValidView(t, detail, secretExpired)
	if !strings.Contains(detailBody, "旧护照") || !strings.Contains(detailBody, "已过期 5 天") || !strings.Contains(detailBody, "****8888") {
		t.Fatalf("document detail view mismatch: %s", detailBody)
	}

	// Also verify English rendering of expiry banner.
	h.locale = "en"
	h.act("back:home", nil)
	enHome := h.render()
	enBody := assertValidView(t, enHome, secretExpired, secretSoon, secretUpcoming, secretFar)
	if !strings.Contains(enBody, "Expired 5d ago") || !strings.Contains(enBody, "15d left") || !strings.Contains(enBody, "60d left") {
		t.Fatalf("English expiry badges missing: %s", enBody)
	}
}

func TestPhase2SixTemplatesCRUDRevealRecipesAndDowngradeGuard(t *testing.T) {
	h := startVaultHost(t, "zh-Hans", nil)
	h.render()

	// 1. Bank card: create, verify L3 card_number masked by default, reveal 4-line bank_xfer code block on trusted device!
	h.act("nav:record_new", nil)
	_, bankForm := h.act("pick_template:bank_card", nil)
	assertValidView(t, bankForm)
	_, bankDetail := h.act("save_record", map[string]string{
		"subject_id":      autoSelfSubjectID,
		"title":           "工资储蓄卡",
		"f_account_alias": "工资卡",
		"f_bank":          "招商银行",
		"f_branch":        "高新支行",
		"f_card_type":     "借记卡",
		"f_holder_name":   "示例持卡人",
		"f_card_number":   "6225880100004321",
	})
	bankMaskedBody := assertValidView(t, bankDetail, "6225880100004321")
	if !strings.Contains(bankMaskedBody, "****4321") || !strings.Contains(bankMaskedBody, "银行转账") {
		t.Fatalf("bank card detail missing masked last-4 or bank_xfer label: %s", bankMaskedBody)
	}
	if code := viewCodeText(bankDetail); code != "" {
		t.Fatalf("bank card must not show code block before reveal: %q", code)
	}
	// Untrusted device reveal fails closed.
	h.viewer = ""
	_, bankDenied := h.act("reveal:on", nil)
	assertValidView(t, bankDenied, "6225880100004321")
	// Trusted device reveal renders 4-line bank_xfer block!
	h.viewer = testDeviceID
	_, bankRevealed := h.act("reveal:on", nil)
	wantBankXfer := "开户行：招商银行\n开户支行：高新支行\n持卡人：示例持卡人\n卡号：6225880100004321"
	if got := viewCodeText(bankRevealed); got != wantBankXfer {
		t.Fatalf("bank_xfer revealed block:\ngot:  %q\nwant: %q", got, wantBankXfer)
	}

	// 2. Document: invalid date rejected, valid YYYY-MM-DD saved, L3->L1 downgrade requires explicit confirmation!
	h.act("back:home", nil)
	h.act("nav:record_new:document", nil)
	_, badDateView := h.act("save_record", map[string]string{
		"subject_id":    "subj_self",
		"title":         "本人护照",
		"f_doc_type":    "护照",
		"f_holder_name": "示例人",
		"f_doc_number":  "E12345678",
		"f_expiry_date": "2030/05/01",
	})
	if !strings.Contains(assertValidView(t, badDateView), "YYYY-MM-DD") {
		t.Fatal("invalid document date format must show YYYY-MM-DD notice")
	}
	_, docDetail := h.act("save_record", map[string]string{
		"subject_id":    "subj_self",
		"title":         "本人护照",
		"f_doc_type":    "护照",
		"f_holder_name": "示例人",
		"f_doc_number":  "E12345678",
		"f_issue_date":  "2020-05-01",
		"f_expiry_date": "2030-05-01",
	})
	assertValidView(t, docDetail, "E12345678")
	var docState pageState
	_ = json.Unmarshal([]byte(docDetail.State), &docState)
	_, docSens := h.act("nav:sensitivity:"+docState.ID, nil)
	docL1 := findAction(docSens, "set_sens_confirm:"+docState.ID+":doc_number:1")
	if docL1 == nil || !strings.Contains(docL1.Confirm, "模型上下文") {
		t.Fatalf("doc_number L3->L1 must require explicit chat disclosure confirm: %+v", docL1)
	}
	_, unconfirmedDoc := h.act("set_sens:"+docState.ID+":doc_number:1", nil)
	if !strings.Contains(assertValidView(t, unconfirmedDoc, "E12345678"), "必须经过二次确认") {
		t.Fatal("unconfirmed doc_number L3->L1 must be rejected")
	}

	// 3. Utility account: create & filter via category Filter!
	h.act("back:home", nil)
	h.act("nav:record_new:utility_account", nil)
	_, utilDetail := h.act("save_record", map[string]string{
		"subject_id":       "subj_self",
		"title":            "家里电费户号",
		"f_service_type":   "电费",
		"f_provider":       "国网示例电力",
		"f_account_number": "900123456789",
	})
	assertValidView(t, utilDetail, "900123456789")
	_, filteredUtil := h.act("filter", map[string]string{"category": "utility_account"})
	if !strings.Contains(assertValidView(t, filteredUtil, "900123456789"), "家里电费户号") {
		t.Fatal("filter category=utility_account did not show utility record")
	}

	// 4. Emergency & health: L3 medical fields masked by default, emerg_card preset formats cleanly!
	h.act("nav:record_new:emergency_health", nil)
	_, healthDetail := h.act("save_record", map[string]string{
		"subject_id":                "subj_self",
		"title":                     "紧急健康卡",
		"f_blood_type":              "O型Rh+",
		"f_allergies":               "青霉素过敏",
		"f_medical_notes":           "随身常备抗过敏药",
		"f_emergency_contact_name":  "林医生",
		"f_emergency_contact_phone": "00013800001",
		"f_emergency_relation":      "家人",
	})
	healthBody := assertValidView(t, healthDetail, "O型Rh+", "青霉素过敏", "随身常备抗过敏药", "00013800001")
	if !strings.Contains(healthBody, "紧急联络") {
		t.Fatalf("emergency_health detail missing emerg_card label: %s", healthBody)
	}
	_, healthRevealed := h.act("reveal:on", nil)
	_, emergBlock := h.act("set_recipe", map[string]string{"recipe": "emerg_card"})
	wantEmerg := "紧急联系人：林医生\n关系：家人\n紧急联系电话：00013800001"
	if got := viewCodeText(emergBlock); got != wantEmerg {
		t.Fatalf("emerg_card output:\ngot:  %q\nwant: %q", got, wantEmerg)
	}
	_ = healthRevealed

	// 5. Key contact: create & verify contact_card recipe!
	h.act("back:home", nil)
	h.act("nav:record_new:key_contact", nil)
	_, contactDetail := h.act("save_record", map[string]string{
		"subject_id": "subj_self",
		"title":      "社区物业",
		"f_name":     "王经理",
		"f_relation": "物业",
		"f_phone":    "00013900002",
		"f_address":  "示例小区1栋服务中心",
		"f_birthday": "1985-08-20",
	})
	contactBody := assertValidView(t, contactDetail, "00013900002", "示例小区1栋服务中心")
	if !strings.Contains(contactBody, "联系人名片") {
		t.Fatalf("key_contact detail missing contact_card label: %s", contactBody)
	}
	_, contactRevealed := h.act("reveal:on", nil)
	_, contactCard := h.act("set_recipe", map[string]string{"recipe": "contact_card"})
	wantContact := "姓名：王经理\n关系：物业\n手机号：00013900002\n常用地址：示例小区1栋服务中心"
	if got := viewCodeText(contactCard); got != wantContact {
		t.Fatalf("contact_card output:\ngot:  %q\nwant: %q", got, wantContact)
	}
	_ = contactRevealed

	// 6. Custom: credential rejection guard + valid save & labeled reveal!
	h.act("back:home", nil)
	h.act("nav:record_new:custom", nil)
	_, credRejected := h.act("save_record", map[string]string{
		"subject_id": "subj_self",
		"title":      "家里 WiFi 密码",
		"f_category": "网络",
		"f_label_1":  "密码",
		"f_value_1":  "secret123",
	})
	if !strings.Contains(assertValidView(t, credRejected), "不允许保存密码") {
		t.Fatal("custom template must reject credentials with clear notice")
	}
	_, customDetail := h.act("save_record", map[string]string{
		"subject_id": "subj_self",
		"title":      "私家车档案",
		"f_category": "车辆",
		"f_label_1":  "车牌号",
		"f_value_1":  "粤B·88888",
		"f_label_2":  "车险单号",
		"f_value_2":  "INS-2026-001",
	})
	assertValidView(t, customDetail, "粤B·88888", "INS-2026-001")
	_, customRevealed := h.act("reveal:on", nil)
	if got := viewCodeText(customRevealed); !strings.Contains(got, "车牌号：粤B·88888") || !strings.Contains(got, "车险单号：INS-2026-001") {
		t.Fatalf("custom record reveal output unexpected: %q", got)
	}
}
