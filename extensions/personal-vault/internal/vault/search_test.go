package vault

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestInMemorySearch(t *testing.T) {
	service, store, version := populated(t)
	original := bytes.Clone(store.payload)
	for query, count := range map[string]int{
		"": 4, "WEEKend": 1, "favor": 1, "  test HOME ": 1, "甲省": 2, "乙市": 2, "丙区": 2,
		"5678": 2, "000****5678": 2, "00012345678": 0, "示例路": 0, "absent": 0,
	} {
		result, err := service.Search(query, ChannelChat)
		if err != nil || result.Version != version || len(result.Hits) != count {
			t.Fatalf("%q: %+v, %v", query, result, err)
		}
		if count > 1 && (!result.Hits[0].Pinned || result.Hits[0].ProfileID != "delivery") {
			t.Errorf("pinned profile not first: %+v", result)
		}
		encoded, err := json.Marshal(result)
		if err != nil || bytes.Contains(encoded, []byte("00012345678")) || bytes.Contains(encoded, []byte("示例路")) || bytes.Contains(encoded, []byte("Sample")) || bytes.Contains(encoded, []byte("Weekend")) {
			t.Fatalf("search leaked data: %s, %v", encoded, err)
		}
	}
	result, err := service.Search("Weekend", ChannelOwnerUI)
	if err != nil || len(result.Hits) != 1 || result.Hits[0].Title != "Home" {
		t.Fatal("owner locator missing", err)
	}
	if _, err := service.Search("", "unknown"); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	if !bytes.Equal(store.payload, original) || store.version != version {
		t.Fatal("search must not persist an index or change the version")
	}
}

func TestSearchExcludesSecretValuesAndProbes(t *testing.T) {
	service, _, version := populated(t)
	for _, change := range []SensitivityChange{{RecordID: "phone", Level: L3}, {RecordID: "home", FieldKey: "city", Level: L3}} {
		var err error
		version, err = service.SetSensitivity(ActorOwnerUI, version, change)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"5678", "000****5678", "乙市", "test phone"} {
		got, err := service.Search(query, ChannelChat)
		if err != nil || len(got.Hits) != 0 {
			t.Fatalf("secret probe %q: %+v, %v", query, got, err)
		}
	}
	got, err := service.Search("favorite", ChannelChat)
	if err != nil || len(got.Hits) != 1 || bytes.Contains([]byte(got.Hits[0].Summary), []byte("5678")) {
		t.Fatalf("mixed profile: %+v, %v", got, err)
	}
	got, err = service.Search("5678", ChannelOwnerUI)
	if err != nil || len(got.Hits) != 2 || !bytes.Contains([]byte(got.Hits[0].Summary), []byte("000****5678")) {
		t.Fatalf("masked owner lookup: %+v, %v", got, err)
	}
}
