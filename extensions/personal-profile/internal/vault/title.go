package vault

import (
	"cmp"
	"strings"
)

func (record Record) ownerTitle(reveal bool) string {
	if record.AutoTitle && !reveal {
		return record.derivedTitle(true)
	}
	return record.Title
}

func (record Record) derivedTitle(masked bool) string {
	values := record.Fields
	if masked {
		values = make(map[string]string)
		template, _ := lookupTemplate(record.TemplateID)
		for _, spec := range template.Fields {
			if record.effective(spec) == L1 || spec.Mask != Hidden {
				values[spec.Key] = record.Fields[spec.Key]
			}
		}
	}
	switch record.TemplateID {
	case "identity":
		return cmp.Or(values["name"], values["display_name"], values["alias"], "身份信息")
	case "contact":
		return cmp.Or(values["purpose"], maskedNumber(values["phone"], PhoneMask), "联系方式")
	case "address":
		street := []rune(values["district"] + values["detail"])
		return cmp.Or(values["address_type"], string(street[:min(len(street), 16)]), values["city"], "地址")
	case "invoice":
		return cmp.Or(values["title"], "发票抬头")
	case "bank_card":
		bank := strings.TrimSpace(values["bank"] + " " + values["card_type"])
		return cmp.Or(strings.TrimSpace(bank+" "+maskedNumber(values["card_number"], LastFour)), "银行卡")
	case "document":
		return cmp.Or(values["doc_type"], "证件")
	case "utility_account":
		return cmp.Or(strings.TrimSpace(values["service_type"]+" "+values["provider"]), "生活缴费")
	case "key_contact":
		return cmp.Or(values["name"], "重要联系人")
	case "emergency_health":
		return "紧急健康"
	case "custom":
		if values["category"] != "" {
			return values["category"]
		}
		if entries, _ := parseEntries(values["entries"]); len(entries) > 0 {
			return entries[0].key
		}
		return cmp.Or(values["label_1"], values["label_2"], values["label_3"], "自定义")
	}
	return ""
}

func maskedNumber(value string, mask Mask) string {
	if value == "" {
		return ""
	}
	return field{spec: FieldSpec{Mask: mask}, value: value}.masked()
}
