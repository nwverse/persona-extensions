package main

import (
	"testing"
)

func TestPageCapturesAreNotDeliverables(t *testing.T) {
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

}
