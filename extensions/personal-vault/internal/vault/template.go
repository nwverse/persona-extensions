package vault

type FieldType string
type Mask string

const (
	Text   FieldType = "text"
	Phone  FieldType = "phone"
	Email  FieldType = "email"
	Number FieldType = "number"

	Hidden    Mask = "hidden"
	PhoneMask Mask = "phone"
	LastFour  Mask = "last_four"
)

type FieldSpec struct {
	Key                string
	Label              string
	Type               FieldType
	Semantic           string
	Mask               Mask
	DefaultSensitivity Sensitivity
}

type Template struct {
	ID     string
	Fields []FieldSpec
}

func defaultSensitivity(semantic string) Sensitivity {
	switch semantic {
	case "alias", "title", "company_address":
		return L1
	case "national_id", "passport", "bank_card", "bank_account":
		return L3
	default:
		return L2
	}
}

func spec(key, label string, kind FieldType, mask Mask) FieldSpec {
	semantic := key
	if key == "recipient" {
		semantic = "name"
	}
	return FieldSpec{key, label, kind, semantic, mask, defaultSensitivity(semantic)}
}

func Templates() []Template {
	return []Template{
		{"identity", []FieldSpec{
			spec("name", "姓名", Text, Hidden),
			spec("alias", "别名", Text, Hidden),
		}},
		{"contact", []FieldSpec{
			spec("phone", "手机号", Phone, PhoneMask),
			spec("purpose", "用途", Text, Hidden),
			spec("email", "邮箱", Email, Hidden),
		}},
		{"address", []FieldSpec{
			spec("recipient", "收件人", Text, Hidden),
			spec("province", "省", Text, Hidden),
			spec("city", "市", Text, Hidden),
			spec("district", "区", Text, Hidden),
			spec("detail", "详细地址", Text, Hidden),
			spec("postal_code", "邮编", Number, Hidden),
			spec("address_type", "地址类型", Text, Hidden),
		}},
		{"invoice", []FieldSpec{
			spec("title", "抬头", Text, Hidden),
			spec("tax_id", "税号", Text, LastFour),
			spec("company_address", "单位地址", Text, Hidden),
			spec("company_phone", "单位电话", Phone, PhoneMask),
			spec("bank", "开户行", Text, Hidden),
			spec("bank_account", "银行账号", Number, LastFour),
		}},
	}
}

var templates = Templates()

func lookupTemplate(id string) (Template, bool) {
	for _, template := range templates {
		if template.ID == id {
			return template, true
		}
	}
	return Template{}, false
}
