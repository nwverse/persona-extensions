package vault

import (
	"errors"
	"testing"
)

func TestTemplateAllowlistAndDefaults(t *testing.T) {
	defaults := map[string]map[string]Sensitivity{
		"identity": {"name": L2, "alias": L1},
		"contact":  {"phone": L2, "purpose": L2, "email": L2},
		"address":  {"recipient": L2, "province": L2, "city": L2, "district": L2, "detail": L2, "postal_code": L2, "address_type": L2},
		"invoice":  {"title": L1, "tax_id": L2, "company_address": L1, "company_phone": L2, "bank": L2, "bank_account": L3},
	}
	for _, template := range Templates() {
		for _, spec := range template.Fields {
			want := defaults[template.ID][spec.Key]
			record := Record{TemplateID: template.ID, Fields: map[string]string{spec.Key: "sample"}}
			fields, err := record.fields()
			if err != nil || want == Inherit || fields[0].level != want || spec.Label == "" || spec.Type == "" || spec.Mask == "" {
				t.Fatalf("invalid or unclassified field %s.%s: %v", template.ID, spec.Key, err)
			}
			delete(defaults[template.ID], spec.Key)
		}
	}
	for id, missing := range defaults {
		if len(missing) != 0 {
			t.Errorf("%s missing %v", id, missing)
		}
	}
	for _, semantic := range []string{"national_id", "passport", "bank_card"} {
		if defaultSensitivity(semantic) != L3 {
			t.Errorf("unprotected %s", semantic)
		}
	}
}

func TestRejectInvalidRecordFields(t *testing.T) {
	for _, record := range []Record{
		{TemplateID: "custom", Fields: map[string]string{"name": "sample"}},
		{TemplateID: "identity"},
		{TemplateID: "identity", Fields: map[string]string{"name": "  "}},
		{TemplateID: "identity", Fields: map[string]string{"name": "sample"}, Sensitivity: 4},
		{TemplateID: "identity", Fields: map[string]string{"name": "sample"}, FieldSensitivity: map[string]Sensitivity{"alias": L1}},
		{TemplateID: "identity", Fields: map[string]string{"name": "sample"}, FieldSensitivity: map[string]Sensitivity{"name": 4}},
	} {
		if _, err := record.fields(); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted invalid record: %+v", record)
		}
	}
	for _, key := range []string{"cvv", "otp", "pin", "door_code", "wifi_password", "password"} {
		for _, template := range Templates() {
			if _, err := (Record{TemplateID: template.ID, Fields: map[string]string{key: "sample"}}).fields(); !errors.Is(err, ErrInvalid) {
				t.Errorf("accepted %s.%s", template.ID, key)
			}
		}
	}
}
