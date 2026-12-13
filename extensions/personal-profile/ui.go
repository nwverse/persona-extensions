package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/store"
	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/vault"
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
	screenSecurity    = "security"

	tabAll      = "all"
	tabProfiles = "profiles"

	recipeAll    = "_all"
	recipeCustom = "_custom"

	maxSegmentedPresets   = 5
	maxSearchLen          = 120
	maxStateIDLen         = 64
	idleLockTimeout       = 15 * time.Minute
	expiryAlertWindowDays = 90
)

var errVaultKeyNotConfigured = errors.New("vault_key is not configured")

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
	mu         sync.Mutex
	dataDir    string
	vaultKey   string
	locale     string
	state      openResult
	lastActive time.Time
	autoLocked bool
	now        func() time.Time
	idleLock   time.Duration
}

func newVaultApp() *vaultApp {
	return &vaultApp{
		now:      time.Now,
		idleLock: idleLockTimeout,
	}
}

func (app *vaultApp) currentTime() time.Time {
	if app.now != nil {
		return app.now()
	}
	return time.Now()
}

func (app *vaultApp) lockTimeout() time.Duration {
	if app.idleLock > 0 {
		return app.idleLock
	}
	return idleLockTimeout
}

func (app *vaultApp) configure(dataDir, vaultKey, locale string) {
	app.mu.Lock()
	defer app.mu.Unlock()
	app.dataDir = dataDir
	app.vaultKey = vaultKey
	app.locale = locale
	app.reloadLocked()
}

func (app *vaultApp) reload() openResult {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.reloadLocked()
}

func (app *vaultApp) reloadLocked() openResult {
	if app.state.store != nil {
		app.state.store.Lock()
	}
	app.lastActive = time.Time{}
	app.autoLocked = false
	app.state = openVault(app.dataDir, app.vaultKey)
	return app.state
}

func (app *vaultApp) snapshot() (openResult, string) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.status == vaultReady && app.state.store != nil && app.state.store.KeyMode() == store.KeyModePassphrase {
		if app.state.store.IsLocked() {
			app.endSessionLocked(false)
		} else if !app.lastActive.IsZero() && app.currentTime().Sub(app.lastActive) >= app.lockTimeout() {
			app.endSessionLocked(true)
		}
	}
	return app.state, app.locale
}

func (app *vaultApp) touchActivity(open openResult) bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.service != open.service || open.store != nil && open.store.IsLocked() {
		return false
	}
	if open.store != nil && open.store.KeyMode() == store.KeyModePassphrase {
		app.lastActive = app.currentTime()
	}
	return true
}

func (app *vaultApp) wasAutoLocked() bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	return app.autoLocked
}

func (app *vaultApp) configuredKeyStatus() keyStatus {
	app.mu.Lock()
	defer app.mu.Unlock()
	return checkKey(app.vaultKey)
}

func (app *vaultApp) unlock(passphrase string) (openResult, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.status != vaultLockedPassphrase || app.state.store == nil {
		return app.state, store.ErrKeyMode
	}
	if err := app.state.store.Unlock(passphrase); err != nil {
		return app.state, err
	}
	svc := vault.NewService(app.state.store)
	if _, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI}); err != nil {
		app.state.store.Lock()
		return app.state, err
	}
	app.state.status = vaultReady
	app.state.service = svc
	app.lastActive = app.currentTime()
	app.autoLocked = false
	return app.state, nil
}

func (app *vaultApp) lockNow() bool {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.status != vaultReady || app.state.store == nil || app.state.store.KeyMode() != store.KeyModePassphrase {
		return false
	}
	app.endSessionLocked(false)
	return true
}

func (app *vaultApp) endSessionLocked(auto bool) {
	app.state.store.Lock()
	app.state.status = vaultLockedPassphrase
	app.state.service = nil
	app.lastActive = time.Time{}
	app.autoLocked = auto
}

func (app *vaultApp) enablePassphrase(newPass string) error {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.status != vaultReady || app.state.store == nil || app.state.store.KeyMode() != store.KeyModeVaultKey {
		return store.ErrKeyMode
	}
	_, err := app.state.store.EnablePassphrase(newPass)
	return app.finishRotationLocked(err)
}

func (app *vaultApp) changePassphrase(curPass, newPass string) error {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.status != vaultReady || app.state.store == nil || app.state.store.KeyMode() != store.KeyModePassphrase || app.state.store.IsLocked() {
		return store.ErrLocked
	}
	_, err := app.state.store.ChangePassphrase(curPass, newPass)
	return app.finishRotationLocked(err)
}

func (app *vaultApp) disablePassphrase(curPass string) error {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.state.status != vaultReady || app.state.store == nil || app.state.store.KeyMode() != store.KeyModePassphrase || app.state.store.IsLocked() {
		return store.ErrLocked
	}
	if checkKey(app.vaultKey) != keyReady {
		return errVaultKeyNotConfigured
	}
	_, err := app.state.store.DisablePassphrase(curPass, app.vaultKey)
	return app.finishRotationLocked(err)
}

func (app *vaultApp) finishRotationLocked(err error) error {
	if err != nil && !errors.Is(err, store.ErrDirSync) {
		return err
	}
	if app.state.store.KeyMode() == store.KeyModePassphrase {
		app.lastActive = app.currentTime()
	} else {
		app.lastActive = time.Time{}
	}
	app.autoLocked = false
	return err
}

func (app *vaultApp) render(_ context.Context, request *ext.UIRequest) (*wire.View, error) {
	open, defaultLocale := app.snapshot()
	l := langFor(cmp.Or(request.Locale, defaultLocale, "zh-Hans"))
	var st pageState
	if err := request.DecodeState(&st); err != nil {
		st = pageState{}
	}
	st.clean()
	return app.renderState(open, request, st, l), nil
}

func (app *vaultApp) action(_ context.Context, request *ext.UIRequest) (*wire.ActionResult, error) {
	open, defaultLocale := app.snapshot()
	l := langFor(cmp.Or(request.Locale, defaultLocale, "zh-Hans"))

	if open.status == vaultLockedPassphrase {
		if request.Action == "unlock" {
			return app.handleUnlockAction(request, l)
		}
		return &wire.ActionResult{View: app.renderBlockedView(open, l)}, nil
	}

	if request.Action == "refresh" && open.status != vaultReady {
		open = app.reload()
	} else if open.status != vaultReady || open.service == nil {
		return nil, &ext.Error{Code: "invalid", Message: "Vault is not ready"}
	}

	var st pageState
	if err := request.DecodeState(&st); err != nil {
		st = pageState{}
	}
	st.clean()
	st.Notice = ""
	st.NoticeTone = ""
	if request.Action == "refresh" {
		return &wire.ActionResult{View: app.renderState(open, request, st, l)}, nil
	}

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
	case "show_all":
		st = pageState{Tab: tabAll}
	case "tab":
		tab := cmp.Or(arg, request.Values["tab"], tabAll)
		st.Screen = screenHome
		st.Tab = tab
		st.Reveal = false
	case "filter":
		tab := cmp.Or(arg, request.Values["category"], tabAll)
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
	case "open_record", "open_pinned_record", "open_expiry_record":
		st = pageState{Screen: screenRecord, Tab: st.Tab, Query: st.Query, ID: arg}
	case "open_slot_record":
		_, recID, _ := strings.Cut(arg, ":")
		st = pageState{Screen: screenRecord, Tab: st.Tab, Query: st.Query, ID: recID}
	case "open_field_sens":
		recID, _, _ := strings.Cut(arg, ":")
		st = pageState{Screen: screenSensitivity, Tab: st.Tab, Query: st.Query, ID: recID}
	case "nav":
		switch {
		case arg == "security":
			st = pageState{Screen: screenSecurity, Tab: st.Tab}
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
	case "lock_now":
		if app.lockNow() {
			return &wire.ActionResult{
				View: renderPassphraseUnlockView(
					l.t("资料库已立即锁定，输入主密码可重新解锁。", "Vault locked. Enter your master passphrase to unlock again."),
					wire.ToneNeutral, false, l,
				),
				Toast: l.t("资料库已锁定", "Vault locked"),
			}, nil
		}
		st.Screen = screenSecurity
		st.Notice = l.t("当前处于免密模式，启用主密码保护后可使用立即锁定与自动锁定。", "Immediate lock is available when master passphrase mode is enabled.")
		st.NoticeTone = wire.ToneCaution
	case "enable_passphrase":
		st.Screen = screenSecurity
		toast = app.handleEnablePassphrase(request, &st, l)
	case "change_passphrase":
		st.Screen = screenSecurity
		toast = app.handleChangePassphrase(request, &st, l)
	case "disable_passphrase":
		st.Screen = screenSecurity
		toast = app.handleDisablePassphrase(request, &st, l)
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

	view := app.renderState(open, request, st, l)
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func (app *vaultApp) handleUnlockAction(request *ext.UIRequest, l uiLang) (*wire.ActionResult, error) {
	pass := request.Values["passphrase"]
	if strings.TrimSpace(pass) == "" {
		return &wire.ActionResult{
			View: renderPassphraseUnlockView(
				l.t("请输入主密码后再点击解锁。", "Enter your master passphrase to unlock."),
				wire.ToneCaution, false, l,
			),
		}, nil
	}
	open, err := app.unlock(pass)
	if err != nil {
		var msg string
		switch {
		case errors.Is(err, store.ErrInvalidPassphrase):
			msg = l.t("主密码格式不正确（至少 8 个非空字符），请核对后重试。", "Passphrase must be at least 8 non-blank characters. Check and try again.")
		case errors.Is(err, store.ErrInvalidKey), errors.Is(err, store.ErrCorruptedVault):
			msg = l.t("主密码不正确或密文校验失败，资料库仍保持锁定，原文件未被修改。", "Incorrect passphrase or integrity check failed. The vault remains locked and untouched.")
		case errors.Is(err, store.ErrUnsupportedFormat):
			msg = l.t("资料库格式版本不受支持，原文件已完整保留。", "Unsupported vault format version. Original file preserved.")
		default:
			msg = l.t("解锁资料库失败，请检查本地存储权限后重试。", "Could not unlock the vault. Check local storage permissions and try again.")
		}
		return &wire.ActionResult{
			View: renderPassphraseUnlockView(msg, wire.ToneDanger, false, l),
		}, nil
	}
	st := pageState{Screen: screenHome, Tab: tabAll}
	return &wire.ActionResult{
		View:  app.renderState(open, request, st, l),
		Toast: l.t("资料库已解锁", "Vault unlocked"),
	}, nil
}

func renderPassphraseUnlockView(notice, noticeTone string, autoLocked bool, l uiLang) *wire.View {
	view := &wire.View{Title: l.appTitle()}
	if notice != "" {
		view.Sections = append(view.Sections, noticeSection(notice, noticeTone, l))
	} else if autoLocked {
		view.Sections = append(view.Sections, noticeSection(
			l.t("超过 15 分钟无操作，资料库已自动锁定。请输入主密码重新解锁。", "Vault auto-locked after 15 minutes of inactivity. Enter your master passphrase to unlock."),
			wire.ToneCaution, l,
		))
	}
	view.Sections = append(view.Sections, wire.Section{
		Key: "passphrase-unlock-sec",
		Footer: l.t(
			"锁定期间助手与所有查询工具均无法读取资料；主密码无法找回，请妥善保留离线备份。",
			"Assistant tools cannot access any data while locked. Master passphrases cannot be recovered; keep an offline backup.",
		),
		Items: []wire.Component{
			{
				Type:     wire.ComponentHeader,
				Key:      "unlock-header",
				Title:    l.t("个人档案已锁定（Argon2id 主密码保护）", "Personal Profile locked (Argon2id passphrase)"),
				Subtitle: l.t("本地 AES-256-GCM 加密 · 15 分钟无操作自动锁定", "Local AES-256-GCM encryption · 15-minute idle auto-lock"),
				Badges: []wire.Badge{
					{Text: l.t("已锁定", "Locked"), Tone: wire.ToneCaution},
					{Text: l.t("仅本地解密", "Local only"), Tone: wire.ToneNeutral},
				},
			},
			{
				Type:  wire.ComponentText,
				Style: wire.TextStyleBody,
				Key:   "unlock-desc",
				Text: l.t(
					"输入主密码解锁本地加密文件 vault.pv。主密码仅在本机内存参与密钥派生，不回显、不落盘、不会上传云端。",
					"Enter your master passphrase to unlock local encrypted vault.pv. Your passphrase is used only in local memory and is never echoed, saved, or uploaded.",
				),
			},
			{
				Type:        wire.ComponentField,
				Key:         "unlock-passphrase",
				Name:        "passphrase",
				Label:       l.t("主密码", "Master passphrase"),
				Kind:        wire.FieldKindSecret,
				Placeholder: l.t("输入主密码（至少 8 位）", "Enter master passphrase (8+ chars)"),
			},
			{
				Type:   wire.ComponentButton,
				Key:    "unlock-submit",
				Title:  l.t("解锁", "Unlock"),
				Action: &wire.Action{ID: "unlock", Submit: true},
			},
		},
	})
	return view
}

func (app *vaultApp) renderBlockedView(open openResult, l uiLang) *wire.View {
	var title, subtitle, badgeText, badgeTone string
	var items []wire.Component
	var footer string

	switch open.status {
	case vaultLockedPassphrase:
		return renderPassphraseUnlockView("", "", app.wasAutoLocked(), l)
	case vaultMissingKey:
		title = l.t("先设置本地加密密钥", "Set up your local encryption key")
		subtitle = l.t("本地 AES-256-GCM 单文件加密，配置一次即可日常使用", "Local AES-256-GCM encrypted vault, configured once")
		badgeText = l.t("待配置", "Setup needed")
		badgeTone = wire.ToneCaution
		items = []wire.Component{
			{Type: wire.ComponentText, Style: wire.TextStyleBody, Text: l.t(
				"1. 在本机生成 32 字节随机密钥（例如 openssl rand -hex 32），在「设置 › 扩展 › 个人档案」中填写 64 位十六进制值。不要把密钥发到聊天里。",
				"1. Generate 32 random bytes locally (for example: openssl rand -hex 32) and enter the 64 hexadecimal digits in Settings › Extensions › Personal Profile. Never paste the key into chat.",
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
				"请在「设置 › 扩展 › 个人档案」中重新填写独立备份的 64 位十六进制密钥，然后点击下方「重新检查」。",
				"Re-enter your backed-up 64-character hexadecimal key in Settings › Extensions › Personal Profile, then choose Check again.",
			)},
		}
	case vaultInvalidKey:
		title = l.t("密钥格式不正确", "Invalid key format")
		subtitle = l.t("需要 32 字节（64 位十六进制）随机密钥", "Requires 32 random bytes as 64 hexadecimal digits")
		badgeText = l.t("格式无效", "Invalid key")
		badgeTone = wire.ToneDanger
		msg := l.t(
			"当前填写的 vault_key 不是有效的 64 位十六进制字符串。请在「设置 › 扩展 › 个人档案」中修正后重试。",
			"The configured vault_key is not a valid 64-character hexadecimal string. Fix it in Settings › Extensions › Personal Profile and try again.",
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
				"请确认「设置 › 扩展 › 个人档案」中的密钥与备份一致，或从已验证的备份文件恢复 vault.pv。",
				"Verify that vault_key in Settings › Extensions › Personal Profile matches your backup, or restore vault.pv from a verified backup.",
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

func (app *vaultApp) renderState(open openResult, request *ext.UIRequest, st pageState, l uiLang) *wire.View {
	if open.status != vaultReady || open.service == nil {
		return app.renderBlockedView(open, l)
	}
	svc := open.service
	owner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{Channel: vault.ChannelOwnerUI})
	if err != nil {
		return app.renderBlockedView(openResult{status: classifyStoreError(err), vaultExists: true}, l)
	}

	var view *wire.View
	switch st.Screen {
	case screenSecurity:
		st.Version = owner.Version
		view = app.renderSecurityView(open, owner, &st, l)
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
		view = app.renderHomeView(open, owner, &st, l)
	}
	if !app.touchActivity(open) {
		return renderPassphraseUnlockView("", "", app.wasAutoLocked(), l)
	}
	st.clean()
	view.State = ext.EncodeState(st)
	return view
}

func (app *vaultApp) renderHomeView(open openResult, owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	svc := open.service
	passphraseMode := open.store != nil && open.store.KeyMode() == store.KeyModePassphrase
	filter := homeFilter(owner, st.Tab, l)
	tabs, extraCategory := homeTabs(owner, filter.Value, l)
	view := &wire.View{
		Title: l.appTitle(),
		Search: &wire.Search{
			Placeholder: l.t("搜别名、标签、标题、省市区、尾号…", "Search alias, tags, title, region, last 4…"),
			Value:       st.Query,
			Action:      wire.Action{ID: "search"},
		},
		Filter: filter,
		Tabs:   tabs,
	}

	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}
	if extraCategory {
		view.Sections = append(view.Sections, wire.Section{
			Key: "category-reset",
			Items: []wire.Component{{
				Type: wire.ComponentButton, Key: "show-all", Title: l.t("查看全部", "Show all"),
				Action: &wire.Action{ID: "show_all"},
			}},
		})
	}

	if st.Query != "" {
		return renderSearchResults(svc, owner, view, st, l)
	}

	// First-use clean welcome when the vault has no records and no profiles yet.
	if len(owner.Profiles) == 0 && len(owner.Records) == 0 {
		modeBadge := wire.Badge{Text: l.t("AES-256-GCM 已解锁", "Encrypted · Ready"), Tone: wire.TonePositive}
		if passphraseMode {
			modeBadge = wire.Badge{Text: l.t("Argon2id 主密码已解锁", "Passphrase · Unlocked"), Tone: wire.TonePositive}
		}
		emptyItems := []wire.Component{
			{
				Type:     wire.ComponentHeader,
				Key:      "empty-header",
				Title:    l.appTitle(),
				Subtitle: l.t("本地加密管理收件、银行卡、证件、开票与紧急资料，默认掩码防肩窥", "Locally encrypted addresses, bank cards, documents, invoices and health info, masked by default"),
				Badges: []wire.Badge{
					modeBadge,
					{Text: l.t("默认从严密级", "Conservative L1–L3"), Tone: wire.ToneNeutral},
				},
			},
			{
				Type:   wire.ComponentEmpty,
				Key:    "empty-cta",
				Icon:   wire.NavIconLock,
				Title:  l.t("资料库还是空的", "Your vault is empty"),
				Detail: l.t("先添加一条姓名、手机、地址、银行卡或证件记录，再组合成常用场景，3 秒完成复制填表。", "Add your first identity, contact, address, bank card, or document record, then combine them into pinned profiles for 3-second form filling."),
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
			{
				Type:   wire.ComponentButton,
				Key:    "empty-security",
				Title:  l.t("安全与密钥设置", "Security & key settings"),
				Action: &wire.Action{ID: "nav:security"},
			},
		}
		if passphraseMode {
			emptyItems = append(emptyItems, wire.Component{
				Type:   wire.ComponentButton,
				Key:    "empty-lock-now",
				Title:  l.t("立即锁定", "Lock now"),
				Action: &wire.Action{ID: "lock_now"},
			})
		}
		view.Sections = append(view.Sections, wire.Section{
			Key:   "home-empty",
			Items: emptyItems,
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

	case tabAll:
		// Handled below.

	default:
		if _, ok := findTemplate(st.Tab); ok {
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
	}

	// Default tab: "all"
	// 0. Non-sensitive document expiry alerts banner right at the top when any document is expired or expiring within 90 days.
	if alerts, err := svc.ExpiryAlerts(app.currentTime(), expiryAlertWindowDays); err == nil && len(alerts) > 0 {
		view.Sections = append(view.Sections, expiryAlertsSection(alerts, l))
	}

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

	// 4. Compact quick management & security bar (ensuring unique action IDs with sections above).
	secBadge := wire.Badge{Text: l.t("免密", "Vault key"), Tone: wire.ToneNeutral}
	secSub := l.t("免密模式（vault_key）· 可升级主密码保护", "Key mode (vault_key) · Upgrade to passphrase")
	if passphraseMode {
		secBadge = wire.Badge{Text: l.t("主密码", "Passphrase"), Tone: wire.TonePositive}
		secSub = l.t("Argon2id 主密码保护 · 15 分钟无操作自动锁定", "Argon2id passphrase · 15m idle auto-lock")
	}
	manageItems := []wire.Component{
		{
			Type:     wire.ComponentRow,
			Key:      "manage-security",
			Icon:     wire.NavIconShield,
			Title:    l.t("安全与密钥设置", "Security & key settings"),
			Subtitle: secSub,
			Badge:    &secBadge,
			Action:   &wire.Action{ID: "nav:security"},
		},
		{
			Type:   wire.ComponentRow,
			Key:    "manage-subjects",
			Icon:   wire.NavIconPerson,
			Title:  l.t("主体管理（人物 / 组织）", "Subjects (People & Orgs)"),
			Value:  strconv.Itoa(len(owner.Subjects)),
			Action: &wire.Action{ID: "nav:subjects"},
		},
	}
	if passphraseMode {
		manageItems = append(manageItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "manage-lock-now",
			Title:  l.t("立即锁定资料库", "Lock vault now"),
			Action: &wire.Action{ID: "lock_now"},
		})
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
		Title: l.t("管理与安全", "Manage & security"),
		Icon:  wire.NavIconSettings,
		Items: manageItems,
	})
	return view
}

func expiryAlertBadge(alert vault.ExpiryAlert, l uiLang) wire.Badge {
	switch {
	case alert.DaysLeft < 0:
		days := -alert.DaysLeft
		return wire.Badge{
			Text: l.t(fmt.Sprintf("已过期 %d 天", days), fmt.Sprintf("Expired %dd ago", days)),
			Tone: wire.ToneDanger,
		}
	case alert.DaysLeft == 0:
		return wire.Badge{
			Text: l.t("今天到期", "Expires today"),
			Tone: wire.ToneDanger,
		}
	default:
		return wire.Badge{
			Text: l.t(fmt.Sprintf("剩余 %d 天", alert.DaysLeft), fmt.Sprintf("%dd left", alert.DaysLeft)),
			Tone: wire.ToneCaution,
		}
	}
}

// expiryAlertsSection renders a compact, non-sensitive document expiry banner.
// It uses only ExpiryAlert metadata (doc_type, expiry_date, days_left) and never displays doc_number or any L3 value.
func expiryAlertsSection(alerts []vault.ExpiryAlert, l uiLang) wire.Section {
	hasExpired := false
	items := make([]wire.Component, 0, len(alerts))
	for _, a := range alerts {
		badge := expiryAlertBadge(a, l)
		title := strings.TrimSpace(a.DocType)
		if title == "" {
			title = l.t("个人证件", "Personal Document")
		}
		icon := wire.NavIconCalendar
		iconColor := "amber"
		if a.DaysLeft <= 0 {
			hasExpired = true
			icon = wire.NavIconWarning
			iconColor = "red"
		} else if a.DaysLeft <= 30 {
			icon = wire.NavIconWarning
			iconColor = "amber"
		}
		items = append(items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "expiry-alert-" + a.RecordID,
			Icon:      icon,
			IconColor: iconColor,
			Title:     title,
			Subtitle:  l.t("到期日期：", "Expires: ") + a.ExpiryDate,
			Badge:     &badge,
			Action:    &wire.Action{ID: "open_expiry_record:" + a.RecordID},
		})
	}
	secColor := "amber"
	if hasExpired {
		secColor = "red"
	}
	return wire.Section{
		Key:       "home-expiry-alerts",
		Title:     l.t(fmt.Sprintf("证件到期提醒（%d）", len(alerts)), fmt.Sprintf("Document expiry alerts (%d)", len(alerts))),
		Icon:      wire.NavIconWarning,
		IconColor: secColor,
		Footer:    l.t("点击证件进入详情页核对或更新；提醒卡片绝不展示证件号等 L3 敏感信息。", "Tap a document to view or update details; document numbers and L3 fields are never displayed here."),
		Items:     items,
	}
}

func (app *vaultApp) renderSecurityView(open openResult, owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	passphraseMode := open.store != nil && open.store.KeyMode() == store.KeyModePassphrase
	keySt := app.configuredKeyStatus()

	view := &wire.View{Title: l.t("安全与密钥设置", "Security & key settings")}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	// Section 1: Current protection status + immediate lock when in passphrase mode.
	var statusItems []wire.Component
	var statusFooter string
	if passphraseMode {
		statusItems = append(statusItems,
			wire.Component{
				Type:     wire.ComponentHeader,
				Key:      "sec-header",
				Title:    l.t("Argon2id 主密码保护已启用", "Argon2id master passphrase enabled"),
				Subtitle: l.t("主密码仅在本机内存派生密钥；每次解锁后 15 分钟无操作将自动重新锁定", "Derived locally in memory via Argon2id; auto-locks after 15 minutes of inactivity"),
				Badges: []wire.Badge{
					{Text: l.t("Argon2id 主密码", "Argon2id Passphrase"), Tone: wire.TonePositive},
					{Text: l.t("15 分钟自动锁定", "15m auto-lock"), Tone: wire.ToneNeutral},
				},
				Facts: []wire.Fact{
					{Label: l.t("当前保护模式", "Protection mode"), Value: l.t("Argon2id 主密码（已解锁）", "Argon2id passphrase (unlocked)")},
					{Label: l.t("空闲自动锁定", "Idle auto-lock"), Value: l.t("15 分钟无操作自动锁定", "15 minutes idle")},
					{Label: l.t("资料库版本", "Vault version"), Value: strconv.FormatUint(owner.Version, 10)},
				},
			},
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "sec-lock-now",
				Title:  l.t("立即锁定", "Lock now"),
				Action: &wire.Action{ID: "lock_now"},
			},
		)
		statusFooter = l.t(
			"锁定后将立即清除内存密钥，所有页面与助手工具均无法读取资料，直至重新输入主密码。",
			"Locking clears the in-memory derived key immediately; pages and assistant tools cannot read data until unlocked again.",
		)
	} else {
		statusItems = append(statusItems, wire.Component{
			Type:     wire.ComponentHeader,
			Key:      "sec-header",
			Title:    l.t("当前为免密模式（vault_key）", "Key mode active (vault_key)"),
			Subtitle: l.t("由扩展设置中的 32 字节随机密钥解封本地数据密钥（DEK），适合高频日常使用", "Unlocked by the 32-byte random vault_key in extension settings for frictionless daily use"),
			Badges: []wire.Badge{
				{Text: l.t("免密模式", "Vault key"), Tone: wire.ToneNeutral},
				{Text: l.t("可升级主密码", "Passphrase optional"), Tone: wire.ToneCaution},
			},
			Facts: []wire.Fact{
				{Label: l.t("当前保护模式", "Protection mode"), Value: l.t("免密模式（vault_key）", "Key mode (vault_key)")},
				{Label: l.t("自动锁定", "Auto-lock"), Value: l.t("启用主密码后开启（15 分钟）", "Active after enabling passphrase (15m)")},
				{Label: l.t("资料库版本", "Vault version"), Value: strconv.FormatUint(owner.Version, 10)},
			},
		})
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:    "sec-status",
		Link:   &wire.SectionLink{Title: l.t("返回首页", "Back"), Action: wire.Action{ID: "back:home"}},
		Footer: statusFooter,
		Items:  statusItems,
	})

	if !passphraseMode {
		// Enable master passphrase section
		if owner.Version == 0 {
			view.Sections = append(view.Sections, wire.Section{
				Key:   "sec-enable",
				Title: l.t("启用主密码保护", "Enable master passphrase"),
				Icon:  wire.NavIconLock,
				Items: []wire.Component{
					{
						Type:  wire.ComponentText,
						Style: wire.TextStyleBody,
						Key:   "sec-enable-empty",
						Text: l.t(
							"资料库尚未写入加密文件 vault.pv。请先在首页新建第一条记录或主体，再返回此处启用主密码保护。",
							"No encrypted vault.pv file exists yet. Create your first record or subject on the home screen before enabling a master passphrase.",
						),
					},
					{
						Type:   wire.ComponentButton,
						Key:    "sec-create-first",
						Title:  l.t("去新建第一条记录", "Create first record"),
						Action: &wire.Action{ID: "nav:record_new"},
					},
				},
			})
			return view
		}

		warnBadge := wire.Badge{Text: l.t("不可逆警示", "Important"), Tone: wire.ToneDanger}
		view.Sections = append(view.Sections, wire.Section{
			Key:   "sec-enable",
			Title: l.t("启用主密码保护", "Enable master passphrase"),
			Icon:  wire.NavIconLock,
			Footer: l.t(
				"主密码至少 8 位且不会回显、不会上传；启用后每次重启或空闲 15 分钟需重新输入主密码解锁。",
				"Passphrase must be at least 8 characters and is never echoed or uploaded; the vault locks on restart and after 15 minutes idle.",
			),
			Items: []wire.Component{
				{
					Type:      wire.ComponentRow,
					Key:       "sec-enable-warn",
					Icon:      wire.NavIconWarning,
					IconColor: "red",
					Title:     l.t("启用前必读安全警示", "Read carefully before enabling"),
					Subtitle: l.t(
						"启用主密码将轮换全新数据密钥并重新加密全库；历史托管密钥将永久失效；主密码无法找回，请确保已有离线备份。",
						"Enabling a master passphrase rotates a fresh data key (DEK) and re-encrypts the vault; previous vault_key secrets will permanently stop working; a forgotten passphrase cannot be recovered, so keep an offline backup.",
					),
					Badge: &warnBadge,
				},
				{
					Type:        wire.ComponentField,
					Key:         "sec-new-pass",
					Name:        "new_passphrase",
					Label:       l.t("新主密码（至少 8 位）", "New master passphrase (8+ chars)"),
					Kind:        wire.FieldKindSecret,
					Placeholder: l.t("输入至少 8 位主密码", "At least 8 non-blank characters"),
				},
				{
					Type:        wire.ComponentField,
					Key:         "sec-confirm-pass",
					Name:        "confirm_passphrase",
					Label:       l.t("确认新主密码", "Confirm new passphrase"),
					Kind:        wire.FieldKindSecret,
					Placeholder: l.t("再次输入新主密码", "Re-enter new passphrase"),
				},
				{
					Type:  wire.ComponentField,
					Key:   "sec-ack-rotate",
					Name:  "ack_rotate",
					Label: l.t("我已知晓：将轮换数据密钥、历史托管密钥永久失效、主密码无法找回且已做好离线备份", "I understand: DEK will rotate, old vault_key will stop working, passphrase cannot be recovered, and I have an offline backup"),
					Kind:  wire.FieldKindToggle,
					Value: "false",
				},
				{
					Type:  wire.ComponentButton,
					Key:   "sec-enable-btn",
					Title: l.t("启用主密码并轮换密钥", "Enable passphrase & rotate DEK"),
					Action: &wire.Action{
						ID:     "enable_passphrase",
						Submit: true,
						Confirm: l.t(
							"确认启用主密码？系统将生成全新数据密钥并重新加密全库，历史托管密钥将永久失效，且主密码无法找回。",
							"Enable master passphrase now? A fresh DEK will re-encrypt the entire vault, old vault_key secrets will permanently stop working, and forgotten passphrases cannot be recovered.",
						),
					},
				},
			},
		})
		return view
	}

	// Passphrase mode: Section 2 (Change passphrase) + Section 3 (Disable passphrase).
	view.Sections = append(view.Sections, wire.Section{
		Key:   "sec-change",
		Title: l.t("修改主密码", "Change master passphrase"),
		Icon:  wire.NavIconEdit,
		Footer: l.t(
			"修改主密码会同步轮换全新数据密钥并重新加密全库，旧主密码将立即失效。",
			"Changing your passphrase also rotates a brand-new DEK and re-encrypts the vault; your previous passphrase stops working immediately.",
		),
		Items: []wire.Component{
			{
				Type:        wire.ComponentField,
				Key:         "sec-chg-cur",
				Name:        "change_current_passphrase",
				Label:       l.t("当前主密码", "Current master passphrase"),
				Kind:        wire.FieldKindSecret,
				Placeholder: l.t("输入当前主密码", "Enter current passphrase"),
			},
			{
				Type:        wire.ComponentField,
				Key:         "sec-chg-new",
				Name:        "change_new_passphrase",
				Label:       l.t("新主密码（至少 8 位）", "New master passphrase (8+ chars)"),
				Kind:        wire.FieldKindSecret,
				Placeholder: l.t("输入至少 8 位新主密码", "At least 8 non-blank characters"),
			},
			{
				Type:        wire.ComponentField,
				Key:         "sec-chg-confirm",
				Name:        "change_confirm_passphrase",
				Label:       l.t("确认新主密码", "Confirm new passphrase"),
				Kind:        wire.FieldKindSecret,
				Placeholder: l.t("再次输入新主密码", "Re-enter new passphrase"),
			},
			{
				Type:   wire.ComponentButton,
				Key:    "sec-chg-btn",
				Title:  l.t("更新主密码", "Update passphrase"),
				Action: &wire.Action{ID: "change_passphrase", Submit: true},
			},
		},
	})

	if keySt != keyReady {
		noKeyBadge := wire.Badge{Text: l.t("需先配置 vault_key", "vault_key required"), Tone: wire.ToneCaution}
		view.Sections = append(view.Sections, wire.Section{
			Key:   "sec-disable",
			Title: l.t("关闭主密码并切回免密模式", "Disable passphrase (switch to key mode)"),
			Icon:  wire.NavIconUnlock,
			Items: []wire.Component{{
				Type:      wire.ComponentRow,
				Key:       "sec-dis-nokey",
				Icon:      wire.NavIconWarning,
				IconColor: "amber",
				Title:     l.t("尚未配置有效的 vault_key", "Valid vault_key not configured"),
				Subtitle: l.t(
					"切回免密模式需要先在「设置 › 扩展 › 个人档案」中配置有效的 64 位十六进制 vault_key，配置完成后再返回此处关闭主密码。",
					"Configure a valid 64-character hexadecimal vault_key in Settings › Extensions › Personal Profile before disabling the master passphrase.",
				),
				Badge: &noKeyBadge,
			}},
		})
		return view
	}

	disBadge := wire.Badge{Text: l.t("切回免密", "Key mode"), Tone: wire.ToneCaution}
	view.Sections = append(view.Sections, wire.Section{
		Key:   "sec-disable",
		Title: l.t("关闭主密码并切回免密模式", "Disable passphrase (switch to key mode)"),
		Icon:  wire.NavIconUnlock,
		Footer: l.t(
			"切回免密模式将轮换数据密钥并改用扩展设置中的 vault_key 加密；15 分钟自动锁定将停止。",
			"Switching to key mode rotates the DEK and wraps it with your configured vault_key; 15-minute idle auto-lock will stop.",
		),
		Items: []wire.Component{
			{
				Type:      wire.ComponentRow,
				Key:       "sec-dis-warn",
				Icon:      wire.NavIconWarning,
				IconColor: "amber",
				Title:     l.t("将改由扩展设置中的 vault_key 自动解锁", "Will unlock automatically using vault_key"),
				Subtitle: l.t(
					"关闭主密码后，资料库将用全新的数据密钥重加密并由当前 vault_key 托管，不再需要输入主密码。",
					"Disabling the passphrase re-encrypts the vault with a new DEK wrapped by your configured vault_key.",
				),
				Badge: &disBadge,
			},
			{
				Type:        wire.ComponentField,
				Key:         "sec-dis-cur",
				Name:        "disable_current_passphrase",
				Label:       l.t("当前主密码", "Current master passphrase"),
				Kind:        wire.FieldKindSecret,
				Placeholder: l.t("输入当前主密码以确认身份", "Enter current passphrase to verify"),
			},
			{
				Type:  wire.ComponentField,
				Key:   "sec-ack-disable",
				Name:  "ack_disable",
				Label: l.t("确认关闭主密码并切回 vault_key 免密模式", "Confirm disabling passphrase and switching to vault_key mode"),
				Kind:  wire.FieldKindToggle,
				Value: "false",
			},
			{
				Type:  wire.ComponentButton,
				Key:   "sec-dis-btn",
				Title: l.t("关闭主密码并切回免密模式", "Disable passphrase"),
				Role:  wire.ButtonRoleDestructive,
				Action: &wire.Action{
					ID:     "disable_passphrase",
					Submit: true,
					Confirm: l.t(
						"确定关闭主密码并切回免密模式？全库将轮换全新数据密钥并改用当前 vault_key 保护。",
						"Disable master passphrase and switch back to vault_key mode? The vault will re-encrypt with a fresh DEK.",
					),
				},
			},
		},
	})
	return view
}

func validPassphraseInput(pass string) bool {
	return len(pass) <= 1024 && utf8.RuneCountInString(pass) >= 8 && strings.TrimSpace(pass) != ""
}

func (app *vaultApp) handleEnablePassphrase(request *ext.UIRequest, st *pageState, l uiLang) string {
	if request.Values["ack_rotate"] != "true" {
		st.Notice = l.t(
			"请先勾选确认选项，知晓启用主密码将轮换数据密钥、历史托管密钥永久失效且主密码无法找回。",
			"Please check the acknowledgement toggle confirming DEK rotation, invalidation of old vault_key secrets, and that forgotten passphrases cannot be recovered.",
		)
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	newPass := request.Values["new_passphrase"]
	confirmPass := request.Values["confirm_passphrase"]
	if !validPassphraseInput(newPass) {
		st.Notice = l.t(
			"主密码至少需要 8 个非空字符（且不超过 1024 字节），请重新输入。",
			"Master passphrase must be at least 8 non-blank characters (and at most 1024 bytes).",
		)
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if newPass != confirmPass {
		st.Notice = l.t("两次输入的新主密码不一致，请核对后重试。", "New passphrase and confirmation do not match.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if err := app.enablePassphrase(newPass); err != nil {
		switch {
		case errors.Is(err, store.ErrDirSync):
			st.Notice = l.t(
				"主密码已生效，旧 vault_key 已失效。仅目录同步失败，请立即妥善保存主密码并备份资料库。",
				"Your master passphrase is active. The old vault_key no longer works. Only directory sync failed. Save the passphrase securely and back up the vault now.",
			)
			st.NoticeTone = wire.ToneCaution
		case errors.Is(err, os.ErrNotExist):
			st.Notice = l.t("请先创建至少一条记录或主体以初始化 vault.pv，再启用主密码。", "Create at least one record or subject to initialize vault.pv before enabling a passphrase.")
			st.NoticeTone = wire.ToneCaution
		case errors.Is(err, store.ErrInvalidPassphrase):
			st.Notice = l.t("主密码不符合安全要求（至少 8 个非空字符）。", "Passphrase does not meet requirements (at least 8 non-blank characters).")
			st.NoticeTone = wire.ToneCaution
		case errors.Is(err, store.ErrKeyMode):
			st.Notice = l.t("当前已处于主密码模式，无需重复启用。", "Master passphrase mode is already enabled.")
			st.NoticeTone = wire.ToneCaution
		default:
			st.Notice = l.t("启用主密码失败，现有资料库未被覆盖，请稍后重试。", "Could not enable master passphrase. Existing vault was preserved.")
			st.NoticeTone = wire.ToneDanger
		}
		return ""
	}
	st.Notice = l.t(
		"主密码已启用：已生成全新数据密钥并重新加密全库，历史托管密钥已永久失效，15 分钟无操作将自动锁定。",
		"Master passphrase enabled: vault re-encrypted with a fresh DEK, old vault_key secrets invalidated, and 15-minute auto-lock is active.",
	)
	st.NoticeTone = wire.TonePositive
	return l.t("主密码已启用", "Passphrase enabled")
}

func (app *vaultApp) handleChangePassphrase(request *ext.UIRequest, st *pageState, l uiLang) string {
	curPass := request.Values["change_current_passphrase"]
	newPass := request.Values["change_new_passphrase"]
	confirmPass := request.Values["change_confirm_passphrase"]
	if strings.TrimSpace(curPass) == "" {
		st.Notice = l.t("请输入当前主密码。", "Enter your current master passphrase.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if !validPassphraseInput(newPass) {
		st.Notice = l.t(
			"新主密码至少需要 8 个非空字符（且不超过 1024 字节），请重新输入。",
			"New passphrase must be at least 8 non-blank characters (and at most 1024 bytes).",
		)
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if newPass != confirmPass {
		st.Notice = l.t("两次输入的新主密码不一致，请核对后重试。", "New passphrase and confirmation do not match.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if err := app.changePassphrase(curPass, newPass); err != nil {
		switch {
		case errors.Is(err, store.ErrDirSync):
			st.Notice = l.t(
				"新主密码已生效，旧主密码已失效。仅目录同步失败，请立即妥善保存新主密码并备份资料库。",
				"Your new master passphrase is active. The old passphrase no longer works. Only directory sync failed. Save the new passphrase securely and back up the vault now.",
			)
			st.NoticeTone = wire.ToneCaution
		case errors.Is(err, store.ErrInvalidKey):
			st.Notice = l.t("当前主密码不正确，未修改资料库。", "Current passphrase is incorrect. No changes were made.")
			st.NoticeTone = wire.ToneDanger
		case errors.Is(err, store.ErrInvalidPassphrase):
			st.Notice = l.t("新主密码不符合安全要求（至少 8 个非空字符）。", "New passphrase does not meet requirements (at least 8 non-blank characters).")
			st.NoticeTone = wire.ToneCaution
		default:
			st.Notice = l.t("修改主密码失败，原主密码仍有效，请稍后重试。", "Could not change passphrase. Your existing passphrase remains active.")
			st.NoticeTone = wire.ToneDanger
		}
		return ""
	}
	st.Notice = l.t(
		"主密码已更新，全库已使用全新数据密钥（DEK）重新加密。",
		"Master passphrase updated and vault re-encrypted with a fresh DEK.",
	)
	st.NoticeTone = wire.TonePositive
	return l.t("主密码已更新", "Passphrase updated")
}

func (app *vaultApp) handleDisablePassphrase(request *ext.UIRequest, st *pageState, l uiLang) string {
	if app.configuredKeyStatus() != keyReady {
		st.Notice = l.t(
			"未检测到有效的 64 位十六进制 vault_key。请先在「设置 › 扩展 › 个人档案」中配置有效的 vault_key 后再关闭主密码。",
			"No valid 64-character hexadecimal vault_key is configured. Configure vault_key in Settings › Extensions › Personal Profile first.",
		)
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if request.Values["ack_disable"] != "true" {
		st.Notice = l.t(
			"请先勾选确认关闭主密码并切回免密模式。",
			"Please check the confirmation toggle before disabling the master passphrase.",
		)
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	curPass := request.Values["disable_current_passphrase"]
	if strings.TrimSpace(curPass) == "" {
		st.Notice = l.t("请输入当前主密码以确认关闭。", "Enter your current master passphrase to confirm.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	if err := app.disablePassphrase(curPass); err != nil {
		switch {
		case errors.Is(err, store.ErrDirSync):
			st.Notice = l.t(
				"vault_key 免密模式已生效，旧主密码已失效。仅目录同步失败，请立即妥善备份当前 vault_key 和资料库。",
				"Key mode is active. The old master passphrase no longer works. Only directory sync failed. Back up the current vault_key and vault securely now.",
			)
			st.NoticeTone = wire.ToneCaution
		case errors.Is(err, errVaultKeyNotConfigured), errors.Is(err, store.ErrMissingKey):
			st.Notice = l.t(
				"未检测到有效的 64 位十六进制 vault_key，请先在扩展设置中配置。",
				"Configure a valid 64-character hexadecimal vault_key in extension settings first.",
			)
			st.NoticeTone = wire.ToneCaution
		case errors.Is(err, store.ErrInvalidKey):
			st.Notice = l.t("当前主密码不正确，主密码保护仍保持开启。", "Current passphrase is incorrect. Passphrase protection remains enabled.")
			st.NoticeTone = wire.ToneDanger
		default:
			st.Notice = l.t("关闭主密码失败，原加密方式未变更，请稍后重试。", "Could not disable passphrase. Existing protection remains active.")
			st.NoticeTone = wire.ToneDanger
		}
		return ""
	}
	st.Notice = l.t(
		"已关闭主密码并轮换全新数据密钥，资料库已切回 vault_key 免密模式。",
		"Master passphrase disabled and DEK rotated. The vault is back in vault_key mode.",
	)
	st.NoticeTone = wire.TonePositive
	return l.t("已切回免密模式", "Switched to key mode")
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

func homeTabs(owner vault.OwnerState, active string, l uiLang) (*wire.Tabs, bool) {
	counts := map[string]int{}
	for _, r := range owner.Records {
		counts[r.TemplateID]++
	}
	// Tabs allows at most 8 items in wire schema; show high-frequency tabs here and all 10 templates in Filter.
	tabs := []wire.Tab{
		{Value: tabAll, Title: l.t("全部", "All"), Badge: countBadge(len(owner.Profiles) + len(owner.Records))},
		{Value: tabProfiles, Title: l.t("场景", "Profiles"), Badge: countBadge(len(owner.Profiles))},
		{Value: "identity", Title: l.templateShort("identity"), Badge: countBadge(counts["identity"])},
		{Value: "contact", Title: l.templateShort("contact"), Badge: countBadge(counts["contact"])},
		{Value: "address", Title: l.templateShort("address"), Badge: countBadge(counts["address"])},
		{Value: "invoice", Title: l.templateShort("invoice"), Badge: countBadge(counts["invoice"])},
		{Value: "bank_card", Title: l.templateShort("bank_card"), Badge: countBadge(counts["bank_card"])},
		{Value: "document", Title: l.templateShort("document"), Badge: countBadge(counts["document"])},
	}
	extraCategory := !slices.ContainsFunc(tabs, func(tab wire.Tab) bool { return tab.Value == active })
	if extraCategory {
		tabs[len(tabs)-1] = wire.Tab{Value: active, Title: l.templateShort(active), Badge: countBadge(counts[active])}
	}
	return &wire.Tabs{
		Name:   "tab",
		Value:  active,
		Items:  tabs,
		Action: wire.Action{ID: "tab"},
	}, extraCategory
}

func homeFilter(owner vault.OwnerState, active string, l uiLang) *wire.Filter {
	counts := map[string]int{}
	for _, r := range owner.Records {
		counts[r.TemplateID]++
	}
	withCount := func(title string, n int) string {
		if n <= 0 {
			return title
		}
		return fmt.Sprintf("%s (%d)", title, n)
	}
	choices := []wire.Choice{
		{Value: tabAll, Title: withCount(l.t("全部分类", "All categories"), len(owner.Profiles)+len(owner.Records))},
		{Value: tabProfiles, Title: withCount(l.t("使用场景", "Profiles"), len(owner.Profiles))},
	}
	for _, tmpl := range vault.Templates() {
		choices = append(choices, wire.Choice{
			Value: tmpl.ID,
			Title: withCount(l.templateName(tmpl.ID), counts[tmpl.ID]),
		})
	}
	valid := false
	for _, ch := range choices {
		if ch.Value == active {
			valid = true
			break
		}
	}
	if !valid {
		active = tabAll
	}
	return &wire.Filter{
		Name:    "category",
		Title:   l.t("分类", "Category"),
		Value:   active,
		Choices: choices,
		Action:  wire.Action{ID: "filter"},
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
	if r.TemplateID == "document" {
		if alerts, err := svc.ExpiryAlerts(app.currentTime(), expiryAlertWindowDays); err == nil {
			for _, a := range alerts {
				if a.RecordID == r.ID {
					badges = append(badges, expiryAlertBadge(a, l))
					break
				}
			}
		}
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
