package vault

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var ErrInvalid = errors.New("invalid vault data or selection")

var credential = regexp.MustCompile(`(?i)(^|[^a-z])(cvv|cvc|otp|pin|password|passcode|door[ _-]?code|wi[ -]?fi[ _-]?(password|key|密码|密钥))([^a-z]|$)|验证码|动态码|门禁|门锁码|密码|口令|安全码`)

type SubjectKind string

const (
	Person       SubjectKind = "person"
	Organization SubjectKind = "organization"
)

type Subject struct {
	ID    string      `json:"id"`
	Kind  SubjectKind `json:"kind"`
	Title string      `json:"title"`
}

type Sensitivity uint8

const (
	Inherit Sensitivity = iota
	L1
	L2
	L3
)

type Record struct {
	ID               string                 `json:"id"`
	TemplateID       string                 `json:"template_id"`
	SubjectID        string                 `json:"subject_id"`
	Title            string                 `json:"title"`
	AutoTitle        bool                   `json:"auto_title,omitempty"`
	Alias            string                 `json:"alias,omitempty"`
	Tags             []string               `json:"tags,omitempty"`
	Pinned           bool                   `json:"pinned,omitempty"`
	Fields           map[string]string      `json:"fields"`
	Sensitivity      Sensitivity            `json:"sensitivity,omitempty"`
	FieldSensitivity map[string]Sensitivity `json:"field_sensitivity,omitempty"`
	CreatedAt        time.Time              `json:"created_at"`
	UpdatedAt        time.Time              `json:"updated_at"`
}

type field struct {
	spec        FieldSpec
	value       string
	level       Sensitivity
	entries     []entry
	publicValue string
}

type entry struct {
	key, value string
}

var keyMaterial = regexp.MustCompile(`(?i)(^|[^a-z])(pass[ _-]?phrase|(api|access|private|secret|vault)[ _-]?key|(access|refresh)[ _-]?token)([^a-z]|$)|密钥|私钥|令牌`)

func parseEntries(text string) ([]entry, error) {
	var entries []entry
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if keyMaterial.MatchString(line) {
			return nil, ErrForbidden
		}
		index := strings.IndexAny(line, ":：")
		if index < 0 {
			return nil, ErrInvalid
		}
		_, width := utf8.DecodeRuneInString(line[index:])
		key := strings.TrimSpace(line[:index])
		value := strings.TrimSpace(line[index+width:])
		if key == "" || value == "" {
			return nil, ErrInvalid
		}
		entries = append(entries, entry{key, value})
	}
	return entries, nil
}

func (item field) formatEntries(mask bool) string {
	lines := make([]string, 0, len(item.entries))
	for _, pair := range item.entries {
		value := pair.value
		if mask {
			value = "****"
		}
		lines = append(lines, pair.key+"："+value)
	}
	return strings.Join(lines, "\n")
}

func (record Record) effective(spec FieldSpec) Sensitivity {
	if level := record.FieldSensitivity[spec.Key]; level != Inherit {
		return level
	}
	if record.Sensitivity != Inherit {
		return record.Sensitivity
	}
	return spec.DefaultSensitivity
}

func (record Record) hasSecret() bool {
	template, _ := lookupTemplate(record.TemplateID)
	for _, spec := range template.Fields {
		if _, exists := record.Fields[spec.Key]; exists && record.effective(spec) == L3 {
			return true
		}
	}
	return false
}

func (record Record) hasCredential() bool {
	if credential.MatchString(record.Title) || credential.MatchString(record.Alias) || slices.ContainsFunc(record.Tags, credential.MatchString) {
		return true
	}
	for _, value := range record.Fields {
		if credential.MatchString(value) {
			return true
		}
	}
	return false
}

func (record Record) fields() ([]field, error) {
	template, ok := lookupTemplate(record.TemplateID)
	if !ok || len(record.Fields) == 0 || record.Sensitivity > L3 {
		return nil, ErrInvalid
	}
	if record.TemplateID == "custom" && record.hasCredential() {
		return nil, ErrForbidden
	}
	for key, level := range record.FieldSensitivity {
		if level < L1 || level > L3 || record.Fields[key] == "" {
			return nil, ErrInvalid
		}
	}
	var fields []field
	populated := len(record.Fields)
	for _, spec := range template.Fields {
		value, ok := record.Fields[spec.Key]
		if !ok {
			continue
		}
		if value == "" {
			switch spec.Key {
			case "gender", "display_name", "issue_date", "expiry_date", "birthday":
				populated--
				continue
			}
		}
		if strings.TrimSpace(value) == "" {
			return nil, ErrInvalid
		}
		item := field{spec: spec, value: value, level: record.effective(spec)}
		if item.level != L3 {
			switch spec.Semantic {
			case "name":
				item.publicValue = record.publicName(value)
			case "postal_code":
				item.publicValue = record.publicPostalCode(value)
			}
		}
		switch spec.Key {
		case "gender":
			if value != "male" && value != "female" {
				return nil, ErrInvalid
			}
		case "entries":
			entries, err := parseEntries(value)
			if err != nil {
				return nil, err
			}
			item.entries = entries
		case "issue_date", "expiry_date", "birthday":
			if _, err := time.Parse(time.DateOnly, value); err != nil {
				return nil, ErrInvalid
			}
		}
		fields = append(fields, item)
	}
	if len(fields) == 0 || len(fields) != populated {
		return nil, ErrInvalid
	}
	return fields, nil
}
