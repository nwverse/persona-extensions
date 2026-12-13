package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/vault"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func isDateField(key string) bool {
	return key == "issue_date" || key == "expiry_date" || key == "birthday"
}

const (
	autoSelfSubjectID = "__auto_self__"
	unsetChoice       = "__unset__"
)

func newID(prefix string) string {
	var buf [6]byte
	_, _ = rand.Read(buf[:])
	return prefix + "_" + hex.EncodeToString(buf[:])
}

func parseTags(raw string) []string {
	raw = strings.NewReplacer("，", ",", "、", ",", ";", ",", "；", ",").Replace(raw)
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func renderSubjectsView(owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	view := &wire.View{Title: l.t("主体管理", "Subjects")}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	recCounts := map[string]int{}
	for _, r := range owner.Records {
		recCounts[r.SubjectID]++
	}

	var items []wire.Component
	for _, s := range owner.Subjects {
		icon := wire.NavIconPerson
		if s.Kind == vault.Organization {
			icon = wire.NavIconHome
		}
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "subj-" + s.ID,
			Icon:     icon,
			Title:    s.Title,
			Subtitle: l.subjectKindLabel(s.Kind),
			Value:    l.t(fmt.Sprintf("%d 条记录", recCounts[s.ID]), fmt.Sprintf("%d records", recCounts[s.ID])),
			Action:   &wire.Action{ID: "nav:subject_edit:" + s.ID},
			Actions: []wire.RowAction{{
				Title: l.t("删除", "Delete"),
				Icon:  wire.NavIconTrash,
				Role:  wire.ButtonRoleDestructive,
				Swipe: true,
				Action: wire.Action{
					ID: "delete_subject:" + s.ID,
					Confirm: l.t(
						fmt.Sprintf("确定删除主体「%s」？若仍有记录归属于它，需先移除相关记录。", s.Title),
						fmt.Sprintf("Delete subject %q? Records referencing it must be removed first.", s.Title),
					),
				},
			}},
		})
	}
	if len(items) == 0 {
		items = []wire.Component{{
			Type:   wire.ComponentEmpty,
			Key:    "subj-empty",
			Icon:   wire.NavIconPerson,
			Title:  l.t("还没有主体", "No subjects yet"),
			Detail: l.t("主体用于区分资料归属（如本人、家人、所在公司）。", "Subjects group records by person or organization."),
			Button: &wire.EmptyButton{Title: l.t("新建主体", "New subject"), Action: wire.Action{ID: "nav:subject_new"}},
		}}
	} else {
		items = append(items, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "subj-new-btn",
			Title:  l.t("新建主体", "New subject"),
			Action: &wire.Action{ID: "nav:subject_new"},
		})
	}

	view.Sections = append(view.Sections, wire.Section{
		Key:   "subjects-list",
		Title: l.t("人物与组织", "People & Organizations"),
		Icon:  wire.NavIconPerson,
		Link:  &wire.SectionLink{Title: l.t("返回首页", "Back"), Action: wire.Action{ID: "back:home"}},
		Items: items,
	})
	return view
}

func renderSubjectForm(owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	editing := st.ID != ""
	var existing vault.Subject
	if editing {
		var ok bool
		existing, ok = findSubject(owner.Subjects, st.ID)
		if !ok {
			st.ID = ""
			editing = false
		}
	}
	title := l.t("新建主体", "New subject")
	if editing {
		title = l.t("编辑主体", "Edit subject")
	}
	kindVal := string(vault.Person)
	if existing.Kind == vault.Organization {
		kindVal = string(vault.Organization)
	}

	view := &wire.View{Title: title}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	items := []wire.Component{
		{
			Type:        wire.ComponentField,
			Key:         "sf-title",
			Name:        "title",
			Label:       l.t("名称", "Name"),
			Kind:        wire.FieldKindText,
			Value:       existing.Title,
			Placeholder: l.t("例如：本人 / 示例科技", "e.g. Myself / Example Corp"),
		},
		{
			Type:  wire.ComponentField,
			Key:   "sf-kind",
			Name:  "kind",
			Label: l.t("类型", "Kind"),
			Kind:  wire.FieldKindChoice,
			Value: kindVal,
			Choices: []wire.Choice{
				{Value: string(vault.Person), Title: l.subjectKindLabel(vault.Person)},
				{Value: string(vault.Organization), Title: l.subjectKindLabel(vault.Organization)},
			},
		},
		{
			Type:   wire.ComponentButton,
			Key:    "sf-save",
			Title:  l.t("保存主体", "Save subject"),
			Action: &wire.Action{ID: "save_subject", Submit: true},
		},
	}
	if editing {
		items = append(items, wire.Component{
			Type:  wire.ComponentButton,
			Key:   "sf-delete",
			Title: l.t("删除主体", "Delete subject"),
			Role:  wire.ButtonRoleDestructive,
			Action: &wire.Action{
				ID: "delete_subject:" + existing.ID,
				Confirm: l.t(
					fmt.Sprintf("确定删除主体「%s」？若仍有记录归属于它，需先移除相关记录。", existing.Title),
					fmt.Sprintf("Delete subject %q? Remove any records under it first.", existing.Title),
				),
			},
		})
	}
	view.Sections = append(view.Sections, wire.Section{
		Key:   "subject-form-sec",
		Title: title,
		Link:  &wire.SectionLink{Title: l.t("取消", "Cancel"), Action: wire.Action{ID: "back:subjects"}},
		Items: items,
	})
	return view
}

func renderRecordForm(svc *vault.Service, request *ext.UIRequest, owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	editing := st.ID != ""
	var existing vault.RecordInfo
	if editing {
		// Fail-closed: editing an existing record pre-fills plaintext values, which requires a trusted device.
		if !isTrustedDevice(string(request.ViewerDeviceID)) {
			return &wire.View{
				Title: l.t("编辑记录", "Edit record"),
				Sections: []wire.Section{{
					Key:  "edit-blocked",
					Link: &wire.SectionLink{Title: l.t("返回记录", "Back"), Action: wire.Action{ID: "back:record:" + st.ID}},
					Items: []wire.Component{
						{
							Type:     wire.ComponentHeader,
							Key:      "edit-blocked-head",
							Title:    l.t("无法确认当前设备", "Device not verified"),
							Subtitle: l.t("编辑记录需要加载原文，请在已配对的设备上重新打开。", "Editing loads plaintext fields; reopen this page on a paired device."),
							Badges:   []wire.Badge{{Text: l.t("已保护原文", "Protected"), Tone: wire.ToneDanger}},
						},
					},
				}},
			}
		}
		revOwner, err := svc.InspectOwner(vault.ActorOwnerUI, vault.View{
			Channel:        vault.ChannelOwnerUI,
			Reveal:         true,
			ViewerDeviceID: string(request.ViewerDeviceID),
		})
		if err != nil {
			st.ID = ""
			editing = false
		} else if r, ok := findRecord(revOwner.Records, st.ID); ok {
			existing = r
			st.TemplateID = r.TemplateID
		} else {
			st.ID = ""
			editing = false
		}
	}

	// Step 1 on create: pick a template if none chosen yet.
	if !editing && st.TemplateID == "" {
		var rows []wire.Component
		for _, tmpl := range vault.Templates() {
			var labels []string
			for _, f := range tmpl.Fields {
				labels = append(labels, l.fieldLabel(f.Key, f.Label))
			}
			rows = append(rows, wire.Component{
				Type:     wire.ComponentRow,
				Key:      "tmpl-" + tmpl.ID,
				Icon:     l.templateIcon(tmpl.ID),
				Title:    l.templateName(tmpl.ID),
				Subtitle: strings.Join(labels, " · "),
				Action:   &wire.Action{ID: "pick_template:" + tmpl.ID},
			})
		}
		return &wire.View{
			Title: l.t("选择记录类型", "Choose record type"),
			Sections: []wire.Section{{
				Key:   "tmpl-picker",
				Title: l.t("新建哪种资料记录？", "What kind of record?"),
				Link:  &wire.SectionLink{Title: l.t("取消", "Cancel"), Action: wire.Action{ID: "back:home"}},
				Items: rows,
			}},
		}
	}

	tmpl, ok := findTemplate(st.TemplateID)
	if !ok {
		st.TemplateID = ""
		return renderRecordForm(svc, request, owner, st, l)
	}

	title := l.t("新建"+l.templateName(tmpl.ID)+"记录", "New "+l.templateName(tmpl.ID))
	if editing {
		title = l.t("编辑记录", "Edit record") + " · " + existing.Title
	}
	view := &wire.View{Title: title}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	// Subject choices (auto-create default "本人" option when empty so first-time creation is 1 step).
	subjectChoices := make([]wire.Choice, 0, len(owner.Subjects)+1)
	for _, s := range owner.Subjects {
		subjectChoices = append(subjectChoices, wire.Choice{Value: s.ID, Title: s.Title})
	}
	if len(subjectChoices) == 0 {
		subjectChoices = append(subjectChoices, wire.Choice{
			Value: autoSelfSubjectID,
			Title: l.t("本人（自动创建）", "Myself (auto-create)"),
		})
	}
	subjectVal := subjectChoices[0].Value
	if editing && existing.SubjectID != "" {
		subjectVal = existing.SubjectID
	}

	existingFieldValues := make(map[string]string, len(existing.Fields))
	for _, f := range existing.Fields {
		existingFieldValues[f.Key] = f.PlainValue
	}

	items := []wire.Component{
		{
			Type:    wire.ComponentField,
			Key:     "rf-subject",
			Name:    "subject_id",
			Label:   l.t("归属主体", "Subject"),
			Kind:    wire.FieldKindChoice,
			Value:   subjectVal,
			Choices: subjectChoices,
		},
		{
			Type:        wire.ComponentField,
			Key:         "rf-title",
			Name:        "title",
			Label:       l.t("记录名称", "Record title"),
			Kind:        wire.FieldKindText,
			Value:       existing.Title,
			Placeholder: l.templateTitlePlaceholder(tmpl.ID),
		},
		{
			Type:        wire.ComponentField,
			Key:         "rf-alias",
			Name:        "alias",
			Label:       l.t("搜索别名（选填）", "Alias (optional)"),
			Kind:        wire.FieldKindText,
			Value:       existing.Alias,
			Placeholder: l.t("例如：公司 / 家里 / 美团", "e.g. office / home"),
		},
		{
			Type:        wire.ComponentField,
			Key:         "rf-tags",
			Name:        "tags",
			Label:       l.t("标签（逗号分隔，选填）", "Tags (comma-separated, optional)"),
			Kind:        wire.FieldKindText,
			Value:       strings.Join(existing.Tags, ", "),
			Placeholder: l.t("例如：收件, 常用", "e.g. shipping, work"),
		},
		{
			Type:  wire.ComponentField,
			Key:   "rf-pinned",
			Name:  "pinned",
			Label: l.t("置顶到首页", "Pin to top"),
			Kind:  wire.FieldKindToggle,
			Value: strconv.FormatBool(existing.Pinned),
		},
	}

	for _, spec := range tmpl.Fields {
		kind := wire.FieldKindText
		if isDateField(spec.Key) {
			kind = wire.FieldKindDate
		} else if spec.Type == vault.Number {
			kind = wire.FieldKindText // keep leading zeros (e.g. postal_code, bank_account, card_number) intact
		}
		items = append(items, wire.Component{
			Type:        wire.ComponentField,
			Key:         "rf-f-" + spec.Key,
			Name:        "f_" + spec.Key,
			Label:       l.fieldLabel(spec.Key, spec.Label) + " (" + l.sensitivityCode(spec.DefaultSensitivity) + ")",
			Kind:        kind,
			Value:       existingFieldValues[spec.Key],
			Placeholder: l.fieldPlaceholder(spec.Key),
			Detail:      l.fieldDetail(spec),
		})
	}

	items = append(items, wire.Component{
		Type:   wire.ComponentButton,
		Key:    "rf-save",
		Title:  l.t("保存记录", "Save record"),
		Action: &wire.Action{ID: "save_record", Submit: true},
	})

	footer := l.t("至少填写一个字段；保存后可在详情页按条目或字段独立调整 L1/L2/L3 密级。", "Fill at least one field; you can fine-tune L1/L2/L3 sensitivity per record or field after saving.")
	switch tmpl.ID {
	case "document":
		footer = l.t("日期请按 YYYY-MM-DD 格式填写；填写到期日期后，首页将在到期前 90 天自动提醒（不展示证件号）。", "Use YYYY-MM-DD for dates; setting Expiry Date enables automatic non-sensitive 90-day home reminders.")
	case "custom":
		footer = l.t("自定义模板禁止存放密码、验证码、PIN、CVV 或门禁口令等凭据；保存后可按字段调整 L1/L2/L3 密级。", "Custom records reject passwords, OTP, PIN, CVV, and door codes; adjust L1/L2/L3 sensitivity per field after saving.")
	}

	view.Sections = append(view.Sections, wire.Section{
		Key:    "record-form-sec",
		Title:  l.templateName(tmpl.ID),
		Icon:   l.templateIcon(tmpl.ID),
		Link:   &wire.SectionLink{Title: l.t("取消", "Cancel"), Action: wire.Action{ID: "back:record_cancel"}},
		Footer: footer,
		Items:  items,
	})
	return view
}

func renderProfileForm(owner vault.OwnerState, st *pageState, l uiLang) *wire.View {
	editing := st.ID != ""
	var existing vault.ProfileInfo
	if editing {
		var ok bool
		existing, ok = findProfile(owner.Profiles, st.ID)
		if !ok {
			st.ID = ""
			editing = false
		}
	}
	title := l.t("新建使用场景", "New profile")
	if editing {
		title = l.t("编辑使用场景", "Edit profile") + " · " + existing.Title
	}
	view := &wire.View{Title: title}
	if st.Notice != "" {
		view.Sections = append(view.Sections, noticeSection(st.Notice, st.NoticeTone, l))
	}

	if len(owner.Records) == 0 {
		view.Sections = append(view.Sections, wire.Section{
			Key:  "pf-no-records",
			Link: &wire.SectionLink{Title: l.t("返回首页", "Back"), Action: wire.Action{ID: "back:home"}},
			Items: []wire.Component{{
				Type:   wire.ComponentEmpty,
				Key:    "pf-empty",
				Icon:   wire.NavIconFolder,
				Title:  l.t("请先添加资料记录", "Add records first"),
				Detail: l.t("使用场景通过引用已有记录来组合字段，请先至少创建一条记录。", "Profiles bind fields from existing records. Create at least one record first."),
				Button: &wire.EmptyButton{Title: l.t("新建资料记录", "New record"), Action: wire.Action{ID: "nav:record_new"}},
			}},
		})
		return view
	}

	// Collect candidate record fields grouped by semantic slot (using masked values only!).
	slotCandidates := map[string][]wire.Choice{}
	for _, r := range owner.Records {
		for _, f := range r.Fields {
			val := r.ID + "|" + f.Key
			label := fmt.Sprintf("%s · %s (%s)", r.Title, l.fieldLabel(f.Key, f.Label), f.MaskedValue)
			slotCandidates[f.Semantic] = append(slotCandidates[f.Semantic], wire.Choice{Value: val, Title: label})
		}
	}

	items := []wire.Component{
		{
			Type:        wire.ComponentField,
			Key:         "pf-title",
			Name:        "title",
			Label:       l.t("场景名称", "Profile title"),
			Kind:        wire.FieldKindText,
			Value:       existing.Title,
			Placeholder: l.t("例如：公司收件 / 家里美团收货 / 公司开票", "e.g. Work Delivery / Home Takeout / Billing"),
		},
		{
			Type:        wire.ComponentField,
			Key:         "pf-alias",
			Name:        "alias",
			Label:       l.t("搜索别名（选填）", "Alias (optional)"),
			Kind:        wire.FieldKindText,
			Value:       existing.Alias,
			Placeholder: l.t("例如：收件 / 开票", "e.g. shipping / billing"),
		},
		{
			Type:        wire.ComponentField,
			Key:         "pf-tags",
			Name:        "tags",
			Label:       l.t("标签（逗号分隔，选填）", "Tags (comma-separated, optional)"),
			Kind:        wire.FieldKindText,
			Value:       strings.Join(existing.Tags, ", "),
			Placeholder: l.t("例如：高频, 快递", "e.g. frequent, courier"),
		},
		{
			Type:  wire.ComponentField,
			Key:   "pf-pinned",
			Name:  "pinned",
			Label: l.t("置顶到首页常用区", "Pin to home screen"),
			Kind:  wire.FieldKindToggle,
			Value: strconv.FormatBool(existing.Pinned),
		},
	}

	// Render slot selectors in canonical template semantic order.
	seenSemantic := map[string]bool{}
	for _, tmpl := range vault.Templates() {
		for _, spec := range tmpl.Fields {
			sem := spec.Semantic
			if seenSemantic[sem] {
				continue
			}
			seenSemantic[sem] = true
			cands := slotCandidates[sem]
			if len(cands) == 0 {
				continue
			}
			choices := make([]wire.Choice, 0, len(cands)+1)
			choices = append(choices, wire.Choice{Value: unsetChoice, Title: l.t("不绑定", "Not bound")})
			choices = append(choices, cands...)
			curVal := unsetChoice
			if b, ok := existing.Slots[sem]; ok {
				cand := b.RecordID + "|" + b.FieldKey
				for _, ch := range choices {
					if ch.Value == cand {
						curVal = cand
						break
					}
				}
			}
			items = append(items, wire.Component{
				Type:    wire.ComponentField,
				Key:     "pf-slot-" + sem,
				Name:    "slot_" + sem,
				Label:   l.fieldLabel(sem, spec.Label),
				Kind:    wire.FieldKindChoice,
				Value:   curVal,
				Choices: choices,
			})
		}
	}

	items = append(items, wire.Component{
		Type:   wire.ComponentButton,
		Key:    "pf-save",
		Title:  l.t("保存场景", "Save profile"),
		Action: &wire.Action{ID: "save_profile", Submit: true},
	})

	view.Sections = append(view.Sections, wire.Section{
		Key:    "profile-form-sec",
		Title:  title,
		Icon:   wire.NavIconStar,
		Link:   &wire.SectionLink{Title: l.t("取消", "Cancel"), Action: wire.Action{ID: "back:profile_cancel"}},
		Footer: l.t("请至少绑定一个字段。下拉选项仅展示掩码摘要，修改原记录后场景会自动同步。", "Bind at least one field. Dropdowns show masked previews only; edits to source records propagate automatically."),
		Items:  items,
	})
	return view
}

func (app *vaultApp) handleSaveSubject(svc *vault.Service, request *ext.UIRequest, st *pageState, l uiLang) string {
	title := strings.TrimSpace(request.Values["title"])
	if title == "" {
		st.Notice = l.t("请填写主体名称。", "Please enter a subject name.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	kind := vault.SubjectKind(strings.TrimSpace(request.Values["kind"]))
	if kind != vault.Person && kind != vault.Organization {
		kind = vault.Person
	}
	id := st.ID
	if id == "" {
		id = newID("subj")
	}
	newVer, err := svc.Save(vault.ActorOwnerUI, st.Version, vault.Change{
		Subject: &vault.Subject{ID: id, Kind: kind, Title: title},
	})
	if err != nil {
		applyWriteError(err, st, l)
		return ""
	}
	st.Screen = screenSubjects
	st.ID = ""
	st.Version = newVer
	return l.t("主体已保存", "Subject saved")
}

func (app *vaultApp) handleDeleteSubject(svc *vault.Service, st *pageState, id string, l uiLang) string {
	newVer, err := svc.Delete(vault.ActorOwnerUI, st.Version, vault.DeleteTarget{SubjectID: id})
	if err != nil {
		if errors.Is(err, vault.ErrInUse) {
			st.Notice = l.t("该主体下仍有资料记录，请先删除或改绑相关记录后再删除主体。", "This subject still owns records. Remove or reassign them before deleting.")
			st.NoticeTone = wire.ToneCaution
		} else {
			applyWriteError(err, st, l)
		}
		return ""
	}
	st.Screen = screenSubjects
	st.ID = ""
	st.Version = newVer
	return l.t("主体已删除", "Subject deleted")
}

func (app *vaultApp) handleSaveRecord(svc *vault.Service, request *ext.UIRequest, st *pageState, l uiLang) string {
	tmpl, ok := findTemplate(st.TemplateID)
	if !ok {
		st.Notice = l.t("记录模板无效，请重新选择。", "Invalid record template.")
		st.NoticeTone = wire.ToneDanger
		return ""
	}
	title := strings.TrimSpace(request.Values["title"])
	if title == "" {
		st.Notice = l.t("请填写记录名称。", "Please enter a record title.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	fields := make(map[string]string)
	for _, spec := range tmpl.Fields {
		val := strings.TrimSpace(request.Values["f_"+spec.Key])
		if val == "" {
			continue
		}
		if isDateField(spec.Key) {
			if parsed, err := time.Parse(time.DateOnly, val); err != nil || parsed.Format(time.DateOnly) != val {
				st.Notice = l.t(
					fmt.Sprintf("「%s」日期格式无效，请使用 YYYY-MM-DD（例如 2030-05-01）。", l.fieldLabel(spec.Key, spec.Label)),
					fmt.Sprintf("%s must use YYYY-MM-DD format (e.g. 2030-05-01).", l.fieldLabel(spec.Key, spec.Label)),
				)
				st.NoticeTone = wire.ToneCaution
				return ""
			}
		}
		fields[spec.Key] = val
	}
	if len(fields) == 0 {
		st.Notice = l.t("请至少填写一个有效字段。", "Please fill in at least one field.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}

	version := st.Version
	subjectID := strings.TrimSpace(request.Values["subject_id"])
	if subjectID == "" || subjectID == autoSelfSubjectID {
		// Create default "本人" subject first at the expected version.
		subjectID = "subj_self"
		var err error
		version, err = svc.Save(vault.ActorOwnerUI, version, vault.Change{
			Subject: &vault.Subject{
				ID:    subjectID,
				Kind:  vault.Person,
				Title: l.t("本人", "Myself"),
			},
		})
		if err != nil {
			applyWriteError(err, st, l)
			return ""
		}
	}

	id := st.ID
	if id == "" {
		id = newID("rec")
	}
	rec := vault.Record{
		ID:         id,
		TemplateID: tmpl.ID,
		SubjectID:  subjectID,
		Title:      title,
		Alias:      strings.TrimSpace(request.Values["alias"]),
		Tags:       parseTags(request.Values["tags"]),
		Pinned:     request.Values["pinned"] == "true",
		Fields:     fields,
	}
	newVer, err := svc.Save(vault.ActorOwnerUI, version, vault.Change{Record: &rec})
	if err != nil {
		applyWriteError(err, st, l)
		return ""
	}
	st.Screen = screenRecord
	st.ID = id
	st.TemplateID = ""
	st.Reveal = false
	st.Version = newVer
	return l.t("记录已保存", "Record saved")
}

func (app *vaultApp) handleDeleteRecord(svc *vault.Service, st *pageState, id string, l uiLang) string {
	newVer, err := svc.Delete(vault.ActorOwnerUI, st.Version, vault.DeleteTarget{RecordID: id})
	if err != nil {
		if errors.Is(err, vault.ErrInUse) {
			st.Notice = l.t("仍有使用场景引用此记录，请先在对应场景中解除绑定后再删除。", "This record is still bound by a profile. Unbind it from those profiles before deleting.")
			st.NoticeTone = wire.ToneCaution
		} else {
			applyWriteError(err, st, l)
		}
		return ""
	}
	st.Screen = screenHome
	st.ID = ""
	st.Reveal = false
	st.Version = newVer
	return l.t("记录已删除", "Record deleted")
}

func (app *vaultApp) handleSaveProfile(svc *vault.Service, request *ext.UIRequest, st *pageState, l uiLang) string {
	title := strings.TrimSpace(request.Values["title"])
	if title == "" {
		st.Notice = l.t("请填写场景名称。", "Please enter a profile title.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	slots := make(map[string]vault.Binding)
	for key, val := range request.Values {
		if !strings.HasPrefix(key, "slot_") {
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" || val == unsetChoice {
			continue
		}
		recID, fieldKey, ok := strings.Cut(val, "|")
		if !ok || recID == "" || fieldKey == "" {
			continue
		}
		slots[strings.TrimPrefix(key, "slot_")] = vault.Binding{
			RecordID: recID,
			FieldKey: fieldKey,
		}
	}
	if len(slots) == 0 {
		st.Notice = l.t("请至少绑定一个字段。", "Bind at least one field.")
		st.NoticeTone = wire.ToneCaution
		return ""
	}
	id := st.ID
	if id == "" {
		id = newID("prof")
	}
	prof := vault.Profile{
		ID:     id,
		Title:  title,
		Alias:  strings.TrimSpace(request.Values["alias"]),
		Tags:   parseTags(request.Values["tags"]),
		Pinned: request.Values["pinned"] == "true",
		Slots:  slots,
	}
	newVer, err := svc.Save(vault.ActorOwnerUI, st.Version, vault.Change{Profile: &prof})
	if err != nil {
		applyWriteError(err, st, l)
		return ""
	}
	st.Screen = screenProfile
	st.ID = id
	st.Reveal = false
	st.Recipe = ""
	st.SelectedFields = nil
	st.Version = newVer
	return l.t("使用场景已保存", "Profile saved")
}

func (app *vaultApp) handleDeleteProfile(svc *vault.Service, st *pageState, id string, l uiLang) string {
	newVer, err := svc.Delete(vault.ActorOwnerUI, st.Version, vault.DeleteTarget{ProfileID: id})
	if err != nil {
		applyWriteError(err, st, l)
		return ""
	}
	st.Screen = screenHome
	st.ID = ""
	st.Reveal = false
	st.Version = newVer
	return l.t("使用场景已删除", "Profile deleted")
}

func applyWriteError(err error, st *pageState, l uiLang) {
	switch {
	case isConflictError(err):
		st.Notice = l.t(
			"资料库已被其他操作更新，为防止覆盖已拒绝本次保存。请刷新查看最新内容后再提交。",
			"The vault changed in another request. Save was rejected to prevent overwriting; review the latest data and retry.",
		)
		st.NoticeTone = wire.ToneCaution
	case errors.Is(err, vault.ErrForbidden):
		st.Notice = l.t(
			"该模板不允许保存密码、验证码、PIN、CVV 或门禁口令等凭据，请交由专业密码管理器保存。",
			"Passwords, OTP, PIN, CVV, and door codes are not allowed here; use a dedicated password manager.",
		)
		st.NoticeTone = wire.ToneDanger
	case errors.Is(err, vault.ErrInvalid):
		st.Notice = l.t("提交内容不完整或引用无效，请检查后重试。", "Invalid or incomplete input. Check the fields and try again.")
		st.NoticeTone = wire.ToneCaution
	default:
		st.Notice = l.t("保存失败，请稍后重试。", "Save failed. Please try again.")
		st.NoticeTone = wire.ToneDanger
	}
}

func findTemplate(id string) (vault.Template, bool) {
	for _, t := range vault.Templates() {
		if t.ID == id {
			return t, true
		}
	}
	return vault.Template{}, false
}
