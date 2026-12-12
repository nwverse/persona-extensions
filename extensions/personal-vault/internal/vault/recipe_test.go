package vault

import (
	"errors"
	"testing"
)

func delivery() (map[string]Record, Profile) {
	records := map[string]Record{
		"person": {ID: "person", TemplateID: "identity", Fields: map[string]string{"name": "Sample"}},
		"phone":  {ID: "phone", TemplateID: "contact", Fields: map[string]string{"phone": "00012345678"}},
		"home": {ID: "home", TemplateID: "address", Fields: map[string]string{
			"recipient": "Other", "province": "甲省", "city": "乙市", "district": "丙区", "detail": "示例路42号",
		}},
	}
	profile := Profile{ID: "delivery", Title: "Home", Slots: map[string]Binding{
		"name": {"person", "name"}, "phone": {"phone", "phone"}, "province": {"home", "province"},
		"city": {"home", "city"}, "district": {"home", "district"}, "detail": {"home", "detail"},
	}}
	return records, profile
}

func TestRecipeAndSubsetOrder(t *testing.T) {
	records, profile := delivery()
	records["billing"] = Record{TemplateID: "invoice", Fields: map[string]string{
		"title": "Sample Co", "tax_id": "TAX-0000", "company_address": "Box 1", "company_phone": "0000",
		"bank": "Test Bank", "bank_account": "000000001234",
	}}
	profiles := map[string]Profile{profile.ID: profile}
	for _, test := range []struct {
		selection Selection
		want      string
	}{
		{Selection{ProfileID: "delivery", RecipeID: "delivery_full"}, "Sample 00012345678 甲省乙市丙区示例路42号"},
		{Selection{RecordID: "home", RecipeID: "address_full"}, "甲省乙市丙区示例路42号"},
		{Selection{RecordID: "home", RecipeID: "address_detail"}, "示例路42号"},
		{Selection{ProfileID: "delivery", RecipeID: "phone_only"}, "00012345678"},
		{Selection{RecordID: "billing", RecipeID: "invoice_tax_id"}, "TAX-0000"},
		{Selection{RecordID: "billing", RecipeID: "invoice_full"}, "抬头：Sample Co\n税号：TAX-0000\n单位地址：Box 1\n单位电话：0000\n开户行：Test Bank\n银行账号：000000001234"},
		{Selection{ProfileID: "delivery", Fields: []string{"district", "city", "province"}}, "甲省乙市丙区"},
		{Selection{ProfileID: "delivery", Fields: []string{"phone", "name"}}, "Sample 00012345678"},
		{Selection{RecordID: "home", Fields: []string{"detail", "recipient"}}, "Other 示例路42号"},
	} {
		fields, err := test.selection.resolve(records, profiles)
		if err != nil || format(fields) != test.want {
			t.Errorf("%+v: got %q, %v; want %q", test.selection, format(fields), err, test.want)
		}
	}
}

func TestRejectInvalidBindingsAndSelections(t *testing.T) {
	records, profile := delivery()
	for _, selection := range []Selection{
		{}, {RecordID: "missing", Fields: []string{"name"}}, {ProfileID: "missing", RecipeID: "phone_only"},
		{RecordID: "person", ProfileID: "delivery", RecipeID: "phone_only"}, {RecordID: "person"},
		{RecordID: "phone", RecipeID: "delivery_full"}, {RecordID: "home", RecipeID: "unknown"},
		{RecordID: "person", Fields: []string{"name", "name"}}, {RecordID: "home", Fields: []string{"name"}},
		{ProfileID: "delivery", Fields: []string{"unknown"}}, {RecordID: "phone", RecipeID: "phone_only", Fields: []string{"phone"}},
	} {
		if _, err := selection.resolve(records, map[string]Profile{profile.ID: profile}); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %+v: %v", selection, err)
		}
	}
	for _, binding := range []Binding{{"gone", "name"}, {"person", "alias"}, {"phone", "phone"}} {
		profile.Slots["name"] = binding
		if _, err := profile.fields(records); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted bad binding %+v", binding)
		}
	}
	profile.Slots["name"] = Binding{"home", "recipient"}
	fields, err := profile.fields(records)
	if err != nil || fields[0].value != "Other" {
		t.Fatalf("recipient must fill the name slot: %v", err)
	}
}
