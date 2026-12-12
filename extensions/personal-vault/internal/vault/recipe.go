package vault

import "strings"

type Recipe struct {
	ID     string
	Fields []string
}

func Recipes() []Recipe {
	return []Recipe{
		{"delivery_full", []string{"name", "phone", "province", "city", "district", "detail"}},
		{"address_full", []string{"province", "city", "district", "detail"}},
		{"address_detail", []string{"detail"}},
		{"phone_only", []string{"phone"}},
		{"invoice_tax_id", []string{"tax_id"}},
		{"invoice_full", []string{"title", "tax_id", "company_address", "company_phone", "bank", "bank_account"}},
	}
}

type Selection struct {
	RecordID  string
	ProfileID string
	RecipeID  string
	Fields    []string
}

func (selection Selection) resolve(records map[string]Record, profiles map[string]Profile) ([]field, error) {
	if (selection.RecordID == "") == (selection.ProfileID == "") || (selection.RecipeID == "") == (len(selection.Fields) == 0) {
		return nil, ErrInvalid
	}
	var available []field
	var err error
	if selection.RecordID != "" {
		available, err = records[selection.RecordID].fields()
	} else {
		available, err = profiles[selection.ProfileID].fields(records)
	}
	if err != nil {
		return nil, err
	}
	keys := selection.Fields
	if selection.RecipeID != "" {
		for _, recipe := range Recipes() {
			if recipe.ID == selection.RecipeID {
				keys = recipe.Fields
				break
			}
		}
	}
	wanted := make(map[string]bool, len(keys))
	for _, key := range keys {
		wanted[key] = true
	}
	var result []field
	for _, item := range available {
		if wanted[item.spec.Key] {
			result = append(result, item)
		}
	}
	if len(result) == 0 || len(result) != len(keys) {
		return nil, ErrInvalid
	}
	return result, nil
}

func format(fields []field) string {
	var parts []string
	separator := " "
	address := false
	for _, item := range fields {
		switch item.spec.Semantic {
		case "province", "city", "district", "detail":
			if address {
				parts[len(parts)-1] += item.value
			} else {
				parts = append(parts, item.value)
			}
			address = true
		case "title", "tax_id", "company_address", "company_phone", "bank", "bank_account":
			if len(fields) == 1 {
				return item.value
			}
			separator = "\n"
			parts = append(parts, item.spec.Label+"："+item.value)
		default:
			parts = append(parts, item.value)
		}
	}
	return strings.Join(parts, separator)
}
