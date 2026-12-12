package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestExpiryAlertsUseLocalCalendarAndInclusiveWindow(t *testing.T) {
	service, store, version := populated(t)
	want := []struct {
		id     string
		date   string
		days   int
		status string
	}{
		{"old", "2023-12-01", -30, "expired"},
		{"yesterday", "2023-12-30", -1, "expired"},
		{"today", "2023-12-31", 0, "expiring_soon"},
		{"new-year", "2024-01-01", 1, "expiring_soon"},
		{"a", "2024-01-30", 30, "expiring_soon"},
		{"b", "2024-01-30", 30, "expiring_soon"},
		{"later", "2024-01-31", 31, "upcoming"},
		{"leap", "2024-02-29", 60, "upcoming"},
		{"edge", "2024-03-30", 90, "upcoming"},
		{"outside", "2024-03-31", 91, "upcoming"},
	}
	for index := len(want) - 1; index >= 0; index-- {
		entry := want[index]
		version = save(t, service, version, Change{Record: &Record{
			ID: entry.id, TemplateID: "document", SubjectID: "self", Title: "Test",
			Fields: map[string]string{"doc_type": "护照", "expiry_date": entry.date, "doc_number": "ABCD9876"},
		}})
	}
	for id, fields := range map[string]map[string]string{
		"absent":  {"issue_date": "2023-01-01"},
		"empty":   {"doc_type": "护照", "expiry_date": ""},
		"distant": {"expiry_date": "9999-12-31"},
	} {
		version = save(t, service, version, Change{Record: &Record{ID: id, TemplateID: "document", SubjectID: "self", Title: "Test", Fields: fields}})
	}
	before := bytes.Clone(store.payload)
	for _, now := range []time.Time{
		time.Date(2023, 12, 31, 23, 59, 0, 0, time.FixedZone("west", -8*3600)),
		time.Date(2023, 12, 31, 0, 1, 0, 0, time.FixedZone("east", 8*3600)),
	} {
		for window, count := range map[int]int{-1: 9, 0: 9, 1: 4, 30: 6, 90: 9, 91: 10} {
			alerts, err := service.ExpiryAlerts(now, window)
			if err != nil || len(alerts) != count {
				t.Fatalf("%v window %d: got %d alerts, want %d: %v", now, window, len(alerts), count, err)
			}
			for index, got := range alerts {
				entry := want[index]
				if got.RecordID != entry.id || got.ExpiryDate != entry.date || got.DaysLeft != entry.days || got.Status != entry.status {
					t.Fatalf("window %d index %d: got %+v, want %+v", window, index, got, entry)
				}
				if got.SubjectID != "self" || got.TemplateID != "document" || got.DocType != "护照" || got.Title == "" {
					t.Fatalf("missing document locator: %+v", got)
				}
			}
		}
	}
	if store.version != version || !bytes.Equal(before, store.payload) {
		t.Fatal("expiry query changed the vault")
	}
}

func TestExpiryAlertsExcludeSecretsAndRespectOverrides(t *testing.T) {
	store := &memoryStore{}
	service := NewService(store)
	version := save(t, service, 0, Change{Subject: &Subject{"self", Person, "Private ABCD9876"}})
	now := time.Date(2024, 2, 28, 12, 0, 0, 0, time.UTC)
	for id, docType := range map[string]string{"hidden": "Secret kind", "copy": "护照 ABCD9876", "date": "ID", "record": "ID"} {
		version = save(t, service, version, Change{Record: &Record{
			ID: id, SubjectID: "self", TemplateID: "document", Title: "Private ABCD9876",
			Fields: map[string]string{"doc_type": docType, "doc_number": "ABCD9876", "holder_name": "Private", "expiry_date": "2024-02-29"},
		}})
	}
	for _, change := range []SensitivityChange{
		{RecordID: "hidden", FieldKey: "doc_type", Level: L3},
		{RecordID: "copy", FieldKey: "doc_number", Level: L1, ConfirmedChatDisclosure: true},
		{RecordID: "date", FieldKey: "expiry_date", Level: L3},
		{RecordID: "record", Level: L3},
	} {
		var err error
		version, err = service.SetSensitivity(ActorOwnerUI, version, change)
		if err != nil {
			t.Fatal(err)
		}
	}
	alerts, err := service.ExpiryAlerts(now, 1)
	if err != nil || len(alerts) != 2 || alerts[0].RecordID != "copy" || alerts[1].RecordID != "hidden" {
		t.Fatalf("secret dates must not generate alerts: %v", err)
	}
	encoded, err := json.Marshal(alerts)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"doc_number", "9876", "Private", "Secret kind", "holder_name"} {
		if bytes.Contains(encoded, []byte(forbidden)) {
			t.Fatal("expiry metadata disclosed a protected field")
		}
	}
}

func TestExpiryAlertsFailClosed(t *testing.T) {
	failure := errors.New("locked")
	for store, want := range map[*memoryStore]error{
		{loadErr: failure}:      failure,
		{payload: []byte(`{}`)}: ErrInvalid,
		{}:                      nil,
	} {
		alerts, err := NewService(store).ExpiryAlerts(time.Now(), 90)
		if !errors.Is(err, want) || len(alerts) != 0 || store.version != 0 {
			t.Fatalf("unexpected expiry result: %+v, %v", alerts, err)
		}
	}
}
