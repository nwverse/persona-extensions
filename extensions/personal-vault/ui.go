package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nwverse/persona-extensions/extensions/personal-vault/internal/vault"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	screenHome        = ""
	screenProfile     = "profile"
	screenRecord      = "record"
	screenSensitivity = "sensitivity"
	screenSubjects    = "subjects"
	screenSubjectForm = "subject_form"
	screenRecordForm  = "record_form"
	screenProfileForm = "profile_form"

	tabAll      = "all"
	tabProfiles = "profiles"

	recipeAll    = "_all"
	recipeCustom = "_custom"

	maxSegmentedPresets = 5
	maxSearchLen        = 120
	maxStateIDLen       = 64
)

type pageState struct {
	Screen         string   `json:"sc,omitempty"`
	Tab            string   `json:"tb,omitempty"`
	Query          string   `json:"q,omitempty"`
	ID             string   `json:"id,omitempty"`
	TemplateID     string   `json:"tm,omitempty"`
	Recipe         string   `json:"rc,omitempty"`
	SelectedFields []string `json:"sf,omitempty"`
	Reveal         bool     `json:"rv,omitempty"`
	Version        uint64   `json:"v,omitempty"`
	Notice         string   `json:"nt,omitempty"`
	NoticeTone     string   `json:"ntt,omitempty"`
}

func (st *pageState) clean() {
	st.Screen = trimCut(st.Screen, maxStateIDLen)
	st.Tab = trimCut(st.Tab, maxStateIDLen)
	if st.Tab == "" {
		st.Tab = tabAll
	}
	st.Query = trimCut(st.Query, maxSearchLen)
	st.ID = trimCut(st.ID, maxStateIDLen)
	st.TemplateID = trimCut(st.TemplateID, maxStateIDLen)
	st.Recipe = trimCut(st.Recipe, maxStateIDLen)
	if len(st.SelectedFields) > 32 {
		st.SelectedFields = st.SelectedFields[:32]
	}
	st.Notice = trimCut(st.Notice, 400)
	if st.NoticeTone != "" && st.NoticeTone != wire.TonePositive && st.NoticeTone != wire.ToneCaution && st.NoticeTone != wire.ToneDanger && st.NoticeTone != wire.ToneNeutral {
		st.NoticeTone = ""
	}
}

func trimCut(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes])
	}
	return s
}

type vaultApp struct {
	mu       sync.RWMutex
	dataDir  string
	vaultKey string
	locale   string
	state    openResult
}

func newVaultApp() *vaultApp {
	return &vaultApp{}
}

func (app *vaultApp) configure(dataDir, vaultKey, locale string) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.dataDir = dataDir
	app.vaultKey = vaultKey
	app.locale = locale
	app.state = openVault(dataDir, vaultKey)
}

func (app *vaultApp) reload() openResult {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.state = openVault(app.dataDir, app.vaultKey)
	return app.state
}

func (app *vaultApp) snapshot() (openResult, string) {
	app.mu.RLock()
	defer app.mu.RUnlock()
	return app.state, app.locale
}

func (app *vaultApp) lang(request *ext.UIRequest) uiLang {
	_, defaultLocale := app.snapshot()
	return langFor(cmp.Or(request.Locale, defaultLocale, "zh-Hans"))
}

func (app *vaultApp) render(_ context.Context, request *ext.UIRequest) (*wire.View, error) {
	open, _ := app.snapshot()
	l := app.lang(request)
	if open.status != vaultReady || open.service == nil {
		return renderBlockedView(open, l), nil
	}
	var st pageState
	if err := request.DecodeState(&st); err != nil {
		st = pageState{}
	}
	st.clean()
	return app.renderState(open.service, request, st, l), nil
}

func (app *vaultApp) action(_ context.Context, request *ext.UIRequest) (*wire.ActionResult, error) {
	open, _ := app.snapshot()
	l := app.lang(request)

	if request.Action == "refresh" {
		open = app.reload()
		if open.status != vaultReady || open.service == nil {
			return &wire.ActionResult{View: renderBlockedView(open, l)}, nil
		}
		var st pageState
		_ = request.DecodeState(&st)
		st.clean()
		st.Notice = ""
		st.NoticeTone = ""
		return &wire.ActionResult{View: app.renderState(open.service, request, st, l)}, nil
	}

	if open.status != vaultReady || open.service == nil {
		return nil, &ext.Error{Code: "invalid", Message: "Vault is not ready"}
	}

	var st pageState
	if err := request.DecodeState(&st); err != nil {
		st = pageState{}
	}
	st.clean()
	st.Notice = ""
	st.NoticeTone = ""

	verb, arg, _ := strings.Cut(request.Action, ":")
	svc := open.service
	var toast string

	switch verb {
	case "search":
		st.Screen = screenHome
		st.Query = trimCut(request.Values["q"], maxSearchLen)
		st.Reveal = false
	case "clear_search":
		st.Screen = screenHome
		st.Query = ""
		st.Reveal = false
	case "tab":
		tab := cmp.Or(arg, request.Values["tab"], tabAll)
		st.Screen = screenHome
		st.Tab = tab
		st.Reveal = false
	case "back":
		switch {
		case arg == "subjects":
			st = pageState{Screen: screenSubjects, Tab: st.Tab}
		case strings.HasPrefix(arg, "record:"):
			id := strings.TrimPrefix(arg, "record:")
			st = pageState{Screen: screenRecord, Tab: st.Tab, Query: st.Query, ID: id}
		case arg == "record_cancel" && st.ID != "":
			st = pageState{Screen: screenRecord, Tab: st.Tab, Query: st.Query, ID: st.ID}
		case arg == "profile_cancel" && st.ID != "":
			st = pageState{Screen: screenProfile, Tab: st.Tab, Query: st.Query, ID: st.ID}
		default:
			st = pageState{Screen: screenHome, Tab: st.Tab, Query: st.Query}
		}
	case "open_profile", "open_pinned_profile":
		st = pageState{Screen: screenProfile, Tab: st.Tab, Query: st.Query, ID: arg}
	case "open_record", "open_pinned_record":
		st = pageState{Screen: screenRecord, Tab: st.Tab, Query: st.Query, ID: arg}
	case "open_slot_record":
		_, recID, _ := strings.Cut(arg, ":")
		st = pageState{Screen: screenRecord, Tab: st.Tab, Query: st.Query, ID: recID}
	case "open_field_sens":
		recID, _, _ := strings.Cut(arg, ":")
		st = pageState{Screen: screenSensitivity, Tab: st.Tab, Query: st.Query, ID: recID}
	case "nav":
		switch {
		case arg == "subjects":
			st = pageState{Screen: screenSubjects, Tab: st.Tab}
		case arg == "subject_new":
			st = pageState{Screen: screenSubjectForm, Tab: st.Tab}
		case strings.HasPrefix(arg, "subject_edit:"):
			st = pageState{Screen: screenSubjectForm, Tab: st.Tab, ID: strings.TrimPrefix(arg, "subject_edit:")}
		case arg == "record_new":
			st = pageState{Screen: screenRecordForm, Tab: st.Tab}
		case strings.HasPrefix(arg, "record_new:"):
			st = pageState{Screen: screenRecordForm, Tab: st.Tab, TemplateID: strings.TrimPrefix(arg, "record_new:")}
		case strings.HasPrefix(arg, "record_edit:"):
			st = pageState{Screen: screenRecordForm, Tab: st.Tab, Query: st.Query, ID: strings.TrimPrefix(arg, "record_edit:")}
		case arg == "profile_new":
			st = pageState{Screen: screenProfileForm, Tab: st.Tab}
		case strings.HasPrefix(arg, "profile_edit:"):
			st = pageState{Screen: screenProfileForm, Tab: st.Tab, Query: st.Query, ID: strings.TrimPrefix(arg, "profile_edit:")}
		case strings.HasPrefix(arg, "sensitivity:"):
			st = pageState{Screen: screenSensitivity, Tab: st.Tab, Query: st.Query, ID: strings.TrimPrefix(arg, "sensitivity:")}
		default:
			return nil, &ext.Error{Code: "invalid", Message: "Unknown navigation target"}
		}
	case "pick_template":
		st.Screen = screenRecordForm
		st.ID = ""
		st.TemplateID = arg
	case "set_recipe":
		chosen := cmp.Or(arg, request.Values["recipe"])
		if chosen != "" {
			if chosen == recipeCustom && len(st.SelectedFields) == 0 {
				st.SelectedFields = defaultFieldsForRecipe(svc, st)
			}
			st.Recipe = chosen
		}
	case "apply_fields":
		raw := request.Values["fields"]
		var chosen []string
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &chosen); err != nil {
				st.Notice = l.t("字段勾选格式无效，请重新选择。", "Invalid field selection. Please pick fields again.")
				st.NoticeTone = wire.ToneCaution
				break
			}
		}
		if len(chosen) == 0 {
			st.Notice = l.t("请至少勾选一个字段。", "Select at least one field.")
			st.NoticeTone = wire.ToneCaution
			break
		}
		st.Recipe = recipeCustom
		st.SelectedFields = chosen
	case "reveal":
		if arg == "on" {
			if !isTrustedDevice(string(request.ViewerDeviceID)) {
				st.Reveal = false
				st.Notice = l.t(
					"无法确认当前设备身份，已拒绝显示原文。请在已配对的设备上重新打开此页面。",
					"Device identity could not be verified. Plaintext reveal was denied; reopen this page on a paired device.",
				)
				st.NoticeTone = wire.ToneDanger
				toast = l.t("设备未通过验证，已拒绝显示原文", "Device not verified; reveal denied")
			} else {
				st.Reveal = true
			}
		} else {
			st.Reveal = false
		}
	case "toggle_pin_record":
		toast = app.handleTogglePinRecord(svc, &st, arg, l)
	case "toggle_pin_profile":
		toast = app.handleTogglePinProfile(svc, &st, arg, l)
	case "set_sens", "set_sens_confirm":
		toast = app.handleSetSensitivity(svc, &st, arg, verb == "set_sens_confirm", l)
	case "save_subject":
		toast = app.handleSaveSubject(svc, request, &st, l)
	case "delete_subject":
		toast = app.handleDeleteSubject(svc, &st, arg, l)
	case "save_record":
		toast = app.handleSaveRecord(svc, request, &st, l)
	case "delete_record":
		toast = app.handleDeleteRecord(svc, &st, arg, l)
	case "save_profile":
		toast = app.handleSaveProfile(svc, request, &st, l)
	case "delete_profile":
		toast = app.handleDeleteProfile(svc, &st, arg, l)
	case "reload_form":
		st.Notice = l.t("已刷新到最新版本，请重新确认后保存。", "Reloaded the latest version. Review before saving.")
		st.NoticeTone = wire.ToneNeutral
	default:
		return nil, &ext.Error{Code: "invalid", Message: "Unknown action"}
	}

	view := app.renderState(svc, request, st, l)
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func renderBlockedView(open openResult, l uiLang) *wire.View {
	var title, subtitle, badgeText, badgeTone string
	var items []wire.Component
	var footer string

	switch open.status {
	case vaultMissingKey:
		title = l.t("先设置本地加密密钥", "Set up your local encryption key")
		subtitle = l.t("本地 AES-256-GCM 单文件加密，配置一次即可日常使用", "Local AES-256-GCM encrypted vault, configured once")
		badgeText = l.t("待配置", "Setup needed")
		badgeTone = wire.ToneCaution
		items = []wire.Component{
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"1. 在本机生成 32 字节随机密钥（例如 openssl rand -hex 32），在「设置 › 扩展 › 个人资料库」中填写 64 位十六进制值。不要把密钥发到聊天里。",
				"1. Generate 32 random bytes locally (for example: openssl rand -hex 32) and enter the 64 hexadecimal digits in Settings › Extensions › Personal Vault. Never paste the key into chat.",
			)},
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"2. 请在设备和 Persona 之外独立备份密钥。升级快照不包含 Manager 密钥，丢失全部密钥副本将无法恢复数据。",
				"2. Keep an independent backup outside Persona and off this device. Upgrade snapshots do not include Manager secrets, and losing every copy makes the vault unrecoverable.",
			)},
		}
		footer = l.t(
			"每条记录与每个字段均默认从严保护（L1 可对话直出 / L2 默认仅摘要 / L3 绝不进对话）。仅你可在本页调整密级，助手不能降低密级。",
			"Every record and field uses conservative defaults (L1 chat plaintext / L2 masked in chat / L3 local only). Only you can change levels here; the assistant cannot lower sensitivity.",
		)
	case vaultLockedMissingKey:
		title = l.t("资料库已锁定（缺少密钥）", "Vault locked (key missing)")
		subtitle = l.t("检测到已有加密文件 vault.pv，原文件已完整保留", "Existing encrypted vault.pv detected and preserved untouched")
		badgeText = l.t("已保护原文件", "File preserved")
		badgeTone = wire.ToneCaution
		items = []wire.Component{
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"当前数据目录中已存在加密资料库 vault.pv，但未配置 vault_key。扩展已拒绝打开，绝不会静默新建空库或覆盖原文件。",
				"An encrypted vault.pv file already exists in this data directory, but vault_key is not configured. The vault stayed locked and will never create a replacement or overwrite your data.",
			)},
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"请在「设置 › 扩展 › 个人资料库」中重新填写独立备份的 64 位十六进制密钥，然后点击下方「重新检查」。",
				"Re-enter your backed-up 64-character hexadecimal key in Settings › Extensions › Personal Vault, then choose Check again.",
			)},
		}
	case vaultInvalidKey:
		title = l.t("密钥格式不正确", "Invalid key format")
		subtitle = l.t("需要 32 字节（64 位十六进制）随机密钥", "Requires 32 random bytes as 64 hexadecimal digits")
		badgeText = l.t("格式无效", "Invalid key")
		badgeTone = wire.ToneDanger
		msg := l.t(
			"当前填写的 vault_key 不是有效的 64 位十六进制字符串。请在「设置 › 扩展 › 个人资料库」中修正后重试。",
			"The configured vault_key is not a valid 64-character hexadecimal string. Fix it in Settings › Extensions › Personal Vault and try again.",
		)
		if open.vaultExists {
			msg += " " + l.t("已有加密文件 vault.pv 未被修改。", "Your existing vault.pv file was not modified.")
		}
		items = []wire.Component{{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: msg}}
	case vaultUnsupportedFormat:
		title = l.t("资料库格式不受支持", "Unsupported vault format")
		subtitle = l.t("原加密文件已原样保留，未执行写入", "Original ciphertext preserved without modification")
		badgeText = l.t("版本不兼容", "Unsupported")
		badgeTone = wire.ToneDanger
		items = []wire.Component{{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
			"vault.pv 使用了当前扩展不支持的文件格式版本。已拒绝打开并完整保留原文件，请升级扩展或核对备份文件。",
			"vault.pv uses a format version not supported by this extension. The file was left untouched; update the extension or verify your backup.",
		)}}
	case vaultWrongKeyOrCorrupted:
		title = l.t("无法解锁资料库", "Cannot unlock vault")
		subtitle = l.t("密钥不匹配或密文校验失败，已保留原文件", "Key mismatch or integrity check failed; original file preserved")
		badgeText = l.t("校验失败", "Locked")
		badgeTone = wire.ToneDanger
		items = []wire.Component{
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"使用当前 vault_key 解密或校验 vault.pv 失败。为防止数据覆盖，扩展已拒绝打开并完整保留现有文件。",
				"Decrypting or verifying vault.pv with the configured vault_key failed. To protect your data, the extension refused to open and left the existing file intact.",
			)},
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"请确认「设置 › 扩展 › 个人资料库」中的密钥与备份一致，或从已验证的备份文件恢复 vault.pv。",
				"Verify that vault_key in Settings › Extensions › Personal Vault matches your backup, or restore vault.pv from a verified backup.",
			)},
		}
	default:
		title = l.t("资料库暂时不可用", "Vault unavailable")
		subtitle = l.t("读取本地存储目录失败，原文件未被覆盖", "Could not access local storage; existing data untouched")
		badgeText = l.t("读取失败", "Unavailable")
		badgeTone = wire.ToneDanger
		items = []wire.Component{{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
			"请检查扩展数据目录的读写权限，确认无误后点击「重新检查」。",
			"Check read/write permissions on the extension data directory, then tap Check again.",
		)}}
	}

	sectionItems := make([]wire.Component, 0, len(items)+2)
	sectionItems = append(sectionItems, wire.Component{
		Type:     wire.ComponentHeader,
		Key:      "blocked-header",
		Title:    title,
		Subtitle: subtitle,
		Badges:   []wire.Badge{{Text: badgeText, Tone: badgeTone}},
	})
	sectionItems = append(sectionItems, items...)
	sectionItems = append(sectionItems, wire.Component{
		Type:   wire.ComponentButton,
		Key:    "blocked-refresh",
		Title:  l.t("重新检查", "Check again"),
		Action: &wire.Action{ID: "refresh"},
	})
	return &wire.View{
		Title: l.appTitle(),
		Sections: []wire.Section{{
			Key:    "blocked-section",
			Footer: footer,
			Items:  sectionItems,
		}},
	}
}

func (app *vaultApp) renderState(svc *vault.Service, request *ext.UIRequest, st pageState, l uiLang) *wire.View {
	owner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
	if err != nil {
		return renderBlockedView(openResult{status: classifyStoreError(err), vaultExists: true}, l)
	}

	var view *wire.View
	switch st.Screen {
	case screenProfile:
		if p, ok := findProfile(owner.Profiles, st.ID); ok {
			st.Version = owner.Version
			view = app.renderProfileDetail(svc, request, owner, p, &st, l)
		} else {
			st = pageState{Screen: screenHome, Tab: st.Tab, Query: st.Query}
		}
	case screenRecord:
		if r, ok := findRecord(owner.Records, st.ID); ok {
			st.Version = owner.Version
			view = app.renderRecordDetail(svc, request, owner, r, &st, l)
		} else {
			st = pageState{Screen: screenHome, Tab: st.Tab, Query: st.Query}
		}
	case screenSensitivity:
		if r, ok := findRecord(owner.Records, st.ID); ok {
			st.Version = owner.Version
			view = renderSensitivityView(r, &st, l)
		} else {
			st = pageState{Screen: screenHome, Tab: st.Tab, Query: st.Query}
		}
	case screenSubjects:
		st.Version = owner.Version
		view = renderSubjectsView(owner, &st, l)
	case screenSubjectForm:
		st.Version = owner.Version
		view = renderSubjectForm(owner, &st, l)
	case screenRecordForm:
		st.Version = owner.Version
		view = renderRecordForm(svc, request, owner, &st, l)
	case screenProfileForm:
		st.Version = owner.Version
		view = renderProfileForm(owner, &st, l)
	}

	if view == nil {
		st.Screen = screenHome
		st.Reveal = false
		st.Version = owner.Version
		view = renderHomeView(svc, owner, &st, l)
	}
	st.clean()
	view.State = ext.EncodeState(st)
	return view
}

func renderHomeView(svc *vault.Service, owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	view := &wire.View{
		Title: l.appTitle(),
		Search: &wire.Search{
			Placeholder: l.t("搜别名、标签、标题、省市区、尾号…", "Search alias, tags, title, region, last 4…"),
			Value:       st.Query,
			Action:      wire.Action{ID: "search"},
		},
		Tabs: homeTabs(owner, st.Tab, l),
	}

	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	if st.Query != "" {
		return renderSearchResults(svc, owner, view, st, l)
	}

	// First-use clean welcome when the vault has no records and no profiles yet.
	if len(owner.Profiles) == 0 && len(owner.Records) == 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key: "home-empty",
			Items: []wire.Component{
				{
					Type:     wire.ComponentHeader,
					Key:      "empty-header",
					Title:    l.appTitle(),
					Subtitle: l.t("本地加密管理收件、联系、地址与开票资料，默认掩码防肩窥", "Locally encrypted addresses, contacts and invoices, masked by default"),
					Badges: []wire.Badge{
						{Text: l.t("AES-256-GCM 已解锁", "Encrypted · Ready"), Tone: wire.TonePositive},
						{Text: l.t("默认从严密级", "Conservative L1–L3"), Tone: wire.ToneNeutral},
					},
				},
				{
					Type:   wire.ComponentEmpty,
					Key:    "empty-cta",
					Icon:   wire.NavIconLock,
					Title:  l.t("资料库还是空的", "Your vault is empty"),
					Detail: l.t("先添加一条姓名、手机、地址或开票记录，再组合成「公司收件」「家里收货」等常用场景，3 秒完成复制填表。", "Add your first identity, contact, address, or invoice record, then combine them into pinned scenarios for 3-second form filling."),
					Button: &wire.EmptyButton{
						Title:  l.t("新建第一条记录", "Add first record"),
						Action: wire.Action{ID: "nav:record_new"},
					},
				},
				{
					Type:   wire.ComponentButton,
					Key:    "empty-subjects",
					Title:  l.t("主体管理（人物 / 组织）", "Manage subjects"),
					Action: &wire.Action{ID: "nav:subjects"},
				},
			},
		})
		return view
	}

	switch st.Tab {
	case tabProfiles:
		items := profileRows(owner.Profiles, "open_profile", l)
		if len(items) == 0 {
			items = []wire.Component{{
				Type:   wire.ComponentEmpty,
				Key:    "empty-profiles",
				Icon:   wire.NavIconStar,
				Title:  l.t("还没有使用场景", "No profiles yet"),
				Detail: l.t("把姓名、手机号与地址绑定成一个场景（如「公司收件」「家里美团」），一键切换三合一或仅门牌复制。", "Bind records into a reusable profile like Work Delivery or Billing to switch presets and copy in one tap."),
				Button: &wire.EmptyButton{Title: l.t("新建使用场景", "New profile"), Action: wire.Action{ID: "nav:profile_new"}},
			}}
		}
		sec := wire.Section{
			Key:   "tab-profiles",
			Title: l.t("使用场景", "Profiles"),
			Icon:  wire.NavIconStar,
			Items: items,
		}
		if len(owner.Profiles) > 0 {
			sec.Link = &wire.SectionLink{Title: l.t("新建场景", "New profile"), Action: wire.Action{ID: "nav:profile_new"}}
		}
		view.Sections = append(view.Sections, sec)
		return view

	case "identity", "contact", "address", "invoice":
		filtered := filterRecordsByTemplate(owner.Records, st.Tab)
		items := recordRows(filtered, "open_record", l)
		if len(items) == 0 {
			items = []wire.Component{{
				Type:   wire.ComponentEmpty,
				Key:    "empty-cat-" + st.Tab,
				Icon:   l.templateIcon(st.Tab),
				Title:  l.t("暂无"+l.templateName(st.Tab)+"记录", "No "+l.templateName(st.Tab)+" records"),
				Detail: l.t("点击下方按钮添加一条记录，默认采用偏安全密级保护。", "Add a record below with conservative default sensitivity."),
				Button: &wire.EmptyButton{Title: l.t("新建"+l.templateName(st.Tab), "Add "+l.templateShort(st.Tab)), Action: wire.Action{ID: "nav:record_new:" + st.Tab}},
			}}
		}
		sec := wire.Section{
			Key:   "tab-rec-" + st.Tab,
			Title: l.templateName(st.Tab),
			Icon:  l.templateIcon(st.Tab),
			Items: items,
		}
		if len(filtered) > 0 {
			sec.Link = &wire.SectionLink{Title: l.t("新建", "Add"), Action: wire.Action{ID: "nav:record_new:" + st.Tab}}
		}
		view.Sections = append(view.Sections, sec)
		return view
	}

	// Default tab: "all"
	// 1. Pinned high-frequency area right on the first screen.
	var pinnedItems []wire.Component
	var unpinnedProfiles []vault.ProfileInfo
	for _, p := range owner.Profiles {
		if p.Pinned {
			pinnedItems = append(pinnedItems, profileRow(p, "open_pinned_profile", l))
		} else {
			unpinnedProfiles = append(unpinnedProfiles, p)
		}
	}
	var unpinnedRecords []vault.RecordInfo
	for _, r := range owner.Records {
		if r.Pinned {
			pinnedItems = append(pinnedItems, recordRow(r, "open_pinned_record", l))
		} else {
			unpinnedRecords = append(unpinnedRecords, r)
		}
	}
	if len(pinnedItems) > 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key:       "home-pinned",
			Title:     l.t("常用置顶", "Pinned"),
			Icon:      wire.NavIconStar,
			IconColor: "amber",
			Footer:    l.t("点开直接切换预设组合与勾选字段；所有 L2/L3 字段默认掩码展示。", "Tap to switch presets or select fields; L2/L3 values stay masked by default."),
			Items:     pinnedItems,
		})
	}

	// 2. Remaining profiles (or prompt to create one when records exist).
	if len(unpinnedProfiles) > 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key:   "home-profiles",
			Title: l.t("使用场景", "Profiles"),
			Icon:  wire.NavIconList,
			Link:  &wire.SectionLink{Title: l.t("新建场景", "New profile"), Action: wire.Action{ID: "nav:profile_new"}},
			Items: profileRows(unpinnedProfiles, "open_profile", l),
		})
	} else if len(owner.Profiles) == 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key:   "home-profiles-prompt",
			Title: l.t("使用场景", "Profiles"),
			Icon:  wire.NavIconList,
			Items: []wire.Component{{
				Type:     wire.ComponentRow,
				Key:      "create-first-profile",
				Icon:     wire.NavIconPlus,
				Title:    l.t("组合一个常用场景（如公司收件 / 开票）", "Create a usage profile (e.g. Work Delivery)"),
				Subtitle: l.t("绑定多条记录后即可一键切换三合一、仅地址或仅手机号", "Bind records for 1-tap preset switching and copying"),
				Action:   &wire.Action{ID: "nav:profile_new"},
			}},
		})
	}

	// 3. Remaining records.
	if len(unpinnedRecords) > 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key:   "home-records",
			Title: l.t("资料记录", "Records"),
			Icon:  wire.NavIconFolder,
			Link:  &wire.SectionLink{Title: l.t("新建记录", "New record"), Action: wire.Action{ID: "nav:record_new"}},
			Items: recordRows(unpinnedRecords, "open_record", l),
		})
	}

	// 4. Compact quick management bar (ensuring unique action IDs with sections above).
	manageItems := []wire.Component{
		{
			Type:   wire.ComponentRow,
			Key:    "manage-subjects",
			Icon:   wire.NavIconPerson,
			Title:  l.t("主体管理（人物 / 组织）", "Subjects (People & Orgs)"),
			Value:  strconv.Itoa(len(owner.Subjects)),
			Action: &wire.Action{ID: "nav:subjects"},
		},
	}
	if len(unpinnedRecords) == 0 {
		manageItems = append(manageItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "manage-new-record",
			Title:  l.t("新建资料记录", "New record"),
			Action: &wire.Action{ID: "nav:record_new"},
		})
	}
	if len(unpinnedProfiles) == 0 && len(owner.Profiles) > 0 {
		manageItems = append(manageItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "manage-new-profile",
			Title:  l.t("新建使用场景", "New profile"),
			Action: &wire.Action{ID: "nav:profile_new"},
		})
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:   "home-manage",
		Title: l.t("管理", "Manage"),
		Icon:  wire.NavIconSettings,
		Items: manageItems,
	})
	return view
}

func renderSearchResults(svc *vault.Service, owner vault.OwnerState, view *wire.View, st *pageState, l uiLang) *wire.View {
	res, err := svc.Search(st.Query, vault.ChannelOwnerUI)
	if err != nil {
		view.Sections = append(view.Sections, noticeSection(l.t("搜索失败，请重试。", "Search failed. Please try again."), wire.ToneDanger, l))
		return view
	}
	profileMap := make(map[string]vault.ProfileInfo, len(owner.Profiles))
	for _, p := range owner.Profiles {
		profileMap[p.ID] = p
	}
	recordMap := make(map[string]vault.RecordInfo, len(owner.Records))
	for _, r := range owner.Records {
		recordMap[r.ID] = r
	}

	var items []wire.Component
	for _, hit := range res.Hits {
		if hit.ProfileID != "" {
			if st.Tab != tabAll && st.Tab != tabProfiles {
				continue
			}
			row := wire.Component{
				Type:     wire.ComponentRow,
				Key:      "hit-p-" + hit.ProfileID,
				Icon:     wire.NavIconStar,
				Title:    hit.Title,
				Subtitle: hit.Summary,
				Action:   &wire.Action{ID: "open_profile:" + hit.ProfileID},
			}
			if p, ok := profileMap[hit.ProfileID]; ok {
				b := l.maxSensitivityBadge(p.MaxSensitivity)
				row.Badge = &b
				if p.Pinned {
					row.IconColor = "amber"
				}
			}
			items = append(items, row)
			continue
		}
		if st.Tab != tabAll && st.Tab != hit.TemplateID {
			continue
		}
		row := wire.Component{
			Type:     wire.ComponentRow,
			Key:      "hit-r-" + hit.RecordID,
			Icon:     l.templateIcon(hit.TemplateID),
			Title:    hit.Title,
			Subtitle: hit.Summary,
			Action:   &wire.Action{ID: "open_record:" + hit.RecordID},
		}
		if r, ok := recordMap[hit.RecordID]; ok {
			b := l.maxSensitivityBadge(r.MaxSensitivity)
			row.Badge = &b
		}
		items = append(items, row)
	}

	if len(items) == 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key: "search-empty",
			Items: []wire.Component{{
				Type:   wire.ComponentEmpty,
				Key:    "search-no-match",
				Icon:   wire.NavIconSearch,
				Title:  l.t("没有匹配的资料", "No matching items"),
				Detail: l.t("支持按标题、别名、标签、省市区关键词及手机号/税号/账号尾号搜索。", "Search by title, alias, tags, region keywords, or last 4 digits."),
				Button: &wire.EmptyButton{Title: l.t("清除搜索", "Clear search"), Action: wire.Action{ID: "clear_search"}},
			}},
		})
		return view
	}

	view.Sections = append(view.Sections, wire.Section{
		Key:   "search-results",
		Title: l.t(fmt.Sprintf("搜索结果（%d）", len(items)), fmt.Sprintf("Search results (%d)", len(items))),
		Icon:  wire.NavIconSearch,
		Link:  &wire.SectionLink{Title: l.t("清除搜索", "Clear"), Action: wire.Action{ID: "clear_search"}},
		Items: items,
	})
	return view
}

func homeTabs(owner vault.OwnerState, active string, l uiLang) *wire.Tabs {
	counts := map[string]int{}
	for _, r := range owner.Records {
		counts[r.TemplateID]++
	}
	tabs := []wire.Tab{
		{Value: tabAll, Title: l.t("全部", "All"), Badge: countBadge(len(owner.Profiles) + len(owner.Records))},
		{Value: tabProfiles, Title: l.t("场景", "Profiles"), Badge: countBadge(len(owner.Profiles))},
		{Value: "identity", Title: l.templateShort("identity"), Badge: countBadge(counts["identity"])},
		{Value: "contact", Title: l.templateShort("contact"), Badge: countBadge(counts["contact"])},
		{Value: "address", Title: l.templateShort("address"), Badge: countBadge(counts["address"])},
		{Value: "invoice", Title: l.templateShort("invoice"), Badge: countBadge(counts["invoice"])},
	}
	valid := false
	for _, t := range tabs {
		if t.Value == active {
			valid = true
			break
		}
	}
	if !valid {
		active = tabAll
	}
	return &wire.Tabs{
		Name:   "tab",
		Value:  active,
		Items:  tabs,
		Action: wire.Action{ID: "tab"},
	}
}

func countBadge(n int) string {
	if n <= 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func profileRows(profiles []vault.ProfileInfo, actionPrefix string, l uiLang) []wire.Component {
	out := make([]wire.Component, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, profileRow(p, actionPrefix, l))
	}
	return out
}

func profileRow(p vault.ProfileInfo, actionPrefix string, l uiLang) wire.Component {
	icon := wire.NavIconList
	iconColor := ""
	if p.Pinned {
		icon = wire.NavIconStar
		iconColor = "amber"
	}
	badge := l.maxSensitivityBadge(p.MaxSensitivity)
	return wire.Component{
		Type:      wire.ComponentRow,
		Key:       actionPrefix + "-" + p.ID,
		Icon:      icon,
		IconColor: iconColor,
		Title:     p.Title,
		Subtitle:  compactMetaSummary(p.Alias, p.Tags, maskedFieldsPreview(p.Fields, l)),
		Badge:     &badge,
		Action:    &wire.Action{ID: actionPrefix + ":" + p.ID},
	}
}

func recordRows(records []vault.RecordInfo, actionPrefix string, l uiLang) []wire.Component {
	out := make([]wire.Component, 0, len(records))
	for _, r := range records {
		out = append(out, recordRow(r, actionPrefix, l))
	}
	return out
}

func recordRow(r vault.RecordInfo, actionPrefix string, l uiLang) wire.Component {
	badge := l.maxSensitivityBadge(r.MaxSensitivity)
	sub := compactMetaSummary(r.Alias, r.Tags, maskedFieldsPreview(r.Fields, l))
	return wire.Component{
		Type:     wire.ComponentRow,
		Key:      actionPrefix + "-" + r.ID,
		Icon:     l.templateIcon(r.TemplateID),
		Title:    r.Title,
		Subtitle: sub,
		Value:    l.templateShort(r.TemplateID),
		Badge:    &badge,
		Action:   &wire.Action{ID: actionPrefix + ":" + r.ID},
	}
}

func maskedFieldsPreview(fields []vault.FieldInfo, l uiLang) string {
	parts := make([]string, 0, min(len(fields), 4))
	for i, f := range fields {
		if i >= 4 {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, l.fieldLabel(f.Key, f.Label)+": "+f.MaskedValue)
	}
	return strings.Join(parts, " · ")
}

func compactMetaSummary(alias string, tags []string, summary string) string {
	var head []string
	if alias != "" {
		head = append(head, alias)
	}
	if len(tags) > 0 {
		head = append(head, strings.Join(tags, " / "))
	}
	if len(head) == 0 {
		return summary
	}
	if summary == "" {
		return strings.Join(head, " · ")
	}
	return strings.Join(head, " · ") + " — " + summary
}

func (app *vaultApp) renderProfileDetail(svc *vault.Service, request *ext.UIRequest, owner vault.OwnerState, p vault.ProfileInfo, st *pageState, l uiLang) *wire.View {
	revealedFields := p.Fields
	deviceDenied := false
	if st.Reveal {
		if !isTrustedDevice(string(request.ViewerDeviceID)) {
			st.Reveal = false
			deviceDenied = true
		} else if revOwner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{
			Channel:        vault.ChannelOwnerUI,
			Reveal:         true,
			ViewerDeviceID: string(request.ViewerDeviceID),
		}); err == nil {
			if rp, ok := findProfile(revOwner.Profiles, p.ID); ok {
				revealedFields = rp.Fields
			}
		} else {
			st.Reveal = false
			deviceDenied = true
		}
	}

	view := &wire.View{Title: p.Title}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	} else if deviceDenied {
		view.Sections = append(view.Sections, noticeSection(
			l.t("无法确认当前设备身份，已拒绝显示原文。请在已配对的设备上重新打开。", "Device identity could not be verified. Plaintext reveal was denied; reopen on a paired device."),
			wire.ToneDanger, l,
		))
	}

	// Header section
	badges := []wire.Badge{l.maxSensitivityBadge(p.MaxSensitivity)}
	if p.Pinned {
		badges = append(badges, wire.Badge{Text: l.t("已置顶", "Pinned"), Color: "amber"})
	}
	headSub := l.t("使用场景", "Usage Profile")
	if meta := compactMetaSummary(p.Alias, p.Tags, ""); meta != "" {
		headSub += " · " + meta
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:  "profile-head",
		Link: &wire.SectionLink{Title: l.t("返回列表", "Back"), Action: wire.Action{ID: "back:home"}},
		Items: []wire.Component{{
			Type:     wire.ComponentHeader,
			Key:      "profile-header",
			Title:    p.Title,
			Subtitle: headSub,
			Badges:   badges,
			Facts: []wire.Fact{
				{Label: l.t("已绑定字段", "Bound fields"), Value: strconv.Itoa(len(p.Fields))},
				{Label: l.t("预设组合", "Presets"), Value: strconv.Itoa(len(p.AvailableRecipes))},
			},
		}},
	})

	// Quick copy & composition section
	view.Sections = append(view.Sections, buildCopySection(svc, request, copyTarget{
		profileID: p.ID,
		fields:    p.Fields,
		recipes:   p.AvailableRecipes,
	}, st, l))

	// Bound fields list with sensitivity badges
	recordTitles := make(map[string]string, len(owner.Records))
	for _, r := range owner.Records {
		recordTitles[r.ID] = r.Title
	}
	fieldItems := make([]wire.Component, 0, len(revealedFields))
	for _, f := range revealedFields {
		val := f.MaskedValue
		if st.Reveal && f.PlainValue != "" {
			val = f.PlainValue
		}
		overridden := f.EffectiveSensitivity != f.DefaultSensitivity || f.OverrideSensitivity != vault.Inherit
		b := l.sensitivityBadge(f.EffectiveSensitivity, overridden)
		srcTitle := recordTitles[f.SourceRecordID]
		sub := l.t("来源：", "Source: ") + srcTitle + " · " + l.sensitivityShortDesc(f.EffectiveSensitivity)
		fieldItems = append(fieldItems, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "pfield-" + f.Key,
			Title:    l.fieldLabel(f.Key, f.Label),
			Subtitle: sub,
			Value:    val,
			Badge:    &b,
			Action:   &wire.Action{ID: "open_slot_record:" + f.Key + ":" + f.SourceRecordID},
		})
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:    "profile-fields",
		Title:  l.t("绑定字段与密级", "Bound fields & sensitivity"),
		Icon:   wire.NavIconShield,
		Footer: l.t("点任一字段可进入源记录修改内容或调整密级，修改后所有引用场景自动同步。", "Tap any field to edit its source record or adjust sensitivity; updates apply everywhere it is bound."),
		Items:  fieldItems,
	})

	// Profile actions
	pinLabel := l.t("置顶到首页", "Pin to top")
	if p.Pinned {
		pinLabel = l.t("取消置顶", "Unpin")
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:   "profile-actions",
		Title: l.t("场景操作", "Profile actions"),
		Items: []wire.Component{
			{Type: wire.ComponentButton, Key: "p-pin", Title: pinLabel, Action: &wire.Action{ID: "toggle_pin_profile:" + p.ID}},
			{Type: wire.ComponentButton, Key: "p-edit", Title: l.t("编辑场景与绑定", "Edit profile"), Action: &wire.Action{ID: "nav:profile_edit:" + p.ID}},
			{
				Type:  wire.ComponentButton,
				Key:   "p-del",
				Title: l.t("删除场景", "Delete profile"),
				Role:  wire.ButtonRoleDestructive,
				Action: &wire.Action{
					ID: "delete_profile:" + p.ID,
					Confirm: l.t(
						fmt.Sprintf("确定删除使用场景「%s」？引用的原始资料记录不会被删除。", p.Title),
						fmt.Sprintf("Delete profile %q? Underlying records will not be deleted.", p.Title),
					),
				},
			},
		},
	})
	return view
}

func (app *vaultApp) renderRecordDetail(svc *vault.Service, request *ext.UIRequest, owner vault.OwnerState, r vault.RecordInfo, st *pageState, l uiLang) *wire.View {
	revealedFields := r.Fields
	deviceDenied := false
	if st.Reveal {
		if !isTrustedDevice(string(request.ViewerDeviceID)) {
			st.Reveal = false
			deviceDenied = true
		} else if revOwner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{
			Channel:        vault.ChannelOwnerUI,
			Reveal:         true,
			ViewerDeviceID: string(request.ViewerDeviceID),
		}); err == nil {
			if rr, ok := findRecord(revOwner.Records, r.ID); ok {
				revealedFields = rr.Fields
			}
		} else {
			st.Reveal = false
			deviceDenied = true
		}
	}

	view := &wire.View{Title: r.Title}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	} else if deviceDenied {
		view.Sections = append(view.Sections, noticeSection(
			l.t("无法确认当前设备身份，已拒绝显示原文。请在已配对的设备上重新打开。", "Device identity could not be verified. Plaintext reveal was denied; reopen on a paired device."),
			wire.ToneDanger, l,
		))
	}

	badges := []wire.Badge{l.maxSensitivityBadge(r.MaxSensitivity)}
	if r.Sensitivity != vault.Inherit {
		badges = append(badges, wire.Badge{
			Text: l.t("条目覆盖：", "Record: ") + l.sensitivityCode(r.Sensitivity),
			Tone: l.sensitivityTone(r.Sensitivity),
		})
	} else {
		badges = append(badges, wire.Badge{Text: l.t("条目默认", "Record default"), Tone: wire.ToneNeutral})
	}
	if r.Pinned {
		badges = append(badges, wire.Badge{Text: l.t("已置顶", "Pinned"), Color: "amber"})
	}

	subParts := []string{l.templateName(r.TemplateID)}
	if r.SubjectTitle != "" {
		subParts = append(subParts, r.SubjectTitle)
	}
	if meta := compactMetaSummary(r.Alias, r.Tags, ""); meta != "" {
		subParts = append(subParts, meta)
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:  "record-head",
		Link: &wire.SectionLink{Title: l.t("返回列表", "Back"), Action: wire.Action{ID: "back:home"}},
		Items: []wire.Component{{
			Type:     wire.ComponentHeader,
			Key:      "record-header",
			Title:    r.Title,
			Subtitle: strings.Join(subParts, " · "),
			Badges:   badges,
		}},
	})

	// Quick copy & subset section
	view.Sections = append(view.Sections, buildCopySection(svc, request, copyTarget{
		recordID: r.ID,
		fields:   r.Fields,
		recipes:  r.AvailableRecipes,
	}, st, l))

	// Fields with per-field sensitivity badges
	fieldItems := make([]wire.Component, 0, len(revealedFields))
	for _, f := range revealedFields {
		val := f.MaskedValue
		if st.Reveal && f.PlainValue != "" {
			val = f.PlainValue
		}
		overridden := f.OverrideSensitivity != vault.Inherit || r.Sensitivity != vault.Inherit
		b := l.sensitivityBadge(f.EffectiveSensitivity, overridden)
		sub := l.sensitivityShortDesc(f.EffectiveSensitivity)
		if f.OverrideSensitivity != vault.Inherit {
			sub += l.t("（字段手动覆盖）", " (field override)")
		} else if r.Sensitivity != vault.Inherit {
			sub += l.t("（继承条目覆盖）", " (record override)")
		} else {
			sub += l.t("（系统默认）", " (default)")
		}
		fieldItems = append(fieldItems, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "rfield-" + f.Key,
			Title:    l.fieldLabel(f.Key, f.Label),
			Subtitle: sub,
			Value:    val,
			Badge:    &b,
			Action:   &wire.Action{ID: "open_field_sens:" + r.ID + ":" + f.Key},
		})
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:   "record-fields",
		Title: l.t("字段明细与密级", "Fields & sensitivity"),
		Icon:  wire.NavIconShield,
		Link:  &wire.SectionLink{Title: l.t("管理密级", "Manage levels"), Action: wire.Action{ID: "nav:sensitivity:" + r.ID}},
		Items: fieldItems,
	})

	pinLabel := l.t("置顶到首页", "Pin to top")
	if r.Pinned {
		pinLabel = l.t("取消置顶", "Unpin")
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:   "record-actions",
		Title: l.t("记录操作", "Record actions"),
		Items: []wire.Component{
			{Type: wire.ComponentButton, Key: "r-pin", Title: pinLabel, Action: &wire.Action{ID: "toggle_pin_record:" + r.ID}},
			{Type: wire.ComponentButton, Key: "r-edit", Title: l.t("编辑记录", "Edit record"), Action: &wire.Action{ID: "nav:record_edit:" + r.ID}},
			{
				Type:  wire.ComponentButton,
				Key:   "r-del",
				Title: l.t("删除记录", "Delete record"),
				Role:  wire.ButtonRoleDestructive,
				Action: &wire.Action{
					ID: "delete_record:" + r.ID,
					Confirm: l.t(
						fmt.Sprintf("确定删除记录「%s」？删除后无法恢复；若仍有使用场景引用它，请先在场景中解除绑定。", r.Title),
						fmt.Sprintf("Delete record %q? This cannot be undone; remove it from any profiles first if bound.", r.Title),
					),
				},
			},
		},
	})
	return view
}

type copyTarget struct {
	recordID  string
	profileID string
	fields    []vault.FieldInfo
	recipes   []vault.Recipe
}

func buildCopySection(svc *vault.Service, request *ext.UIRequest, target copyTarget, st *pageState, l uiLang) wire.Section {
	// Build preset choices: richest built-in recipes first (e.g. delivery_full / invoice_full),
	// plus "all" if no recipe covers every field, plus "custom".
	orderedRecipes := slices.Clone(target.recipes)
	slices.SortStableFunc(orderedRecipes, func(a, b vault.Recipe) int {
		return cmp.Compare(len(b.Fields), len(a.Fields))
	})
	var choices []wire.Choice
	coversAll := false
	for _, rc := range orderedRecipes {
		if len(rc.Fields) == len(target.fields) {
			coversAll = true
		}
		choices = append(choices, wire.Choice{Value: rc.ID, Title: l.recipeLabel(rc.ID)})
	}
	if !coversAll {
		choices = append(choices, wire.Choice{Value: recipeAll, Title: l.recipeLabel(recipeAll)})
	}
	if len(target.fields) > 1 {
		choices = append(choices, wire.Choice{Value: recipeCustom, Title: l.recipeLabel(recipeCustom)})
	}

	// Ensure active recipe is valid.
	activeRecipe := st.Recipe
	validRecipe := false
	for _, ch := range choices {
		if ch.Value == activeRecipe {
			validRecipe = true
			break
		}
	}
	if !validRecipe && len(choices) > 0 {
		activeRecipe = choices[0].Value
		st.Recipe = activeRecipe
	}

	var items []wire.Component
	if len(choices) > 1 {
		if len(choices) <= maxSegmentedPresets {
			items = append(items, wire.Component{
				Type:    wire.ComponentSegmented,
				Key:     "copy-preset-seg",
				Name:    "recipe",
				Value:   activeRecipe,
				Choices: choices,
				Action:  &wire.Action{ID: "set_recipe"},
			})
		} else {
			for _, ch := range choices {
				title := ch.Title
				if ch.Value == activeRecipe {
					title = "✓ " + title
				}
				items = append(items, wire.Component{
					Type:   wire.ComponentButton,
					Key:    "copy-preset-" + ch.Value,
					Title:  title,
					Action: &wire.Action{ID: "set_recipe:" + ch.Value},
				})
			}
		}
	}

	allKeys := make([]string, 0, len(target.fields))
	validKeySet := make(map[string]bool, len(target.fields))
	for _, f := range target.fields {
		allKeys = append(allKeys, f.Key)
		validKeySet[f.Key] = true
	}

	var selection vault.Selection
	selection.RecordID = target.recordID
	selection.ProfileID = target.profileID
	switch activeRecipe {
	case recipeAll:
		selection.Fields = allKeys
	case recipeCustom:
		var kept []string
		for _, k := range st.SelectedFields {
			if validKeySet[k] && !slices.Contains(kept, k) {
				kept = append(kept, k)
			}
		}
		if len(kept) == 0 {
			kept = allKeys
		}
		st.SelectedFields = kept
		selection.Fields = kept

		fieldChoices := make([]wire.Choice, 0, len(target.fields))
		for _, f := range target.fields {
			fieldChoices = append(fieldChoices, wire.Choice{
				Value: f.Key,
				Title: l.fieldLabel(f.Key, f.Label) + " (" + l.sensitivityCode(f.EffectiveSensitivity) + ")",
			})
		}
		encoded, _ := json.Marshal(kept)
		items = append(items,
			wire.Component{
				Type:    wire.ComponentField,
				Key:     "copy-custom-fields",
				Name:    "fields",
				Label:   l.t("自由勾选要拼装的字段", "Choose fields to combine"),
				Kind:    wire.FieldKindMultichoice,
				Value:   string(encoded),
				Choices: fieldChoices,
			},
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "copy-apply-fields",
				Title:  l.t("应用勾选组合", "Apply selection"),
				Action: &wire.Action{ID: "apply_fields", Submit: true},
			},
		)
	default:
		selection.RecipeID = activeRecipe
	}

	projView := vault.View{
		Channel:        vault.ChannelOwnerUI,
		Reveal:         st.Reveal,
		ViewerDeviceID: string(request.ViewerDeviceID),
	}
	proj, err := svc.Project(selection, projView)
	if err != nil {
		// Fallback to masked view if reveal failed closed.
		st.Reveal = false
		proj, err = svc.Project(selection, vault.View{Channel: vault.ChannelOwnerUI})
	}
	if err == nil {
		badge := l.maxSensitivityBadge(proj.Sensitivity)
		if st.Reveal && proj.Text != "" {
			items = append(items,
				wire.Component{
					Type:      wire.ComponentRow,
					Key:       "copy-status-revealed",
					Icon:      wire.NavIconUnlock,
					IconColor: "green",
					Title:     l.t("原文已展开（可直接点击代码块复制）", "Plaintext revealed (copy from the block below)"),
					Subtitle:  l.recipeLabel(activeRecipe),
					Badge:     &badge,
				},
				wire.Component{
					Type: wire.ComponentCode,
					Key:  "copy-code-block",
					Text: proj.Text,
				},
				wire.Component{
					Type:   wire.ComponentButton,
					Key:    "copy-hide-btn",
					Title:  l.t("隐藏原文", "Hide plaintext"),
					Action: &wire.Action{ID: "reveal:off"},
				},
			)
		} else {
			items = append(items,
				wire.Component{
					Type:     wire.ComponentRow,
					Key:      "copy-status-masked",
					Icon:     wire.NavIconLock,
					Title:    l.t("当前组合预览（已掩码防肩窥）", "Selection preview (masked)"),
					Subtitle: proj.Summary,
					Badge:    &badge,
				},
				wire.Component{
					Type:   wire.ComponentButton,
					Key:    "copy-reveal-btn",
					Title:  l.t("显示原文并复制", "Reveal plaintext to copy"),
					Action: &wire.Action{ID: "reveal:on"},
				},
			)
		}
	}

	return wire.Section{
		Key:    "copy-section",
		Title:  l.t("快捷填表与复制", "Quick fill & copy"),
		Icon:   wire.NavIconDoc,
		Footer: l.t("默认掩码展示；点击「显示原文并复制」时将校验当前配对设备身份。", "Masked by default to prevent shoulder surfing; revealing plaintext verifies your paired device."),
		Items:  items,
	}
}

func renderSensitivityView(r vault.RecordInfo, st *pageState, l uiLang) *wire.View {
	view := &wire.View{Title: l.t("密级管理", "Sensitivity") + " · " + r.Title}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	// Header
	recPolicyText := l.t("跟随字段默认", "Follow field defaults")
	if r.Sensitivity != vault.Inherit {
		recPolicyText = l.sensitivityShortDesc(r.Sensitivity) + l.t("（手动覆盖）", " (custom override)")
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:  "sens-head",
		Link: &wire.SectionLink{Title: l.t("返回记录", "Back to record"), Action: wire.Action{ID: "back:record:" + r.ID}},
		Items: []wire.Component{{
			Type:     wire.ComponentHeader,
			Key:      "sens-header",
			Title:    r.Title,
			Subtitle: l.t("L1 可对话直出 · L2 对话仅摘要 · L3 绝不进对话（助手无权降低密级）", "L1 Chat plaintext · L2 Masked in chat · L3 Local only (assistant cannot lower)"),
			Badges:   []wire.Badge{l.maxSensitivityBadge(r.MaxSensitivity)},
		}},
	})

	// Record-level sensitivity controls
	recBadge := l.sensitivityBadge(r.MaxSensitivity, r.Sensitivity != vault.Inherit)
	recItems := []wire.Component{{
		Type:     wire.ComponentRow,
		Key:      "sens-rec-cur",
		Icon:     wire.NavIconShield,
		Title:    l.t("整条记录密级", "Record-level sensitivity"),
		Subtitle: recPolicyText,
		Badge:    &recBadge,
	}}
	for _, opt := range []struct {
		level vault.Sensitivity
		title string
	}{
		{vault.Inherit, l.t("恢复字段默认", "Reset to field defaults")},
		{vault.L1, l.t("整条设为 L1（可对话直出）", "Set record to L1 (Chat plaintext)")},
		{vault.L2, l.t("整条设为 L2（默认仅摘要）", "Set record to L2 (Masked in chat)")},
		{vault.L3, l.t("整条设为 L3（绝不进对话）", "Set record to L3 (Local only)")},
	} {
		if opt.level == r.Sensitivity {
			continue
		}
		recItems = append(recItems, sensitivityActionButton(r, "", r.Title, opt.level, opt.title, l))
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:    "sens-record",
		Title:  l.t("条目级密级", "Record level"),
		Footer: l.t("整条覆盖会作用于未单独设置覆盖的所有字段；将 L2/L3 降为 L1 必须二次确认。", "Record overrides apply to all fields without a field-level override; lowering L2/L3 to L1 requires confirmation."),
		Items:  recItems,
	})

	// Field-level sensitivity controls
	for _, f := range r.Fields {
		label := l.fieldLabel(f.Key, f.Label)
		overridden := f.OverrideSensitivity != vault.Inherit
		b := l.sensitivityBadge(f.EffectiveSensitivity, overridden || r.Sensitivity != vault.Inherit)
		statusDesc := l.t("默认 ", "Default ") + l.sensitivityCode(f.DefaultSensitivity)
		if overridden {
			statusDesc += l.t(" · 当前字段手动覆盖为 ", " · Field override: ") + l.sensitivityCode(f.OverrideSensitivity)
		} else if r.Sensitivity != vault.Inherit {
			statusDesc += l.t(" · 继承条目覆盖 ", " · Inheriting record: ") + l.sensitivityCode(r.Sensitivity)
		}
		fItems := []wire.Component{{
			Type:     wire.ComponentRow,
			Key:      "sens-f-cur-" + f.Key,
			Title:    label,
			Subtitle: statusDesc,
			Value:    f.MaskedValue,
			Badge:    &b,
		}}
		for _, opt := range []struct {
			level vault.Sensitivity
			title string
		}{
			{vault.Inherit, l.t("恢复继承默认", "Inherit default")},
			{vault.L1, l.t("设为 L1（可对话直出）", "Set L1 (Chat plaintext)")},
			{vault.L2, l.t("设为 L2（默认仅摘要）", "Set L2 (Masked in chat)")},
			{vault.L3, l.t("设为 L3（绝不进对话）", "Set L3 (Local only)")},
		} {
			if opt.level == f.OverrideSensitivity {
				continue
			}
			fItems = append(fItems, sensitivityActionButton(r, f.Key, r.Title+" · "+label, opt.level, opt.title, l))
		}
		view.Sections = append(view.Sections, wire.Section{
			Key:   "sens-field-" + f.Key,
			Title: label,
			Items: fItems,
		})
	}
	return view
}

func sensitivityActionButton(r vault.RecordInfo, fieldKey, targetName string, level vault.Sensitivity, title string, l uiLang) wire.Component {
	needsConfirm := r.NeedsChatDisclosureConfirmation(fieldKey, level)
	prefix := "set_sens"
	confirmText := ""
	if needsConfirm {
		prefix = "set_sens_confirm"
		confirmText = l.confirmChatDisclosure(targetName)
	}
	actionID := fmt.Sprintf("%s:%s:%s:%d", prefix, r.ID, fieldKey, level)
	key := fmt.Sprintf("sens-btn-%s-%d", cmp.Or(fieldKey, "rec"), level)
	return wire.Component{
		Type:  wire.ComponentButton,
		Key:   key,
		Title: title,
		Action: &wire.Action{
			ID:      actionID,
			Confirm: confirmText,
		},
	}
}

func (app *vaultApp) handleSetSensitivity(svc *vault.Service, st *pageState, arg string, confirmed bool, l uiLang) string {
	parts := strings.Split(arg, ":")
	if len(parts) != 3 {
		st.Notice = l.t("密级参数无效。", "Invalid sensitivity parameters.")
		st.NoticeTone = wire.ToneDanger
		return ""
	}
	recID, fieldKey := parts[0], parts[1]
	lvlNum, err := strconv.Atoi(parts[2])
	if err != nil || lvlNum < 0 || lvlNum > int(vault.L3) {
		st.Notice = l.t("无效的密级选项。", "Invalid sensitivity level.")
		st.NoticeTone = wire.ToneDanger
		return ""
	}
	change := vault.SensitivityChange{
		RecordID:                recID,
		FieldKey:                fieldKey,
		Level:                   vault.Sensitivity(lvlNum),
		ConfirmedChatDisclosure: confirmed,
	}
	newVer, err := svc.SetSensitivity(vault.ActorOwnerUI, st.Version, change)
	if err != nil {
		switch {
		case errors.Is(err, vault.ErrConfirmationRequired):
			st.Notice = l.t(
				"将 L2/L3 资料调整为 L1 会允许助手在对话中读取原文，必须经过二次确认后才能提交。",
				"Lowering L2/L3 data to L1 allows plaintext in chat and requires explicit confirmation.",
			)
			st.NoticeTone = wire.ToneDanger
		case isConflictError(err):
			st.Notice = l.t(
				"资料库已被其他操作更新，本次密级修改未覆盖。请确认最新状态后再重试。",
				"The vault changed in another request. Your sensitivity update was not applied; review the latest state and retry.",
			)
			st.NoticeTone = wire.ToneCaution
		default:
			st.Notice = l.t("更新密级失败，请刷新后重试。", "Could not update sensitivity. Refresh and try again.")
			st.NoticeTone = wire.ToneDanger
		}
		return ""
	}
	st.Version = newVer
	return l.t("密级已更新", "Sensitivity updated")
}

func (app *vaultApp) handleTogglePinRecord(svc *vault.Service, st *pageState, id string, l uiLang) string {
	// Toggle pin safely without touching plaintext or sensitivity: load raw snapshot via InspectOwner?
	// Wait: Save() requires all fields to be passed in Record.Fields, so toggling pin must not expose plaintext to UI,
	// OR we only allow toggling pin when we have the record's fields via trusted internal read?
	// Look: we are inside the owner UI process and NEVER send plaintext out in the response!
	// Wait: can we read the record without leaking plaintext? We only need to preserve the existing fields when toggling Pinned!
	// Let's check: InspectOwner requires Reveal+trusted device to return PlainValue; we can use a trusted device check OR
	// add a dedicated TogglePin method in internal/vault/owner.go so pinning NEVER requires decrypting into UI code AND works even without Reveal!
	newVer, pinned, err := svc.TogglePin(vault.ActorOwnerUI, st.Version, vault.PinTarget{RecordID: id})
	if err != nil {
		if isConflictError(err) {
			st.Notice = l.t("资料库已被其他操作更新，请刷新后再试。", "The vault changed in another request. Refresh and try again.")
			st.NoticeTone = wire.ToneCaution
		} else {
			st.Notice = l.t("更新置顶状态失败。", "Could not update pin state.")
			st.NoticeTone = wire.ToneDanger
		}
		return ""
	}
	st.Version = newVer
	if pinned {
		return l.t("已置顶到首页", "Pinned to top")
	}
	return l.t("已取消置顶", "Unpinned")
}

func (app *vaultApp) handleTogglePinProfile(svc *vault.Service, st *pageState, id string, l uiLang) string {
	newVer, pinned, err := svc.TogglePin(vault.ActorOwnerUI, st.Version, vault.PinTarget{ProfileID: id})
	if err != nil {
		if isConflictError(err) {
			st.Notice = l.t("资料库已被其他操作更新，请刷新后再试。", "The vault changed in another request. Refresh and try again.")
			st.NoticeTone = wire.ToneCaution
		} else {
			st.Notice = l.t("更新置顶状态失败。", "Could not update pin state.")
			st.NoticeTone = wire.ToneDanger
		}
		return ""
	}
	st.Version = newVer
	if pinned {
		return l.t("已置顶到首页", "Pinned to top")
	}
	return l.t("已取消置顶", "Unpinned")
}

func defaultFieldsForRecipe(svc *vault.Service, st pageState) []string {
	owner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
	if err != nil {
		return nil
	}
	if st.Recipe != "" && st.Recipe != recipeAll && st.Recipe != recipeCustom {
		for _, rc := range vault.Recipes() {
			if rc.ID == st.Recipe {
				return slices.Clone(rc.Fields)
			}
		}
	}
	if st.Screen == screenProfile {
		if p, ok := findProfile(owner.Profiles, st.ID); ok {
			out := make([]string, 0, len(p.Fields))
			for _, f := range p.Fields {
				out = append(out, f.Key)
			}
			return out
		}
	}
	if st.Screen == screenRecord {
		if r, ok := findRecord(owner.Records, st.ID); ok {
			out := make([]string, 0, len(r.Fields))
			for _, f := range r.Fields {
				out = append(out, f.Key)
			}
			return out
		}
	}
	return nil
}

func noticeSection(msg, tone string, l uiLang) wire.Section {
	icon := wire.NavIconInfo
	if tone == wire.ToneDanger || tone == wire.ToneCaution {
		icon = wire.NavIconWarning
	}
	badge := wire.Badge{Text: l.t("提示", "Notice"), Tone: cmp.Or(tone, wire.ToneNeutral)}
	return wire.Section{
		Key: "notice-sec",
		Items: []wire.Component{{
			Type:  wire.ComponentRow,
			Key:   "notice-row",
			Icon:  icon,
			Title: msg,
			Badge: &badge,
		}},
	}
}

func findProfile(profiles []vault.ProfileInfo, id string) (vault.ProfileInfo, bool) {
	for _, p := range profiles {
		if p.ID == id {
			return p, true
		}
	}
	return vault.ProfileInfo{}, false
}

func findRecord(records []vault.RecordInfo, id string) (vault.RecordInfo, bool) {
	for _, r := range records {
		if r.ID == id {
			return r, true
		}
	}
	return vault.RecordInfo{}, false
}

func findSubject(subjects []vault.Subject, id string) (vault.Subject, bool) {
	for _, s := range subjects {
		if s.ID == id {
			return s, true
		}
	}
	return vault.Subject{}, false
}

func filterRecordsByTemplate(records []vault.RecordInfo, templateID string) []vault.RecordInfo {
	var out []vault.RecordInfo
	for _, r := range records {
		if r.TemplateID == templateID {
			out = append(out, r)
		}
	}
	return out
}
