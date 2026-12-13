package main

import (
	"fmt"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/personal-profile/internal/vault"
	"github.com/nwverse/persona/sdk/go/wire"
)

type uiLang struct {
	zh bool
}

func langFor(locale string) uiLang {
	return uiLang{zh: strings.HasPrefix(strings.ToLower(locale), "zh")}
}

func (l uiLang) t(zh, en string) string {
	if l.zh {
		return zh
	}
	return en
}

func (l uiLang) appTitle() string {
	return l.t("个人档案", "Personal Profile")
}

func (l uiLang) templateName(id string) string {
	switch id {
	case "identity":
		return l.t("身份", "Identity")
	case "contact":
		return l.t("联系方式", "Contact")
	case "address":
		return l.t("地址", "Address")
	case "invoice":
		return l.t("开票", "Invoice")
	case "bank_card":
		return l.t("银行卡", "Bank Card")
	case "document":
		return l.t("个人证件", "Document")
	case "utility_account":
		return l.t("社保与户号", "Utility & IDs")
	case "emergency_health":
		return l.t("健康与紧急", "Health & SOS")
	case "key_contact":
		return l.t("重要联系人", "Key Contact")
	case "custom":
		return l.t("自定义资料", "Custom")
	default:
		return id
	}
}

func (l uiLang) templateShort(id string) string {
	switch id {
	case "identity":
		return l.t("身份", "Identity")
	case "contact":
		return l.t("联系", "Contact")
	case "address":
		return l.t("地址", "Address")
	case "invoice":
		return l.t("开票", "Invoice")
	case "bank_card":
		return l.t("银行卡", "Bank")
	case "document":
		return l.t("证件", "Docs")
	case "utility_account":
		return l.t("户号", "Utility")
	case "emergency_health":
		return l.t("健康", "Health")
	case "key_contact":
		return l.t("联系人", "People")
	case "custom":
		return l.t("自定义", "Custom")
	default:
		return id
	}
}

func (l uiLang) templateIcon(id string) string {
	switch id {
	case "identity":
		return wire.NavIconPerson
	case "contact":
		return wire.NavIconMail
	case "address":
		return wire.NavIconLocation
	case "invoice":
		return wire.NavIconDoc
	case "bank_card":
		return wire.NavIconBank
	case "document":
		return wire.NavIconFile
	case "utility_account":
		return wire.NavIconHome
	case "emergency_health":
		return wire.NavIconHeart
	case "key_contact":
		return wire.NavIconChat
	case "custom":
		return wire.NavIconTag
	default:
		return wire.NavIconLock
	}
}

func (l uiLang) templateTitlePlaceholder(id string) string {
	switch id {
	case "bank_card":
		return l.t("例如：工资卡 / 招行储蓄卡", "e.g. Salary Card / Savings")
	case "document":
		return l.t("例如：本人护照 / 身份证 / 驾照", "e.g. Passport / Driver License")
	case "utility_account":
		return l.t("例如：医保卡 / 家里电费户号 / 公积金", "e.g. Social Security / Power Meter")
	case "emergency_health":
		return l.t("例如：本人健康与紧急联络卡", "e.g. Personal Health & SOS")
	case "key_contact":
		return l.t("例如：家人 / 紧急联系人 / 房东", "e.g. Family / Landlord / Doctor")
	case "custom":
		return l.t("例如：车牌与保险 / 航空常旅客", "e.g. Vehicle Info / Frequent Flyer")
	default:
		return l.t("例如：公司地址 / 常用手机号 / 公司开票", "e.g. Work Address / Mobile / Billing")
	}
}

func (l uiLang) fieldLabel(key, zhFallback string) string {
	if l.zh {
		if zhFallback != "" {
			return zhFallback
		}
	}
	switch key {
	case "name":
		return l.t("姓名", "Name")
	case "alias":
		return l.t("别名", "Alias")
	case "phone":
		return l.t("手机号", "Phone")
	case "purpose":
		return l.t("用途", "Purpose")
	case "email":
		return l.t("邮箱", "Email")
	case "recipient":
		return l.t("收件人", "Recipient")
	case "province":
		return l.t("省", "Province")
	case "city":
		return l.t("市", "City")
	case "district":
		return l.t("区", "District")
	case "detail":
		return l.t("详细地址", "Street & Unit")
	case "postal_code":
		return l.t("邮编", "Postal Code")
	case "address_type":
		return l.t("地址类型", "Address Type")
	case "title":
		return l.t("抬头", "Invoice Title")
	case "tax_id":
		return l.t("税号", "Tax ID")
	case "company_address":
		return l.t("单位地址", "Company Address")
	case "company_phone":
		return l.t("单位电话", "Company Phone")
	case "bank":
		return l.t("开户行", "Bank")
	case "bank_account":
		return l.t("银行账号", "Bank Account")
	case "account_alias":
		return l.t("账户别名/用途", "Account Alias / Use")
	case "branch":
		return l.t("开户支行", "Branch")
	case "card_type":
		return l.t("卡种", "Card Type")
	case "holder_name":
		return l.t("持卡人/持证人", "Holder Name")
	case "card_number":
		return l.t("卡号", "Card Number")
	case "doc_type":
		return l.t("证件类型", "Document Type")
	case "doc_number":
		return l.t("证件号", "Document Number")
	case "issuing_authority":
		return l.t("签发机关/国家", "Issuing Authority")
	case "issue_date":
		return l.t("签发日期", "Issue Date (YYYY-MM-DD)")
	case "expiry_date":
		return l.t("到期日期", "Expiry Date (YYYY-MM-DD)")
	case "service_type":
		return l.t("项目类型", "Service Type")
	case "provider":
		return l.t("机构/地区", "Provider / Region")
	case "account_number":
		return l.t("账号/户号", "Account / Meter ID")
	case "note":
		return l.t("备注", "Notes")
	case "blood_type":
		return l.t("血型", "Blood Type")
	case "allergies":
		return l.t("过敏史", "Allergies")
	case "medical_notes":
		return l.t("病史/常备药", "Medical Notes")
	case "emergency_contact_name":
		return l.t("紧急联系人", "Emergency Contact")
	case "emergency_contact_phone":
		return l.t("紧急联系电话", "Emergency Phone")
	case "emergency_relation":
		return l.t("关系", "Relationship")
	case "relation":
		return l.t("关系", "Relationship")
	case "alt_phone":
		return l.t("备用电话", "Alternate Phone")
	case "address":
		return l.t("常用地址", "Address")
	case "birthday":
		return l.t("生日", "Birthday (YYYY-MM-DD)")
	case "category":
		return l.t("分类", "Category")
	case "label_1":
		return l.t("字段名 1", "Field Label 1")
	case "value_1":
		return l.t("字段值 1", "Field Value 1")
	case "label_2":
		return l.t("字段名 2", "Field Label 2")
	case "value_2":
		return l.t("字段值 2", "Field Value 2")
	case "label_3":
		return l.t("字段名 3", "Field Label 3")
	case "value_3":
		return l.t("字段值 3", "Field Value 3")
	default:
		return key
	}
}

func (l uiLang) fieldPlaceholder(key string) string {
	switch key {
	case "issue_date", "expiry_date", "birthday":
		return "YYYY-MM-DD"
	case "doc_type":
		return l.t("例如：护照 / 身份证 / 驾照", "e.g. Passport / ID Card / Driver License")
	case "card_type":
		return l.t("例如：借记卡 / 信用卡", "e.g. Debit / Credit")
	case "account_alias":
		return l.t("例如：工资卡 / 报销卡", "e.g. Payroll / Reimbursement")
	case "service_type":
		return l.t("例如：社保 / 公积金 / 电费 / 燃气", "e.g. Social Security / Electricity / Gas")
	case "blood_type":
		return l.t("例如：O 型 Rh+", "e.g. O+")
	case "allergies":
		return l.t("例如：青霉素过敏 / 无", "e.g. Penicillin / None")
	case "relation", "emergency_relation":
		return l.t("例如：配偶 / 父母 / 同事", "e.g. Spouse / Parent / Colleague")
	case "category":
		return l.t("例如：车辆 / 保险 / 会员", "e.g. Vehicle / Insurance / Membership")
	case "label_1":
		return l.t("例如：车牌号", "e.g. License Plate")
	case "value_1":
		return l.t("例如：粤B·12345", "e.g. ABC-1234")
	default:
		return ""
	}
}

func (l uiLang) fieldDetail(spec vault.FieldSpec) string {
	switch spec.Key {
	case "expiry_date":
		return l.t("格式 YYYY-MM-DD（如 2030-05-01）；填写后首页将在到期前 90 天自动提醒。", "Format YYYY-MM-DD (e.g. 2030-05-01); triggers a non-sensitive 90-day reminder on home.")
	case "issue_date", "birthday":
		return l.t("格式 YYYY-MM-DD（如 2024-06-15）。", "Format YYYY-MM-DD (e.g. 2024-06-15).")
	}
	if spec.DefaultSensitivity == vault.L3 {
		return l.t("默认 L3 严格机密：默认严密遮罩且绝不进入助手对话，仅本人可信设备点击查看。", "L3 strict secret by default: masked at rest, never enters chat, owner reveal on trusted device only.")
	}
	return ""
}

func (l uiLang) subjectKindLabel(kind vault.SubjectKind) string {
	switch kind {
	case vault.Organization:
		return l.t("组织 / 公司", "Organization")
	default:
		return l.t("个人", "Person")
	}
}

// recipeLabel returns a compact label (always <= 12 runes so it fits wire.ComponentSegmented).
func (l uiLang) recipeLabel(id string) string {
	switch id {
	case "delivery_full":
		return l.t("三合一收件", "Delivery")
	case "address_full":
		return l.t("省市区+门牌", "Full addr")
	case "address_detail":
		return l.t("仅详细地址", "Street only")
	case "phone_only":
		return l.t("仅手机号", "Phone only")
	case "invoice_full":
		return l.t("全套开票", "Full invoice")
	case "invoice_tax_id":
		return l.t("仅税号", "Tax ID")
	case "bank_xfer", "bank_transfer":
		return l.t("银行转账", "Bank xfer")
	case "emerg_card", "emergency_card":
		return l.t("紧急联络", "Emergency")
	case "contact_card":
		return l.t("联系人名片", "Contact card")
	case recipeAll:
		return l.t("全部字段", "All fields")
	case recipeCustom:
		return l.t("自选字段", "Custom")
	default:
		return id
	}
}

func (l uiLang) sensitivityCode(level vault.Sensitivity) string {
	switch level {
	case vault.L1:
		return "L1"
	case vault.L2:
		return "L2"
	case vault.L3:
		return "L3"
	default:
		return l.t("默认", "Default")
	}
}

func (l uiLang) sensitivityTone(level vault.Sensitivity) string {
	switch level {
	case vault.L1:
		return wire.TonePositive
	case vault.L3:
		return wire.ToneDanger
	default:
		return wire.ToneCaution
	}
}

func (l uiLang) sensitivityShortDesc(level vault.Sensitivity) string {
	switch level {
	case vault.L1:
		return l.t("L1 可对话直出", "L1 Chat plaintext")
	case vault.L2:
		return l.t("L2 默认仅摘要", "L2 Masked in chat")
	case vault.L3:
		return l.t("L3 绝不进对话", "L3 Local only")
	default:
		return l.t("跟随默认", "Default")
	}
}

func (l uiLang) sensitivityBadge(level vault.Sensitivity, overridden bool) wire.Badge {
	src := l.t("默认", "Default")
	if overridden {
		src = l.t("手动", "Custom")
	}
	return wire.Badge{
		Text: l.sensitivityCode(level) + " · " + src,
		Tone: l.sensitivityTone(level),
	}
}

func (l uiLang) maxSensitivityBadge(level vault.Sensitivity) wire.Badge {
	return wire.Badge{
		Text: l.sensitivityShortDesc(level),
		Tone: l.sensitivityTone(level),
	}
}

func (l uiLang) confirmChatDisclosure(targetName string) string {
	return l.t(
		fmt.Sprintf("设为 L1 后助手可在对话中直接读取并展示原文，原文将进入模型上下文与聊天历史。确认将「%s」调整为 L1 吗？", targetName),
		fmt.Sprintf("Setting to L1 lets the assistant read and display plaintext in chat, entering model context and chat history. Confirm lowering %q to L1?", targetName),
	)
}
