package main

import (
	"fmt"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/personal-vault/internal/vault"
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
	return l.t("个人资料库", "Personal Vault")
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
	default:
		return wire.NavIconLock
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
	default:
		return key
	}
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
