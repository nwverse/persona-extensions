package main

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestPageCapturesAreNotDeliverables(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	captures := []string{"desktop-1440-hero-light.png", "mobile-390-full.png", "Tablet-820-home.JPG", "laptop-1280-dark.webp"}
	kept := []string{"desktop-poster.png", "mobile-app-1.png", "readings.png", "desktop-1440-notes.md"}
	for _, name := range captures {
		for _, explicit := range []bool{true, false} {
			if _, _, _, ok := ClassifyPath("/work/trip/"+name, explicit); ok {
				t.Errorf("%s (explicit=%v) is listed, want it left out", name, explicit)
			}
		}
	}
	for _, name := range kept {
		if _, _, _, ok := ClassifyPath("/work/trip/"+name, true); !ok {
			t.Errorf("%s is left out, want it listed", name)
		}
	}

	// An index saved before the rule loses its captures too, on this computer and on others.
	storage := newFakeStorage()
	var old []Artifact
	for i, name := range slices.Concat(captures, kept) {
		p, a := "/work/trip/"+name, Artifact{Title: name, Kind: KindImage, Extension: DeliverableExt("/" + name), IsLocal: i%2 == 0, UpdatedAt: now}
		if name == "desktop-1440-notes.md" {
			a.Kind = KindDoc
		}
		if !a.IsLocal {
			a.MachineID = "laptop"
		}
		a.Path, a.CanonicalPath, a.ID = p, p, MakeArtifactID(a.MachineID, p)
		old = append(old, a)
	}
	if err := NewIndexStore(storage).Save(context.Background(), PersistedIndex{BackfilledAt: now, Artifacts: old}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCollectorWithStores(&fakeHubSource{}, NewIndexStore(storage), nil, "/home/alex-example", clock).Collect(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range NewIndexStore(storage).Load(context.Background()).Artifacts {
		got = append(got, a.Title)
	}
	slices.Sort(got)
	slices.Sort(kept)
	if !slices.Equal(got, kept) {
		t.Errorf("saved index holds %q, want %q", got, kept)
	}
}
