package vault

import (
	"errors"
	"strings"
	"time"
)

var ErrInvalid = errors.New("invalid vault data or selection")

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

func (record Record) fields() ([]field, error) {
	template, ok := lookupTemplate(record.TemplateID)
	if !ok || len(record.Fields) == 0 || record.Sensitivity > L3 {
		return nil, ErrInvalid
	}
	for key, level := range record.FieldSensitivity {
		if level < L1 || level > L3 || record.Fields[key] == "" {
			return nil, ErrInvalid
		}
	}
	var fields []field
	for _, spec := range template.Fields {
		if value, ok := record.Fields[spec.Key]; ok && strings.TrimSpace(value) != "" {
			fields = append(fields, field{spec, value, record.effective(spec)})
		}
	}
	if len(fields) != len(record.Fields) {
		return nil, ErrInvalid
	}
	return fields, nil
}
