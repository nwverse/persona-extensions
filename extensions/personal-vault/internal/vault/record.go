package vault

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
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
	spec  FieldSpec
	value string
	level Sensitivity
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
		switch spec.Key {
		case "issue_date", "expiry_date", "birthday":
			if value == "" {
				populated--
				continue
			}
			if _, err := time.Parse(time.DateOnly, value); err != nil {
				return nil, ErrInvalid
			}
		}
		if strings.TrimSpace(value) == "" {
			return nil, ErrInvalid
		}
		fields = append(fields, field{spec, value, record.effective(spec)})
	}
	if len(fields) == 0 || len(fields) != populated {
		return nil, ErrInvalid
	}
	return fields, nil
}
