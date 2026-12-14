package vault

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

type ExpiryAlert struct {
	RecordID   string `json:"record_id"`
	SubjectID  string `json:"subject_id"`
	TemplateID string `json:"template_id"`
	Title      string `json:"title"`
	DocType    string `json:"doc_type,omitempty"`
	ExpiryDate string `json:"expiry_date"`
	DaysLeft   int    `json:"days_left"`
	Status     string `json:"status"`
}

func (service *Service) ExpiryAlerts(now time.Time, withinDays int) ([]ExpiryAlert, error) {
	state, _, err := service.load()
	if err != nil {
		return nil, err
	}
	return state.expiryAlerts(now, withinDays), nil
}

func (state *snapshot) expiryAlerts(now time.Time, withinDays int) []ExpiryAlert {
	if withinDays <= 0 {
		withinDays = 90
	}
	year, month, day := now.Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	var alerts []ExpiryAlert
	for _, record := range state.Records {
		if alert, ok := expiryAlert(record, today, withinDays); ok {
			alerts = append(alerts, alert)
		}
	}
	slices.SortFunc(alerts, func(left, right ExpiryAlert) int {
		return cmp.Or(cmp.Compare(left.DaysLeft, right.DaysLeft), cmp.Compare(left.RecordID, right.RecordID))
	})
	return alerts
}

func expiryAlert(record Record, today time.Time, withinDays int) (ExpiryAlert, bool) {
	value := record.Fields["expiry_date"]
	if value == "" {
		return ExpiryAlert{}, false
	}
	expiry, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return ExpiryAlert{}, false
	}
	days := int((expiry.Unix() - today.Unix()) / 86400)
	if days > withinDays {
		return ExpiryAlert{}, false
	}
	docType := record.Fields["doc_type"]
	template, _ := lookupTemplate(record.TemplateID)
	for _, spec := range template.Fields {
		if spec.Key != "doc_number" && record.effective(spec) != L3 {
			continue
		}
		if spec.Key == "expiry_date" {
			return ExpiryAlert{}, false
		}
		if secret := record.Fields[spec.Key]; secret != "" && strings.Contains(docType, secret) {
			docType = ""
		}
	}
	status := "upcoming"
	if days < 0 {
		status = "expired"
	} else if days <= 30 {
		status = "expiring_soon"
	}
	return ExpiryAlert{
		RecordID: record.ID, SubjectID: record.SubjectID, TemplateID: record.TemplateID,
		Title: "证件到期", DocType: docType, ExpiryDate: value, DaysLeft: days, Status: status,
	}, true
}
